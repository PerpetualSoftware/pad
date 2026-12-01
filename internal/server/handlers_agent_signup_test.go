package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/PerpetualSoftware/pad/internal/collections"
	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

// agentSignupTestTermsURL is the terms link every switched-on fixture sets:
// signup is never on without one.
const agentSignupTestTermsURL = "https://example.com/agent-terms"

// agentSignupServer is a self-hosted server with agent signup switched on:
// the operator's opt-in, the platform setting and the terms URL.
func agentSignupServer(t *testing.T) *Server {
	t.Helper()
	return agentSignupServerBehind(t, "")
}

// agentSignupServerBehind is agentSignupServer trusting proxies in cidrs. The
// router reads the trusted set when it is built, on the first request, so it
// is set before any.
func agentSignupServerBehind(t *testing.T, cidrs string) *Server {
	t.Helper()
	srv := testServer(t)
	if cidrs != "" {
		srv.SetTrustedProxies(cidrs)
	}
	bootstrapFirstUser(t, srv, "admin@agents.test", "Admin")
	srv.SetAgentSignupAllowed(true)
	if err := srv.store.SetPlatformSetting("agent_signup_terms_url", agentSignupTestTermsURL); err != nil {
		t.Fatal(err)
	}
	if err := srv.store.SetPlatformSetting("agent_signup_enabled", "true"); err != nil {
		t.Fatal(err)
	}
	return srv
}

func agentSignupReq(srv *Server, method, addr string, body any, headers map[string]string) *httptest.ResponseRecorder {
	var rdr *strings.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = strings.NewReader(string(b))
	} else {
		rdr = strings.NewReader("")
	}
	req := httptest.NewRequest(method, "/api/v1/agent-signup", rdr)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	req.RemoteAddr = addr
	rr := httptest.NewRecorder()
	srv.ServeHTTP(rr, req)
	return rr
}

type agentSignupAnswer struct {
	Token          string `json:"token"`
	TokenExpiresAt string `json:"token_expires_at"`
	User           struct {
		Username  string `json:"username"`
		Unclaimed bool   `json:"unclaimed"`
	} `json:"user"`
	Workspace struct {
		Slug string `json:"slug"`
		URL  string `json:"url"`
	} `json:"workspace"`
	Claim struct {
		URL         string `json:"url"`
		Code        string `json:"code"`
		ActivateURL string `json:"activate_url"`
		ExpiresAt   string `json:"expires_at"`
	} `json:"claim"`
	Limits    map[string]int    `json:"limits"`
	Locked    []string          `json:"locked"`
	MCP       map[string]string `json:"mcp"`
	Directive string            `json:"directive"`
}

func signUp(t *testing.T, srv *Server, addr string) agentSignupAnswer {
	t.Helper()
	rr := agentSignupReq(srv, "POST", addr, map[string]any{"agent_name": "Claude", "accept_terms": true}, nil)
	if rr.Code != http.StatusCreated {
		t.Fatalf("signup from %s: %d %s", addr, rr.Code, rr.Body.String())
	}
	var a agentSignupAnswer
	if err := json.Unmarshal(rr.Body.Bytes(), &a); err != nil {
		t.Fatal(err)
	}
	return a
}

// TestAgentSignup_SwitchOff404: off, both methods answer exactly what an
// unrouted path does, and nothing is created.
func TestAgentSignup_SwitchOff404(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name           string
		cloud, allowed bool
		setting, terms string
	}{
		{"cloud, setting false", true, false, "false", agentSignupTestTermsURL},
		{"cloud, setting unset, terms unset", true, false, "", ""},
		{"cloud, setting true, terms unset", true, false, "true", ""},
		{"self-hosted, env unset, setting true", false, false, "true", agentSignupTestTermsURL},
		{"self-hosted, env on, setting unset", false, true, "", agentSignupTestTermsURL},
		{"self-hosted, env on, setting false", false, true, "false", agentSignupTestTermsURL},
		{"self-hosted, env on, setting true, terms unset", false, true, "true", ""},
	} {
		srv := testServer(t)
		bootstrapFirstUser(t, srv, "admin@agents.test", "Admin")
		srv.cloudMode = c.cloud
		srv.SetAgentSignupAllowed(c.allowed)
		for k, v := range map[string]string{"agent_signup_enabled": c.setting, "agent_signup_terms_url": c.terms} {
			if v == "" {
				continue
			}
			if err := srv.store.SetPlatformSetting(k, v); err != nil {
				t.Fatal(err)
			}
		}
		// The router's own 404 is what an authenticated caller gets for a
		// path with no route (an anonymous one is told to sign in first).
		admin, _ := srv.store.GetUserByEmail("admin@agents.test")
		pat, err := srv.store.CreateAPIToken(admin.ID, models.APITokenCreate{Name: "probe"}, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		before := countRows(t, srv, `SELECT COUNT(*) FROM users`)
		for _, method := range []string{"GET", "POST"} {
			rr := agentSignupReq(srv, method, "192.0.2.50:1", map[string]any{"agent_name": "x", "accept_terms": true}, nil)
			req := httptest.NewRequest(method, "/api/v1/agent-signup-unrouted", strings.NewReader(`{"agent_name":"x","accept_terms":true}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+pat.Token)
			req.RemoteAddr = "192.0.2.50:1"
			unrouted := httptest.NewRecorder()
			srv.ServeHTTP(unrouted, req)
			if rr.Code != http.StatusNotFound || rr.Body.String() != unrouted.Body.String() ||
				rr.Header().Get("Content-Type") != unrouted.Header().Get("Content-Type") {
				t.Errorf("%s %s: %d %q (%s), unrouted %d %q (%s)", c.name, method, rr.Code, rr.Body.String(), rr.Header().Get("Content-Type"),
					unrouted.Code, unrouted.Body.String(), unrouted.Header().Get("Content-Type"))
			}
		}
		if after := countRows(t, srv, `SELECT COUNT(*) FROM users`); after != before {
			t.Errorf("%s: %d users created", c.name, after-before)
		}
	}
}

// TestAgentSignup_CloudOnByDefault: on Cloud, with the enabled setting
// unset, agent signup is on as soon as a terms URL is configured.
func TestAgentSignup_CloudOnByDefault(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	bootstrapFirstUser(t, srv, "admin@agents.test", "Admin")
	srv.cloudMode = true
	if err := srv.store.SetPlatformSetting("agent_signup_terms_url", agentSignupTestTermsURL); err != nil {
		t.Fatal(err)
	}
	info := agentSignupReq(srv, "GET", "192.0.2.52:1", nil, nil)
	var d map[string]any
	_ = json.Unmarshal(info.Body.Bytes(), &d)
	if info.Code != http.StatusOK || d["enabled"] != true || d["terms_url"] != agentSignupTestTermsURL {
		t.Fatalf("GET: %d %s", info.Code, info.Body.String())
	}
	a := signUp(t, srv, "192.0.2.52:1")
	if a.Token == "" || !a.User.Unclaimed {
		t.Fatalf("signup answer = %+v", a)
	}
}

// TestAgentSignup_LifetimeClampedOnRead: a stored lifetime above the cap
// (written before the cap, or straight into the table) reads as the cap.
func TestAgentSignup_LifetimeClampedOnRead(t *testing.T) {
	t.Parallel()
	srv := agentSignupServer(t)
	if err := srv.store.SetPlatformSetting("agent_signup_lifetime_days", "100000"); err != nil {
		t.Fatal(err)
	}
	info := agentSignupReq(srv, "GET", "192.0.2.53:1", nil, nil)
	var d map[string]any
	_ = json.Unmarshal(info.Body.Bytes(), &d)
	if info.Code != http.StatusOK || d["expires_in_days"] != float64(365) {
		t.Fatalf("discovery: %d %s, want expires_in_days 365", info.Code, info.Body.String())
	}
	a := signUp(t, srv, "192.0.2.53:1")
	exp, err := time.Parse(time.RFC3339, a.TokenExpiresAt)
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Until(exp); d < 365*24*time.Hour-time.Minute || d > 365*24*time.Hour+time.Minute {
		t.Errorf("lifetime %s, want 365 days", d)
	}
}

// TestAgentSignup_DisabledByDefaultSelfHosted: a fresh self-hosted server
// with nothing configured has no agent signup.
func TestAgentSignup_DisabledByDefaultSelfHosted(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	if rr := agentSignupReq(srv, "POST", "192.0.2.51:1", map[string]any{"agent_name": "x", "accept_terms": true}, nil); rr.Code != http.StatusNotFound {
		t.Fatalf("POST: %d %s", rr.Code, rr.Body.String())
	}
	if rr := agentSignupReq(srv, "GET", "192.0.2.51:1", nil, nil); rr.Code != http.StatusNotFound {
		t.Fatalf("GET: %d %s", rr.Code, rr.Body.String())
	}
}

// TestAgentSignup_CreatesPinnedWorkspace: one signup makes an unclaimed
// account owning one seeded workspace, and a token that reaches that
// workspace, expires with the account, and is refused any other.
func TestAgentSignup_CreatesPinnedWorkspace(t *testing.T) {
	t.Parallel()
	srv := agentSignupServer(t)
	a := signUp(t, srv, "192.0.2.60:1")
	if a.Token == "" || !a.User.Unclaimed || a.Workspace.Slug == "" || a.Claim.Code == "" || a.Claim.URL == "" {
		t.Fatalf("answer = %+v", a)
	}
	if len(a.Claim.Code) != 14 || strings.Count(a.Claim.Code, "-") != 2 {
		t.Errorf("claim code %q, want XXXX-XXXX-XXXX", a.Claim.Code)
	}
	if a.Limits["items_per_workspace"] != 250 || a.Limits["workspaces"] != 1 || len(a.Locked) == 0 {
		t.Errorf("limits %v locked %v", a.Limits, a.Locked)
	}
	if !strings.Contains(a.Directive, a.Claim.URL) || strings.Contains(a.Directive, "pad auth") {
		t.Errorf("directive %q", a.Directive)
	}
	if !strings.Contains(a.Directive, "purged 30 days later") {
		t.Errorf("directive does not name the default purge window: %q", a.Directive)
	}
	u, err := srv.store.GetUserByUsername(a.User.Username)
	if err != nil || u == nil {
		t.Fatalf("user: %v", err)
	}
	if !u.IsUnclaimed() || u.Plan != "unclaimed" || u.PasswordSet {
		t.Fatalf("user = %+v", u)
	}
	if a.TokenExpiresAt != u.UnclaimedUntil || a.Claim.ExpiresAt != u.UnclaimedUntil {
		t.Errorf("token/claim expiry %s/%s, account %s", a.TokenExpiresAt, a.Claim.ExpiresAt, u.UnclaimedUntil)
	}
	until, _ := time.Parse(time.RFC3339, u.UnclaimedUntil)
	// The lifetime setting is unset here: the default is 30 days.
	if d := time.Until(until); d < 30*24*time.Hour-time.Minute || d > 30*24*time.Hour+time.Minute {
		t.Errorf("unclaimed for %s, want the 30-day default", d)
	}
	ws, err := srv.store.GetWorkspaceBySlug(a.Workspace.Slug)
	if err != nil || ws == nil || ws.OwnerID != u.ID {
		t.Fatalf("workspace %+v %v", ws, err)
	}
	if rr := veDoBearer(srv, "POST", "/api/v1/workspaces/"+ws.Slug+"/collections/tasks/items", map[string]any{"title": "first"}, a.Token); rr.Code != http.StatusCreated {
		t.Fatalf("item write with the signup token: %d %s", rr.Code, rr.Body.String())
	}
	// Someone else's workspace: the pin answers.
	admin, _ := srv.store.GetUserByEmail("admin@agents.test")
	other, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "Not Yours", OwnerID: admin.ID})
	if err != nil {
		t.Fatal(err)
	}
	rr := veDoBearer(srv, "GET", "/api/v1/workspaces/"+other.Slug, nil, a.Token)
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Details struct {
				Reason string `json:"reason"`
			} `json:"details"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &env)
	if rr.Code != http.StatusForbidden || env.Error.Code != "permission_denied" || env.Error.Details.Reason != "token_workspace_pinned" {
		t.Errorf("other workspace: %d %s, want 403 token_workspace_pinned", rr.Code, rr.Body.String())
	}
	if n := countRows(t, srv, `SELECT COUNT(*) FROM api_tokens WHERE user_id = ?`, u.ID); n != 1 {
		t.Errorf("%d tokens", n)
	}
	if n := countRows(t, srv, `SELECT COUNT(*) FROM sessions WHERE user_id = ?`, u.ID); n != 0 {
		t.Errorf("%d sessions", n)
	}
	if n := countRows(t, srv, `SELECT COUNT(*) FROM activities WHERE user_id = ? AND action = 'register'`, u.ID); n != 1 {
		t.Errorf("%d register audit rows", n)
	}

	// Discovery.
	info := agentSignupReq(srv, "GET", "192.0.2.60:1", nil, nil)
	var d map[string]any
	_ = json.Unmarshal(info.Body.Bytes(), &d)
	if info.Code != http.StatusOK || d["enabled"] != true || d["expires_in_days"] != float64(30) || d["templates"] == nil {
		t.Errorf("discovery: %d %s", info.Code, info.Body.String())
	}
	if d["terms_url"] != agentSignupTestTermsURL {
		t.Errorf("terms_url is not the configured one: %s", info.Body.String())
	}
}

// TestAgentSignup_Settings: the lifetime and terms URL settings take effect.
func TestAgentSignup_Settings(t *testing.T) {
	t.Parallel()
	srv := agentSignupServer(t)
	for k, v := range map[string]string{"agent_signup_lifetime_days": "3", "agent_signup_terms_url": "https://example.com/terms"} {
		if err := srv.store.SetPlatformSetting(k, v); err != nil {
			t.Fatal(err)
		}
	}
	rr := agentSignupReq(srv, "POST", "192.0.2.61:1", map[string]any{"agent_name": "Claude", "accept_terms": true}, nil)
	var out map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &out)
	if rr.Code != http.StatusCreated || out["terms_url"] != "https://example.com/terms" {
		t.Fatalf("%d %s", rr.Code, rr.Body.String())
	}
	exp, _ := time.Parse(time.RFC3339, out["token_expires_at"].(string))
	if d := time.Until(exp); d < 3*24*time.Hour-time.Minute || d > 3*24*time.Hour+time.Minute {
		t.Errorf("lifetime %s, want 3 days", d)
	}
}

// TestAgentSignup_Validation: a refused body creates nothing.
func TestAgentSignup_Validation(t *testing.T) {
	t.Parallel()
	srv := agentSignupServer(t)
	before := countRows(t, srv, `SELECT COUNT(*) FROM users`)
	for i, body := range []map[string]any{
		{"accept_terms": true},
		{"agent_name": "   ", "accept_terms": true},
		{"agent_name": strings.Repeat("n", 61), "accept_terms": true},
		{"agent_name": "Claude"},
		{"agent_name": "Claude", "accept_terms": false},
		{"agent_name": "Claude", "accept_terms": true, "workspace_name": strings.Repeat("w", 81)},
		{"agent_name": "Claude", "accept_terms": true, "template": "no-such-template"},
	} {
		addr := "198.51.100." + string(rune('1'+i)) + ":1"
		if rr := agentSignupReq(srv, "POST", addr, body, nil); rr.Code != http.StatusBadRequest {
			t.Errorf("%v: %d %s, want 400", body, rr.Code, rr.Body.String())
		}
	}
	if after := countRows(t, srv, `SELECT COUNT(*) FROM users`); after != before {
		t.Errorf("%d users created by refused bodies", after-before)
	}
}

// TestAgentSignup_HiddenTemplateRefused: only templates the picker shows.
func TestAgentSignup_HiddenTemplateRefused(t *testing.T) {
	t.Parallel()
	srv := agentSignupServer(t)
	hidden := ""
	for _, tmpl := range collections.ListAllTemplates() {
		if tmpl.Hidden {
			hidden = tmpl.Name
			break
		}
	}
	if hidden == "" {
		t.Skip("no hidden template in this build")
	}
	if rr := agentSignupReq(srv, "POST", "192.0.2.62:1", map[string]any{"agent_name": "C", "accept_terms": true, "template": hidden}, nil); rr.Code != http.StatusBadRequest {
		t.Fatalf("hidden template %q: %d %s", hidden, rr.Code, rr.Body.String())
	}
	visible := collections.ListTemplates()[0].Name
	if rr := agentSignupReq(srv, "POST", "192.0.2.62:1", map[string]any{"agent_name": "C", "accept_terms": true, "template": visible}, nil); rr.Code != http.StatusCreated {
		t.Fatalf("visible template %q: %d %s", visible, rr.Code, rr.Body.String())
	}
}

// TestAgentSignup_PerIPThrottle: the fourth signup in an hour from one
// address is refused.
func TestAgentSignup_PerIPThrottle(t *testing.T) {
	t.Parallel()
	srv := agentSignupServer(t)
	for i := 0; i < 3; i++ {
		signUp(t, srv, "192.0.2.70:1")
	}
	if rr := agentSignupReq(srv, "POST", "192.0.2.70:1", map[string]any{"agent_name": "C", "accept_terms": true}, nil); rr.Code != http.StatusTooManyRequests {
		t.Fatalf("4th: %d %s", rr.Code, rr.Body.String())
	}
}

// TestAgentSignup_NetThrottle: ten live signups from one /24 in a day close
// it, whichever addresses inside it they came from.
func TestAgentSignup_NetThrottle(t *testing.T) {
	t.Parallel()
	srv := agentSignupServer(t)
	for i := 1; i <= 10; i++ {
		signUp(t, srv, "203.0.113."+itoa(i)+":1")
	}
	rr := agentSignupReq(srv, "POST", "203.0.113.200:1", map[string]any{"agent_name": "C", "accept_terms": true}, nil)
	if rr.Code != http.StatusTooManyRequests || veErrorCode(rr) != "agent_signup_throttled" {
		t.Fatalf("11th from the /24: %d %s", rr.Code, rr.Body.String())
	}
	// Another /24 is unaffected.
	signUp(t, srv, "203.0.114.1:1")
}

// TestAgentSignup_GlobalCap: at the hourly cap, signups pause with 503 and
// Retry-After.
func TestAgentSignup_GlobalCap(t *testing.T) {
	t.Parallel()
	srv := agentSignupServer(t)
	if err := srv.store.SetPlatformSetting("agent_signup_hourly_cap", "2"); err != nil {
		t.Fatal(err)
	}
	signUp(t, srv, "192.0.2.80:1")
	signUp(t, srv, "198.51.100.80:1")
	rr := agentSignupReq(srv, "POST", "203.0.113.80:1", map[string]any{"agent_name": "C", "accept_terms": true}, nil)
	if rr.Code != http.StatusServiceUnavailable || veErrorCode(rr) != "agent_signup_paused" || rr.Header().Get("Retry-After") != "3600" {
		t.Fatalf("past the cap: %d %s Retry-After=%q", rr.Code, rr.Body.String(), rr.Header().Get("Retry-After"))
	}
}

// agentSignupBurst fires one POST per address at once and returns the status
// codes and error codes of the answers.
func agentSignupBurst(srv *Server, addrs []string) (codes []int, errCodes []string) {
	codes = make([]int, len(addrs))
	errCodes = make([]string, len(addrs))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, a := range addrs {
		wg.Add(1)
		go func(i int, a string) {
			defer wg.Done()
			<-start
			rr := agentSignupReq(srv, "POST", a, map[string]any{"agent_name": "C", "accept_terms": true}, nil)
			codes[i] = rr.Code
			if rr.Code != http.StatusCreated {
				errCodes[i] = veErrorCode(rr)
			}
		}(i, a)
	}
	close(start)
	wg.Wait()
	return codes, errCodes
}

// TestAgentSignup_ConcurrentCapsHold: a burst of simultaneous signups cannot
// overshoot the hourly cap or the per-network daily cap, because the counts
// and the signup row that they read are taken under one lock.
func TestAgentSignup_ConcurrentCapsHold(t *testing.T) {
	t.Parallel()
	t.Run("hourly", func(t *testing.T) {
		t.Parallel()
		srv := agentSignupServer(t)
		const hourlyCap = 3
		if err := srv.store.SetPlatformSetting("agent_signup_hourly_cap", itoa(hourlyCap)); err != nil {
			t.Fatal(err)
		}
		// Distinct /24s, so neither the per-IP limiter nor the net cap
		// refuses anything.
		var addrs []string
		for i := 1; i <= 10; i++ {
			addrs = append(addrs, "10."+itoa(i)+".0.1:1")
		}
		codes, errCodes := agentSignupBurst(srv, addrs)
		ok := 0
		for i, c := range codes {
			switch {
			case c == http.StatusCreated:
				ok++
			case c == http.StatusServiceUnavailable && errCodes[i] == "agent_signup_paused":
			default:
				t.Errorf("%s: %d %q", addrs[i], c, errCodes[i])
			}
		}
		if ok != hourlyCap {
			t.Fatalf("created %d, want exactly %d (codes %v)", ok, hourlyCap, codes)
		}
	})
	t.Run("net", func(t *testing.T) {
		t.Parallel()
		srv := agentSignupServer(t)
		// Distinct addresses in one /24, so the per-IP limiter refuses
		// nothing and the net cap is the binding one.
		var addrs []string
		for i := 1; i <= agentSignupNetDailyCap+6; i++ {
			addrs = append(addrs, "198.18.7."+itoa(i)+":1")
		}
		codes, errCodes := agentSignupBurst(srv, addrs)
		ok := 0
		for i, c := range codes {
			switch {
			case c == http.StatusCreated:
				ok++
			case c == http.StatusTooManyRequests && errCodes[i] == "agent_signup_throttled":
			default:
				t.Errorf("%s: %d %q", addrs[i], c, errCodes[i])
			}
		}
		if ok != agentSignupNetDailyCap {
			t.Fatalf("created %d, want exactly %d (codes %v)", ok, agentSignupNetDailyCap, codes)
		}
	})
}

// TestAgentSignup_ThrottleKeysOnTrustedClientIP: the throttles and the stored
// network come from the trusted-proxy client address, never a header a
// client sets for itself.
func TestAgentSignup_ThrottleKeysOnTrustedClientIP(t *testing.T) {
	t.Parallel()
	netOf := func(t *testing.T, srv *Server, a agentSignupAnswer) string {
		t.Helper()
		u, err := srv.store.GetUserByUsername(a.User.Username)
		if err != nil || u == nil {
			t.Fatal(err)
		}
		row, err := srv.store.GetAgentSignup(u.ID)
		if err != nil || row == nil {
			t.Fatal(err)
		}
		return row.SignupNet
	}
	post := func(srv *Server, peer, xff string) *httptest.ResponseRecorder {
		return agentSignupReq(srv, "POST", peer, map[string]any{"agent_name": "C", "accept_terms": true},
			map[string]string{"X-Forwarded-For": xff})
	}
	decode := func(t *testing.T, rr *httptest.ResponseRecorder) agentSignupAnswer {
		t.Helper()
		if rr.Code != http.StatusCreated {
			t.Fatalf("%d %s", rr.Code, rr.Body.String())
		}
		var a agentSignupAnswer
		_ = json.Unmarshal(rr.Body.Bytes(), &a)
		return a
	}

	srv := agentSignupServerBehind(t, "172.28.0.0/16")
	if got := netOf(t, srv, decode(t, post(srv, "172.28.0.5:4000", "198.51.100.23"))); got != "198.51.100.0/24" {
		t.Errorf("trusted peer: signup_net %q, want the forwarded /24", got)
	}
	if got := netOf(t, srv, decode(t, post(srv, "203.0.113.9:4000", "198.51.100.23"))); got != "203.0.113.0/24" {
		t.Errorf("untrusted peer: signup_net %q, want the peer's own /24", got)
	}
	if got := netOf(t, srv, decode(t, post(srv, "[2001:db8:1:2:3::9]:4000", ""))); got != "2001:db8:1::/48" {
		t.Errorf("IPv6: signup_net %q, want the /48", got)
	}

	// One key: the forwarded address behind the trusted proxy. Its fourth
	// signup is refused even from another proxy hop; the spoofing client
	// behind an untrusted peer does not spend it.
	srv2 := agentSignupServerBehind(t, "172.28.0.0/16")
	for i := 0; i < 3; i++ {
		decode(t, post(srv2, "203.0.113.50:1", "192.0.2.99")) // untrusted: keyed on 203.0.113.50
	}
	for i := 0; i < 3; i++ {
		decode(t, post(srv2, "172.28.0."+itoa(i+1)+":1", "192.0.2.99"))
	}
	if rr := post(srv2, "172.28.0.9:1", "192.0.2.99"); rr.Code != http.StatusTooManyRequests {
		t.Fatalf("4th from the forwarded address: %d %s", rr.Code, rr.Body.String())
	}
	// IPv6 is limited per /64.
	srv3 := agentSignupServer(t)
	for i := 0; i < 3; i++ {
		decode(t, post(srv3, "[2001:db8:5:6::"+itoa(i+1)+"]:1", ""))
	}
	if rr := post(srv3, "[2001:db8:5:6::ff]:1", ""); rr.Code != http.StatusTooManyRequests {
		t.Fatalf("4th from one /64: %d %s", rr.Code, rr.Body.String())
	}
}

// TestAgentSignup_SecretsStoredHashed: the row holds only the hashes, and no
// stored text of the account carries either plaintext.
func TestAgentSignup_SecretsStoredHashed(t *testing.T) {
	t.Parallel()
	srv := agentSignupServer(t)
	a := signUp(t, srv, "192.0.2.90:1")
	claimToken := a.Claim.URL[strings.LastIndex(a.Claim.URL, "/")+1:]
	u, _ := srv.store.GetUserByUsername(a.User.Username)
	row, err := srv.store.GetAgentSignup(u.ID)
	if err != nil || row == nil {
		t.Fatal(err)
	}
	sum := func(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
	if row.ClaimTokenHash != sum(claimToken) {
		t.Errorf("claim_token_hash is not sha256(token)")
	}
	if row.ClaimCodeHash != sum(store.NormaliseUserCode(a.Claim.Code)) {
		t.Errorf("claim_code_hash is not sha256(normalised code)")
	}
	plainCode := store.NormaliseUserCode(a.Claim.Code)
	for _, table := range []string{"agent_signups", "agent_signup_ledger", "users", "api_tokens", "activities"} {
		rows, err := srv.store.DB().Query(`SELECT * FROM ` + table)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			for i, v := range vals {
				var text string
				switch x := v.(type) {
				case string:
					text = x
				case []byte:
					text = string(x)
				default:
					continue
				}
				if strings.Contains(text, claimToken) || strings.Contains(text, plainCode) || strings.Contains(text, a.Claim.Code) || strings.Contains(text, a.Token) {
					t.Errorf("%s.%s holds a plaintext secret", table, cols[i])
				}
			}
		}
		rows.Close()
	}
}

// TestAgentSignup_UserAgentCapped: the stored user agent is at most 200
// runes and carries no control character.
func TestAgentSignup_UserAgentCapped(t *testing.T) {
	t.Parallel()
	srv := agentSignupServer(t)
	rr := agentSignupReq(srv, "POST", "192.0.2.91:1", map[string]any{"agent_name": "C", "accept_terms": true},
		map[string]string{"User-Agent": "agent/1.0 \x01" + strings.Repeat("é", 300)})
	if rr.Code != http.StatusCreated {
		t.Fatalf("%d %s", rr.Code, rr.Body.String())
	}
	var a agentSignupAnswer
	_ = json.Unmarshal(rr.Body.Bytes(), &a)
	u, _ := srv.store.GetUserByUsername(a.User.Username)
	row, _ := srv.store.GetAgentSignup(u.ID)
	if n := utf8.RuneCountInString(row.UserAgent); n > 200 || n == 0 {
		t.Errorf("stored user agent is %d runes", n)
	}
	for _, r := range row.UserAgent {
		if unicode.IsControl(r) {
			t.Errorf("stored user agent carries control character %U", r)
		}
	}
}

// TestUnclaimed_NoMailQueued: a signup, and a password reset or verification
// request for its address, send nothing.
func TestUnclaimed_NoMailQueued(t *testing.T) {
	t.Parallel()
	srv := agentSignupServer(t)
	sender, sent := countingMailSink(t)
	srv.baseURL = "https://pad.test"
	srv.SetEmailSender(sender)
	a := signUp(t, srv, "192.0.2.92:1")
	u, _ := srv.store.GetUserByUsername(a.User.Username)
	doRequestFromRemoteAddr(srv, "POST", "/api/v1/auth/forgot-password", map[string]string{"email": u.Email}, "192.0.2.93:1")
	doRequestFromRemoteAddr(srv, "POST", "/api/v1/auth/resend-verification", map[string]string{"email": u.Email}, "192.0.2.94:1")
	time.Sleep(300 * time.Millisecond)
	if n := sent.Load(); n != 0 {
		t.Fatalf("%d mails reached the endpoint", n)
	}
}

// TestBootstrap_UnclaimedAccountBlock: the bootstrap tells an unclaimed
// caller its account's state, and tells nobody else anything.
func TestBootstrap_UnclaimedAccountBlock(t *testing.T) {
	t.Parallel()
	srv := agentSignupServer(t)
	a := signUp(t, srv, "192.0.2.95:1")
	rr := veDoBearer(srv, "GET", "/api/v1/workspaces/"+a.Workspace.Slug+"/agent/bootstrap", nil, a.Token)
	var b struct {
		Account *struct {
			Unclaimed bool   `json:"unclaimed"`
			ExpiresAt string `json:"expires_at"`
			Directive string `json:"directive"`
		} `json:"account"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &b); err != nil || rr.Code != http.StatusOK {
		t.Fatalf("%d %s", rr.Code, rr.Body.String())
	}
	if b.Account == nil || !b.Account.Unclaimed || b.Account.ExpiresAt != a.Claim.ExpiresAt || b.Account.Directive == "" {
		t.Fatalf("account block = %+v", b.Account)
	}
	if !strings.Contains(b.Account.Directive, "pad auth claim-link") || !strings.Contains(b.Account.Directive, "pad_meta") {
		t.Errorf("the directive does not name the way to a fresh claim link: %q", b.Account.Directive)
	}
	if !strings.Contains(b.Account.Directive, "purged 30 days later") {
		t.Errorf("the directive does not name the default purge window: %q", b.Account.Directive)
	}

	admin, _ := srv.store.GetUserByEmail("admin@agents.test")
	ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "Human WS", OwnerID: admin.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.store.AddWorkspaceMember(ws.ID, admin.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	tok, err := srv.store.CreateAPIToken(admin.ID, models.APITokenCreate{Name: "h"}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	rr = veDoBearer(srv, "GET", "/api/v1/workspaces/"+ws.Slug+"/agent/bootstrap", nil, tok.Token)
	if rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), `"account"`) {
		t.Fatalf("ordinary bootstrap: %d carries an account block: %s", rr.Code, rr.Body.String())
	}
}

// TestAdminSettings_AgentSignupKeys: the admin can set the agent signup
// keys, and a bad value is refused. The steps run in order against one
// server: switching signup on needs a terms URL, stored or in the same
// request, and the URL cannot be cleared while signup is on.
func TestAdminSettings_AgentSignupKeys(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	adminToken := bootstrapFirstUser(t, srv, "admin@agents.test", "Admin")
	for _, c := range []struct {
		set map[string]string
		ok  bool
	}{
		{map[string]string{"agent_signup_enabled": "true"}, false},
		{map[string]string{"agent_signup_enabled": "false"}, true},
		{map[string]string{"agent_signup_enabled": "yes"}, false},
		{map[string]string{"agent_signup_hourly_cap": "100"}, true},
		{map[string]string{"agent_signup_hourly_cap": "0"}, false},
		{map[string]string{"agent_signup_hourly_cap": "x"}, false},
		{map[string]string{"agent_signup_lifetime_days": "7"}, true},
		{map[string]string{"agent_signup_lifetime_days": "-1"}, false},
		{map[string]string{"agent_signup_lifetime_days": "365"}, true},
		{map[string]string{"agent_signup_lifetime_days": "366"}, false},
		{map[string]string{"agent_signup_lifetime_days": "2147483647"}, false},
		{map[string]string{"agent_signup_terms_url": "javascript:alert(1)"}, false},
		{map[string]string{"agent_signup_terms_url": ""}, true},
		{map[string]string{"agent_signup_enabled": "true", "agent_signup_terms_url": "https://example.com/terms"}, true},
		{map[string]string{"agent_signup_terms_url": ""}, false},
		{map[string]string{"agent_signup_enabled": "true", "agent_signup_terms_url": ""}, false},
		{map[string]string{"agent_signup_terms_url": "https://example.com/terms2"}, true},
		{map[string]string{"agent_signup_enabled": "false", "agent_signup_terms_url": ""}, true},
		{map[string]string{"agent_signup_terms_url": "https://example.com/terms"}, true},
		{map[string]string{"agent_signup_enabled": "true"}, true},
	} {
		rr := doRequestWithCookie(srv, "PATCH", "/api/v1/admin/settings", c.set, adminToken)
		if (rr.Code == http.StatusOK) != c.ok {
			t.Errorf("%v: %d %s, want ok=%v", c.set, rr.Code, rr.Body.String(), c.ok)
		}
		if rr.Code != http.StatusOK && c.set["agent_signup_enabled"] == "true" && !strings.Contains(rr.Body.String(), "agent_signup_terms_url") {
			t.Errorf("%v: the refusal does not name agent_signup_terms_url: %s", c.set, rr.Body.String())
		}
	}
	if v, _ := srv.store.GetPlatformSetting("agent_signup_terms_url"); v != "https://example.com/terms" {
		t.Errorf("terms_url = %q after the steps", v)
	}
}

// TestAgentSignup_DirectivesFollowPurgeRetention: the signup, claim-link and
// bootstrap directives state the purge window this server enforces, not a
// fixed one.
func TestAgentSignup_DirectivesFollowPurgeRetention(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		retention time.Duration
		want      string
	}{
		{10 * 24 * time.Hour, "purged 10 days later"},
		{24 * time.Hour, "purged 1 day later"},
		{36 * time.Hour, "purged 36 hours later"},
		{time.Hour, "purged 1 hour later"},
		{90 * time.Minute, "purged 1 hour later"},
		{time.Minute, "purged less than an hour later"},
	} {
		srv := agentSignupServer(t)
		srv.SetWorkspacePurgeConfig(0, c.retention)
		a := signUp(t, srv, "192.0.2.180:1")
		if !strings.Contains(a.Directive, c.want) {
			t.Errorf("retention %v: signup directive %q, want %q", c.retention, a.Directive, c.want)
		}

		rr := veDoBearer(srv, "GET", "/api/v1/workspaces/"+a.Workspace.Slug+"/agent/bootstrap", nil, a.Token)
		var b struct {
			Account *struct {
				Directive string `json:"directive"`
			} `json:"account"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &b); err != nil || rr.Code != http.StatusOK || b.Account == nil {
			t.Fatalf("bootstrap: %d %s", rr.Code, rr.Body.String())
		}
		if !strings.Contains(b.Account.Directive, c.want) {
			t.Errorf("retention %v: bootstrap directive %q, want %q", c.retention, b.Account.Directive, c.want)
		}

		rr = doRequestWithBearer(srv, "POST", "/api/v1/agent-signup/claim-link", a.Token, nil)
		var l struct {
			Directive string `json:"directive"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &l); err != nil || rr.Code != http.StatusOK {
			t.Fatalf("claim-link: %d %s", rr.Code, rr.Body.String())
		}
		if !strings.Contains(l.Directive, c.want) {
			t.Errorf("retention %v: claim-link directive %q, want %q", c.retention, l.Directive, c.want)
		}
	}
}
