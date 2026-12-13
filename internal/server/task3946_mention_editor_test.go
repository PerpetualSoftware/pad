package server

import (
	"net/http"
	"testing"
)

// TestUpdateComment_AdminEditMentionIsFromTheEditor pins that platform admins
// can no longer edit another user's comment (refused 403 with no mentions
// created), and that when the comment author edits their own comment, added
// mentions are attributed to the editor and skip self-mentions.
func TestUpdateComment_AdminEditMentionIsFromTheEditor(t *testing.T) {
	t.Parallel()
	env := setupRBACEnv(t)
	st := env.srv.store
	env.srv.SetPushGateway(pushTestGateway)
	owner, err := st.GetUserByEmail("owner@test.com")
	if err != nil || owner == nil {
		t.Fatal("owner not found")
	}
	editor, err := st.GetUserByEmail("editor@test.com")
	if err != nil || editor == nil {
		t.Fatal("editor not found")
	}
	viewer, err := st.GetUserByEmail("viewer@test.com")
	if err != nil || viewer == nil {
		t.Fatal("viewer not found")
	}
	for i, tok := range []string{env.ownerToken, env.editorToken, env.viewerToken} {
		if rr := putDevice(env.srv, tok, "conn-"+string(rune('a'+i)), pushBody("fcm-"+string(rune('a'+i)))); rr.Code != http.StatusOK {
			t.Fatalf("register device %d: %d %s", i, rr.Code, rr.Body.String())
		}
	}

	rr := doRequestWithCookie(env.srv, "POST",
		"/api/v1/workspaces/"+env.wsSlug+"/collections/docs/items",
		map[string]any{"title": "Mentionable"}, env.ownerToken)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create item: %d %s", rr.Code, rr.Body.String())
	}
	var item map[string]any
	parseJSON(t, rr, &item)
	slug, _ := item["slug"].(string)
	rr = doRequestWithCookie(env.srv, "POST",
		"/api/v1/workspaces/"+env.wsSlug+"/items/"+slug+"/comments",
		map[string]any{"body": "original"}, env.editorToken)
	if rr.Code != http.StatusCreated {
		t.Fatalf("post comment: %d %s", rr.Code, rr.Body.String())
	}
	var c map[string]any
	parseJSON(t, rr, &c)
	cid, _ := c["id"].(string)

	// The admin (owner) is NOT the author and must be refused (403) with no
	// mention notifications emitted.
	rr = doRequestWithCookie(env.srv, "PATCH",
		"/api/v1/workspaces/"+env.wsSlug+"/comments/"+cid,
		map[string]any{"body": "original @" + viewer.Username + " @" + editor.Username + " @" + owner.Username}, env.ownerToken)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("admin edit of another user's comment: expected 403, got %d %s", rr.Code, rr.Body.String())
	}

	// Author edits their own comment mentioning viewer, owner, and themselves:
	// viewer and owner get notifications from editor; editor is not self-notified.
	rr = doRequestWithCookie(env.srv, "PATCH",
		"/api/v1/workspaces/"+env.wsSlug+"/comments/"+cid,
		map[string]any{"body": "original @" + viewer.Username + " @" + owner.Username + " @" + editor.Username}, env.editorToken)
	if rr.Code != http.StatusOK {
		t.Fatalf("author edit: %d %s", rr.Code, rr.Body.String())
	}

	rows, err := st.DB().Query(`SELECT user_id, COALESCE(actor_user_id, '') FROM user_notifications WHERE kind = 'mention'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	actorOf := map[string]string{}
	for rows.Next() {
		var u, a string
		if err := rows.Scan(&u, &a); err != nil {
			t.Fatal(err)
		}
		actorOf[u] = a
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(actorOf) != 2 {
		t.Fatalf("mention rows = %v, want the viewer and the owner", actorOf)
	}
	if got := actorOf[viewer.ID]; got != editor.ID {
		t.Errorf("viewer's mention actor = %q, want the editor %q", got, editor.ID)
	}
	if got, ok := actorOf[owner.ID]; !ok || got != editor.ID {
		t.Errorf("owner's mention = %q (present %v), want present and from the editor", got, ok)
	}
	if _, ok := actorOf[editor.ID]; ok {
		t.Error("the editor was told about their own mention")
	}
}
