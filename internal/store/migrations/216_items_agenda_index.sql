-- The agenda reads each live item's status and dates (TASK-5319). They sit after
-- the item body in the row, so the read walked every body page by page. This
-- index answers from its own pages; the expressions must stay the ones
-- JSONExtractText writes.
CREATE INDEX IF NOT EXISTS idx_items_agenda ON items(
    workspace_id, collection_id,
    json_extract(fields, '$.status'), json_extract(fields, '$.due_date'), json_extract(fields, '$.end_date')
) WHERE deleted_at IS NULL;
