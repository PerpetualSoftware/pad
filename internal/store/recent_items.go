package store

import (
	"context"
	"fmt"
	"sort"
	"time"
)

// Per-user recently viewed items (TASK-5110). Every statement here is keyed by
// the user the caller names, and none of them decides what that user may read:
// the server filters both what it records and what it lists by the reader's
// current access. Titles, refs, slugs and fields are joined at read time, never stored.

// RecentItemsCap is how many of a user's newest views are kept. Rows the user
// cannot see right now count toward it and age out like the others.
const RecentItemsCap = 50

// ItemPlace is where an item lives: what an access check needs to know.
type ItemPlace struct {
	ItemID       string
	WorkspaceID  string
	CollectionID string
}

// RecentItemView is one view to record.
type RecentItemView struct {
	ItemID   string
	ViewedAt time.Time
}

// RecentItem is one row of a user's recently viewed list.
type RecentItem struct {
	ItemPlace
	Ref            string
	Title          string
	CollectionSlug string
	CollectionName string
	Icon           string
	Fields         string // the item's fields, as stored JSON
	ViewedAt       time.Time
}

// LiveItemPlaces returns the place of every id that is a live item in a live
// collection. Unknown and archived ids are left out alike.
func (s *Store) LiveItemPlaces(ctx context.Context, ids []string) ([]ItemPlace, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := s.QContext(ctx).Query(s.q(`
		SELECT i.id, i.workspace_id, i.collection_id
		FROM items i JOIN collections c ON c.id = i.collection_id
		WHERE i.deleted_at IS NULL AND c.deleted_at IS NULL AND i.id IN (`+placeholders(len(ids))+`)`), args...)
	if err != nil {
		return nil, fmt.Errorf("live item places: %w", err)
	}
	defer rows.Close()
	var out []ItemPlace
	for rows.Next() {
		var p ItemPlace
		if err := rows.Scan(&p.ItemID, &p.WorkspaceID, &p.CollectionID); err != nil {
			return nil, fmt.Errorf("live item places: scan: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// RecordRecentItems records userID's views and keeps the newest
// RecentItemsCap. An item's stored time never moves back, and an item that no
// longer exists is skipped. The error wraps sql.ErrNoRows when the user is gone.
func (s *Store) RecordRecentItems(userID string, views []RecentItemView) error {
	if len(views) == 0 {
		return nil
	}
	// Items are locked in id order, the same in every batch and on every retry.
	ordered := append([]RecentItemView(nil), views...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].ItemID < ordered[j].ItemID })
	attempt := 0
	// One transaction, with no effect outside it before the commit.
	return s.retryOnDeadlock("record_recent_items", func() error {
		return s.recordRecentItemsOnce(userID, ordered, &attempt)
	})
}

func (s *Store) recordRecentItemsOnce(userID string, views []RecentItemView, attempt *int) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("record recent items: begin: %w", err)
	}
	defer tx.Rollback()
	// Held to the commit: two batches of one user would otherwise each trim a
	// list that does not show the rows of the other, and leave more than the cap.
	if err := s.lockUserRowTx(tx, userID); err != nil {
		return fmt.Errorf("record recent items: lock user: %w", err)
	}

	// The row comes from a SELECT of the item, so an item purged since the
	// caller looked inserts nothing instead of failing its foreign key, which
	// would cost the whole batch. On Postgres the SELECT takes the lock the
	// foreign key check takes, so a purge in flight is waited for and then seen.
	lock := ""
	if s.dialect.Driver() == DriverPostgres {
		lock = ` FOR KEY SHARE`
	}
	upsert := s.q(`
		INSERT INTO user_recent_items (user_id, item_id, viewed_at)
		SELECT ?, i.id, ? FROM items i WHERE i.id = ?` + lock + `
		ON CONFLICT (user_id, item_id) DO UPDATE SET viewed_at = excluded.viewed_at
		WHERE excluded.viewed_at > user_recent_items.viewed_at`)
	for _, v := range views {
		if _, err := tx.Exec(upsert, userID, decisionTime(v.ViewedAt), v.ItemID); err != nil {
			return fmt.Errorf("record recent items: %w", err)
		}
	}
	if _, err := tx.Exec(s.q(`
		DELETE FROM user_recent_items WHERE user_id = ? AND item_id NOT IN (
			SELECT item_id FROM user_recent_items WHERE user_id = ?
			ORDER BY viewed_at DESC, item_id ASC LIMIT ?)`), userID, userID, RecentItemsCap); err != nil {
		return fmt.Errorf("record recent items: trim: %w", err)
	}
	if err := s.injectedDeadlock("record_recent_items", attempt); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("record recent items: commit: %w", err)
	}
	return nil
}

// ListRecentItems returns userID's recently viewed items, newest first, in
// live collections and not archived. Access is the caller's to check.
func (s *Store) ListRecentItems(ctx context.Context, userID string) ([]RecentItem, error) {
	rows, err := s.QContext(ctx).Query(s.q(`
		SELECT i.id, i.workspace_id, i.collection_id, COALESCE(i.item_number, 0), i.title, i.fields,
		       c.prefix, c.slug, c.name, c.icon, r.viewed_at
		FROM user_recent_items r
		JOIN items i ON i.id = r.item_id AND i.deleted_at IS NULL
		JOIN collections c ON c.id = i.collection_id AND c.deleted_at IS NULL
		WHERE r.user_id = ?
		ORDER BY r.viewed_at DESC, r.item_id ASC`), userID)
	if err != nil {
		return nil, fmt.Errorf("list recent items: %w", err)
	}
	defer rows.Close()
	var out []RecentItem
	for rows.Next() {
		var it RecentItem
		var number int
		var prefix, viewedAt string
		if err := rows.Scan(&it.ItemID, &it.WorkspaceID, &it.CollectionID, &number, &it.Title, &it.Fields,
			&prefix, &it.CollectionSlug, &it.CollectionName, &it.Icon, &viewedAt); err != nil {
			return nil, fmt.Errorf("list recent items: scan: %w", err)
		}
		if prefix != "" && number != 0 {
			it.Ref = fmt.Sprintf("%s-%d", prefix, number)
		}
		if it.ViewedAt, err = time.Parse(decisionTimeFormat, viewedAt); err != nil {
			return nil, fmt.Errorf("list recent items: parse viewed_at: %w", err)
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// ClearRecentItems forgets everything userID has viewed.
func (s *Store) ClearRecentItems(userID string) error {
	if _, err := s.db.Exec(s.q(`DELETE FROM user_recent_items WHERE user_id = ?`), userID); err != nil {
		return fmt.Errorf("clear recent items: %w", err)
	}
	return nil
}
