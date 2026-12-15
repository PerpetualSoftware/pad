-- Per-user acknowledgment records for published legal notices.
CREATE TABLE IF NOT EXISTS user_legal_notices (
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    version TEXT NOT NULL,
    seen_at TEXT NOT NULL,
    PRIMARY KEY (user_id, version)
);
