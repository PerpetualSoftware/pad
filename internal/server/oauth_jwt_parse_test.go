package server

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// No request reaches go-jose's JWT parser (TASK-5124). fosite parses an OIDC
// request object on the authorize endpoint unless the client is no
// OpenIDConnectClient, which it checks first. The govulncheck exceptions in
// scripts/accepted-advisories-go.txt rest on this refusal and on the one for
// client assertions (bug4644_oauth_form_cap_test.go: token, revoke and
// introspect).
func TestOAuthAuthorize_RefusesARequestObject(t *testing.T) {
	t.Parallel()
	srv := appOAuthServer(t, true)
	clients := map[string]string{
		"public client":  registerTestClient(t, srv, "https://app.test/cb"),
		"install client": newTestInstall(t, srv, "inst-request-object").clientID,
	}
	authorize := func(clientID string, extra url.Values) string {
		q := url.Values{
			"client_id":     {clientID},
			"response_type": {"code"},
			"redirect_uri":  {"https://app.test/cb"},
			// fosite looks at the two parameters only when openid is asked for.
			"scope":                 {"openid pad:read"},
			"code_challenge":        {s256Challenge("verifier-request-object-quick-brown-fox-0123456789")},
			"code_challenge_method": {"S256"},
			"resource":              {testCanonicalAudience},
			"state":                 {"request-object-state"},
		}
		for k, v := range extra {
			q[k] = v
		}
		req := httptest.NewRequest("GET", "/oauth/authorize?"+q.Encode(), nil)
		req.RemoteAddr = "192.0.2.1:1234"
		rr := httptest.NewRecorder()
		srv.ServeHTTP(rr, req)
		return rr.Header().Get("Location") + " " + rr.Body.String()
	}
	for name, clientID := range clients {
		for param, want := range map[string]string{
			"request":     "request_not_supported",
			"request_uri": "request_uri_not_supported",
		} {
			value := "eyJhbGciOiJub25lIn0.e30."
			if param == "request_uri" {
				value = "https://app.test/request.jwt"
			}
			if got := authorize(clientID, url.Values{param: {value}}); !strings.Contains(got, want) {
				t.Errorf("%s with %s: want %s, got %.400s", name, param, want, got)
			}
		}
		// The refusal is about the parameter, not the request around it.
		if got := authorize(clientID, nil); strings.Contains(got, "not_supported") {
			t.Errorf("%s without a request object: %.400s", name, got)
		}
	}
}
