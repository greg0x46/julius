package flash

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/greg0x46/julius/internal/pluggy"
)

// testItem builds a movement; minute orders it.
func testItem(t *testing.T, id, kind, status, cents string, minute int, benefits ...string) movement {
	t.Helper()
	amount := json.Number(cents)
	at := time.Date(2026, 1, 2, 12, minute, 0, 0, time.UTC).Format(time.RFC3339)
	m, err := mapItem(statementItem{ID: id, Amount: &amount, Date: at, Type: kind, Status: status, BenefitIDs: benefits})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestStatementBalance(t *testing.T) {
	item := func(id, kind, status, cents string, minute int, benefits ...string) movement {
		return testItem(t, id, kind, status, cents, minute, benefits...)
	}
	const pay, deposit = "OPEN_LOOP_PAYMENT", "DEPOSIT"
	in := item("in", deposit, "COMPLETED", "10000", 1, "meal")
	out := item("out", pay, "COMPLETED", "2501", 2, "meal")
	other := item("other", deposit, "COMPLETED", "5000", 1, "flex")
	page := func(movements ...movement) statementPage { return statementPage{movements: movements} }
	for name, c := range map[string]struct {
		pages      []statementPage
		meal, flex string
	}{
		"credits minus debits":     {[]statementPage{page(out), page(other, in)}, "74.99", "50"},
		"held payment":             {[]statementPage{page(item("h", pay, "AUTHORIZED", "1000", 3, "meal"), in)}, "90", ""},
		"pending deposit":          {[]statementPage{page(item("h", deposit, "PENDING", "1000", 3, "meal"), in)}, "100", ""},
		"cancelled payment":        {[]statementPage{page(item("c", pay, "CANCELED", "1000", 3, "meal"), in)}, "100", ""},
		"drains in listed order":   {[]statementPage{page(item("m", pay, "COMPLETED", "9000", 3, "meal", "flex"), out, other, in)}, "0", "34.99"},
		"cancelled mixed":          {[]statementPage{page(item("m", pay, "CANCELED", "9000", 3, "meal", "flex"), out, other, in)}, "74.99", "50"},
		"division does not fit":    {[]statementPage{page(item("m", pay, "COMPLETED", "100", 3, "meal", "flex"), out, other, in)}, "", ""},
		"cancelled before a mixed": {[]statementPage{page(item("m", pay, "COMPLETED", "9000", 3, "meal", "flex"), item("c", pay, "CANCELED", "1000", 2, "meal"), other, in)}, "", ""},
		"cancelled, no effect":     {[]statementPage{page(item("m", pay, "COMPLETED", "12000", 3, "meal", "flex"), item("c", pay, "CANCELED", "1000", 4, "meal"), other, in)}, "0", "30"},
		"declined never held":      {[]statementPage{page(item("m", pay, "COMPLETED", "12000", 3, "meal", "flex"), item("c", pay, "DECLINED", "5000", 2, "meal"), other, in)}, "0", "30"},
		"cancelled long before":    {[]statementPage{page(item("m", pay, "COMPLETED", "12000", 31*24*60, "meal", "flex"), item("c", pay, "CANCELED", "5000", 2, "meal"), other, in)}, "0", "30"},
		"cancelled mixed before":   {[]statementPage{page(item("m", pay, "COMPLETED", "6000", 5, "flex", "meal"), item("more", deposit, "COMPLETED", "10000", 4, "meal"), item("c", pay, "CANCELED", "12000", 3, "meal", "flex"), other, in)}, "", ""},
		"unknown spreads":          {[]statementPage{page(item("m", pay, "COMPLETED", "12000", 3, "flex", "meal"), item("b", deposit, "COMPLETED", "5000", 2, "flex"), item("a", pay, "COMPLETED", "1000", 1, "flex"), in)}, "", ""},
		"unknown spreads back":     {[]statementPage{page(item("z", pay, "COMPLETED", "9000", 5, "flex"), item("m", pay, "COMPLETED", "12000", 3, "meal", "flex"), other, in)}, "", ""},
		"zero mixed":               {[]statementPage{page(item("m", pay, "COMPLETED", "0", 3, "meal", "flex"), other, in)}, "100", "50"},
		"negative is unknown":      {[]statementPage{page(out, other)}, "", "50"},
		"once negative is unknown": {[]statementPage{page(item("late", deposit, "COMPLETED", "9000", 5, "meal"), out)}, "", ""},
		"rejected is unknown":      {[]statementPage{page(in), {rejections: []pluggy.RejectedRecord{{}}}}, "", ""},
	} {
		got := map[string]string{}
		for _, b := range splitByBenefit("e", c.pages, divisions{}, nil) {
			if b.balance != nil {
				got[b.id] = b.balance.String()
			}
		}
		if got["meal"] != c.meal || got["flex"] != c.flex {
			t.Errorf("%s: %v, want meal %q flex %q", name, got, c.meal, c.flex)
		}
	}
}

func TestMergeAccountsKeepsNamesAndChoices(t *testing.T) {
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	some, zero := decimal.NewFromInt(10), decimal.Zero
	selected := func(accounts []Account) string {
		var names []string
		for _, a := range accounts {
			if a.Selected {
				names = append(names, a.ID+"="+a.Name)
			}
		}
		return strings.Join(names, ", ")
	}
	found := []Account{
		{ID: "former", LastMovement: now.AddDate(-1, 0, 0)},
		{ID: "spent", Balance: &zero, LastMovement: now.AddDate(0, 0, -94)},
		{ID: "drained", Balance: &zero, LastMovement: now.AddDate(0, 0, -2)},
		{ID: "used", Balance: &some, LastMovement: now},
	}
	accounts := mergeAccounts(nil, found, nil)
	if got := selected(accounts); len(accounts) != 4 || got != "used=Benefício 1, drained=Benefício 2" {
		t.Fatalf("defaults: %s", got)
	}

	accounts[0].Name = "Refeição"
	accounts[3].Chosen = true // the owner left the former employer out
	for i := range found {
		found[i].Balance, found[i].LastMovement = &some, now
	}
	accounts = mergeAccounts(accounts, found, nil)
	if got := selected(accounts); got != "used=Refeição, drained=Benefício 2, spent=Benefício 3" {
		t.Fatalf("after another sync: %s", got)
	}

	// Deselected while its first import ran: it is an account now, keep it synced.
	accounts = mergeAccounts(accounts, found, map[string]bool{"former": true})
	if got := selected(accounts); !strings.Contains(got, "former=") {
		t.Fatalf("an imported account was left behind: %s", got)
	}
}

func TestDivisionIsKept(t *testing.T) {
	const pay, deposit = "OPEN_LOOP_PAYMENT", "DEPOSIT"
	saved := divisions{}
	split := func(mixStatus, mixCents, heldStatus string) string {
		statement := []statementPage{{movements: []movement{
			testItem(t, "mix", pay, mixStatus, mixCents, 3, "meal", "flex"),
			testItem(t, "held", pay, heldStatus, "2000", 2, "meal"),
			testItem(t, "b", deposit, "COMPLETED", "5000", 1, "flex"),
			testItem(t, "a", deposit, "COMPLETED", "10000", 1, "meal"),
		}}}
		var got []string
		for _, b := range splitByBenefit("e", statement, saved, nil) {
			for _, record := range b.pages[0].Transactions {
				if strings.HasPrefix(record.ExternalID, "mix") {
					got = append(got, record.ExternalID+" "+record.Amount.String())
				}
			}
			balance := "unknown"
			if b.balance != nil {
				balance = b.balance.String()
			}
			got = append(got, b.id+"="+balance)
		}
		slices.Sort(got)
		if hasRejections(statement) {
			got = append(got, "rejected")
		}
		return strings.Join(got, ", ")
	}
	for _, step := range []struct{ name, mix, cents, held, want string }{
		{"both held", "AUTHORIZED", "12000", "AUTHORIZED", "flex=10, meal=0, mix:flex -40, mix:meal -80"},
		{"hold cancelled", "AUTHORIZED", "12000", "CANCELED", "flex=10, meal=20, mix:flex -40, mix:meal -80"},
		{"settled", "COMPLETED", "12000", "CANCELED", "flex=10, meal=20, mix:flex -40, mix:meal -80"},
		{"amount changed after settling", "COMPLETED", "9000", "CANCELED", "flex=unknown, meal=unknown, rejected"},
		{"and back", "COMPLETED", "12000", "CANCELED", "flex=10, meal=20, mix:flex -40, mix:meal -80"},
	} {
		if got := split(step.mix, step.cents, step.held); got != step.want {
			t.Errorf("%s: %s\nwant %s", step.name, got, step.want)
		}
	}
}
