package store

import (
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// TASK-5414. A reorder writes no indexed column, so it must leave the search
// index alone; an edit of any indexed column must still reach it.
func TestItemsFTSIsRewrittenOnlyForIndexedColumns(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	skipUnlessSQLite(t, s)

	ws, err := s.ImportWorkspace(ftsImportBundle("the numbatword lives here"), "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	item, err := s.GetItemBySlug(ws.ID, "first-doc")
	if err != nil || item == nil {
		t.Fatalf("imported item: %v, %v", item, err)
	}
	// Every write to an FTS5 index changes its _data shadow table.
	index := func() string {
		t.Helper()
		var dump string
		if err := s.db.QueryRow(`SELECT group_concat(id || ':' || hex(block)) FROM (SELECT id, block FROM items_fts_data ORDER BY id)`).Scan(&dump); err != nil {
			t.Fatal(err)
		}
		return dump
	}

	before := index()
	res, err := s.UpdateItemSortOrders(ws.ID, []ItemSortUpdate{{ItemID: item.ID, SortOrder: item.SortOrder + 7}}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || !res[0].Changed {
		t.Fatalf("the reorder changed nothing: %+v", res)
	}
	if index() != before {
		t.Error("a reorder rewrote the search index")
	}

	title, content, tags := "bilbyword", "platypusword", `["quollword"]`
	for word, update := range map[string]models.ItemUpdate{
		title:       {Title: &title},
		content:     {Content: &content},
		"quollword": {Tags: &tags},
	} {
		if _, err := s.UpdateItem(item.ID, update); err != nil {
			t.Fatal(err)
		}
		hits, err := s.SearchItems(ws.ID, word)
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 1 {
			t.Errorf("search %q after the edit: %d hits, want 1", word, len(hits))
		}
	}
	if err := ftsIntegrity(t, s); err != nil {
		t.Errorf("items_fts integrity-check after the edits: %v", err)
	}
}
