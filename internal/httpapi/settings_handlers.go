package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/greg0x46/julius/internal/datasources"
	"github.com/greg0x46/julius/internal/flash"
	"github.com/greg0x46/julius/internal/marketdata"
	"github.com/greg0x46/julius/internal/quotes"
	"github.com/greg0x46/julius/internal/settings"
)

func handleGetQuotesSettings(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		config, _, err := settings.GetQuoteRefresh(r.Context(), db)
		if err != nil {
			writeProblem(w, 503, "settings-unavailable", "Configuração indisponível", "")
			return
		}
		last, err := quotes.GetLastRefresh(r.Context(), db)
		if err != nil {
			writeProblem(w, 503, "settings-unavailable", "Configuração indisponível", "")
			return
		}
		writeJSON(w, 200, struct {
			settings.QuoteRefreshSettings
			LastRefresh *quotes.LastRefresh `json:"last_refresh"`
		}{config, last})
	}
}

func handleRefreshQuotes(db *sql.DB, market *marketdata.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if market == nil {
			writeProblem(w, 503, "quotes-unavailable", "Cotações indisponíveis", "")
			return
		}
		// Finish and record the run even if the browser goes away.
		last, err := quotes.RefreshNow(context.WithoutCancel(r.Context()), db, market)
		if errors.Is(err, quotes.ErrRefreshRunning) {
			writeProblem(w, 409, "refresh-running", "Atualização em andamento", "As cotações já estão sendo atualizadas. Tente novamente em instantes.")
			return
		}
		writeJSON(w, 200, last)
	}
}

func handleQuotesSettings(db *sql.DB, keys *settings.Secrets) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 16384)
		var req struct {
			BrapiToken *string `json:"brapi_token"`
			Enabled    *bool   `json:"enabled"`
			Time       *string `json:"time"`
			Timezone   *string `json:"timezone"`
		}
		if decodeStrict(r, &req) != nil {
			writeProblem(w, 422, "invalid-settings", "Dados inválidos", "")
			return
		}
		tx, err := db.BeginTx(r.Context(), nil)
		if err != nil {
			writeProblem(w, 503, "settings-unavailable", "Configuração indisponível", "")
			return
		}
		defer tx.Rollback()
		changed := req.Enabled != nil || req.Time != nil || req.Timezone != nil
		if changed {
			_, err := settings.InitializeQuoteRefresh(r.Context(), tx, settings.DefaultQuoteRefreshSettings())
			if err == nil {
				_, err = tx.ExecContext(r.Context(), `UPDATE settings SET value = value WHERE key = ?`, settings.KeyQuoteRefresh)
			}
			if err != nil {
				writeProblem(w, 503, "settings-unavailable", "Configuração indisponível", "")
				return
			}
			config, _, err := settings.GetQuoteRefresh(r.Context(), tx)
			if err != nil {
				writeProblem(w, 503, "settings-unavailable", "Configuração indisponível", "")
				return
			}
			if req.Enabled != nil {
				config.Enabled = *req.Enabled
			}
			if req.Time != nil {
				config.Time = *req.Time
			}
			if req.Timezone != nil {
				config.Timezone = *req.Timezone
			}
			if err := config.Validate(); err != nil {
				writeProblem(w, 422, "invalid-settings", "Dados inválidos", err.Error())
				return
			}
			if err := settings.SetQuoteRefresh(r.Context(), tx, config); err != nil {
				writeProblem(w, 503, "settings-unavailable", "Não foi possível salvar", "")
				return
			}
		}
		if req.BrapiToken != nil {
			key, ok := keys.Key()
			if !ok {
				writeProblem(w, 503, "settings-unavailable", "Configuração indisponível", "")
				return
			}
			if err := settings.SetBrapiToken(r.Context(), tx, *req.BrapiToken, key); err != nil {
				writeProblem(w, 503, "settings-unavailable", "Não foi possível salvar", "")
				return
			}
		}
		if err := tx.Commit(); err != nil {
			writeProblem(w, 503, "settings-unavailable", "Não foi possível salvar", "")
			return
		}
		if changed {
			quotes.ConfigurationChanged()
		}
		writeJSON(w, 200, map[string]bool{"saved": true})
	}
}

// handleGetPluggySettings says whether credentials are saved, never their values.
func handleGetPluggySettings(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var count int
		err := db.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM settings WHERE key IN ('pluggy.client_id', 'pluggy.client_secret')`).Scan(&count)
		if err != nil {
			writeProblem(w, 503, "settings-unavailable", "Configuração indisponível", "")
			return
		}
		writeJSON(w, 200, map[string]bool{"configured": count == 2})
	}
}

// Credentials are write-only and may be configured only by an authenticated owner.
func handlePluggySettings(db *sql.DB, keys *settings.Secrets) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 16384)
		var req struct {
			ClientID     string `json:"pluggy_client_id"`
			ClientSecret string `json:"pluggy_client_secret"`
			ItemID       string `json:"pluggy_item_id"`
		}
		if decodeStrict(r, &req) != nil || req.ClientID == "" || req.ClientSecret == "" {
			writeProblem(w, 422, "invalid-settings", "Credenciais inválidas", "Informe client ID e client secret da Pluggy.")
			return
		}
		itemID := strings.TrimSpace(req.ItemID)
		if req.ItemID != "" && itemID == "" {
			writeProblem(w, 422, "invalid-settings", "Item ID inválido", "Informe o Item ID da conexão no Pluggy.")
			return
		}
		key, ok := keys.Key()
		if !ok {
			writeProblem(w, 503, "settings-unavailable", "Configuração indisponível", "")
			return
		}
		tx, err := db.BeginTx(r.Context(), nil)
		if err == nil {
			defer tx.Rollback()
			err = settings.Set(r.Context(), tx, "pluggy.client_id", req.ClientID, true, key)
			if err == nil {
				err = settings.Set(r.Context(), tx, "pluggy.client_secret", req.ClientSecret, true, key)
			}
			if err == nil && itemID != "" {
				err = ensurePluggySource(r.Context(), tx, itemID)
			}
			if err == nil {
				err = tx.Commit()
			}
		}
		if err != nil {
			writeProblem(w, 503, "settings-unavailable", "Não foi possível salvar as credenciais", "")
			return
		}
		writeJSON(w, 200, map[string]bool{"saved": true})
	}
}

// ensurePluggySource registers the item unless it already is. The existence
// check runs first because a failed INSERT would abort a Postgres transaction
// and take the credentials down with it.
func ensurePluggySource(ctx context.Context, q datasources.Querier, itemID string) error {
	existing, err := datasources.ListByProvider(ctx, q, datasources.ProviderPluggy)
	if err != nil {
		return err
	}
	for _, source := range existing {
		if source.ExternalItemID == itemID {
			return nil
		}
	}
	_, err = datasources.Create(ctx, q, datasources.ProviderPluggy, itemID, nil)
	return err
}

// handleFlashSettings stores the owner's Flash web session (write-only) and
// registers the Flash connection. An omitted start date keeps the saved one,
// so renewing an expired session does not widen the import. The label names
// only a connection being registered.
func handleFlashSettings(db *sql.DB, keys *settings.Secrets) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 16384)
		var req struct {
			Session   string  `json:"session"`
			StartDate string  `json:"start_date"`
			Label     *string `json:"label"`
		}
		if decodeStrict(r, &req) != nil {
			writeProblem(w, 422, "invalid-settings", "Dados inválidos", "")
			return
		}
		session, err := flash.ParseSession(req.Session)
		if err != nil {
			writeProblem(w, 422, "invalid-settings", "Sessão inválida", "Cole a sessão copiada do site da Flash.")
			return
		}
		if req.StartDate != "" {
			if _, err := time.Parse(time.DateOnly, req.StartDate); err != nil {
				writeProblem(w, 422, "invalid-settings", "Data inválida", "Informe a data inicial no formato AAAA-MM-DD.")
				return
			}
		}
		key, ok := keys.Key()
		if !ok {
			writeProblem(w, 503, "settings-unavailable", "Configuração indisponível", "")
			return
		}
		startDateLost, err := saveFlashSession(r.Context(), db, key, session, req.StartDate, trimmedLabel(req.Label))
		if err != nil {
			writeProblem(w, 503, "settings-unavailable", "Não foi possível salvar a sessão", "")
			return
		}
		writeJSON(w, 200, map[string]bool{"saved": true, "start_date_lost": startDateLost})
	}
}

// saveFlashSession replaces the session, keeping the saved start date.
// startDateLost says that the old session could not be read to keep it.
func saveFlashSession(ctx context.Context, db *sql.DB, key []byte, session flash.Session, startDate string, label *string) (startDateLost bool, err error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	saved, _, err := flash.LoadSession(ctx, tx, key)
	if errors.Is(err, settings.ErrUnreadable) {
		startDateLost = startDate == ""
		err = flash.DropUnreadableAccounts(ctx, tx, key)
	}
	if err != nil {
		return false, err
	}
	session.StartDate = saved.StartDate
	if startDate != "" {
		session.StartDate = startDate
	}
	if err := flash.SaveSession(ctx, tx, key, session); err != nil {
		return false, err
	}
	existing, err := datasources.ListByProvider(ctx, tx, datasources.ProviderFlash)
	if err != nil {
		return false, err
	}
	if len(existing) == 0 {
		if _, err := datasources.Create(ctx, tx, datasources.ProviderFlash, datasources.FlashItemID, label); err != nil {
			return false, err
		}
	}
	return startDateLost, tx.Commit()
}
