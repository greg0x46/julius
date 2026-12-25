package transactions_test

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/greg0x46/julius/internal/transactions"
)

type reconcileFixture struct {
	*fixture
	card string
}

func newReconcileFixture(t *testing.T) *reconcileFixture {
	f := newFixture(t)
	return &reconcileFixture{fixture: f, card: f.addAccount(account{CurrencyCode: strp("BRL"), AccountType: strp("CREDIT")})}
}

func utc(t *testing.T, raw string) time.Time {
	t.Helper()
	value, err := time.Parse(time.DateOnly, raw)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

// addTotalBill stores a bill due on the 9th that closed on the 2nd.
func (f *reconcileFixture) addTotalBill(id, month, total string) {
	f.t.Helper()
	f.addBill(bill{AccountID: f.card, ExternalID: id, ClosingDate: utc(f.t, month+"-02"), DueDate: utc(f.t, month+"-09")})
	f.exec(`UPDATE financial_bills SET total_amount = ?, currency_code = 'BRL' WHERE external_id = ?`, total, id)
}

func (f *reconcileFixture) add(description, amount, movement, day, metadata string) string {
	f.t.Helper()
	at := utc(f.t, day)
	tx := txn{
		AccountID: f.card, Description: &description, Amount: &amount, CurrencyCode: strp("BRL"),
		OccurredAt: &at, ProviderStatus: strp("POSTED"), MovementType: &movement, CreditCardMetadata: &metadata,
	}
	if movement == "PAYMENT" {
		tx.MovementType, tx.SourceCategoryID = strp("CREDIT"), strp("05100000")
	}
	return f.addTransaction(tx)
}

func (f *reconcileFixture) entryDate(id string) string {
	f.t.Helper()
	dueDates, err := transactions.FetchCardDueDates(context.Background(), f.conn)
	if err != nil {
		f.t.Fatal(err)
	}
	item, found, err := transactions.GetItem(context.Background(), f.conn, id)
	if err != nil || !found {
		f.t.Fatalf("GetItem = %v, %v", found, err)
	}
	signals, err := transactions.CardTransactionSignals(context.Background(), f.conn, []string{id})
	if err != nil {
		f.t.Fatal(err)
	}
	return dueDates.EntryDate(id, f.card, *item.OccurredAt, signals[id].Metadata, signals[id].IsPaymentLeg).Format(time.DateOnly)
}

func TestBillAddsUpWithRefundsAndPayments(t *testing.T) {
	for _, tc := range []struct {
		name, total string
		want        string // where a purchase the bill did not take goes
	}{
		// 500 of purchases, 20 refunded; the previous bill's payment (300) is
		// linked too and changes nothing.
		{"refund lowers it", "479.9999", "2027-01-09"},
		// 180 more was paid before the closing.
		{"early payment lowers it", "300", "2027-01-09"},
		{"does not add up", "310", "2026-12-09"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReconcileFixture(t)
			f.addTotalBill("nov", "2026-11", "300")
			f.addTotalBill("dec", "2026-12", tc.total)
			f.add("Purchase", "500", "DEBIT", "2026-11-10", `{"billId":"dec"}`)
			f.add("Refund", "-20", "CREDIT", "2026-11-11", `{"billId":"dec"}`)
			f.add("Payment", "-300", "PAYMENT", "2026-11-05", `{"billId":"dec"}`)
			if tc.total == "300" {
				f.add("Payment", "-180", "PAYMENT", "2026-11-25", `{"billId":"dec"}`)
			}
			leftOut := f.add("Late", "10", "DEBIT", "2026-12-01", `{"billForecastDate":"2026-12"}`)
			if got := f.entryDate(leftOut); got != tc.want {
				t.Errorf("entry date = %s, want %s", got, tc.want)
			}
		})
	}
}

// A manual entry never carries a billId, so a bill that adds up without it says
// nothing about it.
func TestManualCardEntryKeepsItsEstimate(t *testing.T) {
	f := newReconcileFixture(t)
	f.addTotalBill("dec", "2026-12", "100")
	f.add("Purchase", "100", "DEBIT", "2026-11-10", `{"billId":"dec"}`)
	manual := f.add("Manual", "10", "DEBIT", "2026-11-15", `{}`)
	f.exec(`UPDATE financial_transactions SET origin = 'manual', source_id = NULL, external_id = NULL, current_raw_import_id = NULL, normalized_hash = NULL WHERE id = ?`, manual)
	if got := f.entryDate(manual); got != "2026-12-09" {
		t.Errorf("entry date = %s, want the estimated bill", got)
	}
}

// Two equal purchases in the same shop share description, card and number of
// installments; the purchase date keeps each installment with its own purchase.
func TestRepeatedInstallmentPurchasesAreNotMixed(t *testing.T) {
	f := newReconcileFixture(t)
	f.addTotalBill("dec", "2026-12", "100")
	add := func(number int, day, purchase, billID string) string {
		metadata := fmt.Sprintf(`{"cardNumber":"1111","installmentNumber":%d,"totalInstallments":2,"purchaseDate":"%sT10:00:00Z"`, number, purchase)
		if billID != "" {
			metadata += `,"billId":"` + billID + `"`
		}
		return f.add(fmt.Sprintf("Pharmacy %d/2", number), "100", "DEBIT", day, metadata+"}")
	}
	add(1, "2026-11-09", "2026-11-09", "dec")
	november := add(2, "2026-12-09", "2026-11-09", "")
	first := add(1, "2026-12-02", "2026-12-02", "")
	second := add(2, "2027-01-02", "2026-12-02", "")
	for id, want := range map[string]string{november: "2027-01-09", first: "2027-01-09", second: "2027-02-09"} {
		if got := f.entryDate(id); got != want {
			t.Errorf("entry date = %s, want %s", got, want)
		}
	}
}

// The purchase the closed bill left out is part of the open debt.
func TestCreditCardTotalCountsPurchaseLeftOutOfClosedBill(t *testing.T) {
	f := newReconcileFixture(t)
	f.addTotalBill("dec", "2026-12", "100")
	f.add("Purchase", "100", "DEBIT", "2026-11-10", `{"billId":"dec"}`)
	f.add("Left out", "18.5", "DEBIT", "2026-12-01", `{"billForecastDate":"2026-12"}`)
	f.add("Open", "30", "DEBIT", "2026-12-05", `{}`)
	total, err := transactions.CreditCardTransactionTotalAt(context.Background(), f.conn, "BRL", utc(t, "2026-12-20"), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if want := decimal.RequireFromString("48.5"); !total.Equal(want) {
		t.Errorf("open card total = %s, want %s", total, want)
	}
}

// The provider's forecast holds before the bill of that month exists, even when
// the purchase day alone would put it on the bill that closed that day.
func TestForecastMonthWithoutBillIsProjected(t *testing.T) {
	f := newReconcileFixture(t)
	f.addTotalBill("dec", "2026-12", "100")
	for forecast, want := range map[string]string{
		"2027-01": "2027-01-09",
		"2027-10": "2027-10-09",
		"9999-12": "2026-12-09", // unusable: back to the purchase day
		"soon":    "2026-12-09",
	} {
		id := f.add("Closing day", "10", "DEBIT", "2026-12-02", `{"billForecastDate":"`+forecast+`"}`)
		if got := f.entryDate(id); got != want {
			t.Errorf("forecast %s: entry date = %s, want %s", forecast, got, want)
		}
	}
}

func (f *reconcileFixture) expectDates(want map[string]string) {
	f.t.Helper()
	for id, day := range want {
		if got := f.entryDate(id); got != day {
			f.t.Errorf("entry date = %s, want %s", got, day)
		}
	}
}

func (f *reconcileFixture) openTotal(day, want string) {
	f.t.Helper()
	total, err := transactions.CreditCardTransactionTotalAt(context.Background(), f.conn, "BRL", utc(f.t, day), time.UTC)
	if err != nil {
		f.t.Fatal(err)
	}
	if !total.Equal(decimal.RequireFromString(want)) {
		f.t.Errorf("open card total = %s, want %s", total, want)
	}
}

func plan(number, total int, purchase, extra string) string {
	return fmt.Sprintf(`{"cardNumber":"1111","installmentNumber":%d,"totalInstallments":%d,"purchaseDate":"%s"%s}`, number, total, purchase, extra)
}

// Only a purchase made near the closing can have missed the bill. An old one
// without a known bill must not travel through every closed bill to the open one.
func TestOnlyPurchasesNearTheClosingMove(t *testing.T) {
	f := newReconcileFixture(t)
	for _, month := range []string{"10", "11", "12"} {
		f.addTotalBill("bill-"+month, "2026-"+month, "100")
		f.add("Purchase", "100", "DEBIT", "2026-"+month+"-01", `{"billId":"bill-`+month+`"}`)
	}
	f.expectDates(map[string]string{
		f.add("Old", "70", "DEBIT", "2026-03-10", `{}`):                          "2026-10-09",
		f.add("Old, unknown bill", "7", "DEBIT", "2026-03-10", `{"billId":"x"}`): "2026-10-09",
		f.add("Eleven days before", "5", "DEBIT", "2026-11-21", `{}`):            "2026-12-09",
	})
	f.openTotal("2026-12-20", "0")
	tenDays := f.add("Ten days before", "6", "DEBIT", "2026-11-22", `{}`)
	f.expectDates(map[string]string{tenDays: "2027-01-09"})
	f.openTotal("2026-12-20", "6")

	// A single step: missing from October too, it stays on the next bill.
	f.expectDates(map[string]string{f.add("Late", "8", "DEBIT", "2026-10-01", `{}`): "2026-11-09"})
}

func TestPurchaseOfAMissingBillIsNotPutOnTheNextKnownOne(t *testing.T) {
	f := newReconcileFixture(t)
	for _, month := range []string{"10", "12"} {
		f.addTotalBill("bill-"+month, "2026-"+month, "100")
		f.add("Purchase", "100", "DEBIT", "2026-"+month+"-01", `{"billId":"bill-`+month+`"}`)
	}
	f.expectDates(map[string]string{
		f.add("October", "10", "DEBIT", "2026-10-15", `{}`): "2026-11-09",
		f.add("Late", "10", "DEBIT", "2026-10-01", `{}`):    "2026-11-09",
	})
}

// The open debt holds one installment of a purchase the closed bill left out,
// even when the next one is dated inside the open cycle.
func TestCreditCardTotalCountsOneInstallmentOfAMovedPurchase(t *testing.T) {
	f := newReconcileFixture(t)
	f.addTotalBill("dec", "2026-12", "100")
	f.add("Purchase", "100", "DEBIT", "2026-11-10", `{"billId":"dec"}`)
	first := f.add("Shoes 1/2", "50", "DEBIT", "2026-12-01", plan(1, 2, "2026-12-01", ""))
	second := f.add("Shoes 2/2", "49.99", "DEBIT", "2027-01-01", plan(2, 2, "2026-12-01", ""))
	f.expectDates(map[string]string{first: "2027-01-09", second: "2027-02-09"})
	f.openTotal("2026-12-20", "50")

	// Forecast past the open bill, it is not part of the open debt either.
	f.add("Later", "7", "DEBIT", "2026-12-01", `{"billForecastDate":"2027-02"}`)
	f.openTotal("2026-12-20", "50")
}

func TestInstallmentsFollowTheirOwnPurchase(t *testing.T) {
	type row struct{ description, amount, movement, day, metadata, want string }
	for name, rows := range map[string][]row{
		"twins bought the same day, told apart by amount": {
			{"Shop 1/2", "200", "DEBIT", "2026-12-01", plan(1, 2, "2026-12-01", ""), "2027-01-09"},
			{"Shop 1/2", "300", "DEBIT", "2026-12-01", plan(1, 2, "2026-12-01", ""), "2027-01-09"},
			{"Shop 2/2", "199.99", "DEBIT", "2027-01-01", plan(2, 2, "2026-12-01", ""), "2027-02-09"},
			{"Shop 2/2", "300", "DEBIT", "2027-01-01", plan(2, 2, "2026-12-01", ""), "2027-02-09"},
		},
		"equal purchases the same day, told apart by time": {
			{"Shop 1/2", "200", "DEBIT", "2026-12-01", plan(1, 2, "2026-12-01T10:00:00Z", ""), "2027-01-09"},
			{"Shop 1/2", "200", "DEBIT", "2026-12-01", plan(1, 2, "2026-12-01T11:00:00Z", `,"billId":"dec"`), "2026-12-09"},
			{"Shop 2/2", "200", "DEBIT", "2027-01-01", plan(2, 2, "2026-12-01T10:00:00Z", ""), "2027-02-09"},
			{"Shop 2/2", "200", "DEBIT", "2027-01-01", plan(2, 2, "2026-12-01T11:00:00Z", ""), "2027-01-09"},
		},
		"refund labeled like an installment": {
			{"Shop 1/2", "200", "DEBIT", "2026-12-01", plan(1, 2, "2026-12-01", ""), "2027-01-09"},
			{"Shop 1/2", "-200", "CREDIT", "2026-12-05", plan(1, 2, "2026-12-01", ""), "2027-01-09"},
			{"Shop 2/2", "200", "DEBIT", "2027-01-01", plan(2, 2, "2026-12-01", ""), "2027-02-09"},
		},
		"the end of an old purchase and the start of a new one": {
			{"Shop 1/3", "200", "DEBIT", "2026-12-12", plan(1, 3, "2026-12-12", ""), "2027-01-09"},
			{"Shop 3/3", "200", "DEBIT", "2026-12-10", plan(3, 3, "2026-10-10", ""), "2027-01-09"},
		},
		"issuer that moves the purchase date, with a missing installment": {
			{"Shop 1/3", "200", "DEBIT", "2026-12-01", plan(1, 3, "2026-12-01", ""), "2027-01-09"},
			{"Shop 3/3", "200", "DEBIT", "2027-02-01", plan(3, 3, "2027-02-01", ""), "2027-03-09"},
		},
		"identical purchases cannot be told apart and keep the estimate": {
			{"Shop 1/2", "200", "DEBIT", "2026-12-01", plan(1, 2, "2026-12-01", ""), "2027-01-09"},
			{"Shop 1/2", "200", "DEBIT", "2026-12-01", plan(1, 2, "2026-12-01", ""), "2027-01-09"},
			{"Shop 2/2", "200", "DEBIT", "2027-01-01", plan(2, 2, "2026-12-01", ""), "2027-01-09"},
		},
		"issuer that moves the purchase date, bought again a month later": {
			{"Shop 1/2", "200", "DEBIT", "2026-11-05", plan(1, 2, "2026-11-05", `,"billId":"dec"`), "2026-12-09"},
			{"Shop 2/2", "200", "DEBIT", "2026-12-05", plan(2, 2, "2026-12-05", ""), "2027-01-09"},
			{"Shop 1/2", "200", "DEBIT", "2026-12-05", plan(1, 2, "2026-12-05", ""), "2027-01-09"},
			{"Shop 2/2", "200", "DEBIT", "2027-01-05", plan(2, 2, "2027-01-05", ""), "2027-02-09"},
		},
		"issuer that repeats the purchase date, bought again a month later": {
			{"Shop 1/2", "200", "DEBIT", "2026-11-05", plan(1, 2, "2026-11-05", `,"billId":"dec"`), "2026-12-09"},
			{"Shop 2/2", "200", "DEBIT", "2026-12-05", plan(2, 2, "2026-11-05", ""), "2027-01-09"},
			{"Shop 1/2", "200", "DEBIT", "2026-12-05", plan(1, 2, "2026-12-05", ""), "2027-01-09"},
			{"Shop 2/2", "200", "DEBIT", "2027-01-05", plan(2, 2, "2026-12-05", ""), "2027-02-09"},
		},
		"bought again a month later, nothing tells how the issuer dates": {
			{"Shop 1/2", "200", "DEBIT", "2026-11-05", plan(1, 2, "2026-11-05", `,"billId":"dec"`), "2026-12-09"},
			{"Shop 2/2", "200", "DEBIT", "2026-12-05", plan(2, 2, "2026-12-05", ""), "2027-01-09"},
			{"Shop 1/2", "200", "DEBIT", "2026-12-05", plan(1, 2, "2026-12-05", ""), "2027-01-09"},
		},
		"bought again a month later, another purchase tells how the issuer dates": {
			{"Shop 1/2", "200", "DEBIT", "2026-11-01", plan(1, 2, "2026-11-01", `,"billId":"dec"`), "2026-12-09"},
			{"Shop 2/2", "200", "DEBIT", "2027-01-01", plan(2, 2, "2026-12-01", ""), "2027-02-09"},
			{"Shop 1/2", "200", "DEBIT", "2026-12-01", plan(1, 2, "2026-12-01", ""), "2027-01-09"},
			{"Store 1/2", "80", "DEBIT", "2026-12-06", plan(1, 2, "2026-12-06", ""), "2027-01-09"},
			{"Store 2/2", "80", "DEBIT", "2027-01-06", plan(2, 2, "2026-12-06", ""), "2027-02-09"},
		},
		"installments paid ahead of time": {
			{"Shop 1/3", "200", "DEBIT", "2026-12-05", plan(1, 3, "2026-12-05", `,"billForecastDate":"2027-01"`), "2027-01-09"},
			{"Shop 2/3", "200", "DEBIT", "2027-01-05", plan(2, 3, "2026-12-05", `,"billForecastDate":"2027-01"`), "2027-01-09"},
			{"Shop 3/3", "200", "DEBIT", "2027-02-05", plan(3, 3, "2026-12-05", `,"billForecastDate":"2027-01"`), "2027-01-09"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newReconcileFixture(t)
			linked := 100
			for _, r := range rows {
				if strings.Contains(r.metadata, `"billId":"dec"`) {
					linked += 200
				}
			}
			f.addTotalBill("dec", "2026-12", strconv.Itoa(linked))
			f.add("Purchase", "100", "DEBIT", "2026-11-10", `{"billId":"dec"}`)
			want := map[string]string{}
			for _, r := range rows {
				want[f.add(r.description, r.amount, r.movement, r.day, r.metadata)] = r.want
			}
			f.expectDates(want)
		})
	}
}

func TestLatestBillMismatch(t *testing.T) {
	ptr := func(b transactions.BillMismatch) *transactions.BillMismatch { return &b }
	for _, tc := range []struct {
		name  string
		total string
		setup func(f *reconcileFixture)
		want  *transactions.BillMismatch
	}{
		{"nothing linked yet", "100", func(f *reconcileFixture) {
			f.add("Purchase", "90", "DEBIT", "2026-11-10", `{}`)
		}, nil},
		{"estimates explain what is not linked yet", "100", func(f *reconcileFixture) {
			f.add("Purchase", "60", "DEBIT", "2026-11-10", `{"billId":"dec"}`)
			f.add("Purchase", "40", "DEBIT", "2026-11-11", `{}`)
		}, nil},
		{"an old purchase stays on a bill that did not take it", "100", func(f *reconcileFixture) {
			f.add("Purchase", "100", "DEBIT", "2026-11-10", `{"billId":"dec"}`)
			f.add("Stray", "40", "DEBIT", "2026-11-11", `{}`)
		}, ptr(transactions.BillMismatch{Assigned: decimal.NewFromInt(140)})},
		{"early payment on the first known bill", "320", func(f *reconcileFixture) {
			f.add("Purchase", "500", "DEBIT", "2026-11-10", `{"billId":"dec"}`)
			f.add("Payment", "-180", "PAYMENT", "2026-11-20", `{"billId":"dec"}`)
		}, nil},
		{"amount in another currency", "100", func(f *reconcileFixture) {
			f.add("Purchase", "100", "DEBIT", "2026-11-10", `{"billId":"dec"}`)
			id := f.add("Dollars", "10", "DEBIT", "2026-11-11", `{"billId":"dec"}`)
			f.exec(`UPDATE financial_transactions SET currency_code = 'USD' WHERE id = ?`, id)
		}, ptr(transactions.BillMismatch{Unreadable: true, Assigned: decimal.NewFromInt(100)})},
		{"early payment after a missing bill", "320", func(f *reconcileFixture) {
			f.addTotalBill("oct", "2026-10", "70")
			f.add("Purchase", "500", "DEBIT", "2026-11-10", `{"billId":"dec"}`)
			f.add("Payment", "-180", "PAYMENT", "2026-11-20", `{"billId":"dec"}`)
		}, nil},
		{"underpaid previous bill", "600", func(f *reconcileFixture) {
			f.addTotalBill("nov", "2026-11", "300")
			f.add("Purchase", "500", "DEBIT", "2026-11-10", `{"billId":"dec"}`)
			f.add("Payment", "-200", "PAYMENT", "2026-11-08", `{"billId":"dec"}`)
		}, ptr(transactions.BillMismatch{Assigned: decimal.NewFromInt(500)})},
		{"purchase older than the history", "100", func(f *reconcileFixture) {
			f.add("Purchase", "100", "DEBIT", "2026-11-10", `{"billId":"dec"}`)
			f.add("August", "70", "DEBIT", "2026-08-10", `{}`)
			f.add("Opening day", "30", "DEBIT", "2026-11-02", `{}`)
		}, nil},
		{"purchase on a bill that is not known", "100", func(f *reconcileFixture) {
			f.add("Purchase", "100", "DEBIT", "2026-11-10", `{"billId":"dec"}`)
			f.add("On the bill before", "30", "DEBIT", "2026-11-03", `{"billId":"nov"}`)
		}, nil},
		{"first day of the first bill", "100", func(f *reconcileFixture) {
			f.add("Purchase", "100", "DEBIT", "2026-11-10", `{"billId":"dec"}`)
			f.add("Stray", "30", "DEBIT", "2026-11-03", `{}`)
		}, ptr(transactions.BillMismatch{Assigned: decimal.NewFromInt(130)})},
		{"estimated purchase in another currency", "1000", func(f *reconcileFixture) {
			f.add("Purchase", "900", "DEBIT", "2026-11-10", `{"billId":"dec"}`)
			id := f.add("Dollars", "20", "DEBIT", "2026-11-11", `{}`)
			f.exec(`UPDATE financial_transactions SET currency_code = 'USD' WHERE id = ?`, id)
		}, ptr(transactions.BillMismatch{Unreadable: true, Assigned: decimal.NewFromInt(900)})},
		{"withdrawn purchase", "100", func(f *reconcileFixture) {
			f.add("Purchase", "100", "DEBIT", "2026-11-10", `{"billId":"dec"}`)
			id := f.add("Withdrawn", "10", "DEBIT", "2026-11-11", `{"billId":"dec"}`)
			f.exec(`UPDATE financial_transactions SET deleted_at = updated_at WHERE id = ?`, id)
		}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReconcileFixture(t)
			f.addTotalBill("dec", "2026-12", tc.total)
			tc.setup(f)
			dueDates, err := transactions.FetchCardDueDates(context.Background(), f.conn)
			if err != nil {
				t.Fatal(err)
			}
			got, found := dueDates.LatestBillMismatch(f.card, time.UTC)
			if found != (tc.want != nil) {
				t.Fatalf("mismatch = %+v, %v, want %+v", got, found, tc.want)
			}
			if tc.want != nil && (got.Unreadable != tc.want.Unreadable || !got.Assigned.Equal(tc.want.Assigned) || got.ExternalID != "dec") {
				t.Errorf("mismatch = %+v, want %+v", got, *tc.want)
			}
		})
	}
}

// A bill that owes nothing and lists only the previous payment took no purchase.
func TestEmptyBillLeavesPurchasesToTheNext(t *testing.T) {
	f := newReconcileFixture(t)
	f.addTotalBill("dec", "2026-12", "0")
	f.add("Payment", "-300", "PAYMENT", "2026-11-05", `{"billId":"dec"}`)
	f.expectDates(map[string]string{f.add("Late", "10", "DEBIT", "2026-12-01", `{}`): "2027-01-09"})
}

// The January bill holds the first installment, which the provider reports
// without a forecast. The others still carry the forecasts from before the
// purchase moved, and are dated too early to have missed that closing.
func TestOutdatedForecastIsNotAnInstallmentPaidAhead(t *testing.T) {
	f := newReconcileFixture(t)
	f.addTotalBill("dec", "2026-12", "100")
	f.add("Purchase", "100", "DEBIT", "2026-11-10", `{"billId":"dec"}`)
	f.addTotalBill("jan", "2027-01", "50")
	f.expectDates(map[string]string{
		f.add("Shoes 1/4", "50", "DEBIT", "2026-11-22", plan(1, 4, "2026-11-22", `,"billId":"jan"`)):               "2027-01-09",
		f.add("Shoes 2/4", "50", "DEBIT", "2026-12-22", plan(2, 4, "2026-11-22", `,"billForecastDate":"2027-01"`)): "2027-02-09",
		f.add("Shoes 3/4", "50", "DEBIT", "2027-01-22", plan(3, 4, "2026-11-22", `,"billForecastDate":"2027-02"`)): "2027-03-09",
		f.add("Shoes 4/4", "50", "DEBIT", "2027-02-22", plan(4, 4, "2026-11-22", `,"billForecastDate":"2027-03"`)): "2027-04-09",
	})
}

// Nor is a forecast on a bill before the one that took the previous installment,
// even if neither bill adds up.
func TestForecastBeforeThePreviousInstallmentIsIgnored(t *testing.T) {
	f := newReconcileFixture(t)
	f.addTotalBill("dec", "2026-12", "100")
	f.addTotalBill("jan", "2027-01", "70")
	f.add("Shoes 1/2", "50", "DEBIT", "2026-11-22", plan(1, 2, "2026-11-22", `,"billId":"jan"`))
	f.expectDates(map[string]string{
		f.add("Shoes 2/2", "50", "DEBIT", "2026-12-22", plan(2, 2, "2026-11-22", `,"billForecastDate":"2026-12"`)): "2027-02-09",
	})
}

// Whatever its own forecast said, the first installment is on the January bill,
// so that bill closed without the second one.
func TestLinkOnAnotherBillThanForecastOutdatesTheLaterForecasts(t *testing.T) {
	f := newReconcileFixture(t)
	f.addTotalBill("jan", "2027-01", "70")
	f.add("Shoes 1/2", "50", "DEBIT", "2026-12-10", plan(1, 2, "2026-12-10", `,"billId":"jan","billForecastDate":"2026-12"`))
	f.expectDates(map[string]string{
		f.add("Shoes 2/2", "50", "DEBIT", "2027-01-10", plan(2, 2, "2026-12-10", `,"billForecastDate":"2027-01"`)): "2027-02-09",
	})
}

// Two installments on one bill mean the second was paid ahead only if the
// provider put both there. An estimate may be wrong; the link is not.
func TestLinkedInstallmentIsTrustedOverTheEstimateBeforeIt(t *testing.T) {
	f := newReconcileFixture(t)
	f.addTotalBill("dec", "2026-12", "100")
	f.expectDates(map[string]string{
		f.add("Shoes 1/3", "50", "DEBIT", "2026-11-10", plan(1, 3, "2026-11-10", "")):                "2026-12-09",
		f.add("Shoes 2/3", "50", "DEBIT", "2026-12-01", plan(2, 3, "2026-11-10", `,"billId":"dec"`)): "2026-12-09",
		f.add("Shoes 3/3", "50", "DEBIT", "2027-01-01", plan(3, 3, "2026-11-10", "")):                "2027-01-09",
	})
}

// Paying one installment ahead does not bring the others forward: they are still
// a bill per month from the last one that came in its turn.
func TestInstallmentPaidAheadLeavesTheOthersInTheirMonth(t *testing.T) {
	for name, tc := range map[string]struct {
		firstDay        string
		january         string // links the first two to the January bill, once closed
		third, last     string
		thirdIn, lastIn string
	}{
		"forecast": {
			firstDay: "2026-12-05", third: `,"billForecastDate":"2027-03"`, last: `,"billForecastDate":"2027-04"`,
			thirdIn: "2027-03-09", lastIn: "2027-04-09",
		},
		"no forecast": {firstDay: "2026-12-05", thirdIn: "2027-03-09", lastIn: "2027-04-09"},
		"January closed": {
			firstDay: "2026-12-05", january: `,"billId":"jan"`, third: `,"billForecastDate":"2027-03"`, last: `,"billForecastDate":"2027-04"`,
			thirdIn: "2027-03-09", lastIn: "2027-04-09",
		},
		"last one paid ahead too": {
			firstDay: "2026-12-05", january: `,"billId":"jan"`, third: `,"billForecastDate":"2027-03"`, last: `,"billForecastDate":"2027-02"`,
			thirdIn: "2027-03-09", lastIn: "2027-02-09",
		},
		"purchase the December bill left out": {
			firstDay: "2026-12-01", january: `,"billId":"jan","billForecastDate":"2027-01"`, third: "", last: "",
			thirdIn: "2027-03-09", lastIn: "2027-04-09",
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newReconcileFixture(t)
			f.addTotalBill("dec", "2026-12", "100")
			f.add("Purchase", "100", "DEBIT", "2026-11-10", `{"billId":"dec"}`)
			onJanuary := `,"billForecastDate":"2027-01"`
			if tc.january != "" {
				f.addTotalBill("jan", "2027-01", "100")
				onJanuary = tc.january
			}
			item := func(number int, day, extra string) string {
				return f.add(fmt.Sprintf("Sofa %d/4", number), "50", "DEBIT", day, plan(number, 4, tc.firstDay, extra))
			}
			f.expectDates(map[string]string{
				item(1, tc.firstDay, onJanuary):  "2027-01-09",
				item(2, "2027-01-05", onJanuary): "2027-01-09",
				item(3, "2027-02-05", tc.third):  tc.thirdIn,
				item(4, "2027-03-05", tc.last):   tc.lastIn,
			})
		})
	}
}

// Paying from the last installment back: its forecast comes before the ones of
// the installments still to come.
func TestLastInstallmentPaidAheadFollowsItsForecast(t *testing.T) {
	f := newReconcileFixture(t)
	f.addTotalBill("dec", "2026-12", "100")
	f.add("Purchase", "100", "DEBIT", "2026-11-10", `{"billId":"dec"}`)
	f.expectDates(map[string]string{
		f.add("Sofa 1/4", "50", "DEBIT", "2026-12-05", plan(1, 4, "2026-12-05", `,"billForecastDate":"2027-01"`)): "2027-01-09",
		f.add("Sofa 2/4", "50", "DEBIT", "2027-01-05", plan(2, 4, "2026-12-05", `,"billForecastDate":"2027-02"`)): "2027-02-09",
		f.add("Sofa 3/4", "50", "DEBIT", "2027-02-05", plan(3, 4, "2026-12-05", `,"billForecastDate":"2027-03"`)): "2027-03-09",
		f.add("Sofa 4/4", "50", "DEBIT", "2026-12-20", plan(4, 4, "2026-12-05", `,"billForecastDate":"2027-01"`)): "2027-01-09",
	})
	f.openTotal("2026-12-21", "100")
}

// A bill can arrive before its links: until then the forecasts on it stand.
func TestInstallmentsPaidAheadStayOnABillWithoutLinks(t *testing.T) {
	f := newReconcileFixture(t)
	f.addTotalBill("dec", "2026-12", "100")
	f.add("Purchase", "100", "DEBIT", "2026-11-10", `{"billId":"dec"}`)
	f.addTotalBill("jan", "2027-01", "150")
	want := map[string]string{}
	for i, month := range []string{"01", "02", "03", "01", "01"} {
		day := utc(t, "2026-12-05").AddDate(0, i, 0).Format(time.DateOnly)
		id := f.add(fmt.Sprintf("Sofa %d/5", i+1), "50", "DEBIT", day, plan(i+1, 5, "2026-12-05", `,"billForecastDate":"2027-`+month+`"`))
		want[id] = "2027-" + month + "-09"
	}
	f.expectDates(want)
}

// Bought on the closing day or right after it and still on that bill, so the next
// installment is on the open bill although it is dated when the cycle ends.
func TestCreditCardTotalCountsTheInstallmentAfterOneOnTheClosedBill(t *testing.T) {
	for _, day := range []string{"02", "03"} {
		t.Run(day, func(t *testing.T) {
			f := newReconcileFixture(t)
			f.addTotalBill("dec", "2026-12", "100")
			f.add("Sofa 1/3", "100", "DEBIT", "2026-12-"+day, plan(1, 3, "2026-12-"+day, `,"billId":"dec"`))
			f.expectDates(map[string]string{
				f.add("Sofa 2/3", "100", "DEBIT", "2027-01-"+day, plan(2, 3, "2026-12-"+day, "")): "2027-01-09",
				f.add("Sofa 3/3", "100", "DEBIT", "2027-02-"+day, plan(3, 3, "2026-12-"+day, "")): "2027-02-09",
			})
			// Not an installment: its own date puts it in the next cycle.
			f.add("Next cycle", "7", "DEBIT", "2027-01-"+day, `{}`)
			f.openTotal("2026-12-20", "100")
			f.openTotal("2027-01-01", "100")
		})
	}
}

// The January bill took the first installment but does not add up. It still
// closed without the second one, which must not go back to it.
func TestMovedInstallmentsStayWhenTheNextBillDoesNotAddUp(t *testing.T) {
	f := newReconcileFixture(t)
	f.addTotalBill("dec", "2026-12", "100")
	f.add("Purchase", "100", "DEBIT", "2026-11-10", `{"billId":"dec"}`)
	f.addTotalBill("jan", "2027-01", "57")
	f.expectDates(map[string]string{
		f.add("Shoes 1/3", "50", "DEBIT", "2026-11-22", plan(1, 3, "2026-11-22", `,"billId":"jan"`)):               "2027-01-09",
		f.add("Shoes 2/3", "50", "DEBIT", "2026-12-22", plan(2, 3, "2026-11-22", `,"billForecastDate":"2027-01"`)): "2027-02-09",
		f.add("Shoes 3/3", "50", "DEBIT", "2027-01-22", plan(3, 3, "2026-11-22", `,"billForecastDate":"2027-02"`)): "2027-03-09",
	})
	dueDates, err := transactions.FetchCardDueDates(context.Background(), f.conn)
	if err != nil {
		t.Fatal(err)
	}
	if got, found := dueDates.LatestBillMismatch(f.card, time.UTC); !found || !got.Assigned.Equal(decimal.NewFromInt(50)) {
		t.Errorf("mismatch = %+v, %v, want 50 assigned", got, found)
	}
}

// A bill that owes nothing and lists only a payment closed without it as well.
func TestForecastOnAnEmptyClosedBillIsOutdated(t *testing.T) {
	f := newReconcileFixture(t)
	f.addTotalBill("dec", "2026-12", "50")
	f.add("Shoes 1/3", "50", "DEBIT", "2026-11-22", plan(1, 3, "2026-11-22", `,"billId":"dec"`))
	f.addTotalBill("jan", "2027-01", "0")
	f.add("Payment", "-50", "PAYMENT", "2026-12-09", `{"billId":"jan"}`)
	f.expectDates(map[string]string{
		f.add("Shoes 3/3", "50", "DEBIT", "2026-12-10", plan(3, 3, "2026-11-22", `,"billForecastDate":"2027-01"`)): "2027-02-09",
	})
}

// The bills of these installments are not known, so nothing says where the later
// ones are: they must not be spread over the current and future bills.
func TestInstallmentsOlderThanTheHistoryAreNotChained(t *testing.T) {
	f := newReconcileFixture(t)
	for _, month := range []string{"10", "11"} {
		f.addTotalBill("bill-"+month, "2026-"+month, "100")
		f.add("Purchase", "100", "DEBIT", "2026-"+month+"-01", `{"billId":"bill-`+month+`"}`)
	}
	f.addTotalBill("bill-12", "2026-12", "50")
	want := map[string]string{}
	add := func(number int, day, extra, due string) {
		want[f.add(fmt.Sprintf("Sofa %d/10", number), "50", "DEBIT", day, plan(number, 10, "2026-05-15", extra))] = due
	}
	add(1, "2026-05-15", `,"billId":"unknown"`, "2026-10-09")
	add(2, "2026-06-15", `,"billId":"unknown"`, "2026-10-09")
	add(3, "2026-07-15", "", "2026-10-09")
	add(5, "2026-09-15", "", "2026-10-09") // inside the history: its own day
	add(7, "2026-11-15", `,"billId":"bill-12"`, "2026-12-09")
	add(8, "2026-12-15", "", "2027-01-09") // after a known one: chained again
	add(9, "2027-01-15", "", "2027-02-09")
	f.expectDates(want)
	f.openTotal("2026-12-20", "50")
}

// Weeks can separate two consecutive bills when the due day changes.
func TestDueDayChangeIsNotAMissingBill(t *testing.T) {
	f := newReconcileFixture(t)
	addBill := func(id, closing, due, total string) {
		f.addBill(bill{AccountID: f.card, ExternalID: id, ClosingDate: utc(t, closing), DueDate: utc(t, due)})
		f.exec(`UPDATE financial_bills SET total_amount = ?, currency_code = 'BRL' WHERE external_id = ?`, total, id)
	}
	addBill("oct", "2026-09-28", "2026-10-05", "300")
	addBill("nov", "2026-11-18", "2026-11-25", "320")
	f.add("Purchase", "500", "DEBIT", "2026-10-10", `{"billId":"nov"}`)
	f.add("Payment", "-300", "PAYMENT", "2026-10-05", `{"billId":"nov"}`)
	f.expectDates(map[string]string{f.add("October", "10", "DEBIT", "2026-10-20", `{}`): "2026-11-25"})

	// The bill before it is known, so its payment is not an early one.
	dueDates, err := transactions.FetchCardDueDates(context.Background(), f.conn)
	if err != nil {
		t.Fatal(err)
	}
	if got, found := dueDates.LatestBillMismatch(f.card, time.UTC); !found || !got.Assigned.Equal(decimal.NewFromInt(510)) {
		t.Errorf("mismatch = %+v, %v, want 510 assigned", got, found)
	}
}

// A due date put off to the first working day skips a calendar month.
func TestDueDatePutOffIntoTheNextMonthIsNotAMissingBill(t *testing.T) {
	f := newReconcileFixture(t)
	f.addBill(bill{AccountID: f.card, ExternalID: "oct", ClosingDate: utc(t, "2026-10-23"), DueDate: utc(t, "2026-10-30")})
	f.addBill(bill{AccountID: f.card, ExternalID: "nov", ClosingDate: utc(t, "2026-11-23"), DueDate: utc(t, "2026-12-01")})
	f.expectDates(map[string]string{f.add("November", "10", "DEBIT", "2026-11-05", `{}`): "2026-12-01"})
}

func TestWrongTypeInCardMetadataKeepsTheBill(t *testing.T) {
	f := newReconcileFixture(t)
	f.addTotalBill("dec", "2026-12", "100")
	f.expectDates(map[string]string{
		f.add("Purchase", "100", "DEBIT", "2026-12-10", `{"billId":"dec","cardNumber":1234}`): "2026-12-09",
		f.add("No bill", "10", "DEBIT", "2026-12-10", `{"billId":7,"cardNumber":1234}`):       "2027-01-09",
	})
}

// Before any purchase is linked to the closed bill, one the provider already
// forecasts on the open bill is part of the open debt, as in the other reports.
func TestCreditCardTotalFollowsTheForecastNearTheClosing(t *testing.T) {
	f := newReconcileFixture(t)
	f.addTotalBill("dec", "2026-12", "100")
	f.add("Forecast in January", "80", "DEBIT", "2026-12-01", `{"billForecastDate":"2027-01"}`)
	f.add("Forecast in December", "9", "DEBIT", "2026-12-01", `{"billForecastDate":"2026-12"}`)
	f.openTotal("2026-12-05", "80")

	// Inside the cycle, a forecast alone does not take a purchase out of it.
	f.add("Forecast in February", "4", "DEBIT", "2026-12-04", `{"billForecastDate":"2027-02"}`)
	f.openTotal("2026-12-05", "84")
}
