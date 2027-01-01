package server

import (
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func TestStandupKeepsAnOlderCompletionFromASecondCollection(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	rr := doRequest(srv, "POST", "/api/v1/workspaces/"+slug+"/collections", map[string]interface{}{
		"name":   "Ships",
		"slug":   "ships",
		"prefix": "SHIP",
		"schema": `{"fields":[{"key":"status","type":"select","options":["open","done"],"terminal_options":["done"],"default":"open"}]}`,
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create ships collection: expected 201, got %d: %s", rr.Code, rr.Body.String())
	}

	// Both work collections must share the query group to reproduce starvation.
	for _, collSlug := range []string{"tasks", "ships"} {
		rr = doRequest(srv, "GET", "/api/v1/workspaces/"+slug+"/collections/"+collSlug, nil)
		if rr.Code != http.StatusOK {
			t.Fatalf("get %s collection: expected 200, got %d: %s", collSlug, rr.Code, rr.Body.String())
		}
		var coll models.Collection
		parseJSON(t, rr, &coll)
		field, values := models.CollectionCompletedWorkValues(coll.Schema, coll.Settings)
		if field != "status" || !slices.Contains(values, "done") || !models.CollectionTracksWorkJSON(coll.Settings) {
			t.Fatalf("%s must track work in the (status, done) group: field=%q values=%v settings=%s", collSlug, field, values, coll.Settings)
		}
	}

	for i := 0; i < 21; i++ {
		createItem(t, srv, slug, "tasks", map[string]interface{}{
			"title":  fmt.Sprintf("Fresh task %d", i),
			"fields": `{"status":"done"}`,
		})
	}
	older := createItem(t, srv, slug, "ships", map[string]interface{}{
		"title":  "Older completion in another collection",
		"fields": `{"status":"done"}`,
	})
	backdateItemCompletion(t, srv, older.ID, 2)

	rr = doRequest(srv, "GET", "/api/v1/workspaces/"+slug+"/standup?days=7", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("standup: expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	var resp StandupResponse
	parseJSON(t, rr, &resp)
	if len(resp.Completed) != 22 {
		t.Errorf("expected all 22 completions, got %d", len(resp.Completed))
	}
	for _, item := range resp.Completed {
		if item.Ref == older.Ref {
			return
		}
	}
	t.Errorf("missing older completion %s from the second collection", older.Ref)
}

func TestStandupPagingStopsAtTheCutoff(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)

	fresh := make(map[string]bool)
	for i := 0; i < 21; i++ {
		item := createItem(t, srv, slug, "tasks", map[string]interface{}{
			"title":  fmt.Sprintf("Fresh task %d", i),
			"fields": `{"status":"done"}`,
		})
		fresh[item.Ref] = true
	}
	for i := 0; i < 3; i++ {
		item := createItem(t, srv, slug, "tasks", map[string]interface{}{
			"title":  fmt.Sprintf("Old task %d", i),
			"fields": `{"status":"done"}`,
		})
		backdateItemCompletion(t, srv, item.ID, 10)
	}

	rr := doRequest(srv, "GET", "/api/v1/workspaces/"+slug+"/standup?days=7", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("standup: expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	var resp StandupResponse
	parseJSON(t, rr, &resp)
	if len(resp.Completed) != 21 {
		t.Errorf("expected exactly 21 fresh completions, got %d", len(resp.Completed))
	}
	for _, item := range resp.Completed {
		if !fresh[item.Ref] {
			t.Errorf("unexpected or duplicate completed item %s", item.Ref)
		}
		delete(fresh, item.Ref)
	}
	if len(fresh) != 0 {
		t.Errorf("missing fresh completions: %v", fresh)
	}
}
