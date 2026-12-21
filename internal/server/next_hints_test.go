package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/hints"
	"github.com/PerpetualSoftware/pad/internal/models"
)

type nextHintFixture struct {
	t      *testing.T
	srv    *Server
	owner  *models.User
	ws     *models.Workspace
	tasks  *models.Collection
	secret *models.Collection
	plans  *models.Collection
}

func newNextHintFixture(t *testing.T) *nextHintFixture {
	t.Helper()
	srv := testServer(t)
	owner := mustUser(t, srv, "next-owner@example.com", "nextowner", "")
	ws := mustWorkspace(t, srv, "NextWS", owner.ID)
	// Schema-less collections default to reference (tracks_work false); these
	// three hold work, like a real Tasks collection.
	work := true
	tasks, err := srv.store.CreateCollection(ws.ID, models.CollectionCreate{Name: "Tasks", Prefix: "TASK", TracksWork: &work})
	if err != nil {
		t.Fatalf("CreateCollection(tasks): %v", err)
	}
	secret, err := srv.store.CreateCollection(ws.ID, models.CollectionCreate{Name: "Secret", Prefix: "SEC", TracksWork: &work})
	if err != nil {
		t.Fatalf("CreateCollection(secret): %v", err)
	}
	plans, err := srv.store.CreateCollection(ws.ID, models.CollectionCreate{Name: "Plans", Prefix: "PLAN", TracksWork: &work})
	if err != nil {
		t.Fatalf("CreateCollection(plans): %v", err)
	}
	return &nextHintFixture{
		t:      t,
		srv:    srv,
		owner:  owner,
		ws:     ws,
		tasks:  tasks,
		secret: secret,
		plans:  plans,
	}
}

func (f *nextHintFixture) mustPAT(userID string) string {
	f.t.Helper()
	tok, err := f.srv.store.CreateAPIToken(userID, models.APITokenCreate{Name: "next-test"}, 30, 0)
	if err != nil {
		f.t.Fatalf("CreateAPIToken: %v", err)
	}
	return tok.Token
}

func (f *nextHintFixture) createItem(collID, title, fields string, assignedUserID *string) *models.Item {
	f.t.Helper()
	if fields == "" {
		fields = `{"status":"open"}`
	}
	item, err := f.srv.store.CreateItem(f.ws.ID, collID, models.ItemCreate{
		Title:          title,
		Fields:         fields,
		AssignedUserID: assignedUserID,
	})
	if err != nil {
		f.t.Fatalf("CreateItem(%q): %v", title, err)
	}
	return item
}

func (f *nextHintFixture) doGET(token, path string, headers map[string]string) *httptest.ResponseRecorder {
	f.t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Add(k, v)
	}
	rec := httptest.NewRecorder()
	f.srv.ServeHTTP(rec, req)
	return rec
}

func decodeNextHeader(t *testing.T, rec *httptest.ResponseRecorder) *hints.NextSet {
	t.Helper()
	raw := rec.Header().Get("X-Pad-Next-Steps")
	if raw == "" {
		return nil
	}
	ns := hints.DecodeHeader(raw)
	if ns == nil {
		t.Fatalf("X-Pad-Next-Steps failed DecodeHeader: %q", raw)
	}
	return ns
}

func TestListNext_OnlyWhenRequested(t *testing.T) {
	f := newNextHintFixture(t)
	tok := f.mustPAT(f.owner.ID)
	f.createItem(f.tasks.ID, "Open task", `{"status":"open"}`, nil)
	f.createItem(f.tasks.ID, "Active task", `{"status":"in-progress"}`, nil)

	path := "/api/v1/workspaces/" + f.ws.Slug + "/collections/tasks/items?non_terminal=true"
	plain := f.doGET(tok, path, nil)
	if plain.Code != http.StatusOK {
		t.Fatalf("plain status = %d: %s", plain.Code, plain.Body.String())
	}
	if got := plain.Header().Get("X-Pad-Next-Steps"); got != "" {
		t.Fatalf("unrequested X-Pad-Next-Steps = %q, want empty", got)
	}

	hinted := f.doGET(tok, path, map[string]string{"X-Pad-Hints": "next"})
	if hinted.Code != http.StatusOK {
		t.Fatalf("hinted status = %d: %s", hinted.Code, hinted.Body.String())
	}
	if !bytes.Equal(plain.Body.Bytes(), hinted.Body.Bytes()) {
		t.Fatalf("list body differed when X-Pad-Hints: next was set")
	}
	ns := decodeNextHeader(t, hinted)
	if ns == nil || ns.WS != f.ws.Slug || len(ns.Next) == 0 {
		t.Fatalf("expected next steps header, got %+v", ns)
	}
}

func TestListNext_OffWins(t *testing.T) {
	f := newNextHintFixture(t)
	tok := f.mustPAT(f.owner.ID)
	f.createItem(f.tasks.ID, "Task one", `{"status":"open"}`, nil)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/"+f.ws.Slug+"/items?non_terminal=true", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Add("X-Pad-Hints", "next")
	req.Header.Add("X-Pad-Hints", "OFF")
	rec := httptest.NewRecorder()
	f.srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Header().Get("X-Pad-Next-Steps"); got != "" {
		t.Fatalf("expected no X-Pad-Next-Steps when off is also sent, got %q", got)
	}
}

func TestListNext_HiddenBlockerNotCounted(t *testing.T) {
	f := newNextHintFixture(t)
	restricted := mustUser(t, f.srv, "restricted@example.com", "restricted", "")
	if err := f.srv.store.AddWorkspaceMember(f.ws.ID, restricted.ID, "editor"); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.store.SetMemberCollectionAccess(f.ws.ID, restricted.ID, "specific", []string{f.tasks.ID}); err != nil {
		t.Fatal(err)
	}

	visibleTask := f.createItem(f.tasks.ID, "Visible task", `{"status":"open"}`, &f.owner.ID)
	hiddenBlocker := f.createItem(f.secret.ID, "Hidden blocker", `{"status":"open"}`, &f.owner.ID)
	if _, err := f.srv.store.CreateItemLink(f.ws.ID, models.ItemLinkCreate{
		TargetID: visibleTask.ID,
		LinkType: models.ItemLinkTypeBlocks,
	}, hiddenBlocker.ID); err != nil {
		t.Fatal(err)
	}

	// Owner sees the blocker -> deps step present.
	ownerRec := f.doGET(f.mustPAT(f.owner.ID), "/api/v1/workspaces/"+f.ws.Slug+"/collections/tasks/items?non_terminal=true", map[string]string{"X-Pad-Hints": "next"})
	ownerNS := decodeNextHeader(t, ownerRec)
	if ownerNS == nil || len(ownerNS.Next) == 0 || ownerNS.Next[0].Action != hints.ActionDeps {
		t.Fatalf("owner expected deps step, got %+v", ownerNS)
	}

	// Restricted member cannot see secret collection -> hidden blocker must NOT be counted.
	memberRec := f.doGET(f.mustPAT(restricted.ID), "/api/v1/workspaces/"+f.ws.Slug+"/collections/tasks/items?non_terminal=true", map[string]string{"X-Pad-Hints": "next"})
	if memberRec.Code != http.StatusOK {
		t.Fatalf("member status = %d: %s", memberRec.Code, memberRec.Body.String())
	}
	if ns := decodeNextHeader(t, memberRec); ns != nil {
		for _, s := range ns.Next {
			if s.Action == hints.ActionDeps {
				t.Fatalf("restricted member leaked hidden blocker in deps hint: %+v", ns)
			}
		}
	}
}

func TestListNext_HiddenRowsNotCounted(t *testing.T) {
	f := newNextHintFixture(t)
	restricted := mustUser(t, f.srv, "restricted-rows@example.com", "restrictedrows", "")
	if err := f.srv.store.AddWorkspaceMember(f.ws.ID, restricted.ID, "editor"); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.store.SetMemberCollectionAccess(f.ws.ID, restricted.ID, "specific", []string{f.tasks.ID}); err != nil {
		t.Fatal(err)
	}

	// 1 unassigned task in visible collection, 3 unassigned tasks in hidden collection.
	f.createItem(f.tasks.ID, "Visible unassigned", `{"status":"open"}`, nil)
	f.createItem(f.secret.ID, "Hidden 1", `{"status":"open"}`, nil)
	f.createItem(f.secret.ID, "Hidden 2", `{"status":"open"}`, nil)
	f.createItem(f.secret.ID, "Hidden 3", `{"status":"open"}`, nil)

	rec := f.doGET(f.mustPAT(restricted.ID), "/api/v1/workspaces/"+f.ws.Slug+"/items?non_terminal=true", map[string]string{"X-Pad-Hints": "next"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	ns := decodeNextHeader(t, rec)
	if ns == nil || len(ns.Next) != 1 || ns.Next[0].Action != hints.ActionAssign || ns.Next[0].Count != 1 {
		t.Fatalf("restricted member assign count = %+v, want count=1 (visible rows only)", ns)
	}
}

func TestListNext_FloorOnHasMore(t *testing.T) {
	f := newNextHintFixture(t)
	tok := f.mustPAT(f.owner.ID)
	f.createItem(f.tasks.ID, "Task 1", `{"status":"open"}`, nil)
	f.createItem(f.tasks.ID, "Task 2", `{"status":"open"}`, nil)
	f.createItem(f.tasks.ID, "Task 3", `{"status":"open"}`, nil)

	rec := f.doGET(tok, "/api/v1/workspaces/"+f.ws.Slug+"/collections/tasks/items?non_terminal=true&limit=2", map[string]string{"X-Pad-Hints": "next"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if rec.Header().Get("X-Pad-Has-More") != "true" {
		t.Fatalf("expected X-Pad-Has-More=true, got %q", rec.Header().Get("X-Pad-Has-More"))
	}
	ns := decodeNextHeader(t, rec)
	if ns == nil || len(ns.Next) == 0 {
		t.Fatalf("expected next steps, got %+v", ns)
	}
	for _, s := range ns.Next {
		if !s.Floor {
			t.Errorf("step %s Floor = false when X-Pad-Has-More=true, want true", s.Action)
		}
	}
}

func TestListNext_CreateNeedsEditor(t *testing.T) {
	f := newNextHintFixture(t)
	viewer := mustUser(t, f.srv, "viewer@example.com", "viewer", "")
	if err := f.srv.store.AddWorkspaceMember(f.ws.ID, viewer.ID, "viewer"); err != nil {
		t.Fatal(err)
	}
	editor := mustUser(t, f.srv, "editor@example.com", "editor", "")
	if err := f.srv.store.AddWorkspaceMember(f.ws.ID, editor.ID, "editor"); err != nil {
		t.Fatal(err)
	}

	path := "/api/v1/workspaces/" + f.ws.Slug + "/collections/tasks/items?non_terminal=true"

	// Viewer gets NO create hint on empty collection.
	viewerRec := f.doGET(f.mustPAT(viewer.ID), path, map[string]string{"X-Pad-Hints": "next"})
	if viewerRec.Code != http.StatusOK {
		t.Fatalf("viewer status = %d", viewerRec.Code)
	}
	if ns := decodeNextHeader(t, viewerRec); ns != nil {
		t.Fatalf("viewer should not get create hint, got %+v", ns)
	}

	// Editor gets create hint as the only step.
	editorRec := f.doGET(f.mustPAT(editor.ID), path, map[string]string{"X-Pad-Hints": "next"})
	if editorRec.Code != http.StatusOK {
		t.Fatalf("editor status = %d", editorRec.Code)
	}
	ns := decodeNextHeader(t, editorRec)
	if ns == nil || len(ns.Next) != 1 || ns.Next[0].Action != hints.ActionCreate || ns.Next[0].Args["collection"] != "tasks" {
		t.Fatalf("editor empty list next = %+v, want single create for tasks", ns)
	}
}

func TestShowNext_ChildrenCountRespectsVisibility(t *testing.T) {
	f := newNextHintFixture(t)
	restricted := mustUser(t, f.srv, "restricted-child@example.com", "restrictedchild", "")
	if err := f.srv.store.AddWorkspaceMember(f.ws.ID, restricted.ID, "editor"); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.store.SetMemberCollectionAccess(f.ws.ID, restricted.ID, "specific", []string{f.plans.ID, f.tasks.ID}); err != nil {
		t.Fatal(err)
	}

	plan := f.createItem(f.plans.ID, "Plan", `{"status":"open"}`, nil)
	visChild := f.createItem(f.tasks.ID, "Visible child", `{"status":"open"}`, nil)
	hidChild := f.createItem(f.secret.ID, "Hidden child", `{"status":"open"}`, nil)
	doneChild := f.createItem(f.tasks.ID, "Done child", `{"status":"done"}`, nil)
	for _, ch := range []*models.Item{visChild, hidChild, doneChild} {
		if _, err := f.srv.store.CreateItemLink(f.ws.ID, models.ItemLinkCreate{
			TargetID: plan.ID,
			LinkType: models.ItemLinkTypeParent,
		}, ch.ID); err != nil {
			t.Fatal(err)
		}
	}

	// Owner sees 2 open children (visChild + hidChild; doneChild excluded).
	ownerRec := f.doGET(f.mustPAT(f.owner.ID), "/api/v1/workspaces/"+f.ws.Slug+"/items/"+plan.Ref, map[string]string{"X-Pad-Hints": "next"})
	ownerNS := decodeNextHeader(t, ownerRec)
	if ownerNS == nil || len(ownerNS.Next) != 1 || ownerNS.Next[0].Action != hints.ActionListChildren || ownerNS.Next[0].Count != 2 {
		t.Fatalf("owner show children = %+v, want count=2", ownerNS)
	}

	// Restricted member sees ONLY 1 open child (hidChild excluded; GetItemProgress would fail this!).
	memberRec := f.doGET(f.mustPAT(restricted.ID), "/api/v1/workspaces/"+f.ws.Slug+"/items/"+plan.Ref, map[string]string{"X-Pad-Hints": "next"})
	if memberRec.Code != http.StatusOK {
		t.Fatalf("member status = %d: %s", memberRec.Code, memberRec.Body.String())
	}
	memberNS := decodeNextHeader(t, memberRec)
	if memberNS == nil || len(memberNS.Next) != 1 || memberNS.Next[0].Action != hints.ActionListChildren || memberNS.Next[0].Count != 1 {
		t.Fatalf("restricted member show children = %+v, want count=1", memberNS)
	}
}

func TestShowNext_BlockedByExcludesHiddenAndDone(t *testing.T) {
	f := newNextHintFixture(t)
	restricted := mustUser(t, f.srv, "restricted-blk@example.com", "restrictedblk", "")
	if err := f.srv.store.AddWorkspaceMember(f.ws.ID, restricted.ID, "editor"); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.store.SetMemberCollectionAccess(f.ws.ID, restricted.ID, "specific", []string{f.tasks.ID}); err != nil {
		t.Fatal(err)
	}

	target := f.createItem(f.tasks.ID, "Target", `{"status":"open"}`, nil)
	openBlocker := f.createItem(f.tasks.ID, "Open visible blocker", `{"status":"open"}`, nil)
	doneBlocker := f.createItem(f.tasks.ID, "Done visible blocker", `{"status":"done"}`, nil)
	hiddenBlocker := f.createItem(f.secret.ID, "Open hidden blocker", `{"status":"open"}`, nil)

	for _, blk := range []*models.Item{openBlocker, doneBlocker, hiddenBlocker} {
		if _, err := f.srv.store.CreateItemLink(f.ws.ID, models.ItemLinkCreate{
			TargetID: target.ID,
			LinkType: models.ItemLinkTypeBlocks,
		}, blk.ID); err != nil {
			t.Fatal(err)
		}
	}

	rec := f.doGET(f.mustPAT(restricted.ID), "/api/v1/workspaces/"+f.ws.Slug+"/items/"+target.Ref, map[string]string{"X-Pad-Hints": "next"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	ns := decodeNextHeader(t, rec)
	if ns == nil || len(ns.Next) != 1 || ns.Next[0].Action != hints.ActionDeps || ns.Next[0].Count != 1 || ns.Next[0].Args["ref"] != target.Ref {
		t.Fatalf("show deps = %+v, want count=1 ref=%s", ns, target.Ref)
	}
}

func TestShowNext_CommentsExcludeDeleted(t *testing.T) {
	f := newNextHintFixture(t)
	tok := f.mustPAT(f.owner.ID)
	item := f.createItem(f.tasks.ID, "Commented task", `{"status":"open"}`, nil)

	// Create a parent comment and a reply, then delete the parent (leaves tombstone)
	// and also create+delete a standalone comment. Only the live reply should count (1).
	parentComment, err := f.srv.store.CreateComment(f.ws.ID, item.ID, f.owner.ID, models.CommentCreate{Body: "parent"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.srv.store.CreateComment(f.ws.ID, item.ID, f.owner.ID, models.CommentCreate{Body: "reply", ParentID: parentComment.ID}); err != nil {
		t.Fatal(err)
	}
	standalone, err := f.srv.store.CreateComment(f.ws.ID, item.ID, f.owner.ID, models.CommentCreate{Body: "bye"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.srv.store.DeleteComment(parentComment.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.store.DeleteComment(standalone.ID); err != nil {
		t.Fatal(err)
	}

	rec := f.doGET(tok, "/api/v1/workspaces/"+f.ws.Slug+"/items/"+item.Ref, map[string]string{"X-Pad-Hints": "next"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	ns := decodeNextHeader(t, rec)
	if ns == nil || len(ns.Next) != 1 || ns.Next[0].Action != hints.ActionComments || ns.Next[0].Count != 1 {
		t.Fatalf("show comments = %+v, want count=1", ns)
	}
}

func TestShowNext_ParentOnlyWhenVisible(t *testing.T) {
	f := newNextHintFixture(t)
	restricted := mustUser(t, f.srv, "restricted-parent@example.com", "restrictedparent", "")
	if err := f.srv.store.AddWorkspaceMember(f.ws.ID, restricted.ID, "editor"); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.store.SetMemberCollectionAccess(f.ws.ID, restricted.ID, "specific", []string{f.tasks.ID}); err != nil {
		t.Fatal(err)
	}

	hiddenParent := f.createItem(f.secret.ID, "Secret parent", `{"status":"open"}`, nil)
	child := f.createItem(f.tasks.ID, "Visible child", `{"status":"open"}`, nil)
	if _, err := f.srv.store.CreateItemLink(f.ws.ID, models.ItemLinkCreate{
		TargetID: hiddenParent.ID,
		LinkType: models.ItemLinkTypeParent,
	}, child.ID); err != nil {
		t.Fatal(err)
	}

	// Owner sees show_parent.
	ownerRec := f.doGET(f.mustPAT(f.owner.ID), "/api/v1/workspaces/"+f.ws.Slug+"/items/"+child.Ref, map[string]string{"X-Pad-Hints": "next"})
	ownerNS := decodeNextHeader(t, ownerRec)
	if ownerNS == nil || len(ownerNS.Next) != 1 || ownerNS.Next[0].Action != hints.ActionShowParent || ownerNS.Next[0].Args["ref"] != hiddenParent.Ref {
		t.Fatalf("owner show_parent = %+v, want ref=%s", ownerNS, hiddenParent.Ref)
	}

	// Restricted member must NOT see show_parent.
	memberRec := f.doGET(f.mustPAT(restricted.ID), "/api/v1/workspaces/"+f.ws.Slug+"/items/"+child.Ref, map[string]string{"X-Pad-Hints": "next"})
	if memberRec.Code != http.StatusOK {
		t.Fatalf("member status = %d", memberRec.Code)
	}
	if ns := decodeNextHeader(t, memberRec); ns != nil {
		t.Fatalf("restricted member leaked hidden parent in next steps: %+v", ns)
	}
}

func TestShowNext_OnlyOwnWorkspace(t *testing.T) {
	f := newNextHintFixture(t)
	tok := f.mustPAT(f.owner.ID)

	// Create a second workspace with items, comments, and children.
	wsOther := mustWorkspace(t, f.srv, "OtherWS", f.owner.ID)
	otherTasks, err := f.srv.store.CreateCollection(wsOther.ID, models.CollectionCreate{Name: "Tasks", Prefix: "TASK"})
	if err != nil {
		t.Fatal(err)
	}
	otherItem, err := f.srv.store.CreateItem(wsOther.ID, otherTasks.ID, models.ItemCreate{Title: "Other task", Fields: `{"status":"open"}`})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.srv.store.CreateComment(wsOther.ID, otherItem.ID, f.owner.ID, models.CommentCreate{Body: "other comment"}); err != nil {
		t.Fatal(err)
	}

	// Own workspace item has 1 comment.
	ownItem := f.createItem(f.tasks.ID, "Own task", `{"status":"open"}`, nil)
	if _, err := f.srv.store.CreateComment(f.ws.ID, ownItem.ID, f.owner.ID, models.CommentCreate{Body: "own comment"}); err != nil {
		t.Fatal(err)
	}

	rec := f.doGET(tok, "/api/v1/workspaces/"+f.ws.Slug+"/items/"+ownItem.Ref, map[string]string{"X-Pad-Hints": "next"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	ns := decodeNextHeader(t, rec)
	if ns == nil || ns.WS != f.ws.Slug {
		t.Fatalf("ns = %+v, want ws=%q", ns, f.ws.Slug)
	}
	if strings.Contains(rec.Header().Get("X-Pad-Next-Steps"), wsOther.Slug) {
		t.Fatalf("header leaked other workspace slug: %s", rec.Header().Get("X-Pad-Next-Steps"))
	}
}

func TestShowNext_ArchivedNone(t *testing.T) {
	f := newNextHintFixture(t)
	tok := f.mustPAT(f.owner.ID)
	item := f.createItem(f.tasks.ID, "To archive", `{"status":"open"}`, nil)
	if _, err := f.srv.store.CreateComment(f.ws.ID, item.ID, f.owner.ID, models.CommentCreate{Body: "a comment"}); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.store.DeleteItem(item.ID); err != nil {
		t.Fatal(err)
	}

	rec := f.doGET(tok, "/api/v1/workspaces/"+f.ws.Slug+"/items/"+item.Ref, map[string]string{"X-Pad-Hints": "next"})
	if rec.Code != http.StatusOK {
		t.Fatalf("archived item GET status = %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("X-Pad-Next-Steps"); got != "" {
		t.Fatalf("archived item returned X-Pad-Next-Steps=%q, want empty", got)
	}
}

func TestNext_404BytesUnchanged(t *testing.T) {
	f := newNextHintFixture(t)
	tok := f.mustPAT(f.owner.ID)

	for _, path := range []string{
		"/api/v1/workspaces/" + f.ws.Slug + "/items/TASK-99999",
		"/api/v1/workspaces/" + f.ws.Slug + "/collections/no-such-coll/items",
	} {
		plain := f.doGET(tok, path, nil)
		hinted := f.doGET(tok, path, map[string]string{"X-Pad-Hints": "next"})
		if plain.Code != http.StatusNotFound || hinted.Code != http.StatusNotFound {
			t.Fatalf("%s: statuses plain=%d hinted=%d, want 404", path, plain.Code, hinted.Code)
		}
		if !bytes.Equal(plain.Body.Bytes(), hinted.Body.Bytes()) {
			t.Fatalf("%s: 404 bytes changed with X-Pad-Hints: next:\nplain:  %s\nhinted: %s", path, plain.Body.String(), hinted.Body.String())
		}
		if got := hinted.Header().Get("X-Pad-Next-Steps"); got != "" {
			t.Fatalf("%s: 404 should not set X-Pad-Next-Steps, got %q", path, got)
		}
	}
}

func TestNext_FaultInjectedSameStatusAndBody(t *testing.T) {
	f := newNextHintFixture(t)
	tok := f.mustPAT(f.owner.ID)
	item := f.createItem(f.tasks.ID, "Healthy item", `{"status":"open"}`, nil)
	if _, err := f.srv.store.CreateComment(f.ws.ID, item.ID, f.owner.ID, models.CommentCreate{Body: "hi"}); err != nil {
		t.Fatal(err)
	}

	paths := []string{
		"/api/v1/workspaces/" + f.ws.Slug + "/items?non_terminal=true",
		"/api/v1/workspaces/" + f.ws.Slug + "/collections/tasks/items?non_terminal=true",
		"/api/v1/workspaces/" + f.ws.Slug + "/items/" + item.Ref,
	}

	for _, path := range paths {
		baseline := f.doGET(tok, path, nil)
		if baseline.Code != http.StatusOK {
			t.Fatalf("%s baseline status = %d", path, baseline.Code)
		}

		f.srv.nextHintFault = func(stage string) error {
			return errors.New("injected hint store failure at " + stage)
		}
		faulted := f.doGET(tok, path, map[string]string{"X-Pad-Hints": "next"})
		f.srv.nextHintFault = nil

		if faulted.Code != baseline.Code {
			t.Fatalf("%s faulted status = %d, want %d", path, faulted.Code, baseline.Code)
		}
		if !bytes.Equal(faulted.Body.Bytes(), baseline.Body.Bytes()) {
			t.Fatalf("%s faulted body differed from baseline", path)
		}
		if got := faulted.Header().Get("X-Pad-Next-Steps"); got != "" {
			t.Fatalf("%s faulted set X-Pad-Next-Steps=%q, want empty", path, got)
		}
		// Ensure response is still valid JSON.
		var check any
		if err := json.Unmarshal(faulted.Body.Bytes(), &check); err != nil {
			t.Fatalf("%s faulted body invalid JSON: %v", path, err)
		}
	}
}

// Reference collections (tracks_work false) hold no work, so their rows never
// count as unassigned, blocked or in an active status on a list hint.
func TestListNext_ReferenceRowsNotCounted(t *testing.T) {
	f := newNextHintFixture(t)
	docs, err := f.srv.store.CreateCollection(f.ws.ID, models.CollectionCreate{Name: "Docs", Prefix: "DOC", Settings: `{"tracks_work":false}`})
	if err != nil {
		t.Fatalf("CreateCollection(docs): %v", err)
	}
	f.createItem(f.tasks.ID, "Unassigned task", `{"status":"open"}`, nil)
	f.createItem(docs.ID, "Doc 1", `{"status":"open"}`, nil)
	f.createItem(docs.ID, "Doc 2", `{"status":"open"}`, nil)

	rec := f.doGET(f.mustPAT(f.owner.ID), "/api/v1/workspaces/"+f.ws.Slug+"/items?non_terminal=true", map[string]string{"X-Pad-Hints": "next"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	ns := decodeNextHeader(t, rec)
	if ns == nil {
		t.Fatal("expected next steps, got none")
	}
	for _, s := range ns.Next {
		if s.Action == hints.ActionAssign && s.Count != 1 {
			t.Fatalf("assign count = %d, want 1 (reference rows are not work)", s.Count)
		}
	}
}

// Children in reference collections are not open work, so they are not counted.
func TestShowNext_ReferenceChildrenNotCounted(t *testing.T) {
	f := newNextHintFixture(t)
	docs, err := f.srv.store.CreateCollection(f.ws.ID, models.CollectionCreate{Name: "Docs", Prefix: "DOC", Settings: `{"tracks_work":false}`})
	if err != nil {
		t.Fatalf("CreateCollection(docs): %v", err)
	}
	parent := f.createItem(f.plans.ID, "Plan", `{"status":"open"}`, nil)
	for _, ch := range []*models.Item{
		f.createItem(f.tasks.ID, "Task child", `{"status":"open"}`, nil),
		f.createItem(docs.ID, "Doc child 1", `{"status":"open"}`, nil),
		f.createItem(docs.ID, "Doc child 2", `{"status":"open"}`, nil),
	} {
		if _, err := f.srv.store.CreateItemLink(f.ws.ID, models.ItemLinkCreate{
			TargetID: parent.ID,
			LinkType: models.ItemLinkTypeParent,
		}, ch.ID); err != nil {
			t.Fatal(err)
		}
	}

	rec := f.doGET(f.mustPAT(f.owner.ID), "/api/v1/workspaces/"+f.ws.Slug+"/items/"+parent.Ref, map[string]string{"X-Pad-Hints": "next"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	ns := decodeNextHeader(t, rec)
	if ns == nil {
		t.Fatal("expected next steps, got none")
	}
	for _, s := range ns.Next {
		if s.Action == hints.ActionListChildren && s.Count != 1 {
			t.Fatalf("open children = %d, want 1 (reference children are not work)", s.Count)
		}
	}
}

// An editor who sees a collection only through an item grant cannot create
// there, so the empty list must not suggest a create.
func TestListNext_CreateHiddenForGrantOnlyEditor(t *testing.T) {
	f := newNextHintFixture(t)
	ed := mustUser(t, f.srv, "grant-only@example.com", "grantonly", "")
	if err := f.srv.store.AddWorkspaceMember(f.ws.ID, ed.ID, "editor"); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.store.SetMemberCollectionAccess(f.ws.ID, ed.ID, "specific", []string{f.secret.ID}); err != nil {
		t.Fatal(err)
	}
	done := f.createItem(f.tasks.ID, "Done task", `{"status":"done"}`, nil)
	if _, err := f.srv.store.CreateItemGrant(f.ws.ID, done.ID, ed.ID, "view", f.owner.ID); err != nil {
		t.Fatal(err)
	}
	rec := f.doGET(f.mustPAT(ed.ID), "/api/v1/workspaces/"+f.ws.Slug+"/collections/tasks/items?non_terminal=true", map[string]string{"X-Pad-Hints": "next"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("body = %s, want an empty list", rec.Body.String())
	}
	if ns := decodeNextHeader(t, rec); ns != nil {
		for _, s := range ns.Next {
			if s.Action == hints.ActionCreate {
				t.Fatalf("grant-only editor got a create hint: %+v", ns)
			}
		}
	}
}

// "off" anywhere in a comma-separated value turns off error hints too, as it
// does next-step hints.
func TestHintsWanted_CommaSeparatedOff(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-Pad-Hints", "next, off")
	if hintsWanted(r) {
		t.Error("hintsWanted = true for \"next, off\", want false")
	}
	if nextHintsWanted(r) {
		t.Error("nextHintsWanted = true for \"next, off\", want false")
	}
}

// Blocker links the caller cannot see never fill the cap: a visible open
// blocker after ten hidden ones is still counted, with no floor.
func TestShowNext_HiddenBlockerLinksDoNotFillCap(t *testing.T) {
	f := newNextHintFixture(t)
	restricted := mustUser(t, f.srv, "cap@example.com", "capuser", "")
	if err := f.srv.store.AddWorkspaceMember(f.ws.ID, restricted.ID, "editor"); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.store.SetMemberCollectionAccess(f.ws.ID, restricted.ID, "specific", []string{f.tasks.ID}); err != nil {
		t.Fatal(err)
	}
	target := f.createItem(f.tasks.ID, "Target", `{"status":"open"}`, nil)
	block := func(src *models.Item) {
		if _, err := f.srv.store.CreateItemLink(f.ws.ID, models.ItemLinkCreate{TargetID: target.ID, LinkType: models.ItemLinkTypeBlocks}, src.ID); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < maxShowBlockerLinks; i++ {
		block(f.createItem(f.secret.ID, fmt.Sprintf("Hidden blocker %d", i), `{"status":"open"}`, nil))
	}
	block(f.createItem(f.tasks.ID, "Visible blocker", `{"status":"open"}`, nil))

	rec := f.doGET(f.mustPAT(restricted.ID), "/api/v1/workspaces/"+f.ws.Slug+"/items/"+target.Ref, map[string]string{"X-Pad-Hints": "next"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	ns := decodeNextHeader(t, rec)
	if ns == nil {
		t.Fatal("expected a deps step for the visible blocker, got no header")
	}
	for _, s := range ns.Next {
		if s.Action == hints.ActionDeps {
			if s.Count != 1 || s.Floor {
				t.Fatalf("deps = count %d floor %v, want count 1 with no floor", s.Count, s.Floor)
			}
			return
		}
	}
	t.Fatalf("no deps step in %+v", ns)
}

// A parent filter narrows the list, so no status hint is offered.
func TestListNext_ParentFilterIsFiltered(t *testing.T) {
	f := newNextHintFixture(t)
	plan := f.createItem(f.plans.ID, "Plan", `{"status":"open"}`, nil)
	for _, st := range []string{"open", "in-progress", "in-progress"} {
		ch := f.createItem(f.tasks.ID, "Child "+st, `{"status":"`+st+`"}`, nil)
		if _, err := f.srv.store.CreateItemLink(f.ws.ID, models.ItemLinkCreate{TargetID: plan.ID, LinkType: models.ItemLinkTypeParent}, ch.ID); err != nil {
			t.Fatal(err)
		}
	}
	rec := f.doGET(f.mustPAT(f.owner.ID), "/api/v1/workspaces/"+f.ws.Slug+"/collections/tasks/items?non_terminal=true&parent="+plan.Ref, map[string]string{"X-Pad-Hints": "next"})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if ns := decodeNextHeader(t, rec); ns != nil {
		for _, s := range ns.Next {
			if s.Action == hints.ActionListStatus || s.Action == hints.ActionCreate {
				t.Fatalf("parent-filtered list got %s: %+v", s.Action, ns)
			}
		}
	}
}
