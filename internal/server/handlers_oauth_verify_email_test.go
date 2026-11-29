package server

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/config"
)

func verifyEmailAuthorizeQuery(t *testing.T, srv *Server, redirectURI string) url.Values {
	t.Helper()
	return url.Values{
		"client_id":             {registerTestClient(t, srv, redirectURI)},
		"response_type":         {"code"},
		"redirect_uri":          {redirectURI},
		"scope":                 {"pad:read"},
		"resource":              {testCanonicalAudience},
		"code_challenge":        {s256Challenge("verifier-the-quick-brown-fox-1234567890-abcdef-1234")},
		"code_challenge_method": {"S256"},
		"state":                 {"verify-email-state"},
	}
}

func assertVerifyEmailPage(t *testing.T, rr *httptest.ResponseRecorder, email string) string {
	t.Helper()
	if rr.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", rr.Code)
	}
	if got := rr.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/html") {
		t.Errorf("Content-Type = %q, want text/html", got)
	}
	if got := rr.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	body := rr.Body.String()
	for _, want := range []string{
		"Verify your email to continue",
		"Pad sent a verification link to <strong>" + html.EscapeString(email) + "</strong>. Open it, then ",
		"Resend link",
		`<p id="resend-status" role="status" aria-live="polite"></p>`,
		`data-email="` + html.EscapeString(email) + `"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
	if strings.Contains(body, "/oauth/authorize/decide") || strings.Contains(body, "<form") {
		t.Error("verification page must not offer consent")
	}
	nonce := regexp.MustCompile(`<script nonce="([^"]+)"`).FindStringSubmatch(body)
	if len(nonce) != 2 {
		t.Error("missing script nonce")
		return ""
	}
	nonce[1] = html.UnescapeString(nonce[1])
	csp := rr.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "'nonce-"+nonce[1]+"'") || !strings.Contains(csp, "script-src-attr 'none'") {
		t.Errorf("CSP does not authorize the script nonce or prohibit inline handlers: %q", csp)
	}
	return nonce[1]
}

func TestOAuthVerifyEmailAuthorizeUnverified(t *testing.T) {
	t.Parallel()
	srv, _ := oauthEnabledTestServer(t)
	const email = "oauth&unverified@ve.test"
	session := veOAuthUnverifiedSession(t, srv, email)
	q := verifyEmailAuthorizeQuery(t, srv, "https://app.test/cb")
	// Keep noncanonical ordering, duplicate values and encoding intact.
	rawQuery := "extra=a%20b&extra=%22%3C%26&" + q.Encode()
	rr := doAuthedRequest(srv, "GET", "/oauth/authorize?"+rawQuery, nil, session)
	nonce := assertVerifyEmailPage(t, rr, email)
	wantHref := `href="` + html.EscapeString("/oauth/authorize?"+rawQuery) + `"`
	if !strings.Contains(rr.Body.String(), wantHref) {
		t.Errorf("missing original Continue URL %s", wantHref)
	}
	if !strings.Contains(rr.Body.String(), "Open it, then press Continue.") {
		t.Error("authorize page must tell the user to press Continue")
	}
	var csrf string
	for _, cookie := range rr.Result().Cookies() {
		if cookie.Name == csrfCookieName(srv.secureCookies) {
			csrf = cookie.Value
		}
	}
	if csrf == "" || !strings.Contains(rr.Body.String(), `data-csrf="`+html.EscapeString(csrf)+`"`) {
		t.Error("page must pass its CSRF cookie value through a data attribute")
	}
	q.Del("scope")
	rawQuery = "extra=a%20b&" + q.Encode()
	rr = doAuthedRequest(srv, "GET", "/oauth/authorize?"+rawQuery, nil, session)
	if next := assertVerifyEmailPage(t, rr, email); nonce != "" && next == nonce {
		t.Error("CSP nonce was reused")
	}
	if !strings.Contains(rr.Body.String(), `href="`+html.EscapeString("/oauth/authorize?"+rawQuery)+`"`) {
		t.Error("defaulting the scope must not change the Continue query")
	}
	user, err := srv.store.GetUserByEmail(email)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.store.SetUserEmailVerified(user.ID); err != nil {
		t.Fatal(err)
	}
	rr = doAuthedRequest(srv, "GET", "/oauth/authorize?"+rawQuery, nil, session)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `action="/oauth/authorize/decide"`) {
		t.Errorf("Continue after verification must render consent: %d %s", rr.Code, rr.Body.String())
	}
}

func TestOAuthVerifyEmailDecideUnverified(t *testing.T) {
	t.Parallel()
	srv, _ := oauthEnabledTestServer(t)
	const email = "oauth-decide@ve.test"
	session := veOAuthUnverifiedSession(t, srv, email)
	form := verifyEmailAuthorizeQuery(t, srv, "https://app.test/cb")
	csrf := generateCSRFToken()
	form.Set("csrf_token", csrf)
	form.Set("decision", "approve")
	form.Set("capability_tier", "read")
	form.Set("workspace_access", "all")
	form.Set("connection_name", "Posted name must stay private")
	rr := postFormWithCookie(srv, "/oauth/authorize/decide", form, session, csrf)
	assertVerifyEmailPage(t, rr, email)
	body := rr.Body.String()
	if strings.Contains(body, `href="/oauth/authorize`) || strings.Contains(body, form.Get("connection_name")) {
		t.Error("decide must not offer Continue or echo the posted form")
	}
	if !strings.Contains(body, "Open it, then go back to the app and start the sign-in again.") {
		t.Error("missing sign-in restart instruction")
	}
	if strings.Contains(body, "press Continue") {
		t.Error("decide page has no Continue button, so its text must not mention one")
	}
	if !strings.Contains(body, `data-csrf="`+csrf+`"`) {
		t.Error("decide must reuse the CSRF cookie")
	}
	if location := rr.Header().Get("Location"); location != "" {
		t.Errorf("unexpected redirect: %q", location)
	}
	user, err := srv.store.GetUserByEmail(email)
	if err != nil {
		t.Fatal(err)
	}
	connections, err := srv.store.ListUserOAuthConnections(user.ID)
	if err != nil || len(connections) != 0 {
		t.Fatalf("connections = %v, err = %v", connections, err)
	}
	// The list excludes unexchanged grants, so also check the persisted rows.
	for query, arg := range map[string]string{
		"SELECT COUNT(*) FROM oauth_connections WHERE user_id = ?":           user.ID,
		"SELECT COUNT(*) FROM oauth_authorization_codes WHERE client_id = ?": form.Get("client_id"),
	} {
		var count int
		if err := srv.store.DB().QueryRow(srv.store.D().Rebind(query), arg).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Errorf("%s: got %d rows, want none", query, count)
		}
	}
}

func TestOAuthVerifyEmailVerifiedConsent(t *testing.T) {
	t.Parallel()
	srv, _ := oauthEnabledTestServer(t)
	_, session := loginTestUser(t, srv)
	q := verifyEmailAuthorizeQuery(t, srv, "https://app.test/cb")
	rr := doAuthedRequest(srv, "GET", "/oauth/authorize?"+q.Encode(), nil, session)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `action="/oauth/authorize/decide"`) {
		t.Errorf("verified user must see consent: %d %s", rr.Code, rr.Body.String())
	}
}

func TestOAuthVerifyEmailSelfHostConsent(t *testing.T) {
	t.Parallel()
	srv, _ := oauthEnabledTestServer(t)
	srv.cloudMode = false
	cfg := config.Config{URL: "https://example.com"}
	enabled := true
	srv.SetMCPConfig(cfg.ResolveMCPEndpoints(), &enabled)
	session := veOAuthUnverifiedSession(t, srv, "oauth-selfhost@ve.test")
	q := verifyEmailAuthorizeQuery(t, srv, "https://app.test/cb")
	rr := doAuthedRequest(srv, "GET", "/oauth/authorize?"+q.Encode(), nil, session)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `action="/oauth/authorize/decide"`) {
		t.Errorf("self-host user must see consent: %d %s", rr.Code, rr.Body.String())
	}
}

func TestOAuthVerifyEmailContinueRelative(t *testing.T) {
	t.Parallel()
	srv, _ := oauthEnabledTestServer(t)
	const email = "oauth-relative@ve.test"
	session := veOAuthUnverifiedSession(t, srv, email)
	q := verifyEmailAuthorizeQuery(t, srv, "https://evil.example/")
	rr := doAuthedRequest(srv, "GET", "/oauth/authorize?"+q.Encode(), nil, session)
	assertVerifyEmailPage(t, rr, email)
	body := rr.Body.String()
	if !strings.Contains(body, `href="/oauth/authorize?`) {
		t.Error("Continue must use a relative authorize URL")
	}
	if strings.Contains(body, `href="https:`) || strings.Contains(body, `href="//`) {
		t.Error("Continue must not use an external URL")
	}
}
