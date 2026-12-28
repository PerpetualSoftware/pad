-- The item a recorded patch belongs to (BUG-5510), set before the patch is sent,
-- so redaction finds the record while the patch has no item_patches row yet.
ALTER TABLE idempotency_keys ADD COLUMN IF NOT EXISTS item_id TEXT;
