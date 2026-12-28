package goals

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/greg0x46/julius/internal/db"
	"github.com/greg0x46/julius/internal/db/dbtest"
	"github.com/greg0x46/julius/internal/investments"
)

// syncedHolding stores a provider holding; its sync records a day's gross value
// and, as the provider states it, the balance net of taxes.
type syncedHolding struct {
	t        *testing.T
	conn     *sql.DB
	kind     string
	quantity decimal.Decimal
	original *decimal.Decimal
}

const (
	testSource  = "00000000-0000-4000-8000-0000000000a1"
	testRun     = "00000000-0000-4000-8000-0000000000a2"
	testRaw     = "00000000-0000-4000-8000-0000000000a3"
	testHolding = "00000000-0000-4000-8000-0000000000a4"
)

func (h syncedHolding) exec(query string, args ...any) {
	h.t.Helper()
	if _, err := h.conn.Exec(query, args...); err != nil {
		h.t.Fatalf("%.50s: %v", query, err)
	}
}

func newSyncedHolding(t *testing.T, conn *sql.DB, kind, quantity string, boughtOn *time.Time, cost string) syncedHolding {
	t.Helper()
	h := syncedHolding{t: t, conn: conn, kind: kind, quantity: d(quantity)}
	stamp := db.FormatTime(time.Now())
	h.exec(`INSERT INTO data_sources (id, provider, external_item_id, created_at, updated_at) VALUES (?, 'pluggy', 'i', ?, ?)`, testSource, stamp, stamp)
	h.exec(`INSERT INTO sync_runs (id, source_id, status, started_at, finished_at) VALUES (?, ?, 'completed', ?, ?)`, testRun, testSource, stamp, stamp)
	h.exec(`INSERT INTO raw_imports (id, sync_run_id, source_id, scope, page_sequence, request_attempt, request_method, request_path, http_status, response_headers, payload, payload_sha256, received_at)
		VALUES (?, ?, ?, 'investments', 1, 1, 'GET', '/x', 200, '{}', ?, 'sha', ?)`, testRaw, testRun, testSource, []byte{0}, stamp)
	h.exec(`INSERT INTO financial_investments (id, source_id, external_id, name, code, investment_type, currency_code, balance, quantity, current_raw_import_id, normalized_hash, created_at, updated_at)
		VALUES (?, ?, 'h', 'HELD', 'HELD', ?, 'BRL', ?, ?, ?, 'h', ?, ?)`, testHolding, testSource, kind, cost, quantity, testRaw, stamp, stamp)
	if boughtOn != nil {
		h.exec(`INSERT INTO financial_investment_transactions (id, source_id, investment_id, external_id, movement_type, direction, quantity, amount, occurred_at, current_raw_import_id, normalized_hash, created_at, updated_at)
			VALUES (?, ?, ?, 'm', 'BUY', 'inflow', ?, ?, ?, ?, 'h', ?, ?)`, testRun, testSource, testHolding, quantity, cost, db.FormatTime(*boughtOn), testRaw, stamp, stamp)
	}
	if err := investments.EnsureIntegratedAccounts(context.Background(), conn); err != nil {
		t.Fatal(err)
	}
	return h
}

func (h syncedHolding) quote(on time.Time, amount decimal.Decimal) {
	h.t.Helper()
	code, currency, asOf := "HELD", "BRL", on.Add(15*time.Hour)
	if err := investments.RecordSyncedQuotes(context.Background(), h.conn, investments.SyncedHolding{
		ExternalID: "h", Name: &code, Code: &code, InvestmentType: &h.kind, CurrencyCode: &currency, Quantity: &h.quantity, Amount: &amount, AsOfDate: &asOf,
	}, nil); err != nil {
		h.t.Fatal(err)
	}
}

func (h syncedHolding) sync(on time.Time, amount decimal.Decimal) {
	h.t.Helper()
	h.quote(on, amount)
	balance := amount
	var original any
	if h.original != nil {
		balance, original = amount.Sub(amount.Sub(*h.original).Mul(d("0.2"))).Round(2), h.original.String()
	}
	h.exec(`UPDATE financial_investments SET amount = ?, amount_original = ?, balance = ?`, amount.String(), original, balance.String())
}

// What a synced holding does after the month began, or how its balance is
// stated, leaves the month's amount alone.
func TestSyncedHoldingsDoNotMoveTheMonthsAmount(t *testing.T) {
	bought, start := utc(2025, 9, 1), utc(2025, 9, 1)
	flat := func(h syncedHolding) {
		for on := start; !on.After(utc(2026, 10, 1)); on = on.AddDate(0, 0, 3) {
			h.sync(on, d("100000"))
		}
		h.sync(utc(2026, 10, 1), d("100000"))
	}
	for _, backend := range dbtest.Backends() {
		for name, tc := range map[string]struct {
			kind   string
			bought *time.Time
			taxed  bool
			before func(syncedHolding)
			on     func(syncedHolding, time.Time)
		}{
			"taxed fixed income": {"FIXED_INCOME", &bought, true, func(h syncedHolding) {
				for on := start; !on.After(utc(2026, 10, 1)); on = on.AddDate(0, 0, 1) {
					h.sync(on, d("100000").Add(d("33").Mul(decimal.NewFromInt(int64(daysBetween(start, on))))))
				}
			}, func(h syncedHolding, on time.Time) {
				h.sync(on, d("100000").Add(d("33").Mul(decimal.NewFromInt(int64(daysBetween(start, on))))))
			}},
			"sync stopped after a fall": {"EQUITY", &bought, false, flat, func(h syncedHolding, on time.Time) {
				if on.Day() == 6 {
					h.sync(on, d("95000"))
				}
			}},
			"quoted after the last balance": {"EQUITY", &bought, false, flat, func(h syncedHolding, on time.Time) {
				h.quote(on, d("102000"))
			}},
			"a fall after a gap without quotes": {"FIXED_INCOME", &bought, false, flat, func(h syncedHolding, on time.Time) {
				if on.Day() == 20 {
					h.sync(on, d("90000"))
				}
			}},
			"connected without movements": {"EQUITY", nil, false, func(h syncedHolding) { h.sync(utc(2026, 10, 1), d("100000")) },
				func(h syncedHolding, on time.Time) { h.sync(on, d("96000")) }},
		} {
			t.Run(backend.Name+"/"+name, func(t *testing.T) {
				conn := backend.Open(t)
				h := newSyncedHolding(t, conn, tc.kind, "1000", tc.bought, "100000")
				if tc.taxed {
					original := d("100000")
					h.original = &original
				}
				tc.before(h)
				operate, planned := fundedGoal(t, conn, "180000", utc(2026, 12, 31))
				first := planned(utc(2026, 10, 1))[0]
				for day := 2; day <= 31; day++ {
					on := utc(2026, 10, day)
					tc.on(h, on)
					got := planned(on)[0]
					if day < 15 {
						if got.Date.Month() != time.October || got.Amount.Sub(first.Amount).Abs().GreaterThan(d("0.05")) {
							t.Fatalf("day %d asks %s on %s, the 1st asked %s", day, got.Amount, got.Date.Format(time.DateOnly), first.Amount)
						}
					} else if got.Date.Month() != time.November {
						t.Fatalf("paid, but day %d asks %+v", day, got)
					}
					if day == 14 {
						operate(investments.OperationDeposit, on, first.Amount.String())
					}
				}
			})
		}
	}
}

func TestASteepLossOverALongHorizonDoesNotPanic(t *testing.T) {
	loss, asked := d("-0.9"), d("1000")
	p := project(d("5000"), d("1000000"), &loss, nil, monthSoFar{asked: &asked}, wholeMonths(120))
	if !p.MissingThisMonth.Equal(asked) || !p.RequiredMonthlyContribution.IsPositive() || p.Status != StatusBehind {
		t.Fatalf("p = %+v", p)
	}
}

// When this month's deposit is all that is left, the goal still needs it.
func TestTheLastDepositNeededIsNotOnTrack(t *testing.T) {
	asked, small, enough := d("900"), d("100"), d("500")
	for name, tc := range map[string]struct {
		average *decimal.Decimal
		want    Status
	}{"no average": {nil, StatusBehind}, "too little": {&small, StatusBehind}, "covered": {&enough, StatusOnTrack}} {
		p := project(d("59500"), d("60000"), nil, tc.average, monthSoFar{asked: &asked}, wholeMonths(3))
		if !p.RequiredMonthlyContribution.IsZero() || !p.MissingThisMonth.Equal(d("500")) || p.Status != tc.want {
			t.Errorf("%s: %+v, want %s", name, p, tc.want)
		}
	}
}

func openingValue(t *testing.T, conn *sql.DB, today time.Time) decimal.Decimal {
	t.Helper()
	est, err := estimateReturn(context.Background(), conn, today)
	if err != nil {
		t.Fatal(err)
	}
	return est.opening.value
}

func wantOpening(t *testing.T, conn *sql.DB, today time.Time, want string) {
	t.Helper()
	if got := openingValue(t, conn, today); !got.Equal(d(want)) {
		t.Errorf("opening on %s = %s, want %s", today.Format(time.DateOnly), got, want)
	}
}

func TestTheMonthOpeningIsNetOfProvisionedTaxes(t *testing.T) {
	conn := dbtest.OpenSQLite(t)
	bought, original := utc(2025, 9, 1), d("100000")
	h := newSyncedHolding(t, conn, "FIXED_INCOME", "1000", &bought, "100000")
	h.original = &original
	h.sync(utc(2026, 9, 30), d("110000"))
	wantOpening(t, conn, utc(2026, 9, 30).AddDate(0, 0, 1), "108000")
	h.sync(utc(2026, 10, 10), d("120000"))
	wantOpening(t, conn, utc(2026, 10, 10), "108000")
}

// What was already held but only reached Julius this month is part of the opening.
func TestTheMonthOpeningCountsWhatWasRegisteredLater(t *testing.T) {
	t.Run("opening balance", func(t *testing.T) {
		conn := dbtest.OpenSQLite(t)
		operate, _ := fundedGoal(t, conn, "110000", utc(2027, 7, 31))
		today := utc(2026, 10, 12)
		before := openingValue(t, conn, today)
		account, err := investments.CreateAccount(context.Background(), conn, investments.AccountInput{Name: "Later"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := investments.CreateOperation(context.Background(), conn, investments.OperationInput{
			AccountID: account.ID, Kind: investments.OperationInitialBalance, OccurredOn: utc(2026, 10, 5), Amount: d("7000"),
		}); err != nil {
			t.Fatal(err)
		}
		operate(investments.OperationDeposit, utc(2026, 10, 6), "300")
		wantOpening(t, conn, today, before.Add(d("7000")).String())
	})
	t.Run("first price after a purchase", func(t *testing.T) {
		conn := dbtest.OpenSQLite(t)
		h := newSyncedHolding(t, conn, "EQUITY", "1000", nil, "100000")
		stamp := db.FormatTime(time.Now())
		h.exec(`INSERT INTO financial_investment_transactions (id, source_id, investment_id, external_id, movement_type, direction, quantity, amount, occurred_at, current_raw_import_id, normalized_hash, created_at, updated_at)
			VALUES (?, ?, ?, 'm', 'BUY', 'inflow', '100', '10000', ?, ?, 'h', ?, ?)`, testRun, testSource, testHolding, db.FormatTime(utc(2026, 10, 3)), testRaw, stamp, stamp)
		wantOpening(t, conn, utc(2026, 10, 4), "90000") // no price yet: from the balance
		h.sync(utc(2026, 10, 5), d("100000"))
		h.sync(utc(2026, 10, 12), d("130000"))
		wantOpening(t, conn, utc(2026, 10, 12), "90000")
	})
}

func TestTheMonthOpeningKeepsItsExchangeRate(t *testing.T) {
	conn := dbtest.OpenSQLite(t)
	bought := utc(2025, 9, 1)
	h := newSyncedHolding(t, conn, "EQUITY", "1000", &bought, "1000")
	h.quote(utc(2026, 9, 30), d("1000"))
	h.exec(`UPDATE financial_investments SET currency_code = 'USD'`)
	for day, rate := range map[string]string{"2026-09-30": "5.5", "2026-10-12": "4.5"} {
		h.exec(`INSERT INTO exchange_rates VALUES ('USD', 'BRL', ?, ?, ?, 'bcb', ?)`, day, day, rate, db.FormatTime(time.Now()))
	}
	for on := utc(2025, 9, 1); on.Before(utc(2026, 10, 12)); on = on.AddDate(0, 0, 1) {
		day := on.Format(time.DateOnly)
		h.exec(`INSERT INTO exchange_rates VALUES ('USD', 'BRL', ?, ?, '5.5', 'bcb', ?) ON CONFLICT DO NOTHING`, day, day, db.FormatTime(time.Now()))
	}
	wantOpening(t, conn, utc(2026, 10, 12), "5500")
}

// Units bought without a stated quantity say nothing about what was held before.
func TestAPurchaseWithoutQuantityIsNotHeldBefore(t *testing.T) {
	conn := dbtest.OpenSQLite(t)
	h := newSyncedHolding(t, conn, "EQUITY", "1000", nil, "100000")
	stamp := db.FormatTime(time.Now())
	h.exec(`INSERT INTO financial_investment_transactions (id, source_id, investment_id, external_id, movement_type, direction, amount, occurred_at, current_raw_import_id, normalized_hash, created_at, updated_at)
		VALUES (?, ?, ?, 'm', 'BUY', 'inflow', '100000', ?, ?, 'h', ?, ?)`, testRun, testSource, testHolding, db.FormatTime(utc(2026, 10, 3)), testRaw, stamp, stamp)
	h.sync(utc(2026, 10, 5), d("100000"))
	wantOpening(t, conn, utc(2026, 10, 12), "0")
}
