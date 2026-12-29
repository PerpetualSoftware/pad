package store

import (
	"database/sql"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/PerpetualSoftware/pad/internal/collections"
	"github.com/PerpetualSoftware/pad/internal/models"
)

// The history a workspace bundle carries beside its rows: the item number
// floor (BUG-5411), status transitions (BUG-5412) and former refs (BUG-5413).
//
// Every imported row is checked before its insert and skipped when it is bad.
// A failed statement ends the whole transaction on PostgreSQL, so none may
// reach the database.

// lastItemNumberQ is the highest item number the workspace has given out.
func (s *Store) lastItemNumberQ(q Queryer, workspaceID string) (int, error) {
	var next int
	if err := q.QueryRow(s.q("SELECT "+nextItemNumberSubquery), workspaceID, workspaceID).Scan(&next); err != nil {
		return 0, fmt.Errorf("export last item number: %w", err)
	}
	return next - 1, nil
}

// importItemNumberFloorTx stores a bundle's last item number as the new
// workspace's floor. A value the column cannot hold is ignored.
func (s *Store) importItemNumberFloorTx(tx *sql.Tx, workspaceID string, last int) error {
	if last == 0 {
		return nil
	}
	if last < 0 || last > math.MaxInt32 {
		slog.Warn("workspace import: ignoring an out-of-range last_item_number",
			"workspace_id", workspaceID, "last_item_number", last)
		return nil
	}
	if _, err := tx.Exec(s.q(`UPDATE workspaces SET item_number_floor = ? WHERE id = ?`), last, workspaceID); err != nil {
		return fmt.Errorf("import item number floor: %w", err)
	}
	return nil
}

// exportStatusTransitionsQ reads the status history of the workspace's live
// items, in the order it was written.
func (s *Store) exportStatusTransitionsQ(q Queryer, workspaceID string) ([]models.StatusTransitionExport, error) {
	rows, err := q.Query(s.q(`
		SELECT st.item_id, st.collection_id, st.field_key, st.from_status, st.to_status, st.created_at
		FROM status_transitions st
		JOIN items i ON i.id = st.item_id
		WHERE i.workspace_id = ? AND i.deleted_at IS NULL
		ORDER BY st.seq, st.id`), workspaceID)
	if err != nil {
		return nil, fmt.Errorf("export status transitions: %w", err)
	}
	defer rows.Close()
	var out []models.StatusTransitionExport
	for rows.Next() {
		var t models.StatusTransitionExport
		if err := rows.Scan(&t.ItemID, &t.CollectionID, &t.FieldKey, &t.FromStatus, &t.ToStatus, &t.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan status transition: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// importStatusTransitionsTx inserts the bundle's status history in bundle
// order, which keeps each item's own order. insertedItemMap holds only items
// that were inserted. A transition in a collection the bundle does not carry
// takes its item's new collection.
func (s *Store) importStatusTransitionsTx(tx *sql.Tx, workspaceID string, data *models.WorkspaceExport, collMap, insertedItemMap map[string]string) error {
	if len(data.StatusTransitions) == 0 {
		return nil
	}
	itemColl := make(map[string]string, len(data.Items))
	for _, it := range data.Items {
		itemColl[it.ID] = collMap[it.CollectionID]
	}
	skipped := 0
	for _, t := range data.StatusTransitions {
		itemID, ok := insertedItemMap[t.ItemID]
		createdAt, terr := normalizeImportedInstant(t.CreatedAt)
		if !ok || terr != nil || !storableText(t.FieldKey, t.FromStatus, t.ToStatus) {
			skipped++
			continue
		}
		collID := collMap[t.CollectionID]
		if collID == "" {
			collID = itemColl[t.ItemID]
		}
		fieldKey := t.FieldKey
		if fieldKey == "" {
			fieldKey = "status" // the column default
		}
		if _, err := tx.Exec(s.q(`
			INSERT INTO status_transitions (id, item_id, workspace_id, collection_id, field_key, from_status, to_status, created_at, seq)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, `+nextTransitionSeqSubquery+`)`),
			newID(), itemID, workspaceID, collID, fieldKey, t.FromStatus, t.ToStatus, createdAt); err != nil {
			return fmt.Errorf("import status transition: %w", err)
		}
	}
	if skipped > 0 {
		slog.Warn("workspace import: skipped status transitions with no imported item, no readable stamp or unstorable text",
			"workspace_id", workspaceID, "skipped", skipped, "of", len(data.StatusTransitions))
	}
	return nil
}

// refAliasBackfill is the provenance of a former ref known only from the move
// log, as the item_ref_aliases migration records it.
const refAliasBackfill = "move_log_backfill"

// refAliasProvenances is the CHECK list of item_ref_aliases.provenance.
var refAliasProvenances = map[string]bool{"move": true, "prefix_change": true, refAliasBackfill: true}

// exportRefAliasesQ attaches to each exported item the former prefixes
// itemRefMatchesSQL resolves it by: its recorded aliases, then the current
// prefix of every collection it moved out of. The first row of a prefix wins.
// A deleted gate blocker keeps its own too, for when it is restored.
func (s *Store) exportRefAliasesQ(q Queryer, workspaceID string, items []models.ItemExport, itemIndex map[string]int) error {
	rows, err := q.Query(s.q(`
		SELECT r.item_id, r.prefix, r.provenance, r.created_at, UPPER(c.prefix)
		FROM (
			SELECT a.item_id, UPPER(a.prefix) AS prefix, a.provenance, a.created_at, 0 AS src
			FROM item_ref_aliases a
			JOIN items i ON i.id = a.item_id AND i.item_number = a.item_number
			WHERE a.workspace_id = ? AND i.workspace_id = a.workspace_id
			UNION ALL
			SELECT m.item_id, UPPER(old.prefix), '`+refAliasBackfill+`', m.created_at, 1
			FROM item_collection_moves m
			JOIN items i ON i.id = m.item_id
			JOIN collections old ON old.id = m.from_collection_id
			WHERE m.workspace_id = ? AND i.workspace_id = m.workspace_id
			  AND old.workspace_id = m.workspace_id
		) r
		JOIN items it ON it.id = r.item_id
		JOIN collections c ON c.id = it.collection_id
		ORDER BY r.item_id, r.src, r.created_at, r.prefix`), workspaceID, workspaceID)
	if err != nil {
		return fmt.Errorf("export former refs: %w", err)
	}
	defer rows.Close()
	seen := map[[2]string]bool{}
	for rows.Next() {
		var itemID, current string
		var a models.ItemRefAliasExport
		if err := rows.Scan(&itemID, &a.Prefix, &a.Provenance, &a.CreatedAt, &current); err != nil {
			return fmt.Errorf("scan former ref: %w", err)
		}
		i, ok := itemIndex[itemID]
		key := [2]string{itemID, a.Prefix}
		if !ok || a.Prefix == "" || a.Prefix == current || seen[key] {
			continue
		}
		seen[key] = true
		items[i].RefAliases = append(items[i].RefAliases, a)
	}
	return rows.Err()
}

// importRefAliasesTx records the former refs of the inserted items. The caller
// has kept the bundle's item numbers, which are unique in the workspace, so two
// items never claim one alias. It does not use insertItemRefAliasTx, which
// stamps the current time and fails on a conflict.
func (s *Store) importRefAliasesTx(tx *sql.Tx, workspaceID string, items []models.ItemExport, insertedItemMap map[string]string, currentPrefix func(models.ItemExport) string) error {
	for _, it := range items {
		itemID, ok := insertedItemMap[it.ID]
		if !ok {
			continue
		}
		current := strings.ToUpper(currentPrefix(it))
		for _, a := range it.RefAliases {
			prefix := strings.ToUpper(a.Prefix)
			if prefix == current {
				continue
			}
			if !collections.IsValidPrefix(prefix) || !refAliasProvenances[a.Provenance] {
				slog.Warn("workspace import: skipping a malformed former ref",
					"workspace_id", workspaceID, "item_id", itemID)
				continue
			}
			createdAt, err := normalizeImportedInstant(a.CreatedAt)
			if err != nil {
				createdAt = now()
			}
			if _, err := tx.Exec(s.q(`INSERT INTO item_ref_aliases
				(workspace_id, prefix, item_number, item_id, provenance, created_at)
				VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`),
				workspaceID, prefix, it.ItemNumber, itemID, a.Provenance, createdAt); err != nil {
				return fmt.Errorf("import former ref: %w", err)
			}
		}
	}
	return nil
}

// storableText reports whether both databases accept every value in a text
// column: valid UTF-8 with no NUL.
func storableText(vals ...string) bool {
	for _, v := range vals {
		if !utf8.ValidString(v) {
			return false
		}
	}
	return !hasNUL(vals...)
}
