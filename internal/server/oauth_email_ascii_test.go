package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// A provider-asserted address is checked against the ASCII email pattern as
// sent, before it is lowercased. strings.ToLower maps some non-ASCII runes to
// ASCII letters (U+212A KELVIN SIGN becomes "k"), so lowercasing first let a
// non-ASCII address pass the check as a different, ASCII one.

const kelvinKaren = "\u212Aaren@example.com" // lowercases to karen@example.com

func seedKaren(t *testing.T, srv *Server) {
	t.Helper()
	if rr := postOAuthLogin(t, srv, map[string]interface{}{
		"provider":       "google",
		"email":          "karen@example.com",
		"name":           "Karen",
		"email_verified": true,
		"subject":        "google-karen",
	}); rr.Code != http.StatusOK {
		t.Fatalf("seed google login: got %d: %s", rr.Code, rr.Body.String())
	}
}

func postOAuthLink(t *testing.T, srv *Server, body map[string]interface{}) *httptest.ResponseRecorder {
	t.Helper()
	body["cloud_secret"] = oauthProviderTestSecret
	req := cloudAdminReq(t, "POST", "/api/v1/auth/oauth-link", body,
		map[string]string{"X-Cloud-Secret": oauthProviderTestSecret})
	rr := httptest.NewRecorder()
	srv.ServeHTTP(rr, req)
	return rr
}

func TestOAuthLogin_NonASCIIEmailThatLowercasesToASCII_Refused(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	srv.SetCloudMode(oauthProviderTestSecret)
	seedKaren(t, srv)

	for _, provider := range []string{"google", "github"} {
		rr := postOAuthLogin(t, srv, map[string]interface{}{
			"provider":       provider,
			"email":          kelvinKaren,
			"email_verified": true,
			"subject":        provider + "-kelvin",
		})
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("%s oauth-login with %q: got %d, want 400: %s", provider, kelvinKaren, rr.Code, rr.Body.String())
		}
	}

	user, err := srv.store.GetUserByEmail("karen@example.com")
	if err != nil || user == nil {
		t.Fatalf("user lookup: %v", err)
	}
	if user.HasOAuthProvider("github") {
		t.Errorf("github linked to karen@example.com by a non-ASCII assertion: %q", user.OAuthProviders)
	}
}

func TestOAuthLink_NonASCIIEmailThatLowercasesToASCII_Refused(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	srv.SetCloudMode(oauthProviderTestSecret)
	seedKaren(t, srv)

	rr := postOAuthLink(t, srv, map[string]interface{}{
		"provider":       "apple",
		"email":          kelvinKaren,
		"email_verified": true,
		"subject":        "apple-kelvin",
	})
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("oauth-link with %q: got %d, want 400: %s", kelvinKaren, rr.Code, rr.Body.String())
	}

	user, err := srv.store.GetUserByEmail("karen@example.com")
	if err != nil || user == nil {
		t.Fatalf("user lookup: %v", err)
	}
	if user.HasOAuthProvider("apple") {
		t.Errorf("apple linked to karen@example.com by a non-ASCII assertion: %q", user.OAuthProviders)
	}
}

func TestOAuthLinkAndLogin_MixedCaseASCIIEmail_StillMatchesAccount(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	srv.SetCloudMode(oauthProviderTestSecret)
	seedKaren(t, srv)

	if rr := postOAuthLink(t, srv, map[string]interface{}{
		"provider":       "apple",
		"email":          "  Karen@Example.COM ",
		"email_verified": true,
		"subject":        "apple-karen",
	}); rr.Code != http.StatusOK {
		t.Fatalf("oauth-link with a mixed-case address: got %d, want 200: %s", rr.Code, rr.Body.String())
	}
	if rr := postOAuthLogin(t, srv, map[string]interface{}{
		"provider":       "apple",
		"email":          "KAREN@example.com",
		"email_verified": true,
		"subject":        "apple-karen",
	}); rr.Code != http.StatusOK {
		t.Fatalf("oauth-login with a mixed-case address: got %d, want 200: %s", rr.Code, rr.Body.String())
	}
}
