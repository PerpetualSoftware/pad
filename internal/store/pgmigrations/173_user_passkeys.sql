-- Passkeys: a second factor an account may use in place of an authenticator
-- code. They exist only while TOTP is on.
CREATE TABLE IF NOT EXISTS user_passkeys (
    id TEXT PRIMARY KEY,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    -- The site name the passkey belongs to. It works on no other.
    rp_id TEXT NOT NULL,
    credential_id TEXT NOT NULL UNIQUE,
    public_key TEXT NOT NULL,
    sign_count BIGINT NOT NULL DEFAULT 0,
    backup_eligible INTEGER NOT NULL DEFAULT 0,
    backed_up INTEGER NOT NULL DEFAULT 0,
    transports TEXT NOT NULL DEFAULT '[]',
    name TEXT NOT NULL,
    created_at TEXT NOT NULL,
    last_used_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_user_passkeys_user ON user_passkeys(user_id, created_at);

-- One row per open passkey prompt, deleted by the read that uses it.
-- challenge_hash and bind_hash are SHA-256 hex. bind_hash covers the sign-in
-- token or the session id the prompt was opened under.
CREATE TABLE IF NOT EXISTS passkey_challenges (
    challenge_hash TEXT PRIMARY KEY,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    purpose TEXT NOT NULL CHECK (purpose IN ('register','login','step_up','totp_disable')),
    bind_hash TEXT NOT NULL,
    session_data TEXT NOT NULL,
    credential_epoch BIGINT NOT NULL,
    expires_at TEXT NOT NULL,
    created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_passkey_challenges_user ON passkey_challenges(user_id);
CREATE INDEX IF NOT EXISTS idx_passkey_challenges_expires ON passkey_challenges(expires_at);

-- When the account answered "do not ask again" to the offer of a passkey.
ALTER TABLE users ADD COLUMN IF NOT EXISTS passkey_offer_off_at TEXT;
