package store

import (
	"fmt"
	"sort"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func TestAgendaCreatedCompletedScope(t *testing.T) {
	f := newSchedFixture(t)
	from, to := rt("2031-03-10T00:00:00Z"), rt("2031-03-11T00:00:00Z")
	schema := `{"fields":[{"key":"status","type":"select","options":["open","shipped","discarded"],"terminal_options":["shipped","discarded"],"abandoned_options":["discarded"]}]}`
	f.exec(t, `UPDATE collections SET schema = ? WHERE id = ?`, schema, f.item.CollectionID)
	hidden := createTestCollection(t, f.s, f.ws.ID, "Hidden")
	var visible *models.Item
	for n, name := range []string{"visible", "abandoned", "moved", "deleted", "upper boundary"} {
		it := createTestItem(t, f.s, f.ws.ID, f.item.CollectionID, name, "")
		f.exec(t, `UPDATE items SET created_at = ? WHERE id = ?`, from.Add(time.Hour).Format(time.RFC3339), it.ID)
		status := "shipped"
		if name == "abandoned" {
			status = "discarded"
		}
		for j := 0; j < 2; j++ {
			at := from.Add(time.Duration(j+2) * time.Hour)
			if name == "upper boundary" {
				at = to.Add(time.Duration(j) * time.Hour)
			}
			f.exec(t, `INSERT INTO status_transitions (id,item_id,workspace_id,collection_id,field_key,from_status,to_status,created_at) VALUES (?,?,?,?,'status','open',?,?)`, fmt.Sprintf("event-%d-%d", n, j), it.ID, f.ws.ID, it.CollectionID, status, at.Format(time.RFC3339))
		}
		if name == "moved" {
			f.exec(t, `UPDATE items SET collection_id = ? WHERE id = ?`, hidden.ID, it.ID)
		}
		if name == "deleted" {
			f.exec(t, `UPDATE items SET deleted_at = ? WHERE id = ?`, from.Format(time.RFC3339), it.ID)
		}
		if name == "visible" {
			visible = it
		}
	}
	scope := PendingReminderScope{CollectionIDs: []string{}, ItemIDs: []string{visible.ID}}
	created, err := f.s.ListCreatedForAgenda(f.ws.ID, scope, from, to, 501)
	if err != nil || len(created) != 1 || created[0].ItemRef != visible.Ref || !created[0].At.Equal(from.Add(time.Hour)) {
		t.Fatalf("created = %v %v", created, err)
	}
	scope = PendingReminderScope{CollectionIDs: []string{f.item.CollectionID}}
	completed, err := f.s.ListCompletedForAgenda(f.ws.ID, scope, from, to, 501)
	if err != nil || len(completed) != 1 || completed[0].ItemRef != visible.Ref || !completed[0].At.Equal(from.Add(3*time.Hour)) {
		t.Fatalf("completed = %v %v", completed, err)
	}
	for _, read := range []func(string, PendingReminderScope, time.Time, time.Time, int) ([]AgendaItemEvent, error){f.s.ListCreatedForAgenda, f.s.ListCompletedForAgenda} {
		if got, err := read(f.ws.ID, PendingReminderScope{CollectionIDs: []string{}}, from, to, 501); err != nil || len(got) != 0 {
			t.Fatalf("empty scope = %v %v", got, err)
		}
		if got, err := read(f.ws.ID, scope, from, to, 1); err != nil || len(got) != 1 {
			t.Fatalf("SQL limit = %v %v", got, err)
		}
	}
	for _, tc := range []struct {
		name string
		at   time.Time
		read func(string, PendingReminderScope, time.Time, time.Time, int) ([]AgendaItemEvent, error)
	}{
		{"created", from.Add(time.Hour), f.s.ListCreatedForAgenda},
		{"completed", from.Add(3 * time.Hour), f.s.ListCompletedForAgenda},
	} {
		scoped := PendingReminderScope{CollectionIDs: []string{}, ItemIDs: []string{visible.ID}}
		if got, err := tc.read(f.ws.ID, scoped, tc.at.Add(500*time.Millisecond), to, 501); err != nil || len(got) != 0 {
			t.Fatalf("%s fractional from = %v %v", tc.name, got, err)
		}
		if got, err := tc.read(f.ws.ID, scoped, from, tc.at.Add(500*time.Millisecond), 501); err != nil || len(got) != 1 || !got[0].At.Equal(tc.at) {
			t.Fatalf("%s fractional to = %v %v", tc.name, got, err)
		}
	}

}

// Hidden rows that sort first must not use up the SQL limit: scope is applied
// before ORDER BY and LIMIT, so the one visible row is still returned.
func TestAgendaEventsScopeBeforeLimit(t *testing.T) {
	f := newSchedFixture(t)
	from, to := rt("2031-03-10T00:00:00Z"), rt("2031-03-11T00:00:00Z")
	hidden := createTestCollection(t, f.s, f.ws.ID, "Hidden")
	mk := func(collectionID, name string, at time.Time, n int) *models.Item {
		it := createTestItem(t, f.s, f.ws.ID, collectionID, name, "")
		f.exec(t, `UPDATE items SET created_at = ? WHERE id = ?`, at.Format(time.RFC3339), it.ID)
		f.exec(t, `INSERT INTO status_transitions (id,item_id,workspace_id,collection_id,field_key,from_status,to_status,created_at) VALUES (?,?,?,?,'status','open','done',?)`, fmt.Sprintf("scope-%s-%d", name, n), it.ID, f.ws.ID, collectionID, at.Format(time.RFC3339))
		return it
	}
	for i := 0; i < 5; i++ {
		mk(hidden.ID, fmt.Sprintf("hidden %d", i), from.Add(time.Duration(i+1)*time.Minute), i)
	}
	visible := mk(f.item.CollectionID, "visible", from.Add(time.Hour), 0)
	scope := PendingReminderScope{CollectionIDs: []string{f.item.CollectionID}}
	for name, read := range map[string]func(string, PendingReminderScope, time.Time, time.Time, int) ([]AgendaItemEvent, error){
		"created": f.s.ListCreatedForAgenda, "completed": f.s.ListCompletedForAgenda,
	} {
		got, err := read(f.ws.ID, scope, from, to, 1)
		if err != nil || len(got) != 1 || got[0].ItemRef != visible.Ref {
			t.Fatalf("%s: limit 1 = %v %v, want only %s", name, got, err, visible.Ref)
		}
	}
}

// The count and the newest-first list read the same completions as
// ListCompletedForAgenda, whatever the scope and the window.
func TestAgendaCompletedCountMatchesTheList(t *testing.T) {
	f := newSchedFixture(t)
	from, to := rt("2031-03-10T00:00:00Z"), rt("2031-03-11T00:00:00Z")
	tasks := f.item.CollectionID
	schema := `{"fields":[{"key":"status","type":"select","options":["open","done","discarded"],"terminal_options":["done","discarded"],"abandoned_options":["discarded"]}]}`
	f.exec(t, `UPDATE collections SET schema = ? WHERE id = ?`, schema, tasks)
	hidden := createTestCollection(t, f.s, f.ws.ID, "Hidden")
	n := 0
	turn := func(it *models.Item, status string, at time.Time) {
		n++
		f.exec(t, `INSERT INTO status_transitions (id,item_id,workspace_id,collection_id,field_key,from_status,to_status,created_at) VALUES (?,?,?,?,'status','open',?,?)`, fmt.Sprintf("count-%03d", n), it.ID, f.ws.ID, it.CollectionID, status, at.Format(time.RFC3339))
	}
	mk := func(collectionID, title, status string, at time.Time) *models.Item {
		it := createTestItem(t, f.s, f.ws.ID, collectionID, title, "")
		turn(it, status, at)
		return it
	}
	// Twelve in one second, so refs 2 to 13 tie and sort byte-wise.
	for i := 0; i < 12; i++ {
		mk(tasks, fmt.Sprintf("tied %d", i), "done", from.Add(3*time.Hour))
	}
	again := mk(tasks, "again", "done", from.Add(time.Hour))
	turn(again, "done", from.Add(5*time.Hour))
	noNumber := mk(tasks, "no number", "done", from.Add(3*time.Hour))
	f.exec(t, `UPDATE items SET item_number = NULL WHERE id = ?`, noNumber.ID)
	mk(tasks, "discarded", "discarded", from.Add(time.Hour))
	mk(tasks, "first instant", "done", from)
	mk(tasks, "end instant", "done", to)
	gone := mk(tasks, "deleted", "done", from.Add(time.Hour))
	f.exec(t, `UPDATE items SET deleted_at = ? WHERE id = ?`, from.Format(time.RFC3339), gone.ID)
	secret := mk(hidden.ID, "secret", "done", from.Add(4*time.Hour))

	for _, tc := range []struct {
		name     string
		scope    PendingReminderScope
		from, to time.Time
		want     int
	}{
		{"unrestricted", PendingReminderScope{}, from, to, 16},
		{"one collection", PendingReminderScope{CollectionIDs: []string{tasks}}, from, to, 15},
		{"item grant", PendingReminderScope{CollectionIDs: []string{}, ItemIDs: []string{secret.ID}}, from, to, 1},
		{"collection and item", PendingReminderScope{CollectionIDs: []string{tasks}, ItemIDs: []string{secret.ID}}, from, to, 16},
		{"nothing", PendingReminderScope{CollectionIDs: []string{}}, from, to, 0},
		{"fractional from", PendingReminderScope{}, from.Add(500 * time.Millisecond), to, 15},
		{"fractional to", PendingReminderScope{}, from, to.Add(500 * time.Millisecond), 17},
		{"empty window", PendingReminderScope{}, to.Add(time.Hour), to.Add(2 * time.Hour), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			list, err := f.s.ListCompletedForAgenda(f.ws.ID, tc.scope, tc.from, tc.to, 1000)
			if err != nil || len(list) != tc.want {
				t.Fatalf("list = %d %v, want %d", len(list), err, tc.want)
			}
			if got, err := f.s.CountCompletedForAgenda(f.ws.ID, tc.scope, tc.from, tc.to); err != nil || got != len(list) {
				t.Fatalf("count = %d %v, want %d", got, err, len(list))
			}
			want := append([]AgendaItemEvent(nil), list...)
			sort.Slice(want, func(i, j int) bool {
				if !want[i].At.Equal(want[j].At) {
					return want[i].At.After(want[j].At)
				}
				return want[i].ItemRef < want[j].ItemRef
			})
			for _, limit := range []int{1, 5, 1000} {
				got, err := f.s.ListNewestCompletedForAgenda(f.ws.ID, tc.scope, tc.from, tc.to, limit)
				if expect := want[:min(limit, len(want))]; err != nil || fmt.Sprint(got) != fmt.Sprint(expect) {
					t.Fatalf("newest %d = %v %v, want %v", limit, got, err, expect)
				}
			}
		})
	}
}
