package server

import (
	"bytes"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func TestOAuthLogin_UnverifiedBoundSubject(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	srv.SetCloudMode(oauthProviderTestSecret)
	setClaudeMode(t, srv, "on")
	if rr := claudeLogin(t, srv, claudeEmail, true); rr.Code != http.StatusOK {
		t.Fatalf("initial sign-in returned %d", rr.Code)
	}
	id := mustUserID(t, srv, claudeEmail)
	if oauthIdentityRows(t, srv, "claude", "claude-member") != 1 {
		t.Fatal("initial sign-in did not bind the subject")
	}
	if count(t, srv, `SELECT COUNT(*) FROM activities WHERE action = ? AND metadata LIKE '%"email_verified"%'`, models.ActionOAuthLogin) != 0 {
		t.Error("verified sign-in included the unverified email marker")
	}

	rr := claudeLogin(t, srv, claudeEmail, false)
	if rr.Code != http.StatusOK {
		t.Fatalf("returning sign-in returned %d, want 200", rr.Code)
	}
	var result struct {
		Token   string `json:"token"`
		NewUser *bool  `json:"new_user"`
	}
	parseJSON(t, rr, &result)
	if result.NewUser == nil || *result.NewUser || result.Token == "" {
		t.Fatal("expected a returning user with a session token")
	}
	var metadata string
	if err := srv.store.DB().QueryRow(`SELECT metadata FROM activities WHERE action = ? AND user_id = ? AND metadata LIKE '%"new_user":"false"%'`,
		models.ActionOAuthLogin, id).Scan(&metadata); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(filterAdminActivityMetadata(models.ActionOAuthLogin, metadata), `"email_verified":"false"`) {
		t.Error("missing unverified email marker in the sign-in audit log")
	}
}

func TestOAuthLogin_UnverifiedRefusal(t *testing.T) {
	t.Parallel()
	const email = "account@example.com"
	const subject = "google-account"
	var firstBody []byte
	for _, state := range []string{
		"no account", "unlinked", "unverified account", "other owner",
		"other subject", "legacy link", "bound unverified account",
	} {
		t.Run(state, func(t *testing.T) {
			srv := testServer(t)
			srv.SetCloudMode(oauthProviderTestSecret)
			link := func(id, sub string) {
				t.Helper()
				if err := srv.store.LinkOAuthProvider(id, "google", sub); err != nil {
					t.Fatal(err)
				}
			}
			switch state {
			case "no account":
			case "unverified account":
				mkUnverifiedUser(t, srv, email)
			case "bound unverified account":
				link(mkUnverifiedUser(t, srv, email).ID, subject)
			default:
				user, err := srv.store.CreateOAuthUser(email, "Account", "")
				if err != nil {
					t.Fatal(err)
				}
				switch state {
				case "other owner":
					other, _ := loginTestUser(t, srv)
					link(other.ID, subject)
				case "other subject":
					link(user.ID, "google-other")
				case "legacy link":
					link(user.ID, "")
				}
			}

			rr := postOAuthLogin(t, srv, map[string]any{
				"provider": "google", "email": email, "subject": subject,
				"email_verified": false, "pending_link": true,
			})
			if rr.Code != http.StatusForbidden || errorCode(t, rr) != "oauth_email_unverified" {
				t.Errorf("got %d %s, want 403 oauth_email_unverified", rr.Code, errorCode(t, rr))
			}
			if firstBody == nil {
				firstBody = rr.Body.Bytes()
			} else if !bytes.Equal(firstBody, rr.Body.Bytes()) {
				t.Error("refusal reveals account state")
			}
			if state == "no account" {
				if user, err := srv.store.GetUserByEmail(email); err != nil || user != nil {
					t.Errorf("expected no account, lookup error %v", err)
				}
			}
			if (state == "no account" || state == "legacy link") && oauthIdentityRows(t, srv, "google", subject) != 0 {
				t.Error("refused sign-in bound a subject")
			}
			if count(t, srv, "SELECT COUNT(*) FROM oauth_pending_links") != 0 {
				t.Error("refused sign-in issued a pending link")
			}
		})
	}
}

func TestOAuthLogin_UnverifiedNeverClaims(t *testing.T) {
	f := newSocialSquat(t)
	rr := postOAuthLogin(t, f.srv, map[string]any{
		"provider": "google", "email": f.squatter.Email, "subject": "google-account", "email_verified": false,
	})
	if rr.Code != http.StatusForbidden || errorCode(t, rr) != "oauth_email_unverified" {
		t.Errorf("got %d, want 403 oauth_email_unverified", rr.Code)
	}
	u, err := f.srv.store.GetUser(f.squatter.ID)
	if err != nil || u == nil || u.IsEmailVerified() || u.HasOAuthProvider("google") {
		t.Fatalf("expected an unverified account without Google, lookup error %v", err)
	}
}

func TestOAuthLogin_UnverifiedRequires2FA(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	srv.SetCloudMode(oauthProviderTestSecret)
	const email = "totp@example.com"
	id, _ := linkedTOTPUser(t, srv, email, true)
	body := oauthLoginBody(email)
	if err := srv.store.BindOAuthIdentity(id, "github", body["subject"].(string)); err != nil {
		t.Fatal(err)
	}
	body["email_verified"] = false
	rr := postOAuthLogin(t, srv, body)
	if rr.Code != http.StatusForbidden || errorCode(t, rr) != "two_factor_required" || setsSessionCookie(srv, rr) {
		t.Fatalf("got %d, want a 2FA challenge without a session", rr.Code)
	}
}

func TestOAuthLink_UnverifiedFreshWebSession(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	token := bootstrapFirstUser(t, srv, claudeEmail, "Member")
	srv.SetCloudMode(oauthProviderTestSecret)
	setClaudeMode(t, srv, "on")
	rr := postOAuthLink(t, srv, map[string]any{
		"provider": "claude", "email": claudeEmail, "subject": "claude-member",
		"email_verified": false, "session_token": token,
	})
	if rr.Code != http.StatusOK || oauthIdentityRows(t, srv, "claude", "claude-member") != 1 {
		t.Fatalf("expected a successful link and binding, got %d", rr.Code)
	}
	if rr := claudeLogin(t, srv, claudeEmail, false); rr.Code != http.StatusOK {
		t.Fatalf("sign-in after link returned %d", rr.Code)
	}
}

func TestOAuthLink_UnverifiedRequiresProof(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	web := bootstrapFirstUser(t, srv, claudeEmail, "Member")
	id := mustUserID(t, srv, claudeEmail)
	_, other := loginTestUser(t, srv)
	cli, err := srv.store.CreateSession(id, "cli", "", "", webSessionTTL)
	if err != nil {
		t.Fatal(err)
	}
	webView := mustMintWebView(t, srv, web, false)
	// Give the WebView a fresh stamp to test its kind independently.
	if _, err := srv.store.DB().Exec(`UPDATE sessions SET signed_in_at = created_at WHERE kind = 'webview'`); err != nil {
		t.Fatal(err)
	}
	webWithStamp := func(stamp any) string {
		t.Helper()
		token := createTestWebSession(t, srv, id)
		info, err := srv.store.ValidateSession(token)
		if err != nil || info == nil {
			t.Fatalf("session lookup failed: %v", err)
		}
		if _, err := srv.store.DB().Exec(`UPDATE sessions SET signed_in_at = ? WHERE id = ?`, stamp, info.ID); err != nil {
			t.Fatal(err)
		}
		// The planted time must read back, or a stale or future case would
		// pass only because the stamp failed to parse.
		info, err = srv.store.ValidateSession(token)
		if err != nil || info == nil {
			t.Fatalf("session lookup failed: %v", err)
		}
		if (stamp == nil) != (info.SignInStamp == nil) {
			t.Fatalf("planted sign-in time %v read back as %v", stamp, info.SignInStamp)
		}
		return token
	}
	srv.SetCloudMode(oauthProviderTestSecret)
	setClaudeMode(t, srv, "on")
	const subject = "claude-member"
	for _, tc := range []struct {
		name, subject, token string
	}{
		{"missing subject", "", web},
		{"no token", subject, ""},
		{"unknown token", subject, "unknown-session"},
		{"other account", subject, other},
		{"CLI", subject, cli},
		{"WebView", subject, webView},
		{"stale", subject, webWithStamp(time.Now().UTC().Add(-11 * time.Minute).Format(time.RFC3339))},
		{"future", subject, webWithStamp(time.Now().UTC().Add(time.Minute).Format(time.RFC3339))},
		{"missing stamp", subject, webWithStamp(nil)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := map[string]any{
				"provider": "claude", "email": claudeEmail, "subject": tc.subject, "email_verified": false,
			}
			if tc.token != "" {
				body["session_token"] = tc.token
			}
			rr := postOAuthLink(t, srv, body)
			if tc.token != "" && strings.Contains(rr.Body.String(), tc.token) {
				t.Fatal("response disclosed the session token")
			}
			status, code := http.StatusForbidden, "reauth_required"
			if tc.subject == "" {
				status, code = http.StatusBadRequest, "oauth_subject_required"
			}
			if rr.Code != status || errorCode(t, rr) != code {
				t.Errorf("got %d %s, want %d %s", rr.Code, errorCode(t, rr), status, code)
			}
			user, err := srv.store.GetUser(id)
			if err != nil || user == nil || user.HasOAuthProvider("claude") || oauthIdentityRows(t, srv, "claude", subject) != 0 {
				t.Fatalf("expected no link or binding, lookup error %v", err)
			}
		})
	}
}

func TestOAuthLink_VerifiedIgnoresSessionToken(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"absent", "invalid"} {
		t.Run(name, func(t *testing.T) {
			srv := testServer(t)
			bootstrapFirstUser(t, srv, claudeEmail, "Member")
			srv.SetCloudMode(oauthProviderTestSecret)
			setClaudeMode(t, srv, "on")
			body := map[string]any{"provider": "claude", "email": claudeEmail, "subject": "claude-member", "email_verified": true}
			if name == "invalid" {
				body["session_token"] = "unknown-session"
			}
			if rr := postOAuthLink(t, srv, body); rr.Code != http.StatusOK {
				t.Fatalf("verified link returned %d", rr.Code)
			}
		})
	}
}
