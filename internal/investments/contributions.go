package investments

import (
	"context"
	"errors"
	"time"

	"github.com/shopspring/decimal"

	"github.com/greg0x46/julius/internal/valuation"
)

// positionFlow is a dated money movement of a position in its own currency.
// opening marks a balance registered as already held, not money put in.
type positionFlow struct {
	day     time.Time
	cash    decimal.Decimal
	opening bool
}

func positionFlows(events []flowEvent, to time.Time) []positionFlow {
	var flows []positionFlow
	for _, event := range events {
		if !event.day.After(to) {
			flows = append(flows, positionFlow{day: event.day, cash: event.cash, opening: event.opening})
		}
	}
	return flows
}

// NetContributions is the money put into the positions minus the money taken out.
type NetContributions struct {
	Net decimal.Decimal
	// Since is the first day any position is known to have held capital, which
	// may precede the measured days; nil when none did.
	Since *time.Time
	// Partial says some position's movements are missing or could not be
	// converted, so Net may be off.
	Partial bool
}

// NetContributions sums the flows after `after`, in BRL. Unlike the totals of
// the period it needs no price: a flow dated before the first price counts.
// and so do those of positions the period leaves out. Opening balances are not
// contributions.
func (p Portfolio) NetContributions(ctx context.Context, valued *valuation.Valuation, after time.Time) (NetContributions, error) {
	result := NetContributions{}
	held := func(day time.Time) {
		if result.Since == nil || day.Before(*result.Since) {
			result.Since = &day
		}
	}
	add := func(position PortfolioPosition, measured bool) error {
		moved := false
		if position.openingBRL.IsPositive() {
			held(position.OpeningOn)
		}
		for _, flow := range position.knownFlows {
			held(flow.day)
			if flow.opening || !flow.day.After(after) {
				continue
			}
			moved = true
			cash, err := valued.Convert(ctx, flow.cash, position.CurrencyCode)
			if errors.Is(err, valuation.ErrMissingRate) {
				result.Partial = true
				continue
			}
			if err != nil {
				return err
			}
			result.Net = result.Net.Add(cash)
		}
		// An omitted position only matters when it moved money.
		if !position.HistoryComplete && (measured || moved) {
			result.Partial = true
		}
		return nil
	}
	for _, group := range p.Groups {
		for _, position := range group.Positions {
			if err := add(position, true); err != nil {
				return NetContributions{}, err
			}
		}
	}
	for _, position := range p.omitted {
		if err := add(*position, false); err != nil {
			return NetContributions{}, err
		}
	}
	return result, nil
}
