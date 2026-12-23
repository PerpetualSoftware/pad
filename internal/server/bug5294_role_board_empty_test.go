package server

import (
	"encoding/json"
	"net/http"
	"testing"
)

// BUG-5294: with no roles and no items to show, the role board answered
// {"lanes": null}, and the page crashed calling a list method on it. The
// value is compared as raw JSON because decoding into a slice reads null
// and [] alike.
func TestBUG5294_EmptyRoleBoardAnswersAnEmptyList(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	user, tok := loginTestUserAs(t, srv, "rb5294@example.test", "RB 5294", "pw-5294-abcdefgh")

	rawLanes := func(t *testing.T, path string) string {
		t.Helper()
		rr := doRequestWithCookie(srv, http.MethodGet, path, nil, tok)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET %s: %d %s", path, rr.Code, rr.Body.String())
		}
		var body map[string]json.RawMessage
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode %s: %v", rr.Body.String(), err)
		}
		return string(body["lanes"])
	}
	requireNoRoles := func(t *testing.T, workspaceID string) {
		t.Helper()
		roles, err := srv.store.ListAgentRoles(workspaceID)
		if err != nil {
			t.Fatalf("ListAgentRoles: %v", err)
		}
		if len(roles) != 0 {
			t.Fatalf("precondition: the workspace has %d roles, want none", len(roles))
		}
	}

	t.Run("no roles and no items", func(t *testing.T) {
		ws := mustCreateOwnedWorkspace(t, srv, "RB Empty 5294", user)
		requireNoRoles(t, ws.ID)
		if got := rawLanes(t, "/api/v1/workspaces/"+ws.Slug+"/roles/board"); got != "[]" {
			t.Errorf("lanes = %s, want []", got)
		}
	})

	t.Run("the assignee filter leaves no items", func(t *testing.T) {
		ws := mustCreateOwnedWorkspace(t, srv, "RB Filtered 5294", user)
		requireNoRoles(t, ws.ID)
		mustItem(t, srv, ws.ID, mustCollection(t, srv, ws.ID, "Tasks").ID, "nobody's item")
		path := "/api/v1/workspaces/" + ws.Slug + "/roles/board"

		// Control: without the filter the item is on the board.
		var lanes []json.RawMessage
		if err := json.Unmarshal([]byte(rawLanes(t, path)), &lanes); err != nil || len(lanes) != 1 {
			t.Fatalf("control: %d lanes (err %v), want the unassigned lane", len(lanes), err)
		}
		if got := rawLanes(t, path+"?assigned_user_id="+user.ID); got != "[]" {
			t.Errorf("lanes = %s, want []", got)
		}
	})
}
