-- Migration 154 (Postgres): unclaimed accounts (TASK-4930).
-- An agent can sign up without a person. The account it gets is unclaimed
-- until unclaimed_until, and its signup row holds the claim secrets as
-- SHA-256 hashes only. signup_net is the /24 (IPv4) or /48 (IPv6) the signup
-- came from, never the full address; user_agent is capped by the server.
ALTER TABLE users ADD COLUMN IF NOT EXISTS unclaimed_until TEXT NULL;
CREATE INDEX IF NOT EXISTS idx_users_unclaimed_until ON users(unclaimed_until) WHERE unclaimed_until IS NOT NULL;

CREATE TABLE IF NOT EXISTS agent_signups (
    user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    agent_name TEXT NOT NULL,
    template TEXT NOT NULL,
    claim_token_hash TEXT NOT NULL UNIQUE,
    claim_code_hash TEXT NOT NULL UNIQUE,
    signup_net TEXT NOT NULL,
    user_agent TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    expires_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_agent_signups_net_created ON agent_signups(signup_net, created_at);
CREATE INDEX IF NOT EXISTS idx_agent_signups_created ON agent_signups(created_at);
