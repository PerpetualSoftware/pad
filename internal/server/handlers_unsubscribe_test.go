package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/email"
)

// TestUnsubscribe_SignedOut follows the link an invitation email carries
// through the router, with no credentials, on an instance that has a user
// (with none, RequireAuth lets everything through). The signed token decides,
// and opening the link changes nothing: only the button's POST opts out.
func TestUnsubscribe_SignedOut(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	bootstrapFirstUser(t, srv, "admin@example.com", "Admin")
	srv.SetEmailSender(email.NewSender("test-key", "from@example.com", "Pad", "https://pad.example.com"), "test-key")

	link := func(addr, secret string) string {
		return email.UnsubscribeURL("", addr, secret)
	}
	for _, tc := range []struct {
		name, method, addr, url string
		status                  int
		optedOut                bool
	}{
		{"open the link", http.MethodGet, "invitee@example.com", link("invitee@example.com", srv.unsubscribeSecret()), http.StatusOK, false},
		{"press the button", http.MethodPost, "invitee@example.com", link("invitee@example.com", srv.unsubscribeSecret()), http.StatusOK, true},
		{"open a wrong signature", http.MethodGet, "other@example.com", link("other@example.com", "not-the-secret"), http.StatusBadRequest, false},
		{"post a wrong signature", http.MethodPost, "other@example.com", link("other@example.com", "not-the-secret"), http.StatusBadRequest, false},
		{"no parameters", http.MethodGet, "nobody@example.com", "/api/v1/unsubscribe", http.StatusBadRequest, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rr := doRequest(srv, tc.method, tc.url, nil)
			if rr.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", rr.Code, tc.status, rr.Body.String())
			}
			if ct := rr.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
				t.Errorf("Content-Type = %q, want the HTML page", ct)
			}
			got, err := srv.store.IsEmailOptedOut(tc.addr)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.optedOut {
				t.Errorf("opted out = %v, want %v", got, tc.optedOut)
			}
		})
	}
}

// TestUnsubscribePage_EscapesUserInput confirms the rendered HTML
// doesn't contain raw attacker-controlled markup even when a malicious
// "email" string is fed to the data struct. Before TASK-657 we used
// fmt.Sprintf to inject the email directly into the page.
func TestUnsubscribePage_EscapesUserInput(t *testing.T) {
	t.Parallel()
	malicious := `"><script>alert('xss')</script>`
	rr := httptest.NewRecorder()
	renderUnsubPage(rr, 200, unsubData{
		Title:            "Unsubscribed",
		Message:          "You've been unsubscribed.",
		ShowEmailMessage: true,
		Email:            malicious,
	})

	body := rr.Body.String()
	if strings.Contains(body, "<script>") {
		t.Fatalf("unescaped <script> in response:\n%s", body)
	}
	// Confirm the escaped form IS present — i.e. the content was rendered,
	// just neutered.
	if !strings.Contains(body, "&lt;script&gt;") {
		t.Fatalf("expected escaped script marker in response:\n%s", body)
	}
}

// TestUnsubscribePage_SetsStrictCSP verifies the defense-in-depth
// headers are applied on every render path.
func TestUnsubscribePage_SetsStrictCSP(t *testing.T) {
	t.Parallel()
	rr := httptest.NewRecorder()
	renderUnsubPage(rr, 200, unsubData{Title: "x", Message: "x"})

	csp := rr.Header().Get("Content-Security-Policy")
	if csp == "" {
		t.Fatal("CSP header missing on unsubscribe response")
	}
	for _, want := range []string{
		"default-src 'none'",
		"script-src 'none'",
		"script-src-attr 'none'",
		"frame-ancestors 'none'",
	} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP missing directive %q; got: %s", want, csp)
		}
	}
	if rr.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("missing X-Content-Type-Options: nosniff")
	}
}
