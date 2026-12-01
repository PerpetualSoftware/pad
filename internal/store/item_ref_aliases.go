package store

import (
	"database/sql"
	"fmt"
	"strings"
)

// insertItemRefAliasTx reserves a departed ref without ever changing its owner.
// Call after the item has moved, under the workspace lock, so a current ref is
// a no-op. Prefix changes reserve their departing refs in bulk before updating.
func (s *Store) insertItemRefAliasTx(tx *sql.Tx, workspaceID, prefix string, number int, itemID, provenance string) error {
	prefix = strings.ToUpper(prefix)
	var current bool
	if err := tx.QueryRow(s.q(`SELECT EXISTS (
		SELECT 1 FROM items i JOIN collections c ON c.id = i.collection_id
		WHERE i.workspace_id = ? AND i.id = ? AND i.item_number = ? AND UPPER(c.prefix) = ?
	)`), workspaceID, itemID, number, prefix).Scan(&current); err != nil {
		return fmt.Errorf("check current item ref: %w", err)
	}
	if current {
		return nil
	}
	result, err := tx.Exec(s.q(`INSERT INTO item_ref_aliases
		(workspace_id, prefix, item_number, item_id, provenance, created_at)
		VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`), workspaceID, prefix, number, itemID, provenance, now())
	if err != nil {
		return fmt.Errorf("insert item ref alias: %w", err)
	}
	inserted, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("count inserted item ref aliases: %w", err)
	}
	if inserted != 0 {
		return nil
	}
	var owner string
	if err := tx.QueryRow(s.q(`SELECT item_id FROM item_ref_aliases WHERE workspace_id = ? AND prefix = ? AND item_number = ?`), workspaceID, prefix, number).Scan(&owner); err != nil {
		return fmt.Errorf("read item ref alias owner: %w", err)
	}
	if owner != itemID {
		return fmt.Errorf("item ref alias %s-%d is reserved by another item", prefix, number)
	}
	return nil
}
