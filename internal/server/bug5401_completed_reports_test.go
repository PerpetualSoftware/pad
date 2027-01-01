package server

import (
	"net/http"
	"testing"
)

// A title edit on a task finished long ago is not a new completion, so the
// standup and the changelog leave it out. A task finished now is the control.
func TestCompletedReportsIgnoreALaterEdit(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)
	base := "/api/v1/workspaces/" + slug

	finish := func(title string) string {
		t.Helper()
		it := createItem(t, srv, slug, "tasks", map[string]any{"title": title, "fields": `{"status":"open"}`})
		if rr := doRequest(srv, "PATCH", base+"/items/"+it.Slug, map[string]any{"fields_patch": map[string]any{"status": "done"}}); rr.Code != http.StatusOK {
			t.Fatalf("finish %s: %d %s", title, rr.Code, rr.Body.String())
		}
		return it.ID
	}
	oldID := finish("Finished long ago")
	finish("Finished now")
	backdateItemCompletion(t, srv, oldID, 10)
	if rr := doRequest(srv, "PATCH", base+"/items/"+oldID, map[string]any{"title": "Finished long ago, renamed"}); rr.Code != http.StatusOK {
		t.Fatalf("rename: %d %s", rr.Code, rr.Body.String())
	}

	var standup StandupResponse
	rr := doRequest(srv, "GET", base+"/standup?days=1", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("standup: %d %s", rr.Code, rr.Body.String())
	}
	parseJSON(t, rr, &standup)
	if len(standup.Completed) != 1 || standup.Completed[0].Title != "Finished now" {
		t.Errorf("standup completed = %+v, want only the task finished now", standup.Completed)
	}

	var changelog ChangelogResponse
	rr = doRequest(srv, "GET", base+"/changelog?days=7", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("changelog: %d %s", rr.Code, rr.Body.String())
	}
	parseJSON(t, rr, &changelog)
	if changelog.Total != 1 || len(changelog.Groups) != 1 || changelog.Groups[0].Items[0].Title != "Finished now" {
		t.Errorf("changelog = %+v, want only the task finished now", changelog)
	}
}
