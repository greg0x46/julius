package investments

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/shopspring/decimal"

	dbtypes "github.com/greg0x46/julius/internal/db/types"
	"github.com/greg0x46/julius/internal/money"
	"github.com/greg0x46/julius/internal/valuation"
)

// positionFlow is a dated money movement of a position in its own currency.
// opening marks a balance registered as already held, not money put in.
type positionFlow struct {
	day     time.Time
	cash    decimal.Decimal
	opening bool
	income  bool
}

func positionFlows(events []flowEvent, to time.Time) []positionFlow {
	var flows []positionFlow
	for _, event := range events {
		if !event.day.After(to) {
			flows = append(flows, positionFlow{day: event.day, cash: event.cash, opening: event.opening, income: event.income})
		}
	}
	return flows
}

// Flow is money entering (+) or leaving (−) the invested value, in BRL.
type Flow struct {
	Day  time.Time
	Cash decimal.Decimal
	// Paid is Cash at the exchange rate of its own day instead of the valuation's.
	Paid decimal.Decimal
	// Income says the money is what the investments themselves paid or cost
	// (dividend, interest, fee, tax), not a contribution or withdrawal.
	Income bool
	// Linked is the part of Cash a bank transaction already stands for.
	Linked decimal.Decimal
}

// ValueFlows lists the flows of the invested value after `after`, those dated
// ahead included: the value counts them already. A manual account that is not
// linked to a bank holds its own cash, so there money enters with the deposit
// and buying moves nothing; everywhere else it enters with the purchase.
// Opening balances were already held. valuedOn values a day still at its own
// rate; without one, Paid falls back to Cash. A flow without an exchange rate is left
// out.
func (p Portfolio) ValueFlows(ctx context.Context, q Querier, valued *valuation.Valuation, valuedOn func(time.Time) *valuation.Valuation, after time.Time) ([]Flow, error) {
	flows, err := operationFlows(ctx, q, valued, valuedOn, after)
	if err != nil {
		return nil, err
	}
	add := func(position PortfolioPosition) error {
		if position.Source == PositionSourceManual {
			return nil // read from its operations
		}
		for _, flow := range position.knownFlows {
			if flow.opening || !flow.day.After(after) {
				continue
			}
			cash, err := valued.Convert(ctx, flow.cash, position.CurrencyCode)
			if errors.Is(err, valuation.ErrMissingRate) {
				continue
			}
			if err != nil {
				return err
			}
			paid, err := paidOn(ctx, valuedOn, flow.day, flow.cash, cash, position.CurrencyCode)
			if err != nil {
				return err
			}
			flows = append(flows, Flow{Day: flow.day, Cash: cash, Paid: paid, Income: flow.income})
		}
		return nil
	}
	for _, group := range p.Groups {
		for _, position := range group.Positions {
			if err := add(position); err != nil {
				return nil, err
			}
		}
	}
	for _, position := range p.omitted {
		if err := add(*position); err != nil {
			return nil, err
		}
	}
	return flows, nil
}

// paidOn is native at the rate of day, or fallback when that is unknown.
func paidOn(ctx context.Context, valuedOn func(time.Time) *valuation.Valuation, day time.Time, native, fallback decimal.Decimal, currency string) (decimal.Decimal, error) {
	if currency == money.BRL {
		return fallback, nil
	}
	paid, err := valuedOn(day).Convert(ctx, native, currency)
	if errors.Is(err, valuation.ErrMissingRate) {
		return fallback, nil
	}
	return paid, err
}

func operationFlows(ctx context.Context, q Querier, valued *valuation.Valuation, valuedOn func(time.Time) *valuation.Valuation, after time.Time) ([]Flow, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT o.kind, o.occurred_on, o.amount, o.fees, o.taxes, COALESCE(a.currency_code, 'BRL'),
			CASE WHEN a.kind = 'manual' AND a.financial_account_id IS NULL THEN 1 ELSE 0 END,
			o.id, r.amount
		FROM investment_operations o
		JOIN investment_accounts a ON a.id = o.account_id
		LEFT JOIN investment_reconciliations r ON r.operation_id = o.id AND r.financial_transaction_id IS NOT NULL
		WHERE o.kind NOT IN ('initial_balance', 'valuation') AND o.occurred_on > ?
		ORDER BY o.occurred_on, o.id`, formatDate(after))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type operationFlow struct {
		Flow
		id, currency string
	}
	var native []operationFlow
	for rows.Next() {
		var kind, amount, fees, taxes, currency string
		var day *time.Time
		var ownCash int
		var id string
		var linked sql.NullString
		if err := rows.Scan(&kind, dbtypes.Date(&day), dbtypes.Decimal(&amount), dbtypes.Decimal(&fees), dbtypes.Decimal(&taxes), &currency, &ownCash, dbtypes.ID(&id), dbtypes.Decimal(&linked)); err != nil {
			return nil, err
		}
		if day == nil {
			continue
		}
		var parts [3]decimal.Decimal
		for i, raw := range []string{amount, fees, taxes} {
			if parts[i], err = decimal.NewFromString(raw); err != nil {
				return nil, err
			}
		}
		value, costs := parts[0], parts[1].Add(parts[2])
		flow := Flow{Day: Day(*day)}
		switch kind := OperationKind(kind); {
		case kind == OperationTransferIn:
			flow.Cash = value
		case kind == OperationTransferOut:
			flow.Cash = value.Neg()
		case ownCash == 1 && kind == OperationDeposit:
			flow.Cash = value
		case ownCash == 1 && kind == OperationWithdrawal:
			flow.Cash = value.Neg()
		case ownCash == 1 && kind == OperationIncome:
			flow.Cash, flow.Income = value, true
		case ownCash == 1 && (kind == OperationFee || kind == OperationTax):
			flow.Cash, flow.Income = value.Neg(), true
		case ownCash == 0 && kind == OperationBuy:
			flow.Cash = value.Add(costs)
		case ownCash == 0 && kind == OperationSell:
			flow.Cash = value.Sub(costs).Neg()
		default:
			continue
		}
		// One row per link: the operation's flow is listed once.
		if last := len(native) - 1; last < 0 || native[last].id != id {
			native = append(native, operationFlow{flow, id, currency})
		}
		if linked.Valid {
			amount, err := decimal.NewFromString(linked.String)
			if err != nil {
				return nil, err
			}
			last := &native[len(native)-1]
			last.Linked = last.Linked.Add(amount.Abs())
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Converting may query: SQLite has a single connection, so release it first.
	if err := rows.Close(); err != nil {
		return nil, err
	}
	var flows []Flow
	for _, flow := range native {
		cash, err := valued.Convert(ctx, flow.Cash, flow.currency)
		if errors.Is(err, valuation.ErrMissingRate) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if flow.Paid, err = paidOn(ctx, valuedOn, flow.Day, flow.Cash, cash, flow.currency); err != nil {
			return nil, err
		}
		// Only money of a manual account, always in BRL, can be linked.
		if flow.Linked = decimal.Min(flow.Linked, cash.Abs()); cash.IsNegative() {
			flow.Linked = flow.Linked.Neg()
		}
		flow.Cash = cash
		flows = append(flows, flow.Flow)
	}
	return flows, nil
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
// the period it needs no price: a flow dated before the first price counts,
// and so do those of positions the period leaves out. Opening balances are not
// contributions, nor is income a withdrawal.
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
			if flow.opening || flow.income || !flow.day.After(after) {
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
