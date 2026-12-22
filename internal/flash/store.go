package flash

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/greg0x46/julius/internal/datasources"
	"github.com/greg0x46/julius/internal/settings"
)

const sessionKey = "flash.session"

// LoadSession reads the stored session; ok is false when none was saved.
func LoadSession(ctx context.Context, q settings.Querier, key []byte) (s Session, ok bool, err error) {
	value, ok, err := settings.Get(ctx, q, sessionKey, key)
	if err != nil || !ok {
		return Session{}, false, err
	}
	if json.Unmarshal([]byte(value), &s) != nil {
		return Session{}, false, settings.ErrUnreadable
	}
	return s, true, nil
}

func SaveSession(ctx context.Context, q settings.Querier, key []byte, s Session) error {
	value, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return settings.Set(ctx, q, sessionKey, string(value), true, key)
}

// Store persists what a run changes: the renewed session and the benefits found.
type Store struct {
	conn *sql.DB
	key  []byte
}

func NewStore(conn *sql.DB, key []byte) Store { return Store{conn, key} }

// Known returns the ids of the imported accounts and the divisions made so far.
func (s Store) Known(ctx context.Context) (imported map[string]bool, saved divisions, err error) {
	if imported, err = ImportedAccounts(ctx, s.conn); err != nil {
		return nil, nil, err
	}
	saved, err = loadDivisions(ctx, s.conn)
	return imported, saved, err
}

// StoredMovements returns the provider status of the movements already
// imported, by external id.
func (s Store) StoredMovements(ctx context.Context) (map[string]string, error) {
	rows, err := s.conn.QueryContext(ctx, `SELECT t.external_id, COALESCE(t.provider_status, 'UNKNOWN') FROM financial_transactions t
		JOIN data_sources ds ON ds.id = t.source_id WHERE ds.provider = ? AND t.deleted_at IS NULL`, datasources.ProviderFlash)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	stored := map[string]string{}
	for rows.Next() {
		var id, status string
		if err := rows.Scan(&id, &status); err != nil {
			return nil, err
		}
		stored[id] = status
	}
	return stored, rows.Err()
}

// MergeAccounts records the benefits a sync found and the divisions it made,
// and returns every known benefit.
func (s Store) MergeAccounts(ctx context.Context, found []Account, made divisions) ([]Account, error) {
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := lockAccounts(ctx, tx); err != nil {
		return nil, err
	}
	known, err := LoadAccounts(ctx, tx, s.key)
	if err != nil {
		return nil, err
	}
	imported, err := ImportedAccounts(ctx, tx)
	if err != nil {
		return nil, err
	}
	accounts := mergeAccounts(known, found, imported)
	if err := saveAccounts(ctx, tx, s.key, accounts); err != nil {
		return nil, err
	}
	if err := saveDivisions(ctx, tx, made); err != nil {
		return nil, err
	}
	return accounts, tx.Commit()
}

// RotateSession replaces the refresh token a run used, unless the owner saved
// another session meanwhile.
func (s Store) RotateSession(ctx context.Context, old, renewed string) error {
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Locks the row, so a concurrent save cannot land between read and write.
	if _, err := tx.ExecContext(ctx, `UPDATE settings SET value = value WHERE key = ?`, sessionKey); err != nil {
		return err
	}
	current, ok, err := LoadSession(ctx, tx, s.key)
	if err != nil || !ok || current.RefreshToken != old {
		return err
	}
	current.RefreshToken = renewed
	if err := SaveSession(ctx, tx, s.key, current); err != nil {
		return err
	}
	return tx.Commit()
}
