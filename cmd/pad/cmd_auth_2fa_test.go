package main

// TASK-403: `pad auth 2fa setup|disable`, driven against a real server (the
// store, handlers and TOTP check are the production ones) through an
// httptest listener, so every branch below is the server's real answer.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"

	"github.com/PerpetualSoftware/pad/internal/cli"
	"github.com/PerpetualSoftware/pad/internal/config"
	"github.com/PerpetualSoftware/pad/internal/email"
	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/server"
	"github.com/PerpetualSoftware/pad/internal/store"
	"github.com/PerpetualSoftware/pad/internal/store/storetest"
)

const twoFAPassword = "correct-horse-battery-staple"

type twoFAFixture struct {
	srv        *server.Server
	store      *store.Store
	url        string
	httpClient *http.Client
}

func newTwoFAFixture(t *testing.T) *twoFAFixture {
	t.Helper()
	s := storetest.NewSQLite(t)
	srv := server.New(s)
	t.Cleanup(srv.Stop)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return &twoFAFixture{srv: srv, store: s, url: ts.URL, httpClient: ts.Client()}
}

// session returns a CLI client signed in as user with a fresh session.
func (f *twoFAFixture) session(t *testing.T, user *models.User) (*cli.Client, string) {
	t.Helper()
	tok, err := f.store.CreateSession(user.ID, "cli-test", "127.0.0.1", "", time.Hour)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	return f.clientWith(tok), tok
}

func (f *twoFAFixture) clientWith(token string) *cli.Client {
	c := cli.NewClientFromURL(f.url)
	c.SetHTTPClient(f.httpClient)
	c.SetAuthToken(token)
	return c
}

func (f *twoFAFixture) passwordUser(t *testing.T, email string) *models.User {
	t.Helper()
	u, err := f.store.CreateUser(models.UserCreate{Email: email, Name: "Pw User", Password: twoFAPassword})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	return u
}

func (f *twoFAFixture) oauthUser(t *testing.T, email string) *models.User {
	t.Helper()
	u, err := f.store.CreateOAuthUser(email, "OAuth Only", "")
	if err != nil {
		t.Fatalf("CreateOAuthUser: %v", err)
	}
	if u.HasPassword() {
		t.Fatal("fixture: an OAuth user must have no password")
	}
	return u
}

func (f *twoFAFixture) totpEnabled(t *testing.T, id string) bool {
	t.Helper()
	u, err := f.store.GetUser(id)
	if err != nil || u == nil {
		t.Fatalf("GetUser: %v", err)
	}
	return u.TOTPEnabled
}

var secretLine = regexp.MustCompile(`(?m)^  ([A-Z2-7]{16,})$`)

// enable runs setup with a code computed from the secret it printed, so the
// test types what a user would read off the app.
func enable(t *testing.T, client *cli.Client) (secret string, codes []string, out string) {
	t.Helper()
	pr, pw := ioPipe()
	var buf bytes.Buffer
	w := &codeTypingWriter{buf: &buf, pw: pw}
	err := runTwoFactorSetup(client, bufio.NewReader(pr), w)
	if err != nil {
		t.Fatalf("setup: %v\n%s", err, buf.String())
	}
	out = buf.String()
	m := secretLine.FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("setup printed no secret:\n%s", out)
	}
	return m[1], recoveryCodesIn(out), out
}

func recoveryCodesIn(out string) []string {
	_, after, ok := strings.Cut(out, "store them somewhere safe.")
	if !ok {
		return nil
	}
	var codes []string
	for _, l := range strings.Split(after, "\n") {
		if c := strings.TrimSpace(l); c != "" {
			codes = append(codes, c)
		}
	}
	return codes
}

func TestTASK403_SetupEnablesAndShowsRecoveryCodesOnce(t *testing.T) {
	f := newTwoFAFixture(t)
	u := f.passwordUser(t, "setup@example.com")
	client, _ := f.session(t, u)

	secret, codes, out := enable(t, client)
	if !f.totpEnabled(t, u.ID) {
		t.Fatal("2FA is not enabled after setup")
	}
	if !strings.Contains(out, "otpauth://totp/") {
		t.Fatalf("no otpauth URI in the output:\n%s", out)
	}
	if len(codes) == 0 {
		t.Fatalf("no recovery codes printed:\n%s", out)
	}
	for _, c := range codes {
		if n := strings.Count(out, c); n != 1 {
			t.Fatalf("recovery code %q printed %d times, want once", c, n)
		}
	}
	// The secret appears in the URI and on its own line, and nowhere else.
	if n := strings.Count(out, secret); n != 2 {
		t.Fatalf("secret printed %d times, want 2 (the URI and the manual line):\n%s", n, out)
	}
}

func TestTASK403_SetupRetriesAWrongCode(t *testing.T) {
	f := newTwoFAFixture(t)
	u := f.passwordUser(t, "retry@example.com")
	client, _ := f.session(t, u)

	pr, pw := ioPipe()
	var buf bytes.Buffer
	w := &codeTypingWriter{buf: &buf, pw: pw, wrongFirst: 1}
	if err := runTwoFactorSetup(client, bufio.NewReader(pr), w); err != nil {
		t.Fatalf("setup: %v\n%s", err, buf.String())
	}
	if !strings.Contains(buf.String(), "That code didn't match") {
		t.Fatalf("no retry prompt after a wrong code:\n%s", buf.String())
	}
	if !f.totpEnabled(t, u.ID) {
		t.Fatal("the right code on the second try did not enable 2FA")
	}
}

func TestTASK403_SetupGivesUpAfterThreeWrongCodesWithoutLeakingTheSecret(t *testing.T) {
	f := newTwoFAFixture(t)
	u := f.passwordUser(t, "giveup@example.com")
	client, _ := f.session(t, u)

	pr, pw := ioPipe()
	var buf bytes.Buffer
	w := &codeTypingWriter{buf: &buf, pw: pw, wrongFirst: maxTOTPVerifyAttempts}
	err := runTwoFactorSetup(client, bufio.NewReader(pr), w)
	if err == nil || !strings.Contains(err.Error(), "still off") {
		t.Fatalf("err = %v, want a refusal saying 2FA is still off", err)
	}
	if f.totpEnabled(t, u.ID) {
		t.Fatal("2FA was enabled by wrong codes")
	}
	m := secretLine.FindStringSubmatch(buf.String())
	if m == nil {
		t.Fatal("no secret displayed")
	}
	if strings.Contains(err.Error(), m[1]) {
		t.Fatal("the error message carries the TOTP secret")
	}
}

func TestTASK403_SetupEmptyCodeLeavesItOff(t *testing.T) {
	f := newTwoFAFixture(t)
	u := f.passwordUser(t, "empty@example.com")
	client, _ := f.session(t, u)
	var out bytes.Buffer
	err := runTwoFactorSetup(client, bufio.NewReader(strings.NewReader(twoFAPassword+"\n\n")), &out)
	if err == nil || !strings.Contains(err.Error(), "still off") {
		t.Fatalf("err = %v, want 'still off'", err)
	}
	if f.totpEnabled(t, u.ID) {
		t.Fatal("2FA enabled with no code")
	}
}

func TestTASK403_SetupWhenAlreadyOnRefusesAndKeepsTheSecret(t *testing.T) {
	f := newTwoFAFixture(t)
	u := f.passwordUser(t, "already@example.com")
	client, _ := f.session(t, u)
	enable(t, client)
	before, _ := f.store.TOTPSecretForVerify(u.ID)

	var out bytes.Buffer
	err := runTwoFactorSetup(client, bufio.NewReader(strings.NewReader("")), &out)
	if err == nil || !strings.Contains(err.Error(), "already on") {
		t.Fatalf("err = %v, want 'already on'", err)
	}
	if strings.Contains(out.String(), "otpauth://") {
		t.Fatalf("a new secret was shown for an account that has 2FA on:\n%s", out.String())
	}
	after, _ := f.store.TOTPSecretForVerify(u.ID)
	if after != before || after == "" {
		t.Fatal("the stored secret changed")
	}
}

func TestTASK403_APITokenIsToldToSignIn(t *testing.T) {
	f := newTwoFAFixture(t)
	u := f.passwordUser(t, "pat@example.com")
	tok, err := f.store.CreateAPIToken(u.ID, models.APITokenCreate{Name: "t"}, 30, 0)
	if err != nil {
		t.Fatalf("CreateAPIToken: %v", err)
	}
	var out bytes.Buffer
	err = runTwoFactorSetup(f.clientWith(tok.Token), bufio.NewReader(strings.NewReader("")), &out)
	if err == nil || !strings.Contains(err.Error(), "pad auth login") {
		t.Fatalf("err = %v, want the sign-in hint", err)
	}
}

func TestTASK403_DisableWithPassword(t *testing.T) {
	f := newTwoFAFixture(t)
	u := f.passwordUser(t, "disable@example.com")
	client, oldTok := f.session(t, u)
	_, codes, _ := enable(t, client)

	// A wrong password leaves it on.
	var out bytes.Buffer
	err := runTwoFactorDisable(client, bufio.NewReader(strings.NewReader("wrong-password\n"+codes[0]+"\n")), &out, func(string) error {
		t.Fatal("saveToken called on a refused disable")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "incorrect password") {
		t.Fatalf("err = %v, want 'incorrect password'", err)
	}
	if !f.totpEnabled(t, u.ID) {
		t.Fatal("a wrong password disabled 2FA")
	}
	if !strings.Contains(out.String(), "Password: ") {
		t.Fatalf("a password account was not asked for its password:\n%s", out.String())
	}

	// The right one turns it off and hands back a working session.
	var saved string
	out.Reset()
	if err := runTwoFactorDisable(client, bufio.NewReader(strings.NewReader(twoFAPassword+"\n"+codes[0]+"\n")), &out, func(tok string) error {
		saved = tok
		return nil
	}); err != nil {
		t.Fatalf("disable: %v", err)
	}
	if f.totpEnabled(t, u.ID) {
		t.Fatal("2FA still on")
	}
	if saved == "" || saved == oldTok {
		t.Fatalf("saved token %q, want a new session", saved)
	}
	if _, err := f.clientWith(saved).GetAccountSecurity(); err != nil {
		t.Fatalf("the replacement session does not work: %v", err)
	}
	if _, err := f.clientWith(oldTok).GetAccountSecurity(); err == nil {
		t.Fatal("the old session still works after the rotation, so the saved token was never needed: this test proves nothing")
	}
}

// BUG-3882: the disable revokes this CLI's session before the save runs, so a
// failed save leaves the CLI signed out and must fail the command rather than
// warn and exit 0.
func TestBUG3882_DisableFailsWhenTheNewSessionCannotBeSaved(t *testing.T) {
	f := newTwoFAFixture(t)
	u := f.passwordUser(t, "disable-save@example.com")
	client, oldTok := f.session(t, u)
	_, codes, _ := enable(t, client)

	var out bytes.Buffer
	err := runTwoFactorDisable(client, bufio.NewReader(strings.NewReader(twoFAPassword+"\n"+codes[0]+"\n")), &out, func(string) error {
		return errors.New("disk full")
	})
	if err == nil {
		t.Fatalf("disable returned nil after the save failed, so the command exits 0 on a dead session:\n%s", out.String())
	}
	if !strings.Contains(err.Error(), "disk full") || !strings.Contains(err.Error(), "pad auth login") {
		t.Fatalf("err = %v, want the save failure and a pointer at 'pad auth login'", err)
	}
	if !strings.Contains(out.String(), "saving the new one failed") {
		t.Fatalf("the warning is gone:\n%s", out.String())
	}
	if f.totpEnabled(t, u.ID) {
		t.Fatal("2FA still on, so this is not the post-disable save failure")
	}
	if _, err := f.clientWith(oldTok).GetAccountSecurity(); err == nil {
		t.Fatal("the old session still works, so the CLI is not actually signed out: this test proves nothing")
	}
}

func TestTASK403_DisableWithoutPasswordTakesACode(t *testing.T) {
	f := newTwoFAFixture(t)
	u := f.oauthUser(t, "oauth-code@example.com")
	client, _ := f.session(t, u)
	secret, _, _ := enable(t, client)

	// A wrong code leaves it on.
	var out bytes.Buffer
	err := runTwoFactorDisable(client, bufio.NewReader(strings.NewReader("000000\n")), &out, func(string) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "didn't work") {
		t.Fatalf("err = %v, want the code refusal", err)
	}
	if !f.totpEnabled(t, u.ID) {
		t.Fatal("a wrong code disabled 2FA")
	}
	if strings.Contains(out.String(), "Password: ") || !strings.Contains(out.String(), "no password") {
		t.Fatalf("an account with no password was asked for one:\n%s", out.String())
	}

	// A current code turns it off. Login's single-use claim refuses a code
	// already spent in this window, so take the next one.
	code, err := totp.GenerateCode(secret, time.Now().Add(30*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runTwoFactorDisable(client, bufio.NewReader(strings.NewReader(code+"\n")), &out, func(string) error { return nil }); err != nil {
		t.Fatalf("disable with a code: %v\n%s", err, out.String())
	}
	if f.totpEnabled(t, u.ID) {
		t.Fatal("2FA still on")
	}
}

func TestTASK403_DisableWithoutPasswordTakesARecoveryCode(t *testing.T) {
	f := newTwoFAFixture(t)
	u := f.oauthUser(t, "oauth-recovery@example.com")
	client, _ := f.session(t, u)
	_, codes, _ := enable(t, client)
	if len(codes) == 0 {
		t.Fatal("no recovery codes")
	}
	var out bytes.Buffer
	if err := runTwoFactorDisable(client, bufio.NewReader(strings.NewReader(codes[0]+"\n")), &out, func(string) error { return nil }); err != nil {
		t.Fatalf("disable with a recovery code: %v\n%s", err, out.String())
	}
	if f.totpEnabled(t, u.ID) {
		t.Fatal("2FA still on")
	}
}

func TestTASK403_DisableWhenOffRefuses(t *testing.T) {
	f := newTwoFAFixture(t)
	u := f.passwordUser(t, "off@example.com")
	client, _ := f.session(t, u)
	var out bytes.Buffer
	err := runTwoFactorDisable(client, bufio.NewReader(strings.NewReader("")), &out, func(string) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "not on") {
		t.Fatalf("err = %v, want 'not on'", err)
	}
}

// A server that predates `password_set` took only a password, so the CLI
// asks for one when the key is missing. It ignores the code.
func TestTASK403_DisableAgainstAnOlderServerAsksForThePassword(t *testing.T) {
	var sent map[string]string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/auth/me":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "u1", "totp_enabled": true})
		case "/api/v1/auth/2fa/disable":
			_ = json.NewDecoder(r.Body).Decode(&sent)
			_ = json.NewEncoder(w).Encode(map[string]any{"enabled": false, "token": "padsess_new"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()
	c := cli.NewClientFromURL(ts.URL)
	c.SetHTTPClient(ts.Client())
	c.SetAuthToken("padsess_old")
	var out bytes.Buffer
	if err := runTwoFactorDisable(c, bufio.NewReader(strings.NewReader("pw\n123456\n")), &out, func(string) error { return nil }); err != nil {
		t.Fatalf("disable: %v", err)
	}
	if sent["password"] != "pw" || sent["code"] != "123456" || sent["recovery_code"] != "" {
		t.Fatalf("sent %v, want the password and the code", sent)
	}
}

// BUG-3882: a disable answered 200 with no replacement token has still
// revoked this CLI's session, so it fails rather than exiting 0 signed out.
func TestBUG3882_DisableFailsWhenTheServerSendsNoNewSession(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/auth/me":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "u1", "totp_enabled": true, "password_set": true})
		case "/api/v1/auth/2fa/disable":
			_ = json.NewEncoder(w).Encode(map[string]any{"enabled": false})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()
	c := cli.NewClientFromURL(ts.URL)
	c.SetHTTPClient(ts.Client())
	c.SetAuthToken("padsess_old")
	var out bytes.Buffer
	err := runTwoFactorDisable(c, bufio.NewReader(strings.NewReader("pw\n123456\n")), &out, func(string) error {
		t.Fatal("saveToken called with no token to save")
		return nil
	})
	if err == nil {
		t.Fatalf("disable returned nil with no new session, so the command exits 0 signed out:\n%s", out.String())
	}
	if !strings.Contains(err.Error(), "pad auth login") {
		t.Fatalf("err = %v, want a pointer at 'pad auth login'", err)
	}
	if !strings.Contains(out.String(), "2FA is off") {
		t.Fatalf("the disable did not reach the server's reply, so this is not the no-token branch:\n%s", out.String())
	}
}

func TestTask5619_DisableWithLostCodesTakesAnEmailedCode(t *testing.T) {
	f := newTwoFAFixture(t)
	u := f.passwordUser(t, "lost-mail@example.com")
	client, _ := f.session(t, u)
	enable(t, client)

	// The mailbox types the code it receives into the prompt.
	pr, pw := ioPipe()
	mail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m struct {
			Plain string `json:"plain"`
		}
		_ = json.NewDecoder(r.Body).Decode(&m)
		if code := regexp.MustCompile(`\b[0-9]{6}\b`).FindString(m.Plain); code != "" {
			go func() { _, _ = pw.Write([]byte(code + "\n")) }()
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	t.Cleanup(mail.Close)
	sender := email.NewSender("test-key", "pad@example.com", "Pad", "")
	sender.SetEndpoint(mail.URL, mail.Client())
	f.srv.SetEmailSender(sender)

	var out bytes.Buffer
	in := bufio.NewReader(io.MultiReader(strings.NewReader(twoFAPassword+"\nLost\n"), pr))
	if err := runTwoFactorDisable(client, in, &out, func(string) error { return nil }); err != nil {
		t.Fatalf("disable: %v\n%s", err, out.String())
	}
	if f.totpEnabled(t, u.ID) {
		t.Fatal("2FA still on")
	}
}

func TestTask5619_DisableWithLostCodesOnAServerWithoutEmail(t *testing.T) {
	f := newTwoFAFixture(t)
	u := f.passwordUser(t, "lost-nomail@example.com")
	client, _ := f.session(t, u)
	enable(t, client)

	disable := func(answer string) (string, error) {
		var out bytes.Buffer
		err := runTwoFactorDisable(client, bufio.NewReader(strings.NewReader(twoFAPassword+"\nlost\n"+answer+"\n")), &out, func(string) error { return nil })
		return out.String(), err
	}
	out, err := disable("")
	if err == nil || !strings.Contains(err.Error(), "still on") || !strings.Contains(out, "sends no email") {
		t.Fatalf("err = %v, want 'still on' after saying the server sends no email:\n%s", err, out)
	}
	if !f.totpEnabled(t, u.ID) {
		t.Fatal("2FA was turned off without a yes")
	}
	if out, err := disable("y"); err != nil {
		t.Fatalf("disable: %v\n%s", err, out)
	}
	if f.totpEnabled(t, u.ID) {
		t.Fatal("2FA still on")
	}
}

func ioPipe() (*io.PipeReader, *io.PipeWriter) { return io.Pipe() }

// codeTypingWriter stands in for the user at setup's prompt: each time the
// prompt is written it types a code into stdin, the first wrongFirst of them
// wrong (the current code with its first digit changed, so never valid).
type codeTypingWriter struct {
	buf        *bytes.Buffer
	pw         *io.PipeWriter
	wrongFirst int
	prompts    int
}

func (w *codeTypingWriter) Write(p []byte) (int, error) {
	n, _ := w.buf.Write(p)
	if strings.Contains(string(p), "Password: ") {
		go func() { _, _ = w.pw.Write([]byte(twoFAPassword + "\n")) }()
	}
	if strings.Contains(string(p), "Code from the app: ") {
		w.prompts++
		m := secretLine.FindStringSubmatch(w.buf.String())
		code := "000000"
		if m != nil {
			if c, err := totp.GenerateCode(m[1], time.Now()); err == nil {
				code = c
			}
		}
		if w.prompts <= w.wrongFirst {
			code = wrongCode(code)
		}
		go func() { _, _ = w.pw.Write([]byte(code + "\n")) }()
	}
	return n, nil
}

// wrongCode changes a code's first digit, so it can never be the valid one.
func wrongCode(code string) string {
	first := (code[0]-'0'+1)%10 + '0'
	return string(first) + code[1:]
}

// Disable's rotation replaces this CLI's session; the saved credential must
// follow it, and only the token changes.
func TestTASK403_ReplaceSessionTokenKeepsTheRestOfTheCredential(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PAD_TOKEN", "")
	cfg := &config.Config{URL: "http://pad.test:7777"}
	st, err := cli.LoadStore()
	if err != nil {
		t.Fatal(err)
	}
	st.Set(cfg.BaseURL(), &cli.Credentials{Token: "padsess_old", UserID: "u1", Email: "a@example.com", Name: "A"})
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	if err := replaceSessionToken(cfg, "padsess_new"); err != nil {
		t.Fatalf("replace: %v", err)
	}
	st, _ = cli.LoadStore()
	got := st.Get(cfg.BaseURL())
	if got == nil || got.Token != "padsess_new" || got.UserID != "u1" || got.Email != "a@example.com" || got.Name != "A" {
		t.Fatalf("saved %+v, want the new token and the rest unchanged", got)
	}

	// A PAD_TOKEN session is in the environment; it is reported, not written.
	t.Setenv("PAD_TOKEN", "padsess_env")
	if err := replaceSessionToken(cfg, "padsess_newer"); err == nil || !strings.Contains(err.Error(), "PAD_TOKEN") {
		t.Fatalf("err = %v, want the PAD_TOKEN refusal", err)
	}
	st, _ = cli.LoadStore()
	if st.Get(cfg.BaseURL()).Token != "padsess_new" {
		t.Fatal("the saved credential was overwritten for a PAD_TOKEN session")
	}
}

func TestTask4509SetupStepUp(t *testing.T) {
	for _, tc := range []struct {
		name, factor, refusal, wantErr string
		lapse, older, skew             bool
	}{
		{name: "password", factor: "password"},
		{name: "email", factor: "email"},
		{name: "reauth", factor: "unavailable", refusal: "reauth_required", wantErr: "sign out of Pad in the browser and sign in again, then run 'pad auth logout' and 'pad auth login' and 'pad auth 2fa setup' within 10 minutes"},
		{name: "expired", factor: "password", lapse: true},
		{name: "wrong password", factor: "password", refusal: "invalid_password", wantErr: "incorrect password"},
		{name: "wrong email code", factor: "email", refusal: "invalid_code", wantErr: "verification code"},
		{name: "limited", factor: "email", refusal: "rate_limited", wantErr: "Try later"},
		// A server from before the enrolment gate has no step-up endpoint and
		// enrols without one: setup must not ask for, or call, step-up.
		{name: "older server", older: true},
		// This machine's clock reads the grant as live, but the server refused:
		// the refusal wins and the prompt still runs.
		{name: "skewed clock", factor: "password", skew: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			verifies := 0
			granted := false
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				path := strings.TrimPrefix(r.URL.Path, "/api/v1/auth/")
				calls = append(calls, r.Method+" "+path)
				fail := func(code string) {
					w.WriteHeader(403)
					_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": "Try later"}})
				}
				if tc.older && strings.HasPrefix(path, "step-up") {
					t.Errorf("older server: unexpected %s", path)
					w.WriteHeader(404)
					return
				}
				switch path {
				case "me":
					_ = json.NewEncoder(w).Encode(map[string]any{"totp_enabled": false})
				case "step-up":
					var active any
					if tc.skew {
						active = "2099-01-01T00:00:00Z"
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"factor": tc.factor, "active_until": active})
				case "step-up/email":
					if tc.refusal == "rate_limited" {
						fail(tc.refusal)
						return
					}
					_, _ = w.Write([]byte(`{"sent":true}`))
				case "step-up/verify":
					var body map[string]string
					_ = json.NewDecoder(r.Body).Decode(&body)
					if tc.factor == "password" && body["password"] != "test-password" {
						t.Error("password not sent")
					}
					if tc.factor == "email" && body["code"] != "123456" {
						t.Error("email code not sent")
					}
					if tc.refusal != "" {
						fail(tc.refusal)
						return
					}
					granted = true
					_, _ = w.Write([]byte(`{"active_until":"2099-01-01T00:00:00Z"}`))
				case "2fa/setup":
					if tc.refusal == "reauth_required" {
						fail(tc.refusal)
						return
					}
					if !tc.older && !granted {
						fail("step_up_required")
						return
					}
					_, _ = w.Write([]byte(`{"secret":"test-secret","url":"otpauth://test"}`))
				case "2fa/verify":
					verifies++
					var body map[string]string
					_ = json.NewDecoder(r.Body).Decode(&body)
					if body["secret"] != "test-secret" || body["code"] != "654321" {
						t.Error("verify did not preserve code and secret")
					}
					if tc.lapse && verifies == 1 {
						fail("step_up_required")
						return
					}
					_, _ = w.Write([]byte(`{"enabled":true,"recovery_codes":["recovery"]}`))
				default:
					t.Errorf("unexpected path %s", path)
					w.WriteHeader(404)
				}
			}))
			defer ts.Close()
			input := "test-password\n654321\ntest-password\n"
			if tc.factor == "email" {
				input = "123456\n654321\n"
			}
			if tc.older {
				input = "654321\n"
			}
			var out bytes.Buffer
			client := cli.NewClientFromURL(ts.URL)
			client.SetHTTPClient(ts.Client())
			err := runTwoFactorSetup(client, bufio.NewReader(strings.NewReader(input)), &out)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.older {
				want := "GET me,POST 2fa/setup,POST 2fa/verify"
				if got := strings.Join(calls, ","); got != want || strings.Contains(out.String(), "Password: ") {
					t.Fatalf("calls %v, want %v; output %q", got, want, out.String())
				}
				return
			}
			// Setup is tried first; step-up runs only when the server asks for it.
			want := []string{"GET me", "POST 2fa/setup", "GET step-up"}
			if tc.factor == "email" {
				want = append(want, "POST step-up/email")
				if !strings.Contains(out.String(), "We emailed you a verification code.\nEmail code: ") {
					t.Fatal("missing email prompt")
				}
			} else if !strings.Contains(out.String(), "Password: ") {
				t.Fatal("missing password prompt")
			}
			want = append(want, "POST step-up/verify", "POST 2fa/setup", "POST 2fa/verify")
			if tc.lapse {
				want = append(want, "GET step-up", "POST step-up/verify", "POST 2fa/verify")
			}
			if strings.Join(calls, ",") != strings.Join(want, ",") {
				t.Fatalf("calls %v, want %v", calls, want)
			}
		})
	}
}
