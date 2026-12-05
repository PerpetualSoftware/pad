CREATE INDEX IF NOT EXISTS idx_attach_tombstones ON attachments(workspace_id, deleted_at) WHERE deleted_at IS NOT NULL AND parent_id IS NULL;
