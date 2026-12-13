package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/watchevents"
)

func createTestWebSession(t *testing.T, srv *Server, userID string) string {
	t.Helper()
	tok, err := srv.store.CreateSession(userID, "web-test", "192.0.2.1", "", webSessionTTL)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	return tok
}

func TestSupportAccess_MeSupportAccessVisibility(t *testing.T) {
	t.Setenv("PAD_DISABLE_RATE_LIMITS", "1")
	srv := testServer(t)
	start := time.Date(2032, 1, 1, 10, 0, 0, 0, time.UTC)
	nowFn, setNow := newTestClock(start)
	srv.clock.Store(&nowFn)

	admin, err := srv.store.CreateUser(models.UserCreate{
		Email: "s6b-admin@example.com", Name: "Platform Admin", Username: "s6badmin",
		Password: "correct-horse-battery-staple", Role: "admin",
	})
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	owner, err := srv.store.CreateUser(models.UserCreate{
		Email: "s6b-owner@example.com", Name: "Owner", Username: "s6bowner",
		Password: "correct-horse-battery-staple", Role: "member",
	})
	if err != nil {
		t.Fatalf("create owner: %v", err)
	}
	editor, err := srv.store.CreateUser(models.UserCreate{
		Email: "s6b-editor@example.com", Name: "Editor", Username: "s6beditor",
		Password: "correct-horse-battery-staple", Role: "member",
	})
	if err != nil {
		t.Fatalf("create editor: %v", err)
	}
	viewer, err := srv.store.CreateUser(models.UserCreate{
		Email: "s6b-viewer@example.com", Name: "Viewer", Username: "s6bviewer",
		Password: "correct-horse-battery-staple", Role: "member",
	})
	if err != nil {
		t.Fatalf("create viewer: %v", err)
	}
	guest, err := srv.store.CreateUser(models.UserCreate{
		Email: "s6b-guest@example.com", Name: "Guest", Username: "s6bguest",
		Password: "correct-horse-battery-staple", Role: "member",
	})
	if err != nil {
		t.Fatalf("create guest: %v", err)
	}

	ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "Me Support WS", OwnerID: owner.ID})
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	for _, m := range []struct {
		uid, role string
	}{
		{owner.ID, "owner"},
		{editor.ID, "editor"},
		{viewer.ID, "viewer"},
	} {
		if err := srv.store.AddWorkspaceMember(ws.ID, m.uid, m.role); err != nil {
			t.Fatalf("add member %s: %v", m.role, err)
		}
	}
	coll, err := srv.store.CreateCollection(ws.ID, models.CollectionCreate{Name: "Shared", Slug: "shared"})
	if err != nil {
		t.Fatalf("create collection: %v", err)
	}
	if _, err := srv.store.CreateCollectionGrant(ws.ID, coll.ID, guest.ID, "view", owner.ID); err != nil {
		t.Fatalf("create guest grant: %v", err)
	}

	ownerSess := createTestWebSession(t, srv, owner.ID)
	editorSess := createTestWebSession(t, srv, editor.ID)
	viewerSess := createTestWebSession(t, srv, viewer.ID)
	guestSess := createTestWebSession(t, srv, guest.ID)
	adminSess := createTestWebSession(t, srv, admin.ID)
	ownerPAT, err := srv.store.CreateAPIToken(owner.ID, models.APITokenCreate{Name: "owner-pat"}, 0, 0)
	if err != nil {
		t.Fatalf("create owner PAT: %v", err)
	}

	fetchMeRaw := func(cookie, bearer string) (int, map[string]any) {
		t.Helper()
		var rr *httptest.ResponseRecorder
		if bearer != "" {
			rr = doRequestWithBearer(srv, http.MethodGet, "/api/v1/workspaces/"+ws.Slug+"/me", bearer, nil)
		} else {
			rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/workspaces/"+ws.Slug+"/me", nil, cookie)
		}
		var body map[string]any
		if rr.Code == http.StatusOK {
			if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
				t.Fatalf("unmarshal /me: %v (%s)", err, rr.Body.String())
			}
		}
		return rr.Code, body
	}

	// Before grant: owner gets no support_access field.
	code, body := fetchMeRaw(ownerSess, "")
	if code != http.StatusOK {
		t.Fatalf("owner /me before grant: %d", code)
	}
	if _, ok := body["support_access"]; ok {
		t.Fatalf("expected support_access omitted before grant, got %v", body["support_access"])
	}

	// Open a 1h support grant.
	rr := doRequestWithCookie(srv, http.MethodPost, "/api/v1/workspaces/"+ws.Slug+"/support-access", map[string]string{"duration": "1h", "note": "help"}, ownerSess)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create support grant: %d %s", rr.Code, rr.Body.String())
	}
	wantExpires := start.Add(time.Hour).Format(time.RFC3339)

	// Owner on browser cookie sees support_access.expires_at (and no support_view).
	code, body = fetchMeRaw(ownerSess, "")
	if code != http.StatusOK {
		t.Fatalf("owner /me with open grant: %d", code)
	}
	sa, ok := body["support_access"].(map[string]any)
	if !ok {
		t.Fatalf("expected support_access object for owner cookie, got %#v", body["support_access"])
	}
	if sa["expires_at"] != wantExpires {
		t.Fatalf("support_access.expires_at = %v, want %s", sa["expires_at"], wantExpires)
	}
	if _, hasSV := body["support_view"]; hasSV {
		t.Fatalf("owner must not get support_view, got %v", body["support_view"])
	}

	// Editor, viewer, guest, and owner bearer must NOT receive support_access.
	for _, tc := range []struct {
		name   string
		cookie string
		bearer string
	}{
		{"editor cookie", editorSess, ""},
		{"viewer cookie", viewerSess, ""},
		{"guest cookie", guestSess, ""},
		{"owner bearer", "", ownerPAT.Token},
	} {
		c, b := fetchMeRaw(tc.cookie, tc.bearer)
		if c != http.StatusOK {
			t.Fatalf("%s /me: %d", tc.name, c)
		}
		if _, present := b["support_access"]; present {
			t.Fatalf("%s must not receive support_access, got %v", tc.name, b["support_access"])
		}
	}

	// Admin under support view gets support_view and NOT support_access.
	code, body = fetchMeRaw(adminSess, "")
	if code != http.StatusOK {
		t.Fatalf("admin support view /me: %d", code)
	}
	if _, ok := body["support_view"]; !ok {
		t.Fatalf("expected support_view for admin under support view")
	}
	if _, ok := body["support_access"]; ok {
		t.Fatalf("admin under support view must not receive support_access, got %v", body["support_access"])
	}

	// A read error omits support_access and never fails /me.
	faultFn := func() error { return errors.New("simulated grant read failure") }
	srv.supportViewFault.Store(&faultFn)
	code, body = fetchMeRaw(ownerSess, "")
	srv.supportViewFault.Store(nil)
	if code != http.StatusOK {
		t.Fatalf("owner /me on grant read error: got %d, want 200", code)
	}
	if _, ok := body["support_access"]; ok {
		t.Fatalf("expected support_access omitted on read error, got %v", body["support_access"])
	}

	// At the exact expiry time, support_access must be omitted even before sweep runs.
	setNow(start.Add(time.Hour))
	code, body = fetchMeRaw(ownerSess, "")
	if code != http.StatusOK {
		t.Fatalf("owner /me at exact expiry: %d", code)
	}
	if _, ok := body["support_access"]; ok {
		t.Fatalf("expected support_access omitted at exact expiry time, got %v", body["support_access"])
	}

	// Rewind before expiry, stop grant, and confirm support_access is omitted.
	setNow(start.Add(30 * time.Minute))
	rr = doRequestWithCookie(srv, http.MethodDelete, "/api/v1/workspaces/"+ws.Slug+"/support-access", nil, ownerSess)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("stop support grant: %d %s", rr.Code, rr.Body.String())
	}
	code, body = fetchMeRaw(ownerSess, "")
	if code != http.StatusOK {
		t.Fatalf("owner /me after stop: %d", code)
	}
	if _, ok := body["support_access"]; ok {
		t.Fatalf("expected support_access omitted after stop, got %v", body["support_access"])
	}
}

func TestSupportAccess_SupportAccessChangeNotifiesOwnersOnly(t *testing.T) {
	t.Setenv("PAD_DISABLE_RATE_LIMITS", "1")
	srv := testServer(t)
	srv.SetWatchEventsBus(watchevents.New())
	start := time.Date(2032, 2, 1, 10, 0, 0, 0, time.UTC)
	nowFn, setNow := newTestClock(start)
	srv.clock.Store(&nowFn)

	owner1, err := srv.store.CreateUser(models.UserCreate{
		Email: "s6b-o1@example.com", Name: "Owner One", Username: "s6bo1",
		Password: "correct-horse-battery-staple", Role: "member",
	})
	if err != nil {
		t.Fatalf("create owner1: %v", err)
	}
	owner2, err := srv.store.CreateUser(models.UserCreate{
		Email: "s6b-o2@example.com", Name: "Owner Two", Username: "s6bo2",
		Password: "correct-horse-battery-staple", Role: "member",
	})
	if err != nil {
		t.Fatalf("create owner2: %v", err)
	}
	editor, err := srv.store.CreateUser(models.UserCreate{
		Email: "s6b-ed@example.com", Name: "Editor", Username: "s6bed",
		Password: "correct-horse-battery-staple", Role: "member",
	})
	if err != nil {
		t.Fatalf("create editor: %v", err)
	}

	ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "Notify WS", OwnerID: owner1.ID})
	if err != nil {
		t.Fatalf("create ws: %v", err)
	}
	for _, m := range []struct{ uid, role string }{
		{owner1.ID, "owner"},
		{owner2.ID, "owner"},
		{editor.ID, "editor"},
	} {
		if err := srv.store.AddWorkspaceMember(ws.ID, m.uid, m.role); err != nil {
			t.Fatalf("add member: %v", err)
		}
	}

	owner1Sess := createTestWebSession(t, srv, owner1.ID)
	owner2Sess := createTestWebSession(t, srv, owner2.ID)
	editorSess := createTestWebSession(t, srv, editor.ID)

	ts := httptest.NewServer(srv)
	defer ts.Close()

	type sseMsg struct {
		event string
		data  string
	}
	openAccessStream := func(cookie string) (<-chan sseMsg, context.CancelFunc) {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/v1/events/stream?access=true", nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.Header.Set("Cookie", "pad_session="+cookie)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			cancel()
			t.Fatalf("open stream: %v", err)
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			cancel()
			t.Fatalf("open stream status: %d", resp.StatusCode)
		}
		ch := make(chan sseMsg, 32)
		go func() {
			defer resp.Body.Close()
			defer close(ch)
			scanner := bufio.NewScanner(resp.Body)
			var curEvent, curData string
			for scanner.Scan() {
				line := scanner.Text()
				if strings.HasPrefix(line, "event: ") {
					curEvent = strings.TrimPrefix(line, "event: ")
				} else if strings.HasPrefix(line, "data: ") {
					curData = strings.TrimPrefix(line, "data: ")
				} else if line == "" && (curEvent != "" || curData != "") {
					ch <- sseMsg{event: curEvent, data: curData}
					curEvent, curData = "", ""
				}
			}
		}()
		select {
		case m := <-ch:
			if m.event != "connected" {
				cancel()
				t.Fatalf("expected connected event, got %+v", m)
			}
		case <-time.After(3 * time.Second):
			cancel()
			t.Fatal("timed out waiting for connected event")
		}
		return ch, cancel
	}

	owner2Ch, owner2Cancel := openAccessStream(owner2Sess)
	defer owner2Cancel()
	editorCh, editorCancel := openAccessStream(editorSess)
	defer editorCancel()

	expectOwner2SupportEvent := func(label string, secretNote string) {
		t.Helper()
		select {
		case m := <-owner2Ch:
			if m.event != "notification" {
				t.Fatalf("%s: expected notification event, got %+v", label, m)
			}
			var payload map[string]any
			if err := json.Unmarshal([]byte(m.data), &payload); err != nil {
				t.Fatalf("%s: unmarshal payload: %v", label, err)
			}
			if payload["kind"] != watchevents.KindWorkspaceAccessChanged {
				t.Fatalf("%s: kind = %v, want %s", label, payload["kind"], watchevents.KindWorkspaceAccessChanged)
			}
			if payload["change"] != watchevents.AccessSupportAccess {
				t.Fatalf("%s: change = %v, want %s", label, payload["change"], watchevents.AccessSupportAccess)
			}
			if payload["workspace_id"] != ws.ID {
				t.Fatalf("%s: workspace_id = %v, want %s", label, payload["workspace_id"], ws.ID)
			}
			for _, forbidden := range []string{"expires_at", "note", "grant_id"} {
				if _, ok := payload[forbidden]; ok {
					t.Fatalf("%s: payload must not carry grant field %q: %s", label, forbidden, m.data)
				}
			}
			if secretNote != "" && strings.Contains(m.data, secretNote) {
				t.Fatalf("%s: payload leaked note text: %s", label, m.data)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: timed out waiting for owner2 notification", label)
		}
	}

	mark := func() int64 {
		evs := srv.watchEvents.EventsSince(0)
		if len(evs) == 0 {
			return 0
		}
		return evs[len(evs)-1].ID
	}
	recipientsSince := func(since int64) []string {
		var out []string
		for _, n := range srv.watchEvents.EventsSince(since) {
			if n.Kind == watchevents.KindWorkspaceAccessChanged && n.AccessChange == watchevents.AccessSupportAccess && n.WorkspaceID == ws.ID {
				out = append(out, n.TargetUserID)
			}
		}
		sort.Strings(out)
		return out
	}
	wantOwners := []string{owner1.ID, owner2.ID}
	sort.Strings(wantOwners)

	// 1. Create grant notifies both owners (including owner2's live stream), not editor.
	since := mark()
	rr := doRequestWithCookie(srv, http.MethodPost, "/api/v1/workspaces/"+ws.Slug+"/support-access", map[string]string{"duration": "1h", "note": "SecretNote991"}, owner1Sess)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create grant: %d %s", rr.Code, rr.Body.String())
	}
	expectOwner2SupportEvent("create", "SecretNote991")
	if got := recipientsSince(since); strings.Join(got, ",") != strings.Join(wantOwners, ",") {
		t.Fatalf("create recipients = %v, want %v", got, wantOwners)
	}

	// 2. Stop grant notifies both owners, not editor.
	since = mark()
	rr = doRequestWithCookie(srv, http.MethodDelete, "/api/v1/workspaces/"+ws.Slug+"/support-access", nil, owner1Sess)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("stop grant: %d %s", rr.Code, rr.Body.String())
	}
	expectOwner2SupportEvent("stop", "SecretNote991")
	if got := recipientsSince(since); strings.Join(got, ",") != strings.Join(wantOwners, ",") {
		t.Fatalf("stop recipients = %v, want %v", got, wantOwners)
	}

	// 3. Expire sweep notifies both owners, not editor.
	rr = doRequestWithCookie(srv, http.MethodPost, "/api/v1/workspaces/"+ws.Slug+"/support-access", map[string]string{"duration": "1h", "note": "ExpireNote772"}, owner1Sess)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create second grant: %d %s", rr.Code, rr.Body.String())
	}
	expectOwner2SupportEvent("create2", "ExpireNote772")

	since = mark()
	setNow(start.Add(2 * time.Hour))
	srv.runSupportAccessSweep()
	expectOwner2SupportEvent("expire", "ExpireNote772")
	if got := recipientsSince(since); strings.Join(got, ",") != strings.Join(wantOwners, ",") {
		t.Fatalf("expire recipients = %v, want %v", got, wantOwners)
	}

	// Positive control on editor's stream: publish a sentinel workspace_access_changed
	// addressed to editor and verify it is the FIRST event editor receives.
	srv.publishWorkspaceAccessChanged(ws.ID, watchevents.AccessGained, []string{editor.ID}, "system", "")
	select {
	case m := <-editorCh:
		var payload map[string]any
		if err := json.Unmarshal([]byte(m.data), &payload); err != nil {
			t.Fatalf("editor payload unmarshal: %v", err)
		}
		if payload["change"] != watchevents.AccessGained {
			t.Fatalf("editor received unexpected event before sentinel: %s", m.data)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for editor sentinel event")
	}
}

func TestSupportAccess_AdminUserDetailCanOpen(t *testing.T) {
	t.Setenv("PAD_DISABLE_RATE_LIMITS", "1")
	srv := testServer(t)
	start := time.Date(2032, 3, 1, 10, 0, 0, 0, time.UTC)
	nowFn, setNow := newTestClock(start)
	srv.clock.Store(&nowFn)

	admin, err := srv.store.CreateUser(models.UserCreate{
		Email: "s6b-detail-admin@example.com", Name: "Detail Admin", Username: "s6bdadmin",
		Password: "correct-horse-battery-staple", Role: "admin",
	})
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	target, err := srv.store.CreateUser(models.UserCreate{
		Email: "s6b-detail-target@example.com", Name: "Target User", Username: "s6bdtarget",
		Password: "correct-horse-battery-staple", Role: "member",
	})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}

	mkWS := func(name string) *models.Workspace {
		t.Helper()
		ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: name, OwnerID: target.ID})
		if err != nil {
			t.Fatalf("create workspace %s: %v", name, err)
		}
		if err := srv.store.AddWorkspaceMember(ws.ID, target.ID, "owner"); err != nil {
			t.Fatalf("add target owner %s: %v", name, err)
		}
		return ws
	}

	wsMember := mkWS("WS Member")
	wsCollShare := mkWS("WS Coll Share")
	wsItemShare := mkWS("WS Item Share")
	wsOpenGrant := mkWS("WS Open Grant")
	wsEndedGrant := mkWS("WS Ended Grant")
	wsExpiredGrant := mkWS("WS Expired Grant")
	wsNone := mkWS("WS None")

	// 1. Member
	if err := srv.store.AddWorkspaceMember(wsMember.ID, admin.ID, "viewer"); err != nil {
		t.Fatalf("add admin member: %v", err)
	}
	// 2. Collection share
	coll1, err := srv.store.CreateCollection(wsCollShare.ID, models.CollectionCreate{Name: "C1", Slug: "c1"})
	if err != nil {
		t.Fatalf("create coll1: %v", err)
	}
	if _, err := srv.store.CreateCollectionGrant(wsCollShare.ID, coll1.ID, admin.ID, "view", target.ID); err != nil {
		t.Fatalf("create coll grant: %v", err)
	}
	// 3. Item share
	coll2, err := srv.store.CreateCollection(wsItemShare.ID, models.CollectionCreate{Name: "C2", Slug: "c2"})
	if err != nil {
		t.Fatalf("create coll2: %v", err)
	}
	item2, err := srv.store.CreateItem(wsItemShare.ID, coll2.ID, models.ItemCreate{Title: "Shared Item"})
	if err != nil {
		t.Fatalf("create item2: %v", err)
	}
	if _, err := srv.store.CreateItemGrant(wsItemShare.ID, item2.ID, admin.ID, "view", target.ID); err != nil {
		t.Fatalf("create item grant: %v", err)
	}
	// 4. Open unexpired grant (expires at +2h)
	if _, _, err := srv.store.CreateSupportGrant(wsOpenGrant.ID, target.ID, "open", 2*time.Hour, start); err != nil {
		t.Fatalf("create open grant: %v", err)
	}
	// 5. Ended (revoked) grant
	if _, _, err := srv.store.CreateSupportGrant(wsEndedGrant.ID, target.ID, "ended", 2*time.Hour, start); err != nil {
		t.Fatalf("create ended grant: %v", err)
	}
	if _, _, err := srv.store.EndSupportGrantWithAudit(wsEndedGrant.ID, target.ID, "", "", start.Add(10*time.Minute)); err != nil {
		t.Fatalf("end grant: %v", err)
	}
	// 6. Expired (un-swept) grant: 1h duration, check at exact expiry (+1h)
	if _, _, err := srv.store.CreateSupportGrant(wsExpiredGrant.ID, target.ID, "expired", time.Hour, start); err != nil {
		t.Fatalf("create expired grant: %v", err)
	}

	setNow(start.Add(time.Hour))

	adminSess := createTestWebSession(t, srv, admin.ID)
	rr := doRequestWithCookie(srv, http.MethodGet, "/api/v1/admin/users/"+target.ID+"/detail", nil, adminSess)
	if rr.Code != http.StatusOK {
		t.Fatalf("admin detail cookie: %d %s", rr.Code, rr.Body.String())
	}
	var resp struct {
		Workspaces []struct {
			WorkspaceID string `json:"workspace_id"`
			CanOpen     *bool  `json:"can_open"`
		} `json:"workspaces"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal detail: %v", err)
	}
	gotCookie := make(map[string]bool, len(resp.Workspaces))
	for _, row := range resp.Workspaces {
		if row.CanOpen == nil {
			t.Fatalf("workspace %s missing can_open field", row.WorkspaceID)
		}
		gotCookie[row.WorkspaceID] = *row.CanOpen
	}

	wantCookie := map[string]bool{
		wsMember.ID:       true,
		wsCollShare.ID:    true,
		wsItemShare.ID:    true,
		wsOpenGrant.ID:    true,
		wsEndedGrant.ID:   false,
		wsExpiredGrant.ID: false,
		wsNone.ID:         false,
	}
	for id, want := range wantCookie {
		if gotCookie[id] != want {
			t.Errorf("cookie can_open[%s] = %v, want %v", id, gotCookie[id], want)
		}
	}

	// Bearer admin (CLI interactive session sent as Bearer) cannot use support
	// view, so wsOpenGrant is false for bearer while member/shares stay true.
	rrB := doRequestWithBearer(srv, http.MethodGet, "/api/v1/admin/users/"+target.ID+"/detail", adminSess, nil)
	if rrB.Code != http.StatusOK {
		t.Fatalf("admin detail bearer: %d %s", rrB.Code, rrB.Body.String())
	}
	resp.Workspaces = nil
	if err := json.Unmarshal(rrB.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal bearer detail: %v", err)
	}
	gotBearer := make(map[string]bool, len(resp.Workspaces))
	for _, row := range resp.Workspaces {
		if row.CanOpen == nil {
			t.Fatalf("bearer workspace %s missing can_open", row.WorkspaceID)
		}
		gotBearer[row.WorkspaceID] = *row.CanOpen
	}
	if !gotBearer[wsMember.ID] || !gotBearer[wsCollShare.ID] || !gotBearer[wsItemShare.ID] {
		t.Errorf("bearer can_open should be true for member and shares: %+v", gotBearer)
	}
	if gotBearer[wsOpenGrant.ID] || gotBearer[wsEndedGrant.ID] || gotBearer[wsExpiredGrant.ID] || gotBearer[wsNone.ID] {
		t.Errorf("bearer can_open should be false for support grants and none: %+v", gotBearer)
	}
}
