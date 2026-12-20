package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/metrics"
	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

func analyticsCounterValue(t *testing.T, m *metrics.Metrics, family string, labels map[string]string) float64 {
	t.Helper()
	fams, err := m.Registry.Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}
	for _, fam := range fams {
		if fam.GetName() != family {
			continue
		}
		for _, mm := range fam.GetMetric() {
			matched := true
			for k, want := range labels {
				found := false
				for _, lp := range mm.GetLabel() {
					if lp.GetName() == k && lp.GetValue() == want {
						found = true
						break
					}
				}
				if !found {
					matched = false
					break
				}
			}
			if matched {
				return mm.GetCounter().GetValue()
			}
		}
	}
	t.Fatalf("metric %s with labels %v not found", family, labels)
	return 0
}

func TestAdminAnalyticsNonAdminForbidden(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	bootstrapFirstUser(t, srv, "admin@analytics.test", "Admin")

	member, err := srv.store.CreateUser(models.UserCreate{
		Email:    "member@analytics.test",
		Name:     "Member",
		Password: "password123456",
		Role:     "member",
	})
	if err != nil {
		t.Fatalf("create member: %v", err)
	}
	memberSess, err := srv.store.CreateSession(member.ID, "web-test", "127.0.0.1", "", webSessionTTL)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	rr := doRequestWithCookieFrom(srv, http.MethodGet, "/api/v1/admin/analytics", nil, memberSess, "127.0.0.1:5555")
	if rr.Code != http.StatusForbidden {
		t.Fatalf("non-admin GET /admin/analytics: status=%d body=%s, want 403", rr.Code, rr.Body.String())
	}
}

func TestAdminAnalyticsAPITokenRefused(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	bootstrapFirstUser(t, srv, "admin-tok@analytics.test", "Admin")

	admin, err := srv.store.GetUserByEmail("admin-tok@analytics.test")
	if err != nil || admin == nil {
		t.Fatalf("get admin: %v", err)
	}
	ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "Admin WS", OwnerID: admin.ID})
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	tok, err := srv.store.CreateAPIToken(admin.ID, models.APITokenCreate{
		Name:        "admin-pat",
		WorkspaceID: ws.ID,
	}, 0, 0)
	if err != nil {
		t.Fatalf("create token: %v", err)
	}

	rr := doRequestWithBearer(srv, http.MethodGet, "/api/v1/admin/analytics", tok.Token, nil)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("admin PAT GET /admin/analytics: status=%d body=%s, want 403", rr.Code, rr.Body.String())
	}
}

func TestAdminAnalyticsBadDays(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	adminSess := bootstrapFirstUser(t, srv, "admin-days@analytics.test", "Admin")

	for _, raw := range []string{"5", "abc"} {
		t.Run("days="+raw, func(t *testing.T) {
			rr := doRequestWithCookieFrom(srv, http.MethodGet, "/api/v1/admin/analytics?days="+raw, nil, adminSess, "127.0.0.1:5555")
			if rr.Code != http.StatusBadRequest {
				t.Fatalf("days=%s: status=%d body=%s, want 400", raw, rr.Code, rr.Body.String())
			}
			var errResp struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			parseJSON(t, rr, &errResp)
			if errResp.Error.Code != "validation_error" {
				t.Errorf("days=%s: error code=%q, want validation_error", raw, errResp.Error.Code)
			}
		})
	}

	for _, path := range []string{"/api/v1/admin/analytics", "/api/v1/admin/analytics?days=7", "/api/v1/admin/analytics?days=30", "/api/v1/admin/analytics?days=90"} {
		rr := doRequestWithCookieFrom(srv, http.MethodGet, path, nil, adminSess, "127.0.0.1:5555")
		if rr.Code != http.StatusOK {
			t.Fatalf("%s: status=%d body=%s, want 200", path, rr.Code, rr.Body.String())
		}
	}
}

func TestAdminAnalyticsNoContent(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	adminSess := bootstrapFirstUser(t, srv, "admin-nc@analytics.test", "Admin")
	admin, err := srv.store.GetUserByEmail("admin-nc@analytics.test")
	if err != nil || admin == nil {
		t.Fatalf("get admin: %v", err)
	}

	const secretWSName = "Confidential Workspace Title ZQ9X"
	const secretItemTitle = "Secret Item Content Title K7M4"
	const expectedSlug = "public-analytics-slug"

	ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{
		Name:    secretWSName,
		Slug:    expectedSlug,
		OwnerID: admin.ID,
	})
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	coll, err := srv.store.CreateCollection(ws.ID, models.CollectionCreate{
		Name:   "Tasks",
		Slug:   "tasks",
		Prefix: "TSK",
		Schema: `{"fields":[]}`,
	})
	if err != nil {
		t.Fatalf("create collection: %v", err)
	}
	item, err := srv.store.CreateItem(ws.ID, coll.ID, models.ItemCreate{
		Title:   secretItemTitle,
		Content: "Private body text",
	})
	if err != nil {
		t.Fatalf("create item: %v", err)
	}
	if _, err := srv.store.CreateActivity(models.Activity{
		WorkspaceID: ws.ID,
		DocumentID:  item.ID,
		Action:      "created",
		Actor:       "user",
		Source:      "web",
		UserID:      admin.ID,
	}); err != nil {
		t.Fatalf("create activity: %v", err)
	}

	rr := doRequestWithCookieFrom(srv, http.MethodGet, "/api/v1/admin/analytics", nil, adminSess, "127.0.0.1:5555")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /admin/analytics: status=%d body=%s, want 200", rr.Code, rr.Body.String())
	}
	body := rr.Body.String()
	if strings.Contains(body, secretItemTitle) {
		t.Errorf("response body leaked item title %q", secretItemTitle)
	}
	if strings.Contains(body, secretWSName) {
		t.Errorf("response body leaked workspace name %q", secretWSName)
	}
	if !strings.Contains(body, expectedSlug) {
		t.Errorf("response body missing expected workspace slug %q: %s", expectedSlug, body)
	}
}

func TestAgentSignupRefusalCountedByReason(t *testing.T) {
	t.Parallel()

	readRefusalRow := func(t *testing.T, srv *Server, reason string) int {
		t.Helper()
		var n int
		err := srv.store.DB().QueryRow(
			`SELECT COALESCE(SUM(count), 0) FROM admin_daily_counts WHERE metric = ? AND reason = ?`,
			store.AdminMetricAgentRefused, reason,
		).Scan(&n)
		if err != nil {
			t.Fatalf("query admin_daily_counts(%s): %v", reason, err)
		}
		return n
	}

	t.Run("disabled", func(t *testing.T) {
		t.Parallel()
		srv := testServer(t)
		m := metrics.New()
		srv.SetMetrics(m)
		before := analyticsCounterValue(t, m, "pad_agent_signup_refusals_total", map[string]string{"reason": store.AgentRefusalDisabled})

		rr := agentSignupReq(srv, http.MethodPost, "198.51.100.10:1234", map[string]any{"agent_name": "Helper", "accept_terms": true}, nil)
		if rr.Code != http.StatusNotFound {
			t.Fatalf("disabled signup: status=%d, want 404", rr.Code)
		}
		after := analyticsCounterValue(t, m, "pad_agent_signup_refusals_total", map[string]string{"reason": store.AgentRefusalDisabled})
		if after-before != 1 {
			t.Errorf("counter delta = %v, want 1", after-before)
		}
		srv.flushAnalytics()
		if got := readRefusalRow(t, srv, store.AgentRefusalDisabled); got != 1 {
			t.Errorf("admin_daily_counts disabled = %d, want 1", got)
		}
	})

	t.Run("terms_not_accepted", func(t *testing.T) {
		t.Parallel()
		srv := agentSignupServer(t)
		m := metrics.New()
		srv.SetMetrics(m)
		before := analyticsCounterValue(t, m, "pad_agent_signup_refusals_total", map[string]string{"reason": store.AgentRefusalTermsNotAccepted})

		rr := agentSignupReq(srv, http.MethodPost, "198.51.100.11:1234", map[string]any{"agent_name": "Helper", "accept_terms": false}, nil)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("terms_not_accepted: status=%d body=%s, want 400", rr.Code, rr.Body.String())
		}
		after := analyticsCounterValue(t, m, "pad_agent_signup_refusals_total", map[string]string{"reason": store.AgentRefusalTermsNotAccepted})
		if after-before != 1 {
			t.Errorf("counter delta = %v, want 1", after-before)
		}
		srv.flushAnalytics()
		if got := readRefusalRow(t, srv, store.AgentRefusalTermsNotAccepted); got != 1 {
			t.Errorf("admin_daily_counts terms_not_accepted = %d, want 1", got)
		}
	})

	t.Run("rate_limited", func(t *testing.T) {
		t.Parallel()
		srv := agentSignupServer(t)
		m := metrics.New()
		srv.SetMetrics(m)
		if srv.rateLimiters == nil {
			srv.rateLimiters = NewRateLimiters()
		}
		// Exhaust the per-IP bucket (3/hour, burst 3).
		addr := "198.51.100.12:1234"
		for range 3 {
			_ = agentSignupReq(srv, http.MethodPost, addr, map[string]any{"agent_name": ""}, nil)
		}
		before := analyticsCounterValue(t, m, "pad_agent_signup_refusals_total", map[string]string{"reason": store.AgentRefusalRateLimited})

		rr := agentSignupReq(srv, http.MethodPost, addr, map[string]any{"agent_name": "Helper", "accept_terms": true}, nil)
		if rr.Code != http.StatusTooManyRequests {
			t.Fatalf("rate_limited: status=%d body=%s, want 429", rr.Code, rr.Body.String())
		}
		after := analyticsCounterValue(t, m, "pad_agent_signup_refusals_total", map[string]string{"reason": store.AgentRefusalRateLimited})
		if after-before != 1 {
			t.Errorf("counter delta = %v, want 1", after-before)
		}
		srv.flushAnalytics()
		if got := readRefusalRow(t, srv, store.AgentRefusalRateLimited); got != 1 {
			t.Errorf("admin_daily_counts rate_limited = %d, want 1", got)
		}
	})

	t.Run("network_cap", func(t *testing.T) {
		t.Parallel()
		srv := agentSignupServer(t)
		m := metrics.New()
		srv.SetMetrics(m)
		nowStr := time.Now().UTC().Format(time.RFC3339)
		for range agentSignupNetDailyCap {
			if _, err := srv.store.DB().Exec(`INSERT INTO agent_signup_ledger (signup_net, created_at) VALUES (?, ?)`, "198.51.100.0/24", nowStr); err != nil {
				t.Fatalf("seed ledger: %v", err)
			}
		}
		before := analyticsCounterValue(t, m, "pad_agent_signup_refusals_total", map[string]string{"reason": store.AgentRefusalNetworkCap})

		rr := agentSignupReq(srv, http.MethodPost, "198.51.100.50:1234", map[string]any{"agent_name": "Helper", "accept_terms": true}, nil)
		if rr.Code != http.StatusTooManyRequests {
			t.Fatalf("network_cap: status=%d body=%s, want 429", rr.Code, rr.Body.String())
		}
		after := analyticsCounterValue(t, m, "pad_agent_signup_refusals_total", map[string]string{"reason": store.AgentRefusalNetworkCap})
		if after-before != 1 {
			t.Errorf("counter delta = %v, want 1", after-before)
		}
		srv.flushAnalytics()
		if got := readRefusalRow(t, srv, store.AgentRefusalNetworkCap); got != 1 {
			t.Errorf("admin_daily_counts network_cap = %d, want 1", got)
		}
	})

	t.Run("hourly_cap", func(t *testing.T) {
		t.Parallel()
		srv := agentSignupServer(t)
		m := metrics.New()
		srv.SetMetrics(m)
		if err := srv.store.SetPlatformSetting(settingAgentSignupHourlyCap, "1"); err != nil {
			t.Fatalf("set hourly cap: %v", err)
		}
		nowStr := time.Now().UTC().Format(time.RFC3339)
		if _, err := srv.store.DB().Exec(`INSERT INTO agent_signup_ledger (signup_net, created_at) VALUES (?, ?)`, "203.0.113.0/24", nowStr); err != nil {
			t.Fatalf("seed ledger: %v", err)
		}
		before := analyticsCounterValue(t, m, "pad_agent_signup_refusals_total", map[string]string{"reason": store.AgentRefusalHourlyCap})

		rr := agentSignupReq(srv, http.MethodPost, "198.51.100.60:1234", map[string]any{"agent_name": "Helper", "accept_terms": true}, nil)
		if rr.Code != http.StatusServiceUnavailable {
			t.Fatalf("hourly_cap: status=%d body=%s, want 503", rr.Code, rr.Body.String())
		}
		after := analyticsCounterValue(t, m, "pad_agent_signup_refusals_total", map[string]string{"reason": store.AgentRefusalHourlyCap})
		if after-before != 1 {
			t.Errorf("counter delta = %v, want 1", after-before)
		}
		srv.flushAnalytics()
		if got := readRefusalRow(t, srv, store.AgentRefusalHourlyCap); got != 1 {
			t.Errorf("admin_daily_counts hourly_cap = %d, want 1", got)
		}
	})
}

func TestAgentSignupExpiryCounted(t *testing.T) {
	t.Parallel()
	f := newAgentClaimFixture(t)
	m := metrics.New()
	f.s.SetMetrics(m)

	old := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	for _, q := range []string{
		`UPDATE users SET unclaimed_until = ? WHERE id = ?`,
		`UPDATE agent_signups SET expires_at = ? WHERE user_id = ?`,
	} {
		if _, err := f.s.store.DB().Exec(q, old, f.agent.user.ID); err != nil {
			t.Fatal(err)
		}
	}

	before := analyticsCounterValue(t, m, "pad_agent_signup_expiries_total", nil)
	f.s.runAppPendingSweep()
	after := analyticsCounterValue(t, m, "pad_agent_signup_expiries_total", nil)
	if after-before != 1 {
		t.Errorf("pad_agent_signup_expiries_total delta = %v, want 1", after-before)
	}

	var count int
	if err := f.s.store.DB().QueryRow(
		`SELECT COALESCE(SUM(count), 0) FROM admin_daily_counts WHERE metric = ? AND reason = ''`,
		store.AdminMetricAgentExpired,
	).Scan(&count); err != nil {
		t.Fatalf("query admin_daily_counts expired: %v", err)
	}
	if count != 1 {
		t.Errorf("admin_daily_counts agent_expired = %d, want 1", count)
	}
}

func TestAgentSignupRefusalNoDBWriteBeforeFlush(t *testing.T) {
	t.Parallel()
	srv := testServer(t)

	for range 10 {
		rr := agentSignupReq(srv, http.MethodPost, "198.51.100.99:1234", map[string]any{"agent_name": "Helper", "accept_terms": true}, nil)
		if rr.Code != http.StatusNotFound {
			t.Fatalf("disabled signup: status=%d, want 404", rr.Code)
		}
	}

	var beforeFlush int
	if err := srv.store.DB().QueryRow(
		`SELECT COALESCE(SUM(count), 0) FROM admin_daily_counts WHERE metric = ?`,
		store.AdminMetricAgentRefused,
	).Scan(&beforeFlush); err != nil {
		t.Fatalf("query before flush: %v", err)
	}
	if beforeFlush != 0 {
		t.Fatalf("admin_daily_counts changed before flush: got %d, want 0", beforeFlush)
	}

	srv.flushAnalytics()

	var afterFlush int
	if err := srv.store.DB().QueryRow(
		`SELECT COALESCE(SUM(count), 0) FROM admin_daily_counts WHERE metric = ? AND reason = ?`,
		store.AdminMetricAgentRefused, store.AgentRefusalDisabled,
	).Scan(&afterFlush); err != nil {
		t.Fatalf("query after flush: %v", err)
	}
	if afterFlush != 10 {
		t.Errorf("admin_daily_counts after flush = %d, want 10", afterFlush)
	}

	// Verify the HTTP endpoint flushes and surfaces the refusals in JSON.
	adminSess := bootstrapFirstUser(t, srv, "admin-flush@analytics.test", "Admin")
	rr := doRequestWithCookieFrom(srv, http.MethodGet, "/api/v1/admin/analytics?days=7", nil, adminSess, "127.0.0.1:5555")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /admin/analytics: status=%d body=%s", rr.Code, rr.Body.String())
	}
	var resp models.AdminAnalytics
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal analytics: %v", err)
	}
	if resp.Signups.Refusals.Totals[store.AgentRefusalDisabled] != 10 {
		t.Errorf("analytics refusals.totals[disabled] = %d, want 10", resp.Signups.Refusals.Totals[store.AgentRefusalDisabled])
	}
}

func TestAdminAnalyticsLifecycleAndShutdownFlush(t *testing.T) {
	t.Parallel()
	srv := agentSignupServer(t)

	ans := signUp(t, srv, "198.51.100.77:1234")
	if ans.Claim.Code == "" {
		t.Fatal("expected claim code")
	}

	// Claim the agent workspace as a verified human user.
	admin, err := srv.store.GetUserByEmail("admin@agents.test")
	if err != nil || admin == nil {
		t.Fatalf("get admin: %v", err)
	}
	if err := srv.store.SetUserEmailVerified(admin.ID); err != nil {
		t.Fatalf("verify admin email: %v", err)
	}
	adminSess, err := srv.store.CreateSession(admin.ID, "web-test", "127.0.0.1", "", webSessionTTL)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	claimRR := doRequestWithCookieFrom(srv, http.MethodPost, "/api/v1/activate/claim", map[string]any{
		"code": ans.Claim.Code,
	}, adminSess, "127.0.0.1:5555")
	if claimRR.Code != http.StatusOK {
		t.Fatalf("claim: status=%d body=%s", claimRR.Code, claimRR.Body.String())
	}

	// Stop must flush buffered counts before the store closes.
	srv.Stop()

	for _, metric := range []string{store.AdminMetricAgentSignup, store.AdminMetricAgentClaimed} {
		var n int
		if err := srv.store.DB().QueryRow(
			`SELECT COALESCE(SUM(count), 0) FROM admin_daily_counts WHERE metric = ? AND reason = ''`,
			metric,
		).Scan(&n); err != nil {
			t.Fatalf("query %s: %v", metric, err)
		}
		if n != 1 {
			t.Errorf("admin_daily_counts %s = %d, want 1", metric, n)
		}
	}
}
