package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/cli"
	"github.com/PerpetualSoftware/pad/internal/config"
)

// Command-level tests for named credential profiles (TASK-5255, #879).

// profileServer answers the auth endpoints for any bearer token "tok-<name>"
// as the user <name>, and records each request with its Authorization.
type profileServer struct {
	*httptest.Server
	mu   sync.Mutex
	seen []profileRequest
}

type profileRequest struct{ method, path, auth string }

func newProfileServer(t *testing.T) *profileServer {
	t.Helper()
	s := &profileServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		s.mu.Lock()
		s.seen = append(s.seen, profileRequest{r.Method, strings.TrimPrefix(r.URL.Path, "/api/v1"), auth})
		s.mu.Unlock()
		name, known := strings.CutPrefix(auth, "Bearer tok-")
		w.Header().Set("Content-Type", "application/json")
		switch strings.TrimPrefix(r.URL.Path, "/api/v1") {
		case "/auth/session":
			fmt.Fprintf(w, `{"authenticated":%t,"setup_required":false,"user":{"name":%q,"email":%q}}`, known, name, name+"@example.com")
		case "/auth/login":
			var body struct{ Email string }
			_ = json.NewDecoder(r.Body).Decode(&body)
			who, _, _ := strings.Cut(body.Email, "@")
			fmt.Fprintf(w, `{"token":"new-%s","user":{"id":"u-%s","email":%q,"name":%q}}`, who, who, body.Email, who)
		case "/auth/me":
			if !known {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(w, `{"error":{"code":"unauthorized","message":"Authentication required"}}`)
				return
			}
			fmt.Fprintf(w, `{"id":"u-%s","email":"%s@example.com","name":%q,"role":"member"}`, name, name, name)
		case "/workspaces":
			_, _ = io.WriteString(w, `[]`)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

// auths returns the Authorization of every request to path; "*" is any path.
func (s *profileServer) auths(path string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, r := range s.seen {
		if path == "*" || r.path == path {
			out = append(out, r.auth)
		}
	}
	return out
}

// setupProfileCLI points the CLI at a fresh server and home, with a saved
// login "tok-<name>" for each name.
func setupProfileCLI(t *testing.T, names ...string) *profileServer {
	t.Helper()
	preserveRootFlagGlobals(t)
	setTempHomeMain(t)
	for _, k := range []string{"PAD_DATA_DIR", "PAD_DB_PATH", "PAD_HOST", "PAD_PORT", "PAD_CLOUD", "PAD_TOKEN", "PAD_PROFILE", "PAD_NO_HINTS"} {
		t.Setenv(k, "")
	}
	srv := newProfileServer(t)
	t.Setenv("PAD_URL", srv.URL)
	if err := cli.UpdateStore(func(s *cli.CredentialStore) error {
		for _, n := range names {
			if err := s.SetProfile(srv.URL, n, &cli.Credentials{Token: "tok-" + n, UserID: "u-" + n, Email: n + "@example.com", Name: n}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return srv
}

type padRun struct {
	stdout, stderr string
	code           int
}

// runPadCLI runs the real command tree in this process, as main does.
func runPadCLI(t *testing.T, stdin string, args ...string) padRun {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(w, stdin)
	_ = w.Close()
	prev := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = prev; _ = r.Close() }()
	var out padRun
	out.stderr = captureStderr(t, func() {
		out.stdout = captureStdout(t, func() { out.code = runRoot(args, os.Stdout, os.Stderr) })
	})
	return out
}

// savedTokens maps every profile saved for url to its token.
func savedTokens(t *testing.T, url string) map[string]string {
	t.Helper()
	s, err := cli.LoadStore()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, n := range s.ProfileNames(url) {
		out[n] = s.GetProfile(url, n).Token
	}
	return out
}

func TestProfile_LoginSavesOnlyThatEntry(t *testing.T) {
	srv := setupProfileCLI(t, "default")
	got := runPadCLI(t, "bot@example.com\npw\n", "auth", "login", "-i", "--profile", "bot")
	if got.code != 0 {
		t.Fatalf("login: %+v", got)
	}
	if want := map[string]string{"default": "tok-default", "bot": "new-bot"}; !reflect.DeepEqual(savedTokens(t, srv.URL), want) {
		t.Errorf("saved = %v, want %v", savedTokens(t, srv.URL), want)
	}
	if !strings.Contains(got.stdout, `Logged in as bot (bot@example.com) (profile "bot")`) {
		t.Errorf("success line does not name the profile:\n%s", got.stdout)
	}
	// The default login's session must not vouch for the new profile.
	for _, a := range srv.auths("*") {
		if a != "" {
			t.Errorf("a login for a profile with nothing saved sent %q", a)
		}
	}

	got = runPadCLI(t, "me@example.com\npw\n", "auth", "login", "-i", "--profile", "default")
	if got.code != 0 || !strings.Contains(got.stdout, "Already logged in as default (default@example.com)\n") {
		t.Errorf("default login = %+v, want the unchanged already-logged-in line", got)
	}
}

func TestProfile_BrowserLoginNamesAndSavesIt(t *testing.T) {
	withFastCLIAuthPolling(t, time.Millisecond, 10*time.Second, 5)
	srv := setupProfileCLI(t, "default")
	t.Setenv("PAD_PROFILE", "bot")
	status := "expired"
	poll := cliAuthPollServer(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": status, "token": "browser", "user": map[string]any{"id": "u", "username": "bot", "email": "b@example.com"}})
	})
	defer poll.Close()
	cfg := &config.Config{URL: srv.URL}
	err := pollAndSaveCLIAuth(t.Context(), cli.NewClientFromURL(poll.URL), cfg, testSession())
	if err == nil || !strings.Contains(err.Error(), "run 'pad auth login --profile bot'") {
		t.Errorf("expired login: err = %v, want the command with the profile", err)
	}
	status = "approved"
	out := captureStdout(t, func() {
		err = pollAndSaveCLIAuth(t.Context(), cli.NewClientFromURL(poll.URL), cfg, testSession())
	})
	if err != nil || !strings.Contains(out, `(profile "bot")`) {
		t.Errorf("approved login: err = %v, output %q", err, out)
	}
	if want := map[string]string{"default": "tok-default", "bot": "browser"}; !reflect.DeepEqual(savedTokens(t, srv.URL), want) {
		t.Errorf("saved = %v, want %v", savedTokens(t, srv.URL), want)
	}
}

func TestProfile_LogoutEndsOnlyThatSession(t *testing.T) {
	srv := setupProfileCLI(t, "default", "bot", "me")
	got := runPadCLI(t, "", "auth", "logout", "--profile", "bot")
	if got.code != 0 || !strings.Contains(got.stdout, `Logged out (profile "bot")`) {
		t.Fatalf("logout = %+v", got)
	}
	if a := srv.auths("/auth/logout"); !reflect.DeepEqual(a, []string{"Bearer tok-bot"}) {
		t.Errorf("logout sent %q, want only the profile's session", a)
	}
	want := map[string]string{"default": "tok-default", "me": "tok-me"}
	if !reflect.DeepEqual(savedTokens(t, srv.URL), want) {
		t.Errorf("saved = %v, want %v", savedTokens(t, srv.URL), want)
	}

	// Nothing saved: no other login's session may be ended, PAD_TOKEN's neither.
	t.Setenv("PAD_TOKEN", "tok-env")
	if got := runPadCLI(t, "", "auth", "logout", "--profile", "ghost"); got.code != 0 {
		t.Fatalf("logout ghost = %+v", got)
	}
	for _, a := range srv.auths("/auth/logout")[1:] {
		if a != "" {
			t.Errorf("logout of an empty profile sent %q", a)
		}
	}
	if !reflect.DeepEqual(savedTokens(t, srv.URL), want) {
		t.Errorf("saved = %v, want %v", savedTokens(t, srv.URL), want)
	}
}

func TestProfile_Whoami(t *testing.T) {
	setupProfileCLI(t, "default", "bot")

	got := runPadCLI(t, "", "auth", "whoami", "--profile", "bot")
	if got.code != 0 || !strings.Contains(got.stdout, "Name:  bot\n") || !strings.Contains(got.stdout, "Profile: bot\n") {
		t.Errorf("whoami --profile bot = %+v", got)
	}
	if got := runPadCLI(t, "", "auth", "whoami", "--profile", "bot", "--format", "json"); strings.Contains(strings.ToLower(got.stdout), "profile") {
		t.Errorf("whoami JSON changed:\n%s", got.stdout)
	}
	if got := runPadCLI(t, "", "auth", "whoami"); !strings.Contains(got.stdout, "Name:  default\n") || strings.Contains(got.stdout, "Profile:") {
		t.Errorf("whoami = %+v, want the default user and no Profile line", got)
	}

	got = runPadCLI(t, "", "auth", "whoami", "--profile", "ghost")
	if want := `Error: not logged in as profile "ghost" (saved for this server: default, bot). Run 'pad auth login --profile ghost'`; got.code == 0 || !strings.Contains(got.stderr, want) {
		t.Errorf("whoami --profile ghost = %+v\nwant %s", got, want)
	}
	if strings.Contains(got.stderr, "tok-") || strings.Contains(got.stderr, "@example.com") {
		t.Errorf("the message must name profiles only: %s", got.stderr)
	}

	// PAD_TOKEN outranks PAD_PROFILE, so no profile is in use.
	t.Setenv("PAD_TOKEN", "tok-env")
	t.Setenv("PAD_PROFILE", "bot")
	if got := runPadCLI(t, "", "auth", "whoami"); !strings.Contains(got.stdout, "Name:  env\n") || strings.Contains(got.stdout, "Profile:") {
		t.Errorf("whoami under PAD_TOKEN = %+v", got)
	}
	// A typed --profile outranks PAD_TOKEN, and then nothing says it is used.
	got = runPadCLI(t, "", "auth", "whoami", "--profile", "default")
	if !strings.Contains(got.stdout, "Name:  default\n") || strings.Contains(got.stdout+got.stderr, "PAD_TOKEN") {
		t.Errorf("whoami --profile default under PAD_TOKEN = %+v", got)
	}
}

func TestProfile_WhoamiWithNothingSavedIsUnchanged(t *testing.T) {
	setupProfileCLI(t)
	got := runPadCLI(t, "", "auth", "whoami")
	if !strings.Contains(got.stderr, "Error: not logged in. Run 'pad auth login'\n") {
		t.Errorf("whoami = %+v", got)
	}
}

func TestProfile_InvalidNameIsRefusedBeforeTheCommand(t *testing.T) {
	srv := setupProfileCLI(t, "default")
	for _, args := range [][]string{
		{"auth", "whoami", "--profile", ""},
		{"auth", "whoami", "--profile="},
		{"--profile", "a b", "auth", "whoami"},
		{"auth", "whoami", "--profile", "../x"},
	} {
		got := runPadCLI(t, "", args...)
		if got.code == 0 || !strings.Contains(got.stderr, "invalid profile name") || !strings.Contains(got.stderr, "--profile") {
			t.Errorf("%q = %+v, want a refusal", args, got)
		}
	}
	t.Setenv("PAD_PROFILE", "a b")
	if got := runPadCLI(t, "", "auth", "whoami"); got.code == 0 || !strings.Contains(got.stderr, "PAD_PROFILE") {
		t.Errorf("invalid PAD_PROFILE = %+v, want a refusal", got)
	}
	if a := srv.auths("*"); len(a) != 0 {
		t.Errorf("%d requests were sent under an invalid name", len(a))
	}
	t.Setenv("PAD_PROFILE", " ")
	if got := runPadCLI(t, "", "auth", "whoami"); got.code != 0 {
		t.Errorf("a blank PAD_PROFILE counts as unset, got %+v", got)
	}
}

// A committed .pad.toml must not choose who a command runs as.
func TestProfile_PadTomlCannotChooseOne(t *testing.T) {
	srv := setupProfileCLI(t, "default", "bot")
	if err := os.WriteFile(".pad.toml", []byte("workspace = \"w\"\nprofile = \"bot\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runPadCLI(t, "", "auth", "whoami")
	if a := srv.auths("/auth/me"); len(a) == 0 || slices.Contains(a, "Bearer tok-bot") {
		t.Errorf("Authorization = %q, want the default login", a)
	}
}

func TestProfile_ServerInfo(t *testing.T) {
	setupProfileCLI(t, "default")
	auth := func(args ...string) map[string]any {
		t.Helper()
		got := runPadCLI(t, "", append([]string{"server", "info", "--format", "json"}, args...)...)
		var report struct {
			Auth map[string]any `json:"auth"`
		}
		if err := json.Unmarshal([]byte(got.stdout), &report); err != nil {
			t.Fatalf("%v: %+v", err, got)
		}
		return report.Auth
	}
	a := auth()
	if _, ok := a["profile"]; ok {
		t.Errorf("profile reported for the default: %v", a)
	}
	if _, ok := a["profiles"]; ok {
		t.Errorf("profiles reported with no named one: %v", a)
	}

	srv := setupProfileCLI(t, "default", "bot")
	if a := auth(); a["profile"] != nil || !reflect.DeepEqual(a["profiles"], []any{"default", "bot"}) {
		t.Errorf("auth = %v, want the saved names and no active profile", a)
	}
	a = auth("--profile", "bot")
	if a["profile"] != "bot" || a["credentials_present"] != true || a["authenticated"] != true {
		t.Errorf("auth = %v, want profile bot signed in", a)
	}
	if u, _ := a["user"].(map[string]any); u["name"] != "bot" {
		t.Errorf("user = %v, want bot", a["user"])
	}
	if a := auth("--profile", "ghost"); a["profile"] != "ghost" || a["credentials_present"] != false || a["authenticated"] != false {
		t.Errorf("auth = %v, want ghost with no login", a)
	}
	got := runPadCLI(t, "", "server", "info", "--profile", "bot")
	for _, want := range []string{"Profile:", "bot", "Saved profiles:", "default, bot"} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("text output lacks %q:\n%s", want, got.stdout)
		}
	}
	_ = srv
}

func TestProfile_AgentSignup(t *testing.T) {
	stub, home := setupAgentSignupEnv(t)
	preserveRootFlagGlobals(t)
	writeCredStore(t, home, stub.URL, "padsess_existing")

	got := runPadCLI(t, "", "auth", "signup", "--agent", "--name", "Claude", "--accept-terms", "--profile", "bot")
	if got.code != 0 {
		t.Fatalf("signup = %+v", got)
	}
	if want := map[string]string{"default": "padsess_existing", "bot": agentSignupTestToken}; !reflect.DeepEqual(savedTokens(t, stub.URL), want) {
		t.Errorf("saved = %v, want %v", savedTokens(t, stub.URL), want)
	}
	if !strings.Contains(got.stdout, "Next: pad bootstrap --workspace claude-workspace --profile bot\n") {
		t.Errorf("next command does not carry the profile:\n%s", got.stdout)
	}
	s, err := cli.LoadStore()
	if err != nil {
		t.Fatal(err)
	}
	if c := s.GetProfile(stub.URL, "bot"); c.UserID != "user-agent-1" {
		t.Errorf("identity not filled for the profile: %+v", c)
	}

	got = runPadCLI(t, "", "auth", "signup", "--agent", "--name", "Claude", "--accept-terms", "--profile", "bot")
	if got.code == 0 || !strings.Contains(got.stderr, "Run 'pad auth logout --profile bot' first") {
		t.Errorf("second signup = %+v, want a refusal naming the profile's logout", got)
	}
	if stub.posts != 1 {
		t.Errorf("%d signups, want 1", stub.posts)
	}
}

func TestProfile_MessagesNameIt(t *testing.T) {
	setupProfileCLI(t, "default")
	const login = "pad auth login --profile bot"
	for _, args := range [][]string{
		{"init", "--profile", "bot"},
		{"workspace", "init", "x", "--profile", "bot"},
	} {
		got := runPadCLI(t, "", args...)
		if got.code == 0 || !strings.Contains(got.stderr, "not authenticated. Run '"+login+"'") ||
			!strings.Contains(got.stderr, "'pad auth login --interactive --profile bot'") {
			t.Errorf("%q = %+v", args, got)
		}
	}
	got := runPadCLI(t, "", "auth", "timezone", "--profile", "bot")
	if got.code == 0 || strings.Contains(got.stderr, "tok-") {
		t.Errorf("timezone = %+v", got)
	}

	cli.SetProfileFlag("bot")
	unauthorized := &cli.APIError{Code: "unauthorized", Status: 401, Message: "Authentication required"}
	for name, text := range map[string]string{
		"401 hint":       unauthorizedHint(nil, unauthorized),
		"expired":        whoamiFailure(unauthorized, false, "u").Error(),
		"403":            whoamiFailure(&cli.APIError{Code: "forbidden", Status: 403, Message: "x"}, false, "u").Error(),
		"2fa api token":  interactiveSessionHint(&cli.APIError{Code: "forbidden", Message: "API token"}).Error(),
		"2fa session":    totpEnrolError(&cli.APIError{Code: "session_required"}).Error(),
		"2fa reauth":     totpEnrolError(&cli.APIError{Code: "reauth_required"}).Error(),
		"token session":  tokenEditError("t", &cli.APIError{Code: "session_required"}).Error(),
		"token reauth":   keyStepUpError(errStepUpSignInAgain, "").Error(),
		"token noFactor": keyStepUpError(errStepUpUnavailable, "").Error(),
	} {
		if !strings.Contains(text, login) || strings.Contains(text, "'pad auth logout'") {
			t.Errorf("%s does not name the profile's sign-in: %q", name, text)
		}
	}
	// Local and remote servers word the 401 hint differently; both name it.
	prev, prevStored := unauthorizedHintConfig, unauthorizedHintSignInStored
	t.Cleanup(func() { unauthorizedHintConfig, unauthorizedHintSignInStored = prev, prevStored })
	for _, mode := range []string{config.ModeLocal, config.ModeRemote} {
		for _, stored := range []bool{true, false} {
			unauthorizedHintConfig = func() *config.Config {
				return &config.Config{Mode: mode, URL: "http://127.0.0.1:7777", LoadedFromFile: true}
			}
			unauthorizedHintSignInStored = func(string) bool { return stored }
			if h := strings.ToLower(unauthorizedHint(nil, unauthorized)); !strings.Contains(h, "run "+login) {
				t.Errorf("%s stored=%v: hint = %q", mode, stored, h)
			}
		}
	}
}

// Completion runs no PersistentPreRunE, so the flag itself must select.
func TestProfile_WorkspaceCompletionUsesIt(t *testing.T) {
	srv := setupProfileCLI(t, "default", "bot")
	t.Setenv("PAD_TOKEN", "tok-env")
	runPadCLI(t, "", "__complete", "item", "list", "--profile", "bot", "--workspace", "")
	runPadCLI(t, "", "__complete", "item", "list", "--profile", "", "--workspace", "")
	if a := srv.auths("/workspaces"); !reflect.DeepEqual(a, []string{"Bearer tok-bot", ""}) {
		t.Errorf("completion sent %q, want the profile, then nothing for an invalid name", a)
	}
}

func TestProfile_SessionActivityCarriesIt(t *testing.T) {
	for _, tc := range []struct {
		name, env string
		args      []string
		want      string
	}{
		{"flag over PAD_TOKEN", "", []string{"--profile", "bot"}, "Bearer tok-bot"},
		{"explicit default over PAD_PROFILE", "bot", []string{"--profile", "default"}, "Bearer tok-default"},
		{"empty flag sends nothing", "bot", []string{"--profile", ""}, ""},
		{"invalid flag sends nothing", "bot", []string{"--profile", "a b"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := setupProfileCLI(t, "default", "bot")
			t.Setenv(padHelperEnv, "1") // the detached child is this test binary
			t.Setenv("PAD_TOKEN", "tok-env")
			t.Setenv("PAD_PROFILE", tc.env)
			got := runPadCLI(t, "", append([]string{"session", "activity", "busy"}, tc.args...)...)
			if got.code != 0 || got.stdout != "" || got.stderr != "" {
				t.Fatalf("the hook must stay silent: %+v", got)
			}
			deadline := time.Now().Add(20 * time.Second)
			for len(srv.auths("*")) == 0 && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			if a := srv.auths("*"); !reflect.DeepEqual(a, []string{tc.want}) {
				t.Errorf("activity sent %q, want [%q]", a, tc.want)
			}
		})
	}
	t.Run("invalid PAD_PROFILE sends nothing", func(t *testing.T) {
		srv := setupProfileCLI(t, "default")
		t.Setenv(padHelperEnv, "1")
		t.Setenv("PAD_PROFILE", "a b")
		if got := runPadCLI(t, "", "session", "activity", "busy"); got.code != 0 || got.stderr != "" {
			t.Fatalf("the hook must stay silent: %+v", got)
		}
		deadline := time.Now().Add(20 * time.Second)
		for len(srv.auths("*")) == 0 && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if a := srv.auths("*"); !reflect.DeepEqual(a, []string{""}) {
			t.Errorf("activity sent %q, want one request with no credentials", a)
		}
	})
}

// Every process `pad mcp serve --profile bot` starts acts as bot: tool calls,
// the bootstrap embed, resources and the available-workspaces lookup.
func TestProfile_MCPServeCarriesIt(t *testing.T) {
	srv := setupProfileCLI(t, "default", "bot")
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "mcp", "serve", "--profile", "bot")
	cmd.Env = append(os.Environ(), padHelperEnv+"=1", "PAD_TOKEN=tok-env")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	timer := time.AfterFunc(60*time.Second, func() { _ = cmd.Process.Kill() })
	defer timer.Stop()
	defer func() { _ = stdin.Close(); _ = cmd.Wait() }()
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 1<<20), 16<<20)
	id := 0
	// call sends one request, waits for its answer and returns the requests
	// the server saw meanwhile.
	call := func(method, params string) []profileRequest {
		t.Helper()
		id++
		srv.mu.Lock()
		before := len(srv.seen)
		srv.mu.Unlock()
		fmt.Fprintf(stdin, `{"jsonrpc":"2.0","id":%d,"method":%q,"params":%s}`+"\n", id, method, params)
		for sc.Scan() {
			var msg struct {
				ID int `json:"id"`
			}
			if json.Unmarshal(sc.Bytes(), &msg) == nil && msg.ID == id {
				srv.mu.Lock()
				defer srv.mu.Unlock()
				return slices.Clone(srv.seen[before:])
			}
		}
		t.Fatalf("no answer to %s %s", method, params)
		return nil
	}
	call("initialize", goldenClientInfo)
	for name, req := range map[string][2]string{
		"tool":      {"tools/call", `{"name":"pad_workspace","arguments":{"action":"list"}}`},
		"resource":  {"resources/read", `{"uri":"pad://workspaces"}`},
		"item":      {"resources/read", `{"uri":"pad://workspace/w/items/TASK-1"}`},
		"bootstrap": {"tools/call", `{"name":"pad_set_workspace","arguments":{"workspace":"w"}}`},
	} {
		seen := call(req[0], req[1])
		if len(seen) == 0 {
			t.Errorf("%s: no request reached the server", name)
		}
		for _, r := range seen {
			if r.auth != "Bearer tok-bot" {
				t.Errorf("%s: %s %s sent %q, want the profile's login", name, r.method, r.path, r.auth)
			}
		}
	}
	// The input key is refused by the tool schema, and must not leak through.
	for _, r := range call("tools/call", `{"name":"pad_workspace","arguments":{"action":"list","profile":"default"}}`) {
		if r.auth != "Bearer tok-bot" {
			t.Errorf("profile input: %s sent %q", r.path, r.auth)
		}
	}
}

func TestProfile_MCPInstallWritesIt(t *testing.T) {
	setupProfileCLI(t)
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	got := runPadCLI(t, "", "mcp", "install", "cursor", "--compact-results", "--profile", "bot")
	if got.code != 0 || !strings.Contains(got.stdout, "mcp serve --text-only --profile bot\n") {
		t.Fatalf("install = %+v", got)
	}
	b, err := os.ReadFile(filepath.Join(home, ".cursor", "mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		MCPServers map[string]struct{ Args []string } `json:"mcpServers"`
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		t.Fatal(err)
	}
	if got, want := cfg.MCPServers["pad"].Args, []string{"mcp", "serve", "--text-only", "--profile", "bot"}; !reflect.DeepEqual(got, want) {
		t.Errorf("args = %q, want %q", got, want)
	}
	// PAD_PROFILE belongs to this shell; only a typed flag is installed.
	t.Setenv("PAD_PROFILE", "bot")
	if got := runPadCLI(t, "", "mcp", "install", "cursor"); !strings.Contains(got.stdout, "mcp serve\n") {
		t.Errorf("install without the flag = %+v", got)
	}
}

func TestProfile_SaveFailsUnderAnInvalidName(t *testing.T) {
	srv := setupProfileCLI(t, "default")
	cli.SetProfileFlag("")
	err := saveCredentials(&config.Config{URL: srv.URL}, &cli.LoginResponse{Token: "stray"})
	if !errors.Is(err, cli.ErrInvalidProfile) {
		t.Errorf("err = %v, want ErrInvalidProfile", err)
	}
	if err := replaceSessionToken(&config.Config{URL: srv.URL}, "stray"); !errors.Is(err, cli.ErrInvalidProfile) {
		t.Errorf("err = %v, want ErrInvalidProfile", err)
	}
}

// 2FA disable replaces the active profile's session, not the default's.
func TestProfile_ReplaceSessionToken(t *testing.T) {
	srv := setupProfileCLI(t, "default", "bot")
	t.Setenv("PAD_TOKEN", "tok-env")
	cli.SetProfileFlag("bot")
	if err := replaceSessionToken(&config.Config{URL: srv.URL}, "rotated"); err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"default": "tok-default", "bot": "rotated"}; !reflect.DeepEqual(savedTokens(t, srv.URL), want) {
		t.Errorf("saved = %v, want %v", savedTokens(t, srv.URL), want)
	}
}
