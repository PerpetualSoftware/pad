-- Device sign-in user codes are stored only as SHA-256 hashes.
ALTER TABLE cli_auth_sessions ADD COLUMN user_code_hash TEXT NULL;
CREATE UNIQUE INDEX idx_cli_auth_user_code_hash ON cli_auth_sessions(user_code_hash) WHERE user_code_hash IS NOT NULL;
