package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

const (
	passkeyTestOrigin   = "https://pad.example.com"
	passkeyTestPassword = "correct-horse-battery-staple"
	passkeyTestSecret   = "JBSWY3DPEHPK3PXP"
)

func passkeyServer(t *testing.T) *Server {
	t.Helper()
	srv := testServer(t)
	srv.SetBaseURL(passkeyTestOrigin)
	return srv
}

// passkeyAccount is an account with TOTP on and a browser session signed in
// after it was turned on.
type passkeyAccount struct {
	srv  *Server
	user *models.User
	tok  string
}

func newPasskeyAccount(t *testing.T, srv *Server, email string) *passkeyAccount {
	t.Helper()
	user, err := srv.store.CreateUser(models.UserCreate{Email: email, Name: "Owner", Password: passkeyTestPassword, Role: "member"})
	if err != nil {
		t.Fatal(err)
	}
	a := &passkeyAccount{srv: srv, user: user}
	a.enableTOTP(t)
	a.tok = a.session(t)
	return a
}

// enableTOTP turns TOTP on, dated a few seconds back: a sign-in in the same
// second counts as before it.
func (a *passkeyAccount) enableTOTP(t *testing.T) {
	t.Helper()
	if err := a.srv.store.SetTOTPSecret(a.user.ID, passkeyTestSecret); err != nil {
		t.Fatal(err)
	}
	if err := a.srv.store.EnableTOTP(a.user.ID, passkeyTestSecret, ""); err != nil {
		t.Fatal(err)
	}
	passkeyExec(t, a.srv, `UPDATE users SET totp_enabled_at = ? WHERE id = ?`, passkeyAgo(10*time.Second), a.user.ID)
}

func (a *passkeyAccount) session(t *testing.T) string {
	t.Helper()
	tok, err := a.srv.store.CreateSession(a.user.ID, "web", "192.0.2.1", "", webSessionTTL)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// signInToken is what a passed first factor hands out at address ip.
func (a *passkeyAccount) signInToken(t *testing.T, ip string) string {
	t.Helper()
	u, err := a.srv.store.GetUser(a.user.ID)
	if err != nil {
		t.Fatal(err)
	}
	return generateTwoFAChallengeAt(u.ID, ip, u.CredentialEpoch, a.srv.twoFAChallengeSecret)
}

func (a *passkeyAccount) do(method, path string, body any) *httptest.ResponseRecorder {
	return doRequestWithCookie(a.srv, method, "/api/v1/auth"+path, body, a.tok)
}

// add adds the device's passkey through the API.
func (a *passkeyAccount) add(t *testing.T, d *passkeyDevice) passkeyJSON {
	t.Helper()
	options := passkeyOptions(t, a.do("POST", "/passkeys/options", map[string]any{}))
	rr := a.do("POST", "/passkeys", map[string]any{"credential": d.create(t, options), "name": "Chrome on macOS"})
	if rr.Code != http.StatusCreated {
		t.Fatalf("add passkey: %d %s", rr.Code, rr.Body.String())
	}
	var p passkeyJSON
	parseJSON(t, rr, &p)
	if !p.Usable || p.RPID != d.rpID {
		t.Fatalf("added passkey: %+v", p)
	}
	return p
}

// stepUp answers a fresh step-up prompt with the device.
func (a *passkeyAccount) stepUp(t *testing.T, d *passkeyDevice) *httptest.ResponseRecorder {
	t.Helper()
	options := passkeyOptions(t, a.do("POST", "/passkeys/verify-options", map[string]any{"purpose": "step_up"}))
	return a.do("POST", "/step-up/verify", map[string]any{"passkey": d.get(t, options)})
}

func passkeyOptions(t *testing.T, rr *httptest.ResponseRecorder) json.RawMessage {
	t.Helper()
	var out struct {
		Options json.RawMessage `json:"options"`
	}
	parseJSON(t, rr, &out)
	if rr.Code != http.StatusOK || out.Options == nil {
		t.Fatalf("no options: %d %s", rr.Code, rr.Body.String())
	}
	return out.Options
}

func passkeyLoginOptions(t *testing.T, srv *Server, token, ip string) json.RawMessage {
	t.Helper()
	return passkeyOptions(t, doRequestFromRemoteAddr(srv, "POST", "/api/v1/auth/2fa/passkey-options", map[string]any{"challenge_token": token}, ip+":1234"))
}

func passkeyLogin(srv *Server, token string, passkey any) *httptest.ResponseRecorder {
	return doRequest(srv, "POST", "/api/v1/auth/2fa/login-verify", map[string]any{"challenge_token": token, "passkey": passkey})
}

func passkeyAgo(d time.Duration) string { return time.Now().Add(-d).UTC().Format(time.RFC3339) }

func passkeyExec(t *testing.T, srv *Server, query string, args ...any) {
	t.Helper()
	if _, err := srv.store.DB().Exec(query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

// plantPasskey writes a passkey, an open prompt and a declined offer directly.
func plantPasskey(t *testing.T, srv *Server, userID string) {
	t.Helper()
	passkeyExec(t, srv, `INSERT INTO user_passkeys (id, user_id, rp_id, credential_id, public_key, name, created_at)
		VALUES (?, ?, 'pad.example.com', ?, 'a2V5', 'Planted', ?)`, "pk-"+userID, userID, "cred-"+userID, passkeyAgo(0))
	passkeyExec(t, srv, `INSERT INTO passkey_challenges (challenge_hash, user_id, purpose, bind_hash, session_data, credential_epoch, expires_at, created_at)
		VALUES (?, ?, 'register', 'bind', '{}', 0, ?, ?)`, "hash-"+userID, userID, passkeyAgo(-time.Minute), passkeyAgo(0))
	if err := srv.store.DeclinePasskeyOffer(userID); err != nil {
		t.Fatal(err)
	}
}

func TestPasskeySignIn(t *testing.T) {
	t.Parallel()
	srv := passkeyServer(t)
	a := newPasskeyAccount(t, srv, "signin@example.com")
	d := newPasskeyDevice(t)
	a.add(t, d)

	rr := doRequest(srv, "POST", "/api/v1/auth/login", map[string]string{"email": a.user.Email, "password": passkeyTestPassword})
	var login struct {
		ChallengeToken string `json:"challenge_token"`
	}
	parseJSON(t, rr, &login)
	if login.ChallengeToken == "" {
		t.Fatalf("login: %d %s", rr.Code, rr.Body.String())
	}

	// The server itself requires user verification, whatever the browser did.
	unverified := *d
	unverified.unverified = true
	rr = passkeyLogin(srv, login.ChallengeToken, unverified.get(t, passkeyLoginOptions(t, srv, login.ChallengeToken, "192.0.2.1")))
	task3867Want(t, rr, 401, "invalid_passkey")

	answer := d.get(t, passkeyLoginOptions(t, srv, login.ChallengeToken, "192.0.2.1"))
	// A code beside the passkey is refused before either is spent.
	rr = doRequest(srv, "POST", "/api/v1/auth/2fa/login-verify",
		map[string]any{"challenge_token": login.ChallengeToken, "passkey": answer, "code": validTOTPCode(t, passkeyTestSecret)})
	task3867Want(t, rr, 400, "validation_error")

	rr = passkeyLogin(srv, login.ChallengeToken, answer)
	task3867Want(t, rr, 200, "")
	var done struct {
		Token string `json:"token"`
	}
	parseJSON(t, rr, &done)
	if me := doRequestWithCookie(srv, "GET", "/api/v1/auth/me", nil, done.Token); me.Code != 200 {
		t.Fatalf("the new session does not work: %d", me.Code)
	}
	if n := count(t, srv, `SELECT COUNT(*) FROM activities WHERE action = 'login' AND user_id = ? AND metadata LIKE '%"2fa":"passkey"%'`, a.user.ID); n != 1 {
		t.Fatalf("sign-ins audited as passkey: %d, want 1", n)
	}

	task3867Want(t, passkeyLogin(srv, login.ChallengeToken, answer), 401, "invalid_passkey")
}

func TestPasskeyChallengeBinding(t *testing.T) {
	t.Parallel()
	srv := passkeyServer(t)
	a := newPasskeyAccount(t, srv, "bind-a@example.com")
	b := newPasskeyAccount(t, srv, "bind-b@example.com")
	d := newPasskeyDevice(t)
	a.add(t, d)
	b.add(t, newPasskeyDevice(t))
	token := a.signInToken(t, "192.0.2.1")
	sessions := count(t, srv, `SELECT COUNT(*) FROM sessions`)

	expired := passkeyLoginOptions(t, srv, token, "192.0.2.1")
	passkeyExec(t, srv, `UPDATE passkey_challenges SET expires_at = ?`, passkeyAgo(time.Second))
	var first string
	for what, options := range map[string]json.RawMessage{
		"another account":   passkeyLoginOptions(t, srv, b.signInToken(t, "192.0.2.1"), "192.0.2.1"),
		"another purpose":   passkeyOptions(t, a.do("POST", "/passkeys/verify-options", map[string]any{"purpose": "step_up"})),
		"another sign-in":   passkeyLoginOptions(t, srv, a.signInToken(t, "192.0.2.2"), "192.0.2.2"),
		"an expired prompt": expired,
	} {
		rr := passkeyLogin(srv, token, d.get(t, options))
		if rr.Code != 401 || errorCode(t, rr) != "invalid_passkey" {
			t.Errorf("%s: %d %s", what, rr.Code, rr.Body.String())
		}
		if first == "" {
			first = rr.Body.String()
		}
		if rr.Body.String() != first {
			t.Errorf("%s answers differently: %s vs %s", what, rr.Body.String(), first)
		}
	}
	if n := count(t, srv, `SELECT COUNT(*) FROM sessions`); n != sessions {
		t.Errorf("sessions %d, want %d", n, sessions)
	}

	// A step-up prompt belongs to the session that opened it.
	options := passkeyOptions(t, a.do("POST", "/passkeys/verify-options", map[string]any{"purpose": "step_up"}))
	other := *a
	other.tok = a.session(t)
	task3867Want(t, other.do("POST", "/step-up/verify", map[string]any{"passkey": d.get(t, options)}), 403, "invalid_passkey")
	task3867Want(t, a.do("POST", "/step-up/verify", map[string]any{"passkey": d.get(t, options)}), 200, "")
}

func TestPasskeyWrongOriginRefused(t *testing.T) {
	t.Parallel()
	srv := passkeyServer(t)
	a := newPasskeyAccount(t, srv, "origin@example.com")
	d := newPasskeyDevice(t)
	a.add(t, d)
	token := a.signInToken(t, "192.0.2.1")
	d.origin = "https://pad.example.com.evil.test"
	task3867Want(t, passkeyLogin(srv, token, d.get(t, passkeyLoginOptions(t, srv, token, "192.0.2.1"))), 401, "invalid_passkey")
}

func TestPasskeyAddNeedsFreshSecondFactor(t *testing.T) {
	t.Parallel()
	srv := passkeyServer(t)
	a := newPasskeyAccount(t, srv, "fresh@example.com")
	passkeyExec(t, srv, `UPDATE users SET totp_enabled_at = ? WHERE id = ?`, passkeyAgo(time.Hour), a.user.ID)
	try := func(tok string) *httptest.ResponseRecorder {
		return doRequestWithCookie(srv, "POST", "/api/v1/auth/passkeys/options", map[string]any{}, tok)
	}

	passkeyExec(t, srv, `UPDATE sessions SET signed_in_at = ?`, passkeyAgo(11*time.Minute))
	task3867Want(t, try(a.tok), 403, "step_up_required")

	passkeyExec(t, srv, `UPDATE sessions SET signed_in_at = ?, step_up_until = ?`, passkeyAgo(2*time.Hour), passkeyAgo(-5*time.Minute))
	task3867Want(t, try(a.tok), 403, "reauth_required")

	cli, err := srv.store.CreateSession(a.user.ID, "cli", "192.0.2.1", "", webSessionTTL)
	if err != nil {
		t.Fatal(err)
	}
	pat, err := srv.store.CreateAPIToken(a.user.ID, models.APITokenCreate{Name: "key"}, 30, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, bearer := range []string{cli, pat.Token} {
		task3867Want(t, doRequestWithBearer(srv, "POST", "/api/v1/auth/passkeys/options", bearer, map[string]any{}), 403, "session_required")
	}

	rr := doRequest(srv, "POST", "/api/v1/auth/2fa/login-verify",
		map[string]any{"challenge_token": a.signInToken(t, "192.0.2.1"), "code": validTOTPCode(t, passkeyTestSecret)})
	task3867Want(t, rr, 200, "")
	var login struct {
		Token string `json:"token"`
	}
	parseJSON(t, rr, &login)
	task3867Want(t, try(login.Token), 200, "")
}

func TestPasskeyAddRefusedAfterPasswordReset(t *testing.T) {
	t.Parallel()
	srv := passkeyServer(t)
	a := newPasskeyAccount(t, srv, "reset-add@example.com")
	options := passkeyOptions(t, a.do("POST", "/passkeys/options", map[string]any{}))
	before, err := srv.store.GetUser(a.user.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The password half of a reset, with the session still there: the epoch
	// alone refuses it.
	if _, err := srv.store.UpdateUser(a.user.ID, models.UserUpdate{Password: ptr("a-new-password-123")}); err != nil {
		t.Fatal(err)
	}
	task3867Want(t, a.do("POST", "/passkeys", map[string]any{"credential": newPasskeyDevice(t).create(t, options)}), 400, "invalid_passkey")

	// The session half: a current epoch with the session gone.
	info, err := srv.store.ValidateSession(a.tok)
	if err != nil || info == nil {
		t.Fatalf("session: %v", err)
	}
	if info.User.CredentialEpoch == before.CredentialEpoch {
		t.Fatal("the reset did not move the epoch")
	}
	if err := srv.store.DeleteUserSessions(a.user.ID); err != nil {
		t.Fatal(err)
	}
	_, err = srv.store.AddPasskey(store.Passkey{UserID: a.user.ID, RPID: "pad.example.com", CredentialID: "x", PublicKey: "x", Transports: "[]", Name: "x"}, info.ID, info.User.CredentialEpoch)
	if !errors.Is(err, store.ErrPasskeyRefused) {
		t.Errorf("a passkey for a deleted session: %v", err)
	}
	if n := count(t, srv, `SELECT COUNT(*) FROM user_passkeys`); n != 0 {
		t.Errorf("%d passkeys written", n)
	}
}

func TestPasskeySignInRefusedAfterPasswordReset(t *testing.T) {
	t.Parallel()
	srv := passkeyServer(t)
	a := newPasskeyAccount(t, srv, "reset-signin@example.com")
	d := newPasskeyDevice(t)
	a.add(t, d)
	token := a.signInToken(t, "192.0.2.1")
	options := passkeyLoginOptions(t, srv, token, "192.0.2.1")
	if _, err := srv.store.UpdateUser(a.user.ID, models.UserUpdate{Password: ptr("a-new-password-123")}); err != nil {
		t.Fatal(err)
	}
	sessions := count(t, srv, `SELECT COUNT(*) FROM sessions`)
	task3867Want(t, passkeyLogin(srv, token, d.get(t, options)), 401, "credentials_changed")
	if n := count(t, srv, `SELECT COUNT(*) FROM sessions`); n != sessions {
		t.Errorf("sessions %d, want %d", n, sessions)
	}
}

func TestTOTPDisableRemovesPasskeys(t *testing.T) {
	t.Parallel()
	srv := passkeyServer(t)
	a := newPasskeyAccount(t, srv, "disable@example.com")
	a.add(t, newPasskeyDevice(t))
	a.add(t, newPasskeyDevice(t))
	passkeyOptions(t, a.do("POST", "/passkeys/options", map[string]any{}))

	rr := a.do("POST", "/2fa/disable", map[string]any{"password": passkeyTestPassword, "code": validTOTPCode(t, passkeyTestSecret)})
	task3867Want(t, rr, 200, "")
	for _, table := range []string{"user_passkeys", "passkey_challenges"} {
		if n := count(t, srv, `SELECT COUNT(*) FROM `+table+` WHERE user_id = ?`, a.user.ID); n != 0 {
			t.Errorf("%s: %d rows left", table, n)
		}
	}
	a.enableTOTP(t)
	rr = doRequest(srv, "POST", "/api/v1/auth/2fa/passkey-options", map[string]any{"challenge_token": a.signInToken(t, "192.0.2.1")})
	if strings.TrimSpace(rr.Body.String()) != `{"available":false}` {
		t.Errorf("after turning TOTP back on: %d %s", rr.Code, rr.Body.String())
	}
}

func TestAccountClaimRemovesPasskeys(t *testing.T) {
	t.Parallel()
	f := newSquatFixture(t)
	plantPasskey(t, f.srv, f.squatter.ID)
	rr := doRequest(f.srv, "POST", "/api/v1/auth/verify-email/claim", map[string]string{"token": f.token})
	task3867Want(t, rr, 200, "")
	for _, table := range []string{"user_passkeys", "passkey_challenges"} {
		if n := count(t, f.srv, `SELECT COUNT(*) FROM `+table+` WHERE user_id = ?`, f.squatter.ID); n != 0 {
			t.Errorf("%s: %d rows left", table, n)
		}
	}
	if off, err := f.srv.store.PasskeyOfferDeclined(f.squatter.ID); err != nil || off {
		t.Errorf("the declined offer survived the claim: %v %v", off, err)
	}
}

func TestPasskeyStepUpAllowsKeyCreate(t *testing.T) {
	t.Parallel()
	srv := passkeyServer(t)
	a := newPasskeyAccount(t, srv, "stepup@example.com")
	d := newPasskeyDevice(t)
	a.add(t, d)
	passkeyExec(t, srv, `UPDATE users SET totp_enabled_at = ?, password_set = 0 WHERE id = ?`, passkeyAgo(time.Hour), a.user.ID)
	passkeyExec(t, srv, `UPDATE user_passkeys SET created_at = ?`, passkeyAgo(time.Minute))
	passkeyExec(t, srv, `UPDATE sessions SET signed_in_at = ?`, passkeyAgo(11*time.Minute))

	key := map[string]any{"name": "ci", "scopes": `["read"]`}
	task3867Want(t, a.do("POST", "/tokens", key), 403, "step_up_required")
	task3867Want(t, a.stepUp(t, d), 200, "")
	task3867Want(t, a.do("POST", "/tokens", key), 201, "")

	// Proof made for a step-up does not turn TOTP off. Proof made for that does.
	options := passkeyOptions(t, a.do("POST", "/passkeys/verify-options", map[string]any{"purpose": "step_up"}))
	task3867Want(t, a.do("POST", "/2fa/disable", map[string]any{"passkey": d.get(t, options)}), 403, "invalid_passkey")
	if !totpEnabled(t, srv, a.user.ID) {
		t.Fatal("a step-up proof turned TOTP off")
	}
	options = passkeyOptions(t, a.do("POST", "/passkeys/verify-options", map[string]any{"purpose": "totp_disable"}))
	answer := d.get(t, options)
	passkeyExec(t, srv, `UPDATE users SET password_set = 1 WHERE id = ?`, a.user.ID)
	task3867Want(t, a.do("POST", "/2fa/disable", map[string]any{"passkey": answer}), 400, "validation_error")
	passkeyExec(t, srv, `UPDATE users SET password_set = 0 WHERE id = ?`, a.user.ID)
	task3867Want(t, a.do("POST", "/2fa/disable", map[string]any{"passkey": answer}), 200, "")
}

func TestPasskeyOptionsRevealNothing(t *testing.T) {
	t.Parallel()
	srv := passkeyServer(t)
	a := newPasskeyAccount(t, srv, "nothing@example.com")
	a.add(t, newPasskeyDevice(t))
	// An expired token with a genuine signature.
	payload := fmt.Sprintf("%s|ip:192.0.2.1|%d|0", a.user.ID, time.Now().Add(-time.Minute).Unix())
	expired := passkeySignedToken(srv, payload)
	var first string
	for what, token := range map[string]string{
		"garbage":       "garbage",
		"expired":       expired,
		"wrong address": a.signInToken(t, "198.51.100.7"),
	} {
		rr := doRequest(srv, "POST", "/api/v1/auth/2fa/passkey-options", map[string]any{"challenge_token": token})
		task3867Want(t, rr, 401, "unauthorized")
		if first == "" {
			first = rr.Body.String()
		}
		if rr.Body.String() != first {
			t.Errorf("%s answers differently: %s vs %s", what, rr.Body.String(), first)
		}
	}
}

func TestPasskeyForeignIDIsNotFound(t *testing.T) {
	t.Parallel()
	srv := passkeyServer(t)
	a := newPasskeyAccount(t, srv, "mine@example.com")
	b := newPasskeyAccount(t, srv, "theirs@example.com")
	p := a.add(t, newPasskeyDevice(t))
	for _, method := range []string{"PATCH", "DELETE"} {
		foreign := b.do(method, "/passkeys/"+p.ID, map[string]any{"name": "Taken"})
		unknown := b.do(method, "/passkeys/no-such-id", map[string]any{"name": "Taken"})
		task3867Want(t, foreign, 404, "not_found")
		if foreign.Body.String() != unknown.Body.String() || unknown.Code != 404 {
			t.Errorf("%s: foreign %s, unknown %d %s", method, foreign.Body.String(), unknown.Code, unknown.Body.String())
		}
	}
	got, err := srv.store.ListPasskeys(a.user.ID)
	if err != nil || len(got) != 1 || got[0].Name != p.Name {
		t.Errorf("the passkey changed: %+v %v", got, err)
	}
	task3867Want(t, a.do("PATCH", "/passkeys/"+p.ID, map[string]any{"name": " Laptop "}), 200, "")
	task3867Want(t, a.do("DELETE", "/passkeys/"+p.ID, nil), 204, "")
}

func TestPasskeyCounter(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		synced      bool
		added, sent uint32
		status      int
	}{
		{"device-bound, going back", false, 5, 4, 403},
		{"device-bound, always 0", false, 0, 0, 200},
		{"synced, always 0", true, 0, 0, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := passkeyServer(t)
			a := newPasskeyAccount(t, srv, "counter@example.com")
			d := newPasskeyDevice(t)
			d.synced, d.count = tc.synced, tc.added
			a.add(t, d)
			d.count = tc.sent
			code := ""
			if tc.status != 200 {
				code = "invalid_passkey"
			}
			task3867Want(t, a.stepUp(t, d), tc.status, code)
			if n := count(t, srv, `SELECT sign_count FROM user_passkeys`); n != int(tc.added) {
				t.Errorf("stored count %d, want %d", n, tc.added)
			}
		})
	}
}

func TestPasskeyRelyingParty(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, base, override, id, origin string }{
		{"https name", "https://pad.example.com", "", "pad.example.com", "https://pad.example.com"},
		{"https name and port", "https://pad.example.com:8443", "", "pad.example.com", "https://pad.example.com:8443"},
		{"IP address", "https://192.0.2.10", "", "", ""},
		{"http name", "http://pad.example.com", "", "", ""},
		{"localhost", "http://localhost:7777", "", "localhost", "http://localhost:7777"},
		{"no base URL", "", "", "", ""},
		{"override, same host", "https://pad.example.com", "pad.example.com", "pad.example.com", "https://pad.example.com"},
		{"override, parent domain", "https://pad.example.com", "example.com", "example.com", "https://pad.example.com"},
		{"override, foreign name", "https://pad.example.com", "example.org", "", ""},
		{"override, part of a label", "https://pad.example.com", "ample.com", "", ""},
		{"override, public suffix", "https://pad.example.co.uk", "co.uk", "", ""},
	} {
		srv := &Server{}
		srv.SetPasskeyRPID(tc.override)
		srv.SetBaseURL(tc.base)
		var id, origin string
		if srv.passkeyRP != nil {
			id, origin = srv.passkeyRP.id, srv.passkeyRP.origin
		}
		if id != tc.id || origin != tc.origin {
			t.Errorf("%s: got %q at %q, want %q at %q", tc.name, id, origin, tc.id, tc.origin)
		}
	}
}

func TestCodeOnlyClientUnchanged(t *testing.T) {
	t.Parallel()
	srv := passkeyServer(t)
	a := newPasskeyAccount(t, srv, "codes@example.com")
	keys := func(rr *httptest.ResponseRecorder) []string {
		t.Helper()
		task3867Want(t, rr, 200, "")
		var body map[string]any
		parseJSON(t, rr, &body)
		return slices.Sorted(maps.Keys(body))
	}
	login := func() []string {
		t.Helper()
		return keys(doRequest(srv, "POST", "/api/v1/auth/login", map[string]string{"email": a.user.Email, "password": passkeyTestPassword}))
	}
	// An address of its own: the sign-in doors allow one address 5 tries a minute.
	verify := func(headers map[string]string) []string {
		t.Helper()
		passkeyExec(t, srv, `UPDATE users SET totp_last_step = NULL`)
		return keys(doRequestWithHeadersFromAddr(srv, "POST", "/api/v1/auth/2fa/login-verify",
			map[string]any{"challenge_token": a.signInToken(t, "192.0.2.9"), "code": validTOTPCode(t, passkeyTestSecret)}, headers, "192.0.2.9:1234"))
	}
	plain := []string{"token", "user"}
	before := login()
	if got := verify(map[string]string{"X-Pad-Client": "cli"}); !slices.Equal(got, plain) {
		t.Errorf("CLI sign-in answer: %v", got)
	}
	if got := verify(map[string]string{"User-Agent": "Mozilla/5.0 PadShell/1"}); !slices.Equal(got, plain) {
		t.Errorf("app sign-in answer: %v", got)
	}
	// Control: a browser is offered a passkey, until the account has one.
	if got := verify(nil); !slices.Contains(got, "passkey_offer") {
		t.Errorf("browser sign-in answer: %v", got)
	}
	a.add(t, newPasskeyDevice(t))
	if after := login(); !slices.Equal(after, before) {
		t.Errorf("login answer with a passkey: %v, without: %v", after, before)
	}
	if got := verify(nil); !slices.Equal(got, plain) {
		t.Errorf("code sign-in with a passkey on the account: %v", got)
	}
}

// passkeySignedToken signs payload as a sign-in token, as
// signTwoFAChallenge does, with any expiry.
func passkeySignedToken(srv *Server, payload string) string {
	encoded := base64.RawURLEncoding.EncodeToString([]byte(payload))
	mac := hmac.New(sha256.New, srv.twoFAChallengeSecret)
	mac.Write([]byte(encoded))
	return encoded + "." + b64url(mac.Sum(nil))
}
