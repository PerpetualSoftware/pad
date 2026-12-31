package server

import (
	"net/http"
	"testing"
)

// An archived item releases its unique_scope value, so restoring it must be
// refused while another live item holds that value (BUG-5410).
func TestRestoreItem_RefusesATakenUniqueValue(t *testing.T) {
	t.Parallel()
	bothBackends(t, func(t *testing.T, srv *Server) {
		slug := createWSWithCollections(t, srv)
		bug3812Collection(t, srv, slug)
		items := "/api/v1/workspaces/" + slug + "/items/"
		archive := func(ref string) {
			t.Helper()
			if rr := doRequest(srv, "DELETE", items+ref, nil); rr.Code != http.StatusNoContent && rr.Code != http.StatusOK {
				t.Fatalf("archive %s: %d %s", ref, rr.Code, rr.Body.String())
			}
		}
		oneHolder := func(after string) {
			t.Helper()
			if got := bug3812Holders(t, srv, slug, "X"); got != 1 {
				t.Errorf("after %s: %d live items hold X, want 1", after, got)
			}
		}

		a := createItem(t, srv, slug, "codes", map[string]any{"title": "A", "fields": `{"code":"X"}`})
		archive(a.Ref)
		b := createItem(t, srv, slug, "codes", map[string]any{"title": "B", "fields": `{"code":"X"}`})

		rr := doRequest(srv, "POST", items+a.Ref+"/restore", nil)
		var refused struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if rr.Code == http.StatusConflict {
			parseJSON(t, rr, &refused)
		}
		if rr.Code != http.StatusConflict || refused.Error.Code != "conflict" {
			t.Errorf("restore A while B holds X: %d %s; want 409 conflict", rr.Code, rr.Body.String())
		}
		oneHolder("the single restore")

		rr = doRequest(srv, "POST", items+"bulk", map[string]any{"ids": []string{a.ID}, "op": "restore"})
		if rr.Code != http.StatusOK {
			t.Fatalf("bulk restore: %d %s", rr.Code, rr.Body.String())
		}
		var bulk struct {
			Updated []struct {
				ID string `json:"id"`
			} `json:"updated"`
			Failed []struct {
				Code string `json:"code"`
			} `json:"failed"`
		}
		body := rr.Body.String()
		parseJSON(t, rr, &bulk)
		if len(bulk.Updated) != 0 || len(bulk.Failed) != 1 || bulk.Failed[0].Code != "conflict" {
			t.Errorf("bulk restore of A while B holds X: %s; want it failed with code conflict", body)
		}
		oneHolder("the bulk restore")

		archive(b.Ref)
		if rr := doRequest(srv, "POST", items+a.Ref+"/restore", nil); rr.Code != http.StatusOK {
			t.Errorf("restore A once X is free: %d %s; want 200", rr.Code, rr.Body.String())
		}
	})
}
