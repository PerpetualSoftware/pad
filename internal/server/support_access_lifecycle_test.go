package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/collab"
	"github.com/PerpetualSoftware/pad/internal/events"
	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
	"github.com/gorilla/websocket"
)

func newTestClock(start time.Time) (func() time.Time, func(time.Time)) {
	var mu sync.Mutex
	cur := start.UTC()
	return func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return cur
		}, func(next time.Time) {
			mu.Lock()
			cur = next.UTC()
			mu.Unlock()
		}
}

// TestSupportAccess_EndpointsAndAccessLife covers the endpoints and the life of a grant:
// owner cookie management, validation, conflict, admin list, stop/expiry/demote/
// disable enforcement, bearer exclusion, workspace isolation, unscoped search,
// cross-workspace backlinks, copy/move refusal, /me/recent-items, /me response
// shape, and partial-import note suppression.
func TestSupportAccess_EndpointsAndAccessLife(t *testing.T) {
	t.Setenv("PAD_DISABLE_RATE_LIMITS", "1")
	srv := testServer(t)
	nowFn, setNow := newTestClock(time.Date(2031, 9, 1, 10, 0, 0, 0, time.UTC))
	srv.clock.Store(&nowFn)

	// Keep a root admin so demoting/disabling admin2 never trips last-admin guard.
	_, err := srv.store.CreateUser(models.UserCreate{
		Email: "root-life@example.com", Name: "Root Admin", Username: "rootlife",
		Password: "correct-horse-battery-staple", Role: "admin",
	})
	if err != nil {
		t.Fatalf("create root admin: %v", err)
	}
	admin, err := srv.store.CreateUser(models.UserCreate{
		Email: "admin-life@example.com", Name: "Support Admin", Username: "supadmin",
		Password: "correct-horse-battery-staple", Role: "admin",
	})
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	owner, err := srv.store.CreateUser(models.UserCreate{
		Email: "owner-life@example.com", Name: "WS Owner", Username: "wsowner",
		Password: "correct-horse-battery-staple", Role: "member",
	})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	editor, err := srv.store.CreateUser(models.UserCreate{
		Email: "editor-life@example.com", Name: "WS Editor", Username: "wseditor",
		Password: "correct-horse-battery-staple", Role: "member",
	})
	if err != nil {
		t.Fatalf("create editor: %v", err)
	}

	wsA, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "Alpha WS", OwnerID: owner.ID})
	if err != nil {
		t.Fatalf("create wsA: %v", err)
	}
	wsB, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "Beta WS", OwnerID: owner.ID})
	if err != nil {
		t.Fatalf("create wsB: %v", err)
	}
	for _, ws := range []*models.Workspace{wsA, wsB} {
		if err := srv.store.AddWorkspaceMember(ws.ID, owner.ID, "owner"); err != nil {
			t.Fatalf("add owner to %s: %v", ws.Slug, err)
		}
	}
	if err := srv.store.AddWorkspaceMember(wsA.ID, editor.ID, "editor"); err != nil {
		t.Fatalf("add editor to wsA: %v", err)
	}

	// Mark partial import status on wsA so we can verify mayReadImportNote hides the note under support view.
	if _, err := srv.store.DB().Exec(
		`INSERT INTO workspace_import_status (workspace_id, status, note, created_at) VALUES (?, ?, ?, ?)`,
		wsA.ID, store.ImportStatusPartial, "secret import diagnostic note", nowFn().Format(time.RFC3339),
	); err != nil {
		t.Fatalf("record import status: %v", err)
	}

	collA, err := srv.store.CreateCollection(wsA.ID, models.CollectionCreate{Name: "Tasks", Slug: "tasks", Prefix: "TASK"})
	if err != nil {
		t.Fatalf("create collA: %v", err)
	}
	collB, err := srv.store.CreateCollection(wsB.ID, models.CollectionCreate{Name: "Tasks", Slug: "tasks", Prefix: "TASK"})
	if err != nil {
		t.Fatalf("create collB: %v", err)
	}
	itemA, err := srv.store.CreateItem(wsA.ID, collA.ID, models.ItemCreate{
		Title:   "Alpha Secret ZebraTitle",
		Content: "Alpha body linking to [[" + wsB.Slug + "::TASK-1]]",
	})
	if err != nil {
		t.Fatalf("create itemA: %v", err)
	}
	itemB, err := srv.store.CreateItem(wsB.ID, collB.ID, models.ItemCreate{
		Title:   "Beta Secret ZebraTitle",
		Content: "Beta body linking to [[" + wsA.Slug + "::" + itemA.Ref + "]]",
	})
	if err != nil {
		t.Fatalf("create itemB: %v", err)
	}

	ownerSess, err := srv.store.CreateSession(owner.ID, "web-test", "192.0.2.1", "", webSessionTTL)
	if err != nil {
		t.Fatalf("owner session: %v", err)
	}
	editorSess, err := srv.store.CreateSession(editor.ID, "web-test", "192.0.2.1", "", webSessionTTL)
	if err != nil {
		t.Fatalf("editor session: %v", err)
	}
	adminSess, err := srv.store.CreateSession(admin.ID, "web-test", "192.0.2.1", "", webSessionTTL)
	if err != nil {
		t.Fatalf("admin session: %v", err)
	}
	ownerPAT, err := srv.store.CreateAPIToken(owner.ID, models.APITokenCreate{Name: "owner-pat", WorkspaceID: wsA.ID}, 0, 0)
	if err != nil {
		t.Fatalf("owner pat: %v", err)
	}
	adminPAT, err := srv.store.CreateAPIToken(admin.ID, models.APITokenCreate{Name: "admin-pat"}, 0, 0)
	if err != nil {
		t.Fatalf("admin pat: %v", err)
	}

	// Non-owner cookie (editor) -> 403 forbidden.
	rr := doRequestWithCookie(srv, http.MethodPost, "/api/v1/workspaces/"+wsA.Slug+"/support-access", map[string]string{"duration": "1h"}, editorSess)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("editor POST support-access: got %d, want 403; body=%s", rr.Code, rr.Body.String())
	}

	// Owner via PAT or CLI bearer -> 403 session_required.
	for name, tok := range map[string]string{"pat": ownerPAT.Token, "cli-bearer": ownerSess} {
		rr = doRequestWithBearer(srv, http.MethodPost, "/api/v1/workspaces/"+wsA.Slug+"/support-access", tok, map[string]string{"duration": "1h"})
		if rr.Code != http.StatusForbidden || !strings.Contains(rr.Body.String(), "session_required") {
			t.Fatalf("owner %s POST support-access: got %d %s, want 403 session_required", name, rr.Code, rr.Body.String())
		}
		rr = doRequestWithBearer(srv, http.MethodGet, "/api/v1/workspaces/"+wsA.Slug+"/support-access", tok, nil)
		if rr.Code != http.StatusForbidden || !strings.Contains(rr.Body.String(), "session_required") {
			t.Fatalf("owner %s GET support-access: got %d %s, want 403 session_required", name, rr.Code, rr.Body.String())
		}
		rr = doRequestWithBearer(srv, http.MethodDelete, "/api/v1/workspaces/"+wsA.Slug+"/support-access", tok, nil)
		if rr.Code != http.StatusForbidden || !strings.Contains(rr.Body.String(), "session_required") {
			t.Fatalf("owner %s DELETE support-access: got %d %s, want 403 session_required", name, rr.Code, rr.Body.String())
		}
	}

	// Admin list is admin cookie session only (bearer rejected with session_required, non-admin with forbidden).
	rr = doRequestWithBearer(srv, http.MethodGet, "/api/v1/admin/support-access", adminSess, nil)
	if rr.Code != http.StatusForbidden || !strings.Contains(rr.Body.String(), "session_required") {
		t.Fatalf("admin CLI bearer GET /admin/support-access: got %d %s, want 403 session_required", rr.Code, rr.Body.String())
	}
	rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/admin/support-access", nil, ownerSess)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("non-admin GET /admin/support-access: got %d, want 403", rr.Code)
	}

	// DELETE when none open -> 204.
	rr = doRequestWithCookie(srv, http.MethodDelete, "/api/v1/workspaces/"+wsA.Slug+"/support-access", nil, ownerSess)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("DELETE when none open: got %d, want 204; body=%s", rr.Code, rr.Body.String())
	}

	// Validation: invalid duration and >500-rune note -> 400 validation_error.
	rr = doRequestWithCookie(srv, http.MethodPost, "/api/v1/workspaces/"+wsA.Slug+"/support-access", map[string]string{"duration": "2h"}, ownerSess)
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "validation_error") {
		t.Fatalf("invalid duration: got %d %s, want 400 validation_error", rr.Code, rr.Body.String())
	}
	rr = doRequestWithCookie(srv, http.MethodPost, "/api/v1/workspaces/"+wsA.Slug+"/support-access", map[string]string{"note": strings.Repeat("x", 501)}, ownerSess)
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "validation_error") {
		t.Fatalf("long note: got %d %s, want 400 validation_error", rr.Code, rr.Body.String())
	}

	// Owner creates a 1h support grant on wsA.
	rr = doRequestWithCookie(srv, http.MethodPost, "/api/v1/workspaces/"+wsA.Slug+"/support-access", map[string]string{
		"duration": "1h",
		"note":     "  Check\x07 broken task  ",
	}, ownerSess)
	if rr.Code != http.StatusCreated {
		t.Fatalf("POST support-access: got %d %s, want 201", rr.Code, rr.Body.String())
	}
	var createdGrant supportAccessGrantResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &createdGrant); err != nil {
		t.Fatalf("unmarshal created grant: %v", err)
	}
	if createdGrant.Note != "Check broken task" {
		t.Errorf("cleaned note = %q, want %q", createdGrant.Note, "Check broken task")
	}

	// Duplicate open grant -> 409 support_access_open.
	rr = doRequestWithCookie(srv, http.MethodPost, "/api/v1/workspaces/"+wsA.Slug+"/support-access", map[string]string{}, ownerSess)
	if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "support_access_open") {
		t.Fatalf("duplicate create: got %d %s, want 409 support_access_open", rr.Code, rr.Body.String())
	}

	// Admin cookie sees wsA in GET /api/v1/admin/support-access.
	rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/admin/support-access", nil, adminSess)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /admin/support-access: got %d %s", rr.Code, rr.Body.String())
	}
	var adminList struct {
		Grants []adminOpenSupportGrantResponse `json:"grants"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &adminList); err != nil {
		t.Fatalf("unmarshal admin list: %v", err)
	}
	if len(adminList.Grants) != 1 || adminList.Grants[0].WorkspaceSlug != wsA.Slug || adminList.Grants[0].OwnerUsername != "wsowner" || adminList.Grants[0].GrantedByName != "WS Owner" {
		t.Fatalf("unexpected admin list: %+v", adminList.Grants)
	}

	// /me under support view: role viewer, collection_access all, no grants, support_view.expires_at present.
	rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/workspaces/"+wsA.Slug+"/me", nil, adminSess)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /me under support view: got %d %s", rr.Code, rr.Body.String())
	}
	var meResp meResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &meResp); err != nil {
		t.Fatalf("unmarshal /me: %v", err)
	}
	if meResp.Role != "viewer" || meResp.CollectionAccess != "all" || meResp.SupportView == nil || meResp.SupportView.ExpiresAt != createdGrant.ExpiresAt {
		t.Fatalf("unexpected /me under support view: %+v", meResp)
	}
	// /me for actual owner has no support_view field.
	rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/workspaces/"+wsA.Slug+"/me", nil, ownerSess)
	if rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), "support_view") {
		t.Fatalf("owner /me should omit support_view: status=%d body=%s", rr.Code, rr.Body.String())
	}

	// GET /workspaces/{slug} under support view must NOT reveal import_status.note.
	rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/workspaces/"+wsA.Slug, nil, adminSess)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET workspace under support view: %d %s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), "secret import diagnostic note") {
		t.Fatalf("import_status.note leaked under support view: %s", rr.Body.String())
	}

	// Bearer admin (PAT and CLI bearer) NEVER gets the support view.
	for name, tok := range map[string]string{"pat": adminPAT.Token, "cli-bearer": adminSess} {
		rr = doRequestWithBearer(srv, http.MethodGet, "/api/v1/workspaces/"+wsA.Slug+"/items", tok, nil)
		if rr.Code != http.StatusNotFound {
			t.Errorf("bearer admin (%s) on wsA with open grant: got %d, want 404", name, rr.Code)
		}
		rr = doRequestWithBearer(srv, http.MethodGet, "/api/v1/workspaces/"+wsA.ID+"/items", tok, nil)
		if rr.Code != http.StatusForbidden {
			t.Errorf("bearer admin (%s) by UUID on wsA with open grant: got %d, want 403", name, rr.Code)
		}
	}

	// Isolation: grant on wsA gives NOTHING in wsB.
	rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/workspaces/"+wsB.Slug+"/items", nil, adminSess)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("cookie admin on wsB: got %d, want 404", rr.Code)
	}

	// Named search on wsA succeeds; unscoped search returns empty (does NOT include wsA or wsB).
	rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/search?q=ZebraTitle&workspace="+wsA.Slug, nil, adminSess)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), itemA.ID) {
		t.Fatalf("named search on wsA under grant: status=%d body=%s", rr.Code, rr.Body.String())
	}
	rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/search?q=ZebraTitle", nil, adminSess)
	if rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), itemA.ID) || strings.Contains(rr.Body.String(), itemB.ID) {
		t.Fatalf("unscoped search leaked support-grant workspace: status=%d body=%s", rr.Code, rr.Body.String())
	}

	// Cross-workspace backlinks stay CLOSED: reading wsA item's backlinks does NOT leak wsB's item.
	rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/workspaces/"+wsA.Slug+"/items/"+itemA.Ref+"/backlinks?include_cross_workspace=true", nil, adminSess)
	if rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), itemB.Title) {
		t.Fatalf("cross-workspace backlinks leaked wsB: status=%d body=%s", rr.Code, rr.Body.String())
	}

	// Copy / move either way is refused (A -> B refused as read-only; B -> A refused as no access).
	rr = doRequestWithCookie(srv, http.MethodPost, "/api/v1/workspaces/"+wsA.Slug+"/items/"+itemA.Ref+"/copy", map[string]any{
		"target_workspace": wsB.Slug, "target_collection": collB.Slug,
	}, adminSess)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("copy A->B under grant: got %d, want 403", rr.Code)
	}
	// Even if admin joins wsB as owner, copying from wsB into wsA (which only has a support grant) is refused.
	if err := srv.store.AddWorkspaceMember(wsB.ID, admin.ID, "owner"); err != nil {
		t.Fatalf("add admin to wsB: %v", err)
	}
	rr = doRequestWithCookie(srv, http.MethodPost, "/api/v1/workspaces/"+wsB.Slug+"/items/"+itemB.Ref+"/copy", map[string]any{
		"target_workspace": wsA.Slug, "target_collection": collA.Slug,
	}, adminSess)
	if rr.Code == http.StatusOK || rr.Code == http.StatusCreated {
		t.Fatalf("copy B->A into support-granted workspace should be refused, got %d body=%s", rr.Code, rr.Body.String())
	}
	if err := srv.store.RemoveWorkspaceMember(wsB.ID, admin.ID); err != nil {
		t.Fatalf("remove admin from wsB: %v", err)
	}

	// /me/recent-items: recording or listing an item only reachable by support grant yields nothing.
	rr = doRequestWithCookie(srv, http.MethodPost, "/api/v1/me/recent-items", map[string]any{
		"views": []map[string]any{{"item_id": itemA.ID, "age_ms": 0}},
	}, adminSess)
	if rr.Code != http.StatusOK && rr.Code != http.StatusNoContent {
		t.Fatalf("POST /me/recent-items: got %d %s", rr.Code, rr.Body.String())
	}
	rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/me/recent-items", nil, adminSess)
	if rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), itemA.ID) {
		t.Fatalf("GET /me/recent-items leaked support-grant item: status=%d body=%s", rr.Code, rr.Body.String())
	}

	// Mid-grant admin demotion refuses the next request.
	if err := srv.store.SetUserRole(admin.ID, "member"); err != nil {
		t.Fatalf("demote admin: %v", err)
	}
	rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/workspaces/"+wsA.Slug+"/items", nil, adminSess)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("demoted admin on wsA: got %d, want 404", rr.Code)
	}
	// Restore role, then disable admin (keeping session row) -> refused.
	if err := srv.store.SetUserRole(admin.ID, "admin"); err != nil {
		t.Fatalf("re-promote admin: %v", err)
	}
	if err := srv.store.DisableUserLeavingCredentialsForTesting(admin.ID); err != nil {
		t.Fatalf("disable admin: %v", err)
	}
	rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/workspaces/"+wsA.Slug+"/items", nil, adminSess)
	if rr.Code == http.StatusOK {
		t.Fatalf("disabled admin on wsA: got 200, must be refused")
	}
	if err := srv.store.EnableUser(admin.ID); err != nil {
		t.Fatalf("enable admin: %v", err)
	}

	// Exact expiry instant refuses next request even before sweep runs.
	setNow(time.Date(2031, 9, 1, 11, 0, 0, 0, time.UTC))
	rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/workspaces/"+wsA.Slug+"/items", nil, adminSess)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("at exact expiry instant: got %d, want 404", rr.Code)
	}

	// Owner creates another grant and then revokes it -> next request refused.
	rr = doRequestWithCookie(srv, http.MethodPost, "/api/v1/workspaces/"+wsA.Slug+"/support-access", map[string]string{"duration": "24h"}, ownerSess)
	if rr.Code != http.StatusCreated {
		t.Fatalf("re-create grant after unswept expiry: got %d %s", rr.Code, rr.Body.String())
	}
	rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/workspaces/"+wsA.Slug+"/items", nil, adminSess)
	if rr.Code != http.StatusOK {
		t.Fatalf("under second grant: got %d, want 200", rr.Code)
	}
	rr = doRequestWithCookie(srv, http.MethodDelete, "/api/v1/workspaces/"+wsA.Slug+"/support-access", nil, ownerSess)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("revoke second grant: got %d, want 204", rr.Code)
	}
	rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/workspaces/"+wsA.Slug+"/items", nil, adminSess)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("after revoke: got %d, want 404", rr.Code)
	}
}

// TestSupportAccess_StreamsCloseOnStopExpiryAndReadError covers stream closing
// for both the SSE event stream and the collab WebSocket.
func TestSupportAccess_StreamsCloseOnStopExpiryAndReadError(t *testing.T) {
	t.Setenv("PAD_DISABLE_RATE_LIMITS", "1")

	prevSSE := sseMembershipRevalInterval
	sseMembershipRevalInterval = 30 * time.Millisecond
	t.Cleanup(func() { sseMembershipRevalInterval = prevSSE })

	prevCollab := collabMembershipRevalInterval
	collabMembershipRevalInterval = 30 * time.Millisecond
	t.Cleanup(func() { collabMembershipRevalInterval = prevCollab })

	srv := testServerWithCollab(t)
	srv.SetEventBus(events.New())
	nowFn, setNow := newTestClock(time.Date(2031, 10, 1, 10, 0, 0, 0, time.UTC))
	srv.clock.Store(&nowFn)

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	owner, err := srv.store.CreateUser(models.UserCreate{
		Email: "owner-stream@example.com", Name: "Stream Owner", Password: "correct-horse-battery-staple", Role: "member",
	})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	admin, err := srv.store.CreateUser(models.UserCreate{
		Email: "admin-stream@example.com", Name: "Stream Admin", Password: "correct-horse-battery-staple", Role: "admin",
	})
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "Stream WS", OwnerID: owner.ID})
	if err != nil {
		t.Fatalf("create ws: %v", err)
	}
	if err := srv.store.AddWorkspaceMember(ws.ID, owner.ID, "owner"); err != nil {
		t.Fatalf("add owner: %v", err)
	}
	coll, err := srv.store.CreateCollection(ws.ID, models.CollectionCreate{Name: "Tasks", Slug: "tasks", Prefix: "TASK"})
	if err != nil {
		t.Fatalf("create coll: %v", err)
	}
	item, err := srv.store.CreateItem(ws.ID, coll.ID, models.ItemCreate{Title: "Stream Item"})
	if err != nil {
		t.Fatalf("create item: %v", err)
	}

	ownerSess, err := srv.store.CreateSession(owner.ID, "web-test", "127.0.0.1", "stream-ua", webSessionTTL)
	if err != nil {
		t.Fatalf("owner session: %v", err)
	}
	adminSess, err := srv.store.CreateSession(admin.ID, "web-test", "127.0.0.1", "stream-ua", webSessionTTL)
	if err != nil {
		t.Fatalf("admin session: %v", err)
	}
	adminCookie := &http.Cookie{Name: sessionCookieName(false), Value: adminSess}

	openSSE := func(t *testing.T) (*http.Response, context.CancelFunc) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/events?workspace="+ws.Slug, nil)
		if err != nil {
			cancel()
			t.Fatalf("new sse req: %v", err)
		}
		req.AddCookie(adminCookie)
		req.Header.Set("User-Agent", "stream-ua")
		resp, err := ts.Client().Do(req)
		if err != nil {
			cancel()
			t.Fatalf("open sse: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			cancel()
			t.Fatalf("open sse status = %d, want 200", resp.StatusCode)
		}
		return resp, cancel
	}

	waitSSEClosed := func(t *testing.T, resp *http.Response, label string) {
		t.Helper()
		done := make(chan struct{})
		go func() {
			defer close(done)
			sc := bufio.NewScanner(resp.Body)
			for sc.Scan() {
			}
		}()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatalf("%s: SSE stream did not close in time", label)
		}
		resp.Body.Close()
	}

	waitWSClosed := func(t *testing.T, conn *websocket.Conn, label string) {
		t.Helper()
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				var ne net.Error
				if errors.As(err, &ne) && ne.Timeout() {
					t.Fatalf("%s: collab WS did not close in time (read timeout)", label)
				}
				return
			}
		}
	}

	// 1. Stop (revoke) closes both SSE and Collab immediately.
	if _, _, err := srv.store.CreateSupportGrant(ws.ID, owner.ID, "stop test", time.Hour, nowFn()); err != nil {
		t.Fatalf("create grant 1: %v", err)
	}
	sseResp, sseCancel := openSSE(t)
	defer sseCancel()
	wsConn, _, err := dialCollab(t, ts.URL, item.ID, []*http.Cookie{adminCookie}, "stream-ua")
	if err != nil {
		t.Fatalf("dial collab 1: %v", err)
	}
	defer wsConn.Close()

	// Revoke via HTTP DELETE so invalidateWorkspaceAccess kicks both streams.
	rr := doRequestWithCookieFrom(srv, http.MethodDelete, "/api/v1/workspaces/"+ws.Slug+"/support-access", nil, ownerSess, "127.0.0.1:12345")
	if rr.Code != http.StatusNoContent {
		// Fall back to direct session with matching UA.
		req := httptest.NewRequest(http.MethodDelete, "/api/v1/workspaces/"+ws.Slug+"/support-access", nil)
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set("User-Agent", "stream-ua")
		req.AddCookie(&http.Cookie{Name: sessionCookieName(false), Value: ownerSess})
		req.Header.Set("Origin", "http://example.com")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("revoke via HTTP: got %d %s", rec.Code, rec.Body.String())
		}
	}
	waitSSEClosed(t, sseResp, "revoke")
	waitWSClosed(t, wsConn, "revoke")

	// 2. Expiry closes both SSE and Collab at next re-check (no sweep run).
	setNow(time.Date(2031, 10, 1, 12, 0, 0, 0, time.UTC))
	if _, _, err := srv.store.CreateSupportGrant(ws.ID, owner.ID, "expiry test", time.Hour, nowFn()); err != nil {
		t.Fatalf("create grant 2: %v", err)
	}
	sseResp2, sseCancel2 := openSSE(t)
	defer sseCancel2()
	wsConn2, _, err := dialCollab(t, ts.URL, item.ID, []*http.Cookie{adminCookie}, "stream-ua")
	if err != nil {
		t.Fatalf("dial collab 2: %v", err)
	}
	defer wsConn2.Close()

	setNow(time.Date(2031, 10, 1, 13, 0, 0, 0, time.UTC))
	waitSSEClosed(t, sseResp2, "expiry")
	waitWSClosed(t, wsConn2, "expiry")

	// 3. Failed grant read on re-check MUST close both streams for a support view.
	setNow(time.Date(2031, 10, 1, 14, 0, 0, 0, time.UTC))
	if _, _, err := srv.store.CreateSupportGrant(ws.ID, owner.ID, "fault test", time.Hour, nowFn()); err != nil {
		t.Fatalf("create grant 3: %v", err)
	}
	sseResp3, sseCancel3 := openSSE(t)
	defer sseCancel3()
	wsConn3, _, err := dialCollab(t, ts.URL, item.ID, []*http.Cookie{adminCookie}, "stream-ua")
	if err != nil {
		t.Fatalf("dial collab 3: %v", err)
	}
	defer wsConn3.Close()

	viewFault := func() error { return errors.New("injected grant read failure") }
	srv.supportViewFault.Store(&viewFault)
	t.Cleanup(func() { srv.supportViewFault.Store(nil) })
	waitSSEClosed(t, sseResp3, "read-error")
	waitWSClosed(t, wsConn3, "read-error")
	srv.supportViewFault.Store(nil)

	// 4. Failed credential liveness check (credentialUnknown) closes support-view SSE
	// while keeping a regular member's SSE stream open (positive control).
	sseResp4, sseCancel4 := openSSE(t)
	defer sseCancel4()

	// Positive control: owner's SSE stream stays open through the same credentialUnknown fault.
	ownerCtx, ownerCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer ownerCancel()
	ownerReq, err := http.NewRequestWithContext(ownerCtx, http.MethodGet, ts.URL+"/api/v1/events?workspace="+ws.Slug, nil)
	if err != nil {
		t.Fatalf("new owner sse req: %v", err)
	}
	ownerReq.AddCookie(&http.Cookie{Name: sessionCookieName(false), Value: ownerSess})
	ownerReq.Header.Set("User-Agent", "stream-ua")
	ownerSSEResp, err := ts.Client().Do(ownerReq)
	if err != nil || ownerSSEResp.StatusCode != http.StatusOK {
		t.Fatalf("open owner sse: resp=%v err=%v", ownerSSEResp, err)
	}
	defer ownerSSEResp.Body.Close()
	ownerLines := make(chan string, 64)
	go func() {
		defer close(ownerLines)
		sc := bufio.NewScanner(ownerSSEResp.Body)
		for sc.Scan() {
			ownerLines <- sc.Text()
		}
	}()

	credFault := func() error { return errors.New("injected session lookup failure") }
	srv.sessionLivenessFault.Store(&credFault)
	t.Cleanup(func() { srv.sessionLivenessFault.Store(nil) })

	waitSSEClosed(t, sseResp4, "credential-unknown")

	// Prove owner's SSE stream is still alive and delivering events after the revalidation ticks fired.
	srv.events.Publish(events.Event{
		Type:        events.ItemUpdated,
		WorkspaceID: ws.ID,
		ItemID:      item.ID,
		Collection:  coll.Slug,
	})
	deadline := time.After(2 * time.Second)
	gotOwnerEvent := false
	for !gotOwnerEvent {
		select {
		case line, ok := <-ownerLines:
			if !ok {
				t.Fatal("owner SSE stream closed unexpectedly on credentialUnknown")
			}
			if strings.Contains(line, item.ID) {
				gotOwnerEvent = true
			}
		case <-deadline:
			t.Fatal("owner SSE stream did not receive event during credentialUnknown (positive control failed)")
		}
	}
	srv.sessionLivenessFault.Store(nil)
}

// TestSupportAccess_ShareStreamSurvivesGrantReadError: an admin who has only an
// ordinary share keeps the event stream when the support grant cannot be read.
// A support view in the same state is closed.
func TestSupportAccess_ShareStreamSurvivesGrantReadError(t *testing.T) {
	srv := testServer(t)
	owner, err := srv.store.CreateUser(models.UserCreate{
		Email: "owner-share@example.com", Name: "Share Owner", Password: "correct-horse-battery-staple", Role: "member",
	})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	admin, err := srv.store.CreateUser(models.UserCreate{
		Email: "admin-share@example.com", Name: "Share Admin", Password: "correct-horse-battery-staple", Role: "admin",
	})
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "Share WS", OwnerID: owner.ID})
	if err != nil {
		t.Fatalf("create ws: %v", err)
	}
	coll, err := srv.store.CreateCollection(ws.ID, models.CollectionCreate{Name: "Tasks", Slug: "tasks", Prefix: "TASK"})
	if err != nil {
		t.Fatalf("create coll: %v", err)
	}
	if _, err := srv.store.CreateCollectionGrant(ws.ID, coll.ID, admin.ID, "view", owner.ID); err != nil {
		t.Fatalf("share collection: %v", err)
	}
	r := httptest.NewRequest(http.MethodGet, "/api/v1/events?workspace="+ws.Slug, nil)
	r = r.WithContext(WithCurrentUser(r.Context(), admin))

	if ok, grant := srv.sseSubscriberAccessCheck(r, ws.ID, false); !ok || grant != nil {
		t.Fatalf("share, reads work: ok=%v grant=%v, want open without a grant", ok, grant)
	}
	fault := func() error { return errors.New("injected grant read failure") }
	srv.supportViewFault.Store(&fault)
	t.Cleanup(func() { srv.supportViewFault.Store(nil) })
	if ok, grant := srv.sseSubscriberAccessCheck(r, ws.ID, false); !ok || grant != nil {
		t.Errorf("share, grant read error: ok=%v grant=%v, want open without a grant", ok, grant)
	}
	if ok, _ := srv.sseSubscriberAccessCheck(r, ws.ID, true); ok {
		t.Error("support view, grant read error: stream stayed open")
	}
	if v := srv.computeSSEVisibility(r, ws.ID); v.visibleSlugSet == nil || len(v.visibleSlugSet) != 0 {
		t.Errorf("events while the grant cannot be read: visible %v, want none", v.visibleSlugSet)
	}
}

// TestSupportAccess_CollabDropsWritesAndControlFrames covers the editor connection:
// under a support grant, sending a real Yjs sync update frame
// and applier control frames produces zero new item_yjs_updates rows and no
// rebroadcast to a co-present peer, while a positive-control editor member's
// Yjs update frames ARE persisted and rebroadcast to the same owner connection.
func TestSupportAccess_CollabDropsWritesAndControlFrames(t *testing.T) {
	t.Setenv("PAD_DISABLE_RATE_LIMITS", "1")
	srv := testServerWithCollab(t)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	owner, err := srv.store.CreateUser(models.UserCreate{
		Email: "owner-cw@example.com", Name: "Owner CW", Password: "correct-horse-battery-staple", Role: "member",
	})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	editor, err := srv.store.CreateUser(models.UserCreate{
		Email: "editor-cw@example.com", Name: "Editor CW", Password: "correct-horse-battery-staple", Role: "member",
	})
	if err != nil {
		t.Fatalf("create editor: %v", err)
	}
	admin, err := srv.store.CreateUser(models.UserCreate{
		Email: "admin-cw@example.com", Name: "Admin CW", Password: "correct-horse-battery-staple", Role: "admin",
	})
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "Collab Write WS", OwnerID: owner.ID})
	if err != nil {
		t.Fatalf("create ws: %v", err)
	}
	if err := srv.store.AddWorkspaceMember(ws.ID, owner.ID, "owner"); err != nil {
		t.Fatalf("add owner: %v", err)
	}
	if err := srv.store.AddWorkspaceMember(ws.ID, editor.ID, "editor"); err != nil {
		t.Fatalf("add editor: %v", err)
	}
	coll, err := srv.store.CreateCollection(ws.ID, models.CollectionCreate{Name: "Tasks", Slug: "tasks", Prefix: "TASK"})
	if err != nil {
		t.Fatalf("create coll: %v", err)
	}
	item, err := srv.store.CreateItem(ws.ID, coll.ID, models.ItemCreate{Title: "Collab Target"})
	if err != nil {
		t.Fatalf("create item: %v", err)
	}
	if _, _, err := srv.store.CreateSupportGrant(ws.ID, owner.ID, "inspect", time.Hour, time.Now().UTC()); err != nil {
		t.Fatalf("create grant: %v", err)
	}

	ownerSess, err := srv.store.CreateSession(owner.ID, "web-test", "127.0.0.1", "cw-ua", webSessionTTL)
	if err != nil {
		t.Fatalf("owner session: %v", err)
	}
	editorSess, err := srv.store.CreateSession(editor.ID, "web-test", "127.0.0.1", "cw-ua", webSessionTTL)
	if err != nil {
		t.Fatalf("editor session: %v", err)
	}
	adminSess, err := srv.store.CreateSession(admin.ID, "web-test", "127.0.0.1", "cw-ua", webSessionTTL)
	if err != nil {
		t.Fatalf("admin session: %v", err)
	}

	ownerConn, _, err := dialCollab(t, ts.URL, item.ID, []*http.Cookie{{Name: sessionCookieName(false), Value: ownerSess}}, "cw-ua")
	if err != nil {
		t.Fatalf("dial owner: %v", err)
	}
	defer ownerConn.Close()
	editorConn, _, err := dialCollab(t, ts.URL, item.ID, []*http.Cookie{{Name: sessionCookieName(false), Value: editorSess}}, "cw-ua")
	if err != nil {
		t.Fatalf("dial editor: %v", err)
	}
	defer editorConn.Close()
	adminConn, _, err := dialCollab(t, ts.URL, item.ID, []*http.Cookie{{Name: sessionCookieName(false), Value: adminSess}}, "cw-ua")
	if err != nil {
		t.Fatalf("dial admin: %v", err)
	}
	defer adminConn.Close()

	// Read ownerConn in one dedicated goroutine for the entire test with NO read
	// deadlines, so gorilla/websocket never caches a deadline error.
	type wsFrame struct {
		mt   int
		data []byte
	}
	ownerFrames := make(chan wsFrame, 64)
	ownerReaderDone := make(chan struct{})
	go func() {
		defer close(ownerReaderDone)
		for {
			mt, data, rerr := ownerConn.ReadMessage()
			if rerr != nil {
				return
			}
			cp := append([]byte(nil), data...)
			ownerFrames <- wsFrame{mt: mt, data: cp}
		}
	}()
	t.Cleanup(func() {
		_ = ownerConn.Close()
		<-ownerReaderDone
	})

	countOps := func() int {
		t.Helper()
		var n int
		if err := srv.store.DB().QueryRow(`SELECT COUNT(*) FROM item_yjs_updates WHERE item_id = ?`, item.ID).Scan(&n); err != nil {
			t.Fatalf("count item_yjs_updates: %v", err)
		}
		return n
	}

	waitOwnerBinary := func(want []byte, forbid []byte, label string) {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for {
			select {
			case f := <-ownerFrames:
				if f.mt == websocket.BinaryMessage {
					if forbid != nil && bytes.Equal(f.data, forbid) {
						t.Fatalf("%s: forbidden support-view frame was rebroadcast to owner", label)
					}
					if bytes.Equal(f.data, want) {
						return
					}
				}
			case <-ownerReaderDone:
				t.Fatalf("%s: owner connection closed before receiving expected frame", label)
			case <-deadline:
				t.Fatalf("%s: timed out waiting for owner to receive expected frame", label)
			}
		}
	}

	// Positive control 1: editor sends a real Yjs sync update frame; owner receives it and a row is stored.
	editorFrame1 := []byte{0x00, 0x02, 0x04, 0x11, 0x22, 0x33, 0x44}
	if err := editorConn.WriteMessage(websocket.BinaryMessage, editorFrame1); err != nil {
		t.Fatalf("write editorFrame1: %v", err)
	}
	waitOwnerBinary(editorFrame1, nil, "positive-control-1")
	if got := countOps(); got != 1 {
		t.Fatalf("after editorFrame1: item_yjs_updates = %d, want 1", got)
	}

	// Support-view admin sends a DIFFERENT Yjs sync update frame + applier control frames.
	adminSyncFrame := []byte{0x00, 0x02, 0x04, 0x01, 0x02, 0x03, 0x04}
	if err := adminConn.WriteMessage(websocket.BinaryMessage, adminSyncFrame); err != nil {
		t.Fatalf("write admin sync frame: %v", err)
	}
	for _, ctl := range []collab.ControlMessage{
		{Type: collab.ControlMessageApplierApplyStart, RequestID: "req-1"},
		{Type: collab.ControlMessageApplierAck, RequestID: "req-1"},
		{Type: collab.ControlMessageApplierRefuse, RequestID: "req-1"},
	} {
		raw, _ := json.Marshal(ctl)
		if err := adminConn.WriteMessage(websocket.TextMessage, raw); err != nil {
			t.Fatalf("write control frame %s: %v", ctl.Type, err)
		}
	}
	// Barrier on adminConn proves the server's readLoop processed every frame above in order.
	barrierRaw, _ := json.Marshal(collab.ControlMessage{Type: collab.ControlMessageBarrier, N: 7})
	if err := adminConn.WriteMessage(websocket.TextMessage, barrierRaw); err != nil {
		t.Fatalf("write barrier: %v", err)
	}
	_ = adminConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	gotBarrierAck := false
	for !gotBarrierAck {
		mt, data, err := adminConn.ReadMessage()
		if err != nil {
			t.Fatalf("waiting for barrier_ack: %v", err)
		}
		if mt == websocket.TextMessage {
			var msg collab.ControlMessage
			if json.Unmarshal(data, &msg) == nil && msg.Type == collab.ControlMessageBarrierAck && msg.N == 7 {
				gotBarrierAck = true
			}
		}
	}

	// Verify support-view frames persisted ZERO new rows (still 1 from editorFrame1).
	if got := countOps(); got != 1 {
		t.Fatalf("after support-view write: item_yjs_updates = %d, want 1 (zero new rows)", got)
	}

	// Positive control 2: editor sends a second distinct Yjs frame; owner receives it
	// (proving ownerConn is still live and ordered broadcasts have flushed) without
	// ever seeing adminSyncFrame, and row count increases by 1 to 2.
	editorFrame2 := []byte{0x00, 0x02, 0x04, 0x55, 0x66, 0x77, 0x88}
	if err := editorConn.WriteMessage(websocket.BinaryMessage, editorFrame2); err != nil {
		t.Fatalf("write editorFrame2: %v", err)
	}
	waitOwnerBinary(editorFrame2, adminSyncFrame, "positive-control-2")
	if got := countOps(); got != 2 {
		t.Fatalf("after editorFrame2: item_yjs_updates = %d, want 2", got)
	}
}

func TestSupportAccess_GetReturnsUseCountAbove200(t *testing.T) {
	t.Setenv("PAD_DISABLE_RATE_LIMITS", "1")
	srv := testServer(t)
	nowFn, _ := newTestClock(time.Date(2031, 11, 20, 10, 0, 0, 0, time.UTC))
	srv.clock.Store(&nowFn)

	owner, err := srv.store.CreateUser(models.UserCreate{
		Email: "owner-uc200@example.com", Name: "Owner UC200", Password: "correct-horse-battery-staple", Role: "member",
	})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	admin, err := srv.store.CreateUser(models.UserCreate{
		Email: "admin-uc200@example.com", Name: "Admin UC200", Password: "correct-horse-battery-staple", Role: "admin",
	})
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "UC200 WS", OwnerID: owner.ID})
	if err != nil {
		t.Fatalf("create ws: %v", err)
	}
	if err := srv.store.AddWorkspaceMember(ws.ID, owner.ID, "owner"); err != nil {
		t.Fatalf("add owner: %v", err)
	}
	grant, _, err := srv.store.CreateSupportGrant(ws.ID, owner.ID, "over 200", 24*time.Hour, nowFn())
	if err != nil {
		t.Fatalf("create grant: %v", err)
	}
	const totalUses = 205
	for i := 0; i < totalUses; i++ {
		if _, err := srv.store.RecordSupportUseQ(srv.store.DB(), grant.ID, admin.ID, models.SupportAccessKindItem, fmt.Sprintf("item-%03d", i), nowFn().Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatalf("record use %d: %v", i, err)
		}
	}

	ownerSess, err := srv.store.CreateSession(owner.ID, "web-test", "192.0.2.1", "", webSessionTTL)
	if err != nil {
		t.Fatalf("owner session: %v", err)
	}
	rr := doRequestWithCookie(srv, http.MethodGet, "/api/v1/workspaces/"+ws.Slug+"/support-access", nil, ownerSess)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET support-access: %d %s", rr.Code, rr.Body.String())
	}
	var resp supportAccessWorkspaceResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Open == nil {
		t.Fatal("expected open grant")
	}
	if resp.Open.UseCount != totalUses {
		t.Fatalf("open.use_count = %d, want %d", resp.Open.UseCount, totalUses)
	}
	if len(resp.Open.Uses) != 200 {
		t.Fatalf("len(open.uses) = %d, want 200", len(resp.Open.Uses))
	}

	// End the grant and confirm history carries use_count == 205 too.
	if _, _, err := srv.store.EndSupportGrant(ws.ID, owner.ID, nowFn().Add(time.Hour)); err != nil {
		t.Fatalf("end grant: %v", err)
	}
	rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/workspaces/"+ws.Slug+"/support-access", nil, ownerSess)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET support-access after end: %d %s", rr.Code, rr.Body.String())
	}
	var respAfter supportAccessWorkspaceResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &respAfter); err != nil {
		t.Fatalf("unmarshal after end: %v", err)
	}
	if respAfter.Open != nil || len(respAfter.History) != 1 {
		t.Fatalf("expected 1 history grant and nil open, got open=%v len=%d", respAfter.Open, len(respAfter.History))
	}
	if respAfter.History[0].UseCount != totalUses || len(respAfter.History[0].Uses) != 200 {
		t.Fatalf("history[0]: use_count=%d len(uses)=%d, want %d / 200", respAfter.History[0].UseCount, len(respAfter.History[0].Uses), totalUses)
	}
}

// TestSupportAccess_UsesAuditAndMemberFeeds covers uses, audit rows and member feeds:
// hourly deduplication, second hour writes a new row, refusal (503) when
// recording fails without running handler, audit metadata contains no title/
// search text/note/attachment name and empty document_id, member feeds hide
// all support_access.* rows while /audit-log keeps them, and GET /support-access
// shows item_ref only when the requesting owner can see the item now and never
// shows an attachment name.
func TestSupportAccess_UsesAuditAndMemberFeeds(t *testing.T) {
	t.Setenv("PAD_DISABLE_RATE_LIMITS", "1")
	srv, _ := testServerWithAttachments(t)
	nowFn, setNow := newTestClock(time.Date(2031, 11, 1, 14, 10, 0, 0, time.UTC))
	srv.clock.Store(&nowFn)

	owner, err := srv.store.CreateUser(models.UserCreate{
		Email: "owner-use@example.com", Name: "Use Owner", Password: "correct-horse-battery-staple", Role: "member",
	})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	restrictedOwner, err := srv.store.CreateUser(models.UserCreate{
		Email: "rowner-use@example.com", Name: "Restricted Owner", Password: "correct-horse-battery-staple", Role: "member",
	})
	if err != nil {
		t.Fatalf("create restricted owner: %v", err)
	}
	admin, err := srv.store.CreateUser(models.UserCreate{
		Email: "admin-use@example.com", Name: "Use Admin", Password: "correct-horse-battery-staple", Role: "admin",
	})
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "Uses WS", OwnerID: owner.ID})
	if err != nil {
		t.Fatalf("create ws: %v", err)
	}
	if err := srv.store.AddWorkspaceMember(ws.ID, owner.ID, "owner"); err != nil {
		t.Fatalf("add owner: %v", err)
	}
	if err := srv.store.AddWorkspaceMember(ws.ID, restrictedOwner.ID, "owner"); err != nil {
		t.Fatalf("add restricted owner: %v", err)
	}
	collVis, err := srv.store.CreateCollection(ws.ID, models.CollectionCreate{Name: "Public", Slug: "public", Prefix: "PUB"})
	if err != nil {
		t.Fatalf("create collVis: %v", err)
	}
	collHidden, err := srv.store.CreateCollection(ws.ID, models.CollectionCreate{Name: "Hidden", Slug: "hidden", Prefix: "HID"})
	if err != nil {
		t.Fatalf("create collHidden: %v", err)
	}
	if err := srv.store.SetMemberCollectionAccess(ws.ID, restrictedOwner.ID, "specific", []string{collVis.ID}); err != nil {
		t.Fatalf("restrict second owner: %v", err)
	}

	secretTitle := "TopSecretItemTitleXYZ"
	secretSearch := "SuperSecretSearchQueryQRS"
	secretNote := "ConfidentialGrantNoteLMN"
	secretFilename := "private-payroll-2031.txt"

	itemHidden, err := srv.store.CreateItem(ws.ID, collHidden.ID, models.ItemCreate{Title: secretTitle, Content: secretSearch})
	if err != nil {
		t.Fatalf("create itemHidden: %v", err)
	}
	att := &models.Attachment{
		WorkspaceID: ws.ID,
		ItemID:      &itemHidden.ID,
		Filename:    secretFilename,
		MimeType:    "text/plain",
		SizeBytes:   5,
		ContentHash: "abc123",
		StorageKey:  "k1",
	}
	if err := srv.store.CreateAttachment(att); err != nil {
		t.Fatalf("create attachment: %v", err)
	}

	ownerSess, err := srv.store.CreateSession(owner.ID, "web-test", "192.0.2.1", "", webSessionTTL)
	if err != nil {
		t.Fatalf("owner session: %v", err)
	}
	restrictedOwnerSess, err := srv.store.CreateSession(restrictedOwner.ID, "web-test", "192.0.2.1", "", webSessionTTL)
	if err != nil {
		t.Fatalf("restricted owner session: %v", err)
	}
	adminSess, err := srv.store.CreateSession(admin.ID, "web-test", "192.0.2.1", "", webSessionTTL)
	if err != nil {
		t.Fatalf("admin session: %v", err)
	}

	// Create support grant via HTTP so granted audit row is written.
	rr := doRequestWithCookie(srv, http.MethodPost, "/api/v1/workspaces/"+ws.Slug+"/support-access", map[string]string{
		"duration": "24h",
		"note":     secretNote,
	}, ownerSess)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create grant: %d %s", rr.Code, rr.Body.String())
	}

	// Hour 1: hit list twice, item twice, search twice, attachment HEAD once.
	for i := 0; i < 2; i++ {
		if rr := doRequestWithCookie(srv, http.MethodGet, "/api/v1/workspaces/"+ws.Slug+"/items", nil, adminSess); rr.Code != http.StatusOK {
			t.Fatalf("list %d: %d %s", i, rr.Code, rr.Body.String())
		}
		if rr := doRequestWithCookie(srv, http.MethodGet, "/api/v1/workspaces/"+ws.Slug+"/items/"+itemHidden.Ref, nil, adminSess); rr.Code != http.StatusOK {
			t.Fatalf("item %d: %d %s", i, rr.Code, rr.Body.String())
		}
		if rr := doRequestWithCookie(srv, http.MethodGet, "/api/v1/search?q="+secretSearch+"&workspace="+ws.Slug, nil, adminSess); rr.Code != http.StatusOK {
			t.Fatalf("search %d: %d %s", i, rr.Code, rr.Body.String())
		}
	}
	// Attachment route records attachment use (even if blob bytes aren't in disk store; middleware records before handler runs).
	_ = doRequestWithCookie(srv, http.MethodHead, "/api/v1/workspaces/"+ws.Slug+"/attachments/"+att.ID, nil, adminSess)

	var useCountHour1 int
	if err := srv.store.DB().QueryRow(`SELECT COUNT(*) FROM support_access_uses`).Scan(&useCountHour1); err != nil {
		t.Fatalf("count uses hour 1: %v", err)
	}
	if useCountHour1 != 4 {
		t.Fatalf("hour 1 distinct use rows = %d, want 4 (list, item, search, attachment)", useCountHour1)
	}

	// Second hour writes another row.
	setNow(time.Date(2031, 11, 1, 15, 5, 0, 0, time.UTC))
	if rr := doRequestWithCookie(srv, http.MethodGet, "/api/v1/workspaces/"+ws.Slug+"/items/"+itemHidden.Ref, nil, adminSess); rr.Code != http.StatusOK {
		t.Fatalf("hour 2 item: %d %s", rr.Code, rr.Body.String())
	}
	var useCountHour2 int
	if err := srv.store.DB().QueryRow(`SELECT COUNT(*) FROM support_access_uses`).Scan(&useCountHour2); err != nil {
		t.Fatalf("count uses hour 2: %v", err)
	}
	if useCountHour2 != 5 {
		t.Fatalf("after hour 2 item read: use rows = %d, want 5", useCountHour2)
	}

	// Recording failure refuses request with 503 support_access_unavailable and does NOT run handler.
	recordFault := func() error { return errors.New("disk full") }
	srv.supportUseRecordFault.Store(&recordFault)
	rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/workspaces/"+ws.Slug+"/items/"+itemHidden.Ref, nil, adminSess)
	srv.supportUseRecordFault.Store(nil)
	if rr.Code != http.StatusServiceUnavailable || !strings.Contains(rr.Body.String(), "support_access_unavailable") {
		t.Fatalf("record failure: got %d %s, want 503 support_access_unavailable", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), secretTitle) {
		t.Fatalf("handler ran despite use recording failure: %s", rr.Body.String())
	}

	// Owner's GET /support-access shows item_ref for full owner, hides item_ref for restricted owner, and never shows attachment filename.
	rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/workspaces/"+ws.Slug+"/support-access", nil, ownerSess)
	if rr.Code != http.StatusOK {
		t.Fatalf("owner GET /support-access: %d %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), itemHidden.Ref) {
		t.Errorf("full owner should see item_ref %s in uses: %s", itemHidden.Ref, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), secretFilename) {
		t.Errorf("GET /support-access leaked attachment filename: %s", rr.Body.String())
	}

	rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/workspaces/"+ws.Slug+"/support-access", nil, restrictedOwnerSess)
	if rr.Code != http.StatusOK {
		t.Fatalf("restricted owner GET /support-access: %d %s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), itemHidden.Ref) {
		t.Errorf("restricted owner must NOT see hidden item_ref %s: %s", itemHidden.Ref, rr.Body.String())
	}

	// Audit log contains granted + used rows with empty document_id and NO sensitive text.
	rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/audit-log?workspace_id="+ws.ID, nil, adminSess)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /audit-log: %d %s", rr.Code, rr.Body.String())
	}
	auditBody := rr.Body.String()
	for _, forbidden := range []string{secretTitle, secretSearch, secretNote, secretFilename} {
		if strings.Contains(auditBody, forbidden) {
			t.Errorf("audit log leaked %q: %s", forbidden, auditBody)
		}
	}
	var auditRows []models.Activity
	if err := json.Unmarshal(rr.Body.Bytes(), &auditRows); err != nil {
		t.Fatalf("unmarshal audit log: %v", err)
	}
	seenActions := map[string]int{}
	for _, a := range auditRows {
		if strings.HasPrefix(a.Action, "support_access.") {
			seenActions[a.Action]++
			if a.DocumentID != "" {
				t.Errorf("support_access audit row %s has non-empty document_id %q", a.Action, a.DocumentID)
			}
		}
	}
	if seenActions[models.ActionSupportAccessGranted] != 1 {
		t.Errorf("audit granted count = %d, want 1", seenActions[models.ActionSupportAccessGranted])
	}
	if seenActions[models.ActionSupportAccessUsed] != 5 {
		t.Errorf("audit used count = %d, want 5", seenActions[models.ActionSupportAccessUsed])
	}

	// No member-readable feed may show ANY support_access.* row.
	for _, ep := range []string{
		"/api/v1/workspaces/" + ws.Slug + "/activity",
		"/api/v1/workspaces/" + ws.Slug + "/dashboard",
		"/api/v1/workspaces/" + ws.Slug + "/catch-up",
		"/api/v1/workspaces/" + ws.Slug + "/changes?since=0",
		"/api/v1/workspaces/" + ws.Slug + "/standup",
	} {
		rr = doRequestWithCookie(srv, http.MethodGet, ep, nil, ownerSess)
		if rr.Code != http.StatusOK {
			t.Fatalf("member feed %s: status=%d body=%s", ep, rr.Code, rr.Body.String())
		}
		if strings.Contains(rr.Body.String(), "support_access.") {
			t.Errorf("member feed %s leaked support_access row: %s", ep, rr.Body.String())
		}
	}
}

// TestSupportAccess_MemberAndShareParity covers members and shares:
// an admin who is a member (viewer, restricted editor, owner) or who holds a
// share gets the exact same access as a non-admin in that position, with and
// without an open support grant (and when NOT a member, an open support grant
// wins over a share).
func TestSupportAccess_MemberAndShareParity(t *testing.T) {
	t.Setenv("PAD_DISABLE_RATE_LIMITS", "1")
	srv := testServer(t)

	owner, err := srv.store.CreateUser(models.UserCreate{
		Email: "owner-par@example.com", Name: "Owner", Password: "correct-horse-battery-staple", Role: "member",
	})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "Parity WS", OwnerID: owner.ID})
	if err != nil {
		t.Fatalf("create ws: %v", err)
	}
	if err := srv.store.AddWorkspaceMember(ws.ID, owner.ID, "owner"); err != nil {
		t.Fatalf("add owner: %v", err)
	}
	coll1, err := srv.store.CreateCollection(ws.ID, models.CollectionCreate{Name: "Tasks", Slug: "tasks", Prefix: "TASK"})
	if err != nil {
		t.Fatalf("create coll1: %v", err)
	}
	coll2, err := srv.store.CreateCollection(ws.ID, models.CollectionCreate{Name: "Docs", Slug: "docs", Prefix: "DOC"})
	if err != nil {
		t.Fatalf("create coll2: %v", err)
	}
	item1, err := srv.store.CreateItem(ws.ID, coll1.ID, models.ItemCreate{Title: "Task One"})
	if err != nil {
		t.Fatalf("create item1: %v", err)
	}
	item2, err := srv.store.CreateItem(ws.ID, coll2.ID, models.ItemCreate{Title: "Doc Secret"})
	if err != nil {
		t.Fatalf("create item2: %v", err)
	}

	makePair := func(prefix string) (adminU, plainU *models.User, adminSess, plainSess string) {
		a, err := srv.store.CreateUser(models.UserCreate{
			Email: prefix + "-admin@example.com", Name: prefix + " Admin", Password: "correct-horse-battery-staple", Role: "admin",
		})
		if err != nil {
			t.Fatalf("create admin %s: %v", prefix, err)
		}
		p, err := srv.store.CreateUser(models.UserCreate{
			Email: prefix + "-plain@example.com", Name: prefix + " Plain", Password: "correct-horse-battery-staple", Role: "member",
		})
		if err != nil {
			t.Fatalf("create plain %s: %v", prefix, err)
		}
		as, err := srv.store.CreateSession(a.ID, "web-test", "192.0.2.1", "", webSessionTTL)
		if err != nil {
			t.Fatalf("admin sess %s: %v", prefix, err)
		}
		ps, err := srv.store.CreateSession(p.ID, "web-test", "192.0.2.1", "", webSessionTTL)
		if err != nil {
			t.Fatalf("plain sess %s: %v", prefix, err)
		}
		return a, p, as, ps
	}

	// 1. Viewer member pair
	vAdmin, vPlain, vAdminSess, vPlainSess := makePair("viewer")
	for _, id := range []string{vAdmin.ID, vPlain.ID} {
		if err := srv.store.AddWorkspaceMember(ws.ID, id, "viewer"); err != nil {
			t.Fatalf("add viewer: %v", err)
		}
	}
	// 2. Restricted editor member pair (coll1 only)
	reAdmin, rePlain, reAdminSess, rePlainSess := makePair("reditor")
	for _, id := range []string{reAdmin.ID, rePlain.ID} {
		if err := srv.store.AddWorkspaceMember(ws.ID, id, "editor"); err != nil {
			t.Fatalf("add editor: %v", err)
		}
		if err := srv.store.SetMemberCollectionAccess(ws.ID, id, "specific", []string{coll1.ID}); err != nil {
			t.Fatalf("restrict editor: %v", err)
		}
	}
	// 3. Owner member pair
	oAdmin, oPlain, oAdminSess, oPlainSess := makePair("owner2")
	for _, id := range []string{oAdmin.ID, oPlain.ID} {
		if err := srv.store.AddWorkspaceMember(ws.ID, id, "owner"); err != nil {
			t.Fatalf("add owner2: %v", err)
		}
	}
	// 4. Share-only non-member pair (view grant on item1 only)
	sAdmin, sPlain, sAdminSess, sPlainSess := makePair("share")
	for _, id := range []string{sAdmin.ID, sPlain.ID} {
		if _, err := srv.store.CreateItemGrant(ws.ID, item1.ID, id, "view", owner.ID); err != nil {
			t.Fatalf("create item grant: %v", err)
		}
	}

	assertSameStatus := func(label, method, path string, body any, aSess, pSess string) {
		t.Helper()
		aRR := doRequestWithCookie(srv, method, path, body, aSess)
		pRR := doRequestWithCookie(srv, method, path, body, pSess)
		if aRR.Code != pRR.Code {
			t.Errorf("%s (%s %s): admin=%d plain=%d (adminBody=%s plainBody=%s)",
				label, method, path, aRR.Code, pRR.Code, aRR.Body.String(), pRR.Body.String())
		}
	}

	checkMembers := func(phase string) {
		// Viewer cannot edit item1, can read item1 & item2.
		assertSameStatus(phase+"/viewer read item1", http.MethodGet, "/api/v1/workspaces/"+ws.Slug+"/items/"+item1.Ref, nil, vAdminSess, vPlainSess)
		assertSameStatus(phase+"/viewer patch item1", http.MethodPatch, "/api/v1/workspaces/"+ws.Slug+"/items/"+item1.Ref, map[string]any{"title": "x"}, vAdminSess, vPlainSess)
		// Restricted editor can read/edit item1, CANNOT read or edit item2 (even with open support grant, because membership wins!).
		assertSameStatus(phase+"/reditor read item1", http.MethodGet, "/api/v1/workspaces/"+ws.Slug+"/items/"+item1.Ref, nil, reAdminSess, rePlainSess)
		assertSameStatus(phase+"/reditor read item2", http.MethodGet, "/api/v1/workspaces/"+ws.Slug+"/items/"+item2.Ref, nil, reAdminSess, rePlainSess)
		assertSameStatus(phase+"/reditor patch item2", http.MethodPatch, "/api/v1/workspaces/"+ws.Slug+"/items/"+item2.Ref, map[string]any{"title": "x"}, reAdminSess, rePlainSess)
		if rr := doRequestWithCookie(srv, http.MethodGet, "/api/v1/workspaces/"+ws.Slug+"/items/"+item2.Ref, nil, reAdminSess); rr.Code != http.StatusNotFound {
			t.Errorf("%s: restricted editor admin saw hidden item2: %d", phase, rr.Code)
		}
		// Owner can manage workspace.
		assertSameStatus(phase+"/owner read item2", http.MethodGet, "/api/v1/workspaces/"+ws.Slug+"/items/"+item2.Ref, nil, oAdminSess, oPlainSess)
		assertSameStatus(phase+"/owner get support-access", http.MethodGet, "/api/v1/workspaces/"+ws.Slug+"/support-access", nil, oAdminSess, oPlainSess)
	}

	// Phase 1: WITHOUT an open support grant.
	checkMembers("no-grant")
	// Share-only admin matches plain guest: sees item1, 404 on item2, 403 on patch item1.
	assertSameStatus("no-grant/share read item1", http.MethodGet, "/api/v1/workspaces/"+ws.Slug+"/items/"+item1.Ref, nil, sAdminSess, sPlainSess)
	assertSameStatus("no-grant/share read item2", http.MethodGet, "/api/v1/workspaces/"+ws.Slug+"/items/"+item2.Ref, nil, sAdminSess, sPlainSess)
	assertSameStatus("no-grant/share patch item1", http.MethodPatch, "/api/v1/workspaces/"+ws.Slug+"/items/"+item1.Ref, map[string]any{"title": "x"}, sAdminSess, sPlainSess)

	// Phase 2: WITH an open support grant.
	if _, _, err := srv.store.CreateSupportGrant(ws.ID, owner.ID, "parity test", time.Hour, time.Now().UTC()); err != nil {
		t.Fatalf("create grant: %v", err)
	}
	// Membership STILL wins for all member admins (including restricted editor!).
	checkMembers("with-grant")
	// Non-member admin with a share: open support grant WINS over shares, so they now see item2 in view-only support mode!
	if rr := doRequestWithCookie(srv, http.MethodGet, "/api/v1/workspaces/"+ws.Slug+"/items/"+item2.Ref, nil, sAdminSess); rr.Code != http.StatusOK {
		t.Errorf("with-grant: non-member admin with share should get support view on item2, got %d %s", rr.Code, rr.Body.String())
	}
	if rr := doRequestWithCookie(srv, http.MethodGet, "/api/v1/workspaces/"+ws.Slug+"/items/"+item2.Ref, nil, sPlainSess); rr.Code != http.StatusNotFound {
		t.Errorf("with-grant: plain guest must still get 404 on item2, got %d", rr.Code)
	}
}

// A ref from before a move still opens the item, so the use must name the item
// it opened, under its current ref.
func TestSupportAccess_UseThroughAMovedRefNamesTheItem(t *testing.T) {
	t.Setenv("PAD_DISABLE_RATE_LIMITS", "1")
	srv := testServer(t)
	owner := mkUserRole(t, srv, "owner-moved@example.com", "member")
	admin := mkUserRole(t, srv, "admin-moved@example.com", "admin")
	ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "Moved WS", OwnerID: owner.ID})
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	if err := srv.store.AddWorkspaceMember(ws.ID, owner.ID, "owner"); err != nil {
		t.Fatalf("add owner: %v", err)
	}
	from, err := srv.store.CreateCollection(ws.ID, models.CollectionCreate{Name: "From", Slug: "from", Prefix: "FROM"})
	if err != nil {
		t.Fatalf("create from: %v", err)
	}
	to, err := srv.store.CreateCollection(ws.ID, models.CollectionCreate{Name: "To", Slug: "to", Prefix: "TO"})
	if err != nil {
		t.Fatalf("create to: %v", err)
	}
	item, err := srv.store.CreateItem(ws.ID, from.ID, models.ItemCreate{Title: "Moved item"})
	if err != nil {
		t.Fatalf("create item: %v", err)
	}
	moved, err := srv.store.MoveItem(item.ID, to.ID, `{}`)
	if err != nil {
		t.Fatalf("move item: %v", err)
	}
	if moved.Ref == item.Ref {
		t.Fatalf("premise: the move kept ref %s", item.Ref)
	}
	grant, _, err := srv.store.CreateSupportGrant(ws.ID, owner.ID, "", time.Hour, time.Now().UTC())
	if err != nil {
		t.Fatalf("create grant: %v", err)
	}
	sess, err := srv.store.CreateSession(admin.ID, "web-test", "192.0.2.1", "", webSessionTTL)
	if err != nil {
		t.Fatalf("admin session: %v", err)
	}

	rr := doRequestWithCookie(srv, http.MethodGet, "/api/v1/workspaces/"+ws.Slug+"/items/"+item.Ref, nil, sess)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), item.ID) {
		t.Fatalf("premise: GET by the old ref %s: %d %s", item.Ref, rr.Code, rr.Body.String())
	}
	var objectID, meta string
	if err := srv.store.DB().QueryRow(`SELECT object_id FROM support_access_uses WHERE grant_id = ? AND kind = 'item'`, grant.ID).Scan(&objectID); err != nil {
		t.Fatalf("read use: %v", err)
	}
	if err := srv.store.DB().QueryRow(`SELECT metadata FROM activities WHERE action = ?`, models.ActionSupportAccessUsed).Scan(&meta); err != nil {
		t.Fatalf("read audit row: %v", err)
	}
	if objectID != item.ID || !strings.Contains(meta, `"item_ref":"`+moved.Ref+`"`) {
		t.Errorf("use object_id = %q, audit = %s; want item %s as %s", objectID, meta, item.ID, moved.Ref)
	}
}
