-- Reindex an item for search only when an indexed column is written
-- (TASK-5414). The trigger from 095 fired on every items UPDATE, so changing
-- only the sort order tokenized the title, body and tags of every moved item
-- again. The body is 095's, verbatim: the index is unchanged, so no rebuild.
--
-- SQLite only: the Postgres trigger is already limited to these columns.

DROP TRIGGER IF EXISTS items_fts_update;

CREATE TRIGGER items_fts_update AFTER UPDATE OF title, content, tags ON items BEGIN
  INSERT INTO items_fts(items_fts, rowid, title, content, tags) VALUES('delete', OLD.rowid, OLD.title, OLD.content, OLD.tags);
  INSERT INTO items_fts(rowid, title, content, tags) VALUES (NEW.rowid, NEW.title, NEW.content, NEW.tags);
END;
