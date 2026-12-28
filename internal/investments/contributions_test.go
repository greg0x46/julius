package investments_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/greg0x46/julius/internal/db"
	"github.com/greg0x46/julius/internal/exchange"
	"github.com/greg0x46/julius/internal/investments"
	"github.com/greg0x46/julius/internal/valuation"
)

func (f *ledgerFixture) ratesOn(on time.Time) *valuation.Valuation {
	return valuation.New(exchange.New(f.conn, nil), on)
}

func (f *ledgerFixture) netContributions(from *time.Time, to, after time.Time) investments.NetContributions {
	f.t.Helper()
	got, err := f.portfolio(period(from, to)).NetContributions(f.ctx, valuation.New(exchange.New(f.conn, nil), to), after)
	if err != nil {
		f.t.Fatalf("NetContributions: %v", err)
	}
	return got
}

// Purchases made before the first price still count.
func TestNetContributionsCountFlowsBeforeTheFirstPrice(t *testing.T) {
	f := newLedgerFixture(t)
	holding := equity("30")
	id := f.addHolding(holding)
	for _, on := range []int{1, 5, 10} {
		f.addMovement(id, "inflow", "1000", "10", day(on))
	}
	f.recordQuote(holding, "2026-09-08T12:00:00Z", "2000")
	f.recordQuote(holding, "2026-09-20T12:00:00Z", "3000")

	totals := f.portfolio(period(dayRef(3), day(20))).Totals
	sameDecimal(t, "measured contributions", totals.Contributions, "1000")
	got := f.netContributions(dayRef(3), day(20), day(2))
	sameDecimal(t, "net", got.Net, "2000")
	if got.Partial || got.Since == nil || !got.Since.Equal(day(1)) {
		t.Fatalf("got %+v, want complete since the first purchase", got)
	}
}

// A holding the provider sends without movements has unknown contributions.
func TestNetContributionsArePartialWithoutMovements(t *testing.T) {
	f := newLedgerFixture(t)
	holding := equity("10")
	f.addHolding(holding)
	f.recordQuote(holding, "2026-09-01T12:00:00Z", "1000")
	f.recordQuote(holding, "2026-09-20T12:00:00Z", "1100")
	if got := f.netContributions(dayRef(3), day(20), day(2)); !got.Partial || !got.Net.IsZero() || got.Since == nil {
		t.Fatalf("got %+v, want partial", got)
	}
}

// A holding without a price, sold inside the period, has no known result, but
// the sale still offsets the purchase it paid for.
func TestNetContributionsCountPositionsThePeriodCannotMeasure(t *testing.T) {
	f := newLedgerFixture(t)
	old, bought := f.addPosition(f.custodyID, "Old"), f.addPosition(f.custodyID, "New")
	f.deposit("1000", day(1))
	f.buy(old, day(1), "1000", "10")
	f.sell(old, day(10), "1000", "10")
	f.buy(bought, day(10), "1000", "10")

	unmeasured := positionsOf(f.portfolio(period(dayRef(3), day(20))))["Old"]
	if unmeasured.UnavailableReason != investments.YieldReasonNoPrice || !unmeasured.ClosedAsOfTo {
		t.Fatalf("the unpriced closed holding should be reported as unavailable: %+v", unmeasured)
	}
	got := f.netContributions(dayRef(3), day(20), day(2))
	sameDecimal(t, "net", got.Net, "0")
	if got.Partial || got.Since == nil || !got.Since.Equal(day(1)) {
		t.Fatalf("got %+v, want complete since the first purchase", got)
	}
}

// A dividend leaves the holding without being a withdrawal.
func TestValueFlowsTellIncomeFromContributions(t *testing.T) {
	for kind, income := range map[string]bool{"INTEREST": true, "DIVIDEND": true, "INCOME": true, "TAX": true, "FEE": true, "AMORTIZATION": false, "SELL": false} {
		f := newLedgerFixture(t)
		id := f.addHolding(equity("10"))
		f.addMovement(id, "inflow", "1000", "10", day(5))
		f.addMovement(id, "outflow", "200", "", day(8))
		f.exec(`UPDATE financial_investment_transactions SET movement_type = ? WHERE direction = 'outflow'`, kind)
		valued := valuation.New(exchange.New(f.conn, nil), day(20))
		flows, err := f.portfolio(period(dayRef(3), day(20))).ValueFlows(f.ctx, f.conn, valued, f.ratesOn, day(2))
		if err != nil || len(flows) != 2 {
			t.Fatalf("%s: flows = %+v, %v", kind, flows, err)
		}
		for _, flow := range flows {
			if out := flow.Cash.IsNegative(); flow.Income != (out && income) || out && flow.Cash.String() != "-200" {
				t.Errorf("%s: flow = %+v", kind, flow)
			}
		}
	}
}

// Money enters with the deposit where the account holds its own cash, and with
// the purchase where the cash is a bank's or the provider's.
func TestValueFlowsPerAccountAndOperation(t *testing.T) {
	f := newLedgerFixture(t)
	linked, err := investments.CreateAccount(f.ctx, f.conn, investments.AccountInput{Name: "Vinculada", FinancialAccountID: &f.bankID})
	if err != nil {
		t.Fatal(err)
	}
	f.addInvestmentMovement()
	if _, err := investments.ListAccounts(f.ctx, f.conn); err != nil {
		t.Fatal(err)
	}
	f.exec(`DELETE FROM financial_investment_transactions`)
	insert := func(account, kind string) {
		now := db.FormatTime(time.Now())
		f.exec(`INSERT INTO investment_operations (id, account_id, kind, occurred_on, amount, fees, taxes, created_at, updated_at)
			VALUES (?, ?, ?, '2026-09-05', '100', '2', '1', ?, ?)`, uuid.NewString(), account, kind, now, now)
	}
	kinds := []string{"initial_balance", "deposit", "withdrawal", "buy", "sell", "income", "fee", "tax", "valuation", "transfer_out", "transfer_in"}
	bankCash := map[string]string{"buy": "103", "sell": "-97", "transfer_out": "-100", "transfer_in": "100"}
	for name, tc := range map[string]struct {
		account string
		want    map[string]string
	}{
		"own cash": {f.custodyID, map[string]string{"deposit": "100", "withdrawal": "-100", "income": "100", "fee": "-100", "tax": "-100", "transfer_out": "-100", "transfer_in": "100"}},
		"linked":   {linked.ID, bankCash}, "integrated": {"integrated:" + f.sourceID, bankCash},
	} {
		for _, kind := range kinds {
			f.exec(`DELETE FROM investment_operations`)
			insert(tc.account, kind)
			valued := valuation.New(exchange.New(f.conn, nil), day(20))
			flows, err := investments.Portfolio{}.ValueFlows(f.ctx, f.conn, valued, f.ratesOn, day(4))
			if err != nil {
				t.Fatal(err)
			}
			want, moves := tc.want[kind]
			if !moves {
				if len(flows) != 0 {
					t.Errorf("%s %s: %+v, want none", name, kind, flows)
				}
				continue
			}
			income := kind == "income" || kind == "fee" || kind == "tax"
			if len(flows) != 1 || flows[0].Cash.String() != want || flows[0].Income != income || !flows[0].Day.Equal(day(5)) || !flows[0].Linked.IsZero() || !flows[0].Paid.Equal(flows[0].Cash) {
				t.Errorf("%s %s: %+v, want %s, income %v", name, kind, flows, want, income)
			}
			if later, err := (investments.Portfolio{}).ValueFlows(f.ctx, f.conn, valued, f.ratesOn, day(5)); err != nil || len(later) != 0 {
				t.Errorf("%s %s after its day: %+v, %v", name, kind, later, err)
			}
		}
	}
}

func TestValueFlowsOfTaxesAndLinkedDeposits(t *testing.T) {
	f := newLedgerFixture(t)
	id := f.addHolding(equity("10"))
	f.addMovement(id, "outflow", "200", "2", day(8))
	f.exec(`UPDATE financial_investment_transactions SET movement_type = 'TAX'`)
	deposit := f.deposit("500", day(9))
	f.link(deposit.ID, f.addBankTransaction("-200", day(9)), "200")
	f.link(deposit.ID, f.addBankTransaction("-100", day(10)), "100")
	valued := valuation.New(exchange.New(f.conn, nil), day(20))
	flows, err := f.portfolio(period(dayRef(3), day(20))).ValueFlows(f.ctx, f.conn, valued, f.ratesOn, day(2))
	if err != nil || len(flows) != 2 {
		t.Fatalf("flows = %+v, %v", flows, err)
	}
	for _, flow := range flows {
		if tax := flow.Day.Equal(day(8)); flow.Income != tax || flow.Linked.Equal(decimal.NewFromInt(300)) == tax {
			t.Errorf("flow = %+v", flow)
		}
	}
}

// A holding without a price, bought and sold in the period, is left out of the
// portfolio; its flows still happened.
func TestValueFlowsCountPositionsThePeriodOmits(t *testing.T) {
	f := newLedgerFixture(t)
	id := f.addHolding(equity("0"))
	f.addMovement(id, "inflow", "1000", "10", day(1))
	f.addMovement(id, "outflow", "1000", "10", day(10))
	portfolio := f.portfolio(period(dayRef(12), day(20)))
	if portfolio.Totals.PositionsTotal != 0 {
		t.Fatalf("the holding is listed: %+v", portfolio.Totals)
	}
	flows, err := portfolio.ValueFlows(f.ctx, f.conn, valuation.New(exchange.New(f.conn, nil), day(20)), f.ratesOn, day(2))
	if err != nil || len(flows) != 1 || flows[0].Cash.String() != "-1000" {
		t.Fatalf("flows = %+v, %v", flows, err)
	}
}

// Living off the dividends does not undo the deposits.
func TestNetContributionsLeaveIncomeOut(t *testing.T) {
	f := newLedgerFixture(t)
	id := f.addHolding(equity("10"))
	f.addMovement(id, "inflow", "1000", "10", day(5))
	f.addMovement(id, "outflow", "800", "", day(8))
	f.exec(`UPDATE financial_investment_transactions SET movement_type = 'DIVIDEND' WHERE direction = 'outflow'`)
	sameDecimal(t, "net", f.netContributions(dayRef(3), day(20), day(2)).Net, "1000")
}
