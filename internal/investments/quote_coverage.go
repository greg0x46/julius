package investments

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/greg0x46/julius/internal/db"
	dbtypes "github.com/greg0x46/julius/internal/db/types"
	"github.com/greg0x46/julius/internal/money"
)

// QuoteCoverage is the interval of days an asset's price series has already
// been asked for a market and canonical symbol. A day inside it with no quote is a day the market did not
// trade, not a day nobody fetched.
type QuoteCoverage struct {
	AssetID string
	Source  string
	Symbol  string
	From    time.Time
	To      time.Time
}

// Contains reports whether the whole closed interval [from, to] is covered.
func (c QuoteCoverage) Contains(from, to time.Time) bool {
	return !Day(from).Before(c.From) && !Day(to).After(c.To)
}

// GetQuoteCoverage returns the asset's covered interval, or nil when no
// market history has been asked for it yet.
func GetQuoteCoverage(ctx context.Context, q Querier, assetID string) (*QuoteCoverage, error) {
	var (
		coverage QuoteCoverage
		from, to string
	)
	err := q.QueryRowContext(ctx,
		`SELECT asset_id, source, symbol, covered_from, covered_to FROM investment_asset_quote_coverage WHERE asset_id = ?`,
		assetID).Scan(dbtypes.ID(&coverage.AssetID), &coverage.Source, &coverage.Symbol, dbtypes.Date(&from), dbtypes.Date(&to))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if coverage.From, err = parseDate(from); err != nil {
		return nil, err
	}
	if coverage.To, err = parseDate(to); err != nil {
		return nil, err
	}
	return &coverage, nil
}

// SaveQuoteCoverage replaces the asset's covered interval.
func SaveQuoteCoverage(ctx context.Context, q Querier, coverage QuoteCoverage) error {
	if coverage.AssetID == "" || coverage.Source == "" || coverage.Symbol == "" ||
		coverage.From.IsZero() || coverage.To.IsZero() || coverage.To.Before(coverage.From) {
		return ErrInvalidInput
	}
	_, err := q.ExecContext(ctx, `
		INSERT INTO investment_asset_quote_coverage (asset_id, source, symbol, covered_from, covered_to, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (asset_id) DO UPDATE SET
			source = excluded.source, symbol = excluded.symbol,
			covered_from = excluded.covered_from, covered_to = excluded.covered_to,
			updated_at = excluded.updated_at`,
		coverage.AssetID, coverage.Source, coverage.Symbol,
		formatDate(coverage.From), formatDate(coverage.To), db.FormatTime(time.Now()))
	return err
}

// UpsertConnectorQuotes stores market data provider prices in one transaction.
// A market close replaces a spot from any market data provider, including when
// fallback changes the provider: it replaces a row of origin market and never
// one the sync observed or one derived from a title's purchase. Every quote
// must be of origin market.
func UpsertConnectorQuotes(ctx context.Context, conn *sql.DB, quotes []AssetQuote) error {
	if len(quotes) == 0 {
		return nil
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := db.FormatTime(time.Now())
	for _, quote := range quotes {
		if quote.AssetID == "" || quote.Source == "" || quote.Origin != QuoteOriginMarket || !quote.Price.IsPositive() {
			return ErrInvalidInput
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO investment_asset_quotes (asset_id, quoted_on, price, source, origin, raw_import_id, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, NULL, ?, ?)
			ON CONFLICT (asset_id, quoted_on) DO UPDATE SET
				price = excluded.price, source = excluded.source, updated_at = excluded.updated_at
			WHERE investment_asset_quotes.origin = ?`,
			quote.AssetID, formatDate(quote.QuotedOn), money.CanonicalDecimal(quote.Price), quote.Source, string(quote.Origin), now, now,
			string(QuoteOriginMarket)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// AssetHeldFrom is the first day any manual position of the asset took units
// in (opening balance, purchase or transfer in), or the first units moved in a
// provider holding of it: the earliest day the asset is known to need a price.
// Nil when nothing holds it.
func AssetHeldFrom(ctx context.Context, q Querier, assetID string) (*time.Time, error) {
	var first sql.NullString
	err := q.QueryRowContext(ctx, `
		SELECT MIN(o.occurred_on)
		FROM investment_operations o
		JOIN investment_positions p ON p.id = o.position_id
		WHERE p.asset_id = ? AND o.kind IN ('initial_balance', 'buy', 'transfer_in')`,
		assetID).Scan(dbtypes.Date(&first))
	if err != nil {
		return nil, err
	}
	var heldFrom *time.Time
	if first.Valid {
		day, err := parseDate(first.String)
		if err != nil {
			return nil, err
		}
		heldFrom = &day
	}
	synced, err := syncedHeldFrom(ctx, q, assetID)
	if err != nil {
		return nil, err
	}
	if synced != nil && (heldFrom == nil || synced.Before(*heldFrom)) {
		heldFrom = synced
	}
	return heldFrom, nil
}

// syncedHeldFrom is the day of the earliest movement of the provider holdings
// that belong to the asset, sold ones included. The sync only prices a holding
// from the day it first saw it, so this is what makes the market backfill reach
// back. A sale counts as much as a purchase: when the provider did not send the
// purchase, it still proves the asset was held, from an unknown day: a year
// before it is assumed, enough to open a yearly period. A provento moves no
// units and does not count.
func syncedHeldFrom(ctx context.Context, q Querier, assetID string) (*time.Time, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT fi.id, `+syncedHoldingColumns+`, m.direction, m.occurred_at, m.trade_date
		FROM `+SyncedMovementsSource+` m
		JOIN financial_investments fi ON fi.id = m.investment_id
		WHERE m.quantity IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type movedHolding struct {
		holding   SyncedHolding
		from      time.Time
		purchased bool
	}
	moved := map[string]movedHolding{}
	for rows.Next() {
		var (
			id                  string
			row                 syncedHoldingRow
			direction, occurred sql.NullString
			traded              *time.Time
		)
		if err := rows.Scan(append(append([]any{dbtypes.ID(&id)}, row.dests()...), &direction, dbtypes.Time(&occurred), dbtypes.Date(&traded))...); err != nil {
			return nil, err
		}
		when := traded
		if when == nil {
			if when, err = dbtypes.ParseNullTime(occurred); err != nil {
				return nil, err
			}
		}
		if when == nil {
			continue
		}
		day := MovementDay(*when)
		purchased := direction.String == "inflow"
		if known, ok := moved[id]; ok && !day.Before(known.from) && !(purchased && day.Equal(known.from)) {
			continue
		}
		holding, err := row.holding()
		if err != nil {
			return nil, err
		}
		moved[id] = movedHolding{holding, day, purchased}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// The pool may hold a single connection: resolve the assets only once the
	// result set above is drained.
	rows.Close()
	var earliest *time.Time
	for _, m := range moved {
		if !m.purchased {
			m.from = m.from.AddDate(-1, 0, 0)
		}
		if earliest != nil && !m.from.Before(*earliest) {
			continue
		}
		asset, found, err := FindSyncedAsset(ctx, q, m.holding)
		if err != nil {
			return nil, err
		}
		if found && asset.ID == assetID {
			from := m.from
			earliest = &from
		}
	}
	return earliest, nil
}
