package server

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

// TASK-5319 made the agenda read cheaper without changing an answer. The
// expected lines below were recorded from the read it replaced.

// agendaDigest is a response as one line: per list, each title with its days,
// kinds and states, then every flag that says the answer is incomplete.
func agendaDigest(t *testing.T, body []byte) string {
	t.Helper()
	var r agendaResponse
	if err := json.Unmarshal(body, &r); err != nil {
		t.Fatal(err)
	}
	var parts []string
	list := func(name string, es []agendaEntry) {
		var out []string
		for _, e := range es {
			day := e.Day
			if len(day) == 10 {
				day = day[8:]
			}
			mark := map[string]string{"schedule": "s", "date": "d"}[e.Type]
			if mark == "" {
				mark = e.Type
			}
			s := e.ItemTitle + " " + day + mark
			if e.State != "" && e.State != "scheduled" {
				s += "-" + e.State
			}
			out = append(out, s)
		}
		if len(out) > 0 {
			parts = append(parts, name+"["+strings.Join(out, ", ")+"]")
		}
	}
	list("entries", r.Entries)
	list("priority", r.PriorityList)
	list("waiting", r.WaitingOn)
	sort.Slice(r.NoDate, func(i, j int) bool { return r.NoDate[i].ItemTitle < r.NoDate[j].ItemTitle }) // listed by item id, which is random
	list("no date", r.NoDate)
	var late []string
	for _, u := range r.Unexpanded {
		late = append(late, u.ItemTitle)
	}
	if len(late) > 0 {
		sort.Strings(late)
		parts = append(parts, "unexpanded["+strings.Join(late, ", ")+"]")
	}
	for _, f := range []struct {
		name string
		on   bool
	}{
		{"truncated", r.Truncated}, {"window cut", !r.WindowComplete}, {"next " + r.NextFrom, r.NextFrom != ""},
		{"priority cut", !r.PriorityListComplete}, {"waiting cut", !r.WaitingOnComplete}, {"no date cut", !r.NoDateComplete},
	} {
		if f.on {
			parts = append(parts, f.name)
		}
	}
	return strings.Join(parts, " ")
}

func TestTASK5319AgendaAnswersAreUnchanged(t *testing.T) {
	w := newAgendaWorld(t, "tasks", "ideas")
	reviews, err := w.srv.store.CreateCollection(w.ws.ID, models.CollectionCreate{Name: "Reviews", Slug: "reviews", Prefix: "REV",
		Schema: strings.Replace(strings.Replace(agendaSchema, `"options":["open","done"]`, `"options":["open","done","closed"]`, 1), `"terminal_options":["done"]`, `"terminal_options":["closed"]`, 1)})
	if err != nil {
		t.Fatal(err)
	}
	w.colls["reviews"] = reviews
	daily := &models.ScheduleCreate{Kind: "check", Dtstart: "2031-03-09T09:00", Tz: "UTC", Rrule: "daily"}
	// Minutes apart: ties in the work list break on the item id, which is random.
	at := func(minute int) *models.ScheduleCreate {
		sc := oneShot()
		sc.Dtstart = fmt.Sprintf("2031-03-10T09:%02d", minute)
		return sc
	}
	agent := at(10)
	agent.Audience = "agent"
	w.item(t, "tasks", "Daily", `{"status":"open"}`, daily)
	w.item(t, "tasks", "Once", `{"status":"open"}`, at(20))
	w.item(t, "tasks", "Agent", `{"status":"open"}`, agent)
	w.finish(t, "Finished", "tasks", true)
	w.finish(t, "Running", "tasks", false)
	w.item(t, "tasks", "Due", `{"status":"open","due_date":"2031-03-09"}`, nil)
	w.item(t, "tasks", "Due done", `{"status":"done","due_date":"2031-03-09"}`, nil)
	w.item(t, "tasks", "Plain", `{"status":"open"}`, nil)
	w.item(t, "ideas", "Idea", `{"status":"open","end_date":"2031-03-11T10:00:00Z"}`, at(30))
	w.item(t, "ideas", "Later", `{"status":"open","due_date":"2031-04-01"}`, nil)
	w.item(t, "reviews", "Review done", `{"status":"done","due_date":"2031-03-08"}`, at(40))
	w.item(t, "reviews", "Review closed", `{"status":"closed","due_date":"2031-03-08"}`, nil)
	archived := w.item(t, "tasks", "Archived", `{"status":"open","due_date":"2031-03-09"}`, nil)
	if err := w.srv.store.DeleteItem(archived.ID); err != nil {
		t.Fatal(err)
	}

	member := mustUser(t, w.srv, "t5319-member@example.com", "t5319member", "")
	if err := w.srv.store.AddWorkspaceMember(w.ws.ID, member.ID, "editor"); err != nil {
		t.Fatal(err)
	}
	if err := w.srv.store.SetMemberCollectionAccess(w.ws.ID, member.ID, "specific", []string{w.colls["tasks"].ID}); err != nil {
		t.Fatal(err)
	}
	guest := mustUser(t, w.srv, "t5319-guest@example.com", "t5319guest", "")
	for _, title := range []string{"Idea", "Due", "Finished"} {
		if _, err := w.srv.store.CreateItemGrant(w.ws.ID, w.items[title].ID, guest.ID, "view", w.owner.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.srv.store.CreateCollectionGrant(w.ws.ID, reviews.ID, guest.ID, "view", w.owner.ID); err != nil {
		t.Fatal(err)
	}
	meAgendaExec(t, w, `UPDATE items SET created_by_user_id = ?`, w.owner.ID)
	meAgendaExec(t, w, `UPDATE items SET assigned_user_id = ? WHERE title IN ('Plain','Once')`, member.ID)
	t5319NameSchedules(t, w)

	const window = "from=2031-03-05T00:00:00Z&to=2031-03-12T00:00:00Z&tz=UTC"
	users := map[string]*models.User{"owner": w.owner, "member": member, "guest": guest}
	for _, tc := range []struct {
		name, user, path, query string
		scan, clock             int // 0: no cut; clock n: the deadline passes after n reads of the clock
		want                    string
	}{
		{name: "workspace, owner", user: "owner", path: "ws",
			want: "entries[Finished 05s-done, Running 05s-done, Finished 06s-skipped, Running 06s-skipped, Running 07s-outstanding, Review done 08d, Running 08s-missed, Due 09d, Daily 09s-outstanding, Running 09s-missed, Daily 10s-missed, Running 10s-missed, Agent 10s-outstanding, Once 10s-outstanding, Idea 10s-outstanding, Review done 10s-outstanding, Daily 11s, Running 11s, Idea 11d] priority[Running 07s-outstanding, Daily 09s-outstanding, Agent 10s-outstanding, Once 10s-outstanding, Idea 10s-outstanding, Review done 10s-outstanding]"},
		{name: "workspace, restricted member", user: "member", path: "ws",
			want: "entries[Finished 05s-done, Running 05s-done, Finished 06s-skipped, Running 06s-skipped, Running 07s-outstanding, Running 08s-missed, Due 09d, Daily 09s-outstanding, Running 09s-missed, Daily 10s-missed, Running 10s-missed, Agent 10s-outstanding, Once 10s-outstanding, Daily 11s, Running 11s] priority[Running 07s-outstanding, Daily 09s-outstanding, Agent 10s-outstanding, Once 10s-outstanding]"},
		{name: "workspace, guest", user: "guest", path: "ws",
			want: "entries[Finished 05s-done, Finished 06s-skipped, Review done 08d, Due 09d, Idea 10s-outstanding, Review done 10s-outstanding, Idea 11d] priority[Idea 10s-outstanding, Review done 10s-outstanding]"},
		{name: "mine, owner", user: "owner", path: "me",
			want: "entries[Finished 05s-done, Running 05s-done, Finished 06s-skipped, Running 06s-skipped, Running 07s-outstanding, Review done 08d, Running 08s-missed, Due 09d, Daily 09s-outstanding, Running 09s-missed, Daily 10s-missed, Running 10s-missed, Agent 10s-outstanding, Once 10s-outstanding, Idea 10s-outstanding, Review done 10s-outstanding, Daily 11s, Running 11s, Idea 11d] priority[Running 07s-outstanding, Daily 09s-outstanding, Idea 10s-outstanding, Review done 10s-outstanding] no date[Due item, Later item]"},
		{name: "mine, owner, every audience", user: "owner", path: "me", query: "&audience=all",
			want: "entries[Finished 05s-done, Running 05s-done, Finished 06s-skipped, Running 06s-skipped, Running 07s-outstanding, Review done 08d, Running 08s-missed, Due 09d, Daily 09s-outstanding, Running 09s-missed, Daily 10s-missed, Running 10s-missed, Agent 10s-outstanding, Once 10s-outstanding, Idea 10s-outstanding, Review done 10s-outstanding, Daily 11s, Running 11s, Idea 11d] priority[Running 07s-outstanding, Daily 09s-outstanding, Agent 10s-outstanding, Idea 10s-outstanding, Review done 10s-outstanding] no date[Due item, Later item]"},
		{name: "mine, restricted member", user: "member", path: "me",
			want: "entries[Finished 05s-done, Running 05s-done, Finished 06s-skipped, Running 06s-skipped, Running 07s-outstanding, Running 08s-missed, Due 09d, Daily 09s-outstanding, Running 09s-missed, Daily 10s-missed, Running 10s-missed, Agent 10s-outstanding, Once 10s-outstanding, Daily 11s, Running 11s] priority[Once 10s-outstanding] no date[Plain item]"},
		{name: "mine, guest", user: "guest", path: "me",
			want: "entries[Finished 05s-done, Finished 06s-skipped, Review done 08d, Due 09d, Idea 10s-outstanding, Review done 10s-outstanding, Idea 11d]"},
		{name: "scan 1", user: "owner", path: "me", scan: 1,
			want: "entries[Review done 08d, Due 09d, Agent 10s-outstanding, Idea 11d] priority[Running 07s-outstanding, Daily 09s-outstanding, Idea 10s-outstanding, Review done 10s-outstanding] no date[Due item, Later item] truncated window cut"},
		{name: "scan 3", user: "owner", path: "me", scan: 3,
			want: "entries[Finished 05s-done, Finished 06s-skipped, Review done 08d, Due 09d, Daily 09s-outstanding, Daily 10s-missed, Agent 10s-outstanding, Daily 11s, Idea 11d] priority[Running 07s-outstanding, Daily 09s-outstanding, Idea 10s-outstanding, Review done 10s-outstanding] no date[Due item, Later item] truncated window cut"},
		{name: "scan 3, workspace", user: "owner", path: "ws", scan: 3,
			want: "entries[Finished 05s-done, Finished 06s-skipped, Review done 08d, Due 09d, Daily 09s-outstanding, Daily 10s-missed, Agent 10s-outstanding, Daily 11s, Idea 11d] priority[Running 07s-outstanding, Daily 09s-outstanding, Agent 10s-outstanding, Once 10s-outstanding, Idea 10s-outstanding, Review done 10s-outstanding] truncated window cut"},
		{name: "clock 2", user: "owner", path: "me", clock: 2,
			want: "entries[Review done 08d, Due 09d, Idea 11d] truncated window cut priority cut waiting cut no date cut"},
		{name: "clock 4", user: "owner", path: "me", clock: 4,
			want: "entries[Review done 08d, Due 09d, Idea 11d] unexpanded[Agent] truncated window cut priority cut waiting cut no date cut"},
		{name: "clock 12", user: "owner", path: "me", clock: 12,
			want: "entries[Review done 08d, Due 09d, Agent 10s-outstanding, Idea 11d] unexpanded[Finished] truncated window cut priority cut waiting cut no date cut"},
		{name: "clock 25", user: "owner", path: "me", clock: 25,
			want: "entries[Finished 05s-done, Finished 06s-skipped, Review done 08d, Due 09d, Daily 09s-outstanding, Daily 10s-missed, Agent 10s-outstanding, Daily 11s, Idea 11d] unexpanded[Idea] truncated window cut priority cut waiting cut no date cut"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			w.srv.agendaScanLimit = tc.scan
			w.srv.agendaClock = func() time.Time {
				if calls++; tc.clock > 0 && calls > tc.clock {
					return meAgendaNow.Add(2 * time.Second)
				}
				return meAgendaNow
			}
			path := "/api/v1/me/agenda"
			if tc.path == "ws" {
				path = "/api/v1/workspaces/" + w.ws.Slug + "/agenda"
			}
			rr := meRouteGet(t, w, users[tc.user], path, window+tc.query)
			if rr.Code != 200 {
				t.Fatalf("%d %s", rr.Code, rr.Body.String())
			}
			if got := agendaDigest(t, rr.Body.Bytes()); got != tc.want {
				t.Errorf("answer:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}

// t5319NameSchedules gives the schedules ids in creation order, so that a scan
// cap, which cuts by id, always cuts the same ones.
func t5319NameSchedules(t *testing.T, w *agendaWorld) {
	t.Helper()
	tx, err := w.srv.store.DB().Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	run := func(q string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	run(`PRAGMA defer_foreign_keys = ON`)
	rows, err := tx.Query(`SELECT DISTINCT m.name, f."from" FROM sqlite_master m, pragma_foreign_key_list(m.name) f WHERE m.type = 'table' AND f."table" = 'item_schedules' AND f."to" = 'id'`)
	if err != nil {
		t.Fatal(err)
	}
	var children [][2]string
	for rows.Next() {
		var c [2]string
		if err := rows.Scan(&c[0], &c[1]); err != nil {
			t.Fatal(err)
		}
		children = append(children, c)
	}
	if err := rows.Err(); err != nil || len(children) == 0 {
		t.Fatalf("%d tables point at a schedule, %v", len(children), err)
	}
	rows.Close()
	for i, title := range []string{"Agent", "Finished", "Daily", "Idea", "Once", "Running", "Review done"} {
		var id string
		if err := tx.QueryRow(`SELECT id FROM item_schedules WHERE item_id = ?`, w.items[title].ID).Scan(&id); err != nil {
			t.Fatal(err)
		}
		name := fmt.Sprintf("sc-%d", i)
		run(`UPDATE item_schedules SET id = ? WHERE id = ?`, name, id)
		for _, c := range children {
			run(`UPDATE `+c[0]+` SET `+c[1]+` = ? WHERE `+c[1]+` = ?`, name, id)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// The expansion takes the listing's verdict on the item's status instead of
// reading it again.
func TestTASK5319ExpansionTrustsTheListing(t *testing.T) {
	t.Parallel()
	w := newAgendaWorld(t, "tasks")
	w.item(t, "tasks", "Open", `{"status":"open"}`, oneShot())
	from, to := meAgendaNow.Add(-12*time.Hour), meAgendaNow.Add(12*time.Hour)
	rows, _, err := w.srv.store.ListSchedulesForAgenda(w.ws.ID, store.PendingReminderScope{}, from, to, 10)
	if err != nil || len(rows) != 1 || rows[0].Terminal {
		t.Fatalf("schedules=%d err=%v", len(rows), err)
	}
	clock := func() time.Time { return meAgendaNow }
	for _, terminal := range []bool{false, true} {
		rows[0].Terminal = terminal
		got, err := expandAgendaSchedules(w.srv.store, rows, time.UTC, from, to, meAgendaNow, meAgendaNow.Add(agendaBudget), clock)
		if err != nil {
			t.Fatal(err)
		}
		// A terminal item shows recorded history only, and this one has none.
		if want := map[bool]int{false: 1, true: 0}[terminal]; len(got.Entries) != want {
			t.Errorf("listed as terminal=%v: %d entries, want %d", terminal, len(got.Entries), want)
		}
	}
}
