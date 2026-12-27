package timeline_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/greg0x46/julius/internal/recurrences"
	"github.com/greg0x46/julius/internal/reporting"
	"github.com/greg0x46/julius/internal/timeline"
)

// A day's balance does not depend on the window asked for: a window that ends
// before the reference day, or starts after it, still accounts for what moved
// between the two, without listing or totalling it.
func TestBuildSeriesWindowApartFromReferenceKeepsTheBalance(t *testing.T) {
	f := newFixture(t)
	account := f.addAccount("1000.00")
	ctx := context.Background()
	f.addTransaction(txn{AccountID: account, Amount: "-100.00", OccurredAt: date(t, "2026-08-10")})
	f.addTransaction(txn{AccountID: account, Amount: "-400.00", OccurredAt: date(t, "2026-09-10")})
	if _, err := recurrences.Create(ctx, f.conn, recurrences.Write{
		Name: "Aluguel", Kind: recurrences.KindExpense, Amount: decT(t, "300"), CategoryID: categorySupermercado,
		Cadence: recurrences.CadenceMonthly, DayOfMonth: 25, StartDate: date(t, "2026-09-01"), IsActive: true,
	}); err != nil {
		t.Fatal(err)
	}
	build := func(from, to string) timeline.Series {
		t.Helper()
		series, err := timeline.BuildSeries(ctx, f.conn, timeline.BuildParams{
			From: date(t, from), To: date(t, to), ReferenceDate: date(t, "2026-09-20"),
		})
		if err != nil {
			t.Fatal(err)
		}
		return series
	}
	whole := map[time.Time]string{}
	for _, p := range build("2026-08-01", "2026-10-31").Points {
		whole[p.Date] = p.Balance.String()
	}
	for _, tc := range []struct{ name, from, to, last string }{
		{"before the reference", "2026-08-01", "2026-08-31", "1400"},
		{"after the reference", "2026-10-01", "2026-10-31", "400"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			series := build(tc.from, tc.to)
			for _, p := range series.Points {
				if p.Balance.String() != whole[p.Date] {
					t.Fatalf("balance on %s = %s, want %s as in the wide window", p.Date.Format("2006-01-02"), p.Balance, whole[p.Date])
				}
			}
			if got := series.Points[len(series.Points)-1].Balance.String(); got != tc.last {
				t.Errorf("last balance = %s, want %s", got, tc.last)
			}
			if len(series.Entries) != 1 {
				t.Errorf("entries = %d, want only the window's own", len(series.Entries))
			}
		})
	}
}

// A movement between the window and the reference day that has no rate leaves
// the balance unknown, never silently short of it.
func TestBuildSeriesWindowApartFromReferenceNeedsTheRatesBetween(t *testing.T) {
	f := newFixture(t)
	account := f.addAccount("0")
	f.exec(`UPDATE financial_accounts SET currency_code = 'EUR' WHERE id = ?`, account)
	id := f.addTransaction(txn{AccountID: account, Amount: "-10.00", OccurredAt: date(t, "2099-03-10")})
	f.exec(`UPDATE financial_transactions SET currency_code = 'EUR' WHERE id = ?`, id)
	_, err := timeline.BuildSeries(context.Background(), f.conn, timeline.BuildParams{
		From: date(t, "2099-02-01"), To: date(t, "2099-02-28"), ReferenceDate: date(t, "2099-03-20"),
	})
	var incomplete *reporting.IncompleteError
	if !errors.As(err, &incomplete) || incomplete.Coverage.Missing != 1 {
		t.Fatalf("err = %v, want one missing rate", err)
	}
}
