-- Live items with a date, for the agenda window read (TASK-5319).
CREATE INDEX IF NOT EXISTS idx_items_dated ON items(workspace_id)
WHERE deleted_at IS NULL AND (fields->>'due_date' IS NOT NULL OR fields->>'end_date' IS NOT NULL);
