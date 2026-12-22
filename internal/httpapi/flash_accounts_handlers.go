package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/greg0x46/julius/internal/automation"
	"github.com/greg0x46/julius/internal/datasources"
	"github.com/greg0x46/julius/internal/flash"
	"github.com/greg0x46/julius/internal/settings"
)

type flashAccountDTO struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Company      string    `json:"company"`
	Balance      *string   `json:"balance"`
	LastMovement time.Time `json:"last_movement"`
	Selected     bool      `json:"selected"`
	// Imported accounts cannot be deselected: their history would go stale.
	Imported bool `json:"imported"`
}

// handleGetFlashAccounts lists the benefits the syncs found, imported or not.
func handleGetFlashAccounts(db *sql.DB, keys *settings.Secrets) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		result := []flashAccountDTO{}
		key, ok := keys.Key()
		if !ok {
			writeProblem(w, 503, "settings-unavailable", "Configuração indisponível", "")
			return
		}
		accounts, err := flash.LoadAccounts(r.Context(), db, key)
		var imported map[string]bool
		if err == nil {
			imported, err = flash.ImportedAccounts(r.Context(), db)
		}
		if err != nil {
			writeProblem(w, 503, "settings-unavailable", "Configuração indisponível", "")
			return
		}
		for _, account := range accounts {
			dto := flashAccountDTO{ID: account.ID, Name: account.Name, Company: account.Company,
				LastMovement: account.LastMovement, Selected: account.Selected || imported[account.ID], Imported: imported[account.ID]}
			if account.Balance != nil {
				balance := account.Balance.StringFixed(2)
				dto.Balance = &balance
			}
			result = append(result, dto)
		}
		writeJSON(w, 200, result)
	}
}

// handleFlashAccounts names benefits and picks the ones to import. A new name
// shows at once; a new selection is imported by the next sync.
func handleFlashAccounts(db *sql.DB, keys *settings.Secrets) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 65536)
		var req struct {
			Accounts []flash.Choice `json:"accounts"`
		}
		if decodeStrict(r, &req) != nil {
			writeProblem(w, 422, "invalid-settings", "Dados inválidos", "")
			return
		}
		key, ok := keys.Key()
		if !ok {
			writeProblem(w, 503, "settings-unavailable", "Configuração indisponível", "")
			return
		}
		err := saveFlashAccounts(r.Context(), db, key, req.Accounts)
		if errors.Is(err, flash.ErrImported) {
			writeProblem(w, 422, "invalid-settings", "Conta já importada", "Uma conta já importada não pode ser desmarcada.")
			return
		}
		if errors.Is(err, flash.ErrInvalidChoice) {
			writeProblem(w, 422, "invalid-settings", "Dados inválidos", "Informe um nome de até 60 caracteres para cada conta.")
			return
		}
		if err != nil {
			writeProblem(w, 503, "settings-unavailable", "Não foi possível salvar as contas", "")
			return
		}
		writeJSON(w, 200, map[string]bool{"saved": true})
	}
}

func saveFlashAccounts(ctx context.Context, db *sql.DB, key []byte, choices []flash.Choice) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	imported, err := flash.ImportedAccounts(ctx, tx)
	if err != nil {
		return err
	}
	accounts, err := flash.ApplyChoices(ctx, tx, key, imported, choices)
	if err != nil {
		return err
	}
	renames := map[string]string{}
	for _, account := range accounts {
		if !imported[account.ID] {
			continue
		}
		var old sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT a.name FROM financial_accounts a JOIN data_sources ds ON ds.id = a.source_id
			WHERE a.external_id = ? AND ds.provider = ?`, account.ID, datasources.ProviderFlash).Scan(&old); err != nil {
			return err
		}
		renames[old.String] = account.DisplayName()
		if _, err := tx.ExecContext(ctx, `UPDATE financial_accounts SET name = ? WHERE external_id = ?
			AND source_id IN (SELECT id FROM data_sources WHERE provider = ?)`,
			account.DisplayName(), account.ID, datasources.ProviderFlash); err != nil {
			return err
		}
	}
	if err := automation.RenameAccounts(ctx, tx, renames); err != nil {
		return err
	}
	return tx.Commit()
}
