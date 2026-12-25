package syncsvc_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/greg0x46/julius/internal/db"
	"github.com/greg0x46/julius/internal/db/dbtest"
	"github.com/greg0x46/julius/internal/money"
	"github.com/greg0x46/julius/internal/pluggy"
	"github.com/greg0x46/julius/internal/settings"
	"github.com/greg0x46/julius/internal/syncsvc"
	"github.com/greg0x46/julius/internal/timeline"
	"github.com/greg0x46/julius/internal/transactions"
)

const (
	cardExternal = "acc-card"
	spZone       = "America/Sao_Paulo"
)

// cardSync syncs one credit card whose November bill is known.
type cardSync struct {
	*ingestion
	rejectedBills []pluggy.RejectedRecord
}

func newCardSync(t *testing.T, conn *sql.DB) *cardSync {
	t.Helper()
	f := &cardSync{ingestion: newIngestion(t, conn, "item-card", cardExternal)}
	f.provider.accountsPage.Accounts[0].AccountType = strp("CREDIT")
	if _, err := conn.Exec(`INSERT INTO settings (key, value, is_encrypted, updated_at) VALUES (?, ?, FALSE, ?)`,
		settings.KeyTransactionsPeriodBasis, settings.PeriodBasisPaidAt, db.FormatTime(time.Now())); err != nil {
		t.Fatal(err)
	}
	return f
}

func closedBill(id, closing, due, total string) pluggy.BillSnapshot {
	day := func(raw string) *time.Time {
		value, err := time.Parse(time.DateOnly, raw)
		if err != nil {
			panic(err)
		}
		return &value
	}
	return pluggy.BillSnapshot{ExternalID: id, ClosingDate: day(closing), DueDate: day(due), TotalAmount: amountP(total), CurrencyCode: strp("BRL")}
}

var (
	novemberBill = closedBill("bill-nov", "2026-11-02", "2026-11-09", "300")
	// Providers truncate the total: 1000 arrives as 999.9999.
	decemberBill = closedBill("bill-dec", "2026-12-02", "2026-12-09", "999.9999")
)

// sync runs one sync that reports records and bills.
func (f *cardSync) sync(t *testing.T, records []pluggy.TransactionSnapshot, bills ...pluggy.BillSnapshot) string {
	t.Helper()
	rawRun := uuid.NewString()
	if _, err := f.conn.Exec(`INSERT INTO sync_runs (id, source_id, status, started_at, finished_at) VALUES (?, ?, 'completed', ?, ?)`,
		rawRun, f.sourceID, db.FormatTime(time.Now()), db.FormatTime(time.Now())); err != nil {
		t.Fatal(err)
	}
	rawID := uuid.NewString()
	insertRawImport(t, f.conn, rawID, rawRun, f.sourceID)
	f.provider.bills = map[string]pluggy.BillsPage{cardExternal: {RawImportID: rawID, Bills: bills, Rejections: f.rejectedBills}}
	return f.run(t, map[string][]pluggy.TransactionSnapshot{cardExternal: records})
}

func cardDebit(externalID, description, amount, at, metadata string) pluggy.TransactionSnapshot {
	record := debit(externalID, cardExternal, description, amount, "PENDING")
	occurred, err := time.Parse(time.RFC3339, at)
	if err != nil {
		panic(err)
	}
	record.OccurredAt = &occurred
	record.CreditCardMetadata = []byte(metadata)
	return record
}

func billed(record pluggy.TransactionSnapshot, metadata string) pluggy.TransactionSnapshot {
	record.ProviderStatus = strp("POSTED")
	record.CreditCardMetadata = []byte(metadata)
	return record
}

type monthView struct {
	Total string
	IDs   []string
}

// month reads one month through every report and fails if they disagree.
func (f *cardSync) month(t *testing.T, year int, month time.Month) monthView {
	t.Helper()
	ctx := context.Background()
	first := time.Date(year, month, 1, 0, 0, 0, 0, time.UTC)
	last := first.AddDate(0, 1, -1)
	filters := transactions.Filters{
		DateFrom: &money.Date{Year: year, Month: month, Day: 1},
		DateTo:   &money.Date{Year: last.Year(), Month: last.Month(), Day: last.Day()},
	}
	found, err := transactions.Query(ctx, f.conn, transactions.QueryRequest{Timezone: spZone, GroupBy: money.GroupNone, Page: 1, PageSize: 100, Filters: filters})
	if err != nil {
		t.Fatal(err)
	}
	view := monthView{Total: "0"}
	total := decimal.Zero
	for _, item := range found.Items {
		view.IDs = append(view.IDs, item.ExternalID)
		total = total.Add(decimal.RequireFromString(*item.ReportableAmount))
	}
	sort.Strings(view.IDs)
	view.Total = total.String()

	spending, err := transactions.SpendingByCategory(ctx, f.conn, filters, spZone)
	if err != nil {
		t.Fatal(err)
	}
	spent := decimal.Zero
	for _, category := range spending {
		spent = spent.Add(decimal.RequireFromString(category.Amount))
	}
	series, err := timeline.BuildSeries(ctx, f.conn, timeline.BuildParams{From: first, To: last, ReferenceDate: time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC), Timezone: spZone})
	if err != nil {
		t.Fatal(err)
	}
	walked := decimal.Zero
	for _, entry := range series.Entries {
		walked = walked.Sub(entry.Amount)
	}
	if !spent.Equal(total) || !walked.Equal(total) {
		t.Fatalf("%s %d: search = %s, categories = %s, timeline = %s", month, year, total, spent, walked)
	}
	return view
}

func (f *cardSync) expect(t *testing.T, stage string, want map[time.Month]monthView) {
	t.Helper()
	for month, expected := range want {
		year := 2026
		if month < time.June {
			year = 2027
		}
		if got := f.month(t, year, month); !reflect.DeepEqual(got, expected) {
			t.Errorf("%s: %s = %+v, want %+v", stage, month, got, expected)
		}
	}
}

func (f *cardSync) mismatches(t *testing.T) int {
	t.Helper()
	return count(t, f.conn, `SELECT COUNT(*) FROM sync_failures WHERE error_code = 'bill_total_mismatch'`)
}

func groceries() pluggy.TransactionSnapshot {
	return cardDebit("groceries", "Groceries", "1000", "2026-11-20T15:00:00Z", `{"billForecastDate":"2026-12"}`)
}

func installment(number int, amount, at, forecast, bill string) pluggy.TransactionSnapshot {
	metadata := fmt.Sprintf(`{"cardNumber":"1111","purchaseDate":"2026-12-02T18:00:00Z","installmentNumber":%d,"totalInstallments":3`, number)
	if forecast != "" {
		metadata += `,"billForecastDate":"` + forecast + `"`
	}
	if bill != "" {
		metadata += `,"billId":"` + bill + `"`
	}
	return cardDebit(fmt.Sprintf("shoes-%d", number), fmt.Sprintf("Shoes %d/3", number), amount, at, metadata+"}")
}

// The purchase was expected in December, but the December bill closed without
// it. It goes to January and its installments follow, whatever the provider
// still forecasts.
func TestPurchaseLeftOutOfClosedBillMovesToTheNext(t *testing.T) {
	for _, forecast := range []struct {
		name                string
		first, second, last string
	}{
		{"stale forecast", "2026-12", "2027-01", "2027-02"},
		{"no forecast", "", "", ""},
	} {
		t.Run(forecast.name, func(t *testing.T) {
			dbtest.Each(t, func(t *testing.T, conn *sql.DB) {
				f := newCardSync(t, conn)
				shoes := []pluggy.TransactionSnapshot{
					installment(1, "50", "2026-12-02T18:00:00Z", forecast.first, ""),
					installment(2, "49.99", "2027-01-02T03:00:00Z", forecast.second, ""),
					installment(3, "49.99", "2027-02-02T03:00:00Z", forecast.last, ""),
				}
				f.sync(t, append([]pluggy.TransactionSnapshot{groceries()}, shoes...), novemberBill)
				f.expect(t, "before the bill", map[time.Month]monthView{
					time.December: {"1050", []string{"groceries", "shoes-1"}},
					time.January:  {"49.99", []string{"shoes-2"}},
					time.February: {"49.99", []string{"shoes-3"}},
				})

				paid := billed(groceries(), `{"billId":"bill-dec","billForecastDate":"2026-12"}`)
				after := map[time.Month]monthView{
					time.December: {"1000", []string{"groceries"}},
					time.January:  {"50", []string{"shoes-1"}},
					time.February: {"49.99", []string{"shoes-2"}},
					time.March:    {"49.99", []string{"shoes-3"}},
				}
				records := append([]pluggy.TransactionSnapshot{paid}, shoes...)
				f.sync(t, records, novemberBill, decemberBill)
				f.expect(t, "after the bill", after)
				state := ingestionState(t, conn)

				f.sync(t, records, novemberBill, decemberBill)
				f.expect(t, "after another sync", after)
				if again := ingestionState(t, conn); !reflect.DeepEqual(again, state) {
					t.Errorf("another sync changed the ledger:\n%v\n%v", state, again)
				}
				if n := f.mismatches(t); n != 0 {
					t.Errorf("mismatches = %d, want 0", n)
				}
			})
		})
	}
}

// The opposite: expected in January, it came in the December bill.
func TestPurchaseInClosedBillComesBackFromTheNext(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, conn *sql.DB) {
		f := newCardSync(t, conn)
		second := installment(2, "49.99", "2027-01-02T03:00:00Z", "2027-02", "")
		f.sync(t, []pluggy.TransactionSnapshot{groceries(), installment(1, "50", "2026-12-02T18:00:00Z", "2027-01", ""), second}, novemberBill)
		f.expect(t, "before the bill", map[time.Month]monthView{
			time.December: {"1000", []string{"groceries"}},
			time.January:  {"50", []string{"shoes-1"}},
			time.February: {"49.99", []string{"shoes-2"}},
		})

		records := []pluggy.TransactionSnapshot{
			billed(groceries(), `{"billId":"bill-dec"}`),
			billed(installment(1, "50", "2026-12-02T18:00:00Z", "", ""), string(installment(1, "50", "2026-12-02T18:00:00Z", "2026-12", "bill-dec").CreditCardMetadata)),
			second, // the provider still forecasts February
		}
		december := closedBill("bill-dec", "2026-12-02", "2026-12-09", "1049.9999")
		for _, stage := range []string{"after the bill", "after another sync"} {
			f.sync(t, records, novemberBill, december)
			f.expect(t, stage, map[time.Month]monthView{
				time.December: {"1050", []string{"groceries", "shoes-1"}},
				time.January:  {"49.99", []string{"shoes-2"}},
				time.February: {"0", nil},
			})
		}
		if n := f.mismatches(t); n != 0 {
			t.Errorf("mismatches = %d, want 0", n)
		}
	})
}

// A bill whose linked purchases do not add up proves nothing about the others:
// the estimate stays and the difference is recorded once per version.
func TestBillThatDoesNotAddUpIsRecordedAndMovesNothing(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, conn *sql.DB) {
		f := newCardSync(t, conn)
		shoes := installment(1, "50", "2026-12-02T18:00:00Z", "2026-12", "")
		paid := billed(groceries(), `{"billId":"bill-dec"}`)
		wrong := closedBill("bill-dec", "2026-12-02", "2026-12-09", "1200")
		estimate := map[time.Month]monthView{time.December: {"1050", []string{"groceries", "shoes-1"}}, time.January: {"0", nil}}

		// Closed, but nothing linked yet: too early to say.
		f.sync(t, []pluggy.TransactionSnapshot{groceries(), shoes}, novemberBill, wrong)
		if n := f.mismatches(t); n != 0 {
			t.Fatalf("mismatches before any link = %d, want 0", n)
		}
		f.expect(t, "not linked yet", estimate)

		runID := f.sync(t, []pluggy.TransactionSnapshot{paid, shoes}, novemberBill, wrong)
		f.expect(t, "does not add up", estimate)
		got := rows(t, conn, `SELECT stage, external_bill_id FROM sync_failures WHERE sync_run_id = ?`, runID)
		if want := [][]string{{"bills", "bill-dec"}}; !reflect.DeepEqual(got, want) {
			t.Fatalf("failures = %v, want %v", got, want)
		}
		f.sync(t, []pluggy.TransactionSnapshot{paid, shoes}, novemberBill, wrong)
		if n := f.mismatches(t); n != 1 {
			t.Errorf("mismatches after another sync = %d, want 1", n)
		}

		// The provider corrects the bill: the purchase is out of it after all.
		f.sync(t, []pluggy.TransactionSnapshot{paid, shoes}, novemberBill, decemberBill)
		f.expect(t, "corrected", map[time.Month]monthView{
			time.December: {"1000", []string{"groceries"}}, time.January: {"50", []string{"shoes-1"}},
		})
		if n := f.mismatches(t); n != 1 {
			t.Errorf("mismatches after the correction = %d, want 1", n)
		}
	})
}

// The January bill then takes the moved purchase, and the installments stay put.
func TestMovedInstallmentsStayPutWhenTheNextBillCloses(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, conn *sql.DB) {
		f := newCardSync(t, conn)
		paid := billed(groceries(), `{"billId":"bill-dec"}`)
		second := installment(2, "49.99", "2027-01-02T03:00:00Z", "2027-01", "")
		third := installment(3, "49.99", "2027-02-02T03:00:00Z", "2027-02", "")
		want := map[time.Month]monthView{
			time.December: {"1000", []string{"groceries"}},
			time.January:  {"50", []string{"shoes-1"}},
			time.February: {"49.99", []string{"shoes-2"}},
			time.March:    {"49.99", []string{"shoes-3"}},
		}
		f.sync(t, []pluggy.TransactionSnapshot{paid, installment(1, "50", "2026-12-02T18:00:00Z", "2026-12", ""), second, third}, novemberBill, decemberBill)
		f.expect(t, "December closed", want)
		january := closedBill("bill-jan", "2027-01-02", "2027-01-09", "50")
		first := billed(installment(1, "50", "2026-12-02T18:00:00Z", "", ""), string(installment(1, "50", "2026-12-02T18:00:00Z", "2027-01", "bill-jan").CreditCardMetadata))
		f.sync(t, []pluggy.TransactionSnapshot{paid, first, second, third}, novemberBill, decemberBill, january)
		f.expect(t, "January closed", want)
		if n := f.mismatches(t); n != 0 {
			t.Errorf("mismatches = %d, want 0", n)
		}
	})
}

// A mismatch that comes back after being solved is news.
func TestBillMismatchIsRecordedAgainAfterAChange(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, conn *sql.DB) {
		f := newCardSync(t, conn)
		link := func(amount string) []pluggy.TransactionSnapshot {
			record := billed(groceries(), `{"billId":"bill-dec"}`)
			record.Amount, record.AmountInAccountCurrency = amountP(amount), amountP(amount)
			return []pluggy.TransactionSnapshot{record}
		}
		for i, step := range []struct {
			amount string
			want   int
		}{{"900", 1}, {"900", 1}, {"1000", 1}, {"1050", 2}, {"1050", 2}} {
			f.sync(t, link(step.amount), novemberBill, decemberBill)
			if n := f.mismatches(t); n != step.want {
				t.Errorf("sync %d: mismatches = %d, want %d", i+1, n, step.want)
			}
		}
	})
}

func TestBillThatCannotBeAddedUpIsRecordedOnce(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, conn *sql.DB) {
		f := newCardSync(t, conn)
		dollars := billed(groceries(), `{"billId":"bill-dec"}`)
		dollars.CurrencyCode, dollars.AmountInAccountCurrency = strp("USD"), nil
		for range 2 {
			f.sync(t, []pluggy.TransactionSnapshot{dollars}, novemberBill, decemberBill)
		}
		if n := count(t, conn, `SELECT COUNT(*) FROM sync_failures WHERE error_code = 'bill_total_unverifiable'`); n != 1 {
			t.Errorf("unverifiable bills recorded = %d, want 1", n)
		}
	})
}

// Links from a listing that was cut short or had a rejected record say nothing
// about the bill.
func TestIncompleteListingRecordsNoBillMismatch(t *testing.T) {
	partial := billed(groceries(), `{"billId":"bill-dec"}`)
	partial.Amount, partial.AmountInAccountCurrency = amountP("900"), amountP("900")
	rejected := cardDebit("bad", "Bad", "100", "2026-11-21T15:00:00Z", `{"billId":"bill-dec"}`)
	rejected.CurrencyCode = strp("reais")
	for name, tc := range map[string]struct {
		records []pluggy.TransactionSnapshot
		err     error
	}{
		"cut short":       {[]pluggy.TransactionSnapshot{partial}, errors.New("connection lost")},
		"rejected record": {[]pluggy.TransactionSnapshot{partial, rejected}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCardSync(t, newTestConn(t))
			f.provider.iterErr = tc.err
			f.sync(t, tc.records, novemberBill, decemberBill)
			if n := f.mismatches(t); n != 0 {
				t.Errorf("mismatches = %d, want 0", n)
			}
			f.provider.iterErr = nil
			f.sync(t, []pluggy.TransactionSnapshot{partial}, novemberBill, decemberBill)
			if n := f.mismatches(t); n != 1 {
				t.Errorf("mismatches after a complete listing = %d, want 1", n)
			}
		})
	}
}

// A total that was not refreshed proves nothing about the purchases linked since.
func TestIncompleteBillsRecordNoMismatch(t *testing.T) {
	extra := cardDebit("extra", "Extra", "50", "2026-11-21T15:00:00Z", `{"billId":"bill-dec"}`)
	records := []pluggy.TransactionSnapshot{billed(groceries(), `{"billId":"bill-dec"}`), extra}
	unstorable := closedBill("bill-oct", "2026-10-02", "2026-10-09", "10")
	unstorable.CurrencyCode = strp("reais")
	for name, tc := range map[string]struct {
		err      error
		rejected []pluggy.RejectedRecord
		bills    []pluggy.BillSnapshot
	}{
		"provider error": {err: &pluggy.ProviderError{Code: "provider_unavailable"}},
		"request failed": {err: errors.New("connection lost")},
		"rejected bill": {
			rejected: []pluggy.RejectedRecord{{EntityType: "bill", ExternalID: strp("bill-dec"), Code: "invalid_bill", SafeMessage: "Invalid bill"}},
			bills:    []pluggy.BillSnapshot{novemberBill},
		},
		"bill not stored": {bills: []pluggy.BillSnapshot{novemberBill, unstorable}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCardSync(t, newTestConn(t))
			f.sync(t, records[:1], novemberBill, decemberBill)
			f.provider.billsErr, f.rejectedBills = tc.err, tc.rejected
			f.sync(t, records, tc.bills...)
			if n := count(t, f.conn, `SELECT COUNT(*) FROM sync_failures`); n == 0 {
				t.Error("the bills problem itself was not recorded")
			}
			if n := f.mismatches(t); n != 0 {
				t.Errorf("mismatches = %d, want 0", n)
			}
			f.provider.billsErr, f.rejectedBills = nil, nil
			f.sync(t, records, novemberBill, decemberBill)
			if n := f.mismatches(t); n != 1 {
				t.Errorf("mismatches after reading the bills = %d, want 1", n)
			}
		})
	}
}

// A purchase that is withdrawn changes the difference too.
func TestBillMismatchIsRecordedAgainAfterARemoval(t *testing.T) {
	for name, metadata := range map[string]string{"linked": `{"billId":"bill-dec"}`, "estimated": `{}`} {
		t.Run(name, func(t *testing.T) {
			dbtest.Each(t, func(t *testing.T, conn *sql.DB) {
				f := newCardSync(t, conn)
				paid := billed(groceries(), `{"billId":"bill-dec"}`)
				paid.Amount, paid.AmountInAccountCurrency = amountP("900"), amountP("900")
				extra := cardDebit("extra", "Extra", "50", "2026-11-10T15:00:00Z", metadata)
				f.sync(t, []pluggy.TransactionSnapshot{paid, extra}, novemberBill, decemberBill)
				now := db.FormatTime(time.Now())
				if _, err := conn.Exec(`UPDATE financial_transactions SET deleted_at = ?, updated_at = ? WHERE external_id = 'extra'`, now, now); err != nil {
					t.Fatal(err)
				}
				for range 2 {
					f.sync(t, []pluggy.TransactionSnapshot{paid}, novemberBill, decemberBill)
					if n := f.mismatches(t); n != 2 {
						t.Errorf("mismatches = %d, want 2", n)
					}
				}
			})
		})
	}
}

// Pending purchases the provider withdrew but the sync could not remove are not
// on the bill, so they are no difference to report.
func TestWithdrawnPurchasesLeftInPlaceRecordNoBillMismatch(t *testing.T) {
	remove := func(context.Context, transactions.Querier, string, *string) error { return nil }
	for name, tc := range map[string]struct {
		withdrawn, left int
		hook            syncsvc.TransactionRemovedHook
	}{
		"removed":        {1, 0, remove},
		"removal failed": {1, 1, func(context.Context, transactions.Querier, string, *string) error { return errors.New("boom") }},
		"too many":       {51, 51, remove},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCardSync(t, newTestConn(t))
			f.onRemoved = tc.hook
			records := []pluggy.TransactionSnapshot{groceries()}
			for i := range tc.withdrawn {
				records = append(records, cardDebit(fmt.Sprintf("gone-%d", i), "Gone", "1", "2026-11-21T15:00:00Z", `{}`))
			}
			f.sync(t, records, novemberBill)
			f.sync(t, []pluggy.TransactionSnapshot{billed(groceries(), `{"billId":"bill-dec"}`)}, novemberBill, decemberBill)
			if n := count(t, f.conn, `SELECT COUNT(*) FROM financial_transactions WHERE deleted_at IS NULL`); n != tc.left+1 {
				t.Fatalf("transactions = %d, want %d", n, tc.left+1)
			}
			if n := f.mismatches(t); n != 0 {
				t.Errorf("mismatches = %d, want 0", n)
			}
		})
	}
}
