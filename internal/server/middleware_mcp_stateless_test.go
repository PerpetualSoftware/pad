package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/PerpetualSoftware/pad/internal/metrics"
	"github.com/PerpetualSoftware/pad/internal/models"
)

func TestServer_TrackMCPSession_ModernIgnoresSessionHeader(t *testing.T) {
	t.Parallel()
	for _, source := range []string{"request", "response"} {
		t.Run(source, func(t *testing.T) {
			s := &Server{mcpSessions: newMCPSessionTracker(time.Minute, nil)}
			req, resp := make(http.Header), make(http.Header)
			req.Set(mcp.HeaderProtocolVersion, "2026-07-28")
			if source == "request" {
				req.Set(mcpSessionIDHeader, "S")
			} else {
				resp.Set(mcpSessionIDHeader, "S")
			}
			s.trackMCPSession(req.Get, resp.Get, http.MethodPost, 200)
			if got := s.mcpSessions.size(); got != 0 {
				t.Errorf("modern POST inserted a legacy session: size=%d", got)
			}
			req.Del(mcp.HeaderProtocolVersion)
			s.trackMCPSession(req.Get, resp.Get, http.MethodPost, 200)
			if got := s.mcpSessions.size(); got != 1 {
				t.Fatalf("legacy control: size=%d, want 1", got)
			}
			lastSeen := s.mcpSessions.sessions["S"]
			req.Set(mcp.HeaderProtocolVersion, "2026-07-28")
			s.trackMCPSession(req.Get, resp.Get, http.MethodPost, 200)
			if s.mcpSessions.sessions["S"] != lastSeen {
				t.Error("modern POST refreshed a legacy session")
			}
			s.trackMCPSession(req.Get, resp.Get, http.MethodDelete, 405)
			if got := s.mcpSessions.size(); got != 1 {
				t.Errorf("modern DELETE evicted a legacy session: size=%d, want 1", got)
			}
		})
	}
}

// Exercise the actual audit middleware with the same identity context as auth.
// The audit queue stays in memory; these tests need no database writer.
func statelessCallerRequest(s *Server, version, method string, status int, user, kind, ref, body string) {
	r := httptest.NewRequest(method, "/mcp", strings.NewReader(body))
	r.Header.Set(mcp.HeaderProtocolVersion, version)
	ctx := WithCurrentUser(r.Context(), &models.User{ID: user})
	r = r.WithContext(WithMCPTokenIdentity(ctx, kind, ref))
	s.MCPAuditLog(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if status != 0 {
			w.WriteHeader(status)
		}
	})).ServeHTTP(httptest.NewRecorder(), r)
}

func TestServer_StatelessCallers_CountsDistinctCallers(t *testing.T) {
	t.Parallel()
	s := &Server{mcpAudit: newMCPAuditWriter(nil)}
	s.startMCPSessionTracker()
	t.Cleanup(func() { s.stopMCPSessionTracker(); s.bg.Wait() })
	body := func(name string) string {
		return `{"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/clientInfo":{"name":"` + name + `"}}}}`
	}
	cases := []struct {
		name, version, method, user, kind, ref, body string
		status, want                                 int
	}{
		{"first", "2026-07-28", "POST", "u", "pat", "t", body("a"), 200, 1},
		{"repeat", "2026-07-28", "POST", "u", "pat", "t", body("a"), 204, 1},
		{"client", "2026-07-28", "POST", "u", "pat", "t", body("b"), 200, 2},
		{"token", "2026-07-28", "POST", "u", "pat", "t2", body("a"), 200, 3},
		{"failed", "2026-07-28", "POST", "u", "pat", "t", body("failed"), 400, 3},
		{"legacy", "2025-11-25", "POST", "u", "pat", "t", body("legacy"), 200, 3},
		{"unversioned", "", "POST", "u", "pat", "t", body("legacy"), 200, 3},
		{"missing clientInfo", "2026-07-28", "POST", "u", "pat", "t", `{}`, 200, 4},
		{"user", "2026-07-28", "POST", "u2", "pat", "t", body("a"), 200, 5},
		{"kind", "2026-07-28", "POST", "u", "oauth", "t", body("a"), 200, 6},
		{"unknown status", "2026-07-28", "POST", "u", "pat", "t", body("zero"), 0, 7},
		{"delete existing", "2026-07-28", "DELETE", "u", "pat", "t", body("a"), 200, 7},
		{"delete new", "2026-07-28", "DELETE", "u", "pat", "t", body("deleted"), 200, 7},
		{"redirect", "2026-07-28", "POST", "u", "pat", "t", body("redirect"), 302, 7},
		{"server error", "2026-07-28", "POST", "u", "pat", "t", body("error"), 500, 7},
		{"malformed clientInfo", "2026-07-28", "POST", "u", "pat", "t", `{"params":{"_meta":{"io.modelcontextprotocol/clientInfo":"invalid"}}}`, 200, 7},
		{"malformed name", "2026-07-28", "POST", "u", "pat", "t", `{"params":{"_meta":{"io.modelcontextprotocol/clientInfo":{"name":42}}}}`, 200, 7},
		{"array", "2026-07-28", "POST", "u", "pat", "t", `[` + body("array") + `]`, 200, 7},
		{"scalar", "2026-07-28", "POST", "u", "pat", "t", `"scalar"`, 200, 7},
		{"null", "2026-07-28", "POST", "u", "pat", "t", `null`, 200, 7},
		{"invalid JSON", "2026-07-28", "POST", "u", "pat", "t", `{"params":`, 200, 7},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			statelessCallerRequest(s, tc.version, tc.method, tc.status, tc.user, tc.kind, tc.ref, tc.body)
			if got := s.mcpStatelessCallers.size(); got != tc.want {
				t.Errorf("stateless callers=%d, want %d", got, tc.want)
			}
		})
	}
}

func TestServer_StatelessCallers_MetricsFollowTracker(t *testing.T) {
	t.Parallel()
	s := &Server{metrics: metrics.New(), mcpAudit: newMCPAuditWriter(nil)}
	s.SetMCPSessionTrackerConfig(time.Hour, time.Hour)
	s.startMCPSessionTracker()
	t.Cleanup(func() { s.stopMCPSessionTracker(); s.bg.Wait() })
	tracker := s.mcpStatelessCallers
	s.startMCPSessionTracker()
	if s.mcpStatelessCallers != tracker || tracker.ttl != time.Hour {
		t.Fatal("stateless tracker must preserve identity and configured TTL")
	}
	check := func(want int) {
		t.Helper()
		if size := tracker.size(); size != want {
			t.Fatalf("tracker size=%d, want %d", size, want)
		}
		if got := gaugeValueOrZero(t, s.metrics.MCPActiveStatelessCallers); got != float64(want) {
			t.Errorf("stateless gauge=%v, tracker size=%d", got, want)
		}
	}
	check(0)
	statelessCallerRequest(s, "2026-07-28", "POST", 200, "u", "pat", "t", `{}`)
	check(1)
	statelessCallerRequest(s, "2026-07-28", "POST", 200, "u", "pat", "t2", `{}`)
	check(2)
	tracker.mu.Lock()
	for key := range tracker.sessions {
		tracker.sessions[key] = time.Now().Add(-2 * time.Hour)
	}
	tracker.mu.Unlock()
	if n := tracker.sweep(); n != 2 {
		t.Fatalf("evicted=%d, want 2", n)
	}
	check(0)
	if got := gaugeValueOrZero(t, s.metrics.MCPActiveSessions); got != 0 {
		t.Errorf("stateless calls changed legacy gauge to %v", got)
	}
}
