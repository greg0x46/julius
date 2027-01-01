package mcp

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/greg0x46/julius/internal/db"
	dbtypes "github.com/greg0x46/julius/internal/db/types"
	"github.com/greg0x46/julius/internal/httplog"
	"github.com/greg0x46/julius/internal/mcpaccess"
)

const (
	// connectionLifetime is how long a connection lasts without being renewed;
	// each renewal starts it again.
	connectionLifetime = 90 * 24 * time.Hour
	// refreshGrace lets processes that share one stored token renew it together.
	refreshGrace = 30 * time.Second
)

var (
	errRefreshReused       = errors.New("refresh token reused")
	errAuthorizationClosed = errors.New("authorization revoked or expired")
	errScopeExceeds        = errors.New("scope exceeds the approved one")
)

// closedAuthorization turns "no live row" into errAuthorizationClosed.
func closedAuthorization(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return errAuthorizationClosed
	}
	return err
}

type issuedTokens struct{ Access, Refresh, Scope string }

// extend renews a live authorization and returns its current scope limit and
// the approved one. It also locks the row, which orders concurrent renewals and
// revocations.
func (o *oauthServer) extend(ctx context.Context, tx *sql.Tx, authorization string) (scope, approved string, revision int, err error) {
	now := o.store.Now()
	err = tx.QueryRowContext(ctx, `UPDATE mcp_authorizations SET expires_at=? WHERE id=? AND revoked_at IS NULL AND expires_at>? AND revision=(SELECT revision FROM auth_owner WHERE id=1) RETURNING scope,approved_scope,revision`, db.FormatTime(now.Add(connectionLifetime)), authorization, db.FormatTime(now)).Scan(&scope, &approved, &revision)
	return scope, approved, revision, closedAuthorization(err)
}

// issue stores a new access token and the refresh token that renews it.
func (o *oauthServer) issue(ctx context.Context, tx *sql.Tx, client, resource, scope, authorization string, revision int, parent *string) (issuedTokens, error) {
	t := issuedTokens{Access: randomToken(), Refresh: randomToken(), Scope: scope}
	now := o.store.Now()
	if _, err := tx.ExecContext(ctx, `INSERT INTO oauth_grants(token_hash,kind,`+grantColumns+`,expires_at) VALUES(?,'access',?,'',?,?,'','','',?,?,?)`, tokenHash(t.Access), client, resource, scope, revision, authorization, db.FormatTime(now.Add(accessLifetime))); err != nil {
		return t, err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO oauth_refresh_tokens(token_hash,authorization_id,resource,parent_hash,access_hash,created_at,expires_at) VALUES(?,?,?,?,?,?,?)`, tokenHash(t.Refresh), authorization, resource, parent, tokenHash(t.Access), db.FormatTime(now), db.FormatTime(now.Add(connectionLifetime)))
	return t, err
}

// exchange issues the first tokens of a connection, for a consumed code.
func (o *oauthServer) exchange(ctx context.Context, g grant) (issuedTokens, error) {
	tx, err := o.store.DB.BeginTx(ctx, nil)
	if err != nil {
		return issuedTokens{}, err
	}
	defer tx.Rollback()
	_, _, revision, err := o.extend(ctx, tx, *g.Authorization)
	if err != nil {
		return issuedTokens{}, err
	}
	t, err := o.issue(ctx, tx, g.Client, g.Resource, g.Scope, *g.Authorization, revision, nil)
	if err != nil {
		return issuedTokens{}, err
	}
	return t, tx.Commit()
}

type refreshToken struct{ Hash, Authorization, Resource, Client, ClientName string }

func (o *oauthServer) loadRefresh(ctx context.Context, raw string) (refreshToken, error) {
	t := refreshToken{Hash: tokenHash(raw)}
	err := o.store.DB.QueryRowContext(ctx, `SELECT r.authorization_id,r.resource,c.id,c.name FROM oauth_refresh_tokens r JOIN mcp_authorizations a ON a.id=r.authorization_id JOIN oauth_clients c ON c.id=a.client_id WHERE r.token_hash=? AND r.expires_at>?`, t.Hash, db.FormatTime(o.store.Now())).Scan(dbtypes.ID(&t.Authorization), &t.Resource, &t.Client, &t.ClientName)
	return t, err
}

// rotate replaces a refresh token. A token already rotated is honored in two
// cases: within refreshGrace, when several processes renew at once, and while
// nothing issued from it was ever used, when the response was lost; the
// unreceived successors are then retired. Any other reuse means that two
// parties hold the connection, so it is revoked.
func (o *oauthServer) rotate(ctx context.Context, t refreshToken, requested string) (issuedTokens, error) {
	tx, err := o.store.DB.BeginTx(ctx, nil)
	if err != nil {
		return issuedTokens{}, err
	}
	defer tx.Rollback()
	scope, approved, revision, err := o.extend(ctx, tx, t.Authorization)
	if err != nil {
		return issuedTokens{}, err
	}
	if requested != "" {
		if mcpaccess.Rank(requested) > mcpaccess.Rank(approved) {
			return issuedTokens{}, errScopeExceeds
		}
		scope = mcpaccess.Narrowest(scope, requested)
	}
	now := o.store.Now()
	var rotated, retired *time.Time
	if err = tx.QueryRowContext(ctx, `SELECT rotated_at,retired_at FROM oauth_refresh_tokens WHERE token_hash=?`, t.Hash).Scan(dbtypes.Time(&rotated), dbtypes.Time(&retired)); err != nil {
		return issuedTokens{}, closedAuthorization(err)
	}
	reused := retired != nil
	if !reused && rotated != nil && now.Sub(*rotated) > refreshGrace {
		if err = tx.QueryRowContext(ctx, `SELECT COUNT(*)>0 FROM oauth_refresh_tokens WHERE parent_hash=? AND used_at IS NOT NULL`, t.Hash).Scan(dbtypes.Bool(&reused)); err != nil {
			return issuedTokens{}, err
		}
		if !reused {
			if _, err = tx.ExecContext(ctx, `DELETE FROM oauth_grants WHERE kind='access' AND token_hash IN (SELECT access_hash FROM oauth_refresh_tokens WHERE parent_hash=?)`, t.Hash); err != nil {
				return issuedTokens{}, err
			}
			if _, err = tx.ExecContext(ctx, `UPDATE oauth_refresh_tokens SET retired_at=? WHERE parent_hash=? AND retired_at IS NULL`, db.FormatTime(now), t.Hash); err != nil {
				return issuedTokens{}, err
			}
		}
	}
	if reused {
		if _, err = tx.ExecContext(ctx, `UPDATE mcp_authorizations SET revoked_at=? WHERE id=?`, db.FormatTime(now), t.Authorization); err != nil {
			return issuedTokens{}, err
		}
		if err = tx.Commit(); err != nil {
			return issuedTokens{}, err
		}
		return issuedTokens{}, errRefreshReused
	}
	if _, err = tx.ExecContext(ctx, `UPDATE oauth_refresh_tokens SET rotated_at=COALESCE(rotated_at,?),used_at=COALESCE(used_at,?) WHERE token_hash=?`, db.FormatTime(now), db.FormatTime(now), t.Hash); err != nil {
		return issuedTokens{}, err
	}
	issued, err := o.issue(ctx, tx, t.Client, t.Resource, scope, t.Authorization, revision, &t.Hash)
	if err != nil {
		return issuedTokens{}, err
	}
	return issued, tx.Commit()
}

// purge drops expired credentials. An expired token and a missing one are
// refused alike, so this only keeps the tables small.
func (o *oauthServer) purge(ctx context.Context) error {
	now := db.FormatTime(o.store.Now())
	if _, err := o.store.DB.ExecContext(ctx, `DELETE FROM oauth_grants WHERE expires_at<=?`, now); err != nil {
		return err
	}
	_, err := o.store.DB.ExecContext(ctx, `DELETE FROM oauth_refresh_tokens WHERE expires_at<=?`, now)
	return err
}

func (o *oauthServer) refresh(w http.ResponseWriter, r *http.Request) {
	p, ctx := r.PostForm, r.Context()
	t, err := o.loadRefresh(ctx, p.Get("refresh_token"))
	if errors.Is(err, sql.ErrNoRows) {
		reject(w, r, 400, "invalid_grant", "refresh_token_not_found_or_expired", "refresh_token")
		return
	}
	if err != nil {
		o.unavailable(w, r, "db_error")
		return
	}
	if p.Get("client_id") != t.Client {
		reject(w, r, 400, "invalid_grant", "client_id_mismatch", "client_id")
		return
	}
	httplog.SetOAuthClient(ctx, t.Client, t.ClientName)
	if t.Resource != o.resource() || (p.Has("resource") && p.Get("resource") != t.Resource) {
		reject(w, r, 400, "invalid_target", "resource_mismatch", "resource")
		return
	}
	requested := p.Get("scope")
	if requested != "" {
		if requested = normalizeScope(requested); requested == "" {
			reject(w, r, 400, "invalid_scope", scopeProblem(p.Get("scope")), "scope")
			return
		}
	}
	if err = o.purge(ctx); err != nil {
		o.unavailable(w, r, "db_error")
		return
	}
	issued, err := o.rotate(ctx, t, requested)
	switch {
	case errors.Is(err, errRefreshReused):
		httplog.Event(ctx, "oauth.refresh.reused", slog.String("client_name", t.ClientName), slog.String("client_id_prefix", t.Client))
		reject(w, r, 400, "invalid_grant", "refresh_token_reused", "refresh_token")
	case errors.Is(err, errAuthorizationClosed):
		reject(w, r, 400, "invalid_grant", "authorization_revoked", "")
	case errors.Is(err, errScopeExceeds):
		reject(w, r, 400, "invalid_scope", "scope_exceeds_approval", "scope")
	case err != nil:
		o.unavailable(w, r, "db_error")
	default:
		tokenResponse(w, issued)
	}
}

func tokenResponse(w http.ResponseWriter, t issuedTokens) {
	jsonResponse(w, 200, map[string]any{"access_token": t.Access, "token_type": "Bearer", "expires_in": int(accessLifetime / time.Second), "refresh_token": t.Refresh, "scope": t.Scope})
}
