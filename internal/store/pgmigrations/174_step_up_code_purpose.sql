-- What an emailed code proves: step_up (identity) or totp_disable (turning
-- two-factor authentication off). Rows from before this column are identity
-- codes, which the default says.
ALTER TABLE step_up_codes ADD COLUMN IF NOT EXISTS purpose TEXT NOT NULL DEFAULT 'step_up';
