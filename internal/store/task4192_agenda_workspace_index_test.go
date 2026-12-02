package store

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TASK-4192: the agenda statement reads item_schedules for one workspace in id
// order. Without an index leading on workspace_id, Postgres walked the primary
// key across every workspace, and at 20000 schedules its cost crossed the JIT
// thresholds (about 2.9s of compilation per read for 22ms of execution). These
// pin that the shipped statement reads item_schedules through
// idx_item_schedules_ws_id in both dialects.

const agendaWorkspaceIndex = "idx_item_schedules_ws_id"

func TestTASK4192AgendaReadsSchedulesByWorkspaceIndex(t *testing.T) {
	f := newSchedFixture(t)
	s := f.s
	wsID := f.ws.ID
	if s.dialect.Driver() == DriverPostgres {
		wsID = seedAgendaWorkspaces(t, f, 40, 50)
	}
	from, to := rt("2026-11-10T00:00:00Z"), rt("2026-11-17T00:00:00Z")
	query, args, _, _ := s.agendaSchedulesQuery(wsID, PendingReminderScope{}, nil, from, to, 1000, true)

	var plan string
	if s.dialect.Driver() == DriverPostgres {
		if err := s.db.QueryRow("EXPLAIN (FORMAT JSON) "+query, args...).Scan(&plan); err != nil {
			t.Fatalf("explain: %v", err)
		}
	} else {
		rows, err := s.db.Query("EXPLAIN QUERY PLAN "+query, args...)
		if err != nil {
			t.Fatalf("explain: %v", err)
		}
		defer rows.Close()
		var lines []string
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				t.Fatal(err)
			}
			lines = append(lines, detail)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		plan = strings.Join(lines, "\n")
	}
	if !strings.Contains(plan, agendaWorkspaceIndex) {
		t.Fatalf("agenda statement does not read item_schedules through %s:\n%s", agendaWorkspaceIndex, plan)
	}
}

// seedAgendaWorkspaces copies the fixture's workspace, collection and item
// nWS times with perItem schedules each (half ended), analyzes, and returns
// one of the copies. Postgres only.
func seedAgendaWorkspaces(t *testing.T, f *schedFixture, nWS, perWS int) string {
	t.Helper()
	s := f.s
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.db.Exec(q, args...); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	copyRows := func(table, from, srcID string, override map[string]string) {
		t.Helper()
		rows, err := s.db.Query(`SELECT column_name FROM information_schema.columns
			WHERE table_schema = current_schema() AND table_name = $1 AND is_generated = 'NEVER' ORDER BY ordinal_position`, table)
		if err != nil {
			t.Fatal(err)
		}
		var cols, exprs []string
		for rows.Next() {
			var c string
			if err := rows.Scan(&c); err != nil {
				t.Fatal(err)
			}
			cols = append(cols, c)
			if e, ok := override[c]; ok {
				exprs = append(exprs, e)
			} else {
				exprs = append(exprs, "src."+c)
			}
		}
		rows.Close()
		exec(fmt.Sprintf("INSERT INTO %s (%s) SELECT %s FROM %s src, %s WHERE src.id = $1",
			table, strings.Join(cols, ","), strings.Join(exprs, ","), table, from), srcID)
	}
	n, k := strconv.Itoa(nWS), strconv.Itoa(perWS)
	copyRows("workspaces", "generate_series(1,"+n+") g", f.ws.ID, map[string]string{
		"id": "'ws-' || g", "slug": "src.slug || '-' || g", "name": "src.name || ' ' || g",
	})
	copyRows("collections", "generate_series(1,"+n+") g", f.item.CollectionID, map[string]string{
		"id": "'col-' || g", "workspace_id": "'ws-' || g",
	})
	copyRows("items", "generate_series(1,"+n+") w, generate_series(1,"+k+") k", f.item.ID, map[string]string{
		"id": "'it-' || w || '-' || k", "workspace_id": "'ws-' || w", "collection_id": "'col-' || w",
		"slug": "src.slug || '-' || k", "item_number": "k",
	})
	now := time.Now().UTC().Format(time.RFC3339)
	exec(`INSERT INTO item_schedules (id,workspace_id,item_id,kind,dtstart,tz,rrule,next_at,next_wall,ended_at,created_at,updated_at)
		SELECT 'sc-' || w || '-' || k, 'ws-' || w, 'it-' || w || '-' || k, 'check', '2026-05-01T09:00:00', 'UTC', 'FREQ=DAILY',
			CASE WHEN k % 2 = 1 THEN '2026-12-03T09:00:00Z' END, CASE WHEN k % 2 = 1 THEN '2026-12-03T09:00:00' END,
			CASE WHEN k % 2 = 0 THEN '2026-01-15T00:00:00Z' END, $3, $3
		FROM generate_series(1,$1::int) w, generate_series(1,$2::int) k`, nWS, perWS, now)
	exec(`ANALYZE`)
	return "ws-" + strconv.Itoa(nWS/2)
}
