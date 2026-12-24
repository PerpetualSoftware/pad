package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func meCompletedGet(t *testing.T, w *agendaWorld, u *models.User, query string, mods ...func(context.Context) context.Context) *httptest.ResponseRecorder {
	t.Helper()
	return meRouteGet(t, w, u, "/api/v1/me/completed", query, mods...)
}

func meCompletedOK(t *testing.T, w *agendaWorld, u *models.User, query string, mods ...func(context.Context) context.Context) map[string]any {
	t.Helper()
	rr := meCompletedGet(t, w, u, query, mods...)
	if rr.Code != http.StatusOK {
		t.Fatalf("completed: %d %s", rr.Code, rr.Body.String())
	}
	var m map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// meCompletedItem is an item whose status turned done at the given instant.
func meCompletedItem(t *testing.T, w *agendaWorld, coll, title, at string) *models.Item {
	t.Helper()
	it := w.item(t, coll, title, `{"status":"done"}`, nil)
	meAgendaTransition(t, w, it, at, "done")
	return it
}

func wantCompleted(t *testing.T, m map[string]any, total int, titles ...string) {
	t.Helper()
	if m["complete"] != true || m["total"] != float64(total) {
		t.Fatalf("complete = %v, total = %v, want true and %d", m["complete"], m["total"], total)
	}
	got := []string{}
	for _, e := range entriesOf(m) {
		if e["type"] != "completed" {
			t.Fatalf("entry type = %v", e)
		}
		got = append(got, e["item_title"].(string))
	}
	if strings.Join(got, ",") != strings.Join(titles, ",") {
		t.Fatalf("entries = %v, want %v", got, titles)
	}
}

// clockPassingAt answers start for the first n reads of the clock and
// start+elapsed from then on.
func clockPassingAt(start time.Time, n int, elapsed time.Duration) func() time.Time {
	reads := 0
	return func() time.Time {
		reads++
		if reads <= n {
			return start
		}
		return start.Add(elapsed)
	}
}

func meCompletedWorlds(t *testing.T, w *agendaWorld, n int) []*agendaWorld {
	t.Helper()
	worlds := []*agendaWorld{w}
	for i := 1; i < n; i++ {
		worlds = append(worlds, meAgendaWorkspace(t, w, fmt.Sprintf("Workspace %02d", i)))
	}
	return worlds
}

// However far the read gets, the answer is the whole total or no total.
func TestMeCompletedBudgetGivesTheFullTotalOrNone(t *testing.T) {
	t.Parallel()
	const n = 12
	w := newAgendaWorld(t, "tasks")
	for _, world := range meCompletedWorlds(t, w, n) {
		meCompletedItem(t, world, "tasks", "Done", "2031-03-10T09:00:00Z")
	}
	partial := func(t *testing.T, m map[string]any) {
		t.Helper()
		if _, ok := m["total"]; ok || m["complete"] != false {
			t.Fatalf("a cut read = %v, want complete:false and no total key", m)
		}
		if es, ok := m["entries"].([]any); !ok || len(es) != 0 {
			t.Fatalf("a cut read's entries = %v, want []", m["entries"])
		}
	}
	// The clock is read once to set the limit and once before each workspace.
	for reads := 1; reads <= n+1; reads++ {
		for _, limit := range []string{"", "&limit=500"} {
			w.srv.agendaClock = clockPassingAt(meAgendaNow, reads, meCompletedBudget+time.Nanosecond)
			m := meCompletedOK(t, w, w.owner, agendaWindow+limit)
			if reads <= n {
				partial(t, m)
			} else if m["complete"] != true || m["total"] != float64(n) {
				t.Fatalf("limit never passed: complete = %v, total = %v, want %d", m["complete"], m["total"], n)
			}
		}
	}
	// Exactly at the limit has not passed it.
	w.srv.agendaClock = clockPassingAt(meAgendaNow, 1, meCompletedBudget)
	if m := meCompletedOK(t, w, w.owner, agendaWindow); m["complete"] != true || m["total"] != float64(n) {
		t.Fatalf("at the limit: %v", m)
	}
}

// Completions earlier in the week never displace today's, and limit returns the
// newest rows across workspaces, newest first.
func TestMeCompletedBusyWeekAndNewestRows(t *testing.T) {
	t.Parallel()
	w := newAgendaWorld(t, "tasks")
	other := meAgendaWorkspace(t, w, "Zebra")
	early := time.Date(2031, 3, 8, 0, 0, 0, 0, time.UTC)
	for i := 0; i < agendaMaxEvents+5; i++ {
		meCompletedItem(t, w, "tasks", fmt.Sprintf("Early %03d", i), early.Add(time.Duration(i)*time.Minute).Format(time.RFC3339))
	}
	meCompletedItem(t, w, "tasks", "nine", "2031-03-10T09:00:00Z")
	meCompletedItem(t, other, "tasks", "ten", "2031-03-10T10:00:00Z")
	meCompletedItem(t, w, "tasks", "eleven", "2031-03-10T11:00:00Z")

	wantCompleted(t, meCompletedOK(t, w, w.owner, agendaWindow), 3)
	wantCompleted(t, meCompletedOK(t, w, w.owner, agendaWindow+"&limit=2"), 3, "eleven", "ten")
	wantCompleted(t, meCompletedOK(t, w, w.owner, agendaWindow+"&limit=500"), 3, "eleven", "ten", "nine")

	week := "from=2031-03-08T00:00:00Z&to=2031-03-11T00:00:00Z"
	wantCompleted(t, meCompletedOK(t, w, w.owner, week+"&limit=4"), agendaMaxEvents+8, "eleven", "ten", "nine", fmt.Sprintf("Early %03d", agendaMaxEvents+4))
	m := meCompletedOK(t, w, w.owner, week+"&limit=500")
	if len(entriesOf(m)) != 500 || m["total"] != float64(agendaMaxEvents+8) {
		t.Fatalf("full page = %d rows of %v", len(entriesOf(m)), m["total"])
	}
}

// Rows completed in the same second are ordered by workspace, ref, then id,
// also when the limit falls between them.
func TestMeCompletedTiesAndLabels(t *testing.T) {
	t.Parallel()
	w := newAgendaWorld(t, "tasks")
	other := meAgendaWorkspace(t, w, "Zebra")
	at := "2031-03-10T09:00:00Z"
	for _, world := range []*agendaWorld{other, w} {
		for i := 1; i <= 11; i++ {
			it := world.item(t, "tasks", fmt.Sprintf("%s-%d", world.ws.Slug, i), `{"status":"done"}`, nil)
			meAgendaTransition(t, world, it, at, "done")
		}
	}
	all := entriesOf(meCompletedOK(t, w, w.owner, agendaWindow+"&limit=500"))
	if len(all) != 22 {
		t.Fatalf("rows = %d", len(all))
	}
	for i := 1; i < len(all); i++ {
		a, b := all[i-1], all[i]
		if ka, kb := fmt.Sprint(a["workspace"], " ", a["item_ref"]), fmt.Sprint(b["workspace"], " ", b["item_ref"]); ka >= kb {
			t.Fatalf("row %d: %s is not before %s", i, ka, kb)
		}
	}
	for limit := 1; limit < len(all); limit++ {
		got := entriesOf(meCompletedOK(t, w, w.owner, fmt.Sprintf("%s&limit=%d", agendaWindow, limit)))
		if fmt.Sprint(got) != fmt.Sprint(all[:limit]) {
			t.Fatalf("limit %d is not the first %d rows: %v", limit, limit, got)
		}
	}
	// Labeled exactly as /me/agenda labels the same rows.
	agenda := map[string]string{}
	for _, e := range entriesOf(meAgendaOK(t, w, w.owner, agendaWindow)) {
		agenda[e["item_id"].(string)] = fmt.Sprint(e)
	}
	for _, e := range all {
		if e["workspace_name"] == nil || e["owner_username"] != w.owner.Username || agenda[e["item_id"].(string)] != fmt.Sprint(e) {
			t.Fatalf("row %v, /me/agenda has %v", e, agenda[e["item_id"].(string)])
		}
	}
}

func TestMeCompletedVisibility(t *testing.T) {
	t.Parallel()
	w := newAgendaWorld(t, "tasks", "secret")
	other := meAgendaWorkspace(t, w, "Other")
	meCompletedItem(t, w, "tasks", "open", "2031-03-10T01:00:00Z")
	meCompletedItem(t, w, "secret", "hidden", "2031-03-10T02:00:00Z")
	granted := meCompletedItem(t, w, "secret", "granted", "2031-03-10T03:00:00Z")
	meCompletedItem(t, other, "tasks", "other", "2031-03-10T04:00:00Z")

	member := mustUser(t, w.srv, "member-me-completed@example.com", "membermecompleted", "")
	if err := w.srv.store.AddWorkspaceMember(w.ws.ID, member.ID, "viewer"); err != nil {
		t.Fatal(err)
	}
	if err := w.srv.store.SetMemberCollectionAccess(w.ws.ID, member.ID, "specific", []string{w.colls["tasks"].ID}); err != nil {
		t.Fatal(err)
	}
	guest := mustUser(t, w.srv, "guest-me-completed@example.com", "guestmecompleted", "")
	if _, err := w.srv.store.CreateItemGrant(w.ws.ID, granted.ID, guest.ID, "view", w.owner.ID); err != nil {
		t.Fatal(err)
	}
	collGuest := mustUser(t, w.srv, "coll-me-completed@example.com", "collmecompleted", "")
	if _, err := w.srv.store.CreateCollectionGrant(w.ws.ID, w.colls["tasks"].ID, collGuest.ID, "view", w.owner.ID); err != nil {
		t.Fatal(err)
	}
	stranger := mustUser(t, w.srv, "none-me-completed@example.com", "nonemecompleted", "")

	allow := func(c context.Context) context.Context { return WithTokenAllowedWorkspaces(c, []string{w.ws.Slug}) }
	pin := func(c context.Context) context.Context {
		ctx, err := w.srv.withTokenPin(WithTokenWorkspaceID(c, other.ws.ID), &models.APIToken{UserID: w.owner.ID, WorkspaceID: other.ws.ID})
		if err != nil {
			t.Fatal(err)
		}
		return ctx
	}
	for _, tc := range []struct {
		name string
		user *models.User
		mods []func(context.Context) context.Context
		want []string
	}{
		{"owner", w.owner, nil, []string{"other", "granted", "hidden", "open"}},
		{"hidden collection", member, nil, []string{"open"}},
		{"item grant", guest, nil, []string{"granted"}},
		{"collection guest", collGuest, nil, []string{"open"}},
		{"stranger", stranger, nil, nil},
		{"token allowlist", w.owner, []func(context.Context) context.Context{allow}, []string{"granted", "hidden", "open"}},
		{"pinned token", w.owner, []func(context.Context) context.Context{pin}, []string{"other"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantCompleted(t, meCompletedOK(t, w, tc.user, agendaWindow, tc.mods...), len(tc.want))
			wantCompleted(t, meCompletedOK(t, w, tc.user, agendaWindow+"&limit=500", tc.mods...), len(tc.want), tc.want...)
		})
	}
	// A pinned token that names a workspace or a group is refused as /me/agenda
	// refuses it, before the window is read.
	for _, query := range []string{"group=all", "workspace=" + other.ws.ID} {
		got, want := meCompletedGet(t, w, w.owner, query, pin), meAgendaGet(t, w, w.owner, query, pin)
		if got.Code != http.StatusForbidden || got.Code != want.Code || !bytes.Equal(got.Body.Bytes(), want.Body.Bytes()) {
			t.Fatalf("%s: %d %s; /me/agenda %d %s", query, got.Code, got.Body.String(), want.Code, want.Body.String())
		}
	}
}

func TestMeCompletedGatesMatchMeAgenda(t *testing.T) {
	t.Parallel()
	w := newAgendaWorld(t, "tasks")
	app := func(ctx context.Context) context.Context { return context.WithValue(ctx, appCtxKey{}, &appContext{}) }
	for _, tc := range []struct {
		name, query string
		user        *models.User
		mods        []func(context.Context) context.Context
		code        int
	}{
		{"app principal", "from=bad", w.owner, []func(context.Context) context.Context{app}, 404},
		{"no user", "from=bad", nil, nil, 401},
		{"missing from", "to=2031-03-11T00:00:00Z", w.owner, nil, 400},
		{"range", "from=2031-03-10T00:00:00Z&to=2031-03-10T00:00:00Z", w.owner, nil, 400},
		{"cap", "from=2031-03-01T00:00:00Z&to=2031-06-01T00:00:01Z", w.owner, nil, 400},
		{"tz", agendaWindow + "&tz=bogus", w.owner, nil, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, want := meCompletedGet(t, w, tc.user, tc.query, tc.mods...), meAgendaGet(t, w, tc.user, tc.query, tc.mods...)
			if got.Code != tc.code || want.Code != tc.code || !bytes.Equal(got.Body.Bytes(), want.Body.Bytes()) {
				t.Fatalf("%d %s; /me/agenda %d %s", got.Code, got.Body.String(), want.Code, want.Body.String())
			}
		})
	}
}

func TestMeCompletedLimitValidation(t *testing.T) {
	t.Parallel()
	w := newAgendaWorld(t, "tasks")
	for _, limit := range []string{"0", "1", "500"} {
		if m := meCompletedOK(t, w, w.owner, agendaWindow+"&limit="+limit); m["total"] != float64(0) || m["complete"] != true {
			t.Fatalf("limit %s: a real zero must be sent as 0: %v", limit, m)
		} else if es, ok := m["entries"].([]any); !ok || len(es) != 0 {
			t.Fatalf("limit %s: entries = %v, want []", limit, m["entries"])
		}
	}
	// Refused before any workspace is read: the lookup itself would now fail.
	if _, err := w.srv.store.DB().Exec(`ALTER TABLE workspace_members RENAME COLUMN sort_order TO sort_order_renamed`); err != nil {
		t.Fatal(err)
	}
	if rr := meCompletedGet(t, w, w.owner, agendaWindow); rr.Code != http.StatusInternalServerError {
		t.Fatalf("control: a failing workspace read = %d %s, want 500", rr.Code, rr.Body.String())
	}
	for _, limit := range []string{"501", "-1", "x", "", "1.5", "1&limit=2"} {
		rr := meCompletedGet(t, w, w.owner, agendaWindow+"&limit="+limit)
		if rr.Code != 400 || !strings.Contains(rr.Body.String(), `"code":"validation_error"`) || !strings.Contains(rr.Body.String(), `"field":"limit"`) {
			t.Fatalf("limit %q = %d %s", limit, rr.Code, rr.Body.String())
		}
	}
}

func TestMeCompletedCountsAnItemOnceAtItsLatestCompletion(t *testing.T) {
	t.Parallel()
	w := newAgendaWorld(t, "tasks")
	again := meCompletedItem(t, w, "tasks", "again", "2031-03-10T01:00:00Z")
	meAgendaTransition(t, w, again, "2031-03-10T02:00:00Z", "open")
	meAgendaTransition(t, w, again, "2031-03-10T05:00:00Z", "done")
	meCompletedItem(t, w, "tasks", "once", "2031-03-10T03:00:00Z")
	deleted := meCompletedItem(t, w, "tasks", "deleted", "2031-03-10T04:00:00Z")
	meAgendaExec(t, w, `UPDATE items SET deleted_at = ? WHERE id = ?`, "2031-03-10T06:00:00Z", deleted.ID)
	abandoned := w.item(t, "tasks", "abandoned", `{"status":"open"}`, nil)
	meAgendaTransition(t, w, abandoned, "2031-03-10T04:00:00Z", "cancelled")

	m := meCompletedOK(t, w, w.owner, agendaWindow+"&limit=500")
	wantCompleted(t, m, 2, "again", "once")
	if at := entriesOf(m)[0]["at"]; at != "2031-03-10T05:00:00Z" {
		t.Fatalf("at = %v, want the latest completion", at)
	}
}

func TestMeCompletedDayEdgesInTheViewersZone(t *testing.T) {
	t.Parallel()
	w := newAgendaWorld(t, "tasks")
	// 10 March 2031 in Los Angeles is 07:00Z to 07:00Z.
	for title, at := range map[string]string{
		"before": "2031-03-10T06:59:59Z", "first": "2031-03-10T07:00:00Z",
		"last": "2031-03-11T06:59:59Z", "after": "2031-03-11T07:00:00Z",
	} {
		meCompletedItem(t, w, "tasks", title, at)
	}
	day := "from=2031-03-10T07:00:00Z&to=2031-03-11T07:00:00Z&limit=500"
	m := meCompletedOK(t, w, w.owner, day+"&tz=America/Los_Angeles")
	wantCompleted(t, m, 2, "last", "first")
	for _, e := range entriesOf(m) {
		if e["day"] != "2031-03-10" {
			t.Fatalf("day = %v", e)
		}
	}
	if m["tz"] != "America/Los_Angeles" || m["timezone_note"] != nil {
		t.Fatalf("zone = %v", m)
	}
	tz := "America/Los_Angeles"
	w.owner.Timezone = &tz
	if m := meCompletedOK(t, w, w.owner, day); m["tz"] != tz || entriesOf(m)[0]["day"] != "2031-03-10" {
		t.Fatalf("the stored zone = %v", m)
	}
	w.owner.Timezone = nil
	if m := meCompletedOK(t, w, w.owner, day); m["tz"] != "UTC" || m["timezone_note"] == nil {
		t.Fatalf("the default zone = %v", m)
	}
}

func TestMeCompletedStoreErrorIs500(t *testing.T) {
	t.Parallel()
	w := newAgendaWorld(t, "tasks")
	meCompletedOK(t, w, w.owner, agendaWindow)
	if _, err := w.srv.store.DB().Exec(`ALTER TABLE status_transitions RENAME COLUMN to_status TO to_status_renamed`); err != nil {
		t.Fatal(err)
	}
	for _, limit := range []string{"0", "5"} {
		if rr := meCompletedGet(t, w, w.owner, agendaWindow+"&limit="+limit); rr.Code != http.StatusInternalServerError {
			t.Fatalf("limit %s: %d %s, want 500", limit, rr.Code, rr.Body.String())
		}
	}
}

// Wherever the budget ends the read, events_truncated is set exactly when a
// workspace's requested events were not read.
func TestMeAgendaBudgetSetsEventsTruncated(t *testing.T) {
	t.Parallel()
	const n = 2
	w := newAgendaWorld(t, "tasks")
	for _, world := range meCompletedWorlds(t, w, n) {
		it := meCompletedItem(t, world, "tasks", "Done", "2031-03-10T09:00:00Z")
		meAgendaExec(t, w, `UPDATE items SET created_at = ? WHERE id = ?`, "2031-03-10T08:00:00Z", it.ID)
	}
	for _, tc := range []struct {
		include string
		events  int
	}{{"", n}, {"&include=completed", n}, {"&include=created,completed", 2 * n}, {"&include=", 0}} {
		cut, whole := 0, 0
		// Up to the first read the budget does not cut.
		for reads := 1; reads <= 40 && whole == 0; reads++ {
			w.srv.agendaClock = clockPassingAt(meAgendaNow, reads, agendaBudget+time.Nanosecond)
			m := meAgendaOK(t, w, w.owner, agendaWindow+"&counts=omit"+tc.include)
			missing := len(entriesOf(m)) < tc.events
			if (m["events_truncated"] == true) != missing {
				t.Fatalf("include %q, clock passes after %d reads: events_truncated = %v with %d of %d events", tc.include, reads, m["events_truncated"], len(entriesOf(m)), tc.events)
			}
			if missing && m["truncated"] != true {
				t.Fatalf("include %q, reads %d: truncated = %v", tc.include, reads, m["truncated"])
			}
			if m["truncated"] == true {
				cut++
			} else {
				whole++
			}
		}
		if cut == 0 || whole == 0 {
			t.Fatalf("include %q: %d cut and %d whole reads, the sweep must cover both", tc.include, cut, whole)
		}
	}
	// Exactly at the budget has not passed it.
	w.srv.agendaClock = clockPassingAt(meAgendaNow, 1, agendaBudget)
	if m := meAgendaOK(t, w, w.owner, agendaWindow); m["events_truncated"] != nil || m["truncated"] != nil || len(entriesOf(m)) != n {
		t.Fatalf("at the budget: %v", m)
	}
}
