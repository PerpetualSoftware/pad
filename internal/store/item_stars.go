package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// StarItem stars an item for a user. Idempotent — re-starring is a no-op.
func (s *Store) StarItem(userID, itemID string) error {
	ts := now()
	_, err := s.db.Exec(s.q(`
		INSERT INTO item_stars (user_id, item_id, created_at)
		VALUES (?, ?, ?)
		ON CONFLICT (user_id, item_id) DO NOTHING
	`), userID, itemID, ts)
	if err != nil {
		return fmt.Errorf("star item: %w", err)
	}
	return nil
}

// UnstarItem removes a star from an item for a user. Returns sql.ErrNoRows if not starred.
func (s *Store) UnstarItem(userID, itemID string) error {
	result, err := s.db.Exec(
		s.q("DELETE FROM item_stars WHERE user_id = ? AND item_id = ?"),
		userID, itemID,
	)
	if err != nil {
		return fmt.Errorf("unstar item: %w", err)
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// IsItemStarred checks whether a specific item is starred by a user.
func (s *Store) IsItemStarred(userID, itemID string) (bool, error) {
	var count int
	err := s.db.QueryRow(
		s.q("SELECT COUNT(*) FROM item_stars WHERE user_id = ? AND item_id = ?"),
		userID, itemID,
	).Scan(&count)
	if err != nil {
		return false, fmt.Errorf("check item starred: %w", err)
	}
	return count > 0, nil
}

// AreItemsStarred returns a set of item IDs that are starred by the given user.
// Pass the item IDs you want to check; the returned map contains only the starred ones.
func (s *Store) AreItemsStarred(userID string, itemIDs []string) (map[string]bool, error) {
	result := make(map[string]bool)
	if len(itemIDs) == 0 {
		return result, nil
	}

	// Build placeholders for IN clause
	placeholders := make([]string, len(itemIDs))
	args := make([]any, 0, len(itemIDs)+1)
	args = append(args, userID)
	for i, id := range itemIDs {
		placeholders[i] = "?"
		args = append(args, id)
	}

	query := fmt.Sprintf(
		"SELECT item_id FROM item_stars WHERE user_id = ? AND item_id IN (%s)",
		strings.Join(placeholders, ", "),
	)

	rows, err := s.db.Query(s.q(query), args...)
	if err != nil {
		return nil, fmt.Errorf("check items starred: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var itemID string
		if err := rows.Scan(&itemID); err != nil {
			return nil, err
		}
		result[itemID] = true
	}
	return result, rows.Err()
}

// ListStarredItems returns all items starred by a user in a workspace, enriched with
// collection and assignment info. Only non-deleted items are returned.
// If includeTerminal is false, items in terminal statuses are excluded.
func (s *Store) ListStarredItems(userID, workspaceID string, includeTerminal bool) ([]models.Item, error) {
	return s.listStarredItems(userID, workspaceID, includeTerminal, true)
}

// ListStarredItemsWithoutBodies is ListStarredItems with every body (and its
// content_state) left empty (BUG-3790): the starred door windows the list after
// filtering it, and loads bodies only for the page it returns (ItemBodies).
func (s *Store) ListStarredItemsWithoutBodies(userID, workspaceID string, includeTerminal bool) ([]models.Item, error) {
	return s.listStarredItems(userID, workspaceID, includeTerminal, false)
}

func (s *Store) listStarredItems(userID, workspaceID string, includeTerminal, withBodies bool) ([]models.Item, error) {
	// No content_state beside an empty body: it would describe content this
	// query does not return (BUG-3000).
	bodyCols := "'', ''"
	if withBodies {
		bodyCols = "i.content, " + contentStateSQL
	}
	query := `
		SELECT i.id, i.workspace_id, i.collection_id, i.title, i.slug, ` + bodyCols + `, i.fields, i.tags,
		       i.pinned, i.sort_order, i.parent_id, i.assigned_user_id, i.agent_role_id, i.role_sort_order,
		       i.created_by, i.last_modified_by, i.source,
		       i.item_number, i.seq, i.created_at, i.updated_at,
		       c.slug, c.name, c.icon, c.prefix,
		       COALESCE(au.name, ''), COALESCE(au.email, ''),
		       COALESCE(ar.name, ''), COALESCE(ar.slug, ''), COALESCE(ar.icon, ''), i.deleted_at
		FROM item_stars s
		JOIN items i ON i.id = s.item_id
		JOIN collections c ON c.id = i.collection_id
		LEFT JOIN users au ON au.id = i.assigned_user_id
		LEFT JOIN agent_roles ar ON ar.id = i.agent_role_id
		WHERE s.user_id = ?
		  AND i.workspace_id = ?
		  AND i.deleted_at IS NULL
		ORDER BY s.created_at DESC, i.id ASC
	`

	rows, err := s.db.Query(s.q(query), userID, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("list starred items: %w", err)
	}
	defer rows.Close()

	items, err := scanItems(rows)
	if err != nil {
		return nil, err
	}

	if !includeTerminal {
		// Build a (schema + settings) context per collection so terminal
		// checks honor each collection's configured done field.
		ctxMap, err := s.buildCollectionDoneContextMap(workspaceID)
		if err != nil {
			return nil, fmt.Errorf("list starred items: build done-context map: %w", err)
		}

		filtered := make([]models.Item, 0, len(items))
		for _, item := range items {
			if !isTerminalWithContext(item.Fields, item.CollectionID, ctxMap) {
				filtered = append(filtered, item)
			}
		}
		items = filtered
	}

	return items, nil
}

// StarredItemPlace is one starred item without its body: where it lives, its
// labels and when it was starred.
type StarredItemPlace struct {
	ItemPlace
	Ref       string
	Title     string
	StarredAt time.Time
}

// ListStarredForExport returns every item userID has starred, in all
// workspaces, newest star first. Closed items are included; archived items and
// items in an archived collection are not. Access is the caller's to check.
func (s *Store) ListStarredForExport(ctx context.Context, userID string) ([]StarredItemPlace, error) {
	rows, err := s.QContext(ctx).Query(s.q(`
		SELECT i.id, i.workspace_id, i.collection_id, COALESCE(i.item_number, 0), i.title, c.prefix, st.created_at
		FROM item_stars st
		JOIN items i ON i.id = st.item_id AND i.deleted_at IS NULL
		JOIN collections c ON c.id = i.collection_id AND c.deleted_at IS NULL
		WHERE st.user_id = ?
		ORDER BY st.created_at DESC, st.item_id ASC`), userID)
	if err != nil {
		return nil, fmt.Errorf("list starred for export: %w", err)
	}
	defer rows.Close()
	var out []StarredItemPlace
	for rows.Next() {
		var it StarredItemPlace
		var number int
		var prefix, starredAt string
		if err := rows.Scan(&it.ItemID, &it.WorkspaceID, &it.CollectionID, &number, &it.Title, &prefix, &starredAt); err != nil {
			return nil, fmt.Errorf("list starred for export: scan: %w", err)
		}
		if prefix != "" && number != 0 {
			it.Ref = fmt.Sprintf("%s-%d", prefix, number)
		}
		if it.StarredAt, err = time.Parse(time.RFC3339, starredAt); err != nil {
			return nil, fmt.Errorf("list starred for export: parse created_at: %w", err)
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// CountStarredItems returns the number of starred items for a user in a workspace.
func (s *Store) CountStarredItems(userID, workspaceID string) (int, error) {
	var count int
	err := s.db.QueryRow(s.q(`
		SELECT COUNT(*)
		FROM item_stars s
		JOIN items i ON i.id = s.item_id
		WHERE s.user_id = ? AND i.workspace_id = ? AND i.deleted_at IS NULL
	`), userID, workspaceID).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count starred items: %w", err)
	}
	return count, nil
}

// collectionDoneContext pairs a collection's parsed schema with its
// parsed settings so terminal-state checks can honor the configured
// done field (board_group_by) — not just the hardcoded `status` column.
type collectionDoneContext struct {
	schema   models.CollectionSchema
	settings models.CollectionSettings
}

// buildCollectionDoneContextMap loads schema + settings for every
// collection in a workspace. Used to evaluate "is terminal?" for a
// batch of items from potentially different collections.
func (s *Store) buildCollectionDoneContextMap(workspaceID string) (map[string]collectionDoneContext, error) {
	rows, err := s.db.Query(
		s.q("SELECT id, schema, settings FROM collections WHERE workspace_id = ?"),
		workspaceID,
	)
	if err != nil {
		return nil, fmt.Errorf("load collection done-context: %w", err)
	}
	defer rows.Close()

	m := make(map[string]collectionDoneContext)
	for rows.Next() {
		var id, rawSchema, rawSettings string
		if err := rows.Scan(&id, &rawSchema, &rawSettings); err != nil {
			return nil, err
		}
		var ctx collectionDoneContext
		if err := models.UnmarshalItemFieldSchema([]byte(rawSchema), &ctx.schema); err != nil {
			// Don't drop the entry entirely — we still want an empty
			// context so the membership test falls back to defaults
			// rather than silently treating the item as non-terminal.
			ctx.schema = models.CollectionSchema{}
		}
		if rawSettings != "" {
			_ = json.Unmarshal([]byte(rawSettings), &ctx.settings)
		}
		m[id] = ctx
	}
	return m, rows.Err()
}

// isTerminalWithContext reports whether an item is in a terminal state
// given its collection's done-context. When the collection isn't in the
// map (e.g. deleted collection), falls back to default-terminal checks
// against the item's `status` field.
func isTerminalWithContext(
	fields string,
	collectionID string,
	ctxMap map[string]collectionDoneContext,
) bool {
	if fields == "" || fields == "{}" {
		return false
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(fields), &m); err != nil {
		return false
	}
	if ctx, ok := ctxMap[collectionID]; ok {
		return models.IsTerminalItem(m, ctx.schema, ctx.settings)
	}
	// No collection context available → check the status field against
	// the global default list. Matches the legacy fallback behavior.
	status, _ := m["status"].(string)
	return models.IsTerminalStatusDefault(status)
}

// DeleteStarsForItem removes all stars for a given item (used when deleting an item).
func (s *Store) DeleteStarsForItem(itemID string) error {
	_, err := s.db.Exec(s.q("DELETE FROM item_stars WHERE item_id = ?"), itemID)
	if err != nil {
		return fmt.Errorf("delete stars for item: %w", err)
	}
	return nil
}

// ItemBody is one item's body and its content_state.
type ItemBody struct {
	Content      string
	ContentState string
}

// ItemBodies loads the body and content_state of the given items, keyed by id
// (BUG-3790: a door that windows a body-less list fills in only its page).
func (s *Store) ItemBodies(ids []string) (map[string]ItemBody, error) {
	out := make(map[string]ItemBody, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := s.db.Query(s.q(`SELECT i.id, i.content, `+contentStateSQL+` FROM items i WHERE i.id IN (`+placeholders(len(ids))+`)`), args...)
	if err != nil {
		return nil, fmt.Errorf("item bodies: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var b ItemBody
		if err := rows.Scan(&id, &b.Content, &b.ContentState); err != nil {
			return nil, fmt.Errorf("item bodies: %w", err)
		}
		out[id] = b
	}
	return out, rows.Err()
}
