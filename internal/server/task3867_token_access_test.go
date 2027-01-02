package server

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/pquerna/otp/totp"

	"github.com/PerpetualSoftware/pad/internal/email"
	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/watchevents"
)

func task3867Want(t *testing.T, rr *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if rr.Code != status {
		t.Fatalf("status %d, want %d: %s", rr.Code, status, rr.Body.String())
	}
	if code != "" && errorCode(t, rr) != code {
		t.Fatalf("want %s: %s", code, rr.Body.String())
	}
}
func task3867Patch(e *tokenAuthEnv, body any) *httptest.ResponseRecorder {
	return doRequestWithBearer(e.srv, "PATCH", "/api/v1/auth/tokens/"+e.patID, e.sessTok, body)
}
func task3867Scopes(t *testing.T, e *tokenAuthEnv, scopes string) {
	t.Helper()
	if _, err := e.srv.store.DB().Exec(`UPDATE api_tokens SET scopes=? WHERE id=?`, scopes, e.patID); err != nil {
		t.Fatal(err)
	}
}
func task3867Verify(e *tokenAuthEnv, body any) *httptest.ResponseRecorder {
	return doRequestWithBearer(e.srv, "POST", "/api/v1/auth/step-up/verify", e.sessTok, body)
}
func task3867Factor(t *testing.T, e *tokenAuthEnv, want string) {
	t.Helper()
	rr := doRequestWithBearer(e.srv, "GET", "/api/v1/auth/step-up", e.sessTok, nil)
	task3867Want(t, rr, 200, "")
	var got struct {
		Factor      string     `json:"factor"`
		ActiveUntil *time.Time `json:"active_until"`
	}
	parseJSON(t, rr, &got)
	if got.Factor != want {
		t.Fatalf("factor %s, want %s", got.Factor, want)
	}
}
func task3867EnableTOTP(t *testing.T, e *tokenAuthEnv) string {
	t.Helper()
	const secret = "JBSWY3DPEHPK3PXP"
	if err := e.srv.store.SetTOTPSecret(e.user.ID, secret); err != nil {
		t.Fatal(err)
	}
	if err := e.srv.store.EnableTOTP(e.user.ID, secret, strings.Join(hashRecoveryCodes([]string{"ABCDEFGHIJKLMNOP"}), "\n")); err != nil {
		t.Fatal(err)
	}

	if _, err := e.srv.store.DB().Exec(`UPDATE users SET totp_enabled_at=? WHERE id=?`, time.Now().Add(-time.Hour).UTC().Format(time.RFC3339), e.user.ID); err != nil {
		t.Fatal(err)
	}
	return secret
}

func TestTask3867WideningWithoutStepUpRefused(t *testing.T) {
	e := setupTokenAuthEnv(t)
	task4693StaleSignIns(t, e)
	task3867Scopes(t, e, `["read"]`)
	task3867Want(t, task3867Patch(e, map[string]any{"scopes": `["*"]`}), 403, "step_up_required")
	var scopes string
	if err := e.srv.store.DB().QueryRow(`SELECT scopes FROM api_tokens WHERE id=?`, e.patID).Scan(&scopes); err != nil || scopes != `["read"]` {
		t.Fatalf("refusal changed scopes: %s %v", scopes, err)
	}
}
func TestTask3867NarrowingNoStepUp(t *testing.T) {
	e := setupTokenAuthEnv(t)
	rr := task3867Patch(e, map[string]any{"scopes": `[ "read" ]`})
	task3867Want(t, rr, 200, "")
	var tok models.APIToken
	parseJSON(t, rr, &tok)
	if tok.Scopes != `["read"]` {
		t.Fatalf("scopes %s", tok.Scopes)
	}
	task3867Want(t, task3867Patch(e, map[string]any{"scopes": `["pad:read"]`}), 200, "")
}
func TestTask3867NameOnlyNoStepUp(t *testing.T) {
	e := setupTokenAuthEnv(t)
	task3867Scopes(t, e, `["read"]`)
	rr := task3867Patch(e, map[string]any{"name": "  Renamed  "})
	task3867Want(t, rr, 200, "")
	var tok models.APIToken
	parseJSON(t, rr, &tok)
	if tok.Name != "Renamed" || tok.Scopes != `["read"]` {
		t.Fatalf("metadata: %+v", tok)
	}
}
func TestTask3867TOTPStepUp(t *testing.T) {
	e := setupTokenAuthEnv(t)
	secret := task3867EnableTOTP(t, e)
	task3867Factor(t, e, "totp")
	task3867Scopes(t, e, `["read"]`)
	code, err := totp.GenerateCode(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	task3867Want(t, task3867Verify(e, map[string]string{"code": "wrong"}), 403, "invalid_code")
	task3867Want(t, task3867Verify(e, map[string]string{"code": code}), 200, "")
	task3867Want(t, task3867Patch(e, map[string]any{"scopes": `["*"]`}), 200, "")
	task3867Want(t, task3867Verify(e, map[string]string{"code": code}), 403, "invalid_code")
}
func TestTask3867RecoveryCodeStepUp(t *testing.T) {
	e := setupTokenAuthEnv(t)
	task3867EnableTOTP(t, e)
	task3867Want(t, task3867Verify(e, map[string]string{"recovery_code": "abcd efgh ijkl mnop"}), 200, "")
	task3867Scopes(t, e, `["read"]`)
	task3867Want(t, task3867Patch(e, map[string]any{"scopes": `["write"]`}), 200, "")
	task3867Want(t, task3867Verify(e, map[string]string{"recovery_code": "ABCDEFGHIJKLMNOP"}), 403, "invalid_code")
}

type task3867Mailbox struct {
	codes chan string
	fail  atomic.Bool
}

func task3867Mail(t *testing.T, e *tokenAuthEnv) *task3867Mailbox {
	t.Helper()
	m := &task3867Mailbox{codes: make(chan string, 10)}
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if m.fail.Load() {
			w.WriteHeader(503)
			return
		}
		var payload struct {
			Subject string `json:"subject"`
			Plain   string `json:"plain"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if payload.Subject == "Two-factor authentication was turned off" {
			_, _ = w.Write([]byte(`{"success":true}`)) // a notice, with no code
			return
		}
		code := regexp.MustCompile(`\b[0-9]{6}\b`).FindString(payload.Plain)
		if code == "" {
			t.Error("email has no six digit code")
		}
		m.codes <- code
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	t.Cleanup(stub.Close)
	sender := email.NewSender("test-key", "pad@example.com", "Pad", "")
	sender.SetEndpoint(stub.URL, stub.Client())
	e.srv.SetEmailSender(sender)
	return m
}
func task3867Send(e *tokenAuthEnv) *httptest.ResponseRecorder {
	return doRequestWithBearer(e.srv, "POST", "/api/v1/auth/step-up/email", e.sessTok, nil)
}
func TestTask3867EmailStepUp(t *testing.T) {
	e := setupTokenAuthEnv(t)
	m := task3867Mail(t, e)
	task3867Factor(t, e, "email")
	task3867Want(t, task3867Send(e), 200, "")
	code := <-m.codes
	wrong := "000000"
	if code == wrong {
		wrong = "000001"
	}
	for i := 0; i < 5; i++ {
		task3867Want(t, task3867Verify(e, map[string]string{"code": wrong}), 403, "invalid_code")
	}
	task3867Want(t, task3867Verify(e, map[string]string{"code": code}), 403, "invalid_code")
	task3867Want(t, task3867Send(e), 200, "")
	fresh := <-m.codes
	task3867Want(t, task3867Verify(e, map[string]string{"code": fresh}), 200, "")
	task3867Want(t, task3867Verify(e, map[string]string{"code": fresh}), 403, "invalid_code")
	task3867Scopes(t, e, `["read"]`)
	task3867Want(t, task3867Patch(e, map[string]any{"scopes": `["*"]`}), 200, "")
	task3867Want(t, task3867Send(e), 200, "")
	expired := <-m.codes
	if _, err := e.srv.store.DB().Exec(`UPDATE step_up_codes SET expires_at=? WHERE user_id=?`, time.Now().Add(-time.Minute).UTC().Format(time.RFC3339), e.user.ID); err != nil {
		t.Fatal(err)
	}
	task3867Want(t, task3867Verify(e, map[string]string{"code": expired}), 403, "invalid_code")
	rr := task3867Send(e)
	task3867Want(t, rr, 429, "rate_limited")
	if rr.Header().Get("Retry-After") == "" {
		t.Fatal("no Retry-After")
	}
}
func TestTask3867EmailFailureAndFactorMismatch(t *testing.T) {
	e := setupTokenAuthEnv(t)
	task3867Want(t, task3867Send(e), 409, "step_up_factor_mismatch")
	m := task3867Mail(t, e)
	m.fail.Store(true)
	for i := 0; i < 3; i++ {
		task3867Want(t, task3867Send(e), 503, "email_send_failed")
	}
	var n int
	if err := e.srv.store.DB().QueryRow(`SELECT COUNT(*) FROM step_up_codes WHERE used_at IS NOT NULL`).Scan(&n); err != nil || n != 3 {
		t.Fatalf("failed sends retired %d rows, want 3: %v", n, err)
	}
	m.fail.Store(false)
	task3867Want(t, task3867Send(e), 429, "rate_limited")
	task3867EnableTOTP(t, e)
	task3867Factor(t, e, "totp")
	task3867Want(t, task3867Send(e), 409, "step_up_factor_mismatch")
}
func TestTask3867PasswordStepUpWithoutEmail(t *testing.T) {
	e := setupTokenAuthEnv(t)
	task3867Factor(t, e, "password")
	task3867Want(t, task3867Verify(e, map[string]string{"password": "wrong"}), 403, "invalid_password")
	task3867Want(t, task3867Verify(e, map[string]string{"password": "correct-horse-battery-staple"}), 200, "")
	task3867Scopes(t, e, `["read"]`)
	task3867Want(t, task3867Patch(e, map[string]any{"scopes": `["*"]`}), 200, "")
}
func TestTask3867Unavailable409(t *testing.T) {
	e := setupTokenAuthEnv(t)
	if _, err := e.srv.store.DB().Exec(`UPDATE users SET password_set=0 WHERE id=?`, e.user.ID); err != nil {
		t.Fatal(err)
	}
	task3867Factor(t, e, "unavailable")
	rr := task3867Verify(e, map[string]string{"password": "correct-horse-battery-staple"})
	task3867Want(t, rr, 409, "step_up_unavailable")
	if !strings.Contains(rr.Body.String(), "No verification method is available for this account") {
		t.Fatal("missing unavailable-factor message")
	}
}
func TestTask3867GrantPerSession(t *testing.T) {
	e := setupTokenAuthEnv(t)
	other, err := e.srv.store.CreateSession(e.user.ID, "web", "", "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	task4693StaleSignIns(t, e)
	task3867Want(t, task3867Verify(e, map[string]string{"password": "correct-horse-battery-staple"}), 200, "")
	task3867Scopes(t, e, `["read"]`)
	rr := doRequestWithBearer(e.srv, "PATCH", "/api/v1/auth/tokens/"+e.patID, other, map[string]any{"scopes": `["*"]`})
	task3867Want(t, rr, 403, "step_up_required")
	task3867Want(t, task3867Patch(e, map[string]any{"scopes": `["*"]`}), 200, "")
	task3867Scopes(t, e, `["read"]`)
	task3867Want(t, task3867Patch(e, map[string]any{"scopes": `["write"]`}), 200, "")
}
func TestTask3867GrantExpires(t *testing.T) {
	e := setupTokenAuthEnv(t)
	task3867Want(t, task3867Verify(e, map[string]string{"password": "correct-horse-battery-staple"}), 200, "")
	info, err := e.srv.store.ValidateSession(e.sessTok)
	if err != nil || info == nil {
		t.Fatal(err)
	}
	var original string
	if err := e.srv.store.DB().QueryRow(`SELECT step_up_until FROM sessions WHERE id=?`, info.ID).Scan(&original); err != nil {
		t.Fatal(err)
	}
	task3867Want(t, task3867Verify(e, map[string]string{"password": "correct-horse-battery-staple"}), 200, "")
	var after string
	if err := e.srv.store.DB().QueryRow(`SELECT step_up_until FROM sessions WHERE id=?`, info.ID).Scan(&after); err != nil || after != original {
		t.Fatalf("grant extended: %v", err)
	}
	if _, err := e.srv.store.DB().Exec(`UPDATE sessions SET step_up_until=? WHERE id=?`, time.Now().Add(-time.Second).UTC().Format(time.RFC3339), info.ID); err != nil {
		t.Fatal(err)
	}
	task4693StaleSignIns(t, e)
	task3867Scopes(t, e, `["read"]`)
	task3867Want(t, task3867Patch(e, map[string]any{"scopes": `["*"]`}), 403, "step_up_required")
}
func TestTask3867PATAuthRefused(t *testing.T) {
	e := setupTokenAuthEnv(t)
	for _, route := range []struct{ method, path string }{{"PATCH", "/api/v1/auth/tokens/" + e.patID}, {"GET", "/api/v1/auth/step-up"}, {"POST", "/api/v1/auth/step-up/email"}, {"POST", "/api/v1/auth/step-up/verify"}} {
		rr := doRequestWithBearer(e.srv, route.method, route.path, e.patTok, map[string]any{"name": "Name"})
		task3867Want(t, rr, 403, "session_required")
	}
}
func TestTask3867ForeignAndUnknownID404Identical(t *testing.T) {
	e := setupTokenAuthEnv(t)
	foreign, err := e.srv.store.CreateUser(models.UserCreate{Email: "foreign@example.com", Name: "Foreign", Password: "correct-horse-battery-staple", Role: "member"})
	if err != nil {
		t.Fatal(err)
	}
	tok, err := e.srv.store.CreateAPIToken(foreign.ID, models.APITokenCreate{Name: "Foreign", Scopes: `["read"]`}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"scopes": `["*"]`}
	a := doRequestWithBearer(e.srv, "PATCH", "/api/v1/auth/tokens/"+tok.ID, e.sessTok, body)
	b := doRequestWithBearer(e.srv, "PATCH", "/api/v1/auth/tokens/unknown", e.sessTok, body)
	task3867Want(t, a, 404, "not_found")
	task3867Want(t, b, 404, "not_found")
	if a.Body.String() != b.Body.String() {
		t.Fatal("foreign and unknown differ")
	}
}
func TestTask3867ValidationErrors(t *testing.T) {
	e := setupTokenAuthEnv(t)
	for _, body := range []any{map[string]any{}, map[string]any{"name": " "}, map[string]any{"name": nil}, map[string]any{"scopes": nil}, map[string]any{"scopes": []string{"read"}}, map[string]any{"scopes": ""}, map[string]any{"scopes": "[]"}, map[string]any{"scopes": "null"}, map[string]any{"scopes": `["unknown"]`}} {
		task3867Want(t, task3867Patch(e, body), 400, "validation_error")
	}
	task3867Want(t, task3867Verify(e, map[string]string{"code": "123456"}), 400, "validation_error")
	task3867Mail(t, e)
	task3867Want(t, task3867Verify(e, map[string]string{"password": "x"}), 400, "validation_error")
	task3867EnableTOTP(t, e)
	task3867Want(t, task3867Verify(e, map[string]string{"password": "x"}), 400, "validation_error")
}
func TestTask3867AuditRecordsChange(t *testing.T) {
	e := setupTokenAuthEnv(t)
	task3867Want(t, task3867Patch(e, map[string]any{"scopes": `["read"]`, "name": "Changed"}), 200, "")
	task3867Want(t, task3867Patch(e, map[string]any{"scopes": `["read"]`, "name": "Changed"}), 200, "")
	task3867Want(t, task3867Verify(e, map[string]string{"password": "wrong"}), 403, "invalid_password")
	task3867Want(t, task3867Verify(e, map[string]string{"password": "correct-horse-battery-staple"}), 200, "")
	task3867Want(t, task3867Patch(e, map[string]any{"scopes": `["*"]`}), 200, "")
	rows, err := e.srv.store.ListUserActivity(e.user.ID, models.ActivityListParams{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, a := range rows {
		counts[a.Action]++
		if a.Action == "token_updated" {
			var meta map[string]string
			if err := json.Unmarshal([]byte(a.Metadata), &meta); err != nil {
				t.Fatal(err)
			}
			if meta["token_id"] != e.patID || meta["old_scopes"] == "" || meta["new_scopes"] == "" {
				t.Fatalf("metadata: %v", meta)
			}
			if meta["new_scopes"] == `["*"]` && meta["step_up"] != "used" {
				t.Fatal("widen audit missing grant use")
			}
			if meta["new_scopes"] == `["read"]` && (meta["step_up"] != "not_needed" || meta["old_name"] != "the-pat" || meta["name"] != "Changed") {
				t.Fatal("narrow audit missing details")
			}
		}
		if strings.Contains(a.Metadata, "correct-horse") || strings.Contains(a.Metadata, "wrong") {
			t.Fatal("credential in audit")
		}
	}
	if counts["token_updated"] != 2 || counts["step_up_failed"] != 1 || counts["step_up_verified"] != 1 {
		t.Fatalf("audit counts: %v", counts)
	}
}
func TestTask3867TokenAccessWidensMatchesLevels(t *testing.T) {
	raw, err := os.ReadFile("testdata/token_scope_levels.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Rows []struct{ Scopes, Level string }
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Rows) == 0 {
		t.Fatal("empty scope fixture")
	}
	rank := map[string]int{"none": 0, "read": 1, "write": 2}
	for _, old := range fixture.Rows {
		for _, next := range fixture.Rows {
			got := tokenAccessWidens(tokenAccess{Scopes: old.Scopes}, tokenAccess{Scopes: next.Scopes})
			want := rank[next.Level] > rank[old.Level]
			if got != want {
				t.Fatalf("old %q (%s), new %q (%s): widening %v, want %v", old.Scopes, old.Level, next.Scopes, next.Level, got, want)
			}
		}
	}
}

func TestTask3867LivenessClosesOnScopeChange(t *testing.T) {
	for _, kind := range []string{"collab", "sse", "watch"} {
		t.Run(kind, func(t *testing.T) {
			var srv *Server
			if kind == "collab" {
				prev := collabMembershipRevalInterval
				collabMembershipRevalInterval = time.Hour
				t.Cleanup(func() { collabMembershipRevalInterval = prev })
				srv = testServerWithCollab(t)
			} else {
				prev := sseMembershipRevalInterval
				sseMembershipRevalInterval = time.Hour
				t.Cleanup(func() { sseMembershipRevalInterval = prev })
				prevWatch := watchListRevalInterval
				watchListRevalInterval = time.Hour
				t.Cleanup(func() { watchListRevalInterval = prevWatch })
				srv = testServerWithEvents(t)
				srv.SetWatchEventsBus(watchevents.New())
			}
			deterministicFirstTick(t)
			u, err := srv.store.CreateUser(models.UserCreate{Email: "stream@example.com", Name: "Stream", Password: "correct-horse-battery-staple", Role: "admin"})
			if err != nil {
				t.Fatal(err)
			}
			ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "Stream", OwnerID: u.ID})
			if err != nil {
				t.Fatal(err)
			}
			if err := srv.store.AddWorkspaceMember(ws.ID, u.ID, "owner"); err != nil {
				t.Fatal(err)
			}
			secret, id := mintPAT(t, srv, u.ID, "Streaming key")
			session, err := srv.store.CreateSession(u.ID, "web", "", "", time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			ts := httptest.NewServer(srv)
			defer ts.Close()
			ended := make(chan struct{})
			if kind == "collab" {
				col, err := srv.store.CreateCollection(ws.ID, models.CollectionCreate{Name: "Tasks", Schema: `{"fields":[]}`})
				if err != nil {
					t.Fatal(err)
				}
				item, err := srv.store.CreateItem(ws.ID, col.ID, models.ItemCreate{Title: "Stream item"})
				if err != nil {
					t.Fatal(err)
				}
				parsed, _ := url.Parse(ts.URL)
				hdr := http.Header{"Authorization": []string{"Bearer " + secret}}
				dialer := websocket.Dialer{HandshakeTimeout: 3 * time.Second}
				conn, resp, err := dialer.Dial("ws://"+parsed.Host+"/api/v1/collab/"+item.ID+"?schema_version=1", hdr)
				if err != nil {
					if resp != nil {
						t.Log(resp.StatusCode)
					}
					t.Fatal(err)
				}
				defer conn.Close()
				go func() {
					defer close(ended)
					for {
						if _, _, err := conn.ReadMessage(); err != nil {
							return
						}
					}
				}()
			} else {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				path := "/api/v1/events?workspace=" + ws.Slug
				if kind == "watch" {
					path = "/api/v1/events/stream"
				}
				req, err := http.NewRequestWithContext(ctx, "GET", ts.URL+path, nil)
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Authorization", "Bearer "+secret)
				resp, err := ts.Client().Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				if resp.StatusCode != 200 {
					t.Fatalf("stream did not open: %d", resp.StatusCode)
				}
				go func() {
					defer close(ended)
					sc := bufio.NewScanner(resp.Body)
					for sc.Scan() {
					}
				}()
			}
			e := &tokenAuthEnv{srv: srv, user: u, patID: id, sessTok: session}
			task3867Want(t, task3867Patch(e, map[string]any{"name": "Still streaming"}), 200, "")
			select {
			case <-ended:
				t.Fatal("name change closed stream")
			case <-time.After(150 * time.Millisecond):
			}
			task3867Want(t, task3867Patch(e, map[string]any{"scopes": `["read"]`}), 200, "")
			select {
			case <-ended:
			case <-time.After(3 * time.Second):
				t.Fatal("stream stayed open after scope change")
			}
		})
	}
}

func TestTask3867VerifyRateLimits(t *testing.T) {
	for _, factor := range []string{"password", "totp", "recovery"} {
		t.Run(factor, func(t *testing.T) {
			e := setupTokenAuthEnv(t)
			body := map[string]string{"password": "wrong"}
			code := "invalid_password"
			if factor != "password" {
				task3867EnableTOTP(t, e)
				code = "invalid_code"
				if factor == "totp" {
					body = map[string]string{"code": "wrong"}
				} else {
					body = map[string]string{"recovery_code": "wrong"}
				}
			}
			for i := 0; i < 6; i++ {
				task3867Want(t, task3867Verify(e, body), 403, code)
			}
			task3867Want(t, task3867Verify(e, body), 429, "rate_limited")
		})
	}
}

func TestTask3867AnonymousRefused(t *testing.T) {
	e := setupTokenAuthEnv(t)
	for _, route := range []struct{ method, path string }{
		{"PATCH", "/api/v1/auth/tokens/" + e.patID},
		{"GET", "/api/v1/auth/step-up"},
		{"POST", "/api/v1/auth/step-up/email"},
		{"POST", "/api/v1/auth/step-up/verify"},
	} {
		// Satisfy the existing CSRF gate so the handler must reject the
		// missing session itself.
		req := httptest.NewRequest(route.method, route.path, strings.NewReader(`{"name":"Name"}`))
		req.Header.Set("Content-Type", "application/json")
		csrf := strings.Repeat("a", csrfTokenLen*2)
		req.AddCookie(&http.Cookie{Name: csrfCookieName(e.srv.secureCookies), Value: csrf})
		req.Header.Set(csrfHeader, csrf)
		rr := httptest.NewRecorder()
		e.srv.ServeHTTP(rr, req)
		task3867Want(t, rr, 401, "unauthorized")
	}
}

func task3867EnrolTOTP(t *testing.T, e *tokenAuthEnv) string {
	t.Helper()
	// These tests exercise factor pinning after enrolment. Supply enrolment's
	// grant, then remove it so their subsequent widening checks stay independent.
	info, err := e.srv.store.ValidateSession(e.sessTok)
	if err != nil || info == nil {
		t.Fatal("missing session", err)
	}
	if err := e.srv.store.GrantSessionStepUp(info.ID, time.Now().Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}

	rr := doRequestWithBearer(e.srv, "POST", "/api/v1/auth/2fa/setup", e.sessTok, nil)
	task3867Want(t, rr, 200, "")
	var setup struct {
		Secret string `json:"secret"`
	}
	parseJSON(t, rr, &setup)
	code, err := totp.GenerateCode(setup.Secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	task3867Want(t, doRequestWithBearer(e.srv, "POST", "/api/v1/auth/2fa/verify", e.sessTok, map[string]string{"secret": setup.Secret, "code": code}), 200, "")
	if _, err := e.srv.store.DB().Exec(`UPDATE sessions SET step_up_until=NULL WHERE id=?`, info.ID); err != nil {
		t.Fatal(err)
	}

	return setup.Secret
}

func TestTask3867StolenSessionEnrolStillUsesEarlierFactor(t *testing.T) {
	for _, factor := range []string{"email", "password"} {
		t.Run(factor, func(t *testing.T) {
			e := setupTokenAuthEnv(t)
			if factor == "email" {
				task3867Mail(t, e)
			}
			secret := task3867EnrolTOTP(t, e)
			task3867Factor(t, e, factor)
			code, err := totp.GenerateCode(secret, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			if factor == "email" {
				task3867Want(t, task3867Verify(e, map[string]string{"code": code}), 403, "invalid_code")
			} else {
				task3867Want(t, task3867Verify(e, map[string]string{"code": code}), 400, "validation_error")
				task3867Want(t, task3867Send(e), 409, "step_up_factor_mismatch")
			}
			task4693StaleSignIns(t, e)
			task3867Scopes(t, e, `["read"]`)
			task3867Want(t, task3867Patch(e, map[string]any{"scopes": `["*"]`}), 403, "step_up_required")
			if factor == "email" {
				m := task3867Mail(t, e)
				task3867Want(t, task3867Send(e), 200, "")
				task3867Want(t, task3867Verify(e, map[string]string{"code": <-m.codes}), 200, "")
			}
		})
	}
}

func TestTask3867ReEnrolOverExistingSecretResetsPin(t *testing.T) {
	e := setupTokenAuthEnv(t)
	task3867Mail(t, e)
	task3867EnableTOTP(t, e)
	if _, err := e.srv.store.DB().Exec(`UPDATE users SET totp_enabled_at=? WHERE id=?`, time.Now().Add(-time.Hour).UTC().Format(time.RFC3339), e.user.ID); err != nil {
		t.Fatal(err)
	}
	task3867Factor(t, e, "totp")
	rr := doRequestWithBearer(e.srv, "POST", "/api/v1/auth/2fa/disable", e.sessTok, map[string]string{"password": "correct-horse-battery-staple", "recovery_code": "ABCDEFGHIJKLMNOP"})
	task3867Want(t, rr, 200, "")
	var disabled struct {
		Token string `json:"token"`
	}
	parseJSON(t, rr, &disabled)
	if disabled.Token == "" {
		t.Fatal("disable did not rotate the session")
	}
	e.sessTok = disabled.Token
	task3867EnrolTOTP(t, e)
	task3867Factor(t, e, "email")
}

func TestTask3867PostEnrolSessionUsesTOTP(t *testing.T) {
	e := setupTokenAuthEnv(t)
	secret := task3867EnrolTOTP(t, e)
	// Store timestamps have second precision; the new login must be strictly later.
	time.Sleep(time.Until(time.Now().Truncate(time.Second).Add(time.Second)))
	rr := doRequestWithBearer(e.srv, "POST", "/api/v1/auth/login", "", map[string]string{"email": e.user.Email, "password": "correct-horse-battery-staple"})
	task3867Want(t, rr, 200, "")
	var login struct {
		ChallengeToken string `json:"challenge_token"`
	}
	parseJSON(t, rr, &login)
	code, err := totp.GenerateCode(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	rr = doRequestWithBearer(e.srv, "POST", "/api/v1/auth/2fa/login-verify", "", map[string]string{"challenge_token": login.ChallengeToken, "code": code})
	task3867Want(t, rr, 200, "")
	var signedIn struct {
		Token string `json:"token"`
	}
	parseJSON(t, rr, &signedIn)
	if signedIn.Token == "" {
		t.Fatal("login did not issue a session")
	}
	e.sessTok = signedIn.Token
	task3867Factor(t, e, "totp")
	// A different accepted time-step avoids replaying the login proof.
	code, err = totp.GenerateCode(secret, time.Now().Add(30*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	task3867Want(t, task3867Verify(e, map[string]string{"code": code}), 200, "")
	task3867Scopes(t, e, `["read"]`)
	task3867Want(t, task3867Patch(e, map[string]any{"scopes": `["*"]`}), 200, "")
}

func TestTask3867NullBackfillUsesTOTP(t *testing.T) {
	e := setupTokenAuthEnv(t)
	task3867EnableTOTP(t, e)
	if _, err := e.srv.store.DB().Exec(`UPDATE users SET totp_enabled_at=NULL WHERE id=?`, e.user.ID); err != nil {
		t.Fatal(err)
	}
	task3867Factor(t, e, "totp")
}

func TestTask3867EnrolAtSessionCreationKeepsEarlierFactor(t *testing.T) {
	e := setupTokenAuthEnv(t)
	task3867Mail(t, e)
	task3867EnrolTOTP(t, e)
	if _, err := e.srv.store.DB().Exec(`UPDATE sessions SET signed_in_at=(SELECT totp_enabled_at FROM users WHERE id=?) WHERE user_id=?`, e.user.ID, e.user.ID); err != nil {
		t.Fatal(err)
	}
	task3867Factor(t, e, "email")
}

func TestTask3867CLIApprovalKeepsEnrolmentPin(t *testing.T) {
	for _, tc := range []struct {
		name, factor string
		age          time.Duration
	}{
		{"before_enrolment", "email", 85 * 24 * time.Hour},
		{"after_enrolment", "totp", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := setupTokenAuthEnv(t)
			task3867Mail(t, e)
			task3867EnableTOTP(t, e)
			var err error
			e.sessTok, err = e.srv.store.CreateSessionIssuedAt(e.user.ID, "web", "", "", 90*24*time.Hour, time.Now().Add(-tc.age))
			if err != nil {
				t.Fatal(err)
			}
			e.sessTok = task3867ApproveCLI(t, e)
			task3867Factor(t, e, tc.factor)
			info, err := e.srv.store.ValidateSession(e.sessTok)
			if err != nil || info == nil {
				t.Fatalf("CLI session: %v", err)
			}
			within(t, "CLI created_at", info.CreatedAt, time.Now(), time.Minute)
			within(t, "CLI expiry", sessionExpiry(t, e.srv, e.sessTok), time.Now().Add(30*24*time.Hour), time.Minute)
		})
	}
}

func task3867ApproveCLI(t *testing.T, e *tokenAuthEnv) string {
	t.Helper()
	pending, err := e.srv.store.CreateCLIAuthSession()
	if err != nil {
		t.Fatal(err)
	}
	task3867Want(t, doRequestWithBearer(e.srv, "POST", "/api/v1/auth/cli/sessions/"+pending.Code+"/approve", e.sessTok, nil), 200, "")
	approved, err := e.srv.store.GetCLIAuthSession(pending.Code)
	if err != nil || approved == nil || approved.Token == "" {
		t.Fatalf("approval: %v", err)
	}
	return approved.Token
}

func TestTask3867PasswordRotationKeepsEnrolmentPin(t *testing.T) {
	e := setupTokenAuthEnv(t)
	task3867Mail(t, e)
	task3867EnableTOTP(t, e)
	var err error
	e.sessTok, err = e.srv.store.CreateSessionIssuedAt(e.user.ID, "web", "", "", 90*24*time.Hour, time.Now().Add(-85*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	// A CLI session has its own lifetime but inherits the earlier sign-in.
	e.sessTok = task3867ApproveCLI(t, e)
	rr := doRequestWithBearer(e.srv, "PATCH", "/api/v1/auth/me", e.sessTok, map[string]string{
		"current_password": "correct-horse-battery-staple",
		"new_password":     "second-strong-test-passphrase-42",
	})
	task3867Want(t, rr, 200, "")
	var response struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &response); err != nil || response.Token == "" || response.Token == e.sessTok {
		t.Fatalf("password change did not rotate the session: %v", err)
	}
	e.sessTok = response.Token
	task3867Factor(t, e, "email")
}

func TestTask3867RenameDoesNotInvalidateUserAccess(t *testing.T) {
	e := setupTokenAuthEnv(t)
	kicks, unregister := e.srv.accessKicks().register(e.user.ID, "")
	defer unregister()
	task3867Want(t, task3867Patch(e, map[string]string{"name": "Renamed"}), 200, "")
	select {
	case <-kicks:
		t.Fatal("rename invalidated user access")
	default:
	}
	// A scope change must still notify the same registration.
	task3867Want(t, task3867Patch(e, map[string]string{"scopes": `["read"]`}), 200, "")
	select {
	case <-kicks:
	default:
		t.Fatal("scope change did not invalidate user access")
	}
}
