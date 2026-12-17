package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

const securityLogPath = "/api/v1/me/security-log"

type securityLogPage struct {
	Events []struct {
		ID        string         `json:"id"`
		CreatedAt string         `json:"created_at"`
		Action    string         `json:"action"`
		ActorKind string         `json:"actor_kind"`
		Details   map[string]any `json:"details"`
		IP        string         `json:"ip_address"`
		UA        string         `json:"user_agent"`
	} `json:"events"`
	Before   *string `json:"next_before"`
	BeforeID *string `json:"next_before_id"`
}

func securityPage(t *testing.T, rr *httptest.ResponseRecorder, size int, forbidden ...string) securityLogPage {
	t.Helper()
	recentStatus(t, "security log", rr, 200, "")
	if rr.Header().Get("Cache-Control") != "private, no-store" {
		t.Error("missing private cache policy")
	}
	for _, value := range forbidden {
		if strings.Contains(rr.Body.String(), value) {
			t.Errorf("security log leaked %q", value)
		}
	}
	var page securityLogPage
	parseJSON(t, rr, &page)
	if page.Events == nil || len(page.Events) != size {
		t.Fatalf("want %d events, got %s", size, rr.Body)
	}
	for _, event := range page.Events {
		if event.ID == "" || event.CreatedAt == "" || event.Details == nil {
			t.Fatalf("incomplete event: %+v", event)
		}
	}
	return page
}

func securityRow(t *testing.T, srv *Server, a models.Activity) {
	t.Helper()
	if a.Actor == "" {
		a.Actor = "user"
	}
	a.Source = "web"
	if _, err := srv.store.CreateActivity(a); err != nil {
		t.Fatal(err)
	}
}

func TestSecurityLog_OwnSignInShowsOwnIP(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	u := mkUser(t, srv, "signin@example.test")
	req := httptest.NewRequest("POST", "/api/v1/auth/login", strings.NewReader(`{"email":"signin@example.test","password":"correct-horse-battery-staple"}`))
	req.RemoteAddr = "198.51.100.4:1234"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "own-browser")
	rr := httptest.NewRecorder()
	srv.ServeHTTP(rr, req)
	recentStatus(t, "login", rr, 200, "")
	page := securityPage(t, doRequestWithCookie(srv, "GET", securityLogPath, nil, recentCookie(t, srv, u)), 1)
	if row := page.Events[0]; row.Action != "login" || row.ActorKind != "self" || row.IP != "198.51.100.4" || row.UA != "own-browser" {
		t.Fatalf("login: %+v", row)
	}
}

func TestSecurityLog_CLIApprovalShowsRequesterIP(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	u := mkUser(t, srv, "cli@example.test")
	securityRow(t, srv, models.Activity{UserID: u.ID, Action: models.ActionCLIAuthApproved, Metadata: `{"requester_ip":"198.51.100.5","method":"browser"}`})
	page := securityPage(t, doRequestWithCookie(srv, "GET", securityLogPath, nil, recentCookie(t, srv, u)), 1)
	if row := page.Events[0]; row.Details["requester_ip"] != "198.51.100.5" || row.Details["method"] != "browser" {
		t.Fatalf("approval: %+v", row)
	}
}

func TestSecurityLog_SessionIPChangedShowsOldAndNew(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	u := mkUser(t, srv, "session@example.test")
	rr := doRequestWithCookieFrom(srv, "GET", securityLogPath, nil, recentCookie(t, srv, u), "198.51.100.7:5678")
	row := securityPage(t, rr, 1).Events[0]
	if row.Action != "session_ip_changed" || row.Details["old_ip"] != "192.0.2.1" || row.Details["new_ip"] != "198.51.100.7" {
		t.Fatalf("session change: %+v", row)
	}
}

func TestSecurityLog_AdminResetHidesAdmin(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	u := mkUser(t, srv, "member@example.test")
	admin := mustUser(t, srv, "operator@example.test", "operator5094", "admin")
	securityRow(t, srv, models.Activity{UserID: admin.ID, Action: models.ActionPasswordResetByAdmin, IPAddress: "203.0.113.5", UserAgent: "admin-ua", Metadata: auditMeta(map[string]string{"target_user_id": u.ID, "method": "link", "name": admin.Name, "email": admin.Email})})
	page := securityPage(t, doRequestWithCookie(srv, "GET", securityLogPath, nil, recentCookie(t, srv, u)), 1, admin.ID, admin.Name, admin.Email, "203.0.113.5", "admin-ua", "ip_address", "user_agent", "target_user_id")
	if row := page.Events[0]; row.ActorKind != "admin" || row.Details["method"] != "link" {
		t.Fatalf("admin reset: %+v", row)
	}
}

func TestSecurityLog_ExposureReportHidesReporter(t *testing.T) {
	t.Parallel()
	f := newTask3868Fixture(t)
	body, _ := json.Marshal(map[string][]string{"keys": {f.tok.Token}})
	rr := f.post(string(body), "203.0.113.7", func(req *http.Request) { req.Header.Set("User-Agent", "reporter-ua") })
	task3868Want(t, rr, 200, "")
	f.settle()
	page := securityPage(t, doRequestWithCookie(f.srv, "GET", securityLogPath, nil, recentCookie(t, f.srv, f.owner)), 1, "203.0.113.7", "reporter-ua", "ip_address", "user_agent")
	if row := page.Events[0]; row.ActorKind != "system" || row.Details["via"] != "exposure_report" || row.Details["name"] != f.tok.Name || row.Details["prefix"] != f.tok.Prefix {
		t.Fatalf("exposure report: %+v", row)
	}
}

func TestSecurityLog_WorkspaceOwnerRevokeAttributedToKeyOwner(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	owner := mkUser(t, srv, "owner@example.test")
	member := mkUser(t, srv, "member@example.test")
	ws := mustWorkspace(t, srv, "Keys", owner.ID)
	if err := srv.store.AddWorkspaceMember(ws.ID, member.ID, "editor"); err != nil {
		t.Fatal(err)
	}
	key, err := srv.store.CreateAPIToken(member.ID, models.APITokenCreate{Name: "deploy", WorkspaceID: ws.ID}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	cookie := recentCookie(t, srv, owner)
	rr := doRequestWithCookie(srv, "DELETE", "/api/v1/workspaces/"+ws.Slug+"/tokens/"+key.ID, nil, cookie)
	recentStatus(t, "revoke", rr, 204, "")
	page := securityPage(t, doRequestWithCookie(srv, "GET", securityLogPath, nil, recentCookie(t, srv, member)), 1, owner.ID, owner.Name, "ip_address", "user_agent", "target_user_id")
	if row := page.Events[0]; row.ActorKind != "workspace_owner" || row.Details["name"] != key.Name || row.Details["prefix"] != key.Prefix || row.Details["token_id"] != key.ID {
		t.Fatalf("revoke: %+v", row)
	}
	securityPage(t, doRequestWithCookie(srv, "GET", securityLogPath, nil, cookie), 0)
}

func TestSecurityLog_RecoveryCodeLoginRecorded(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	id, secret, cookie := passwordlessTOTPUser(t, srv, "secondfactor@example.test", "ABCD2345")
	for i, tc := range []struct{ code, want string }{{validTOTPCode(t, secret), "verified"}, {"invalid", "recovery_code"}} {
		// Supply both factors so the audit records the one actually consumed.
		status, _, _, _ := bug4019Login(srv, id, map[string]any{"code": tc.code, "recovery_code": "ABCD2345"})
		if status != 200 {
			t.Fatalf("second factor: status %d", status)
		}
		page := securityPage(t, doRequestWithCookie(srv, "GET", securityLogPath, nil, cookie), i+1)
		found := false
		for _, row := range page.Events {
			if row.Action == "login" && row.Details["2fa"] == tc.want {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing %s: %+v", tc.want, page.Events)
		}
	}
}

func TestSecurityLog_MetadataAllowList(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	u := mkUser(t, srv, "details@example.test")
	securityRow(t, srv, models.Activity{UserID: u.ID, Action: models.ActionTokenCreated, Metadata: `{"name":"key","email":"private","workspace_id":"hidden","target_user_id":"hidden","prefix":"hidden"}`})
	securityRow(t, srv, models.Activity{UserID: u.ID, Actor: "system", Action: models.ActionSessionUAChanged, Metadata: `{"session_ip":"hidden","client_ip":"hidden"}`})
	page := securityPage(t, doRequestWithCookie(srv, "GET", securityLogPath, nil, recentCookie(t, srv, u)), 2, "email", "workspace_id", "hidden", "user_id", "metadata")
	for _, row := range page.Events {
		if row.Action == "token_created" && row.Details["name"] != "key" {
			t.Fatalf("missing token name: %+v", row)
		}
	}
}

func TestSecurityLog_GateRefusals(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	u := mkUser(t, srv, "gate@example.test")
	path := securityLogPath + "?before_id=incomplete"
	for name, bearer := range map[string]string{"PAT": recentPAT(t, srv, u), "session": recentCookie(t, srv, u)} {
		recentStatus(t, name, doRequestWithBearer(srv, "GET", path, bearer, nil), 403, "session_required")
	}
	app := func(ctx context.Context) context.Context { return context.WithValue(ctx, appCtxKey{}, &appContext{}) }
	recentStatus(t, "app", groupRequest(srv, u, "GET", path, "", app), 404, "not_found")
	recentStatus(t, "anonymous", groupRequest(srv, nil, "GET", path, ""), 401, "unauthorized")
}

func TestSecurityLog_Paging(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	u := mkUser(t, srv, "paging@example.test")
	cookie := recentCookie(t, srv, u)
	get := func(query string) *httptest.ResponseRecorder {
		return doRequestWithCookie(srv, "GET", securityLogPath+query, nil, cookie)
	}
	for range 51 {
		securityRow(t, srv, models.Activity{UserID: u.ID, Action: models.ActionLogin})
	}
	securityPage(t, get(""), 20)
	first := securityPage(t, get("?limit=99"), 50)
	last := first.Events[49]
	if first.Before == nil || first.BeforeID == nil || *first.Before != last.CreatedAt || *first.BeforeID != last.ID {
		t.Fatal("cursor does not match last event")
	}
	rr := get("?before=" + url.QueryEscape(*first.Before) + "&before_id=" + *first.BeforeID)
	second := securityPage(t, rr, 1)
	if second.Events[0].ID == last.ID || !strings.Contains(rr.Body.String(), `"next_before":null`) || !strings.Contains(rr.Body.String(), `"next_before_id":null`) {
		t.Fatalf("last page: %s", rr.Body)
	}
	for _, q := range []string{"?before_id=incomplete", "?before=bad&before_id=id", "?offset=1"} {
		recentStatus(t, q, get(q), 400, "invalid_cursor")
	}
}
