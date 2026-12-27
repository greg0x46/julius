package timeline_test

import (
	"context"
	"testing"

	"github.com/greg0x46/julius/internal/recurrences"
	"github.com/greg0x46/julius/internal/timeline"
)

// A planned event dated before the reference day that no transaction realized
// moved no money, so reversing it out of today's balance would invent a past
// balance the account never had. The event itself stays listed.
func TestBuildSeriesUnrealizedPastEventDoesNotMoveThePastBalance(t *testing.T) {
	f := newFixture(t)
	f.addAccount("1000.00")
	ctx := context.Background()
	if _, err := recurrences.Create(ctx, f.conn, recurrences.Write{
		Name: "Aluguel", Kind: recurrences.KindExpense, Amount: decT(t, "300"), CategoryID: categorySupermercado,
		Cadence: recurrences.CadenceMonthly, DayOfMonth: 5, StartDate: date(t, "2026-08-01"), IsActive: true,
	}); err != nil {
		t.Fatal(err)
	}
	series, err := timeline.BuildSeries(ctx, f.conn, timeline.BuildParams{
		From: date(t, "2026-08-01"), To: date(t, "2026-10-31"), ReferenceDate: date(t, "2026-09-20"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(series.Entries) != 3 {
		t.Fatalf("entries = %d, want the 3 occurrences", len(series.Entries))
	}
	for _, p := range series.Points {
		want := "1000"
		if !p.Date.Before(date(t, "2026-10-05")) {
			want = "700"
		}
		if p.Balance.String() != want {
			t.Errorf("balance on %s = %s, want %s", p.Date.Format("2006-01-02"), p.Balance, want)
		}
	}
}
