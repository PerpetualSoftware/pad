package server

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/attachments"
	"github.com/PerpetualSoftware/pad/internal/email"
	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

// unclaimedAgent is an unclaimed account as the signup endpoint leaves it:
// one workspace seeded from a template, owned by the account, and one token
// pinned to it that expires with the account.
type unclaimedAgent struct {
	user  *models.User
	ws    *models.Workspace
	token string
}

func (a unclaimedAgent) itemsPath(coll string) string {
	return "/api/v1/workspaces/" + a.ws.Slug + "/collections/" + coll + "/items"
}

// newUnclaimedAgent mints the account through the store, the same steps the
// signup handler takes. A first admin is bootstrapped first so RequireAuth
// is active.
func newUnclaimedAgent(t *testing.T, srv *Server) unclaimedAgent {
	t.Helper()
	if n, _ := srv.store.UserCount(); n == 0 {
		bootstrapFirstUser(t, srv, "admin@agents.test", "Admin")
	}
	until := time.Now().UTC().Add(7 * 24 * time.Hour)
	u, err := srv.store.CreateUnclaimedUser("Test Agent", until)
	if err != nil {
		t.Fatalf("CreateUnclaimedUser: %v", err)
	}
	ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "Agent Space", OwnerID: u.ID})
	if err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	if err := srv.store.SeedCollectionsFromTemplate(ws.ID, "startup"); err != nil {
		t.Fatalf("SeedCollectionsFromTemplate: %v", err)
	}
	if err := srv.store.AddWorkspaceMember(ws.ID, u.ID, "owner"); err != nil {
		t.Fatalf("AddWorkspaceMember: %v", err)
	}
	tok, err := srv.store.CreateAPIToken(u.ID, models.APITokenCreate{Name: "Agent signup", WorkspaceID: ws.ID}, 0, 0,
		store.WithTokenExpiresAt(until))
	if err != nil {
		t.Fatalf("CreateAPIToken: %v", err)
	}
	return unclaimedAgent{user: u, ws: ws, token: tok.Token}
}


// fillItems tops the workspace up to n live items through the store.
func fillItems(t *testing.T, srv *Server, wsID string, n int) {
	t.Helper()
	coll, err := srv.store.GetCollectionBySlug(wsID, "tasks")
	if err != nil || coll == nil {
		t.Fatalf("tasks collection: %v", err)
	}
	var have int
	if err := srv.store.DB().QueryRow(`SELECT COUNT(*) FROM items WHERE workspace_id = ? AND deleted_at IS NULL`, wsID).Scan(&have); err != nil {
		t.Fatal(err)
	}
	for i := have; i < n; i++ {
		if _, err := srv.store.CreateItem(wsID, coll.ID, models.ItemCreate{Title: "filler"}); err != nil {
			t.Fatal(err)
		}
	}
}

// TestUnclaimedLimits_Items: the 251st item is refused with the plan-limit
// 403, in cloud mode and on a self-hosted server alike.
func TestUnclaimedLimits_Items(t *testing.T) {
	t.Parallel()
	for _, cloud := range []bool{false} { // cloud: with the gate (U2b)
		srv := testServer(t)
		srv.cloudMode = cloud
		a := newUnclaimedAgent(t, srv)
		fillItems(t, srv, a.ws.ID, 249)
		if rr := veDoBearer(srv, "POST", a.itemsPath("tasks"), map[string]any{"title": "250th"}, a.token); rr.Code != http.StatusCreated {
			t.Fatalf("cloud=%v 250th item: %d %s", cloud, rr.Code, rr.Body.String())
		}
		rr := veDoBearer(srv, "POST", a.itemsPath("tasks"), map[string]any{"title": "251st"}, a.token)
		if rr.Code != http.StatusForbidden || veErrorCode(rr) != "plan_limit_exceeded" {
			t.Fatalf("cloud=%v 251st item: %d %s, want 403 plan_limit_exceeded", cloud, rr.Code, rr.Body.String())
		}
	}
}

func unclaimedUpload(srv *Server, slug, bearer string, body []byte) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, _ := mw.CreateFormFile("file", "notes.txt")
	part.Write(body)
	mw.Close()
	req := httptest.NewRequest("POST", "/api/v1/workspaces/"+slug+"/attachments", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.RemoteAddr = "192.0.2.1:1234"
	rr := httptest.NewRecorder()
	srv.ServeHTTP(rr, req)
	return rr
}

// TestUnclaimedLimits_Storage: an upload that takes the workspace past 10 MB
// is refused, in both modes.
func TestUnclaimedLimits_Storage(t *testing.T) {
	t.Parallel()
	for _, cloud := range []bool{false} { // cloud: with the gate (U2b)
		srv := testServer(t)
		srv.cloudMode = cloud
		fs, err := attachments.NewFSStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		reg := attachments.NewRegistry()
		reg.Register(attachments.FSPrefix, fs)
		srv.SetAttachments(reg, 0)
		a := newUnclaimedAgent(t, srv)
		six := []byte(strings.Repeat("a", 6<<20))
		if rr := unclaimedUpload(srv, a.ws.Slug, a.token, six); rr.Code != http.StatusCreated {
			t.Fatalf("cloud=%v first 6 MB: %d %s", cloud, rr.Code, rr.Body.String())
		}
		rr := unclaimedUpload(srv, a.ws.Slug, a.token, []byte(strings.Repeat("b", 5<<20)))
		if rr.Code != http.StatusForbidden || veErrorCode(rr) != "plan_limit_exceeded" {
			t.Fatalf("cloud=%v past 10 MB: %d %s, want 403 plan_limit_exceeded", cloud, rr.Code, rr.Body.String())
		}
	}
}

// TestUnclaimed_NoSession: createAuthSession, the one writer of a sign-in's
// session, refuses an unclaimed account with 403 account_unclaimed and sets
// no cookie, behind the store's own refusal.
func TestUnclaimed_NoSession(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	a := newUnclaimedAgent(t, srv)
	for _, cli := range []bool{false, true} {
		req := httptest.NewRequest("POST", "/api/v1/auth/login", nil)
		if cli {
			req.Header.Set("X-Pad-Client", "cli")
		}
		req.RemoteAddr = "192.0.2.1:1234"
		rr := httptest.NewRecorder()
		if _, err := srv.createAuthSession(rr, req, a.user, time.Hour); err == nil {
			t.Fatalf("cli=%v: createAuthSession minted a session for an unclaimed account", cli)
		}
		if rr.Code != http.StatusForbidden || veErrorCode(rr) != "account_unclaimed" {
			t.Fatalf("cli=%v: %d %s, want 403 account_unclaimed", cli, rr.Code, rr.Body.String())
		}
		if c := rr.Header().Get("Set-Cookie"); c != "" {
			t.Fatalf("cli=%v: a cookie was set: %s", cli, c)
		}
	}
	if n := countRows(t, srv, `SELECT COUNT(*) FROM sessions WHERE user_id = ?`, a.user.ID); n != 0 {
		t.Fatalf("%d sessions for an unclaimed account", n)
	}
}

// TestUnclaimed_PasswordLoginImpossible: the placeholder address with any
// password gets the uniform 401, and no session exists afterwards.
func TestUnclaimed_PasswordLoginImpossible(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	a := newUnclaimedAgent(t, srv)
	for i, pw := range []string{"", "password123", "correct-horse-battery-staple"} {
		// A fresh address per pair: the per-IP sign-in limiter is not under test.
		addr := "198.51.100." + string(rune('1'+i)) + ":1"
		rr := doRequestFromRemoteAddr(srv, "POST", "/api/v1/auth/login", map[string]string{"email": a.user.Email, "password": pw}, addr)
		unknown := doRequestFromRemoteAddr(srv, "POST", "/api/v1/auth/login", map[string]string{"email": "nobody@example.com", "password": pw}, addr)
		if rr.Code != http.StatusUnauthorized && rr.Code != http.StatusBadRequest {
			t.Fatalf("password %q: %d %s", pw, rr.Code, rr.Body.String())
		}
		if rr.Code != unknown.Code || rr.Body.String() != unknown.Body.String() {
			t.Errorf("password %q: unclaimed %d %s, unknown %d %s", pw, rr.Code, rr.Body.String(), unknown.Code, unknown.Body.String())
		}
	}
	if n := countRows(t, srv, `SELECT COUNT(*) FROM sessions WHERE user_id = ?`, a.user.ID); n != 0 {
		t.Fatalf("%d sessions after password login attempts", n)
	}
}

// countingMailSink is an email endpoint that counts what reaches it.
func countingMailSink(t *testing.T) (*email.Sender, *atomic.Int64) {
	t.Helper()
	var n atomic.Int64
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"message":"sent"}`))
	}))
	t.Cleanup(ts.Close)
	sender := email.NewSender("test-api-key", "noreply@pad.test", "Pad", "http://pad.test")
	sender.SetEndpoint(ts.URL, ts.Client())
	return sender, &n
}

// TestUnclaimed_ForgotAndResendNoOp: both answer an unclaimed address exactly
// as an unknown one, mint no token, and send nothing.
func TestUnclaimed_ForgotAndResendNoOp(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	a := newUnclaimedAgent(t, srv)
	sender, sent := countingMailSink(t)
	srv.baseURL = "https://pad.test"
	srv.SetEmailSender(sender)
	srv.cloudMode = true
	// A fresh address per request: the per-IP limiters are not under test.
	for i, path := range []string{"/api/v1/auth/forgot-password", "/api/v1/auth/resend-verification"} {
		rr := doRequestFromRemoteAddr(srv, "POST", path, map[string]string{"email": a.user.Email}, "198.51.100."+string(rune('1'+2*i))+":1")
		unknown := doRequestFromRemoteAddr(srv, "POST", path, map[string]string{"email": "nobody@example.com"}, "198.51.100."+string(rune('2'+2*i))+":1")
		if rr.Code != http.StatusOK || rr.Body.String() != unknown.Body.String() {
			t.Errorf("%s: unclaimed %d %s, unknown %d %s", path, rr.Code, rr.Body.String(), unknown.Code, unknown.Body.String())
		}
	}
	// A positive control: an ordinary account's reset is sent, so the sink
	// works and the sends above had their chance to arrive first.
	if _, err := srv.store.CreateUser(models.UserCreate{Email: "real@example.com", Password: "correct-horse-battery"}); err != nil {
		t.Fatal(err)
	}
	doRequestFromRemoteAddr(srv, "POST", "/api/v1/auth/forgot-password", map[string]string{"email": "real@example.com"}, "198.51.100.9:1")
	deadline := time.Now().Add(5 * time.Second)
	for sent.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	for _, q := range []string{
		`SELECT COUNT(*) FROM password_reset_tokens WHERE user_id = ?`,
		`SELECT COUNT(*) FROM email_verification_tokens WHERE user_id = ?`,
	} {
		if n := countRows(t, srv, q, a.user.ID); n != 0 {
			t.Errorf("%s: %d rows", q, n)
		}
	}
	if n := sent.Load(); n != 1 {
		t.Errorf("%d mails reached the endpoint, want 1 (the control)", n)
	}
}

// TestReservedDomain_RegisterInviteOAuthRefused: no door that takes a
// person's address accepts one in the unclaimed domain.
func TestReservedDomain_RegisterInviteOAuthRefused(t *testing.T) {
	t.Parallel()
	addr := "agent+someone@unclaimed.pad.invalid"
	srv := testServer(t)
	task3392SameAnswer(t, "bootstrap",
		doLoopbackRequest(srv, "POST", "/api/v1/auth/bootstrap", map[string]string{"email": addr, "name": "X", "password": task3392Password}),
		doLoopbackRequest(srv, "POST", "/api/v1/auth/bootstrap", map[string]string{"email": "not-an-email", "name": "X", "password": task3392Password}))
	token := bootstrapFirstUser(t, srv, "owner-4930@example.com", "Owner")
	task3392SameAnswer(t, "register",
		doRequestWithCookie(srv, "POST", "/api/v1/auth/register", map[string]string{"email": addr, "name": "X", "password": task3392Password}, token),
		doRequestWithCookie(srv, "POST", "/api/v1/auth/register", map[string]string{"email": "not-an-email", "name": "X", "password": task3392Password}, token))
	ws := createWSForTestWithCookie(t, srv, token)
	rr := doRequestWithCookie(srv, "POST", "/api/v1/workspaces/"+ws+"/members/invite", map[string]string{"email": addr, "role": "editor"}, token)
	if rr.Code != http.StatusBadRequest {
		t.Errorf("invite at the unclaimed domain: %d %s, want 400", rr.Code, rr.Body.String())
	}
	if n := countRows(t, srv, `SELECT COUNT(*) FROM workspace_invitations WHERE email LIKE '%unclaimed.pad.invalid'`); n != 0 {
		t.Errorf("%d invitations to the unclaimed domain", n)
	}

	// OAuth sign-in (the cloud sidecar's door) refuses the domain too.
	srv.SetCloudMode(oauthProviderTestSecret)
	oauth := func(email string) *httptest.ResponseRecorder {
		body := oauthLoginBody(email)
		body["cloud_secret"] = oauthProviderTestSecret
		return doRequestWithHeadersFromAddr(srv, "POST", "/api/v1/auth/oauth-login", body,
			map[string]string{"X-Cloud-Secret": oauthProviderTestSecret}, "198.51.100.7:1")
	}
	task3392SameAnswer(t, "oauth-login", oauth(addr), oauth("not-an-email"))
	if n := countRows(t, srv, `SELECT COUNT(*) FROM users WHERE email LIKE '%unclaimed.pad.invalid'`); n != 0 {
		t.Errorf("%d users at the unclaimed domain", n)
	}
}

// TestSetPlan_RefusesUnclaimed: neither the sidecar's plan door nor the
// admin user update can give an unclaimed account a plan.
func TestSetPlan_RefusesUnclaimed(t *testing.T) {
	t.Parallel()
	srv, adminToken, _ := planSourceServer(t)
	a := newUnclaimedAgent(t, srv)
	if rr := postSetPlan(t, srv, map[string]string{"user_id": a.user.ID, "plan": "pro", "source": "stripe"}); rr.Code != http.StatusConflict || veErrorCode(rr) != "account_unclaimed" {
		t.Errorf("/admin/plan: %d %s, want 409 account_unclaimed", rr.Code, rr.Body.String())
	}
	if rr := doRequestWithCookie(srv, "PATCH", "/api/v1/admin/users/"+a.user.ID, map[string]any{"plan": "pro"}, adminToken); rr.Code != http.StatusConflict || veErrorCode(rr) != "account_unclaimed" {
		t.Errorf("admin PATCH plan: %d %s, want 409 account_unclaimed", rr.Code, rr.Body.String())
	}
	got, err := srv.store.GetUser(a.user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Plan != "unclaimed" {
		t.Errorf("plan = %q", got.Plan)
	}
}

// TestUnclaimed_SessionPayload: the session payload says unclaimed, with the
// expiry, for an unclaimed account only; an ordinary account's payload has
// neither key, so its bytes are as before.
func TestUnclaimed_SessionPayload(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	a := newUnclaimedAgent(t, srv)
	p := sessionUserPayload(a.user)
	if p["unclaimed"] != true || p["unclaimed_expires_at"] != a.user.UnclaimedUntil {
		t.Fatalf("unclaimed payload = %v", p)
	}
	human, err := srv.store.GetUserByEmail("admin@agents.test")
	if err != nil {
		t.Fatal(err)
	}
	hp := sessionUserPayload(human)
	if _, ok := hp["unclaimed"]; ok {
		t.Fatalf("ordinary payload carries unclaimed: %v", hp)
	}
	if _, ok := hp["unclaimed_expires_at"]; ok {
		t.Fatalf("ordinary payload carries unclaimed_expires_at: %v", hp)
	}
	b, _ := json.Marshal(hp)
	if strings.Contains(string(b), "unclaimed") {
		t.Fatalf("ordinary payload mentions unclaimed: %s", b)
	}
}
