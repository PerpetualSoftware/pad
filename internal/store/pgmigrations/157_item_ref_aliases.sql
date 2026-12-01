-- Durable ref reservations survive item deletion and never change owner.
CREATE TABLE IF NOT EXISTS item_ref_aliases (
    workspace_id TEXT NOT NULL,
    prefix TEXT NOT NULL,
    item_number INTEGER NOT NULL,
    item_id TEXT NOT NULL,
    provenance TEXT NOT NULL CHECK (provenance IN ('move', 'prefix_change', 'move_log_backfill')),
    created_at TEXT NOT NULL,
    PRIMARY KEY (workspace_id, prefix, item_number)
);
CREATE INDEX IF NOT EXISTS idx_item_ref_aliases_item ON item_ref_aliases(item_id);

-- Freeze only evidence already accepted by the move-history resolver.
-- Deleted collections and items remain evidence. Current refs need no alias.
INSERT INTO item_ref_aliases (workspace_id, prefix, item_number, item_id, provenance, created_at)
SELECT DISTINCT m.workspace_id, UPPER(old.prefix), i.item_number, i.id, 'move_log_backfill', to_char(now() AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')
FROM item_collection_moves m
JOIN collections old ON old.id = m.from_collection_id
JOIN items i ON i.id = m.item_id
JOIN collections current_collection ON current_collection.id = i.collection_id
WHERE old.workspace_id = m.workspace_id AND i.workspace_id = m.workspace_id
  AND current_collection.workspace_id = m.workspace_id
  AND i.item_number IS NOT NULL
  AND UPPER(old.prefix) <> UPPER(current_collection.prefix)
ON CONFLICT DO NOTHING;
