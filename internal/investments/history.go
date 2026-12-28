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

// DayValues is what the investment book held at the end of one day, by native
// currency. Complete is false when some holding could not be priced that day,
// so the sum would understate it.
type DayValues struct {
	Balances money.Balances
	Complete bool
}

// ValuesOn is the investment book at the end of each of days (ascending, one
// calendar day each), derived from the operation ledgers, the price series and
// the provider movements. It applies the same rules as ManualNetWorth for the
// manual book — a dated valuation or the latest quote on or before the day,
// else cost, plus book cash that is not already a linked bank account — so
// its last day agrees with today's figure. Provider holdings have no dated
// balance: they are today's quantity, rebuilt backwards, times the latest
// price known that day, and a day before any price is incomplete rather than
// zero.
func ValuesOn(ctx context.Context, q Querier, days []time.Time) ([]DayValues, error) {
	values := make([]DayValues, len(days))
	for i := range values {
		values[i] = DayValues{Balances: money.Balances{}, Complete: true}
	}
	if len(days) == 0 {
		return values, nil
	}
	if err := addManualValues(ctx, q, days, values); err != nil {
		return nil, err
	}
	if err := addSyncedValues(ctx, q, days, values); err != nil {
		return nil, err
	}
	return values, nil
}

type manualHolding struct {
	positionID, assetID string
	quoted              bool
}

func addManualValues(ctx context.Context, q Querier, days []time.Time, values []DayValues) error {
	accounts, err := ListAccounts(ctx, q)
	if err != nil {
		return err
	}
	rows, err := q.QueryContext(ctx, `
		SELECT p.id, p.account_id, p.asset_id, a.quote_source
		FROM investment_positions p JOIN investment_assets a ON a.id = p.asset_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	holdings := map[string][]manualHolding{}
	for rows.Next() {
		var h manualHolding
		var accountID string
		var quoteSource sql.NullString
		if err := rows.Scan(dbtypes.ID(&h.positionID), dbtypes.ID(&accountID), dbtypes.ID(&h.assetID), &quoteSource); err != nil {
			return err
		}
		h.quoted = quoteSource.Valid && quoteSource.String != ""
		holdings[accountID] = append(holdings[accountID], h)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()

	quotes := map[string][]AssetQuote{}
	for _, account := range accounts {
		// A linked custody's cash is already the bank account's balance.
		countsCash := account.Kind == AccountKindManual && account.FinancialAccountID == nil
		currency := valuation.Currency(account.CurrencyCode)
		if len(holdings[account.ID]) == 0 && !countsCash {
			continue
		}
		for _, h := range holdings[account.ID] {
			if _, ok := quotes[h.assetID]; ok || !h.quoted {
				continue
			}
			if quotes[h.assetID], err = ListAssetQuotes(ctx, q, h.assetID, nil); err != nil {
				return err
			}
		}
		operations, cashless, err := accountOperations(ctx, q, account.ID)
		if err != nil {
			return err
		}
		ledger := newAccountLedger()
		ledger.cashless = cashless
		next := 0
		for i, day := range days {
			for next < len(operations) && !Day(operations[next].OccurredOn).After(day) {
				if err := applyOperation(&ledger, operations[next]); err != nil {
					return err
				}
				next++
			}
			total := values[i].Balances.Get(currency)
			for _, h := range holdings[account.ID] {
				var quote *AssetQuote
				if found, ok := latestQuoteOn(quotes[h.assetID], day); h.quoted && ok {
					quote = &found
				}
				position := Position{}
				if err := applyLedgerState(&position, ledger.positions[h.positionID], quote); err != nil {
					return err
				}
				total = total.Add(position.CurrentValue)
			}
			if countsCash {
				total = total.Add(ledger.cash)
			}
			if !total.IsZero() {
				values[i].Balances[currency] = total
			}
		}
	}
	return nil
}

func addSyncedValues(ctx context.Context, q Querier, days []time.Time, values []DayValues) error {
	holdings, err := loadSyncedBalances(ctx, q)
	if err != nil {
		return err
	}
	cache := NewYieldCache()
	for _, s := range holdings {
		series, err := loadSyncedSeries(ctx, q, cache, s.id, s.holding, days[len(days)-1])
		if err != nil {
			return err
		}
		currency := s.holding.currency()
		for i, day := range days {
			value, ok := series.valueHeld(day)
			if !ok {
				values[i].Complete = false
				continue
			}
			values[i].Balances[currency] = values[i].Balances.Get(currency).Add(value)
		}
	}
	return nil
}

type syncedBalance struct {
	id      string
	balance decimal.Decimal
	holding SyncedHolding
}

func loadSyncedBalances(ctx context.Context, q Querier) ([]syncedBalance, error) {
	rows, err := q.QueryContext(ctx, `SELECT fi.id, fi.balance, `+syncedHoldingColumns+` FROM financial_investments fi WHERE fi.balance IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var holdings []syncedBalance
	for rows.Next() {
		var s syncedBalance
		var balance string
		var row syncedHoldingRow
		if err := rows.Scan(append([]any{dbtypes.ID(&s.id), dbtypes.Decimal(&balance)}, row.dests()...)...); err != nil {
			return nil, err
		}
		if s.holding, err = row.holding(); err != nil {
			return nil, err
		}
		if s.balance, err = decimal.NewFromString(balance); err != nil {
			return nil, err
		}
		holdings = append(holdings, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return holdings, nil
}

// ValueAtClose is the invested value at the end of day, in BRL at that day's
// rates (now's for a currency without one), read from the history so that
// later prices, movements and syncs do not move it. What Julius only learned
// afterwards was already held: an opening balance counts by its amount, and a
// provider holding without a price by its first one since, else by its balance,
// less what was put in meanwhile.
func ValueAtClose(ctx context.Context, q Querier, day, today time.Time, now *valuation.Valuation, valuedOn func(time.Time) *valuation.Valuation) (decimal.Decimal, error) {
	values := []DayValues{{Balances: money.Balances{}, Complete: true}}
	if err := addManualValues(ctx, q, []time.Time{day}, values); err != nil {
		return decimal.Zero, err
	}
	balances := values[0].Balances
	if err := addLaterOpenings(ctx, q, day, balances); err != nil {
		return decimal.Zero, err
	}
	holdings, err := loadSyncedBalances(ctx, q)
	if err != nil {
		return decimal.Zero, err
	}
	cache := NewYieldCache()
	for _, s := range holdings {
		series, err := loadSyncedSeries(ctx, q, cache, s.id, s.holding, today)
		if err != nil {
			return decimal.Zero, err
		}
		currency := s.holding.currency()
		balances[currency] = balances.Get(currency).Add(series.netValueAt(day, today, s))
	}
	total := decimal.Zero
	atDay := valuedOn(day)
	for _, currency := range balances.Currencies() {
		value, err := atDay.Convert(ctx, balances.Get(currency), currency)
		if errors.Is(err, valuation.ErrMissingRate) {
			value, err = now.Convert(ctx, balances.Get(currency), currency)
		}
		if err != nil {
			return decimal.Zero, err
		}
		total = total.Add(value)
	}
	return total, nil
}

// netValueAt is the holding's part of ValueAtClose.
func (s *syncedSeries) netValueAt(day, today time.Time, now syncedBalance) decimal.Decimal {
	if s.heldBeyondMovements(day) {
		partial := *s
		partial.complete = false
		s = &partial
	}
	value, ok := s.valueHeld(day)
	priced := day
	for !ok && priced.Before(today) {
		priced = priced.AddDate(0, 0, 1)
		value, ok = s.valueHeld(priced)
	}
	if !ok {
		return decimal.Max(now.balance.Sub(s.flows(day, today)), decimal.Zero)
	}
	value = value.Sub(s.flows(day, priced))
	// Prices are gross and the balance is net of the taxes provisioned on the
	// gain, so take the share of them the gain of that day had.
	if now.holding.Amount != nil && now.holding.AmountOriginal != nil {
		taxes, gain := now.holding.Amount.Sub(now.balance), now.holding.Amount.Sub(*now.holding.AmountOriginal)
		cost := now.holding.AmountOriginal.Sub(s.flows(day, today))
		if gained := value.Sub(cost); taxes.IsPositive() && gain.GreaterThan(taxes) && gained.IsPositive() {
			value = value.Sub(taxes.Mul(gained).DivRound(gain, 2))
		}
	}
	return decimal.Max(value, decimal.Zero)
}

// heldBeyondMovements tells that today's quantity exceeds what was bought since
// day, so part of it was already held although no movement says so. The 1% is
// for units a title accrues.
func (s *syncedSeries) heldBeyondMovements(day time.Time) bool {
	for _, event := range s.events {
		if event.day.After(day) && event.inflow && !event.income && event.quantity.IsZero() {
			return false // units bought are unknown
		}
	}
	return s.quantityKnown && s.quantityAt(day).GreaterThan(s.quantityNow.Mul(decimal.New(1, -2)))
}

// addLaterOpenings adds the opening balances registered with a date after day.
func addLaterOpenings(ctx context.Context, q Querier, day time.Time, balances money.Balances) error {
	rows, err := q.QueryContext(ctx, `
		SELECT o.amount, a.currency_code
		FROM investment_operations o JOIN investment_accounts a ON a.id = o.account_id
		WHERE o.kind = 'initial_balance' AND o.occurred_on > ?
		  AND (o.position_id IS NOT NULL OR (a.kind = 'manual' AND a.financial_account_id IS NULL))`, formatDate(day))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		var code *string
		if err := rows.Scan(dbtypes.Decimal(&raw), &code); err != nil {
			return err
		}
		amount, err := decimal.NewFromString(raw)
		if err != nil {
			return err
		}
		currency := valuation.Currency(code)
		balances[currency] = balances.Get(currency).Add(amount)
	}
	return rows.Err()
}
