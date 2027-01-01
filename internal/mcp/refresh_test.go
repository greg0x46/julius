package mcp

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/greg0x46/julius/internal/auth"
	"github.com/greg0x46/julius/internal/db/dbtest"
	"github.com/greg0x46/julius/internal/mcpaccess"
	"github.com/greg0x46/julius/internal/settings"
)

// connection is an OAuth client that keeps its tokens, on a movable clock.
type connection struct {
	*oauthFlow
	store           *auth.Store
	conn            *sql.DB
	access, refresh string
	offset          time.Duration
}

func newConnection(t *testing.T, conn *sql.DB, store *auth.Store, scope string) *connection {
	t.Helper()
	c := &connection{oauthFlow: newFlow(t, store), store: store, conn: conn}
	store.Now = func() time.Time { return time.Now().Add(c.offset) }
	c.params.Set("scope", scope)
	w := oauthRequest(c.handler, "POST", "/oauth/token", c.exchange(c.approve(t)).Encode(), nil, "")
	c.access, c.refresh, _ = tokens(t, w)
	return c
}
func connect(t *testing.T, conn *sql.DB, scope string) *connection {
	t.Helper()
	store := auth.NewStore(conn)
	if err := store.Initialize(context.Background(), "owner@example.com", "synthetic-password", bytes.Repeat([]byte{42}, 32), nil); err != nil {
		t.Fatal(err)
	}
	return newConnection(t, conn, store, scope)
}
func tokens(t *testing.T, w *httptest.ResponseRecorder) (access, refresh, scope string) {
	t.Helper()
	var out struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		Scope   string `json:"scope"`
		Expires int    `json:"expires_in"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Access == "" || out.Refresh == "" || out.Access == out.Refresh || out.Expires != 3600 {
		t.Fatalf("tokens: %d %s", w.Code, w.Body)
	}
	return out.Access, out.Refresh, out.Scope
}
func (c *connection) post(token string, change func(url.Values)) *httptest.ResponseRecorder {
	v := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {token}, "client_id": {c.client}, "resource": {testConfig.PublicURL + "/mcp"}}
	if change != nil {
		change(v)
	}
	return oauthRequest(c.handler, "POST", "/oauth/token", v.Encode(), nil, "")
}
func (c *connection) renew(t *testing.T) (scope string) {
	t.Helper()
	c.access, c.refresh, scope = tokens(t, c.post(c.refresh, nil))
	return scope
}
func (c *connection) usable(t *testing.T, access string) bool {
	t.Helper()
	w := request(t, c.handler, access, "", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	return w.Code == 200
}
func (c *connection) write(t *testing.T, key string) bool {
	t.Helper()
	return callOperation(t, c.handler, c.access, "create_scenario", map[string]any{"data": map[string]any{"name": "Synthetic"}, "idempotency_key": key}, nil)
}
func (c *connection) authorization(t *testing.T) mcpaccess.Authorization {
	t.Helper()
	store := mcpaccess.NewStore(c.conn)
	store.Now = c.store.Now
	list, err := store.List(context.Background())
	if err != nil || len(list) == 0 {
		t.Fatalf("authorizations: %v %v", list, err)
	}
	return list[0]
}

func TestRefreshKeepsWritingWithoutANewApproval(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, conn *sql.DB) {
		c := connect(t, conn, mcpaccess.ReadWrite)
		if !c.write(t, "synthetic-hour-0") {
			t.Fatal("first write refused")
		}
		// Well past 90 days in total, never 90 days without use.
		for _, step := range []time.Duration{time.Hour + time.Minute, 89 * 24 * time.Hour, 89 * 24 * time.Hour} {
			c.offset += step
			if c.usable(t, c.access) {
				t.Fatal("access token outlived one hour")
			}
			if scope := c.renew(t); scope != mcpaccess.ReadWrite {
				t.Fatalf("scope: %q", scope)
			}
			if !c.write(t, "synthetic-after-"+c.offset.String()) {
				t.Fatal("write refused after renewal")
			}
			if left := c.authorization(t).ExpiresAt.Sub(c.store.Now()); left < connectionLifetime-time.Minute || left > connectionLifetime {
				t.Fatalf("connection expires in %v", left)
			}
		}
		var stored int
		if err := conn.QueryRow(`SELECT COUNT(*) FROM oauth_refresh_tokens WHERE token_hash=? OR access_hash=? OR parent_hash=?`, c.refresh, c.access, c.refresh).Scan(&stored); err != nil || stored != 0 {
			t.Fatalf("token stored in clear: %d %v", stored, err)
		}
		c.offset += connectionLifetime + time.Minute
		expectOAuthError(t, c.post(c.refresh, nil), 400, "invalid_grant")
		if !c.authorization(t).Expired {
			t.Fatal("unused connection still listed as active")
		}
	})
}

func TestRefreshMetadata(t *testing.T) {
	c := connect(t, dbtest.OpenSQLite(t), mcpaccess.Read)
	w := oauthRequest(c.handler, "GET", "/.well-known/oauth-authorization-server", "", nil, "")
	if !strings.Contains(w.Body.String(), `"grant_types_supported":["authorization_code","refresh_token"]`) {
		t.Fatalf("metadata: %s", w.Body)
	}
}

func TestRefreshRejectsOtherBindings(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, conn *sql.DB) {
		c := connect(t, conn, mcpaccess.Read)
		other := newFlow(t, c.store)
		for _, tc := range []struct {
			name, code string
			status     int
			token      string
			change     func(url.Values)
		}{
			{"unknown token", "invalid_grant", 400, "never-issued", nil},
			{"access token", "invalid_grant", 400, c.access, nil},
			{"other client", "invalid_grant", 400, c.refresh, func(v url.Values) { v.Set("client_id", other.client) }},
			{"no client", "invalid_grant", 400, c.refresh, func(v url.Values) { v.Del("client_id") }},
			{"other resource", "invalid_target", 400, c.refresh, func(v url.Values) { v.Set("resource", "https://other.example/mcp") }},
			{"wider scope", "invalid_scope", 400, c.refresh, func(v url.Values) { v.Set("scope", mcpaccess.ReadWrite) }},
			{"unknown scope", "invalid_scope", 400, c.refresh, func(v url.Values) { v.Set("scope", "mcp:everything") }},
			{"client secret", "invalid_client", 401, c.refresh, func(v url.Values) { v.Set("client_secret", "synthetic") }},
		} {
			expectOAuthError(t, c.post(tc.token, tc.change), tc.status, tc.code)
		}
		// None of the refusals rotated or revoked anything; resource is optional.
		c.access, c.refresh, _ = tokens(t, c.post(c.refresh, func(v url.Values) { v.Del("resource") }))
		if !c.usable(t, c.access) {
			t.Fatal("refused attempts affected the connection")
		}
		// A connection bound to a previous public address is not renewed.
		if _, err := conn.Exec(`UPDATE oauth_refresh_tokens SET resource='https://old.example/mcp'`); err != nil {
			t.Fatal(err)
		}
		expectOAuthError(t, c.post(c.refresh, nil), 400, "invalid_target")
	})
}

func TestRefreshReuseRevokesTheConnection(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, conn *sql.DB) {
		c := connect(t, conn, mcpaccess.ReadWrite)
		stolen := c.refresh
		c.renew(t)
		if !c.usable(t, c.access) {
			t.Fatal("renewed token refused")
		}
		c.offset += refreshGrace + time.Second
		h, sink := withLogging(c.handler)
		c.handler = h
		expectOAuthError(t, c.post(stolen, nil), 400, "invalid_grant")
		line := sink.one(t)
		line.expectError(t, wantError{code: "invalid_grant", reason: "refresh_token_reused", field: "refresh_token"})
		line.expectEvent(t, "oauth.refresh.reused", map[string]string{"client_name": "Synthetic client <script>", "client_id_prefix": c.client[:8]})
		expectAbsent(t, line.raw, stolen, c.refresh, c.access)
		if c.usable(t, c.access) || c.authorization(t).RevokedAt == nil {
			t.Fatal("connection survived the reuse")
		}
		expectOAuthError(t, c.post(c.refresh, nil), 400, "invalid_grant")
	})
}

// A client that never received a renewal repeats it with the old token.
func TestRefreshRecoversFromALostResponse(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, conn *sql.DB) {
		c := connect(t, conn, mcpaccess.ReadWrite)
		old := c.refresh
		lostAccess, lostRefresh, _ := tokens(t, c.post(old, nil))
		for range 2 {
			c.offset += 10 * time.Minute
			c.access, c.refresh, _ = tokens(t, c.post(old, nil))
		}
		if !c.usable(t, c.access) || c.usable(t, lostAccess) {
			t.Fatal("only the received token may work")
		}
		// The lost token turning up means someone else received it.
		expectOAuthError(t, c.post(lostRefresh, nil), 400, "invalid_grant")
		if c.usable(t, c.access) {
			t.Fatal("connection survived two holders")
		}
	})
}

func TestRefreshSimultaneousRenewalsAllSucceed(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, conn *sql.DB) {
		c := connect(t, conn, mcpaccess.ReadWrite)
		responses := make([]*httptest.ResponseRecorder, 6)
		var wg sync.WaitGroup
		for i := range responses {
			wg.Go(func() { responses[i] = c.post(c.refresh, nil) })
		}
		wg.Wait()
		for _, w := range responses {
			access, refresh, _ := tokens(t, w)
			if !c.usable(t, access) {
				t.Fatal("parallel renewal refused")
			}
			// Each holder keeps renewing on its own.
			c.access, c.refresh, _ = tokens(t, c.post(refresh, nil))
			if !c.usable(t, c.access) {
				t.Fatal("parallel chain broken")
			}
		}
		if c.authorization(t).RevokedAt != nil {
			t.Fatal("simultaneous renewals revoked the connection")
		}
	})
}

func TestRefreshFollowsTheOwnersLimit(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, conn *sql.DB) {
		ctx := context.Background()
		c := connect(t, conn, mcpaccess.ReadWrite)
		access := mcpaccess.NewStore(conn)
		id := c.authorization(t).ID
		if err := access.SetScope(ctx, id, mcpaccess.Read); err != nil {
			t.Fatal(err)
		}
		if c.write(t, "synthetic-reduced") {
			t.Fatal("reduced connection wrote")
		}
		// Asking for the approved scope does not undo the reduction.
		var scope string
		c.access, c.refresh, scope = tokens(t, c.post(c.refresh, func(v url.Values) { v.Set("scope", mcpaccess.ReadWrite) }))
		if scope != mcpaccess.Read || c.write(t, "synthetic-renewed") {
			t.Fatalf("renewal widened the access to %q", scope)
		}
		expectOAuthError(t, c.post(c.refresh, func(v url.Values) { v.Set("scope", mcpaccess.Operate) }), 400, "invalid_scope")
		// Only the owner restores it, and never above what was approved.
		if err := access.SetScope(ctx, id, mcpaccess.Operate); err == nil {
			t.Fatal("scope raised above the approval")
		}
		if err := access.SetScope(ctx, id, mcpaccess.ReadWrite); err != nil {
			t.Fatal(err)
		}
		if c.write(t, "synthetic-old-token") {
			t.Fatal("a token issued for reading wrote")
		}
		if scope = c.renew(t); scope != mcpaccess.ReadWrite || !c.write(t, "synthetic-restored") {
			t.Fatalf("restored scope: %q", scope)
		}
	})
}

func TestRefreshIsBlockedWithTheAccess(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		status int
		code   string
		block  func(*connection) error
	}{
		{"revoked in settings", 400, "invalid_grant", func(c *connection) error {
			return mcpaccess.NewStore(c.conn).Revoke(ctx, c.authorization(t).ID)
		}},
		{"password changed", 400, "invalid_grant", func(c *connection) error { return c.store.ResetPassword(ctx, "another-synthetic-password") }},
		{"MCP disabled", 403, "access_denied", func(c *connection) error { return mcpaccess.SetEnabled(ctx, c.conn, false) }},
		{"authentication disabled", 403, "access_denied", func(c *connection) error { return settings.SetAuthenticationEnabled(ctx, c.conn, false) }},
		{"revoked by the client with the refresh token", 400, "invalid_grant", func(c *connection) error {
			p := url.Values{"client_id": {c.client}, "token": {c.refresh}, "token_type_hint": {"refresh_token"}}
			if w := oauthRequest(c.handler, "POST", "/oauth/revoke", p.Encode(), nil, ""); w.Code != 200 {
				t.Errorf("revocation: %d", w.Code)
			}
			return nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dbtest.Each(t, func(t *testing.T, conn *sql.DB) {
				c := connect(t, conn, mcpaccess.ReadWrite)
				if err := tc.block(c); err != nil {
					t.Fatal(err)
				}
				if c.usable(t, c.access) {
					t.Fatal("access token still accepted")
				}
				expectOAuthError(t, c.post(c.refresh, nil), tc.status, tc.code)
			})
		})
	}
}

// Another client's refresh token cannot be used to revoke its connection.
func TestRefreshRevocationIsBoundToTheClient(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, conn *sql.DB) {
		c := connect(t, conn, mcpaccess.Read)
		other := newFlow(t, c.store)
		p := url.Values{"client_id": {other.client}, "token": {c.refresh}}
		if w := oauthRequest(c.handler, "POST", "/oauth/revoke", p.Encode(), nil, ""); w.Code != 200 {
			t.Fatal(w.Code)
		}
		c.renew(t)
	})
}

// Operation receipts belong to this identity, so they survive the hourly token.
func TestRenewalKeepsTheIdentityOfTheConnection(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, conn *sql.DB) {
		c := connect(t, conn, mcpaccess.Operate)
		first, err := (&oauthServer{store: c.store, config: testConfig}).authenticate(httptest.NewRequest("POST", "/mcp", nil), c.access)
		if err != nil {
			t.Fatal(err)
		}
		c.renew(t)
		second, err := (&oauthServer{store: c.store, config: testConfig}).authenticate(httptest.NewRequest("POST", "/mcp", nil), c.access)
		if err != nil || first.Authorization == "" || first.Authorization != second.Authorization {
			t.Fatalf("identity changed on renewal: %+v %+v %v", first, second, err)
		}
	})
}
