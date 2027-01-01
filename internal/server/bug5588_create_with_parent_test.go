package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// BUG-5588: the item, its parent link and the idempotency key commit in one
// transaction. A create whose link cannot be written leaves nothing behind, so
// the retry with the same key creates the item under its parent instead of
// replaying one that has none.
func TestBUG5588_CreateWithAParentIsAllOrNothing(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)
	path := "/api/v1/workspaces/" + slug + "/collections/tasks/items"
	ws, err := srv.store.GetWorkspaceBySlug(slug)
	if err != nil || ws == nil {
		t.Fatalf("workspace: %v", err)
	}
	titled := func(title string) int {
		t.Helper()
		items, err := srv.store.ListItems(ws.ID, models.ItemListParams{})
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, it := range items {
			if it.Title == title {
				n++
			}
		}
		return n
	}

	rr := doRequest(srv, "POST", path, map[string]any{"title": "Parent", "fields": `{"status":"open"}`})
	var parent models.Item
	_ = json.Unmarshal(rr.Body.Bytes(), &parent)
	if rr.Code != http.StatusCreated || parent.ID == "" {
		t.Fatalf("create parent: %d %s", rr.Code, rr.Body.String())
	}

	const title = "Keyed child"
	body := map[string]any{"title": title, "fields": map[string]any{"status": "open", "parent": parent.ID}}
	post := func() (int, models.Item, bool) {
		t.Helper()
		rr := doRequestWithHeaders(srv, "POST", path, body, map[string]string{"Idempotency-Key": "p-1"})
		var it models.Item
		_ = json.Unmarshal(rr.Body.Bytes(), &it)
		return rr.Code, it, rr.Header().Get("Idempotent-Replayed") == "true"
	}

	if _, err := srv.store.DB().Exec(`CREATE TRIGGER bug5588_refuse_parent_link BEFORE INSERT ON item_links
		WHEN NEW.link_type = 'parent' BEGIN SELECT RAISE(ABORT, 'parent link refused'); END`); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := post(); code < 500 {
		t.Errorf("create whose parent link fails: %d, want 5xx", code)
	}
	if n := titled(title); n != 0 {
		t.Errorf("%d items left behind by the failed create, want 0", n)
	}
	if _, err := srv.store.DB().Exec(`DROP TRIGGER bug5588_refuse_parent_link`); err != nil {
		t.Fatal(err)
	}

	code, created, replayed := post()
	if code != http.StatusCreated || created.ID == "" || replayed {
		t.Fatalf("retry with the same key: %d id=%q replayed=%v, want a fresh 201", code, created.ID, replayed)
	}
	link, err := srv.store.GetParentForItem(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if link == nil || link.TargetID != parent.ID {
		t.Fatalf("parent link = %+v, want target %s", link, parent.ID)
	}

	code, again, replayed := post()
	if code != http.StatusCreated || again.ID != created.ID || !replayed {
		t.Errorf("third send: %d id=%q replayed=%v, want a replay of %s", code, again.ID, replayed, created.ID)
	}
	if n := titled(title); n != 1 {
		t.Errorf("%d items titled %q, want 1", n, title)
	}
}
