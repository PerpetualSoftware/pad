-- Support access grants and hourly use records.
-- Grants are workspace-scoped, time-limited, view-only, and never exported.
-- User foreign keys use ON DELETE SET NULL so deleting an owner or admin keeps
-- the grant history and use records intact without identity.
-- Timestamps are server-computed fixed-width UTC text that orders as text.
CREATE TABLE IF NOT EXISTS support_access_grants (
    id           TEXT PRIMARY KEY,
    workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    granted_by   TEXT NULL REFERENCES users(id) ON DELETE SET NULL,
    note         TEXT NOT NULL DEFAULT '',
    created_at   TEXT NOT NULL,
    expires_at   TEXT NOT NULL,
    ended_at     TEXT NULL,
    ended_by     TEXT NULL REFERENCES users(id) ON DELETE SET NULL,
    end_reason   TEXT NULL CHECK (end_reason IN ('revoked', 'expired'))
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_support_access_grants_open
    ON support_access_grants(workspace_id) WHERE ended_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_support_access_grants_expires
    ON support_access_grants(expires_at) WHERE ended_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_support_access_grants_workspace
    ON support_access_grants(workspace_id, created_at);

CREATE TABLE IF NOT EXISTS support_access_uses (
    id         TEXT PRIMARY KEY,
    grant_id   TEXT NOT NULL REFERENCES support_access_grants(id) ON DELETE CASCADE,
    admin_id   TEXT NULL REFERENCES users(id) ON DELETE SET NULL,
    kind       TEXT NOT NULL CHECK (kind IN ('list', 'search', 'item', 'attachment')),
    object_id  TEXT NOT NULL DEFAULT '',
    hour       TEXT NOT NULL,
    created_at TEXT NOT NULL,
    UNIQUE (grant_id, admin_id, kind, object_id, hour)
);

CREATE INDEX IF NOT EXISTS idx_support_access_uses_grant
    ON support_access_uses(grant_id, created_at);
