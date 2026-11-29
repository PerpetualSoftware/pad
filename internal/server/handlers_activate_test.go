package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func deviceCreate(t *testing.T, s *Server) map[string]string {
	t.Helper()
	rr := doRequest(s, "POST", "/api/v1/auth/cli/sessions", map[string]bool{"device": true})
	var out map[string]string
	if rr.Code != 200 {
		t.Fatalf("create %d %s", rr.Code, rr.Body.String())
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["user_code"] == "" {
		t.Fatal("device create missing user_code")
	}
	return out
}
func deviceCall(s *Server, token, action, code string) *httptest.ResponseRecorder {
	return doRequestWithCookie(s, "POST", "/api/v1/activate/"+action, map[string]string{"code": code}, token)
}
func TestDeviceLogin_UserCodeApprove(t *testing.T) {
	s := testServer(t)
	token := bootstrapFirstUser(t, s, "device@test.com", "Device")
	d := deviceCreate(t, s)
	rr := deviceCall(s, token, "lookup", strings.ToLower(d["user_code"]))
	if rr.Code != 200 {
		t.Fatalf("lookup %d %s", rr.Code, rr.Body.String())
	}
	var info map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &info)
	for _, key := range []string{"kind", "requester_ip", "requester_user_agent", "created_at", "expires_at"} {
		if _, ok := info[key]; !ok {
			t.Errorf("missing %s", key)
		}
	}
	if info["kind"] != "cli_login" || info["session_code"] != nil {
		t.Fatal(info)
	}
	rr = deviceCall(s, token, "approve", d["user_code"])
	if rr.Code != 200 {
		t.Fatalf("approve %d %s", rr.Code, rr.Body.String())
	}
	status, body := pollCLIAuth(t, s, d["session_code"])
	if status != 200 || body["token"] == nil || body["user"] == nil {
		t.Fatal("poll did not return credentials")
	}
}
func TestDeviceLogin_PATCannotApprove(t *testing.T) {
	e := setupTokenAuthEnv(t)
	cliToken, err := e.srv.store.CreateSession(e.user.ID, "cli-browser-auth", "192.0.2.1", "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{e.patTok, cliToken} {
		for _, action := range []string{"lookup", "approve", "deny"} {
			rr := doRequestWithBearer(e.srv, "POST", "/api/v1/activate/"+action, token, map[string]string{"code": "BCDFGHJK"})
			if rr.Code != 401 || errorCode(t, rr) != "session_required" {
				t.Errorf("%s: %d %s", action, rr.Code, rr.Body.String())
			}
		}
	}
}
func TestDeviceLogin_OAuthBearerCannotApprove(t *testing.T) {
	s, _ := mcpAndOAuthEnabledTestServer(t)
	_, token := loginTestUser(t, s)
	csrf := readCSRFFromCookie(t, s, token)
	id := registerTestClient(t, s, "https://app.test/cb")
	tokens := runAuthCodeFlow(t, s, token, csrf, id, "device-code-test-verifier-quick-brown-fox-jumps-1234")
	access := tokens["access_token"].(string)
	for _, action := range []string{"lookup", "approve", "deny"} {
		rr := doRequestWithBearer(s, "POST", "/api/v1/activate/"+action, access, map[string]string{"code": "BCDFGHJK"})
		if rr.Code != 401 || errorCode(t, rr) != "session_required" {
			t.Errorf("%s: %d %s", action, rr.Code, rr.Body.String())
		}
	}
}
func TestDeviceLogin_CrossOriginApproveRefused(t *testing.T) {
	s := testServer(t)
	token := bootstrapFirstUser(t, s, "device@test.com", "Device")
	d := deviceCreate(t, s)
	for _, foreign := range []bool{false, true} {
		req := httptest.NewRequest("POST", "/api/v1/activate/approve", strings.NewReader(fmt.Sprintf(`{"code":%q}`, d["user_code"])))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: "pad_session", Value: token})
		if foreign {
			csrf := strings.Repeat("a", 64)
			req.AddCookie(&http.Cookie{Name: "pad_csrf", Value: csrf})
			req.Header.Set("X-CSRF-Token", csrf)
			req.Header.Set("Origin", "https://evil.test")
		}
		rr := httptest.NewRecorder()
		s.ServeHTTP(rr, req)
		if rr.Code != 403 {
			t.Fatalf("CSRF %d %s", rr.Code, rr.Body.String())
		}
		sess, err := s.store.GetCLIAuthSession(d["session_code"])
		if err != nil || sess.Status != "pending" {
			t.Fatal("CSRF consumed session", err)
		}
	}
}
func TestDeviceLogin_UnknownCode404Uniform(t *testing.T) {
	s := testServer(t)
	token := bootstrapFirstUser(t, s, "device@test.com", "Device")
	codes := []string{"ZZZZZZZZ", "invalid!", "BCDFGHJKLMNP", "BCDFGHJ"}
	for _, state := range []string{"approved", "denied", "expired"} {
		d := deviceCreate(t, s)
		codes = append(codes, d["user_code"])
		expiry := time.Now().Add(time.Hour)
		if state == "expired" {
			expiry = time.Now().Add(-time.Hour)
			state = "pending" // Keep a live hash to exercise the expiry predicate.
		}
		_, err := s.store.DB().Exec(`UPDATE cli_auth_sessions SET status=?, expires_at=? WHERE code=?`, state, expiry.UTC().Format(time.RFC3339), d["session_code"])
		if err != nil {
			t.Fatal(err)
		}
	}
	var want string
	for _, action := range []string{"lookup", "approve", "deny"} {
		s.rateLimiters.Stop()
		s.rateLimiters = NewRateLimiters()
		for _, code := range codes {
			rr := deviceCall(s, token, action, code)
			if rr.Code != 404 || errorCode(t, rr) != "code_not_found" {
				t.Fatalf("%s %q: %d %s", action, code, rr.Code, rr.Body.String())
			}
			if want == "" {
				want = rr.Body.String()
			}
			if rr.Body.String() != want {
				t.Fatal("nonuniform body")
			}
		}
	}
}
func TestDeviceLogin_ActivateRateLimitPerUser(t *testing.T) { deviceRateLimit(t, false) }
func TestDeviceLogin_ActivateRateLimitPerIP(t *testing.T)   { deviceRateLimit(t, true) }
func deviceRateLimit(t *testing.T, sharedIP bool) {
	s := testServer(t)
	token := bootstrapFirstUser(t, s, "one@test.com", "One")
	tokens := []string{token, token}
	if sharedIP {
		_, err := s.store.CreateUser(models.UserCreate{Email: "two@test.com", Name: "Two", Password: "password123", Role: "member"})
		if err != nil {
			t.Fatal(err)
		}
		tokens[1] = loginUser(t, s, "two@test.com", "password123")
	}
	for i := 0; i < 11; i++ {
		ip := "192.0.2.1:1234"
		if !sharedIP {
			ip = fmt.Sprintf("192.0.2.%d:1234", i+1)
		}
		action := []string{"lookup", "approve", "deny"}[i%3]
		rr := doRequestWithCookieFrom(s, "POST", "/api/v1/activate/"+action, map[string]string{"code": "ZZZZZZZZ"}, tokens[i%2], ip)
		want := 404
		if i == 10 {
			want = 429
		}
		if rr.Code != want {
			t.Fatalf("call %d: %d %s want %d", i+1, rr.Code, rr.Body.String(), want)
		}
	}
}
func TestDeviceLogin_AuditEvents(t *testing.T) {
	s := testServer(t)
	token := bootstrapFirstUser(t, s, "device@test.com", "Device")
	for _, tc := range []struct{ method, action string }{{"device", "approve"}, {"device", "deny"}, {"link", "approve"}} {
		d := deviceCreate(t, s)
		path := "/api/v1/activate/" + tc.action
		body := any(map[string]string{"code": d["user_code"]})
		if tc.method == "link" {
			path = "/api/v1/auth/cli/sessions/" + d["session_code"] + "/approve"
			body = nil
		}
		rr := doRequestWithCookie(s, "POST", path, body, token)
		if rr.Code != 200 {
			t.Fatal(rr.Code, rr.Body.String())
		}
		action := "cli_auth.approved"
		if tc.action == "deny" {
			action = "cli_auth.denied"
		}
		rows, err := s.store.DB().Query(`SELECT metadata FROM activities WHERE action=?`, action)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for rows.Next() {
			var raw string
			if err := rows.Scan(&raw); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(raw, d["user_code"]) || strings.Contains(raw, d["session_code"]) {
				t.Fatal("audit leaked secret")
			}
			var meta map[string]string
			_ = json.Unmarshal([]byte(raw), &meta)
			if meta["method"] == tc.method && meta["requester_ip"] != "" {
				found = true
			}
		}
		_ = rows.Close()
		if !found {
			t.Fatalf("missing %s %s audit", tc.method, action)
		}
	}
}
func TestDeviceLogin_URIsFromBaseURL(t *testing.T) {
	for _, base := range []string{"https://pad.example/", "http://127.0.0.1:7777", "", "ftp://bad.test", "not a URL"} {
		t.Run(base, func(t *testing.T) {
			s := testServer(t)
			s.baseURL = base
			req := httptest.NewRequest("POST", "/api/v1/auth/cli/sessions", strings.NewReader(`{"device":true}`))
			req.Host = "hostile.example"
			rr := httptest.NewRecorder()
			s.ServeHTTP(rr, req)
			var out map[string]string
			_ = json.Unmarshal(rr.Body.Bytes(), &out)
			if strings.HasPrefix(base, "http") {
				want := strings.TrimRight(base, "/") + "/activate"
				if out["verification_uri"] != want || out["verification_uri_complete"] != want+"?code="+out["user_code"] {
					t.Fatal(out)
				}
			} else {
				if _, ok := out["verification_uri"]; ok {
					t.Fatal(out)
				}
				if _, ok := out["verification_uri_complete"]; ok {
					t.Fatal(out)
				}
			}
		})
	}
}
func TestCreateCLIAuthSession_NoBodyUnchanged(t *testing.T) {
	s := testServer(t)
	for _, body := range []any{nil, map[string]bool{"device": false}} {
		rr := doRequest(s, "POST", "/api/v1/auth/cli/sessions", body)
		var out map[string]string
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		if rr.Code != 200 || len(out) != 3 || out["session_code"] == "" || out["auth_url"] == "" || out["expires_at"] == "" {
			t.Fatal(rr.Code, out)
		}
	}
}

// Pass a previously resolved row to each core after a competing deny wins.
// The approval must revoke the credential it minted before losing the write.
func TestDeviceLogin_ConsumedBetweenLookupAndWrite(t *testing.T) {
	s := testServer(t)
	token := bootstrapFirstUser(t, s, "race@test.com", "Race")
	for _, action := range []string{"approve", "deny"} {
		d := deviceCreate(t, s)
		sess, err := s.store.GetCLIAuthSession(d["session_code"])
		if err != nil {
			t.Fatal(err)
		}
		if err := s.store.DenyCLIAuthSession(sess.Code); err != nil {
			t.Fatal(err)
		}
		before := countSessions(t, s)
		req := httptest.NewRequest("POST", "/api/v1/activate/"+action, nil)
		req.AddCookie(&http.Cookie{Name: "pad_session", Value: token})
		rr := httptest.NewRecorder()
		if action == "approve" {
			s.approveCLIAuthSessionCore(rr, req, sess)
		} else {
			s.denyCLIAuthSessionCore(rr, req, sess)
		}
		want := deviceCall(s, token, "lookup", "ZZZZZZZZ")
		if rr.Code != 404 || rr.Body.String() != want.Body.String() {
			t.Fatalf("%s race: %d %s", action, rr.Code, rr.Body.String())
		}
		if after := countSessions(t, s); after != before {
			t.Fatalf("race left a minted session: %d -> %d", before, after)
		}
	}
}

func TestDeviceLogin_UnverifiedEmailRefused(t *testing.T) {
	s := testServer(t)
	user := mkUnverifiedUser(t, s, "unverified-device@test.com")
	token := loginUser(t, s, user.Email, "correct-horse-battery-staple")
	d := deviceCreate(t, s)
	s.cloudMode = true
	for _, action := range []string{"lookup", "approve", "deny"} {
		rr := deviceCall(s, token, action, d["user_code"])
		if rr.Code != 403 || errorCode(t, rr) != "email_not_verified" {
			t.Fatalf("%s: %d %s", action, rr.Code, rr.Body.String())
		}
	}
	sess, err := s.store.GetCLIAuthSession(d["session_code"])
	if err != nil || sess.Status != "pending" {
		t.Fatalf("unverified request consumed row: %v", err)
	}
}
