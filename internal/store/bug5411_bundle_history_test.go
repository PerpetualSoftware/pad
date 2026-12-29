package store

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// bundleRoundTrip exports a workspace, passes the bundle through JSON (and
// through edit, when given) and imports it under a new name.
func bundleRoundTrip(t *testing.T, s *Store, slug, name string, edit func(bundle map[string]any)) *models.Workspace {
	t.Helper()
	exp, err := s.ExportWorkspace(slug)
	if err != nil {
		t.Fatalf("export %s: %v", slug, err)
	}
	raw, err := json.Marshal(exp)
	if err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		var bundle map[string]any
		if err := json.Unmarshal(raw, &bundle); err != nil {
			t.Fatal(err)
		}
		edit(bundle)
		if raw, err = json.Marshal(bundle); err != nil {
			t.Fatal(err)
		}
	}
	var decoded models.WorkspaceExport
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	ws, err := s.ImportWorkspace(&decoded, name, "", "")
	if err != nil {
		t.Fatalf("import %s: %v", name, err)
	}
	return ws
}

func bundleCollection(t *testing.T, s *Store, workspaceID, slug string) *models.Collection {
	t.Helper()
	c, err := s.GetCollectionBySlug(workspaceID, slug)
	if err != nil || c == nil {
		t.Fatalf("collection %s: %v", slug, err)
	}
	return c
}

func bundleItemID(t *testing.T, s *Store, workspaceID, title string) string {
	t.Helper()
	var id string
	if err := s.db.QueryRow(s.q(`SELECT id FROM items WHERE workspace_id = ? AND title = ?`), workspaceID, title).Scan(&id); err != nil {
		t.Fatalf("item %q: %v", title, err)
	}
	return id
}

func wantItemNumber(t *testing.T, what string, it *models.Item, want int) {
	t.Helper()
	if it.ItemNumber == nil || *it.ItemNumber != want {
		got := "none"
		if it.ItemNumber != nil {
			got = fmt.Sprint(*it.ItemNumber)
		}
		t.Errorf("%s: item number %s, want %d", what, got, want)
	}
}

func TestBUG5411_ImportDoesNotReuseArchivedNumbers(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	src := createTestWorkspace(t, s, "Numbers")
	tasks := createTestCollection(t, s, src.ID, "Tasks")
	createTestItem(t, s, src.ID, tasks.ID, "Kept", "")
	archived := createTestItem(t, s, src.ID, tasks.ID, "Archived", "")
	if err := s.DeleteItem(archived.ID); err != nil {
		t.Fatal(err)
	}

	first := bundleRoundTrip(t, s, src.Slug, "Numbers first", nil)
	// Nothing in the first import holds number 2, so the second can learn it
	// only from the floor.
	second := bundleRoundTrip(t, s, first.Slug, "Numbers second", nil)

	wantItemNumber(t, "create after import", createTestItem(t, s, first.ID, bundleCollection(t, s, first.ID, tasks.Slug).ID, "New", ""), 3)
	secondTasks := bundleCollection(t, s, second.ID, tasks.Slug)
	wantItemNumber(t, "create after a second import", createTestItem(t, s, second.ID, secondTasks.ID, "New", ""), 3)

	// The app write path. The bundle now holds only item 1 and the floor 3.
	third := bundleRoundTrip(t, s, first.Slug, "Numbers third", func(b map[string]any) {
		b["items"] = b["items"].([]any)[:1]
	})
	thirdTasks := bundleCollection(t, s, third.ID, tasks.Slug)
	install := insertTestInstall(t, s, third.ID, "active", 1)
	s.mustExec(t, `UPDATE collections SET via_app = ? WHERE id = ?`, install, thirdTasks.ID)
	user, err := s.CreateUser(models.UserCreate{Email: "numbers@example.com", Name: "Numbers", Password: "correct-horse-battery-staple"})
	if err != nil {
		t.Fatal(err)
	}
	ftx, err := s.BeginFenced(context.Background(), FenceSpec{InstallID: install, WorkspaceID: third.ID, Epoch: 1, Companions: []string{thirdTasks.ID}})
	if err != nil {
		t.Fatal(err)
	}
	defer ftx.Rollback()
	if n, err := ftx.NextItemNumber(); err != nil || n != 4 {
		t.Errorf("fenced next item number: %d (%v), want 4", n, err)
	}
	it, err := ftx.CreateItem(FencedItemCreate{CollectionID: thirdTasks.ID, Title: "App item", Fields: `{"status":"open"}`, Actor: FencedActor{Kind: "user", UserID: user.ID}})
	if err != nil {
		t.Fatal(err)
	}
	wantItemNumber(t, "fenced create", it, 4)
}

func TestBUG5412_ImportKeepsCompletionTimes(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	src := createTestWorkspace(t, s, "History")
	tasks, err := s.CreateCollection(src.ID, models.CollectionCreate{Name: "Tasks",
		Schema: `{"fields":[{"key":"status","label":"Status","type":"select","options":["open","in-progress","done"],"default":"open","terminal_options":["done"]}]}`})
	if err != nil {
		t.Fatal(err)
	}
	item := createTestItem(t, s, src.ID, tasks.ID, "Finished long ago", "")
	for _, status := range []string{"in-progress", "done"} {
		if _, err := s.UpdateItem(item.ID, models.ItemUpdate{Fields: strPtr(`{"status":"` + status + `"}`)}); err != nil {
			t.Fatal(err)
		}
	}
	s.mustExec(t, `UPDATE items SET created_at = '2020-03-02T08:00:00Z' WHERE id = ?`, item.ID)
	s.mustExec(t, `UPDATE status_transitions SET created_at = '2020-03-02T08:00:00Z' WHERE item_id = ? AND from_status = ''`, item.ID)
	s.mustExec(t, `UPDATE status_transitions SET created_at = '2020-03-05T10:00:00Z' WHERE item_id = ? AND from_status <> ''`, item.ID)

	ws := bundleRoundTrip(t, s, src.Slug, "History copy", nil)
	coll := bundleCollection(t, s, ws.ID, tasks.Slug)
	rows, err := s.db.Query(s.q(`SELECT workspace_id, collection_id, field_key, from_status, to_status, created_at
		FROM status_transitions WHERE item_id = ? ORDER BY seq`), bundleItemID(t, s, ws.ID, item.Title))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got [][6]string
	for rows.Next() {
		var r [6]string
		if err := rows.Scan(&r[0], &r[1], &r[2], &r[3], &r[4], &r[5]); err != nil {
			t.Fatal(err)
		}
		got = append(got, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := [][6]string{
		{ws.ID, coll.ID, "status", "", "open", "2020-03-02T08:00:00Z"},
		{ws.ID, coll.ID, "status", "open", "in-progress", "2020-03-05T10:00:00Z"},
		{ws.ID, coll.ID, "status", "in-progress", "done", "2020-03-05T10:00:00Z"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("imported transitions:\n got %v\nwant %v", got, want)
	}

	rep, err := s.GetReport(ws.ID, ReportOptions{Window: "week", Now: time.Date(2020, 3, 6, 12, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	if b, ok := findBucket(rep.Buckets, "2020-03-05"); !ok || b.Completed != 1 || rep.Totals.Completed != 1 {
		t.Errorf("report: 2020-03-05 has %d completions (found %v), total %d, want 1 and 1", b.Completed, ok, rep.Totals.Completed)
	}
}

func TestBUG5413_ImportKeepsFormerRefs(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	src := createTestWorkspace(t, s, "Refs")
	work := aliasCollection(t, s, src.ID, "TASK")
	ideas := aliasCollection(t, s, src.ID, "IDEA")
	renamed := createTestItem(t, s, src.ID, work.ID, "Renamed", "")
	moved := createTestItem(t, s, src.ID, ideas.ID, "Moved", "")
	aliasRename(t, s, work, "WORK")
	if _, err := s.MoveItem(moved.ID, work.ID, `{}`); err != nil {
		t.Fatal(err)
	}
	// Leave the move log as the only record of the moved item's former ref.
	s.mustExec(t, `DELETE FROM item_ref_aliases WHERE item_id = ?`, moved.ID)
	createTestItem(t, s, src.ID, work.ID, "Note", "See [[TASK-1]].")
	assertAliasDoors(t, s, src.ID, "TASK", 1, renamed.ID)
	assertAliasDoors(t, s, src.ID, "IDEA", 2, moved.ID)

	ws := bundleRoundTrip(t, s, src.Slug, "Refs copy", nil)
	renamedID, movedID := bundleItemID(t, s, ws.ID, "Renamed"), bundleItemID(t, s, ws.ID, "Moved")
	assertAliasDoors(t, s, ws.ID, "TASK", 1, renamedID)
	assertAliasDoors(t, s, ws.ID, "WORK", 1, renamedID)
	assertAliasDoors(t, s, ws.ID, "IDEA", 2, movedID)
	assertAliasDoors(t, s, ws.ID, "WORK", 2, movedID)
	if n := s.countRows(t, `SELECT COUNT(*) FROM item_wiki_links WHERE source_item_id = ? AND target_item_id = ?`,
		bundleItemID(t, s, ws.ID, "Note"), renamedID); n != 1 {
		t.Errorf("the note has %d resolved links to the renamed item, want 1", n)
	}
}

func TestBUG5411_BundleWithoutHistoryMembers(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	src := createTestWorkspace(t, s, "Older")
	work := aliasCollection(t, s, src.ID, "TASK")
	createTestItem(t, s, src.ID, work.ID, "One", "")
	createTestItem(t, s, src.ID, work.ID, "Two", "")
	archived := createTestItem(t, s, src.ID, work.ID, "Archived", "")
	if err := s.DeleteItem(archived.ID); err != nil {
		t.Fatal(err)
	}
	aliasRename(t, s, work, "WORK")
	const history = `SELECT COUNT(*) FROM status_transitions WHERE workspace_id = ?`
	const aliases = `SELECT COUNT(*) FROM item_ref_aliases WHERE workspace_id = ?`

	older := bundleRoundTrip(t, s, src.Slug, "Older copy", func(b map[string]any) {
		delete(b["workspace"].(map[string]any), "last_item_number")
		delete(b, "status_transitions")
		for _, it := range b["items"].([]any) {
			delete(it.(map[string]any), "ref_aliases")
		}
	})
	if h, a := s.countRows(t, history, older.ID), s.countRows(t, aliases, older.ID); h != 0 || a != 0 {
		t.Errorf("older bundle: %d transitions and %d aliases, want none", h, a)
	}
	wantItemNumber(t, "create after an older bundle", createTestItem(t, s, older.ID, bundleCollection(t, s, older.ID, work.Slug).ID, "New", ""), 3)

	renumbered := bundleRoundTrip(t, s, src.Slug, "Renumbered copy", func(b map[string]any) {
		b["workspace"].(map[string]any)["last_item_number"] = 50
		for _, it := range b["items"].([]any) {
			it.(map[string]any)["item_number"] = 7
			it.(map[string]any)["ref_aliases"] = []any{map[string]any{"prefix": "TASK", "provenance": "prefix_change", "created_at": "2020-01-01T00:00:00Z"}}
		}
	})
	if a := s.countRows(t, aliases, renumbered.ID); a != 0 {
		t.Errorf("renumbered bundle: %d aliases, want none", a)
	}
	wantItemNumber(t, "create after a renumbering import", createTestItem(t, s, renumbered.ID, bundleCollection(t, s, renumbered.ID, work.Slug).ID, "New", ""), 3)
}
