package db_test

import (
	"context"
	"os"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/greg0x46/julius/internal/db/dbtest"
)

// Write access granted before 0014 came with a promise of one approval per
// change, so the migration must end it; read-only connections continue.
func TestMCPDirectWritesMigrationEndsOlderWriteConnections(t *testing.T) {
	const read, write, operate = "mcp:access", "mcp:access mcp:write", "mcp:access mcp:write mcp:operations"
	for _, backend := range dbtest.Backends() {
		t.Run(backend.Name, func(t *testing.T) {
			conn := backend.Open(t)
			dialect := goose.DialectSQLite3
			if backend.Name == "postgres" {
				dialect = goose.DialectPostgres
			}
			provider, err := goose.NewProvider(dialect, conn, os.DirFS("migrations/"+backend.Name))
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			if _, err := provider.DownTo(ctx, 13); err != nil {
				t.Fatal(err)
			}
			exec := func(query string, args ...any) {
				t.Helper()
				if _, err := conn.Exec(query, args...); err != nil {
					t.Fatal(err)
				}
			}
			const past, future = "2026-01-01T00:00:00.000000000Z", "2099-01-01T00:00:00.000000000Z"
			exec(`INSERT INTO oauth_clients(id,name,redirect_uris,created_at) VALUES('client','Synthetic','[]',?)`, past)
			connections := []struct {
				id, scope, approved string
				revoked             any
				wantRevoked         bool
			}{
				{"00000000-0000-0000-0000-000000000001", read, read, nil, false},
				{"00000000-0000-0000-0000-000000000002", write, write, nil, true},
				{"00000000-0000-0000-0000-000000000003", operate, operate, nil, true},
				{"00000000-0000-0000-0000-000000000004", read, write, nil, true},
				{"00000000-0000-0000-0000-000000000005", write, write, past, true},
			}
			for _, c := range connections {
				exec(`INSERT INTO mcp_authorizations(id,client_id,scope,approved_scope,revision,created_at,expires_at,revoked_at) VALUES(?,'client',?,?,1,?,?,?)`, c.id, c.scope, c.approved, past, future, c.revoked)
			}
			for _, kind := range []string{"consent", "access"} {
				exec(`INSERT INTO oauth_grants(token_hash,kind,client_id,redirect_uri,resource,scope,challenge,state,csrf_hash,revision,expires_at) VALUES(?,?,'client','','','','','','',1,?)`, kind, kind, future)
			}
			if _, err := provider.UpTo(ctx, 14); err != nil {
				t.Fatal(err)
			}
			for _, c := range connections {
				var revoked, unchanged bool
				if err := conn.QueryRow(`SELECT CASE WHEN revoked_at IS NULL THEN 0 ELSE 1 END, CASE WHEN revoked_at=? THEN 1 ELSE 0 END FROM mcp_authorizations WHERE id=?`, past, c.id).Scan(&revoked, &unchanged); err != nil {
					t.Fatal(err)
				}
				if revoked != c.wantRevoked || unchanged != (c.revoked != nil) {
					t.Errorf("%s (approved %q): revoked %t, date kept %t", c.id, c.approved, revoked, unchanged)
				}
			}
			var consents, tokens int
			if err := conn.QueryRow(`SELECT (SELECT COUNT(*) FROM oauth_grants WHERE kind='consent'),(SELECT COUNT(*) FROM oauth_grants WHERE kind='access')`).Scan(&consents, &tokens); err != nil || consents != 0 || tokens != 1 {
				t.Errorf("open consent pages %d, access tokens %d (%v)", consents, tokens, err)
			}
			if _, err := provider.DownTo(ctx, 13); err != nil {
				t.Fatal(err)
			}
		})
	}
}
