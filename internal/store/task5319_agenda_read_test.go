package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// TASK-5319: the agenda read asks the same questions with cheaper statements.
// These pin that the cheaper forms answer exactly as the ones they replaced,
// and that the agenda keeps using them.

// recordStatements sends the store's reads through a recorder and returns what
// they sent since the last call. Reads only: the caller writes its fixture first.
func recordStatements(t *testing.T, s *Store) func() []recordedStatement {
	t.Helper()
	base := s.db
	rec := &statementRecorder{base: base}
	s.db = sql.OpenDB(rec)
	t.Cleanup(func() {
		s.db.Close()
		s.db = base
	})
	return func() []recordedStatement {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		out := rec.seen
		rec.seen = nil
		return out
	}
}

type recordedStatement struct {
	sql  string
	args []any
}

type statementRecorder struct {
	base *sql.DB
	mu   sync.Mutex
	seen []recordedStatement
}

func (r *statementRecorder) Driver() driver.Driver { return r.base.Driver() }

func (r *statementRecorder) Connect(ctx context.Context) (driver.Conn, error) {
	held, err := r.base.Conn(ctx)
	if err != nil {
		return nil, err
	}
	c := &recordingConn{rec: r, held: held}
	err = held.Raw(func(dc any) error { c.Conn = dc.(driver.Conn); return nil })
	return c, err
}

type recordingConn struct {
	driver.Conn
	rec  *statementRecorder
	held *sql.Conn
}

func (c *recordingConn) Close() error { return c.held.Close() }

func (c *recordingConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	st := recordedStatement{sql: q}
	for _, a := range args {
		st.args = append(st.args, a.Value)
	}
	c.rec.mu.Lock()
	c.rec.seen = append(c.rec.seen, st)
	c.rec.mu.Unlock()
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, q, args)
}

// doneWorld is one workspace whose collections disagree about what "done" is,
// each holding one item per stored field value.
type doneWorld struct {
	s     *Store
	ws    *models.Workspace
	user  *models.User
	colls map[string]string // name -> id
	items map[string]string // "collection value" -> item id
}

// doneValues are the stored forms a done field can take, as JSON.
var doneValues = []string{
	"", `null`, `""`, `"open"`, `"done"`, `"Done"`, `"DONE"`, `"closed"`, `"shipped"`, `"a|b"`,
	`"ÉTEINT"`, `"éteint"`, `"1"`, `"0"`, `"true"`, `"2.0"`,
	`true`, `false`, `1`, `0`, `1.0`, `2.0`, `2`, `["done"]`, `{"a":1}`,
}

func newDoneWorld(t *testing.T, commitments bool) *doneWorld {
	t.Helper()
	s := testStore(t)
	w := &doneWorld{s: s, ws: createTestWorkspace(t, s, "Done"), user: createTestUser(t, s, "done5319@example.com", "Done", "password-5319"),
		colls: map[string]string{}, items: map[string]string{}}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.db.Exec(s.q(q), args...); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	schema := func(key string, terminal ...string) string {
		b, err := json.Marshal(map[string]any{"fields": []any{
			map[string]any{"key": "status", "type": "select", "options": []string{"open", "done"}},
			map[string]any{"key": key, "type": "select", "options": append([]string{"open"}, terminal...), "terminal_options": terminal},
		}[map[bool]int{true: 1, false: 0}[key == "status"]:]})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for _, c := range []struct{ name, schema, settings string }{
		{"Cased", schema("status", "Done", "ÉTEINT", "a|b"), "{}"},
		{"One", schema("status", "1"), "{}"},
		{"Numbers", schema("status", "0", "1.0", "2.0"), "{}"},
		{"Truth", schema("status", "true", "False"), "{}"},
		{"Shapes", schema("status", `["done"]`, `{"a":1}`), "{}"},
		{"Reviewed", schema("status", "closed"), "{}"},
		{"Staged", schema("stage", "shipped"), `{"board_group_by":"stage"}`},
		{"Undeclared", `{"fields":[]}`, "{}"},
		{"Malformed", `[]`, "{}"},
		{"Deleted", schema("status", "done"), "{}"},
	} {
		col := createTestCollection(t, s, w.ws.ID, c.name)
		w.colls[c.name] = col.ID
		for i, v := range doneValues {
			// Written open, so a commitment may be put on it, then given its value.
			it := createTestItem(t, s, w.ws.ID, col.ID, fmt.Sprintf("needle %s %d", c.name, i), "")
			w.items[c.name+" "+v] = it.ID
			if commitments {
				sc, err := s.CreateSchedule(w.ws.ID, it.ID, models.ScheduleCreate{Kind: "check", Dtstart: "2031-03-10T09:00", Tz: "UTC"})
				if err != nil {
					t.Fatal(err)
				}
				exec(`INSERT INTO schedule_forecasts (schedule_id,workspace_id,item_id,value,set_by,set_by_kind,set_at,source) VALUES (?,?,?,'2031-03-10',?,'user','2031-03-01T00:00:00Z','')`, sc.ID, w.ws.ID, it.ID, w.user.ID)
				if i%2 == 1 {
					exec(`INSERT INTO schedule_occurrences (id,schedule_id,occurrence_at,occurrence_wall,state,resolved_at) VALUES (?,?,'2031-03-10T09:00:00Z','2031-03-10T09:00:00','done','2031-03-10T10:00:00Z')`, "h-"+sc.ID, sc.ID)
				}
			}
			fields := `{"due_date":"2031-03-10"}`
			if v != "" {
				fields = `{"due_date":"2031-03-10","status":` + v + `,"stage":` + v + `}`
				if c.name == "Staged" { // its status says done, which decides nothing there
					fields = `{"due_date":"2031-03-10","status":"done","stage":` + v + `}`
				}
			}
			exec(`UPDATE items SET fields = ?, created_by_user_id = ? WHERE id = ?`, fields, w.user.ID, it.ID)
		}
		exec(`UPDATE collections SET schema = ?, settings = ? WHERE id = ?`, c.schema, c.settings, col.ID)
	}
	exec(`UPDATE collections SET deleted_at = ? WHERE id = ?`, "2031-01-01T00:00:00Z", w.colls["Deleted"])
	return w
}

// ids runs a one-column query, in order.
func (w *doneWorld) ids(t *testing.T, q string, args ...any) []string {
	t.Helper()
	rows, err := w.s.db.Query(w.s.q(q), args...)
	if err != nil {
		t.Fatalf("%v\n%s", err, q)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func sorted(ids []string) []string {
	out := append([]string{}, ids...)
	sort.Strings(out)
	return out
}

func TestTASK5319DoneExpressionsAgree(t *testing.T) {
	t.Parallel()
	w := newDoneWorld(t, false)
	s := w.s
	all := s.doneFiltersForWorkspace(w.ws.ID)
	if len(all) != len(w.colls) {
		t.Fatalf("%d filters for %d collections", len(all), len(w.colls))
	}
	name := map[string]string{}
	for k, id := range w.items {
		name[id] = k
	}
	type verdict struct{ old, new, index bool }
	judge := func(filters []collectionDoneFilter) map[string]verdict {
		t.Helper()
		oldSQL, args := s.buildChildrenDoneExpr(filters, "i")
		newSQL, newArgs := s.workspaceDoneExpr(filters, "i")
		indexSQL, indexArgs := s.closedByIndexExpr(filters, "i")
		// No ELSE for NULL: a NULL would drop an item from both halves of a list.
		pick := func(e string) string { return "CASE WHEN " + e + " THEN 1 WHEN NOT (" + e + ") THEN 0 END" }
		var params []any
		for _, a := range [][]any{args, newArgs, indexArgs} {
			params = append(append(params, a...), a...)
		}
		rows, err := s.db.Query(s.q(`SELECT i.id, `+pick(oldSQL)+`, `+pick(newSQL)+`, `+pick(indexSQL)+` FROM items i WHERE i.workspace_id = ?`), append(params, w.ws.ID)...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		out := map[string]verdict{}
		for rows.Next() {
			var id string
			var o, n, x sql.NullInt64
			if err := rows.Scan(&id, &o, &n, &x); err != nil {
				t.Fatal(err)
			}
			if !o.Valid || !n.Valid || !x.Valid {
				t.Errorf("%s: a NULL verdict (old %v, new %v, index %v)", name[id], o, n, x)
			}
			out[name[id]] = verdict{o.Int64 == 1, n.Int64 == 1, x.Int64 == 1}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if len(out) != len(w.items) {
			t.Fatalf("judged %d of %d items", len(out), len(w.items))
		}
		for k, v := range out {
			if v.old != v.new {
				t.Errorf("%s: done %v, was %v", k, v.new, v.old)
			}
			if v.index && !v.new {
				t.Errorf("%s: the index form calls an open item closed", k)
			}
		}
		return out
	}

	got := judge(all)
	judge(nil) // no collections: the default statuses decide
	for i := range all {
		judge(all[i : i+1])
	}

	// The rule itself, so the forms cannot agree on a wrong answer.
	for k, want := range map[string]bool{
		`One true`: false, `One "1"`: true, `One 1`: true, `One 1.0`: true, `One "true"`: false,
		`Numbers false`: false, `Numbers 0`: true, `Numbers 2.0`: false, `Numbers "2.0"`: true,
		`Truth true`: true, `Truth false`: true, `Truth "true"`: true, `Truth 1`: false,
		`Shapes ["done"]`: false, `Shapes {"a":1}`: false,
		`Cased "DONE"`: true, `Cased "éteint"`: true, `Cased "a|b"`: true, `Cased "open"`: false, `Cased `: false, `Cased null`: false,
		`Reviewed "done"`: false, `Reviewed "closed"`: true,
		`Staged "shipped"`: true, `Staged "done"`: false, `Staged `: false,
		`Undeclared "done"`: true, `Malformed "done"`: true, `Deleted "Done"`: true,
	} {
		if v, ok := got[k]; !ok || v.new != want {
			t.Errorf("%s: done %v (judged %v), want %v", k, v.new, ok, want)
		}
	}
	// The index form must close something, or it saves nothing.
	if want := s.dialect.Driver() == DriverSQLite; got[`Cased "Done"`].index != want {
		t.Errorf("a terminal status in its own spelling: index form %v, want %v", got[`Cased "Done"`].index, want)
	}
}

func TestTASK5319DoneStaysOpenWhereItIsNotTerminal(t *testing.T) {
	t.Parallel()
	w := newDoneWorld(t, false)
	rows, more, err := w.s.ListAgendaWork(w.ws.ID, PendingReminderScope{}, w.user.ID, "human", 1000, true)
	if err != nil || more {
		t.Fatalf("more=%v err=%v", more, err)
	}
	listed := map[string]bool{}
	for _, r := range rows {
		listed[r.ItemID] = true
	}
	for k, want := range map[string]bool{
		`Reviewed "done"`: true, `Reviewed "Done"`: true, `Reviewed "closed"`: false,
		`Staged "open"`: true, `Staged "shipped"`: false, // status is "done" on both
		`One true`: true, `One "1"`: false, `Numbers false`: true, `Numbers 2.0`: true, `Shapes ["done"]`: true,
		`Cased "Done"`: false, `Deleted "open"`: false,
	} {
		if id, ok := w.items[k]; !ok || listed[id] != want {
			t.Errorf("%s: listed as open work %v, want %v", k, listed[id], want)
		}
	}
}

// Every list of open items must hold what the replaced expression selects, for
// every scope shape.
func TestTASK5319OpenItemListsAnswerAsBefore(t *testing.T) {
	t.Parallel()
	w := newDoneWorld(t, true)
	s := w.s
	now := rt("2031-03-10T12:00:00Z")
	from, to := rt("2031-03-10T00:00:00Z"), rt("2031-03-11T00:00:00Z")
	doneSQL, doneArgs := s.buildChildrenDoneExpr(s.doneFiltersForWorkspace(w.ws.ID), "i")

	// want is the oracle: live items the old expression calls open, or that also
	// satisfies, by id.
	want := func(scope PendingReminderScope, liveCollection bool, also string) []string {
		scopeSQL, scopeArgs := scopeClause("i", scope)
		if liveCollection {
			scopeSQL += " AND c.deleted_at IS NULL"
		}
		return w.ids(t, `SELECT i.id FROM items i JOIN collections c ON c.id = i.collection_id
			WHERE i.workspace_id = ? AND i.deleted_at IS NULL`+scopeSQL+` AND (NOT `+doneSQL+also+`) ORDER BY i.id`,
			append(append([]any{w.ws.ID}, scopeArgs...), doneArgs...)...)
	}
	itemIDs := func(items []models.Item) []string {
		out := []string{}
		for _, it := range items {
			out = append(out, it.ID)
		}
		return out
	}
	const hasHistory = ` OR EXISTS (SELECT 1 FROM item_schedules sc JOIN schedule_occurrences h ON h.schedule_id = sc.id WHERE sc.item_id = i.id)`

	colls := []string{w.colls["One"], w.colls["Staged"], w.colls["Deleted"]}
	some := []string{w.items[`Cased "Done"`], w.items[`Cased "open"`], w.items[`Reviewed "done"`], w.items[`Numbers false`], w.items[`One true`]}
	for _, tc := range []struct {
		name  string
		scope PendingReminderScope
	}{
		{"unrestricted", PendingReminderScope{}},
		{"collections", PendingReminderScope{CollectionIDs: colls}},
		{"items", PendingReminderScope{CollectionIDs: []string{}, ItemIDs: some}},
		{"both", PendingReminderScope{CollectionIDs: colls, ItemIDs: some}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			open := want(tc.scope, true, "")
			if len(open) == 0 {
				t.Fatal("the scope holds no open item")
			}
			same := func(list string, got, want []string, err error) {
				t.Helper()
				if err != nil {
					t.Errorf("%s: %v", list, err)
				} else if !reflect.DeepEqual(sorted(got), sorted(want)) {
					t.Errorf("%s: %d items, want %d", list, len(got), len(want))
				}
			}
			base := models.ItemListParams{CollectionIDs: tc.scope.CollectionIDs, ItemIDs: tc.scope.ItemIDs, NonTerminal: true}

			items, err := s.ListItems(w.ws.ID, base)
			same("item list", itemIDs(items), open, err)

			search := base
			search.Search = "needle"
			items, err = s.ListItems(w.ws.ID, search)
			same("searched item list", itemIDs(items), open, err)

			paged := []string{}
			for off := 0; ; off += 7 {
				page := base
				page.Limit, page.Offset = 7, off
				items, err := s.ListItems(w.ws.ID, page)
				if err != nil {
					t.Fatal(err)
				}
				if len(items) == 0 {
					break
				}
				paged = append(paged, itemIDs(items)...)
			}
			same("paged item list", paged, open, nil)

			for _, win := range []struct {
				from, to string
				want     []string
			}{{"2031-03-10", "2031-03-10", open}, {"2031-03-11", "2031-03-17", nil}} {
				dated := base
				dated.NoContent, dated.FieldDateWindow = true, &models.FieldDateWindow{Keys: []string{"due_date", "end_date"}, From: win.from, To: win.to}
				items, err = s.ListItems(w.ws.ID, dated)
				same("dated item list "+win.from, itemIDs(items), win.want, err)
				if any, err := s.HasItemDatedIn(w.ws.ID, *dated.FieldDateWindow); err != nil || any != (len(win.want) > 0) {
					t.Errorf("HasItemDatedIn %s = %v, %v", win.from, any, err)
				}
			}

			for _, limit := range []int{1, 7, 1000} {
				rows, more, err := s.ListAgendaWork(w.ws.ID, tc.scope, w.user.ID, "human", limit, true)
				got := []string{}
				for _, r := range rows {
					got = append(got, r.ItemID)
				}
				cut := open[:min(limit, len(open))]
				same(fmt.Sprintf("work list, limit %d", limit), got, cut, err)
				if more != (len(open) > limit) {
					t.Errorf("work list, limit %d: more = %v with %d open", limit, more, len(open))
				}
			}

			for _, terminal := range []bool{false, true} {
				expect := open
				if terminal {
					expect = want(tc.scope, true, hasHistory)
				}
				rows, _, err := s.listAgendaSchedules(w.ws.ID, tc.scope, nil, from, to, 1000, terminal)
				got, closed := []string{}, []string{}
				for _, r := range rows {
					got = append(got, r.Schedule.ItemID)
					if r.Terminal {
						closed = append(closed, r.Schedule.ItemID)
					}
				}
				same(fmt.Sprintf("agenda schedules, history %v", terminal), got, expect, err)
				if len(got)-len(closed) != len(open) {
					t.Errorf("agenda schedules, history %v: %d of %d marked terminal, want %d open", terminal, len(closed), len(got), len(open))
				}
			}

			forecasts, _, err := s.ListForecastsForAgenda(w.ws.ID, tc.scope, from, to, time.UTC, 1000)
			got := []string{}
			for _, f := range forecasts {
				got = append(got, f.ItemID)
			}
			same("forecasts", got, open, err)

			set, err := s.BootstrapAgenda(BootstrapAgendaParams{WorkspaceID: w.ws.ID, UserID: w.user.ID, Scope: tc.scope, Loc: time.UTC, Now: now})
			got = []string{}
			if err == nil {
				for _, r := range set.DueToday {
					got = append(got, r.Schedule.ItemID)
				}
			}
			same("bootstrap agenda", got, open, err)
		})
	}

	// The reminder and deadline reads take no scope. The two status checks judge
	// the item alone; the due reminders also need a live collection.
	open := want(PendingReminderScope{}, false, "")
	isOpen := map[string]bool{}
	for _, id := range open {
		isOpen[id] = true
	}
	var candidates []deadlineCandidate
	for k, id := range w.items {
		candidates = append(candidates, deadlineCandidate{sc: models.ItemSchedule{WorkspaceID: w.ws.ID, ItemID: id}})
		if got, err := s.ItemOpen(w.ws.ID, id); err != nil || got != isOpen[id] {
			t.Errorf("ItemOpen %s = %v, %v; want %v", k, got, err, isOpen[id])
		}
	}
	kept, err := s.openDeadlineCandidates(s.db, candidates)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, d := range kept {
		got = append(got, d.sc.ItemID)
	}
	if !reflect.DeepEqual(sorted(got), sorted(open)) {
		t.Errorf("deadline candidates: %d items, want %d", len(got), len(open))
	}
	due, err := s.dueReminderCandidates("2031-03-10T12:00:00Z", 1000)
	if err != nil {
		t.Fatal(err)
	}
	got = []string{}
	for _, id := range due {
		got = append(got, w.ids(t, `SELECT item_id FROM item_reminders WHERE id = ?`, id)...)
	}
	if live := want(PendingReminderScope{}, true, ""); !reflect.DeepEqual(sorted(got), sorted(live)) {
		t.Errorf("due reminders: %d items, want %d", len(got), len(live))
	}
}

// A database made today gets its number index after every migration, which would
// take the agenda's reads. Opening it puts the agenda index last, once.
func TestTASK5319AgendaIndexIsNewest(t *testing.T) {
	t.Parallel()
	s := testStoreSQLite(t)
	place := func() (agenda, number int) {
		t.Helper()
		if err := s.db.QueryRow(`SELECT (SELECT rowid FROM sqlite_master WHERE name = 'idx_items_agenda'), (SELECT rowid FROM sqlite_master WHERE name = 'idx_items_workspace_number')`).Scan(&agenda, &number); err != nil {
			t.Fatal(err)
		}
		return
	}
	first, number := place()
	if first <= number {
		t.Fatalf("agenda index at %d, number index at %d", first, number)
	}
	if err := s.preferAgendaIndex(); err != nil {
		t.Fatal(err)
	}
	if again, _ := place(); again != first {
		t.Errorf("a second start rebuilt the index: %d, was %d", again, first)
	}
}

// explain returns the plan of a recorded statement.
func explain(t *testing.T, s *Store, st recordedStatement) string {
	t.Helper()
	if s.dialect.Driver() == DriverPostgres {
		var plan string
		if err := s.db.QueryRow("EXPLAIN (FORMAT JSON) "+st.sql, st.args...).Scan(&plan); err != nil {
			t.Fatalf("explain: %v", err)
		}
		return plan
	}
	rows, err := s.db.Query("EXPLAIN QUERY PLAN "+st.sql, st.args...)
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
	return strings.Join(lines, "\n")
}

// The two item scans of the agenda read their own index, not every item body.
// Postgres reads the row for any expression, so its index serves dates only.
func TestTASK5319AgendaReadsItemsByIndex(t *testing.T) {
	f := newSchedFixture(t)
	s, wsID, index := f.s, f.ws.ID, "idx_items_agenda"
	postgres := s.dialect.Driver() == DriverPostgres
	if postgres {
		wsID, index = seedAgendaWorkspaces(t, f, 40, 50), "idx_items_dated"
	}
	taken := recordStatements(t, s)
	win := &models.FieldDateWindow{Keys: []string{"due_date", "end_date"}, From: "2031-03-10", To: "2031-03-16"}
	reads := map[string]func() error{
		"dated items": func() error {
			_, err := s.ListItems(wsID, models.ItemListParams{NonTerminal: true, NoContent: true, FieldDateWindow: win, Limit: 501})
			return err
		},
		"dated probe": func() error { _, err := s.HasItemDatedIn(wsID, *win); return err },
	}
	if !postgres {
		reads["work list"] = func() error {
			_, _, err := s.ListAgendaWork(wsID, PendingReminderScope{}, "u", "human", 1000, true)
			return err
		}
	}
	for name, read := range reads {
		taken()
		if err := read(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		found := false
		for _, st := range taken() {
			if !strings.Contains(st.sql, "FROM items i") {
				continue
			}
			found = true
			if plan := explain(t, s, st); !strings.Contains(plan, index) {
				t.Errorf("%s does not read items through %s:\n%s", name, index, plan)
			}
		}
		if !found {
			t.Errorf("%s: no item statement recorded", name)
		}
	}
}

func TestTASK5319ListedExpansionReadsNoStatus(t *testing.T) {
	f := newSchedFixture(t)
	s := f.s
	f.create(t, models.ScheduleCreate{Kind: "check", Dtstart: "2026-11-10T09:00", Tz: "UTC", Rrule: "daily"})
	from, to := rt("2026-11-10T00:00:00Z"), rt("2026-11-17T00:00:00Z")
	clock := func() time.Time { return schedNow }
	taken := recordStatements(t, s)
	statusReads := func() (n int) {
		for _, st := range taken() {
			if strings.Contains(st.sql, "'status'") || strings.Contains(st.sql, "$.status") || strings.Contains(st.sql, "FROM collections") {
				n++
			}
		}
		return n
	}
	rows, _, err := s.ListSchedulesForAgenda(f.ws.ID, PendingReminderScope{}, from, to, 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("%d schedules, %v", len(rows), err)
	}
	taken()
	alone, err := s.ExpandAgendaCut(rows[0].Schedule, time.UTC, from, to, schedNow, schedNow.Add(time.Minute), clock)
	if err != nil {
		t.Fatal(err)
	}
	if statusReads() == 0 {
		t.Fatal("the recorder sees no status read where there is one")
	}
	listed, err := s.ExpandListedAgendaCut(rows[0], time.UTC, from, to, schedNow, schedNow.Add(time.Minute), clock)
	if err != nil {
		t.Fatal(err)
	}
	if n := statusReads(); n != 0 {
		t.Errorf("expanding a listed schedule ran %d status reads", n)
	}
	if len(alone.Entries) != 7 || !reflect.DeepEqual(alone, listed) {
		t.Errorf("expansions differ: %d entries alone, %d listed", len(alone.Entries), len(listed.Entries))
	}
}

// SQLite compiles a statement twice when its LIMIT is a parameter.
func TestTASK5319SQLiteAgendaBindsNoLimit(t *testing.T) {
	f := newSchedFixture(t)
	s := f.s
	if s.dialect.Driver() == DriverPostgres {
		t.Skip("Postgres keeps the parameter")
	}
	f.create(t, models.ScheduleCreate{Kind: "check", Dtstart: "2026-11-10T09:00", Tz: "UTC", Rrule: "daily"})
	from, to := rt("2026-11-10T00:00:00Z"), rt("2026-11-17T00:00:00Z")
	taken := recordStatements(t, s)
	for _, limit := range []int{3, 41} {
		rows, _, err := s.ListSchedulesForAgenda(f.ws.ID, PendingReminderScope{}, from, to, limit)
		if err != nil || len(rows) != 1 {
			t.Fatalf("%d schedules, %v", len(rows), err)
		}
		if _, err := s.ExpandAgendaCut(rows[0].Schedule, time.UTC, from, to, schedNow, schedNow.Add(time.Minute), func() time.Time { return schedNow }); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ListItems(f.ws.ID, models.ItemListParams{NonTerminal: true, NoContent: true, Limit: limit + 1,
			FieldDateWindow: &models.FieldDateWindow{Keys: []string{"due_date"}, From: "2026-11-10", To: "2026-11-16"}}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.ListForecastsForAgenda(f.ws.ID, PendingReminderScope{}, from, to, time.UTC, limit); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.ListAgendaWork(f.ws.ID, PendingReminderScope{}, "", "", limit, true); err != nil {
			t.Fatal(err)
		}
		literal := 0
		for _, st := range taken() {
			if strings.Contains(st.sql, "LIMIT ?") {
				t.Errorf("an agenda statement binds its limit: %s", st.sql)
			}
			if strings.Contains(st.sql, "LIMIT "+strconv.Itoa(limit+1)) {
				literal++
			}
		}
		if literal != 3 {
			t.Errorf("%d statements carry limit %d, want 3 (schedules, dated items, work)", literal, limit+1)
		}
	}
}
