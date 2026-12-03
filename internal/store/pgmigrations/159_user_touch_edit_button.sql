-- Migration 159 (Postgres): per-user touch-device Edit button preference (TASK-4988).
-- touch_edit_button is a display preference: 0 = off (the default), 1 = on.
-- When on, the item body is read-only on a coarse-pointer device until the
-- user taps Edit. NOT NULL, so no NULL ever means never set.
ALTER TABLE users ADD COLUMN touch_edit_button INTEGER NOT NULL DEFAULT 0;
