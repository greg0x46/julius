package flash

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shopspring/decimal"

	"github.com/greg0x46/julius/internal/datasources"
	"github.com/greg0x46/julius/internal/settings"
)

const (
	accountsKey = "flash.accounts"
	// recentUse is how close to the newest movement a benefit without money
	// left must have moved to be imported without the owner asking.
	recentUse      = 60 * 24 * time.Hour
	maxNameLength  = 60
	accountNameSep = " · "
)

// Account is one benefit found in a statement. Flash only gives an id, so the
// owner names it. Balance and LastMovement are as of the last sync, to help
// recognize it.
type Account struct {
	ID           string           `json:"id"`
	Company      string           `json:"company"`
	Name         string           `json:"name"`
	Balance      *decimal.Decimal `json:"balance"`
	LastMovement time.Time        `json:"last_movement"`
	Selected     bool             `json:"selected"`
	// Chosen marks a selection the owner made, which sync never revises.
	Chosen bool `json:"chosen"`
}

// DisplayName is the name of the Julius account.
func (a Account) DisplayName() string { return institution + accountNameSep + a.Name }

// inUse is the default selection: a spent or abandoned benefit stays out.
func (a Account) inUse(newest time.Time) bool {
	return (a.Balance != nil && a.Balance.IsPositive()) || newest.Sub(a.LastMovement) < recentUse
}

// Choice is the owner's name and selection for one account.
type Choice struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Selected bool   `json:"selected"`
}

var (
	ErrInvalidChoice = errors.New("invalid flash account choice")
	ErrImported      = errors.New("flash account already imported")
)

// LoadAccounts lists the benefits found so far; empty before the first sync.
func LoadAccounts(ctx context.Context, q settings.Querier, key []byte) ([]Account, error) {
	value, ok, err := settings.Get(ctx, q, accountsKey, key)
	if err != nil || !ok {
		return nil, err
	}
	var accounts []Account
	return accounts, json.Unmarshal([]byte(value), &accounts)
}

func saveAccounts(ctx context.Context, q settings.Querier, key []byte, accounts []Account) error {
	value, err := json.Marshal(accounts)
	if err != nil {
		return err
	}
	return settings.Set(ctx, q, accountsKey, string(value), true, key)
}

// DropUnreadableAccounts forgets a list the current key cannot decrypt; the
// next sync finds the benefits again.
func DropUnreadableAccounts(ctx context.Context, q settings.Querier, key []byte) error {
	if _, err := LoadAccounts(ctx, q, key); !errors.Is(err, settings.ErrUnreadable) {
		return err
	}
	_, err := q.ExecContext(ctx, `DELETE FROM settings WHERE key = ?`, accountsKey)
	return err
}

// ImportedAccounts returns the ids of the benefits that already are accounts.
func ImportedAccounts(ctx context.Context, q datasources.Querier) (map[string]bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT a.external_id FROM financial_accounts a
		JOIN data_sources ds ON ds.id = a.source_id WHERE ds.provider = ?`, datasources.ProviderFlash)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	imported := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		imported[id] = true
	}
	return imported, rows.Err()
}

// lockAccounts makes a concurrent writer wait until the transaction ends.
func lockAccounts(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `UPDATE settings SET value = value WHERE key = ?`, accountsKey)
	return err
}

// mergeAccounts records what a sync found, keeping the owner's names and
// choices, and returns every known account.
func mergeAccounts(known, found []Account, imported map[string]bool) []Account {
	var newest time.Time
	for _, f := range found {
		if f.LastMovement.After(newest) {
			newest = f.LastMovement
		}
	}
	known = slices.Clone(known)
	var added []Account
	for _, f := range found {
		i := slices.IndexFunc(known, func(a Account) bool { return a.ID == f.ID })
		if i < 0 {
			f.Selected = imported[f.ID] || f.inUse(newest)
			added = append(added, f)
			continue
		}
		known[i].Balance = f.Balance
		if f.Company != "" {
			known[i].Company = f.Company
		}
		if !f.LastMovement.IsZero() {
			known[i].LastMovement = f.LastMovement
		}
		switch {
		case imported[f.ID]: // even if deselected while its first import ran
			known[i].Selected = true
		case !known[i].Chosen && !known[i].Selected:
			known[i].Selected = f.inUse(newest)
		}
	}
	slices.SortStableFunc(added, func(a, b Account) int {
		if a.Selected != b.Selected {
			if a.Selected {
				return -1
			}
			return 1
		}
		return b.LastMovement.Compare(a.LastMovement)
	})
	for _, a := range added {
		a.Name = fmt.Sprintf("Benefício %d", len(known)+1)
		known = append(known, a)
	}
	return known
}

// ApplyChoices stores the owner's names and selection. An imported account
// stays selected: without syncs its history would go stale. It must run in a
// transaction.
func ApplyChoices(ctx context.Context, tx *sql.Tx, key []byte, imported map[string]bool, choices []Choice) ([]Account, error) {
	if err := lockAccounts(ctx, tx); err != nil {
		return nil, err
	}
	accounts, err := LoadAccounts(ctx, tx, key)
	if err != nil {
		return nil, err
	}
	for _, choice := range choices {
		name := strings.TrimSpace(choice.Name)
		i := slices.IndexFunc(accounts, func(a Account) bool { return a.ID == choice.ID })
		if i < 0 || name == "" || utf8.RuneCountInString(name) > maxNameLength {
			return nil, ErrInvalidChoice
		}
		if imported[choice.ID] && !choice.Selected {
			return nil, ErrImported
		}
		accounts[i].Name, accounts[i].Selected, accounts[i].Chosen = name, choice.Selected, true
	}
	return accounts, saveAccounts(ctx, tx, key, accounts)
}
