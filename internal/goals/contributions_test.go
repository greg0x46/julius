package goals

import (
	"context"
	"database/sql"
	"slices"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/greg0x46/julius/internal/db/dbtest"
	"github.com/greg0x46/julius/internal/investments"
)

func TestSplitContributionsDiscountsWhatWentInThisMonth(t *testing.T) {
	// 3000 missing over 3 months before anything was contributed this month.
	for name, tc := range map[string]struct {
		current, contributed string
		months               int
		thisMonth, monthly   string
	}{
		"nothing yet":            {"0", "0", 3, "1000", "1000"},
		"part of it":             {"400", "400", 3, "600", "1000"},
		"all of it":              {"1000", "1000", 3, "0", "1000"},
		"nearly all (price)":     {"960", "960", 3, "0", "1020"},
		"more than it":           {"2000", "2000", 3, "0", "500"},
		"net withdrawal":         {"0", "-500", 3, "1000", "1000"},
		"part, last month":       {"2400", "400", 1, "600", "1000"},
		"reached":                {"3000", "1000", 3, "0", "0"},
		"beyond the target":      {"3500", "0", 3, "0", "0"},
		"nearly all, last month": {"2960", "960", 1, "40", "1000"},
	} {
		thisMonth, monthly := splitContributions(d(tc.current), d("3000"), decimal.Zero, d("1"), monthSoFar{contributed: d(tc.contributed)}, tc.months)
		if !thisMonth.Equal(d(tc.thisMonth)) || !monthly.Equal(d(tc.monthly)) {
			t.Errorf("%s: %s then %s, want %s then %s", name, thisMonth, monthly, tc.thisMonth, tc.monthly)
		}
	}
}

func TestContributionScheduleFollowsTheDay(t *testing.T) {
	for name, tc := range map[string]struct {
		today, target time.Time
		day           int
		want          []string
	}{
		"last day is clamped":       {utc(2026, 12, 28), utc(2027, 3, 31), 31, []string{"2026-12-31", "2027-01-31", "2027-02-28", "2027-03-31"}},
		"a missed day is due today": {utc(2026, 12, 28), utc(2027, 2, 28), 5, []string{"2026-12-28", "2027-01-05", "2027-02-05"}},
		"no day left in its month":  {utc(2026, 12, 2), utc(2027, 2, 10), 20, []string{"2026-12-20", "2027-01-20"}},
		"never after the target":    {utc(2027, 2, 2), utc(2027, 2, 10), 20, []string{"2027-02-10"}},
	} {
		p := project(decimal.Zero, d("1000").Mul(decimal.NewFromInt(int64(len(tc.want)))), nil, nil, monthSoFar{},
			horizon{months: 1, slots: contributionSlots(tc.today, tc.target, tc.day), span: d("1")})
		got := contributionSchedule(Goal{TargetDate: &tc.target, ContributionDay: tc.day, Projection: &p}, tc.today)
		if len(got) != len(tc.want) {
			t.Errorf("%s: %+v, want %v", name, got, tc.want)
			continue
		}
		for i, c := range got {
			if c.Date.Format(time.DateOnly) != tc.want[i] || !c.Amount.Equal(d("1000")) {
				t.Errorf("%s[%d]: %s on %s, want 1000 on %s", name, i, c.Amount, c.Date.Format(time.DateOnly), tc.want[i])
			}
		}
	}
}

// The plan of a month only moves when the month does: neither the target's day
// of the month nor the 31st reopens a paid month or drops a later one.
func TestTheMonthsPlanIsStableAsDaysGoBy(t *testing.T) {
	for name, tc := range map[string]struct {
		target time.Time
		day    int
		later  int
	}{
		"target at month end":   {utc(2026, 12, 31), 31, 2},
		"target mid-month":      {utc(2027, 2, 15), 5, 4},
		"day after the target":  {utc(2027, 2, 15), 20, 3},
		"target on the 1st":     {utc(2027, 1, 1), 1, 3},
		"clamped to February's": {utc(2027, 2, 28), 31, 4},
	} {
		for _, paid := range []bool{false, true} {
			total := d("1000").Mul(decimal.NewFromInt(int64(tc.later + 1)))
			current := decimal.Zero
			if paid {
				current = d("1000")
			}
			for today := utc(2026, 10, 1); today.Month() == time.October; today = today.AddDate(0, 0, 1) {
				g := Goal{CurrentValue: current, TargetAmount: total, TargetDate: &tc.target, ContributionDay: tc.day}
				g.Projection = projectGoal(g, ReturnEstimate{ThisMonth: current}, today)
				if !g.Projection.RequiredMonthlyContribution.Equal(d("1000")) {
					t.Fatalf("%s, paid %v, %s: required %s", name, paid, today.Format(time.DateOnly), g.Projection.RequiredMonthlyContribution)
				}
				got := contributionSchedule(g, today)
				want := tc.later
				if !paid {
					want++
				}
				if len(got) != want || (paid && got[0].Date.Month() == time.October) {
					t.Fatalf("%s, paid %v, %s: %+v, want %d contributions", name, paid, today.Format(time.DateOnly), got, want)
				}
			}
		}
	}
}

func TestPayingTheMonthKeepsTheMonthlyAmountWithReturns(t *testing.T) {
	average := d("990")
	for _, rate := range []string{"0.01", "-0.01"} {
		monthly := d(rate)
		g := Goal{CurrentValue: d("50000")}
		// The target that takes exactly 990 a month from here.
		h := horizon{slots: 12, span: d("12")}
		g.TargetAmount = d("50000").Mul(compoundOver(monthly, h.span)).Add(average.Mul(compound(monthly, 12).Sub(d("1"))).Div(monthly))
		before := project(g.CurrentValue, g.TargetAmount, &monthly, &average, monthSoFar{}, h)
		near(t, "before", before.RequiredMonthlyContribution.String(), "990", "0.001")
		after := project(d("50990"), g.TargetAmount, &monthly, &average, monthSoFar{contributed: average, asked: &average}, h)
		near(t, "after paying at "+rate, after.RequiredMonthlyContribution.String(), "990", "2")
		if !after.MissingThisMonth.IsZero() {
			t.Errorf("rate %s: still missing %s", rate, after.MissingThisMonth)
		}
	}
}

func TestTheMonthTakesWhatItAskedFor(t *testing.T) {
	for name, tc := range map[string]struct{ current, contributed, asked, missing, monthly string }{
		"nothing yet":             {"50000", "0", "900", "900", "1011.11"},
		"paid":                    {"50000", "900", "900", "0", "1111.11"},
		"half of it":              {"50000", "450", "900", "450", "1061.11"},
		"the return was enough":   {"50000", "0.01", "-200", "0", "1111.11"},
		"more than is missing":    {"59500", "0", "900", "500", "0"},
		"reached since":           {"60000", "0", "900", "0", "0"},
		"a withdrawal adds later": {"49000", "-1000", "900", "900", "1122.22"},
	} {
		asked := d(tc.asked)
		p := project(d(tc.current), d("60000"), nil, nil, monthSoFar{d(tc.contributed), &asked}, wholeMonths(10))
		near(t, name+": missing", p.MissingThisMonth.String(), tc.missing, "0.01")
		near(t, name+": monthly", p.RequiredMonthlyContribution.String(), tc.monthly, "0.01")
	}
}

// fundedGoal is an active goal over a CDB that grew from 46000 to 50000 in
// nine months. The returned functions add an operation and list the plan.
func fundedGoal(t *testing.T, conn *sql.DB, amount string, date time.Time) (func(investments.OperationKind, time.Time, string), func(time.Time) []Contribution) {
	t.Helper()
	ctx := context.Background()
	account, err := investments.CreateAccount(ctx, conn, investments.AccountInput{Name: "Corretora"})
	if err != nil {
		t.Fatal(err)
	}
	initial := d("46000")
	position, err := investments.CreatePosition(ctx, conn, investments.PositionInput{
		AccountID: account.ID, Name: "CDB", AssetType: "Renda fixa", InitialValue: &initial, OccurredOn: utc(2025, 12, 15),
	})
	if err != nil {
		t.Fatal(err)
	}
	operate := func(kind investments.OperationKind, on time.Time, amount string) {
		t.Helper()
		op := investments.OperationInput{AccountID: account.ID, Kind: kind, OccurredOn: on, Amount: d(amount)}
		if kind == investments.OperationValuation {
			op.PositionID = &position.ID
		}
		if _, err := investments.CreateOperation(ctx, conn, op); err != nil {
			t.Fatal(err)
		}
	}
	operate(investments.OperationValuation, utc(2026, 9, 30), "50000")
	now = func() time.Time { return utc(2026, 10, 1) }
	t.Cleanup(func() { now = time.Now })
	goal, err := Create(ctx, conn, Input{Name: "Reserva", Metric: MetricInvestedValue, TargetAmount: d(amount), TargetDate: &date}, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if goal.Projection == nil || goal.Projection.MonthlyReturn == nil {
		t.Fatalf("no measured return: %+v", goal.Projection)
	}
	if _, err := SetActive(ctx, conn, goal.ID, true, time.UTC); err != nil {
		t.Fatal(err)
	}
	return operate, func(today time.Time) []Contribution {
		t.Helper()
		list, err := PlannedContributions(ctx, conn, today, date, today)
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
}

// The month's amount is fixed when it begins: whatever prices and deposits do
// later in it only changes the following months.
func TestPricesWithinTheMonthDoNotChangeItsAmount(t *testing.T) {
	for _, backend := range dbtest.Backends() {
		for horizon, date := range map[string]time.Time{"10 months": utc(2027, 7, 31), "34 months": utc(2029, 7, 31)} {
			for _, price := range []string{"52000", "49500", "47500"} {
				t.Run(backend.Name+"/"+horizon+"/"+price, func(t *testing.T) {
					operate, planned := fundedGoal(t, backend.Open(t), "110000", date)
					start := planned(utc(2026, 10, 1))
					october := start[0].Amount
					// The return known when it began counts: steady prices, even months.
					near(t, "October", october.String(), start[1].Amount.String(), "10")
					part := october.DivRound(d("6"), 2)
					missing := func(today time.Time, want decimal.Decimal) []Contribution {
						t.Helper()
						got := planned(today)
						if !want.IsZero() && (got[0].Date.Month() != time.October || got[0].Amount.Sub(want).Abs().GreaterThan(d("0.02"))) {
							t.Fatalf("%s: %+v, want %s in October", today.Format(time.DateOnly), got[0], want)
						}
						if want.IsZero() && (got[0].Date.Month() != time.November || len(got) != len(start)-1) {
							t.Fatalf("%s: %+v, want October done", today.Format(time.DateOnly), got[0])
						}
						return got
					}
					operate(investments.OperationValuation, utc(2026, 10, 3), price)
					missing(utc(2026, 10, 4), october)
					for i, on := range []int{5, 8, 9, 12, 15, 19} {
						operate(investments.OperationDeposit, utc(2026, 10, on), part.String())
						left := october.Sub(part.Mul(decimal.NewFromInt(int64(i + 1))))
						if i == 5 {
							left = decimal.Zero
						}
						missing(utc(2026, 10, on), left)
					}
					operate(investments.OperationValuation, utc(2026, 10, 22), "46000")
					after := missing(utc(2026, 10, 23), decimal.Zero)
					if !after[0].Amount.GreaterThan(start[1].Amount) {
						t.Fatalf("the fall is not in the following months: %+v, before %+v", after[0], start[1])
					}
				})
			}
		}
	}
}

// An operation dated ahead changes nothing until its day, so the money that
// has not left yet stays planned.
func TestAnOperationDatedAheadCountsOnItsDay(t *testing.T) {
	operate, planned := fundedGoal(t, dbtest.OpenSQLite(t), "110000", utc(2027, 7, 31))
	before := planned(utc(2026, 10, 1))
	amount := before[0].Amount.String()
	operate(investments.OperationDeposit, utc(2026, 10, 25), amount)
	operate(investments.OperationDeposit, utc(2026, 11, 5), amount)
	operate(investments.OperationIncome, utc(2026, 11, 6), "300")
	operate(investments.OperationWithdrawal, utc(2026, 11, 7), amount)
	if got := planned(utc(2026, 10, 1)); !slices.EqualFunc(got, before, func(a, b Contribution) bool {
		return a.Date.Equal(b.Date) && a.Amount.Equal(b.Amount)
	}) {
		t.Fatalf("planned = %+v, want %+v", got, before)
	}
	if got := planned(utc(2026, 10, 25)); got[0].Date.Month() != time.November {
		t.Fatalf("on its day = %+v", got[0])
	}
}

func TestTheLastDepositIsStillDueOnTheTargetDay(t *testing.T) {
	_, planned := fundedGoal(t, dbtest.OpenSQLite(t), "52000", utc(2026, 10, 31))
	got := planned(utc(2026, 10, 31))
	if len(got) != 1 || !got[0].Amount.Equal(d("2000")) || !got[0].Date.Equal(utc(2026, 10, 31)) {
		t.Fatalf("planned = %+v", got)
	}
}

func TestConcurrentActivationsLeaveOneActiveGoal(t *testing.T) {
	for _, backend := range dbtest.Backends() {
		t.Run(backend.Name, func(t *testing.T) {
			conn := backend.Open(t)
			ctx := context.Background()
			var ids []string
			for range 4 {
				g, err := Create(ctx, conn, Input{Name: "Meta", Metric: MetricInvestedValue, TargetAmount: d("1000")}, time.UTC)
				if err != nil {
					t.Fatal(err)
				}
				ids = append(ids, g.ID)
			}
			for range 40 {
				errs := make(chan error, len(ids))
				for _, id := range ids {
					go func() { _, err := SetActive(ctx, conn, id, true, time.UTC); errs <- err }()
				}
				for range ids {
					if err := <-errs; err != nil {
						t.Fatal(err)
					}
				}
			}
			var active int
			if err := conn.QueryRow(`SELECT COUNT(*) FROM goals WHERE is_active = ?`, true).Scan(&active); err != nil || active != 1 {
				t.Fatalf("active = %d, %v", active, err)
			}
		})
	}
}

func TestPlannedContributionsOfTheActiveGoal(t *testing.T) {
	for _, backend := range dbtest.Backends() {
		t.Run(backend.Name, func(t *testing.T) {
			conn := backend.Open(t)
			ctx := context.Background()
			today := utc(2026, 10, 18)
			now = func() time.Time { return today }
			t.Cleanup(func() { now = time.Now })
			date, day := utc(2026, 12, 31), 25
			in := Input{Name: "Reserva", Metric: MetricInvestedValue, TargetAmount: d("3000"), TargetDate: &date, ContributionDay: &day}
			goal, err := Create(ctx, conn, in, time.UTC)
			if err != nil {
				t.Fatal(err)
			}
			planned := func() []Contribution {
				t.Helper()
				list, err := PlannedContributions(ctx, conn, today, date, today)
				if err != nil {
					t.Fatal(err)
				}
				return list
			}
			if got := planned(); len(got) != 0 {
				t.Fatalf("inactive goal planned %+v", got)
			}
			if _, err := SetActive(ctx, conn, goal.ID, true, time.UTC); err != nil {
				t.Fatal(err)
			}
			if got := planned(); len(got) != 3 || !got[0].Amount.Equal(d("1000")) || !got[0].Date.Equal(utc(2026, 10, 25)) {
				t.Fatalf("planned = %+v", got)
			}

			// Contributing this month leaves the following months as they were.
			account, err := investments.CreateAccount(ctx, conn, investments.AccountInput{Name: "Corretora"})
			if err != nil {
				t.Fatal(err)
			}
			position, err := investments.CreatePosition(ctx, conn, investments.PositionInput{AccountID: account.ID, Name: "CDB", AssetType: "Renda fixa"})
			if err != nil {
				t.Fatal(err)
			}
			amount := d("1000")
			for i, op := range []investments.OperationInput{
				{AccountID: account.ID, Kind: investments.OperationDeposit, OccurredOn: utc(2026, 10, 2), Amount: amount},
				{AccountID: account.ID, PositionID: &position.ID, Kind: investments.OperationBuy, OccurredOn: utc(2026, 10, 2), Amount: amount, Quantity: &amount},
			} {
				if _, err := investments.CreateOperation(ctx, conn, op); err != nil {
					t.Fatal(err)
				}
				// The deposit is the contribution; investing it changes nothing.
				got := planned()
				if len(got) != 2 || !got[0].Amount.Equal(amount) || !got[0].Date.Equal(utc(2026, 11, 25)) {
					t.Fatalf("after operation %d = %+v", i, got)
				}
			}
			// Next month, investing cash that was already there is no contribution.
			if _, err := investments.CreateOperation(ctx, conn, investments.OperationInput{
				AccountID: account.ID, PositionID: &position.ID, Kind: investments.OperationSell, OccurredOn: utc(2026, 10, 20), Amount: amount, Quantity: &amount,
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := investments.CreateOperation(ctx, conn, investments.OperationInput{
				AccountID: account.ID, PositionID: &position.ID, Kind: investments.OperationBuy, OccurredOn: utc(2026, 11, 3), Amount: amount, Quantity: &amount,
			}); err != nil {
				t.Fatal(err)
			}
			november, err := PlannedContributions(ctx, conn, utc(2026, 11, 4), date, utc(2026, 11, 4))
			if err != nil || len(november) != 2 || !november[0].Amount.Equal(amount) || !november[0].Date.Equal(utc(2026, 11, 25)) {
				t.Fatalf("after reinvesting = %+v, %v", november, err)
			}

			// An update without a day keeps it, and keeps the goal active.
			in.ContributionDay = nil
			if goal, err = Update(ctx, conn, goal.ID, in, time.UTC); err != nil || goal.ContributionDay != 25 || !goal.IsActive {
				t.Fatalf("updated = %+v, %v", goal, err)
			}
			in.TargetDate = nil
			if _, err = Update(ctx, conn, goal.ID, in, time.UTC); err != nil {
				t.Fatal(err)
			}
			if got := planned(); len(got) != 0 {
				t.Fatalf("undated goal planned %+v", got)
			}
		})
	}
}
