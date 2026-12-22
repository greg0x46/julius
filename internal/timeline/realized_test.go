package timeline_test

import (
	"context"
	"testing"
	"time"

	"github.com/greg0x46/julius/internal/db"
	"github.com/greg0x46/julius/internal/money"
	"github.com/greg0x46/julius/internal/settings"
	"github.com/greg0x46/julius/internal/timeline"
	"github.com/greg0x46/julius/internal/transactions"
)

// Analysis and the transactions page must show the same period totals, and
// planned events stay apart from them.
func TestRealizedMatchesTransactionsQueryAndExcludesProjected(t *testing.T) {
	for _, basis := range []string{settings.PeriodBasisOccurredAt, settings.PeriodBasisPaidAt} {
		t.Run(basis, func(t *testing.T) {
			f := newFixture(t)
			f.exec(`INSERT INTO settings (key, value, is_encrypted, updated_at) VALUES (?, ?, FALSE, ?)`,
				settings.KeyTransactionsPeriodBasis, basis, db.FormatTime(time.Now()))
			bank, card := f.addAccount("1000.00"), f.addCreditCardAccount("0")
			f.addBillWithClosing(card, "july", "2026-07-02", "2026-07-09")
			f.addTransaction(txn{AccountID: bank, Amount: "500.00", OccurredAt: date(t, "2026-07-03").Add(12 * time.Hour)})
			// Before closing, after closing, and in the next cycle.
			f.addTransaction(txn{AccountID: card, Amount: "-11.00", OccurredAt: date(t, "2026-07-01").Add(12 * time.Hour)})
			f.addTransaction(txn{AccountID: card, Amount: "-22.00", OccurredAt: date(t, "2026-07-05").Add(12 * time.Hour)})
			f.addTransaction(txn{AccountID: card, Amount: "-44.00", OccurredAt: date(t, "2026-08-04").Add(12 * time.Hour)})
			reconcilableCommitment(t, f)

			sawProjected := false
			spent := decT(t, "0")
			for _, month := range [][2]string{{"2026-07-01", "2026-07-31"}, {"2026-08-01", "2026-08-31"}, {"2026-09-01", "2026-09-30"}} {
				from, to := date(t, month[0]), date(t, month[1])
				series, err := timeline.BuildSeries(context.Background(), f.conn, timeline.BuildParams{
					Timezone: "America/Sao_Paulo", From: from, To: to, ReferenceDate: date(t, "2026-07-10"),
				})
				if err != nil {
					t.Fatal(err)
				}
				list, err := transactions.Query(context.Background(), f.conn, transactions.QueryRequest{
					Timezone: "America/Sao_Paulo", GroupBy: money.GroupNone, Page: 1, PageSize: 50,
					Filters: transactions.Filters{
						DateFrom: &money.Date{Year: from.Year(), Month: from.Month(), Day: from.Day()},
						DateTo:   &money.Date{Year: to.Year(), Month: to.Month(), Day: to.Day()},
					},
				})
				if err != nil {
					t.Fatal(err)
				}
				got, want := series.Realized, list.Reporting.Totals
				if !got.Income.Equal(decT(t, want.Inflow)) || !got.Expense.Equal(decT(t, want.Outflow)) {
					t.Errorf("%s realized = +%s -%s, transactions = +%s -%s", month[0], got.Income, got.Expense, want.Inflow, want.Outflow)
				}
				spent = spent.Add(got.Expense)
				projected := series.Projected.Income.Add(series.Projected.Expense)
				sawProjected = sawProjected || projected.IsPositive()
				if basis == settings.PeriodBasisPaidAt {
					total := timeline.TotalsForPeriod(series)
					if !total.Result.Equal(got.Result.Add(series.Projected.Result)) {
						t.Errorf("%s total %s != realized %s + projected %s", month[0], total.Result, got.Result, series.Projected.Result)
					}
				}
			}
			if !spent.Equal(decT(t, "77")) {
				t.Errorf("spent over the three months = %s, want every purchase once (77)", spent)
			}
			if !sawProjected {
				t.Error("fixture commitment never projected")
			}
		})
	}
}
