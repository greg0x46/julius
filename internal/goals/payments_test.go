package goals

import (
	"context"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/greg0x46/julius/internal/db"
	"github.com/greg0x46/julius/internal/db/dbtest"
	"github.com/greg0x46/julius/internal/investments"
)

// A currency that falls after the month was paid is a price fall too, for what
// was held and for what was paid in it.
func TestACurrencyFallDoesNotReopenAPaidMonth(t *testing.T) {
	for _, backend := range dbtest.Backends() {
		t.Run(backend.Name, func(t *testing.T) {
			conn := backend.Open(t)
			exec := func(query string, args ...any) {
				t.Helper()
				if _, err := conn.Exec(query, args...); err != nil {
					t.Fatalf("%.50s: %v", query, err)
				}
			}
			stamp := db.FormatTime(time.Now())
			exec(`INSERT INTO data_sources (id, provider, external_item_id, created_at, updated_at) VALUES ('00000000-0000-4000-8000-000000000001', 'pluggy', 'i', ?, ?)`, stamp, stamp)
			exec(`INSERT INTO sync_runs (id, source_id, status, started_at, finished_at) VALUES ('00000000-0000-4000-8000-000000000002', '00000000-0000-4000-8000-000000000001', 'completed', ?, ?)`, stamp, stamp)
			exec(`INSERT INTO raw_imports (id, sync_run_id, source_id, scope, page_sequence, request_attempt, request_method, request_path, http_status, response_headers, payload, payload_sha256, received_at)
				VALUES ('00000000-0000-4000-8000-000000000003', '00000000-0000-4000-8000-000000000002', '00000000-0000-4000-8000-000000000001', 'investments', 1, 1, 'GET', '/x', 200, '{}', ?, 'sha', ?)`, []byte{0}, stamp)
			exec(`INSERT INTO financial_investments (id, source_id, external_id, name, code, investment_type, currency_code, balance, quantity, current_raw_import_id, normalized_hash, created_at, updated_at)
				VALUES ('00000000-0000-4000-8000-000000000004', '00000000-0000-4000-8000-000000000001', 'usd', 'USDX', 'USDX', 'EQUITY', 'USD', '4000', '40', '00000000-0000-4000-8000-000000000003', 'h', ?, ?)`, stamp, stamp)
			exec(`INSERT INTO financial_investment_transactions (id, source_id, investment_id, external_id, movement_type, direction, quantity, amount, occurred_at, current_raw_import_id, normalized_hash, created_at, updated_at)
				VALUES ('00000000-0000-4000-8000-000000000005', '00000000-0000-4000-8000-000000000001', '00000000-0000-4000-8000-000000000004', 'm', 'BUY', 'inflow', '40', '4000', ?, '00000000-0000-4000-8000-000000000003', 'h', ?, ?)`, db.FormatTime(utc(2025, 1, 5)), stamp, stamp)
			if err := investments.EnsureIntegratedAccounts(context.Background(), conn); err != nil {
				t.Fatal(err)
			}
			code, kind, currency, quantity, amount := "USDX", "EQUITY", "USD", d("40"), d("4000")
			for on := utc(2025, 9, 25); on.Before(utc(2026, 10, 25)); on = on.AddDate(0, 0, 5) {
				asOf := on.Add(15 * time.Hour)
				if err := investments.RecordSyncedQuotes(context.Background(), conn, investments.SyncedHolding{
					ExternalID: "usd", Name: &code, Code: &code, InvestmentType: &kind, CurrencyCode: &currency, Quantity: &quantity, Amount: &amount, AsOfDate: &asOf,
				}, nil); err != nil {
					t.Fatal(err)
				}
			}
			// The current value is read at the rate of the real day.
			rate := func(from, to time.Time, value string) {
				t.Helper()
				days := []time.Time{time.Now().UTC(), time.Now().UTC().AddDate(0, 0, -1), time.Now().UTC().AddDate(0, 0, 1)}
				for on := from; !on.After(to); on = on.AddDate(0, 0, 1) {
					days = append(days, on)
				}
				for _, on := range days {
					day := on.Format(time.DateOnly)
					exec(`DELETE FROM exchange_rates WHERE as_of = ?`, day)
					exec(`INSERT INTO exchange_rates VALUES ('USD', 'BRL', ?, ?, ?, 'bcb', ?)`, day, day, value, db.FormatTime(time.Now()))
				}
			}
			rate(utc(2026, 9, 28), utc(2026, 10, 9), "5.5")
			_, planned := fundedGoal(t, conn, "110000", utc(2027, 7, 31))
			before := planned(utc(2026, 10, 4))
			// October is paid in dollars, at the day's rate.
			units := before[0].Amount.DivRound(d("550"), 8)
			exec(`INSERT INTO financial_investment_transactions (id, source_id, investment_id, external_id, movement_type, direction, quantity, amount, occurred_at, current_raw_import_id, normalized_hash, created_at, updated_at)
				VALUES ('00000000-0000-4000-8000-000000000006', '00000000-0000-4000-8000-000000000001', '00000000-0000-4000-8000-000000000004', 'p', 'BUY', 'inflow', ?, ?, ?, '00000000-0000-4000-8000-000000000003', 'h', ?, ?)`,
				units.String(), units.Mul(d("100")).String(), db.FormatTime(utc(2026, 10, 5)), stamp, stamp)
			exec(`UPDATE financial_investments SET quantity = ?, balance = ? WHERE external_id = 'usd'`, units.Add(d("40")).String(), units.Add(d("40")).Mul(d("100")).String())
			rate(utc(2026, 10, 10), utc(2026, 10, 25), "4.5")
			got := planned(utc(2026, 10, 20))
			if before[0].Date.Month() != time.October || got[0].Date.Month() != time.November || !got[0].Amount.GreaterThan(before[1].Amount) {
				t.Fatalf("paid = %+v, before = %+v", got[0], before[:2])
			}
		})
	}
}

// The opening rebuilt from today's figures is the value the month began with.
func TestTheMonthOpeningIsTheValueOfThatDay(t *testing.T) {
	ctx, conn := context.Background(), dbtest.OpenSQLite(t)
	operate, _ := fundedGoal(t, conn, "110000", utc(2027, 7, 31))
	operate(investments.OperationDeposit, utc(2026, 9, 30), "250")
	value := func() decimal.Decimal {
		t.Helper()
		f, err := readFigures(ctx, conn)
		if err != nil {
			t.Fatal(err)
		}
		return metrics[MetricInvestedValue](f)
	}
	began := value()
	operate(investments.OperationDeposit, utc(2026, 10, 1), "1000")
	operate(investments.OperationIncome, utc(2026, 10, 3), "70")
	operate(investments.OperationFee, utc(2026, 10, 4), "20")
	operate(investments.OperationValuation, utc(2026, 10, 6), "51000")
	operate(investments.OperationWithdrawal, utc(2026, 10, 9), "300")
	operate(investments.OperationValuation, utc(2026, 10, 10), "48000")
	operate(investments.OperationDeposit, utc(2026, 10, 20), "5000")
	est, err := estimateReturn(ctx, conn, utc(2026, 10, 12))
	if err != nil {
		t.Fatal(err)
	}
	if got := est.opening.value; !got.Equal(began) || !est.opening.day.Equal(utc(2026, 9, 30)) {
		t.Errorf("opening = %s on %s, want %s", got, est.opening.day, began)
	}
	if !est.ThisMonth.Equal(d("700")) || !est.ahead.Equal(d("5000")) || est.opening.monthly == nil {
		t.Errorf("month = %s, ahead = %s, return = %v", est.ThisMonth, est.ahead, est.opening.monthly)
	}
}
