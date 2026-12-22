package transactions_test

import (
	"context"
	"testing"
	"time"

	"github.com/greg0x46/julius/internal/money"
	"github.com/greg0x46/julius/internal/settings"
	"github.com/greg0x46/julius/internal/transactions"
)

// The card's cycle decides only which month a purchase counts in. The list
// itself keeps running by purchase date, one header per week.
func TestPeriodBasisPaidAtFollowsCardCycleWithoutReorderingList(t *testing.T) {
	f := newFixture(t)
	f.setPreference(settings.KeyTransactionsPeriodBasis, settings.PeriodBasisPaidAt)
	card := f.addAccount(account{CurrencyCode: strp("BRL"), AccountType: strp("CREDIT")})
	bank := f.addAccount(account{CurrencyCode: strp("BRL"), AccountType: strp("BANK")})
	closing := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)
	f.addBill(bill{AccountID: card, ExternalID: "march", ClosingDate: closing, DueDate: time.Date(2026, 3, 9, 0, 0, 0, 0, time.UTC)})

	add := func(acc string, at time.Time) string {
		return f.addTransaction(txn{
			AccountID: acc, Amount: strp("-10.00"), AmountInAccountCurrency: strp("-10.00"),
			CurrencyCode: strp("BRL"), OccurredAt: &at, ProviderStatus: strp("POSTED"), MovementType: strp("DEBIT"),
		})
	}
	// 22:00 in Sao Paulo on the closing day is already the 3rd in UTC.
	closingNight := add(card, time.Date(2026, 3, 3, 1, 0, 0, 0, time.UTC))
	bankLate := add(bank, time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC))
	openCycle := add(card, time.Date(2026, 3, 5, 12, 0, 0, 0, time.UTC))
	february := add(card, time.Date(2026, 2, 20, 12, 0, 0, 0, time.UTC))
	bankEarly := add(bank, time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC))

	query := func(month time.Month, last int) transactions.Result {
		t.Helper()
		result, err := transactions.Query(context.Background(), f.conn, transactions.QueryRequest{
			Timezone: "America/Sao_Paulo", GroupBy: money.GroupWeek, Page: 1, PageSize: 50,
			Filters: transactions.Filters{
				DateFrom: &money.Date{Year: 2026, Month: month, Day: 1},
				DateTo:   &money.Date{Year: 2026, Month: month, Day: last},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	march := query(time.March, 31)
	want := []string{bankLate, closingNight, bankEarly, february}
	if len(march.Items) != len(want) {
		t.Fatalf("March has %d items, want %d", len(march.Items), len(want))
	}
	seen := map[string]bool{}
	for i, id := range want {
		if march.Items[i].ID != id {
			t.Fatalf("March items[%d] = %s, want %s (purchase date descending)", i, march.Items[i].ID, id)
		}
		key := march.Items[i].GroupKey
		if seen[key] && march.Items[i-1].GroupKey != key {
			t.Fatalf("week %s appears twice", key)
		}
		seen[key] = true
	}
	if april := query(time.April, 30); len(april.Items) != 1 || april.Items[0].ID != openCycle {
		t.Fatalf("April items = %+v, want only the purchase made after closing", april.Items)
	}
}
