package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func TestTASK5252_NewItemsOverHTTP(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSForTest(t, srv)
	base := "/api/v1/workspaces/" + slug + "/collections"
	const wantErrMsg = `settings.new_items must be "top" or "bottom"`

	// Capabilities advertise collection_new_items: true.
	capRR := doRequest(srv, "GET", "/api/v1/server/capabilities", nil)
	if capRR.Code != http.StatusOK {
		t.Fatalf("capabilities: %d %s", capRR.Code, capRR.Body.String())
	}
	var caps map[string]any
	if err := json.Unmarshal(capRR.Body.Bytes(), &caps); err != nil {
		t.Fatalf("decode capabilities: %v", err)
	}
	if got, ok := caps["collection_new_items"].(bool); !ok || !got {
		t.Fatalf("capabilities collection_new_items = %v, want true", caps["collection_new_items"])
	}

	// Create a collection with an existing setting so we can verify PATCH preserves it.
	rr := doRequest(srv, "POST", base, map[string]any{
		"name":     "Queue",
		"settings": map[string]any{"layout": "balanced"},
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rr.Code, rr.Body.String())
	}
	var coll models.Collection
	parseJSON(t, rr, &coll)

	// POST and PATCH refuse "middle" and null with 400 and the exact message.
	for _, badVal := range []any{"middle", nil} {
		for _, target := range []struct{ method, path string }{
			{"POST", base},
			{"PATCH", base + "/" + coll.Slug},
		} {
			body := map[string]any{
				"name":     "Bad",
				"settings": map[string]any{"new_items": badVal},
			}
			badRR := doRequest(srv, target.method, target.path, body)
			if badRR.Code != http.StatusBadRequest {
				t.Fatalf("%s with new_items=%v: status = %d, want 400 (%s)", target.method, badVal, badRR.Code, badRR.Body.String())
			}
			var errEnv struct {
				Error struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			parseJSON(t, badRR, &errEnv)
			if errEnv.Error.Message != wantErrMsg {
				t.Errorf("%s with new_items=%v: message = %q, want %q", target.method, badVal, errEnv.Error.Message, wantErrMsg)
			}
		}
	}

	// PATCH bottom keeps other settings keys.
	patchRR := doRequest(srv, "PATCH", base+"/"+coll.Slug, map[string]any{
		"settings": map[string]any{"new_items": "bottom"},
	})
	if patchRR.Code != http.StatusOK {
		t.Fatalf("patch bottom: %d %s", patchRR.Code, patchRR.Body.String())
	}
	parseJSON(t, patchRR, &coll)
	if got := models.CollectionNewItemsJSON(coll.Settings); got != models.NewItemsBottom {
		t.Fatalf("settings after PATCH bottom: %s", coll.Settings)
	}
	var stored map[string]any
	if err := json.Unmarshal([]byte(coll.Settings), &stored); err != nil {
		t.Fatalf("decode stored settings: %v", err)
	}
	if stored["layout"] != "balanced" {
		t.Fatalf("PATCH dropped layout: %s", coll.Settings)
	}

	// Create items and confirm the newest item lists last in manual order.
	itemsBase := "/api/v1/workspaces/" + slug + "/collections/" + coll.Slug + "/items"
	for _, title := range []string{"First", "Second", "Third"} {
		createRR := doRequest(srv, "POST", itemsBase, map[string]any{"title": title})
		if createRR.Code != http.StatusCreated {
			t.Fatalf("create item %q: %d %s", title, createRR.Code, createRR.Body.String())
		}
	}
	listRR := doRequest(srv, "GET", itemsBase+"?sort=sort_order:asc,created_at:asc,_id:asc", nil)
	if listRR.Code != http.StatusOK {
		t.Fatalf("list items: %d %s", listRR.Code, listRR.Body.String())
	}
	var listed []models.Item
	parseJSON(t, listRR, &listed)
	if len(listed) != 3 {
		t.Fatalf("len(listed) = %d, want 3", len(listed))
	}
	if listed[0].Title != "First" || listed[1].Title != "Second" || listed[2].Title != "Third" {
		t.Fatalf("manual order = [%s, %s, %s], want [First, Second, Third]", listed[0].Title, listed[1].Title, listed[2].Title)
	}
}
