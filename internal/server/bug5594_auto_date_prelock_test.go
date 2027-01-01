package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// BUG-5594: a status update fills an empty end_date, but decided "empty" from
// a read made before the write lock. A date another request saved in between
// must be kept.
func TestBUG5594_AutoDateKeepsAConcurrentDate(t *testing.T) {
	t.Parallel()
	for name, force := range map[string]bool{"without force": false, "with force": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv := testServer(t)
			wsID, item := bug3831Item(t, srv)
			ws, err := srv.store.GetWorkspaceByID(wsID)
			if err != nil || ws == nil {
				t.Fatalf("load workspace: %v", err)
			}
			url := "/api/v1/workspaces/" + ws.Slug + "/items/" + item.Slug

			fired := 0
			srv.afterItemPreRead = func(string) {
				fired++
				srv.afterItemPreRead = nil // the second request must not re-enter
				rr := doRequest(srv, "PATCH", url, map[string]any{
					"fields_patch": map[string]any{"end_date": "2026-01-02"},
				})
				if rr.Code != http.StatusOK {
					t.Errorf("concurrent date write: expected 200, got %d: %s", rr.Code, rr.Body.String())
				}
			}

			body := map[string]any{"fields_patch": map[string]any{"status": "completed"}}
			if force {
				body["force"] = true
			}
			rr := doRequest(srv, "PATCH", url, body)
			if rr.Code != http.StatusOK {
				t.Fatalf("status update: expected 200, got %d: %s", rr.Code, rr.Body.String())
			}
			if fired != 1 {
				t.Fatalf("hook fired %d times, want 1", fired)
			}

			var updated models.Item
			parseJSON(t, rr, &updated)
			var fields map[string]any
			if err := json.Unmarshal([]byte(updated.Fields), &fields); err != nil {
				t.Fatalf("decode fields: %v", err)
			}
			if fields["status"] != "completed" {
				t.Errorf("status = %v, want completed", fields["status"])
			}
			if fields["end_date"] != "2026-01-02" {
				t.Errorf("end_date = %v, want the concurrently saved 2026-01-02", fields["end_date"])
			}
		})
	}
}
