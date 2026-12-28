package timeline_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/greg0x46/julius/internal/db"
	"github.com/greg0x46/julius/internal/goals"
	"github.com/greg0x46/julius/internal/investments"
	"github.com/greg0x46/julius/internal/timeline"
	"github.com/shopspring/decimal"
)

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("offline test")
}

// withoutRateProvider makes every rate not stored unavailable, off the network.
func withoutRateProvider(t *testing.T) {
	t.Helper()
	previous := http.DefaultTransport
	http.DefaultTransport = failingTransport{}
	t.Cleanup(func() { http.DefaultTransport = previous })
}

func TestActiveGoalContributionIsAProjectedCost(t *testing.T) {
	withoutRateProvider(t)
	f := newFixture(t)
	bankID := f.addAccount("5000")
	ctx := context.Background()
	target, day := date(t, "2026-11-30"), 20
	goal, err := goals.Create(ctx, f.conn, goals.Input{
		Name: "Reserva", Metric: goals.MetricInvestedValue, TargetAmount: decimal.RequireFromString("3000"),
		TargetDate: &target, ContributionDay: &day,
	}, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := goals.SetActive(ctx, f.conn, goal.ID, true, time.UTC); err != nil {
		t.Fatal(err)
	}
	params := timeline.BuildParams{From: date(t, "2026-09-01"), To: date(t, "2026-09-30"), ReferenceDate: date(t, "2026-09-17")}
	build := func() timeline.Series {
		t.Helper()
		series, err := timeline.BuildSeries(ctx, f.conn, params)
		if err != nil {
			t.Fatal(err)
		}
		return series
	}
	series := build()
	if series.StartingBalance.String() != "5000" || series.Points[18].Balance.String() != "5000" ||
		series.Points[19].Balance.String() != "4000" || series.Points[29].Balance.String() != "4000" {
		t.Fatalf("curve = %+v", series.Points[17:])
	}
	if series.Projected.Expense.String() != "1000" || !series.Realized.Expense.IsZero() {
		t.Fatalf("projected = %+v, realized = %+v", series.Projected, series.Realized)
	}

	// The cash walked before a later window opens includes it too.
	params.From, params.To = date(t, "2026-10-01"), date(t, "2026-10-31")
	if later := build(); later.Points[0].Balance.String() != "4000" || later.Points[30].Balance.String() != "3000" {
		t.Fatalf("october = %+v", later.Points)
	}

	params.AccountIDs = []string{bankID}
	if filtered := build(); len(filtered.Entries) != 0 {
		t.Fatalf("account filter leaked the goal: %+v", filtered.Entries)
	}

	// A holding without a rate leaves the contribution out, disclosed.
	params.AccountIDs = nil
	now := db.FormatTime(time.Now())
	f.exec(`INSERT INTO financial_investments (
			id, source_id, external_id, investment_type, name, balance, currency_code,
			current_raw_import_id, normalized_hash, created_at, updated_at
		) VALUES ('fx', ?, 'fx', 'FIXED_INCOME', 'Sem cotação', '10', 'XXX', ?, 'hash', ?, ?)`, f.sourceID, f.rawImportID, now, now)
	if unrated := build(); !unrated.GoalContributionUnavailable || len(unrated.Entries) != 0 {
		t.Fatalf("unrated = %v, %+v", unrated.GoalContributionUnavailable, unrated.Entries)
	}
}

// An operation dated ahead leaves the plan as it is until its day. Only money a
// bank transaction already stands for is taken out of it.
func TestOperationsDatedAheadDoNotHideTheContribution(t *testing.T) {
	f := newFixture(t)
	bankID := f.addAccount("5000")
	ctx := context.Background()
	target := date(t, "2026-11-30")
	goal, err := goals.Create(ctx, f.conn, goals.Input{Name: "Reserva", Metric: goals.MetricInvestedValue, TargetAmount: decimal.RequireFromString("3000"), TargetDate: &target}, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := goals.SetActive(ctx, f.conn, goal.ID, true, time.UTC); err != nil {
		t.Fatal(err)
	}
	account, err := investments.CreateAccount(ctx, f.conn, investments.AccountInput{Name: "Corretora"})
	if err != nil {
		t.Fatal(err)
	}
	operate := func(kind investments.OperationKind, on, amount string) string {
		t.Helper()
		op, err := investments.CreateOperation(ctx, f.conn, investments.OperationInput{
			AccountID: account.ID, Kind: kind, OccurredOn: date(t, on), Amount: decimal.RequireFromString(amount),
		})
		if err != nil {
			t.Fatal(err)
		}
		return op.ID
	}
	check := func(label, on29, on30, october string) {
		t.Helper()
		series, err := timeline.BuildSeries(ctx, f.conn, timeline.BuildParams{From: date(t, "2026-09-01"), To: date(t, "2026-10-31"), ReferenceDate: date(t, "2026-09-02")})
		if err != nil {
			t.Fatal(err)
		}
		for day, want := range map[int]string{28: on29, 29: on30, 60: october} {
			if got := series.Points[day].Balance.String(); got != want {
				t.Fatalf("%s: %s = %s, want %s", label, series.Points[day].Date.Format(time.DateOnly), got, want)
			}
		}
	}
	check("nothing recorded", "5000", "4000", "3000")
	deposit := operate(investments.OperationDeposit, "2026-09-25", "1000")
	operate(investments.OperationDeposit, "2026-10-05", "1000")
	operate(investments.OperationWithdrawal, "2026-10-06", "800")
	operate(investments.OperationDeposit, "2026-10-07", "800")
	check("recorded ahead", "5000", "4000", "3000")

	// 400 of it is a bank transaction already; the other 600 is still to leave.
	bank := f.addTransaction(txn{AccountID: bankID, Amount: "-400", OccurredAt: date(t, "2026-09-25")})
	f.exec(`INSERT INTO investment_reconciliations (id, operation_id, financial_transaction_id, amount, created_at) VALUES (?, ?, ?, '400', ?)`,
		deposit, deposit, bank, db.FormatTime(time.Now()))
	check("partly linked", "4600", "4000", "3000")
}

// Everything still to happen is after a past window: it neither changes nor
// says a contribution is missing.
func TestAPastWindowHasNoGoalContribution(t *testing.T) {
	withoutRateProvider(t)
	f := newFixture(t)
	f.addAccount("5000")
	ctx := context.Background()
	target := date(t, "2026-11-30")
	goal, err := goals.Create(ctx, f.conn, goals.Input{Name: "Reserva", Metric: goals.MetricInvestedValue, TargetAmount: decimal.RequireFromString("3000"), TargetDate: &target}, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	past := timeline.BuildParams{From: date(t, "2026-08-01"), To: date(t, "2026-08-31"), ReferenceDate: date(t, "2026-09-30")}
	before, err := timeline.BuildSeries(ctx, f.conn, past)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := goals.SetActive(ctx, f.conn, goal.ID, true, time.UTC); err != nil {
		t.Fatal(err)
	}
	now := db.FormatTime(time.Now())
	f.exec(`INSERT INTO financial_investments (
			id, source_id, external_id, investment_type, name, balance, currency_code,
			current_raw_import_id, normalized_hash, created_at, updated_at
		) VALUES ('fx', ?, 'fx', 'FIXED_INCOME', 'Sem cotação', '10', 'XXX', ?, 'hash', ?, ?)`, f.sourceID, f.rawImportID, now, now)
	after, err := timeline.BuildSeries(ctx, f.conn, past)
	if err != nil {
		t.Fatal(err)
	}
	if after.GoalContributionUnavailable || len(after.Entries) != 0 || !after.Points[30].Balance.Equal(before.Points[30].Balance) {
		t.Fatalf("past window = %v, %+v, %s", after.GoalContributionUnavailable, after.Entries, after.Points[30].Balance)
	}
}
