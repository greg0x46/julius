package mcp

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/greg0x46/julius/internal/auth"
	"github.com/greg0x46/julius/internal/categories"
	"github.com/greg0x46/julius/internal/db"
	"github.com/greg0x46/julius/internal/db/dbtest"
	"github.com/greg0x46/julius/internal/httpapi"
	"github.com/greg0x46/julius/internal/mcpaccess"
	"github.com/greg0x46/julius/internal/money"
	"github.com/greg0x46/julius/internal/settings"
	"github.com/greg0x46/julius/internal/transactions"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type writeFixture struct {
	conn                      *sql.DB
	store                     *auth.Store
	handler                   http.Handler
	token, readToken, account string
	session                   *sdk.ClientSession
}

func connectSession(t *testing.T, handler http.Handler, token string) *sdk.ClientSession {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	client := sdk.NewClient(&sdk.Implementation{Name: "synthetic-writer", Version: "1"}, nil)
	session, err := client.Connect(context.Background(), &sdk.StreamableClientTransport{Endpoint: srv.URL + "/mcp", HTTPClient: &http.Client{Transport: bearerTransport{token}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}
func newWriteFixture(t *testing.T, conn *sql.DB) *writeFixture {
	t.Helper()
	store, readToken := setup(t, conn)
	f := newFlow(t, store)
	f.params.Set("scope", writeScope+" "+mcpScope)
	token := f.token(t, f.approve(t))
	handler, err := NewHandler(true, testConfig, store)
	if err != nil {
		t.Fatal(err)
	}
	fixture := &writeFixture{conn: conn, store: store, handler: handler, token: token, readToken: readToken, account: uuid.NewString()}
	now := db.FormatTime(time.Now())
	if _, err = conn.Exec(`INSERT INTO financial_accounts(id,origin,name,account_type,currency_code,opening_balance,created_at,updated_at) VALUES(?,'manual','Synthetic cash','BANK','BRL','100',?,?)`, fixture.account, now, now); err != nil {
		t.Fatal(err)
	}
	fixture.session = connectSession(t, handler, token)
	return fixture
}

// try returns the applied output, or the tool error text.
func (f *writeFixture) try(tool string, args any) (writeToolOutput, string) {
	result, err := f.session.CallTool(context.Background(), &sdk.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		return writeToolOutput{}, "protocol: " + err.Error()
	}
	if result.IsError {
		content, _ := json.Marshal(result.Content)
		return writeToolOutput{}, string(content)
	}
	raw, _ := json.Marshal(result.StructuredContent)
	var out writeToolOutput
	if err = json.Unmarshal(raw, &out); err != nil {
		return out, err.Error()
	}
	return out, ""
}
func (f *writeFixture) call(t *testing.T, tool string, args any) writeToolOutput {
	t.Helper()
	out, failure := f.try(tool, args)
	if failure != "" || out.State != "applied" || out.Operation != tool {
		t.Fatalf("%s failed: %s %+v", tool, failure, out)
	}
	return out
}

// withKey adds a fresh idempotency key to the calls that require one.
func withKey(tool string, args map[string]any) bool {
	takesKey := strings.HasPrefix(tool, "create_") || tool == "adjust_manual_account"
	if takesKey {
		args["idempotency_key"] = uuid.NewString()
	}
	return takesKey
}

// apply runs a write, repeats it when it takes a key, and returns the record's ID.
func (f *writeFixture) apply(t *testing.T, tool string, args map[string]any) string {
	t.Helper()
	takesKey := withKey(tool, args)
	out := f.call(t, tool, args)
	if takesKey {
		again := f.call(t, tool, args)
		if out.Replayed || !again.Replayed || string(again.Result.Data) != string(out.Result.Data) || !slices.Equal(again.AffectedIDs, out.AffectedIDs) {
			t.Fatalf("%s repeated differently: %+v then %+v", tool, out, again)
		}
		delete(args, "idempotency_key")
	}
	if out.Result.Status == 204 {
		return ""
	}
	var item struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(out.Result.Data, &item); err != nil || item.ID == "" || !slices.Contains(out.AffectedIDs, item.ID) {
		t.Fatalf("result: %+v %v", out, err)
	}
	return item.ID
}
func (f *writeFixture) manual() map[string]any {
	return map[string]any{"account_id": f.account, "description": "Synthetic feira", "amount": "-12.3457", "occurred_at": "2026-10-01"}
}
func (f *writeFixture) count(t *testing.T, table string, want int) {
	t.Helper()
	var count int
	if err := f.conn.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&count); err != nil || count != want {
		t.Fatalf("%s: %d rows, want %d (%v)", table, count, want, err)
	}
}

func TestMCPWriteManualLifecycle(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, conn *sql.DB) {
		ctx := context.Background()
		f := newWriteFixture(t, conn)
		cat, err := categories.Create(ctx, conn, "Synthetic food", money.Expense, "coffee", "#2a78d6")
		if err != nil {
			t.Fatal(err)
		}
		out := f.call(t, "create_manual_transaction", map[string]any{"data": f.manual(), "idempotency_key": "synthetic-create-1"})
		var item struct{ ID, Amount string }
		_ = json.Unmarshal(out.Result.Data, &item)
		if out.Result.Status != 201 || item.Amount != "-12.3457" || !slices.Equal(out.AffectedIDs, []string{item.ID}) {
			t.Fatalf("create: %+v", out)
		}
		if raw, _ := json.Marshal(out); strings.Contains(string(raw), "approval") || strings.Contains(string(raw), "http") {
			t.Fatalf("result still points to an approval: %s", raw)
		}
		f.call(t, "assign_transaction_category", map[string]any{"id": item.ID, "data": map[string]any{"category_id": cat.ID}})
		current, found, err := transactions.GetItem(ctx, conn, item.ID)
		if err != nil || !found || current.InternalCategory == nil || current.InternalCategory.ID != cat.ID {
			t.Fatalf("category not applied: %+v %v", current, err)
		}
		data := f.manual()
		data["amount"] = "-15.0001"
		out = f.call(t, "update_manual_transaction", map[string]any{"id": item.ID, "data": data})
		if before, _ := json.Marshal(out.Before); !strings.Contains(string(before), "-12.3457") || !strings.Contains(string(out.Result.Data), "-15.0001") {
			t.Fatalf("update must return the data before and after: %s %s", before, out.Result.Data)
		}
		balance, err := transactions.AccountBalance(ctx, conn, f.account)
		if err != nil || balance == nil || *balance != "84.9999" {
			t.Fatalf("balance: %v %v", balance, err)
		}
		out = f.call(t, "delete_manual_transaction", map[string]any{"id": item.ID, "data": map[string]any{}})
		if before, _ := json.Marshal(out.Before); out.Result.Status != 204 || !strings.Contains(string(before), "-15.0001") {
			t.Fatalf("delete: %+v", out)
		}
		if _, found, err = transactions.GetItem(ctx, conn, item.ID); err != nil || found {
			t.Fatal("delete not applied")
		}
		var deleted sql.NullString
		if err = conn.QueryRow(`SELECT deleted_at FROM financial_transactions WHERE id=?`, item.ID).Scan(&deleted); err != nil || !deleted.Valid {
			t.Fatalf("not soft deleted: %v", err)
		}
		if _, failure := f.try("delete_manual_transaction", map[string]any{"id": item.ID, "data": map[string]any{}}); !strings.Contains(failure, "nothing was written") {
			t.Fatalf("repeated deletion: %q", failure)
		}
	})
}

// Every write tool refuses a read-only connection, and one reduced to read,
// without changing anything.
func TestMCPWriteToolsRefuseReadOnlyConnections(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, conn *sql.DB) {
		f := newWriteFixture(t, conn)
		ctx := context.Background()
		if err := mcpaccess.NewStore(conn).SetScope(ctx, authorizationID(t, conn, f.token), mcpaccess.Read); err != nil {
			t.Fatal(err)
		}
		tools, err := f.session.ListTools(ctx, &sdk.ListToolsParams{})
		if err != nil {
			t.Fatal(err)
		}
		listed := map[string]*sdk.Tool{}
		for _, tool := range tools.Tools {
			listed[tool.Name] = tool
		}
		if listed["get_write_result"] != nil || listed["get_operation_result"] == nil {
			t.Fatal("unexpected result tools")
		}
		for _, operation := range writeOperations {
			tool := listed[operation]
			if tool == nil {
				t.Fatalf("missing tool %s", operation)
			}
			a := tool.Annotations
			adds := strings.HasPrefix(operation, "create_") || operation == "adjust_manual_account"
			if a == nil || a.ReadOnlyHint || !a.IdempotentHint || a.DestructiveHint == nil || *a.DestructiveHint == adds || a.OpenWorldHint == nil || *a.OpenWorldHint {
				t.Fatalf("annotations of %s: %+v", operation, a)
			}
			if schema, _ := json.Marshal(tool.InputSchema); strings.Contains(string(schema), `"idempotency_key"`) != adds {
				t.Fatalf("idempotency key of %s: %s", operation, schema)
			}
			if !strings.Contains(tool.Description, "saves it immediately") || strings.Contains(tool.Description, "approval_url") {
				t.Fatalf("description of %s: %s", operation, tool.Description)
			}
			// The scope is checked before the arguments, which are only shaped here.
			args := map[string]any{"data": requiredFields(tool)}
			withKey(operation, args)
			if !strings.HasPrefix(operation, "create_") {
				args["id"] = uuid.NewString()
			}
			if strings.HasSuffix(operation, "_planned_transaction") {
				args["scenario_id"] = uuid.NewString()
			}
			if _, failure := f.try(operation, args); !strings.Contains(failure, "mcp:write scope required") {
				t.Fatalf("%s: %q", operation, failure)
			}
			raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": operation, "arguments": args}})
			if w := request(t, f.handler, f.readToken, "", string(raw)); !strings.Contains(w.Body.String(), "mcp:write scope required") {
				t.Fatalf("read scope %s: %s", operation, w.Body)
			}
		}
		for table, want := range map[string]int{"financial_accounts": 1, "financial_transactions": 0, "automation_rules": 0, "goals": 0, "scenarios": 0, "payables": 0, "transfer_links": 0, "account_balance_adjustments": 0, "investment_accounts": 0, "investment_operations": 0, "mcp_write_idempotency": 0} {
			f.count(t, table, want)
		}
	})
}

// requiredFields fills the required data fields of a tool with values that
// satisfy its schema.
func requiredFields(tool *sdk.Tool) map[string]any {
	raw, _ := json.Marshal(tool.InputSchema)
	var schema struct {
		Properties struct {
			Data struct {
				Required   []string
				Properties map[string]struct {
					Type  any
					Enum  []any
					Ref   string `json:"$ref"`
					Items any
				}
			}
		}
	}
	_ = json.Unmarshal(raw, &schema)
	data := map[string]any{}
	for _, name := range schema.Properties.Data.Required {
		field := schema.Properties.Data.Properties[name]
		switch {
		case len(field.Enum) > 0:
			data[name] = field.Enum[0]
		case field.Type == "boolean":
			data[name] = true
		case field.Type == "integer":
			data[name] = 1
		case strings.Contains(fmt.Sprint(field.Type), "array"):
			data[name] = []any{}
		case strings.HasSuffix(name, "_id"):
			data[name] = uuid.NewString()
		default:
			data[name] = "1"
		}
	}
	return data
}

// The permission is checked again inside the write's transaction, after the
// call was authenticated and may have waited for others.
func TestMCPWriteRechecksPermissionInsideTheTransaction(t *testing.T) {
	for _, tc := range []struct{ name, query string }{
		{"revoked", `UPDATE mcp_authorizations SET revoked_at=created_at WHERE id=?`},
		{"read-only connection", `UPDATE mcp_authorizations SET scope='mcp:access' WHERE id=?`},
		{"expired connection", `UPDATE mcp_authorizations SET expires_at=created_at WHERE id=?`},
		{"stale connection revision", `UPDATE mcp_authorizations SET revision=revision+1 WHERE id=?`},
		{"read-only token", `UPDATE oauth_grants SET scope='mcp:access' WHERE authorization_id=?`},
		{"expired token", `UPDATE oauth_grants SET expires_at='2000-01-01T00:00:00Z' WHERE authorization_id=?`},
		{"owner revision", `UPDATE auth_owner SET revision=revision+1 WHERE id=1 AND CAST(? AS TEXT) IS NOT NULL`},
		{"MCP disabled", ""},
		{"authentication disabled", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dbtest.Each(t, func(t *testing.T, conn *sql.DB) {
				ctx := context.Background()
				f := newWriteFixture(t, conn)
				o := &oauthServer{store: f.store, config: testConfig}
				guard := func(ctx context.Context, q transactions.Querier) error {
					return o.requireWriteGrant(ctx, q, tokenHash(f.token))
				}
				data, _ := json.Marshal(f.manual())
				in := httpapi.MCPWriteRequest{Operation: "create_manual_transaction", Data: data, IdempotencyKey: "synthetic-before"}
				if _, err := httpapi.ApplyMCPWrite(ctx, conn, in, guard); err != nil {
					t.Fatal(err)
				}
				var err error
				switch tc.name {
				case "MCP disabled":
					err = mcpaccess.SetEnabled(ctx, conn, false)
				case "authentication disabled":
					err = settings.SetAuthenticationEnabled(ctx, conn, false)
				default:
					_, err = conn.Exec(tc.query, authorizationID(t, conn, f.token))
				}
				if err != nil {
					t.Fatal(err)
				}
				in.IdempotencyKey = "synthetic-after"
				if _, err = httpapi.ApplyMCPWrite(ctx, conn, in, guard); err != httpapi.ErrMCPWriteForbidden {
					t.Fatalf("queued write: %v", err)
				}
				if _, failure := f.try("create_manual_transaction", map[string]any{"data": f.manual(), "idempotency_key": "synthetic-next"}); failure == "" {
					t.Fatal("next call accepted")
				}
				f.count(t, "financial_transactions", 1)
				f.count(t, "mcp_write_idempotency", 1)
			})
		})
	}
}

func TestMCPWriteFailuresLeaveNothingBehind(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, conn *sql.DB) {
		f := newWriteFixture(t, conn)
		cat, err := categories.Create(context.Background(), conn, "Synthetic", money.Expense, "coffee", "#2a78d6")
		if err != nil {
			t.Fatal(err)
		}
		missing := f.manual()
		missing["account_id"] = uuid.NewString()
		for name, args := range map[string]map[string]any{
			"validation": {"data": map[string]any{"account_id": f.account, "description": "Synthetic", "amount": "1e4", "occurred_at": "2026-10-01"}, "idempotency_key": "synthetic-invalid"},
			"domain":     {"data": missing, "idempotency_key": "synthetic-missing"},
			"no key":     {"data": f.manual()},
		} {
			if _, failure := f.try("create_manual_transaction", args); failure == "" || strings.HasPrefix(failure, "protocol") {
				t.Fatalf("%s must be a tool error: %q", name, failure)
			}
		}
		data := f.manual()
		data["category_id"] = cat.ID
		args := map[string]any{"data": data, "idempotency_key": "synthetic-rollback"}
		drop := dbtest.FailInserts(t, conn, "transaction_category_events", "")
		if _, failure := f.try("create_manual_transaction", args); !strings.Contains(failure, "nothing was written") || strings.Contains(failure, "SQL") {
			t.Fatalf("failure in the middle: %q", failure)
		}
		f.count(t, "financial_transactions", 0)
		f.count(t, "mcp_write_idempotency", 0)
		drop()
		if out := f.call(t, "create_manual_transaction", args); out.Replayed {
			t.Fatal("a failed attempt must not consume its key")
		}
		f.count(t, "financial_transactions", 1)
	})
}

// Two handlers stand for two processes: only the database keeps them apart.
func TestMCPWriteConcurrentRepetitionsWriteOnce(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, conn *sql.DB) {
		f := newWriteFixture(t, conn)
		other := *f
		handler, err := NewHandler(true, testConfig, f.store)
		if err != nil {
			t.Fatal(err)
		}
		other.session = connectSession(t, handler, f.token)
		args := map[string]any{"data": f.manual(), "idempotency_key": "synthetic-parallel"}
		adjust := map[string]any{"id": f.account, "data": map[string]any{"amount": "1", "description": "Synthetic"}, "idempotency_key": "synthetic-adjust"}
		var wg sync.WaitGroup
		var mu sync.Mutex
		ids, first := map[string]bool{}, 0
		for i := range 8 {
			wg.Go(func() {
				caller := []*writeFixture{f, &other}[i%2]
				if out, failure := caller.try("adjust_manual_account", adjust); failure != "" || out.State != "applied" {
					t.Errorf("adjustment: %s", failure)
				}
				out, failure := caller.try("create_manual_transaction", args)
				mu.Lock()
				defer mu.Unlock()
				if failure != "" || len(out.AffectedIDs) != 1 {
					t.Errorf("call %d: %s %+v", i, failure, out)
					return
				}
				ids[out.AffectedIDs[0]] = true
				if !out.Replayed {
					first++
				}
			})
		}
		wg.Wait()
		if len(ids) != 1 || first != 1 {
			t.Fatalf("records %v, written %d times", ids, first)
		}
		f.count(t, "financial_transactions", 1)
		f.count(t, "account_balance_adjustments", 1)
	})
}

// Different writes sent together all apply.
func TestMCPWriteConcurrentChangesAllApply(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, conn *sql.DB) {
		f := newWriteFixture(t, conn)
		var wg sync.WaitGroup
		for i := range 10 {
			wg.Go(func() {
				if _, failure := f.try("create_manual_transaction", map[string]any{"data": f.manual(), "idempotency_key": fmt.Sprintf("synthetic-%d", i)}); failure != "" {
					t.Errorf("write %d: %s", i, failure)
				}
			})
		}
		wg.Wait()
		f.count(t, "financial_transactions", 10)
	})
}

func TestMCPWriteKeyIsBoundToItsArguments(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, conn *sql.DB) {
		f := newWriteFixture(t, conn)
		f.call(t, "create_manual_transaction", map[string]any{"data": f.manual(), "idempotency_key": "synthetic-same-key"})
		changed := f.manual()
		changed["amount"] = "-99"
		for tool, data := range map[string]map[string]any{"create_manual_transaction": changed, "create_scenario": {"name": "Synthetic"}} {
			if _, failure := f.try(tool, map[string]any{"data": data, "idempotency_key": "synthetic-same-key"}); !strings.Contains(failure, "already used with different arguments") {
				t.Fatalf("%s reused the key: %q", tool, failure)
			}
		}
		f.count(t, "financial_transactions", 1)
		f.count(t, "scenarios", 0)
	})
}

func TestMCPWriteRuleToolSchemas(t *testing.T) {
	f := newWriteFixture(t, dbtest.OpenSQLite(t))
	cat := f.apply(t, "create_category", map[string]any{"data": map[string]any{"name": "Synthetic category", "kind": "expense", "icon": "coffee", "color": "#2a78d6"}})
	out := f.call(t, "create_automation_rule", map[string]any{"idempotency_key": "synthetic-rule", "data": map[string]any{"name": "Synthetic rule", "is_active": true, "logic_operator": "and", "conditions": []any{map[string]any{"field": "description", "operator": "contains", "value": "Synthetic"}}, "actions": []any{map[string]any{"type": "set_category", "category_id": cat}}}})
	if len(out.AffectedIDs) == 0 || out.AffectedIDs[len(out.AffectedIDs)-1] == "" {
		t.Fatalf("rule ID missing: %+v", out)
	}
}

func TestWriteApprovalRouteIsGone(t *testing.T) {
	f := newWriteFixture(t, dbtest.OpenSQLite(t))
	for _, method := range []string{"GET", "POST"} {
		if w := oauthRequest(f.handler, method, "/oauth/write", "", nil, testConfig.PublicURL); w.Code != 404 {
			t.Fatalf("%s /oauth/write: %d", method, w.Code)
		}
	}
}
