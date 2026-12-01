package server

import (
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func TestItemRefAliasesHTTPPrefixChange(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)
	base := "/api/v1/workspaces/" + slug
	rr := doRequest(srv, "POST", base+"/collections", map[string]any{"name": "Alias tasks", "prefix": "ALIA"})
	if rr.Code != 201 {
		t.Fatalf("collection: %d %s", rr.Code, rr.Body.String())
	}
	var col models.Collection
	parseJSON(t, rr, &col)
	var items []models.Item
	for _, title := range []string{"Original", "Bystander"} {
		rr = doRequest(srv, "POST", base+"/collections/"+col.Slug+"/items", map[string]any{"title": title})
		if rr.Code != 201 {
			t.Fatalf("item: %d %s", rr.Code, rr.Body.String())
		}
		var it models.Item
		parseJSON(t, rr, &it)
		items = append(items, it)
	}
	rr = doRequest(srv, "PATCH", base+"/collections/"+col.Slug, map[string]any{"prefix": "WORK"})
	if rr.Code != 200 {
		t.Fatalf("rename: %d %s", rr.Code, rr.Body.String())
	}
	rr = doRequest(srv, "GET", base+"/items/"+items[0].Ref, nil)
	if rr.Code != 200 {
		t.Errorf("old ref GET: %d %s", rr.Code, rr.Body.String())
	} else {
		var got models.Item
		parseJSON(t, rr, &got)
		if got.ID != items[0].ID {
			t.Errorf("GET resolved %s", got.ID)
		}
	}
	rr = doRequest(srv, "POST", base+"/items/"+items[0].Ref+"/comments", map[string]any{"body": "Via old ref"})
	if rr.Code != 201 {
		t.Errorf("old ref comment: %d %s", rr.Code, rr.Body.String())
	}
	for i, it := range items {
		comments, err := srv.store.ListComments(it.ID)
		if err != nil {
			t.Fatal(err)
		}
		want := 1 - i
		if len(comments) != want {
			t.Errorf("item %s comments=%d want %d", it.ID, len(comments), want)
		}
	}
}
