package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"github.com/PerpetualSoftware/pad/internal/events"
	"github.com/PerpetualSoftware/pad/internal/metrics"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

type agentClaimFixture struct {
	s                     *Server
	agent                 unclaimedAgent
	session, secret, code string
	human                 *models.User
}

func newAgentClaimFixture(t *testing.T) agentClaimFixture {
	t.Helper()
	return newAgentClaimFixtureOn(t, testServer(t))
}

func newAgentClaimFixtureOn(t *testing.T, s *Server) agentClaimFixture {
	t.Helper()
	session := bootstrapFirstUser(t, s, "claimer@claim.test", "Claimer")
	human, err := s.store.GetUserByEmail("claimer@claim.test")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.SetUserEmailVerified(human.ID); err != nil {
		t.Fatal(err)
	}
	agent := newUnclaimedAgent(t, s)
	token := strings.Repeat("a", 43)
	code := "BCDFGHJKLMNP"
	if err := s.store.InsertAgentSignup(store.AgentSignup{UserID: agent.user.ID, WorkspaceID: agent.ws.ID, AgentName: "Test Agent", Template: "startup", ClaimTokenHash: hashHex(token), ClaimCodeHash: hashHex(code), CreatedAt: time.Now(), ExpiresAt: time.Now().Add(7 * 24 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	return agentClaimFixture{s, agent, session, token, code, human}
}
func (f agentClaimFixture) call(action string, body any) *httptest.ResponseRecorder {
	return doRequestWithCookie(f.s, "POST", "/api/v1/activate/"+action, body, f.session)
}
func (f agentClaimFixture) intact(t *testing.T) {
	t.Helper()
	var n int
	if err := f.s.store.DB().QueryRow(`SELECT COUNT(*) FROM agent_signups WHERE user_id=?`, f.agent.user.ID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("signup changed: %d %v", n, err)
	}
}
func TestAgentClaim_LookupByTokenAndCode(t *testing.T) {
	f := newAgentClaimFixture(t)
	for _, body := range []any{map[string]string{"claim_token": f.secret}, map[string]string{"code": "bcdf-ghjk-lmnp"}} {
		for i := 0; i < 2; i++ {
			rr := f.call("lookup", body)
			if rr.Code != 200 {
				t.Fatalf("lookup %d %s", rr.Code, rr.Body.String())
			}
			var out map[string]any
			parseJSON(t, rr, &out)
			for _, key := range []string{"kind", "agent_name", "workspace_name", "item_count", "created_at", "expires_at", "paused_playbooks", "paused_conventions", "collections_reset"} {
				if _, ok := out[key]; !ok {
					t.Errorf("missing %s", key)
				}
			}
			if out["kind"] != "agent_claim" {
				t.Fatal(out)
			}
		}
	}
	f.intact(t)
	ws, err := f.s.store.GetWorkspaceByID(f.agent.ws.ID)
	if err != nil || ws.OwnerID != f.agent.user.ID {
		t.Fatal("lookup moved owner")
	}
	tok, err := f.s.store.ValidateToken(f.agent.token)
	if err != nil || tok == nil || tok.UserID != f.agent.user.ID {
		t.Fatal("lookup changed token")
	}
}
func TestAgentClaim_ClaimByLinkKeep_TokenWritesAsClaimer(t *testing.T) {
	f := newAgentClaimFixture(t)
	rr := f.call("claim", map[string]any{"claim_token": f.secret})
	if rr.Code != 200 {
		t.Fatalf("claim %d %s", rr.Code, rr.Body.String())
	}
	var out map[string]any
	parseJSON(t, rr, &out)
	if out["workspace_path"] != "/"+f.human.Username+"/"+f.agent.ws.Slug || out["kept_agent_access"] != true {
		t.Fatal(out)
	}
	rr = doRequestWithBearer(f.s, "POST", f.agent.itemsPath("tasks"), f.agent.token, map[string]any{"title": "After claim"})
	if rr.Code != 201 {
		t.Fatalf("write %d %s", rr.Code, rr.Body.String())
	}
	var item models.Item
	parseJSON(t, rr, &item)
	var by string
	if err := f.s.store.DB().QueryRow(`SELECT created_by_user_id FROM items WHERE id=?`, item.ID).Scan(&by); err != nil || by != f.human.ID {
		t.Fatalf("creator=%s: %v", by, err)
	}
	rr = doRequestWithBearer(f.s, "GET", "/api/v1/auth/me", f.agent.token, nil)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), f.human.ID) {
		t.Fatalf("me %d %s", rr.Code, rr.Body.String())
	}
	ws, err := f.s.store.CreateWorkspace(models.WorkspaceCreate{Name: "Other", OwnerID: f.human.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.store.AddWorkspaceMember(ws.ID, f.human.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	rr = doRequestWithBearer(f.s, "GET", "/api/v1/workspaces/"+ws.Slug, f.agent.token, nil)
	if rr.Code != 403 || errorCode(t, rr) != "permission_denied" || !strings.Contains(rr.Body.String(), `"reason":"token_workspace_pinned"`) {
		t.Fatalf("pin %d %s", rr.Code, rr.Body.String())
	}
}
func TestAgentClaim_ClaimByCodeNoKeep_TokenDies(t *testing.T) {
	f := newAgentClaimFixture(t)
	rr := f.call("claim", map[string]any{"code": f.code, "keep_agent_access": false})
	if rr.Code != 200 {
		t.Fatalf("claim %d %s", rr.Code, rr.Body.String())
	}
	rr = doRequestWithBearer(f.s, "GET", "/api/v1/auth/me", f.agent.token, nil)
	if rr.Code != 401 {
		t.Fatalf("token %d", rr.Code)
	}
}
func TestAgentClaim_PATClaimer401(t *testing.T) {
	f := newAgentClaimFixture(t)
	tok, err := f.s.store.CreateAPIToken(f.human.ID, models.APITokenCreate{Name: "Claimer"}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	agentClaimBearerRefused(t, f, tok.Token)
}
func TestAgentClaim_OAuthBearer401(t *testing.T) {
	agentClaimBearerRefused(t, newAgentClaimFixture(t), "pad_oauth_fake")
}
func TestAgentClaim_CLISession401(t *testing.T) {
	f := newAgentClaimFixture(t)
	tok, err := f.s.store.CreateSession(f.human.ID, "cli", "192.0.2.1", "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	agentClaimBearerRefused(t, f, tok)
}
func agentClaimBearerRefused(t *testing.T, f agentClaimFixture, token string) {
	t.Helper()
	for _, action := range []string{"lookup", "claim"} {
		for _, body := range []any{map[string]string{"claim_token": f.secret}, map[string]string{"code": f.code}} {
			rr := doRequestWithBearer(f.s, "POST", "/api/v1/activate/"+action, token, body)
			if rr.Code != 401 || errorCode(t, rr) != "session_required" {
				t.Fatalf("%s %d %s", action, rr.Code, rr.Body.String())
			}
		}
	}
	f.intact(t)
}
func TestAgentClaim_Uniform404(t *testing.T) {
	f := newAgentClaimFixture(t)
	want := f.call("lookup", map[string]string{"code": "ZZZZZZZZ"}).Body.String()
	for _, action := range []string{"lookup", "claim"} {
		for _, body := range []any{
			map[string]string{"claim_token": strings.Repeat("b", 43)}, map[string]string{"code": "ZZZZZZZZZZZZ"},
			map[string]string{"claim_token": strings.Repeat("a", 42)}, map[string]string{"claim_token": strings.Repeat("a", 44)},
			map[string]string{"claim_token": strings.Repeat("a", 40) + "+/="}, map[string]string{"code": "BCDFGHJKLMN"}, map[string]string{"code": "BCDFGHJKLMNPQ"},
			map[string]string{"claim_token": f.secret, "code": f.code}, map[string]string{},
		} {
			f.s.rateLimiters.Stop()
			f.s.rateLimiters = NewRateLimiters()
			rr := f.call(action, body)
			if rr.Code != 404 || rr.Body.String() != want {
				t.Fatalf("%s: %d %s", action, rr.Code, rr.Body.String())
			}
		}
	}
	for _, action := range []string{"approve", "deny"} {
		rr := f.call(action, map[string]string{"code": f.code})
		if rr.Code != 404 || rr.Body.String() != want {
			t.Fatalf("%s %d %s", action, rr.Code, rr.Body.String())
		}
	}
	f.intact(t)
}
func TestAgentClaim_UnverifiedClaimer403(t *testing.T) {
	for _, cloud := range []bool{false, true} {
		t.Run(map[bool]string{true: "cloud", false: "selfhost"}[cloud], func(t *testing.T) {
			f := newAgentClaimFixture(t)
			f.s.cloudMode = cloud
			if _, err := f.s.store.DB().Exec(`UPDATE users SET email_verified_at=NULL WHERE id=?`, f.human.ID); err != nil {
				t.Fatal(err)
			}
			for _, action := range []string{"lookup", "claim"} {
				rr := f.call(action, map[string]string{"claim_token": f.secret})
				if rr.Code != 403 || errorCode(t, rr) != "email_not_verified" {
					t.Fatalf("%s %d %s", action, rr.Code, rr.Body.String())
				}
			}
			f.intact(t)
		})
	}
}
func TestAgentClaim_SharesActivateLimiter(t *testing.T) {
	f := newAgentClaimFixture(t)
	for i := 0; i < 11; i++ {
		action := "lookup"
		if i%2 == 1 {
			action = "claim"
		}
		rr := f.call(action, map[string]string{"code": "ZZZZZZZZZZZZ"})
		want := 404
		if i == 10 {
			want = 429
		}
		if rr.Code != want {
			t.Fatalf("call %d: %d %s", i, rr.Code, rr.Body.String())
		}
	}
}
func TestAgentClaim_ClaimLinkRotation(t *testing.T) {
	f := newAgentClaimFixture(t)
	rr := doRequestWithBearer(f.s, "POST", "/api/v1/agent-signup/claim-link", f.agent.token, nil)
	if rr.Code != 200 {
		t.Fatalf("rotate %d %s", rr.Code, rr.Body.String())
	}
	var out struct {
		Claim     struct{ URL, Code string }
		Directive string
	}
	parseJSON(t, rr, &out)
	if !strings.Contains(out.Directive, out.Claim.URL) || !strings.Contains(out.Directive, "purged 30 days later") {
		t.Errorf("directive %q", out.Directive)
	}
	parts := strings.Split(out.Claim.URL, "/")
	token := parts[len(parts)-1]
	for _, body := range []any{map[string]string{"claim_token": f.secret}, map[string]string{"code": f.code}} {
		rr = f.call("lookup", body)
		if rr.Code != 404 {
			t.Fatalf("old lookup %d", rr.Code)
		}
	}
	for _, body := range []any{map[string]string{"claim_token": token}, map[string]string{"code": out.Claim.Code}} {
		rr = f.call("lookup", body)
		if rr.Code != 200 {
			t.Fatalf("new lookup %d %s", rr.Code, rr.Body.String())
		}
	}
	rr = f.call("claim", map[string]string{"claim_token": token})
	if rr.Code != 200 {
		t.Fatalf("claim %d %s", rr.Code, rr.Body.String())
	}
	rr = doRequestWithBearer(f.s, "POST", "/api/v1/agent-signup/claim-link", f.agent.token, nil)
	if rr.Code != 404 {
		t.Fatalf("claimed rotate %d %s", rr.Code, rr.Body.String())
	}
}
func TestAgentClaim_ClaimLinkRateLimit(t *testing.T) {
	f := newAgentClaimFixture(t)
	for i := 0; i < 6; i++ {
		rr := doRequestWithBearer(f.s, "POST", "/api/v1/agent-signup/claim-link", f.agent.token, nil)
		want := 200
		if i == 5 {
			want = 429
		}
		if rr.Code != want {
			t.Fatalf("rotate %d: %d %s", i, rr.Code, rr.Body.String())
		}
	}
}
func TestAgentClaim_ClaimLinkRefusesClaimedUser(t *testing.T) {
	f := newAgentClaimFixture(t)
	tok, err := f.s.store.CreateAPIToken(f.human.ID, models.APITokenCreate{Name: "Human"}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	rr := doRequestWithBearer(f.s, "POST", "/api/v1/agent-signup/claim-link", tok.Token, nil)
	if rr.Code != 404 {
		t.Fatalf("rotate %d %s", rr.Code, rr.Body.String())
	}
}
func TestAgentClaim_SignupOffStillClaimable(t *testing.T) {
	f := newAgentClaimFixture(t)
	if err := f.s.store.SetPlatformSetting("agent_signup_enabled", "false"); err != nil {
		t.Fatal(err)
	}
	rr := f.call("lookup", map[string]string{"claim_token": f.secret})
	if rr.Code != 200 {
		t.Fatalf("lookup %d %s", rr.Code, rr.Body.String())
	}
	rr = f.call("claim", map[string]string{"claim_token": f.secret})
	if rr.Code != 200 {
		t.Fatalf("claim %d %s", rr.Code, rr.Body.String())
	}
}

func TestAgentClaim_CrossOriginRefused(t *testing.T) {
	f := newAgentClaimFixture(t)
	for _, foreign := range []bool{false, true} {
		req := httptest.NewRequest("POST", "/api/v1/activate/claim", strings.NewReader(fmt.Sprintf(`{"claim_token":%q}`, f.secret)))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: "pad_session", Value: f.session})
		if foreign {
			csrf := strings.Repeat("a", 64)
			req.AddCookie(&http.Cookie{Name: "pad_csrf", Value: csrf})
			req.Header.Set("X-CSRF-Token", csrf)
			req.Header.Set("Origin", "https://evil.test")
		}
		rr := httptest.NewRecorder()
		f.s.ServeHTTP(rr, req)
		if rr.Code != 403 || (foreign && errorCode(t, rr) != "csrf_error") {
			t.Fatalf("CSRF %d %s", rr.Code, rr.Body.String())
		}
		f.intact(t)
	}
}
func TestStreamCredentialLiveness_TokenMovedUser(t *testing.T) {
	f := newAgentClaimFixture(t)
	tok, err := f.s.store.ValidateToken(f.agent.token)
	if err != nil || tok == nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/api/v1/events", nil)
	req.Header.Set("Authorization", "Bearer "+f.agent.token)
	ctx := WithCurrentUser(req.Context(), f.agent.user)
	ctx = context.WithValue(ctx, ctxAuthKind, authKindAPIToken)
	ctx = context.WithValue(ctx, ctxTokenScopes, tok.Scopes)
	req = req.WithContext(ctx)
	if got := f.s.credentialLiveness(req); got != credentialValid {
		t.Fatalf("before move: %v", got)
	}
	if _, err := f.s.store.DB().Exec(`UPDATE api_tokens SET user_id=? WHERE id=?`, f.human.ID, tok.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.s.credentialLiveness(req); got != credentialInvalid {
		t.Fatalf("moved token: %v", got)
	}
}
func TestAgentClaim_ClaimerAtWorkspaceLimit403(t *testing.T) {
	f := newAgentClaimFixture(t)
	f.s.cloudMode = true
	if _, err := f.s.store.DB().Exec(`UPDATE users SET plan='free',role='member' WHERE id=?`, f.human.ID); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if _, err := f.s.store.CreateWorkspace(models.WorkspaceCreate{Name: fmt.Sprintf("Own %d", i), OwnerID: f.human.ID}); err != nil {
			t.Fatal(err)
		}
	}
	rr := f.call("lookup", map[string]string{"claim_token": f.secret})
	if rr.Code != 200 {
		t.Fatalf("lookup %d %s", rr.Code, rr.Body.String())
	}
	rr = f.call("claim", map[string]string{"claim_token": f.secret})
	if rr.Code != 403 || errorCode(t, rr) != "plan_limit_exceeded" {
		t.Fatalf("claim %d %s", rr.Code, rr.Body.String())
	}
	f.intact(t)
}
func TestAgentClaim_PausedCountsInLookupAndResult(t *testing.T) {
	f := newAgentClaimFixture(t)
	rr := f.call("lookup", map[string]string{"claim_token": f.secret})
	if rr.Code != 200 {
		t.Fatalf("lookup %d %s", rr.Code, rr.Body.String())
	}
	var before map[string]any
	parseJSON(t, rr, &before)
	rr = f.call("claim", map[string]string{"claim_token": f.secret})
	if rr.Code != 200 {
		t.Fatalf("claim %d %s", rr.Code, rr.Body.String())
	}
	var after map[string]any
	parseJSON(t, rr, &after)
	for _, key := range []string{"paused_conventions", "paused_playbooks", "collections_reset"} {
		if before[key] == nil || before[key] != after[key] {
			t.Errorf("%s: %v -> %v", key, before[key], after[key])
		}
	}
}

func TestAgentClaim_AuditAndMetric(t *testing.T) {
	f := newAgentClaimFixture(t)
	f.s.metrics = metrics.New()
	rr := f.call("claim", map[string]string{"claim_token": f.secret})
	if rr.Code != 200 {
		t.Fatalf("claim %d %s", rr.Code, rr.Body.String())
	}
	var count int
	var meta string
	if err := f.s.store.DB().QueryRow(`SELECT COUNT(*),MAX(metadata) FROM activities WHERE action='agent_signup_claimed' AND user_id=?`, f.human.ID).Scan(&count, &meta); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("audit count %d", count)
	}
	var data map[string]any
	if err := json.Unmarshal([]byte(meta), &data); err != nil {
		t.Fatal(err)
	}
	if data["workspace"] != f.agent.ws.Slug || data["via"] != "link" || data["kept_agent_access"] != "true" {
		t.Fatalf("audit %s", meta)
	}
	found := false
	families, err := f.s.metrics.Registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		if family.GetName() != "pad_agent_claims_total" {
			continue
		}
		for _, m := range family.Metric {
			labels := map[string]string{}
			for _, l := range m.Label {
				labels[l.GetName()] = l.GetValue()
			}
			if labels["via"] == "link" && labels["kept"] == "true" && m.Counter.GetValue() == 1 {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("claim metric missing")
	}
}
func TestAgentClaim_PausedItemsPublishAfterCommit(t *testing.T) {
	f := newAgentClaimFixture(t)
	f.s.events = events.New()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, _, _ := f.s.events.Subscribe(ctx, f.agent.ws.ID)
	p, err := f.s.store.LookupAgentClaim(hashHex(f.secret), false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	want := p.PausedConventions + p.PausedPlaybooks
	if want == 0 {
		t.Fatal("fixture has no active instructions")
	}
	rr := f.call("claim", map[string]string{"claim_token": f.secret})
	if rr.Code != 200 {
		t.Fatalf("claim %d %s", rr.Code, rr.Body.String())
	}
	seen := map[string]bool{}
	for len(seen) < want {
		select {
		case ev := <-ch:
			if ev.Type != events.ItemUpdated {
				continue
			}
			if seen[ev.ItemID] {
				t.Fatal("duplicate pause event")
			}
			seen[ev.ItemID] = true
			var fields string
			if err := f.s.store.DB().QueryRow(`SELECT fields FROM items WHERE id=?`, ev.ItemID).Scan(&fields); err != nil || !strings.Contains(fields, `"status":"draft"`) {
				t.Fatalf("event before committed pause: %s %v", fields, err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("received %d item events, want %d", len(seen), want)
		}
	}
}
func TestAgentClaim_ReenabledInstructionsReturnInBootstrap(t *testing.T) {
	f := newAgentClaimFixture(t)
	rr := f.call("claim", map[string]string{"claim_token": f.secret})
	if rr.Code != 200 {
		t.Fatalf("claim %d %s", rr.Code, rr.Body.String())
	}
	for _, slug := range []string{"conventions", "playbooks"} {
		var id string
		if err := f.s.store.DB().QueryRow(`SELECT i.id FROM items i JOIN collections c ON c.id=i.collection_id WHERE c.workspace_id=? AND c.slug=? AND i.deleted_at IS NULL LIMIT 1`, f.agent.ws.ID, slug).Scan(&id); err != nil {
			t.Fatal(err)
		}
		fields := `{"status":"active","trigger":"always"}`
		if _, err := f.s.store.UpdateItem(id, models.ItemUpdate{Fields: &fields}); err != nil {
			t.Fatal(err)
		}
	}
	boot, err := f.s.BuildAgentBootstrap(f.agent.ws.ID, f.human, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(boot.Conventions) != 1 {
		t.Fatalf("conventions=%d", len(boot.Conventions))
	}
	found := false
	for _, p := range boot.Playbooks {
		if p.Status == "active" {
			found = true
		}
	}
	if !found {
		t.Fatal("re-enabled playbook missing")
	}
}

func TestAgentClaim_StreamsEndOnClaim(t *testing.T) {
	oldDelay := revalFirstDelay
	revalFirstDelay = func(time.Duration) time.Duration { return time.Hour }
	defer func() { revalFirstDelay = oldDelay }()
	for _, mcp := range []bool{false, true} {
		t.Run(map[bool]string{false: "events", true: "mcp"}[mcp], func(t *testing.T) {
			var srv *Server
			if mcp {
				srv, _ = mcpAndOAuthEnabledTestServer(t)
				srv.SetMCPTransport(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "text/event-stream")
					w.WriteHeader(200)
					w.(http.Flusher).Flush()
					<-r.Context().Done()
				}), testCanonicalAudience, testAuthServerURL, nil)
			} else {
				srv = testServerWithEvents(t)
			}
			f := newAgentClaimFixtureOn(t, srv)
			ts := httptest.NewServer(srv)
			defer ts.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			path := "/api/v1/events?workspace=" + f.agent.ws.Slug
			if mcp {
				path = "/mcp"
			}
			req, err := http.NewRequestWithContext(ctx, "GET", ts.URL+path, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+f.agent.token)
			resp, err := isolatedTestClient().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != 200 {
				t.Fatalf("stream did not open: %d", resp.StatusCode)
			}
			if !mcp {
				deadline := time.Now().Add(2 * time.Second)
				for {
					k := srv.accessKicks()
					k.mu.Lock()
					n := len(k.byUser[f.agent.user.ID])
					k.mu.Unlock()
					if n > 0 {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("events stream did not register")
					}
					time.Sleep(time.Millisecond)
				}
			}
			rr := f.call("claim", map[string]string{"claim_token": f.secret})
			if rr.Code != 200 {
				t.Fatalf("claim %d %s", rr.Code, rr.Body.String())
			}
			if !streamClosedWithin(t, bufio.NewScanner(resp.Body), 2*time.Second) {
				t.Fatal("stream survived claim kick")
			}
		})
	}
}
