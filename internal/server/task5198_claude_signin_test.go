package server

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"
)

const claudeEmail = "member@example.com"

func setClaudeMode(t *testing.T, srv *Server, mode string) {
	t.Helper()
	if err := srv.store.SetPlatformSetting("claude_signin", mode); err != nil {
		t.Fatal(err)
	}
}

func claudeLogin(t *testing.T, srv *Server, email string, verified bool) *httptest.ResponseRecorder {
	t.Helper()
	return postOAuthLogin(t, srv, map[string]any{
		"provider": "claude", "subject": "claude-member", "email": email, "email_verified": verified,
	})
}

func claudeLink(t *testing.T, srv *Server, email string) *httptest.ResponseRecorder {
	t.Helper()
	req := cloudAdminReq(t, "POST", "/api/v1/auth/oauth-link", map[string]any{
		"provider": "claude", "subject": "claude-member", "email": email, "email_verified": true,
		"cloud_secret": oauthProviderTestSecret,
	}, map[string]string{"X-Cloud-Secret": oauthProviderTestSecret})
	rr := httptest.NewRecorder()
	srv.ServeHTTP(rr, req)
	return rr
}

func requireClaudeDisabled(t *testing.T, rr *httptest.ResponseRecorder) {
	t.Helper()
	if rr.Code != http.StatusForbidden || errorCode(t, rr) != "oauth_provider_disabled" ||
		!bytes.Contains(rr.Body.Bytes(), []byte("Sign in with Claude is not available.")) {
		t.Fatalf("got %d, want 403 oauth_provider_disabled with the availability message", rr.Code)
	}
}

func TestIsSupportedOAuthProvider_Claude(t *testing.T) {
	if !isSupportedOAuthProvider("claude") || isSupportedOAuthProvider("Claude") {
		t.Error("only lowercase claude should be accepted")
	}
}

func TestOAuthLogin_Claude_CreatesAndLinks(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	srv.SetCloudMode(oauthProviderTestSecret)
	setClaudeMode(t, srv, "on")
	rr := claudeLogin(t, srv, claudeEmail, true)
	if rr.Code != http.StatusOK || !setsSessionCookie(srv, rr) {
		t.Fatalf("expected a successful sign-in, got %d", rr.Code)
	}
	user, err := srv.store.GetUserByEmail(claudeEmail)
	if err != nil || user == nil || !user.HasOAuthProvider("claude") {
		t.Fatalf("expected a new account linked to Claude, lookup error %v", err)
	}
	if oauthIdentityRows(t, srv, "claude", "claude-member") != 1 {
		t.Error("missing Claude subject binding")
	}
}

func TestOAuthLogin_Claude_PreviewAccepted(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	srv.SetCloudMode(oauthProviderTestSecret)
	setClaudeMode(t, srv, "preview")
	if rr := claudeLogin(t, srv, claudeEmail, true); rr.Code != http.StatusOK || !setsSessionCookie(srv, rr) {
		t.Fatalf("expected a successful preview sign-in, got %d", rr.Code)
	}
}

func TestOAuthLogin_Claude_RefusedWhenOff(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	bootstrapFirstUser(t, srv, claudeEmail, "Member")
	srv.SetCloudMode(oauthProviderTestSecret)
	for _, mode := range []string{"unset", "off"} {
		t.Run(mode, func(t *testing.T) {
			if mode != "unset" {
				setClaudeMode(t, srv, mode)
			}
			known := claudeLogin(t, srv, claudeEmail, true)
			unknown := claudeLogin(t, srv, "new@example.com", true)
			requireClaudeDisabled(t, known)
			requireClaudeDisabled(t, unknown)
			if !bytes.Equal(known.Body.Bytes(), unknown.Body.Bytes()) {
				t.Error("disabled response reveals whether the account exists")
			}
			if user, err := srv.store.GetUserByEmail("new@example.com"); err != nil || user != nil {
				t.Fatalf("expected no new account, lookup error %v", err)
			}
		})
	}
}

func TestOAuthLink_Claude_RefusedWhenOff(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	bootstrapFirstUser(t, srv, claudeEmail, "Member")
	srv.SetCloudMode(oauthProviderTestSecret)
	setClaudeMode(t, srv, "off")
	known := claudeLink(t, srv, claudeEmail)
	unknown := claudeLink(t, srv, "new@example.com")
	requireClaudeDisabled(t, known)
	requireClaudeDisabled(t, unknown)
	if !bytes.Equal(known.Body.Bytes(), unknown.Body.Bytes()) {
		t.Error("disabled link response reveals whether the account exists")
	}
	user, err := srv.store.GetUserByEmail(claudeEmail)
	if err != nil || user == nil || user.HasOAuthProvider("claude") || oauthIdentityRows(t, srv, "claude", "claude-member") != 0 {
		t.Fatalf("expected no Claude link, lookup error %v", err)
	}
}

func TestOAuthUnlink_Claude_AllowedWhenOff(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	token := bootstrapFirstUser(t, srv, claudeEmail, "Member")
	srv.SetCloudMode(oauthProviderTestSecret)
	setClaudeMode(t, srv, "on")
	if rr := claudeLink(t, srv, claudeEmail); rr.Code != http.StatusOK {
		t.Fatalf("link returned %d", rr.Code)
	}
	setClaudeMode(t, srv, "off")
	rr := doRequestWithCookie(srv, "POST", "/api/v1/auth/oauth-unlink", map[string]string{"provider": "claude"}, token)
	if rr.Code != http.StatusOK || oauthIdentityRows(t, srv, "claude", "claude-member") != 0 {
		t.Fatalf("expected unlink to remove the binding, got %d", rr.Code)
	}
}

func TestOAuthLink_Claude_EmailMismatchRefused(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	bootstrapFirstUser(t, srv, claudeEmail, "Member")
	srv.SetCloudMode(oauthProviderTestSecret)
	setClaudeMode(t, srv, "on")
	// The server requires an account at the verified address supplied for linking.
	rr := claudeLink(t, srv, "other@example.com")
	if rr.Code != http.StatusNotFound || errorCode(t, rr) != "not_found" || oauthIdentityRows(t, srv, "claude", "claude-member") != 0 {
		t.Fatalf("expected an unknown address to be refused without linking, got %d", rr.Code)
	}
}

func TestOAuthLogin_Claude_UnverifiedRefused(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	srv.SetCloudMode(oauthProviderTestSecret)
	setClaudeMode(t, srv, "on")
	rr := claudeLogin(t, srv, claudeEmail, false)
	if rr.Code != http.StatusForbidden || errorCode(t, rr) != "oauth_email_unverified" {
		t.Fatalf("expected 403 oauth_email_unverified, got %d", rr.Code)
	}
	if user, err := srv.store.GetUserByEmail(claudeEmail); err != nil || user != nil {
		t.Fatalf("expected no new account, lookup error %v", err)
	}
}

func TestAdminSettings_ClaudeSignIn(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	token := bootstrapFirstUser(t, srv, claudeEmail, "Admin")
	srv.SetCloudMode(oauthProviderTestSecret)
	const path = "/api/v1/admin/settings"
	checkMode := func(want string) {
		t.Helper()
		rr := doRequestWithCookie(srv, "GET", path, nil, token)
		var settings map[string]string
		parseJSON(t, rr, &settings)
		if rr.Code != http.StatusOK || settings["claude_signin"] != want {
			t.Errorf("GET returned %d, claude_signin = %q, want %q", rr.Code, settings["claude_signin"], want)
		}
	}
	checkMode("off")
	for _, patch := range []map[string]any{
		{"claude_signin": "maybe"},
		{"claude_signin": "maybe", "platform_name": "Changed"},
		{"claude_signin": true},
	} {
		rr := doRequestWithCookie(srv, "PATCH", path, patch, token)
		if rr.Code != http.StatusBadRequest || errorCode(t, rr) != "validation_error" {
			t.Errorf("invalid PATCH %v returned %d, want 400 validation_error", patch, rr.Code)
		}
		if count(t, srv, "SELECT COUNT(*) FROM platform_settings WHERE key IN ('claude_signin', 'platform_name')") != 0 {
			t.Fatal("invalid PATCH stored settings")
		}
	}
	rr := doRequestWithCookie(srv, "PATCH", path, map[string]string{"claude_signin": "on"}, token)
	if rr.Code != http.StatusOK {
		t.Fatalf("PATCH returned %d", rr.Code)
	}
	checkMode("on")
}

func TestSession_ClaudeSignIn(t *testing.T) {
	t.Parallel()
	checkMode := func(srv *Server, stored, want string) {
		t.Helper()
		setClaudeMode(t, srv, stored)
		rr := doRequest(srv, "GET", "/api/v1/auth/session", nil)
		var session map[string]any
		parseJSON(t, rr, &session)
		if rr.Code != http.StatusOK || session["claude_signin"] != want {
			t.Errorf("stored %q, session claude_signin = %v, want %q", stored, session["claude_signin"], want)
		}
	}
	srv := testServer(t)
	checkMode(srv, "on", "off")
	bootstrapFirstUser(t, srv, claudeEmail, "Member")
	checkMode(srv, "on", "off")
	srv.SetCloudMode(oauthProviderTestSecret)
	checkMode(srv, "preview", "preview")
	checkMode(srv, "yes", "off")
}

func TestClaudeOnlyAccount_CanSetPassword(t *testing.T) {
	t.Parallel()
	srv, mails := newCloudEmailServer(t)
	srv.SetCloudMode(oauthProviderTestSecret)
	setClaudeMode(t, srv, "on")
	rr := claudeLogin(t, srv, claudeEmail, true)
	if rr.Code != http.StatusOK {
		t.Fatalf("Claude sign-in returned %d", rr.Code)
	}
	var login struct{ Token string }
	parseJSON(t, rr, &login)
	rr = doRequestWithCookie(srv, "GET", "/api/v1/auth/me", nil, login.Token)
	var profile map[string]any
	parseJSON(t, rr, &profile)
	if profile["password_set"] != false {
		t.Fatal("expected password_set=false before reset")
	}
	rr = doRequest(srv, "POST", "/api/v1/auth/forgot-password", map[string]string{"email": claudeEmail})
	if rr.Code != http.StatusOK {
		t.Fatalf("forgot-password returned %d", rr.Code)
	}
	mail := waitMail(t, mails)
	token := regexp.MustCompile(`padres_[0-9a-f]{64}`).FindString(mail.body)
	if mail.to != claudeEmail || token == "" {
		t.Fatal("expected a password reset link for the Claude account")
	}
	const password = "new-passphrase-for-testing-5198"
	rr = doRequest(srv, "POST", "/api/v1/auth/reset-password", map[string]string{"token": token, "password": password})
	if rr.Code != http.StatusOK {
		t.Fatalf("reset-password returned %d", rr.Code)
	}
	rr = doRequest(srv, "POST", "/api/v1/auth/login", map[string]string{"email": claudeEmail, "password": password})
	if rr.Code != http.StatusOK || !setsSessionCookie(srv, rr) {
		t.Fatalf("expected password sign-in after reset, got %d", rr.Code)
	}
}

func TestOAuthPendingLink_Claude_DisabledBeforeCompletion(t *testing.T) {
	t.Parallel()
	e := newPL4745(t)
	user := e.account(t, claudeEmail)
	setClaudeMode(t, e.srv, "preview")
	token := e.refuse(t, "claude", claudeEmail, "claude-member", true)
	if token == "" {
		t.Fatal("expected a pending link in preview")
	}
	setClaudeMode(t, e.srv, "off")
	peek := e.browser("GET", "/api/v1/auth/pending-link", nil, token)
	if peek.Body.String() != "{\"pending\":false}\n" {
		t.Error("still offering to link a disabled provider")
	}
	reply := pl4745Read(t, e.login(t, claudeEmail, token, pl4745Yes))
	pl4745WantNotLinked(t, reply.PendingLink, pendingLinkCodeIneligible)
	if e.linked(t, user.ID, "claude") {
		t.Error("password sign-in linked a disabled provider")
	}
}
