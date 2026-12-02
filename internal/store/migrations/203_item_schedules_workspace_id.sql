-- A full workspace index on item_schedules (TASK-4192).
--
-- The agenda and calendar scans read WHERE workspace_id = ? ORDER BY id LIMIT ?.
-- The only workspace index was partial (next_at IS NOT NULL) and ended
-- schedules have no next_at, so the scan walked the primary key across every
-- workspace. Leading on (workspace_id, id) bounds it to the workspace and
-- serves the order.
CREATE INDEX IF NOT EXISTS idx_item_schedules_ws_id ON item_schedules(workspace_id, id);
