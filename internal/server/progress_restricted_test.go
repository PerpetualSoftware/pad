package server

import (
	"net/http"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// TASK-5404: a restricted caller's progress counts only the children they may
// see, and a failed child read fails the request instead of answering with
// totals that include the hidden ones.
func TestChildProgressRestrictedCallerNeverSeesHiddenTotals(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)
	ws, err := srv.store.GetWorkspaceBySlug(slug)
	if err != nil || ws == nil {
		t.Fatalf("GetWorkspaceBySlug: %v", err)
	}
	plan := createItem(t, srv, slug, "plans", map[string]any{"title": "Plan", "fields": `{"status":"active"}`})
	for _, coll := range []string{"tasks", "ideas"} {
		child := createItem(t, srv, slug, coll, map[string]any{"title": "Child in " + coll})
		rr := doRequest(srv, "POST", "/api/v1/workspaces/"+slug+"/items/"+child.Slug+"/links", map[string]any{
			"target_id": plan.ID,
			"link_type": models.ItemLinkTypeParent,
		})
		if rr.Code != http.StatusCreated {
			t.Fatalf("link %s child: %d %s", coll, rr.Code, rr.Body.String())
		}
	}

	owner, err := srv.store.CreateUser(models.UserCreate{Email: "owner-5404@example.com", Name: "Owner", Username: "owner-5404", Password: "pw-test-12345"})
	if err != nil {
		t.Fatalf("CreateUser owner: %v", err)
	}
	guest, err := srv.store.CreateUser(models.UserCreate{Email: "guest-5404@example.com", Name: "Guest", Username: "guest-5404", Password: "pw-test-12345"})
	if err != nil {
		t.Fatalf("CreateUser guest: %v", err)
	}
	// The guest may see plans and tasks, not ideas.
	for _, cs := range []string{"plans", "tasks"} {
		coll, err := srv.store.GetCollectionBySlug(ws.ID, cs)
		if err != nil || coll == nil {
			t.Fatalf("GetCollectionBySlug %s: %v", cs, err)
		}
		if _, err := srv.store.CreateCollectionGrant(ws.ID, coll.ID, guest.ID, "view", owner.ID); err != nil {
			t.Fatalf("CreateCollectionGrant %s: %v", cs, err)
		}
	}
	token, err := srv.store.CreateSession(guest.ID, "go-test", "192.0.2.1", "go-test", 24*time.Hour)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	path := "/api/v1/workspaces/" + slug + "/collections/plans/child-progress"

	rr := doRequestWithCookie(srv, "GET", path, nil, token)
	if rr.Code != http.StatusOK {
		t.Fatalf("child-progress: %d %s", rr.Code, rr.Body.String())
	}
	var rows []struct {
		ItemID string `json:"item_id"`
		Total  int    `json:"total"`
	}
	parseJSON(t, rr, &rows)
	if len(rows) != 1 || rows[0].ItemID != plan.ID || rows[0].Total != 1 {
		t.Fatalf("child-progress = %+v, want one row for the plan with total 1", rows)
	}

	// The child read joins agent_roles; the totals query and the access checks
	// do not, so only the child read meets this fault.
	breakTable(t, srv, "agent_roles")
	rr = doRequestWithCookie(srv, "GET", path, nil, token)
	if rr.Code != http.StatusInternalServerError {
		t.Fatalf("child-progress during a child-read fault: %d %s, want 500", rr.Code, rr.Body.String())
	}
}
