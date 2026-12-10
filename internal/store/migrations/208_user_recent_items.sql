-- Per-user recently viewed items (TASK-5110).
-- One row per user and item, holding the latest view. The writer keeps the
-- newest 50 rows of each user, so there is no sweep and no index on viewed_at.
-- Titles, refs and slugs are joined when the list is read and never stored
-- here, so nothing readable outlives the reader losing access to the item.
-- viewed_at is server computed UTC text in one fixed width, so it orders as text.
CREATE TABLE IF NOT EXISTS user_recent_items (
    user_id   TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    item_id   TEXT NOT NULL REFERENCES items(id) ON DELETE CASCADE,
    viewed_at TEXT NOT NULL,
    PRIMARY KEY (user_id, item_id)
);

CREATE INDEX IF NOT EXISTS idx_user_recent_items_item ON user_recent_items(item_id);
