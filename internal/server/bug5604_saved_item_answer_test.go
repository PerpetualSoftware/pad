package server

import (
	"net/http"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// BUG-5604: the links read runs after the create has committed and only
// decorates the response, so its failure must not answer the create with an
// error: a client that retried would store the item twice.
func TestBUG5604_CreateAnswersSavedItemWhenLinkReadFails(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)
	// The create reads item_links before its commit too (the sort order edge),
	// so only a column the response read needs is broken, not the table.
	if _, err := srv.store.DB().Exec(`ALTER TABLE item_links RENAME COLUMN created_by TO created_by_bug5604`); err != nil {
		t.Fatalf("break the links read: %v", err)
	}
	if _, err := srv.store.GetItemLinks("any"); err == nil {
		t.Fatal("the links read still works, so the fault is not in place")
	}

	const title = "Saved without its links"
	rr := doRequest(srv, "POST", "/api/v1/workspaces/"+slug+"/collections/tasks/items", map[string]interface{}{"title": title})

	var stored int
	if err := srv.store.DB().QueryRow(`SELECT COUNT(*) FROM items WHERE title = '` + title + `'`).Scan(&stored); err != nil {
		t.Fatalf("count stored items: %v", err)
	}
	if stored != 1 {
		t.Errorf("stored items titled %q = %d, want 1", title, stored)
	}
	if rr.Code != http.StatusCreated {
		t.Fatalf("create: status = %d with %d stored, want 201: %s", rr.Code, stored, rr.Body.String())
	}
	var item models.Item
	parseJSON(t, rr, &item)
	if item.Ref == "" || item.Title != title {
		t.Errorf("answer ref = %q, title = %q, want a ref and %q", item.Ref, item.Title, title)
	}
}
