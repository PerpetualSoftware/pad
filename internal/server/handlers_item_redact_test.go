package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/collab"
	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"
)

func redactAPIWorld(t *testing.T) (*Server, string, *models.Workspace, *models.Item) {
	t.Helper()
	srv := testServer(t)
	token := bootstrapFirstUser(t, srv, "zqx7k9w2@example.test", "Synthetic")
	u, err := srv.store.GetUserByEmail("zqx7k9w2@example.test")
	if err != nil {
		t.Fatal(err)
	}
	ws := mustWorkspace(t, srv, "Census", u.ID)
	col := mustCollection(t, srv, ws.ID, "Tasks")
	item, err := srv.store.CreateItem(ws.ID, col.ID, models.ItemCreate{Title: "Subject", Content: "zqx7k9w2"})
	if err != nil {
		t.Fatal(err)
	}
	body := "zqx7k9w2 revised"
	item, err = srv.store.UpdateItem(item.ID, models.ItemUpdate{Content: &body, ForceVersion: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = srv.store.CreateComment(ws.ID, item.ID, u.ID, models.CommentCreate{Body: "zqx7k9w2"}); err != nil {
		t.Fatal(err)
	}
	if _, err = srv.store.CreateActivity(models.Activity{WorkspaceID: ws.ID, DocumentID: item.ID, Action: "updated", Actor: "user", Source: "web", Metadata: `{"changes":"zqx7k9w2"}`}); err != nil {
		t.Fatal(err)
	}
	return srv, token, ws, item
}

func TestRedactAcceptanceAPI(t *testing.T) {
	srv, token, ws, item := redactAPIWorld(t)
	base := "/api/v1/workspaces/" + ws.Slug
	path := base + "/items/" + item.Slug
	reads := []string{path, path + "/versions", path + "/comments", base + "/activity", "/api/v1/search?q=zqx7k9w2"}
	for _, p := range reads {
		rr := rawReq(srv, "GET", p, token, "", "")
		if rr.Code != 200 || !strings.Contains(rr.Body.String(), "zqx7k9w2") {
			t.Fatalf("precondition %s: status %d", p, rr.Code)
		}
	}
	rr := rawReq(srv, "POST", path+"/redact", token, "", `{"match":"zqx7k9w2"}`)
	if rr.Code != 200 {
		t.Fatalf("redact: %d %s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), "zqx7k9w2") {
		t.Fatal("response echoes match")
	}
	for _, p := range reads {
		rr := rawReq(srv, "GET", p, token, "", "")
		if rr.Code != 200 || strings.Contains(rr.Body.String(), "zqx7k9w2") {
			t.Fatalf("read still carries token: %s status %d", p, rr.Code)
		}
	}
}

func TestRedactPermissionMatrix(t *testing.T) {
	srv, token, ws, item := redactAPIWorld(t)
	for _, cookie := range []bool{false, true} {
		bearer, c := "", token
		if !cookie {
			bearer, c = token, ""
		}
		rr := rawReq(srv, "POST", "/api/v1/workspaces/"+ws.Slug+"/items/"+item.Slug+"/redact", bearer, c, `{"match":"zqx7k9w2","dry_run":true}`)
		if rr.Code != 200 {
			t.Fatalf("owner session: %d", rr.Code)
		}
	}
	for _, tc := range []struct {
		name, kind, role, agent string
		status                  int
		code                    string
	}{
		{"editor", authKindSessionBearer, "editor", "", 403, "forbidden"},
		{"viewer", authKindSessionBearer, "viewer", "", 403, "forbidden"},
		{"agent", authKindSessionBearer, "owner", "synthetic", 403, "human_required"},
		{"pat", "api_token", "owner", "", 403, "session_required"},
		{"oauth", "oauth", "owner", "", 403, "session_required"},
		{"anonymous", "", "owner", "", 401, "unauthorized"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("POST", "/redact", strings.NewReader(`{"match":"zqx7k9w2","dry_run":true}`))
			ctx := context.WithValue(req.Context(), ctxResolvedWorkspaceID, ws.ID)
			ctx = context.WithValue(ctx, ctxWorkspaceRole, tc.role)
			ctx = context.WithValue(ctx, ctxAuthKind, tc.kind)
			rc := chi.NewRouteContext()
			rc.URLParams.Add("itemSlug", "missing")
			ctx = context.WithValue(ctx, chi.RouteCtxKey, rc)
			req = req.WithContext(ctx)
			req.Header.Set("X-Pad-Agent", tc.agent)
			rr := httptest.NewRecorder()
			srv.handleRedactItem(rr, req)
			if rr.Code != tc.status || !strings.Contains(rr.Body.String(), tc.code) {
				t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
			}
			if strings.Contains(rr.Body.String(), "zqx7k9w2") {
				t.Fatal("refusal echoes match")
			}
			if tc.agent != "" && !strings.Contains(rr.Body.String(), "run it from a terminal outside any agent harness, or from the web UI") {
				t.Fatal("missing human instructions")
			}
		})
	}
	path := "/api/v1/workspaces/" + ws.Slug + "/items/missing"
	get := rawReq(srv, "GET", path, token, "", "")
	redact := rawReq(srv, "POST", path+"/redact", token, "", `{"match":"zqx7k9w2"}`)
	if get.Code != 404 || redact.Body.String() != get.Body.String() {
		t.Fatal("missing item response differs")
	}
}

func TestRedactRefusalsNeverEchoMatch(t *testing.T) {
	srv, token, ws, item := redactAPIWorld(t)
	path := "/api/v1/workspaces/" + ws.Slug + "/items/" + item.Slug + "/redact"
	for _, body := range []map[string]any{{"match": "zqx7k9w2(", "regex": true}, {"match": "zqx7k9w2", "expected_total": -1}, {"match": "zqx7k9w2", "unknown": "zqx7k9w2"}, {"match": "zqx7k9w2", "expected_total": 9999}} {
		data, _ := json.Marshal(body)
		rr := rawReq(srv, "POST", path, token, "", string(data))
		if rr.Code < 400 {
			t.Fatal("accepted invalid request")
		}
		if strings.Contains(rr.Body.String(), "zqx7k9w2") {
			t.Fatal("refusal echoes match")
		}
	}
}

func TestRedactLiveRoomForceRefresh(t *testing.T) {
	srv, token, ws, item := redactAPIWorld(t)
	bus := collab.NewMemoryOpBus()
	t.Cleanup(bus.Close)
	rm := collab.NewRoomManager(srv.store, bus)
	t.Cleanup(rm.Close)
	srv.SetCollabRoomManager(rm)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	dial := func(seq int64) *websocket.Conn {
		t.Helper()
		u, _ := url.Parse(ts.URL)
		q := url.Values{}
		q.Set("schema_version", collab.DefaultSchemaVersion)
		q.Set("content_seq", fmt.Sprint(seq))
		h := http.Header{}
		h.Set("Authorization", "Bearer "+token)
		c, _, err := (&websocket.Dialer{HandshakeTimeout: 3 * time.Second}).Dial("ws://"+u.Host+"/api/v1/collab/"+item.ID+"?"+q.Encode(), h)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	peer := dial(item.Seq)
	if got := firstControl(t, peer).Type; got == collab.ControlMessageForceRefresh {
		t.Fatal("fresh join was refused")
	}
	rr := rawReq(srv, "POST", "/api/v1/workspaces/"+ws.Slug+"/items/"+item.Slug+"/redact", token, "", `{"match":"zqx7k9w2"}`)
	if rr.Code != 200 {
		t.Fatalf("redact: %d %s", rr.Code, rr.Body.String())
	}
	assertGotForceRefresh(t, peer)
	stale := dial(item.Seq)
	if got := firstControl(t, stale).Type; got != collab.ControlMessageForceRefresh {
		t.Fatalf("stale join: %s", got)
	}
}

func TestRedactRestrictedOwnerAndApp(t *testing.T) {
	f := newRestrictedOwnerVisibilityFixture(t)
	rr := doRequestWithCookie(f.srv, "POST", "/api/v1/workspaces/"+f.ws.Slug+"/items/missing/redact", map[string]any{"match": "zqx7k9w2"}, f.sessionToken)
	if rr.Code != 403 {
		t.Fatalf("restricted owner: %d", rr.Code)
	}
	req := httptest.NewRequest("POST", "/redact", strings.NewReader(`{"match":"zqx7k9w2"}`))
	req = req.WithContext(context.WithValue(req.Context(), appCtxKey{}, &appContext{}))
	rr = httptest.NewRecorder()
	f.srv.handleRedactItem(rr, req)
	if rr.Code != 403 || !strings.Contains(rr.Body.String(), "session_required") {
		t.Fatal("app admitted")
	}
}

func TestRedactTitleCascadeResponse(t *testing.T) {
	srv, token, ws, item := redactAPIWorld(t)
	title := "zqx7k9w2"
	item, err := srv.store.UpdateItem(item.ID, models.ItemUpdate{Title: &title})
	if err != nil {
		t.Fatal(err)
	}
	back, err := srv.store.CreateItem(ws.ID, item.CollectionID, models.ItemCreate{Title: "Backlink", Content: "[[zqx7k9w2]]"})
	if err != nil {
		t.Fatal(err)
	}
	rr := rawReq(srv, "POST", "/api/v1/workspaces/"+ws.Slug+"/items/"+item.Ref+"/redact", token, "", `{"match":"zqx7k9w2"}`)
	if rr.Code != 200 {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	var result models.RedactResult
	if err = json.Unmarshal(rr.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if !result.ResiduePurged || len(result.CascadedRefs) != 1 || result.CascadedRefs[0] != back.Ref {
		t.Fatalf("missing apply metadata")
	}
}

func TestRedactPendingAPI(t *testing.T) {
	for _, setAside := range []bool{false, true} {
		t.Run(fmt.Sprint(setAside), func(t *testing.T) {
			srv, token, ws, item := redactAPIWorld(t)
			if _, err := srv.store.AppendYjsUpdate(item.ID, pendingEditFrame, "1"); err != nil {
				t.Fatal(err)
			}
			if setAside {
				if _, _, err := srv.store.SetAsideAndClearOpLog(item.ID); err != nil {
					t.Fatal(err)
				}
			}
			path := "/api/v1/workspaces/" + ws.Slug + "/items/" + item.Ref + "/redact"
			rr := rawReq(srv, "POST", path, token, "", `{"match":"zqx7k9w2"}`)
			if rr.Code != 409 || !strings.Contains(rr.Body.String(), "content_pending_flush") || strings.Contains(rr.Body.String(), "zqx7k9w2") {
				t.Fatal("incorrect pending refusal")
			}
			fresh, err := srv.store.GetItem(item.ID)
			if err != nil || fresh.Seq != item.Seq {
				t.Fatal("refusal changed seq")
			}
			rr = rawReq(srv, "POST", path, token, "", `{"match":"zqx7k9w2","overwrite_pending_edits":true}`)
			if rr.Code != 200 {
				t.Fatalf("override: %d", rr.Code)
			}
			assertOpLogEmpty(t, srv, item.ID)
		})
	}
}

// An instance admin has no workspace bypass and cannot redact without owner
// membership (even under an open support grant, which is read-only).
func TestRedactInstanceAdminNeedsOwnerMembership(t *testing.T) {
	t.Setenv("PAD_DISABLE_RATE_LIMITS", "1")
	srv, _, ws, item := redactAPIWorld(t)
	admin, err := srv.store.CreateUser(models.UserCreate{Email: "admin-redact@example.test", Name: "Admin", Password: "correct-horse-battery-staple", Role: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	session := loginUser(t, srv, "admin-redact@example.test", "correct-horse-battery-staple")
	path := "/api/v1/workspaces/" + ws.Slug + "/items/" + item.Slug
	// Without membership or a support grant, the admin cannot even read the item.
	if rr := rawReq(srv, "GET", path, "", session, ""); rr.Code != 404 {
		t.Fatalf("precondition: non-member admin without grant reads item: %d, want 404", rr.Code)
	}
	// Under an open support grant, GET succeeds, but POST /redact is refused read-only.
	if _, _, err := srv.store.CreateSupportGrant(ws.ID, ws.OwnerID, "help", 24*time.Hour, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if rr := rawReq(srv, "GET", path, "", session, ""); rr.Code != 200 {
		t.Fatalf("support-grant admin reads item: %d, want 200", rr.Code)
	}
	if rr := rawReq(srv, "POST", path+"/redact", "", session, `{"match":"zqx7k9w2","dry_run":true}`); rr.Code != 403 || !strings.Contains(rr.Body.String(), "support_access_read_only") {
		t.Fatalf("support-grant admin redact: %d %s, want 403 support_access_read_only", rr.Code, rr.Body.String())
	}
	if _, _, err := srv.store.EndSupportGrant(ws.ID, ws.OwnerID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"editor", "owner"} {
		if err := srv.store.AddWorkspaceMember(ws.ID, admin.ID, role); err != nil {
			t.Fatal(err)
		}
		rr := rawReq(srv, "POST", path+"/redact", "", session, `{"match":"zqx7k9w2","dry_run":true}`)
		want := 403
		if role == "owner" {
			want = 200
		}
		if rr.Code != want || (want == 403 && !strings.Contains(rr.Body.String(), "forbidden")) {
			t.Fatalf("admin membership %q: %d %s", role, rr.Code, rr.Body.String())
		}
		if err := srv.store.RemoveWorkspaceMember(ws.ID, admin.ID); err != nil {
			t.Fatal(err)
		}
	}
}
