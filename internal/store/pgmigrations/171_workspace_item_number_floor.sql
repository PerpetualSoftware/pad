-- The last item number an imported workspace had given out at its source
-- (BUG-5411). Archived items are not in a bundle, so the items table alone
-- cannot say which numbers are taken.
ALTER TABLE workspaces ADD COLUMN IF NOT EXISTS item_number_floor INTEGER NOT NULL DEFAULT 0;
