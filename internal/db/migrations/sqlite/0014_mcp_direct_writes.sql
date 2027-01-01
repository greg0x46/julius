-- +goose Up
-- MCP writes now commit without a second approval and connections are renewed
-- with rotating refresh tokens.
CREATE TABLE mcp_write_idempotency (
    owner_id INTEGER NOT NULL,
    idempotency_key TEXT NOT NULL,
    request_hash TEXT NOT NULL,
    response TEXT NOT NULL,
    created_at TEXT NOT NULL,
    PRIMARY KEY (owner_id, idempotency_key)
);
CREATE TABLE oauth_refresh_tokens (
    token_hash TEXT PRIMARY KEY,
    authorization_id TEXT NOT NULL REFERENCES mcp_authorizations(id) ON DELETE CASCADE,
    resource TEXT NOT NULL,
    parent_hash TEXT,
    access_hash TEXT NOT NULL,
    created_at TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    rotated_at TEXT,
    used_at TEXT,
    retired_at TEXT
);
CREATE INDEX ix_oauth_refresh_tokens_authorization ON oauth_refresh_tokens(authorization_id);
CREATE INDEX ix_oauth_refresh_tokens_parent ON oauth_refresh_tokens(parent_hash);
CREATE INDEX ix_oauth_refresh_tokens_access ON oauth_refresh_tokens(access_hash);
CREATE INDEX ix_oauth_refresh_tokens_expiry ON oauth_refresh_tokens(expires_at);
-- Write access was granted under the promise of one approval per change, so it
-- must be granted again, including by connections later reduced to read. Consent
-- pages already open made the same promise.
UPDATE mcp_authorizations SET revoked_at = strftime('%Y-%m-%dT%H:%M:%S', 'now') || '.000000000Z'
WHERE revoked_at IS NULL AND approved_scope <> 'mcp:access';
DELETE FROM oauth_grants WHERE kind = 'consent';

-- +goose Down
DROP TABLE oauth_refresh_tokens;
DROP TABLE mcp_write_idempotency;
