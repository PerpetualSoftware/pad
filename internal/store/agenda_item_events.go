package store

import (
	"database/sql"
	"fmt"
	"time"
)

// AgendaItemEvent is a live item with its creation or latest completion instant.
type AgendaItemEvent struct {
	ItemID     string
	ItemRef    string
	ItemTitle  string
	Collection string
	At         time.Time
}

// agendaEventBound rounds a query boundary up to the next stored second.
// Item creations and status transitions store whole seconds; rounding both
// bounds up preserves the half-open interval for fractional RFC 3339 inputs.
func agendaEventBound(at time.Time) string {
	if at.Nanosecond() != 0 {
		at = at.Truncate(time.Second).Add(time.Second)
	}
	return at.UTC().Format(time.RFC3339)
}

// ListCreatedForAgenda reads live, non-system items created in [from, to).
// Scope is applied before the time/id ordering and SQL row limit.
func (s *Store) ListCreatedForAgenda(workspaceID string, scope PendingReminderScope, from, to time.Time, limit int) ([]AgendaItemEvent, error) {
	if scope.CollectionIDs != nil && len(scope.CollectionIDs) == 0 && len(scope.ItemIDs) == 0 {
		return nil, nil
	}
	clause, args := scopeClause("i", scope)
	params := []any{workspaceID, agendaEventBound(from), agendaEventBound(to)}
	params = append(append(params, args...), limit)
	rows, err := s.db.Query(s.q(`SELECT i.id, i.slug, i.item_number, i.title, c.slug, c.prefix, i.created_at AS event_at
  FROM items i JOIN collections c ON c.id = i.collection_id
  WHERE i.workspace_id = ? AND i.created_at >= ? AND i.created_at < ?
   AND i.deleted_at IS NULL AND c.deleted_at IS NULL AND NOT c.is_system`+clause+`
  ORDER BY event_at, i.id LIMIT ?`), params...)
	if err != nil {
		return nil, fmt.Errorf("agenda created items: %w", err)
	}
	return scanAgendaItemEvents(rows)
}

// completedForAgendaFrom is the FROM and WHERE every read of a window's
// completions shares, with its arguments: the list, the newest-first list and
// the count cannot disagree about what a completion is. The clause is empty
// when nothing can match.
func (s *Store) completedForAgendaFrom(workspaceID string, scope PendingReminderScope, from, to time.Time) (string, []any, error) {
	if scope.CollectionIDs != nil && len(scope.CollectionIDs) == 0 && len(scope.ItemIDs) == 0 {
		return "", nil, nil
	}
	// The minimal read: ListCollections also counts items per collection, which
	// would make this call's cost depend on items the caller cannot see.
	all, err := s.ListCollectionsMinimal(workspaceID)
	if err != nil {
		return "", nil, err
	}
	var colls []reportCollection
	for _, c := range all {
		if !c.IsSystem {
			colls = append(colls, reportCollectionFor(c))
		}
	}
	positive, posArgs := s.positiveTerminalExpr(colls)
	if positive == "" {
		return "", nil, nil
	}
	clause, scopeArgs := scopeClause("i", scope)
	args := []any{workspaceID, workspaceID, agendaEventBound(from), agendaEventBound(to)}
	args = append(append(args, posArgs...), scopeArgs...)
	return `
  FROM status_transitions st
  JOIN items i ON i.id = st.item_id
  JOIN collections c ON c.id = i.collection_id
  WHERE st.workspace_id = ? AND i.workspace_id = ? AND st.created_at >= ? AND st.created_at < ?
   AND i.deleted_at IS NULL AND c.deleted_at IS NULL AND NOT c.is_system
   AND ` + positive + clause, args, nil
}

// ListCompletedForAgenda returns one entry per item, at its latest positive
// terminal transition in [from, to). Current item visibility is applied before
// the limit, so a completion cannot disclose an item moved out of scope.
func (s *Store) ListCompletedForAgenda(workspaceID string, scope PendingReminderScope, from, to time.Time, limit int) ([]AgendaItemEvent, error) {
	return s.listCompletedForAgenda(workspaceID, scope, from, to, "event_at, i.id", limit)
}

// ListNewestCompletedForAgenda is ListCompletedForAgenda newest first, so its
// limit keeps the latest completions. Ties are ordered byte-wise by ref, then
// id, the order /me/completed merges workspaces in.
func (s *Store) ListNewestCompletedForAgenda(workspaceID string, scope PendingReminderScope, from, to time.Time, limit int) ([]AgendaItemEvent, error) {
	// scanAgendaItemEvents builds the same ref.
	ref, id := `CASE WHEN i.item_number IS NULL THEN i.slug ELSE c.prefix || '-' || i.item_number END`, "i.id"
	if s.dialect.Driver() == DriverPostgres {
		ref, id = "("+ref+`) COLLATE "C"`, `i.id COLLATE "C"`
	}
	return s.listCompletedForAgenda(workspaceID, scope, from, to, "event_at DESC, "+ref+", "+id, limit)
}

func (s *Store) listCompletedForAgenda(workspaceID string, scope PendingReminderScope, from, to time.Time, order string, limit int) ([]AgendaItemEvent, error) {
	source, args, err := s.completedForAgendaFrom(workspaceID, scope, from, to)
	if err != nil || source == "" {
		return nil, err
	}
	rows, err := s.db.Query(s.q(`SELECT i.id, i.slug, i.item_number, i.title, c.slug, c.prefix, MAX(st.created_at) AS event_at`+source+`
  GROUP BY i.id, i.slug, i.item_number, i.title, c.slug, c.prefix
  ORDER BY `+order+` LIMIT ?`), append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("agenda completed items: %w", err)
	}
	return scanAgendaItemEvents(rows)
}

// CountCompletedForAgenda is how many entries ListCompletedForAgenda returns
// without a limit.
func (s *Store) CountCompletedForAgenda(workspaceID string, scope PendingReminderScope, from, to time.Time) (int, error) {
	source, args, err := s.completedForAgendaFrom(workspaceID, scope, from, to)
	if err != nil || source == "" {
		return 0, err
	}
	var n int
	if err := s.db.QueryRow(s.q(`SELECT COUNT(DISTINCT i.id)`+source), args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("count agenda completed items: %w", err)
	}
	return n, nil
}

func scanAgendaItemEvents(rows *sql.Rows) ([]AgendaItemEvent, error) {
	defer rows.Close()
	var out []AgendaItemEvent
	for rows.Next() {
		var e AgendaItemEvent
		var slug, prefix, at string
		var number *int64
		if err := rows.Scan(&e.ItemID, &slug, &number, &e.ItemTitle, &e.Collection, &prefix, &at); err != nil {
			return nil, err
		}
		e.ItemRef = slug
		if number != nil {
			e.ItemRef = fmt.Sprintf("%s-%d", prefix, *number)
		}
		e.At = parseTime(at)
		out = append(out, e)
	}
	return out, rows.Err()
}
