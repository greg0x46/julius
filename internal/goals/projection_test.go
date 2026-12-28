package goals

import (
	"context"
	"sort"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/greg0x46/julius/internal/dates"
	"github.com/greg0x46/julius/internal/db/dbtest"
	"github.com/greg0x46/julius/internal/investments"
)

func d(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func utc(y int, m time.Month, day int) time.Time { return time.Date(y, m, day, 0, 0, 0, 0, time.UTC) }

func near(t *testing.T, label string, got, want, tolerance string) {
	t.Helper()
	if d(got).Sub(d(want)).Abs().GreaterThan(d(tolerance)) {
		t.Fatalf("%s = %s, want %s ± %s", label, got, want, tolerance)
	}
}

func wholeMonths(n int) horizon {
	return horizon{months: n, slots: n, span: decimal.NewFromInt(int64(n))}
}

func TestMonthsUntilCountsAPartialMonthAsAMonth(t *testing.T) {
	today := utc(2026, 10, 18)
	for target, want := range map[time.Time]int{
		utc(2026, 10, 18): 0,
		utc(2026, 10, 1):  0,
		utc(2026, 10, 19): 1,
		utc(2026, 11, 18): 1,
		utc(2026, 11, 19): 2,
		utc(2027, 10, 18): 12,
		utc(2027, 12, 31): 15,
	} {
		if got := monthsUntil(today, target); got != want {
			t.Errorf("monthsUntil(%s) = %d, want %d", target.Format("2006-01-02"), got, want)
		}
	}
	// From the 31st, the first step is the clamped Feb 28, not Mar 3.
	if got := monthsUntil(utc(2026, 1, 31), utc(2026, 3, 1)); got != 2 {
		t.Errorf("monthsUntil(Jan 31 → Mar 1) = %d, want 2", got)
	}
}

func TestMonthlyRateCompoundsThePeriodReturn(t *testing.T) {
	// 1% a month for a year, measured over 365 days (≈ 365.25 / 12 per month).
	got, ok := monthlyRate(d("0.126825030131969"), 365)
	if !ok {
		t.Fatal("rate unavailable")
	}
	near(t, "monthly", got.String(), "0.01", "0.0001")

	if zero, ok := monthlyRate(decimal.Zero, 200); !ok || !zero.IsZero() {
		t.Errorf("flat period = %s, %v", zero, ok)
	}
	if loss, ok := monthlyRate(d("-0.2"), 365); !ok || !loss.IsNegative() {
		t.Errorf("loss = %s, %v, want negative", loss, ok)
	}
	if _, ok := monthlyRate(d("-1"), 365); ok {
		t.Error("a total loss has no monthly rate")
	}
}

func TestProjectSolvesTheContributionThatReachesTheTarget(t *testing.T) {
	one := d("0.01")

	// Without appreciation the gap is split evenly.
	flat := project(d("1000"), d("2200"), nil, nil, monthSoFar{}, wholeMonths(12))
	if flat.Status != StatusBehind || flat.ProjectedValue.String() != "1000" || flat.RequiredMonthlyContribution.String() != "100" {
		t.Fatalf("flat = %+v", flat)
	}

	// 1000 a month at 1% for 12 months is 12682.50…; starting from zero, that
	// is the contribution that reaches it.
	grown := project(decimal.Zero, d("12682.503013196"), &one, nil, monthSoFar{}, wholeMonths(12))
	near(t, "contribution", grown.RequiredMonthlyContribution.String(), "1000", "0.001")

	// Appreciation alone is enough: nothing to contribute.
	easy := project(d("1000"), d("1100"), &one, nil, monthSoFar{}, wholeMonths(12))
	if easy.Status != StatusOnTrack || !easy.RequiredMonthlyContribution.IsZero() {
		t.Fatalf("easy = %+v", easy)
	}
	near(t, "projected", easy.ProjectedValue.String(), "1126.825", "0.001")
	near(t, "projected progress", easy.ProjectedProgress.String(), "1.0243", "0.0001")

	done := project(d("1500"), d("1000"), nil, nil, monthSoFar{}, wholeMonths(6))
	if done.Status != StatusReached || !done.RequiredMonthlyContribution.IsZero() {
		t.Fatalf("done = %+v", done)
	}
}

func TestProjectStatusComparesTheAverageContributionWithTheRequired(t *testing.T) {
	// 100 a month is required without appreciation.
	for average, want := range map[string]Status{
		"99.99": StatusBehind, "100": StatusOnTrack, "150": StatusOnTrack, "0": StatusBehind, "-50": StatusBehind,
	} {
		avg := d(average)
		p := project(d("1000"), d("2200"), nil, &avg, monthSoFar{}, wholeMonths(12))
		if p.Status != want || p.RequiredMonthlyContribution.String() != "100" || !p.AverageMonthlyContribution.Equal(avg) {
			t.Errorf("average %s: %+v, want %s", average, p, want)
		}
	}
	// Nothing is required when appreciation is enough, whatever the average.
	one, withdrawing := d("0.01"), d("-50")
	if p := project(d("1000"), d("1100"), &one, &withdrawing, monthSoFar{}, wholeMonths(12)); p.Status != StatusOnTrack {
		t.Errorf("status = %s, want on_track", p.Status)
	}
}

// averageContribution buys (or, when negative, sells) one position on each day
// and returns the projection of a goal a year from today.
func averageContribution(t *testing.T, today time.Time, flows map[time.Time]string, target string) *Projection {
	t.Helper()
	conn := dbtest.OpenSQLite(t)
	ctx := context.Background()
	now = func() time.Time { return today }
	t.Cleanup(func() { now = time.Now })

	account, err := investments.CreateAccount(ctx, conn, investments.AccountInput{Name: "Corretora"})
	if err != nil {
		t.Fatal(err)
	}
	position, err := investments.CreatePosition(ctx, conn, investments.PositionInput{AccountID: account.ID, Name: "CDB", AssetType: "Renda fixa"})
	if err != nil {
		t.Fatal(err)
	}
	record := func(in investments.OperationInput) {
		t.Helper()
		in.AccountID = account.ID
		if _, err := investments.CreateOperation(ctx, conn, in); err != nil {
			t.Fatal(err)
		}
	}
	days := make([]time.Time, 0, len(flows))
	for day := range flows {
		days = append(days, day)
	}
	sort.Slice(days, func(i, j int) bool { return days[i].Before(days[j]) })
	for _, day := range days {
		amount := d(flows[day])
		units := amount.Abs()
		if amount.IsPositive() {
			record(investments.OperationInput{Kind: investments.OperationDeposit, OccurredOn: day, Amount: units})
			record(investments.OperationInput{PositionID: &position.ID, Kind: investments.OperationBuy, OccurredOn: day, Amount: units, Quantity: &units})
		} else {
			record(investments.OperationInput{PositionID: &position.ID, Kind: investments.OperationSell, OccurredOn: day, Amount: units, Quantity: &units})
			record(investments.OperationInput{Kind: investments.OperationWithdrawal, OccurredOn: day, Amount: units})
		}
	}
	date := dates.AddMonths(today, 12)
	goal, err := Create(ctx, conn, Input{Name: "Reserva", Metric: MetricInvestedValue, TargetAmount: d(target), TargetDate: &date}, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if goal.Projection == nil || goal.Projection.AverageMonthlyContribution == nil || goal.Projection.AverageContributionPartial {
		t.Fatalf("projection = %+v", goal.Projection)
	}
	return goal.Projection
}

func TestAverageContributionIsNetOfWithdrawals(t *testing.T) {
	p := averageContribution(t, utc(2026, 10, 18), map[time.Time]string{
		utc(2026, 5, 20): "1000", utc(2026, 8, 1): "-400",
	}, "5000")
	// 600 net over the five months back to May 18.
	near(t, "average", p.AverageMonthlyContribution.String(), "120", "0")
}

func TestAverageContributionIsNeverNegative(t *testing.T) {
	p := averageContribution(t, utc(2026, 10, 18), map[time.Time]string{
		utc(2025, 1, 10): "1000", utc(2026, 8, 1): "-400",
	}, "5000")
	if !p.AverageMonthlyContribution.IsZero() || p.Status != StatusBehind {
		t.Fatalf("projection = %+v, want a zero average, behind", p)
	}
}

func TestAverageContributionOfASteadyDepositIsTheDeposit(t *testing.T) {
	monthly := func(first time.Time, n int) map[time.Time]string {
		flows := map[time.Time]string{}
		for i := 0; i < n; i++ {
			flows[dates.AddMonths(first, i)] = "1000"
		}
		return flows
	}
	for name, tc := range map[string]struct {
		today time.Time
		flows map[time.Time]string
	}{
		"over a year":              {utc(2026, 12, 22), monthly(utc(2025, 6, 5), 19)},
		"over a year, due today":   {utc(2026, 12, 22), monthly(utc(2025, 6, 22), 19)},
		"two deposits, short span": {utc(2026, 12, 22), map[time.Time]string{utc(2026, 11, 21): "1000", utc(2026, 12, 22): "1000"}},
	} {
		t.Run(name, func(t *testing.T) {
			p := averageContribution(t, tc.today, tc.flows, "100000")
			near(t, "average", p.AverageMonthlyContribution.String(), "1000", "0")
		})
	}
}

func TestProjectWithDepreciationRecoversTheTarget(t *testing.T) {
	loss := d("-0.01")
	target := d("1000")
	p := project(d("900"), target, &loss, nil, monthSoFar{}, wholeMonths(12))
	if p.Status != StatusBehind || !p.RequiredMonthlyContribution.IsPositive() {
		t.Fatalf("p = %+v", p)
	}
	// Replaying the deposits month by month lands on the target.
	value := d("900")
	for i := 0; i < 12; i++ {
		value = value.Mul(d("0.99")).Add(p.RequiredMonthlyContribution)
	}
	near(t, "replayed value", value.String(), "1000", "0.001")
}

func TestProjectionFollowsTheMeasuredReturn(t *testing.T) {
	conn := dbtest.OpenSQLite(t)
	ctx := context.Background()
	now = func() time.Time { return utc(2026, 10, 18) }
	t.Cleanup(func() { now = time.Now })

	account, err := investments.CreateAccount(ctx, conn, investments.AccountInput{Name: "Corretora"})
	if err != nil {
		t.Fatal(err)
	}
	initial := d("1000")
	position, err := investments.CreatePosition(ctx, conn, investments.PositionInput{
		AccountID: account.ID, Name: "CDB", AssetType: "Renda fixa", InitialValue: &initial,
		OccurredOn: utc(2026, 1, 1),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := investments.CreateOperation(ctx, conn, investments.OperationInput{
		AccountID: account.ID, PositionID: &position.ID, Kind: investments.OperationValuation,
		OccurredOn: utc(2026, 10, 1), Amount: d("1200"),
	}); err != nil {
		t.Fatal(err)
	}

	date := utc(2027, 10, 18)
	goal, err := Create(ctx, conn, Input{Name: "Reserva", Metric: MetricInvestedValue, TargetAmount: d("3000"), TargetDate: &date}, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	p := goal.Projection
	if p == nil || p.Status != StatusBehind || p.MonthsRemaining != 12 || p.MonthlyReturn == nil || p.ReturnFrom == nil {
		t.Fatalf("projection = %+v", p)
	}
	// 20% since 2026-01-01 (290 days) is ≈ 1.9% a month.
	near(t, "monthly return", p.MonthlyReturn.String(), "0.0193", "0.0005")
	// The initial balance was already held: it is not a contribution.
	if p.AverageMonthlyContribution == nil || !p.AverageMonthlyContribution.IsZero() {
		t.Fatalf("average contribution = %v, want 0", p.AverageMonthlyContribution)
	}
	if !p.ReturnFrom.Equal(utc(2026, 1, 1)) || p.ReturnPartial {
		t.Fatalf("basis = %v partial=%v", p.ReturnFrom, p.ReturnPartial)
	}
	if p.ProjectedValue.LessThan(d("1400")) || !p.RequiredMonthlyContribution.IsPositive() {
		t.Fatalf("projection = %+v", p)
	}
	// Contributing the required amount at the measured rate reaches the target.
	value := goal.CurrentValue
	for i := 0; i < p.MonthsRemaining; i++ {
		amount := p.RequiredMonthlyContribution
		if i == 0 {
			amount = p.MissingThisMonth // fixed before October's appreciation
		}
		value = value.Mul(d("1").Add(*p.MonthlyReturn)).Add(amount)
	}
	// (appreciation accrues by the day; twelve months are 365 of 365.25 days).
	near(t, "replayed value", value.String(), "3000", "0.5")

	// No date, no projection; a past date has nothing left to project.
	if g, err := Create(ctx, conn, Input{Name: "Sem data", Metric: MetricInvestedValue, TargetAmount: d("3000")}, time.UTC); err != nil || g.Projection != nil {
		t.Fatalf("undated = %+v, %v", g.Projection, err)
	}
	past := utc(2026, 9, 1)
	if g, err := Create(ctx, conn, Input{Name: "Vencida", Metric: MetricInvestedValue, TargetAmount: d("3000"), TargetDate: &past}, time.UTC); err != nil || g.Projection != nil {
		t.Fatalf("past = %+v, %v", g.Projection, err)
	}
}

func TestProjectionAssumesNoAppreciationWithoutHistory(t *testing.T) {
	conn := dbtest.OpenSQLite(t)
	ctx := context.Background()
	now = func() time.Time { return utc(2026, 10, 18) }
	t.Cleanup(func() { now = time.Now })

	date := utc(2027, 10, 18)
	goal, err := Create(ctx, conn, Input{Name: "Reserva", Metric: MetricInvestedValue, TargetAmount: d("1200"), TargetDate: &date}, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	p := goal.Projection
	if p == nil || p.MonthlyReturn != nil || p.ReturnFrom != nil || p.AverageMonthlyContribution != nil || p.RequiredMonthlyContribution.String() != "100" {
		t.Fatalf("projection = %+v", p)
	}
}

// "Today" is the calendar day in the caller's zone, not in the process zone:
// at 23:30 in Sao Paulo it is already the next day in UTC.
func TestProjectionTodayFollowsTheCalendarZone(t *testing.T) {
	conn := dbtest.OpenSQLite(t)
	ctx := context.Background()
	now = func() time.Time { return time.Date(2026, 10, 18, 2, 30, 0, 0, time.UTC) }
	t.Cleanup(func() { now = time.Now })
	sao, err := time.LoadLocation("America/Sao_Paulo")
	if err != nil {
		t.Fatal(err)
	}

	date := utc(2026, 10, 18)
	for _, tc := range []struct {
		loc    *time.Location
		months int // 0 means the target is today: nothing left to project
	}{{sao, 1}, {time.UTC, 0}} {
		goal, err := Create(ctx, conn, Input{Name: "Reserva " + tc.loc.String(), Metric: MetricInvestedValue, TargetAmount: d("1200"), TargetDate: &date}, tc.loc)
		if err != nil {
			t.Fatal(err)
		}
		if tc.months == 0 {
			if goal.Projection != nil {
				t.Errorf("%s: projection = %+v, want none", tc.loc, goal.Projection)
			}
			continue
		}
		if goal.Projection == nil || goal.Projection.MonthsRemaining != tc.months {
			t.Errorf("%s: projection = %+v, want %d month", tc.loc, goal.Projection, tc.months)
		}
	}
}
