package server

import (
	"net/http"
	"reflect"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// The web history feed never shows a version's body, so it asks for
// summary=true (TASK-5405). Only the body may differ from the default answer.
func TestTimelineSummary_LeavesOutOnlyVersionBodies(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	ws := createTestWorkspaceViaAPI(t, srv)
	rr := doRequest(srv, "POST", "/api/v1/workspaces/"+ws+"/collections/tasks/items",
		map[string]any{"title": "Long history", "content": "first body\nsecond line\n"})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", rr.Code, rr.Body.String())
	}
	var item models.Item
	parseJSON(t, rr, &item)

	full := fetchTimeline(t, srv, ws, item.Slug, "limit=50")
	summary := fetchTimeline(t, srv, ws, item.Slug, "limit=50&summary=true")

	bodies := 0
	for i := range full.Entries {
		if v := full.Entries[i].Version; v != nil {
			if v.Content != "" {
				bodies++
			}
			v.Content, v.IsDiff = "", false
		}
	}
	if bodies == 0 {
		t.Fatal("the default timeline carries no version body")
	}
	if !reflect.DeepEqual(full, summary) {
		t.Fatalf("summary differs in more than the bodies:\nfull without bodies %+v\nsummary %+v", full, summary)
	}
}
