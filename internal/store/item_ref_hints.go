package store

import "fmt"

// ItemRefCandidate identifies a live item in another workspace that the caller
// belongs to whose current PREFIX-NUMBER reference matches a lookup.
type ItemRefCandidate struct {
	WorkspaceID   string
	WorkspaceSlug string
	ItemID        string
}

// FindMemberItemRefCandidates returns up to limit live items in workspaces
// other than excludeWorkspaceID where userID holds a workspace_members row and
// the current item ref matches prefix (case-insensitively) and number.
// Soft-deleted items, archived collections, and soft-deleted workspaces are
// excluded in SQL. Results are ordered by workspace slug ascending.
func (s *Store) FindMemberItemRefCandidates(userID, excludeWorkspaceID, prefix string, number, limit int) ([]ItemRefCandidate, error) {
	if userID == "" || prefix == "" || number <= 0 || limit <= 0 {
		return nil, nil
	}
	rows, err := s.db.Query(s.q(`
		SELECT w.id, w.slug, i.id
		FROM items i
		JOIN collections c ON c.id = i.collection_id
		JOIN workspaces w ON w.id = i.workspace_id
		JOIN workspace_members wm ON wm.workspace_id = w.id AND wm.user_id = ?
		WHERE i.workspace_id <> ?
		  AND LOWER(c.prefix) = LOWER(?)
		  AND i.item_number = ?
		  AND i.deleted_at IS NULL
		  AND c.deleted_at IS NULL
		  AND w.deleted_at IS NULL
		ORDER BY w.slug ASC
		LIMIT ?
	`), userID, excludeWorkspaceID, prefix, number, limit)
	if err != nil {
		return nil, fmt.Errorf("find member item ref candidates: %w", err)
	}
	defer rows.Close()

	var out []ItemRefCandidate
	for rows.Next() {
		var c ItemRefCandidate
		if err := rows.Scan(&c.WorkspaceID, &c.WorkspaceSlug, &c.ItemID); err != nil {
			return nil, fmt.Errorf("scan member item ref candidate: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
