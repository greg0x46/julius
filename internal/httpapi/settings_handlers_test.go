package httpapi_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/greg0x46/julius/internal/flash"
	"github.com/greg0x46/julius/internal/investments"
	"github.com/greg0x46/julius/internal/marketdata"
	"github.com/greg0x46/julius/internal/quotes"
	"github.com/greg0x46/julius/internal/settings"
)

func TestQuoteSettingsPartialUpdatesAndSecrets(t *testing.T) {
	srv, conn := newTestServer(t)
	ctx := context.Background()
	put := func(body any, status int) {
		t.Helper()
		resp := doJSON(t, "PUT", srv.URL+"/api/settings/quotes", body)
		defer resp.Body.Close()
		if resp.StatusCode != status {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("PUT: %d %s", resp.StatusCode, body)
		}
	}
	get := func() settings.QuoteRefreshSettings {
		t.Helper()
		resp := doJSON(t, "GET", srv.URL+"/api/settings/quotes", nil)
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("GET: %d", resp.StatusCode)
		}
		var fields map[string]json.RawMessage
		if err := json.NewDecoder(resp.Body).Decode(&fields); err != nil {
			t.Fatal(err)
		}
		if len(fields) != 4 || fields["brapi_token"] != nil || string(fields["last_refresh"]) != "null" {
			t.Fatalf("unexpected GET fields: %v", fields)
		}
		delete(fields, "last_refresh")
		body, _ := json.Marshal(fields)
		var config settings.QuoteRefreshSettings
		if err := json.Unmarshal(body, &config); err != nil {
			t.Fatal(err)
		}
		return config
	}
	if got := get(); got != settings.DefaultQuoteRefreshSettings() {
		t.Fatalf("default: %+v", got)
	}
	put(map[string]any{"brapi_token": "secret-value"}, 200)
	key := make([]byte, 32)
	for i := range key {
		key[i] = 42
	}
	token := func() string {
		t.Helper()
		value, found, err := settings.GetBrapiToken(ctx, conn, key)
		if err != nil || !found {
			t.Fatalf("token: %v %v", found, err)
		}
		return value
	}
	put(map[string]any{"enabled": false, "time": "08:15", "timezone": "Asia/Tokyo"}, 200)
	expected := settings.QuoteRefreshSettings{Enabled: false, Time: "08:15", Timezone: "Asia/Tokyo"}
	if get() != expected || token() != "secret-value" {
		t.Fatal("schedule update changed token")
	}
	put(map[string]any{"brapi_token": "replacement"}, 200)
	if get() != expected || token() != "replacement" {
		t.Fatal("token-only request changed schedule")
	}
	for _, invalid := range []map[string]any{
		{"time": "8:15", "brapi_token": "lost"}, {"time": "24:00"},
		{"timezone": ""}, {"timezone": "Unknown/Zone"},
	} {
		put(invalid, 422)
		if get() != expected || token() != "replacement" {
			t.Fatal("invalid request changed settings")
		}
	}
	// Simulate a token write failure after the valid configuration write.
	if _, err := conn.Exec(`CREATE TRIGGER reject_quote_token BEFORE UPDATE ON settings WHEN NEW.key = 'quotes.brapi_token' BEGIN SELECT RAISE(ABORT, 'test failure'); END`); err != nil {
		t.Fatal(err)
	}
	put(map[string]any{"enabled": true, "brapi_token": "rejected"}, 503)
	if get() != expected || token() != "replacement" {
		t.Fatal("failed token write did not roll back configuration")
	}
	if _, err := conn.Exec(`DROP TRIGGER reject_quote_token`); err != nil {
		t.Fatal(err)
	}
	put(map[string]any{"brapi_token": ""}, 200)
	if token() != "" || get() != expected {
		t.Fatal("clear token failed")
	}
	put(map[string]any{"enabled": true}, 200)
	expected.Enabled = true
	if get() != expected {
		t.Fatal("partial update reset omitted fields")
	}
}

func TestQuoteSettingsAuthenticationAndCSRF(t *testing.T) {
	locked, _ := newLockedTestServer(t)
	for _, route := range []string{"GET /api/settings/quotes", "PUT /api/settings/quotes", "POST /api/settings/quotes/refresh"} {
		method, path, _ := strings.Cut(route, " ")
		resp := doJSON(t, method, locked.URL+path, map[string]any{"enabled": false})
		resp.Body.Close()
		if resp.StatusCode != 401 {
			t.Fatalf("%s without session: %d", route, resp.StatusCode)
		}
	}
	srv, _ := newTestServer(t)
	req, err := http.NewRequest("PUT", srv.URL+"/api/settings/quotes", nil)
	if err != nil {
		t.Fatal(err)
	}
	token, _ := fixtureTokens.Load(req.URL.Host)
	req.AddCookie(&http.Cookie{Name: "julius_session", Value: token.(string)})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("missing CSRF: %d", resp.StatusCode)
	}
}

type refreshProvider struct{ err error }

func (p refreshProvider) Name() string                    { return marketdata.ProviderYahoo }
func (p refreshProvider) Supports(marketdata.Market) bool { return true }
func (p refreshProvider) Quote(context.Context, marketdata.Instrument) (marketdata.Quote, error) {
	if p.err != nil {
		return marketdata.Quote{}, p.err
	}
	return marketdata.Quote{Price: decimal.NewFromInt(100), Currency: "BRL"}, nil
}
func (p refreshProvider) History(context.Context, marketdata.Instrument, time.Time, time.Time) (marketdata.History, error) {
	return marketdata.History{}, marketdata.ErrNotFound
}

func TestQuoteRefreshNowReportsOutcome(t *testing.T) {
	provider := &refreshProvider{}
	srv, conn := loggedIn(t, func(t *testing.T) (*httptest.Server, *sql.DB, *settings.Secrets) {
		return newTestServerWithMarket(t, marketdata.New(provider))
	})
	ctx := context.Background()
	source, symbol := "crypto", "BTC"
	asset, err := investments.CreateAsset(ctx, conn, investments.AssetInput{
		Name: "Bitcoin", AssetType: "crypto", CurrencyCode: "BRL", QuoteSource: &source, QuoteSymbol: &symbol,
	})
	if err != nil {
		t.Fatal(err)
	}
	account, err := investments.CreateAccount(ctx, conn, investments.AccountInput{Name: "wallet"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := investments.CreatePosition(ctx, conn, investments.PositionInput{
		AccountID: account.ID, AssetID: &asset.ID, Name: asset.Name, AssetType: asset.AssetType,
		InitialQuantity: decimal.NewFromInt(1), InitialUnitCost: decimal.NewFromInt(1),
		OccurredOn: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatal(err)
	}
	refresh := func() quotes.LastRefresh {
		t.Helper()
		resp := doJSON(t, "POST", srv.URL+"/api/settings/quotes/refresh", nil)
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("POST refresh: %d %s", resp.StatusCode, body)
		}
		var last quotes.LastRefresh
		if err := json.NewDecoder(resp.Body).Decode(&last); err != nil {
			t.Fatal(err)
		}
		return last
	}
	// The service caches successful quotes, so failures run first.
	if err := investments.UpsertConnectorQuotes(ctx, conn, []investments.AssetQuote{{
		AssetID: asset.ID, QuotedOn: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), Price: decimal.NewFromInt(90),
		Source: marketdata.ProviderYahoo, Origin: investments.QuoteOriginMarket,
	}}); err != nil {
		t.Fatal(err)
	}
	provider.err = &marketdata.RateLimitedError{Provider: marketdata.ProviderYahoo, RetryAfter: time.Minute}
	if last := refresh(); last.Status != quotes.RefreshDeferred || last.Deferred != 1 {
		t.Fatalf("rate limited: %+v", last)
	}
	provider.err = marketdata.ErrUnavailable
	if last := refresh(); last.Status != quotes.RefreshFailed || last.Failures != 1 {
		t.Fatalf("failure: %+v", last)
	}
	stored, err := investments.ListAssetQuotes(ctx, conn, asset.ID, nil)
	if err != nil || len(stored) != 1 || stored[0].Price.String() != "90" {
		t.Fatalf("failure removed stored price: %+v %v", stored, err)
	}
	provider.err = nil
	if last := refresh(); last.Status != quotes.RefreshSucceeded || last.Trigger != "manual" || last.Fetched != 1 {
		t.Fatalf("success: %+v", last)
	}

	resp := doJSON(t, "GET", srv.URL+"/api/settings/quotes", nil)
	defer resp.Body.Close()
	var got struct {
		LastRefresh *quotes.LastRefresh `json:"last_refresh"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil || got.LastRefresh == nil || got.LastRefresh.Status != quotes.RefreshSucceeded {
		t.Fatalf("GET last_refresh: %+v %v", got.LastRefresh, err)
	}
}

func TestQuoteRefreshNowWithoutMarketData(t *testing.T) {
	srv, _ := newTestServer(t)
	resp := doJSON(t, "POST", srv.URL+"/api/settings/quotes/refresh", nil)
	resp.Body.Close()
	if resp.StatusCode != 503 {
		t.Fatalf("status = %d, want 503", resp.StatusCode)
	}
}

func TestPluggySettingsAreIdempotentAndTrimItemID(t *testing.T) {
	srv, conn := newTestServer(t)
	body := map[string]any{"pluggy_client_id": "id", "pluggy_client_secret": "secret", "pluggy_item_id": " item-1 "}
	put := func(want int) {
		t.Helper()
		resp := doJSON(t, "PUT", srv.URL+"/api/settings/pluggy", body)
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("PUT: %d, want %d", resp.StatusCode, want)
		}
	}
	put(200)
	put(200)
	var count int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM data_sources WHERE external_item_id = 'item-1'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("data sources: %d %v", count, err)
	}

	// Rotating credentials alongside an already-registered item still saves them.
	body["pluggy_client_secret"] = "rotated"
	put(200)
	got, _, err := settings.Get(context.Background(), conn, "pluggy.client_secret", bytes.Repeat([]byte{42}, 32))
	if err != nil || got != "rotated" {
		t.Fatalf("secret: %q %v", got, err)
	}

	body["pluggy_item_id"] = "   "
	put(422)
	if err := conn.QueryRow(`SELECT COUNT(*) FROM data_sources`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("blank item created a data source: %d %v", count, err)
	}
}

func TestFlashSettingsStoreTheSessionAndRegisterOneConnection(t *testing.T) {
	srv, conn := newTestServer(t)
	put := func(want int, body map[string]any) {
		t.Helper()
		resp := doJSON(t, "PUT", srv.URL+"/api/settings/flash", body)
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("PUT: %d, want %d", resp.StatusCode, want)
		}
	}
	put(422, map[string]any{"session": "short"})
	put(422, map[string]any{"session": `{"refresh_token":null}`})
	put(422, map[string]any{"session": "synthetic-refresh-token-one", "start_date": "31/12/2026"})
	put(200, map[string]any{"session": `{"refresh_token":"synthetic-refresh-token-one","device_key":"device"}`, "start_date": "2026-12-01", "label": " Benefits "})
	put(200, map[string]any{"session": "synthetic-refresh-token-two", "start_date": ""})

	session, ok, err := flash.LoadSession(context.Background(), conn, bytes.Repeat([]byte{42}, 32))
	if err != nil || !ok || session != (flash.Session{RefreshToken: "synthetic-refresh-token-two", StartDate: "2026-12-01"}) {
		t.Fatalf("session: ok=%v err=%v start=%s", ok, err, session.StartDate)
	}
	var stored string
	if err := conn.QueryRow(`SELECT value FROM settings WHERE key = 'flash.session'`).Scan(&stored); err != nil || strings.Contains(stored, "synthetic") {
		t.Fatalf("session stored in plain text (err %v)", err)
	}
	resp := doJSON(t, "GET", srv.URL+"/api/data-sources", nil)
	defer resp.Body.Close()
	var sources []struct {
		Provider string `json:"provider"`
		Name     string `json:"name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&sources); err != nil || len(sources) != 1 || sources[0].Provider != "flash" || sources[0].Name != "Benefits" {
		t.Fatalf("connections: %+v %v", sources, err)
	}
}

func TestPluggySettingsReportOnlyWhetherTheyAreConfigured(t *testing.T) {
	srv, _ := newTestServer(t)
	get := func() string {
		t.Helper()
		resp := doJSON(t, "GET", srv.URL+"/api/settings/pluggy", nil)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("GET: %d %v", resp.StatusCode, err)
		}
		return strings.TrimSpace(string(body))
	}
	if got := get(); got != `{"configured":false}` {
		t.Fatalf("before saving: %s", got)
	}
	doJSON(t, "PUT", srv.URL+"/api/settings/pluggy", map[string]any{"pluggy_client_id": "id", "pluggy_client_secret": "secret"}).Body.Close()
	if got := get(); got != `{"configured":true}` {
		t.Fatalf("after saving: %s", got)
	}
}

func TestFlashAccountsAreNamedAndSelectedByTheOwner(t *testing.T) {
	srv, conn := newTestServer(t)
	ctx, key := context.Background(), bytes.Repeat([]byte{42}, 32)
	some, zero := decimal.RequireFromString("12.5"), decimal.Zero
	now := time.Now()
	found := []flash.Account{
		{ID: "e:used", Company: "Example", Balance: &some, LastMovement: now},
		{ID: "e:spent", Company: "Example", Balance: &zero, LastMovement: now.Add(-time.Hour)},
	}
	if _, err := flash.NewStore(conn, key).MergeAccounts(ctx, found, nil); err != nil {
		t.Fatal(err)
	}
	insertAccount(t, conn, "BANK", "Flash · Benefício 1", nil, nil)
	for _, statement := range []string{`UPDATE data_sources SET provider = 'flash'`, `UPDATE financial_accounts SET external_id = 'e:used'`} {
		if _, err := conn.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	put := func(want int, accounts ...map[string]any) {
		t.Helper()
		resp := doJSON(t, "PUT", srv.URL+"/api/settings/flash/accounts", map[string]any{"accounts": accounts})
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("PUT: %d, want %d", resp.StatusCode, want)
		}
	}
	put(422, map[string]any{"id": "e:used", "name": " ", "selected": true})
	put(422, map[string]any{"id": "missing", "name": "x", "selected": true})
	put(422, map[string]any{"id": "e:used", "name": "Meal", "selected": false}) // already imported
	put(200, map[string]any{"id": "e:used", "name": "Meal", "selected": true}, map[string]any{"id": "e:spent", "name": "Flex", "selected": true})

	// What the owner saw and left out stays out, whatever its balance becomes.
	put(200, map[string]any{"id": "e:spent", "name": "Flex", "selected": false})
	found[1].Balance = &some
	merged, err := flash.NewStore(conn, key).MergeAccounts(ctx, found, nil)
	if err != nil || merged[1].Selected {
		t.Fatalf("a benefit left out was selected: %+v %v", merged, err)
	}
	put(200, map[string]any{"id": "e:spent", "name": "Flex", "selected": true})

	resp := doJSON(t, "GET", srv.URL+"/api/settings/flash/accounts", nil)
	defer resp.Body.Close()
	var got []struct {
		Name     string  `json:"name"`
		Balance  *string `json:"balance"`
		Selected bool    `json:"selected"`
		Imported bool    `json:"imported"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil || len(got) != 2 {
		t.Fatalf("accounts: %+v %v", got, err)
	}
	if got[0].Name != "Meal" || *got[0].Balance != "12.50" || !got[0].Imported || got[1].Name != "Flex" || !got[1].Selected || got[1].Imported {
		t.Fatalf("accounts: %+v", got)
	}
	var name string
	if err := conn.QueryRow(`SELECT name FROM financial_accounts`).Scan(&name); err != nil || name != "Flash · Meal" {
		t.Fatalf("account name %q %v", name, err)
	}
}

func TestFlashSessionReplacesAnUnreadableOne(t *testing.T) {
	srv, conn := newTestServer(t)
	ctx, key, lost := context.Background(), bytes.Repeat([]byte{42}, 32), bytes.Repeat([]byte{9}, 32)
	if err := flash.SaveSession(ctx, conn, lost, flash.Session{RefreshToken: "synthetic-refresh-token-old", StartDate: "2026-01-02"}); err != nil {
		t.Fatal(err)
	}
	if _, err := flash.NewStore(conn, lost).MergeAccounts(ctx, []flash.Account{{ID: "e:meal", LastMovement: time.Now()}}, nil); err != nil {
		t.Fatal(err)
	}
	resp := doJSON(t, "PUT", srv.URL+"/api/settings/flash", map[string]any{"session": "synthetic-refresh-token-new"})
	defer resp.Body.Close()
	var got map[string]bool
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil || resp.StatusCode != 200 || !got["start_date_lost"] {
		t.Fatalf("status %d, body %v, err %v", resp.StatusCode, got, err)
	}
	if session, ok, err := flash.LoadSession(ctx, conn, key); err != nil || !ok || session.RefreshToken != "synthetic-refresh-token-new" {
		t.Fatalf("session not replaced: ok=%v err=%v", ok, err)
	}
	if accounts, err := flash.LoadAccounts(ctx, conn, key); err != nil || len(accounts) != 0 {
		t.Fatalf("accounts: %v %v", accounts, err)
	}
}
