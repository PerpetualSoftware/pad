-- Track redeemed single-use native-app sign-in codes.
-- The pad-cloud sidecar has no storage, so pad records each code id once
-- and reports whether a redemption call is the first.
CREATE TABLE IF NOT EXISTS app_code_redemptions (
    code_id     TEXT PRIMARY KEY,
    expires_at  TEXT NOT NULL,
    redeemed_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_app_code_redemptions_expires_at
    ON app_code_redemptions(expires_at);
