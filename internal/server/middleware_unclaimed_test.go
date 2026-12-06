package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// assertUnclaimedRefused asserts a 403 account_unclaimed whose
// details.reason is account_unclaimed too.
func assertUnclaimedRefused(t *testing.T, rr *httptest.ResponseRecorder, what string) {
	t.Helper()
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Details struct {
				Reason string `json:"reason"`
			} `json:"details"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &env)
	if rr.Code != http.StatusForbidden || env.Error.Code != "account_unclaimed" || env.Error.Details.Reason != "account_unclaimed" {
		t.Errorf("%s: %d %s, want 403 account_unclaimed", what, rr.Code, rr.Body.String())
	}
}

// agentItem creates an item as the agent and returns its ref, which no
// rename moves.
func agentItem(t *testing.T, srv *Server, a unclaimedAgent) string {
	t.Helper()
	rr := veDoBearer(srv, "POST", a.itemsPath("tasks"), map[string]any{"title": "agent item"}, a.token)
	if rr.Code != http.StatusCreated {
		t.Fatalf("item create: %d %s", rr.Code, rr.Body.String())
	}
	var it models.Item
	if err := json.Unmarshal(rr.Body.Bytes(), &it); err != nil {
		t.Fatal(err)
	}
	return it.Ref
}

// TestUnclaimedGate_ContentAllowed: an unclaimed account writes content in
// its own workspace, in cloud mode (where it is unverified, and the email
// gate steps aside for it) and self-hosted.
func TestUnclaimedGate_ContentAllowed(t *testing.T) {
	t.Parallel()
	for _, cloud := range []bool{true, false} {
		srv := testServer(t)
		srv.cloudMode = cloud
		a := newUnclaimedAgent(t, srv)
		slug := agentItem(t, srv, a)
		base := "/api/v1/workspaces/" + a.ws.Slug
		for _, c := range []struct {
			method, path string
			body         any
			want         int
		}{
			{"PATCH", base + "/items/" + slug, map[string]any{"title": "renamed"}, http.StatusOK},
			{"POST", base + "/items/" + slug + "/comments", map[string]any{"body": "a comment"}, http.StatusCreated},
			{"PATCH", base, map[string]any{"name": "Renamed Space"}, http.StatusOK},
			{"GET", base, nil, http.StatusOK},
			{"GET", base + "/items/" + slug, nil, http.StatusOK},
		} {
			if rr := veDoBearer(srv, c.method, c.path, c.body, a.token); rr.Code != c.want {
				t.Errorf("cloud=%v %s %s: %d %s, want %d", cloud, c.method, c.path, rr.Code, rr.Body.String(), c.want)
			}
		}
	}
}

// TestUnclaimedGate_Locked: every lever beyond content is refused.
func TestUnclaimedGate_Locked(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	srv.cloudMode = true
	a := newUnclaimedAgent(t, srv)
	slug := agentItem(t, srv, a)
	base := "/api/v1/workspaces/" + a.ws.Slug
	for _, c := range []struct {
		what, method, path string
		body               any
	}{
		{"invite", "POST", base + "/members/invite", map[string]any{"email": "x@example.com", "role": "editor"}},
		{"grant", "POST", base + "/items/" + slug + "/grants", map[string]any{"email": "x@example.com", "permission": "view"}},
		{"share link", "POST", base + "/items/" + slug + "/share-links", map[string]any{}},
		{"workspace token", "POST", base + "/tokens/", map[string]any{"name": "t"}},
		{"account token", "POST", "/api/v1/auth/tokens", map[string]any{"name": "t"}},
		{"webhook", "POST", base + "/webhooks/", map[string]any{"url": "https://example.com/h"}},
		{"app install", "POST", base + "/apps/install/preview", map[string]any{}},
		{"import url", "POST", "/api/v1/import/url", map[string]any{"url": "https://example.com/x.md"}},
		{"chat send", "POST", "/api/v1/me/conversations", map[string]any{}},
		{"new workspace", "POST", "/api/v1/workspaces/", map[string]any{"name": "Second"}},
		{"workspace import", "POST", "/api/v1/workspaces/import", map[string]any{}},
		{"calendar feed", "POST", "/api/v1/me/calendar-feeds", map[string]any{"name": "f"}},
		{"profile", "PATCH", "/api/v1/auth/me", map[string]any{"name": "n"}},
	} {
		assertUnclaimedRefused(t, veDoBearer(srv, c.method, c.path, c.body, a.token), c.what)
	}
}

// TestUnclaimedGate_PATRefused: the agent's own pinned token, the path an
// agent uses, cannot mint a token, a webhook or a workspace, and no row is
// written.
func TestUnclaimedGate_PATRefused(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	a := newUnclaimedAgent(t, srv)
	base := "/api/v1/workspaces/" + a.ws.Slug
	assertUnclaimedRefused(t, veDoBearer(srv, "POST", base+"/tokens/", map[string]any{"name": "second"}, a.token), "token")
	assertUnclaimedRefused(t, veDoBearer(srv, "POST", base+"/webhooks/", map[string]any{"url": "https://example.com/h"}, a.token), "webhook")
	assertUnclaimedRefused(t, veDoBearer(srv, "POST", "/api/v1/workspaces/", map[string]any{"name": "Second"}, a.token), "workspace")
	for q, want := range map[string]int{
		`SELECT COUNT(*) FROM api_tokens WHERE user_id = ?`:                              1,
		`SELECT COUNT(*) FROM webhooks WHERE workspace_id = '` + a.ws.ID + `' OR ? = ''`: 0,
		`SELECT COUNT(*) FROM workspaces WHERE owner_id = ?`:                             1,
	} {
		if n := countRows(t, srv, q, a.user.ID); n != want {
			t.Errorf("%s: %d, want %d", q, n, want)
		}
	}
}

// TestUnclaimedGate_PathVariants: spellings of a refused route either
// classify as that route and are refused, or match no route and 404. None
// reaches the handler.
func TestUnclaimedGate_PathVariants(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	a := newUnclaimedAgent(t, srv)
	ws := "/api/v1/workspaces/" + a.ws.Slug
	for _, p := range []struct{ path, body string }{
		{ws + "/tokens", `{"name":"v"}`},
		{ws + "/tokens/", `{"name":"v"}`},
		{ws + "//tokens/", `{"name":"v"}`},
		{ws + "/%74okens/", `{"name":"v"}`},
		{"/api/v1/workspaces/" + a.ws.Slug + "%2Ftokens/", `{"name":"v"}`},
		{ws + "/Tokens/", `{"name":"v"}`},
		{ws + "/tokens/?x=1", `{"name":"v"}`},
		{ws + "/members/invite", `{"email":"v@example.com","role":"editor"}`},
		{ws + "/members/invite/", `{"email":"v@example.com","role":"editor"}`},
		{ws + "//members//invite", `{"email":"v@example.com","role":"editor"}`},
		{ws + "/members/%69nvite", `{"email":"v@example.com","role":"editor"}`},
		{ws + "/members%2Finvite", `{"email":"v@example.com","role":"editor"}`},
		{ws + "/Members/Invite", `{"email":"v@example.com","role":"editor"}`},
	} {
		req := httptest.NewRequest("POST", "http://example.com"+p.path, strings.NewReader(p.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+a.token)
		req.RemoteAddr = "192.0.2.1:1234"
		rr := httptest.NewRecorder()
		srv.ServeHTTP(rr, req)
		if rr.Code == http.StatusForbidden && veErrorCode(rr) == "account_unclaimed" {
			continue
		}
		if rr.Code != http.StatusNotFound && rr.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s: %d %s, want 403 account_unclaimed or the router's 404/405", p.path, rr.Code, rr.Body.String())
		}
	}
	for q, want := range map[string]int{
		`SELECT COUNT(*) FROM api_tokens WHERE user_id = ?`:                                              1,
		`SELECT COUNT(*) FROM workspace_invitations WHERE invited_by = ?`:                                0,
		`SELECT COUNT(*) FROM workspace_members WHERE user_id <> ? AND workspace_id = '` + a.ws.ID + `'`: 0,
	} {
		if n := countRows(t, srv, q, a.user.ID); n != want {
			t.Errorf("%s: %d, want %d", q, n, want)
		}
	}
}

// TestUnclaimedGate_WorkspacePatchCannotChangeSlug: the allowed workspace
// PATCH takes no slug, and the rename route is refused.
func TestUnclaimedGate_WorkspacePatchCannotChangeSlug(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	a := newUnclaimedAgent(t, srv)
	base := "/api/v1/workspaces/" + a.ws.Slug
	veDoBearer(srv, "PATCH", base, map[string]any{"slug": "squatted-slug", "name": "Same Space"}, a.token)
	got, err := srv.store.GetWorkspaceByID(a.ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Slug != a.ws.Slug {
		t.Fatalf("slug changed to %q", got.Slug)
	}
	assertUnclaimedRefused(t, veDoBearer(srv, "PATCH", base+"/slug", map[string]any{"slug": "squatted-slug"}, a.token), "rename")
}

// TestUnclaimedGate_PlaybookMatchRefused: the match route spends a provider
// call, so it is refused, and the provider is never asked. The control is an
// ordinary caller on the same server, whose match does reach the provider.
func TestUnclaimedGate_PlaybookMatchRefused(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	slug := createWSWithCollections(t, srv)
	createItem(t, srv, slug, "playbooks", map[string]interface{}{
		"title":  "Ship",
		"fields": `{"status":"active"}`,
	})
	p := matchNoneProvider()
	attachMatchRunner(srv, p)
	if rr := doRequest(srv, "POST", "/api/v1/workspaces/"+slug+"/playbooks/match", matchRequestBody("ship it")); rr.Code != http.StatusOK {
		t.Fatalf("control match: %d %s", rr.Code, rr.Body.String())
	}
	if got := p.callCount(); got != 1 {
		t.Fatalf("control: provider called %d times, want 1", got)
	}

	a := newUnclaimedAgent(t, srv)
	assertUnclaimedRefused(t, veDoBearer(srv, "POST", "/api/v1/workspaces/"+a.ws.Slug+"/playbooks/match",
		matchRequestBody("ship it"), a.token), "playbooks/match")
	if got := p.callCount(); got != 1 {
		t.Errorf("provider called %d times after the unclaimed match, want 1 (the control only)", got)
	}
}

// unclaimedSessionToken plants a session row for an unclaimed account
// directly, past the store refusal, to prove a handler's own check.
func unclaimedSessionToken(t *testing.T, srv *Server, userID string) string {
	t.Helper()
	if _, err := srv.store.DB().Exec(`UPDATE users SET unclaimed_until = NULL WHERE id = ?`, userID); err != nil {
		t.Fatal(err)
	}
	tok, err := srv.store.CreateSession(userID, "test", "192.0.2.1", testSessionUA, webSessionTTL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.store.DB().Exec(`UPDATE users SET unclaimed_until = ? WHERE id = ?`,
		time.Now().UTC().Add(time.Hour).Format(time.RFC3339), userID); err != nil {
		t.Fatal(err)
	}
	return tok
}

// TestUnclaimed_OAuthAuthorizeRefused: an unclaimed account is refused at the
// consent render and at decide, before any consent or code exists. The
// session is planted past the store refusal, to prove the handlers' own check.
func TestUnclaimed_OAuthAuthorizeRefused(t *testing.T) {
	t.Parallel()
	srv, _ := oauthEnabledTestServer(t)
	a := newUnclaimedAgent(t, srv)
	tok := unclaimedSessionToken(t, srv, a.user.ID)
	clientID := registerTestClient(t, srv, "https://app.test/cb")
	q := url.Values{
		"client_id":             {clientID},
		"response_type":         {"code"},
		"redirect_uri":          {"https://app.test/cb"},
		"scope":                 {"pad:read"},
		"code_challenge":        {s256Challenge("verifier-the-quick-brown-fox-1234567890-abcdef-1234")},
		"code_challenge_method": {"S256"},
		"resource":              {testCanonicalAudience},
		"state":                 {"unclaimed-state-12345"},
	}
	assertUnclaimedRefused(t, doAuthedRequest(srv, "GET", "/oauth/authorize?"+q.Encode(), nil, tok), "authorize")
	q.Set("decision", "approve")
	req := httptest.NewRequest("POST", "/oauth/authorize/decide", strings.NewReader(q.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", testSessionUA)
	req.AddCookie(&http.Cookie{Name: sessionCookieName(srv.secureCookies), Value: tok})
	req.RemoteAddr = "192.0.2.1:1234"
	rr := httptest.NewRecorder()
	srv.ServeHTTP(rr, req)
	assertUnclaimedRefused(t, rr, "decide")
	if n := countRows(t, srv, `SELECT COUNT(*) FROM oauth_connections WHERE user_id = ?`, a.user.ID); n != 0 {
		t.Errorf("%d connections", n)
	}
	if n := countRows(t, srv, `SELECT COUNT(*) FROM oauth_authorization_codes WHERE ? <> ''`, a.user.ID); n != 0 {
		t.Errorf("%d authorization codes", n)
	}
}

// TestVerifiedEmailGate_UnverifiedUserUnchanged: an ordinary unverified
// cloud user (unclaimed_until NULL) is still refused email_not_verified, by
// the HTTP gate and by the predicate the remote MCP hook is wired to.
func TestVerifiedEmailGate_UnverifiedUserUnchanged(t *testing.T) {
	t.Parallel()
	f := newVerifiedEmailFixture(t, true)
	assertBlocked(t, veDoBearer(f.srv, "POST", f.itemsPath(), map[string]any{"title": "blocked"}, f.unv.bearer), "unverified PAT item-create")
	assertBlocked(t, doRequestWithCookie(f.srv, "POST", f.itemsPath(), map[string]any{"title": "blocked"}, f.unv.session), "unverified session item-create")
	u, err := f.srv.store.GetUser(f.unv.id)
	if err != nil {
		t.Fatal(err)
	}
	if u.IsUnclaimed() || !EmailVerificationBlocks(true, u) {
		t.Fatal("EmailVerificationBlocks(cloud, unverified) is false")
	}
	if EmailVerificationBlocks(false, u) {
		t.Fatal("EmailVerificationBlocks(self-hosted, unverified) is true")
	}
	a := newUnclaimedAgent(t, f.srv)
	if EmailVerificationBlocks(true, a.user) {
		t.Fatal("EmailVerificationBlocks blocks an unclaimed account, whose own gate decides")
	}
}

// TestUnclaimedWriteRateLimit: an unclaimed account's requests draw on its
// own buckets, keyed by user: writes on UnclaimedWrite (300 an hour, burst
// 100), reads on UnclaimedAPI (120 a minute). Each bucket is drained
// directly, below the general per-user API bucket's burst, and the next
// request is refused while the other kind still passes. The synthesized
// form is the remote MCP path: the dispatcher attaches the user to the
// context and re-enters the same /api/v1 chain.
func TestUnclaimedWriteRateLimit(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	a := newUnclaimedAgent(t, srv)
	rl := srv.rateLimiters
	if rl.UnclaimedWrite.config.Burst != 100 || rl.UnclaimedAPI.config.Burst != 120 {
		t.Fatalf("bursts = %d/%d, want 100/120", rl.UnclaimedWrite.config.Burst, rl.UnclaimedAPI.config.Burst)
	}
	seen := "/api/v1/workspaces/" + a.ws.Slug + "/me/seen"
	read := "/api/v1/workspaces/" + a.ws.Slug
	if rr := veDoBearer(srv, "PUT", seen, map[string]any{}, a.token); rr.Code == http.StatusTooManyRequests {
		t.Fatalf("first write limited: %s", rr.Body.String())
	}
	for rl.UnclaimedWrite.allow("user:" + a.user.ID) {
	}
	if rr := veDoBearer(srv, "PUT", seen, map[string]any{}, a.token); rr.Code != http.StatusTooManyRequests {
		t.Fatalf("write past the bucket: %d %s, want 429", rr.Code, rr.Body.String())
	}
	mcpReq := httptest.NewRequest("PUT", seen, strings.NewReader(`{}`))
	mcpReq.Header.Set("Content-Type", "application/json")
	mcpReq = mcpReq.WithContext(WithAPITokenAuth(WithCurrentUser(mcpReq.Context(), a.user)))
	rr := httptest.NewRecorder()
	srv.ServeHTTP(rr, mcpReq)
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("synthesized (MCP) write past the bucket: %d %s, want 429", rr.Code, rr.Body.String())
	}
	if rr := veDoBearer(srv, "GET", read, nil, a.token); rr.Code != http.StatusOK {
		t.Fatalf("read with the write bucket empty: %d %s", rr.Code, rr.Body.String())
	}
	for rl.UnclaimedAPI.allow("user:" + a.user.ID) {
	}
	if rr := veDoBearer(srv, "GET", read, nil, a.token); rr.Code != http.StatusTooManyRequests {
		t.Fatalf("read past the bucket: %d %s, want 429", rr.Code, rr.Body.String())
	}
	// Another account's buckets are its own.
	b := newUnclaimedAgent(t, srv)
	if rr := veDoBearer(srv, "PUT", "/api/v1/workspaces/"+b.ws.Slug+"/me/seen", map[string]any{}, b.token); rr.Code == http.StatusTooManyRequests {
		t.Fatalf("another unclaimed account was limited: %s", rr.Body.String())
	}
}

// TestUnclaimedRequestBlocked_MCPPaths: the predicate the MCP hook is wired
// to classifies a dispatcher path the way the HTTP gate does, query and all.
func TestUnclaimedRequestBlocked_MCPPaths(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	a := newUnclaimedAgent(t, srv)
	ws := "/api/v1/workspaces/" + a.ws.Slug
	for _, c := range []struct {
		method, path string
		blocked      bool
	}{
		{"POST", ws + "/collections/tasks/items", false},
		{"POST", ws + "/collections/tasks/items?x=1", false},
		{"PATCH", ws + "/items/TASK-1", false},
		{"GET", ws + "/tokens/", false},
		{"POST", ws + "/tokens/", true},
		{"POST", ws + "/members/invite?x=1", true},
		{"POST", "/api/v1/workspaces/", true},
	} {
		if got := srv.UnclaimedRequestBlocked(a.user, c.method, c.path); got != c.blocked {
			t.Errorf("%s %s: blocked=%v, want %v", c.method, c.path, got, c.blocked)
		}
	}
	human := &models.User{ID: "h"}
	if srv.UnclaimedRequestBlocked(human, "POST", ws+"/tokens/") || srv.UnclaimedRequestBlocked(nil, "POST", ws+"/tokens/") {
		t.Error("the gate blocked a claimed or anonymous caller")
	}
}

var routeParamRe = regexp.MustCompile(`\{[^}]+\}`)

// TestUnclaimedGate_RoutePolicyGolden lists every mutating route, each marked
// allow, refuse or outside (not under /api/v1, which this gate never sees),
// and compares the list with testdata/unclaimed_route_policy.txt. A route
// added or removed changes the list and fails until the file is regenerated
// (PAD_UPDATE_UNCLAIMED_ROUTES=1) and the change reviewed; an allow-table
// key matching no route fails; and every refuse line is sent through the
// real stack as the unclaimed account and must answer account_unclaimed.
func TestUnclaimedGate_RoutePolicyGolden(t *testing.T) {
	srv := testServer(t)
	a := newUnclaimedAgent(t, srv)
	var lines []string
	seen := map[string]bool{}
	var refused []string
	err := chi.Walk(srv.router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if !isMutatingMethod(method) {
			return nil
		}
		route = strings.ReplaceAll(route, "/*/", "/")
		key := method + " " + route
		if seen[key] {
			return nil
		}
		seen[key] = true
		class := "refuse"
		switch {
		case !strings.HasPrefix(route, "/api/v1/"):
			class = "outside"
			if unclaimedAllowedRoutes[key] {
				t.Errorf("%s is allowed but outside /api/v1", key)
			}
		case unclaimedAllowedRoutes[key]:
			class = "allow"
		default:
			refused = append(refused, key)
		}
		lines = append(lines, class+" "+key)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for key := range unclaimedAllowedRoutes {
		if !seen[key] {
			t.Errorf("allow-table key %q matches no route", key)
		}
	}
	sort.Slice(lines, func(i, j int) bool {
		ki, kj := lines[i][strings.IndexByte(lines[i], ' ')+1:], lines[j][strings.IndexByte(lines[j], ' ')+1:]
		pi, pj := ki[strings.IndexByte(ki, ' ')+1:], kj[strings.IndexByte(kj, ' ')+1:]
		if pi != pj {
			return pi < pj
		}
		return ki < kj
	})
	got := strings.Join(lines, "\n") + "\n"
	golden := filepath.Join("testdata", "unclaimed_route_policy.txt")
	if os.Getenv("PAD_UPDATE_UNCLAIMED_ROUTES") == "1" {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read %s: %v (regenerate with PAD_UPDATE_UNCLAIMED_ROUTES=1)", golden, err)
	}
	if string(want) != got {
		wantSet := map[string]bool{}
		for _, l := range strings.Split(strings.TrimSpace(string(want)), "\n") {
			wantSet[l] = true
		}
		for _, l := range lines {
			if !wantSet[l] {
				t.Errorf("route policy: %q is not in %s", l, golden)
			}
			delete(wantSet, l)
		}
		for l := range wantSet {
			t.Errorf("route policy: %q is in %s but not routed (or classed differently)", l, golden)
		}
		t.Fatalf("the mutating routes moved: classify each in unclaimedAllowedRoutes (middleware_unclaimed.go) " +
			"and regenerate with PAD_UPDATE_UNCLAIMED_ROUTES=1")
	}

	// Behaviour: every refused route answers account_unclaimed to the
	// unclaimed account's own token.
	// The device-activation routes are refused before any credential is
	// read: requireActivateWebSession demands a web session, which an
	// unclaimed account cannot hold.
	earlier := map[string]string{
		"POST /api/v1/activate/lookup":  "session_required",
		"POST /api/v1/activate/approve": "session_required",
		"POST /api/v1/activate/deny":    "session_required",
		"POST /api/v1/activate/claim":   "session_required",
	}
	// The rate limiters are not under test here, and a hundred requests in a
	// burst would trip the per-user bucket first.
	srv.rateLimiters.Stop()
	srv.rateLimiters = nil
	for i, key := range refused {
		method, route, _ := strings.Cut(key, " ")
		path := strings.Replace(route, "{slug}", a.ws.Slug, 1)
		path = routeParamRe.ReplaceAllString(path, "x")
		path = strings.ReplaceAll(path, "*", "x")
		body, _ := json.Marshal(map[string]any{})
		req := httptest.NewRequest(method, path, strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+a.token)
		// A fresh address per request: the per-IP auth limiters are not
		// under test.
		req.RemoteAddr = fmt.Sprintf("198.18.%d.%d:1", i/250, i%250+1)
		rr := httptest.NewRecorder()
		srv.ServeHTTP(rr, req)
		if code, ok := earlier[key]; ok {
			if veErrorCode(rr) != code {
				t.Errorf("refuse %s: %d %s, want %s", key, rr.Code, rr.Body.String(), code)
			}
			continue
		}
		if rr.Code != http.StatusForbidden || veErrorCode(rr) != "account_unclaimed" {
			t.Errorf("refuse %s (sent as %s): %d %s", key, path, rr.Code, rr.Body.String())
		}
	}
	t.Logf("%d mutating routes: %d refused", len(lines), len(refused))
}
