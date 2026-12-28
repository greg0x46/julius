package investments_test

import (
	"testing"
	"time"

	"github.com/greg0x46/julius/internal/exchange"
	"github.com/greg0x46/julius/internal/investments"
	"github.com/greg0x46/julius/internal/valuation"
)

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
