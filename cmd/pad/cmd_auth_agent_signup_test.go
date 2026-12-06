package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"

	"github.com/PerpetualSoftware/pad/internal/cli"
	"github.com/PerpetualSoftware/pad/internal/config"
)

const agentSignupTestToken = "pad_agentsignuptesttoken0123456789"

// agentSignupStub serves the agent signup endpoints the CLI calls. off makes
// the signup routes answer the router's plain 404; rotate404 makes the
// claim-link rotation answer the server's "No unclaimed account".
type agentSignupStub struct {
	*httptest.Server
	mu        sync.Mutex
	posts     int
	postBody  map[string]any
	postAuth  string
	meAuth    string
	off       bool
	rotate404 bool
	rotate429 bool
}

func newAgentSignupStub(t *testing.T) *agentSignupStub {
	t.Helper()
	s := &agentSignupStub{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/v1/agent-signup" && s.off:
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, "404 page not found\n")
		case r.URL.Path == "/api/v1/agent-signup" && r.Method == http.MethodGet:
			_, _ = io.WriteString(w, `{"enabled":true,"templates":["startup","blank"],"limits":{"workspaces":1,"items_per_workspace":250},"expires_in_days":30,"locked":["members"],"terms_url":"https://example.com/agent-terms"}`)
		case r.URL.Path == "/api/v1/agent-signup" && r.Method == http.MethodPost:
			s.posts++
			s.postAuth = r.Header.Get("Authorization")
			_ = json.NewDecoder(r.Body).Decode(&s.postBody)
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"token":"`+agentSignupTestToken+`","token_expires_at":"2026-12-30T10:00:00Z",`+
				`"user":{"username":"agent-abc123","unclaimed":true},`+
				`"workspace":{"slug":"claude-workspace","url":"`+s.URL+`/agent-abc123/claude-workspace"},`+
				`"claim":{"url":"`+s.URL+`/claim/CLAIMTOKEN","code":"BCDF-GHJK-LMNP","activate_url":"`+s.URL+`/activate","expires_at":"2026-12-30T10:00:00Z"},`+
				`"limits":{"workspaces":1},"locked":["members"],`+
				`"mcp":{"url":"`+s.URL+`/mcp","header":"Authorization: Bearer `+agentSignupTestToken+`"},`+
				`"directive":"Show your human the claim link `+s.URL+`/claim/CLAIMTOKEN.","terms_url":"https://example.com/agent-terms"}`)
		case r.URL.Path == "/api/v1/auth/me":
			s.meAuth = r.Header.Get("Authorization")
			_, _ = io.WriteString(w, `{"id":"user-agent-1","username":"agent-abc123","email":"agent-abc123@unclaimed.pad.invalid","name":"Claude"}`)
		case r.URL.Path == "/api/v1/agent-signup/claim-link" && r.Method == http.MethodPost:
			if s.rotate429 {
				w.Header().Set("Retry-After", "600")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, `{"error":{"code":"rate_limited","message":"Too many requests"}}`)
				return
			}
			if s.rotate404 {
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"error":{"code":"not_found","message":"No unclaimed account"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"claim":{"url":"`+s.URL+`/claim/FRESH","code":"QRST-VWXZ-BCDF","activate_url":"`+s.URL+`/activate","expires_at":"2026-12-30T10:00:00Z"},`+
				`"directive":"Show your human the claim link `+s.URL+`/claim/FRESH."}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":{"code":"not_found","message":"no route"}}`)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

// runAgentSignup runs `pad auth signup` with args and the given --format,
// returning stdout, stderr and the command's error.
func runAgentSignup(t *testing.T, format string, args ...string) (string, string, error) {
	t.Helper()
	return runAuthLeaf(t, authSignupCmd(), format, args...)
}

func runAuthLeaf(t *testing.T, cmd *cobra.Command, format string, args ...string) (string, string, error) {
	t.Helper()
	prev := formatFlag
	formatFlag = format
	t.Cleanup(func() { formatFlag = prev })
	if err := cmd.ParseFlags(args); err != nil {
		t.Fatalf("parse flags: %v", err)
	}
	var runErr error
	var stdout string
	stderr := captureStderr(t, func() {
		stdout = captureStdout(t, func() {
			runErr = cmd.RunE(cmd, cmd.Flags().Args())
		})
	})
	return stdout, stderr, runErr
}

func readSavedCreds(t *testing.T, base string) *cli.Credentials {
	t.Helper()
	store, err := cli.LoadStore()
	if err != nil {
		t.Fatal(err)
	}
	return store.Get(base)
}

func setupAgentSignupEnv(t *testing.T) (*agentSignupStub, string) {
	t.Helper()
	home := setTempHomeMain(t)
	for _, k := range []string{"PAD_DATA_DIR", "PAD_DB_PATH", "PAD_HOST", "PAD_PORT", "PAD_CLOUD"} {
		t.Setenv(k, "")
	}
	stub := newAgentSignupStub(t)
	t.Setenv("PAD_URL", stub.URL)
	t.Setenv("PAD_TOKEN", "")
	return stub, home
}

func setupAgentSignupFreshConfig(t *testing.T) (*agentSignupStub, string) {
	t.Helper()
	home := setTempHomeMain(t)
	for _, k := range []string{
		"PAD_DATA_DIR", "PAD_DB_PATH",
		"PAD_MODE", "PAD_HOST", "PAD_PORT", "PAD_URL", "PAD_CLOUD",
		"PAD_TOKEN",
	} {
		t.Setenv(k, "")
	}
	prevURL := urlFlag
	urlFlag = ""
	t.Cleanup(func() { urlFlag = prevURL })
	stub := newAgentSignupStub(t)
	return stub, home
}

func runAgentSignupWithURL(t *testing.T, format, serverURL string, args ...string) (string, string, error) {
	t.Helper()
	prev := urlFlag
	urlFlag = serverURL
	defer func() { urlFlag = prev }()
	return runAgentSignup(t, format, args...)
}

func TestAuthSignupAgent_SavesTokenPrintsClaim(t *testing.T) {
	stub, home := setupAgentSignupEnv(t)
	out, _, err := runAgentSignup(t, "table", "--agent", "--name", "Claude", "--template", "blank", "--workspace-name", "Notes", "--accept-terms")
	if err != nil {
		t.Fatalf("signup: %v", err)
	}
	if stub.posts != 1 || stub.postBody["agent_name"] != "Claude" || stub.postBody["template"] != "blank" ||
		stub.postBody["workspace_name"] != "Notes" || stub.postBody["accept_terms"] != true {
		t.Fatalf("POST body %v (%d posts)", stub.postBody, stub.posts)
	}
	if stub.postAuth != "" {
		t.Errorf("signup POST sent credentials: %q", stub.postAuth)
	}
	creds := readSavedCreds(t, stub.URL)
	if creds == nil || creds.Token != agentSignupTestToken {
		t.Fatalf("credentials not saved: %+v", creds)
	}
	if creds.UserID != "user-agent-1" || creds.Name != "Claude" {
		t.Errorf("identity not filled from /auth/me: %+v", creds)
	}
	if stub.meAuth != "Bearer "+agentSignupTestToken {
		t.Errorf("/auth/me auth = %q", stub.meAuth)
	}
	for _, want := range []string{stub.URL + "/claim/CLAIMTOKEN", "BCDF-GHJK-LMNP", stub.URL + "/activate", "2026-12-30T10:00:00Z",
		"Show your human the claim link", "pad bootstrap --workspace claude-workspace"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, agentSignupTestToken) {
		t.Errorf("output prints the token:\n%s", out)
	}
	if fi, err := os.Stat(filepath.Join(home, ".pad", "credentials.json")); err != nil || fi.Mode().Perm() != 0600 {
		t.Errorf("credentials file: %v %v", fi, err)
	}
}

func TestAuthSignupAgent_RequiresAcceptTerms(t *testing.T) {
	stub, _ := setupAgentSignupEnv(t)
	out, _, err := runAgentSignup(t, "table", "--agent", "--name", "Claude")
	if err == nil || !strings.Contains(err.Error(), "--accept-terms") {
		t.Fatalf("err = %v, want one naming --accept-terms", err)
	}
	if stub.posts != 0 {
		t.Errorf("%d signup POSTs without --accept-terms", stub.posts)
	}
	for _, want := range []string{"https://example.com/agent-terms", "30 days", "items_per_workspace"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if readSavedCreds(t, stub.URL) != nil {
		t.Error("credentials saved without a signup")
	}

	// Without --agent the command points at the web registration.
	_, _, err = runAgentSignup(t, "table", "--name", "Claude", "--accept-terms")
	if err == nil || !strings.Contains(err.Error(), stub.URL+"/register") {
		t.Fatalf("err = %v, want one pointing at /register", err)
	}
	if stub.posts != 0 {
		t.Errorf("%d signup POSTs without --agent", stub.posts)
	}
}

func TestAuthSignupAgent_RefusesExistingCredentials(t *testing.T) {
	stub, home := setupAgentSignupEnv(t)
	writeCredStore(t, home, stub.URL, "padsess_existing")
	_, _, err := runAgentSignup(t, "table", "--agent", "--name", "Claude", "--accept-terms")
	if err == nil || !strings.Contains(err.Error(), "logout") {
		t.Fatalf("err = %v, want a refusal naming logout", err)
	}
	if stub.posts != 0 {
		t.Errorf("%d signup POSTs over existing credentials", stub.posts)
	}
	if c := readSavedCreds(t, stub.URL); c == nil || c.Token != "padsess_existing" {
		t.Errorf("existing credentials changed: %+v", c)
	}
}

func TestAuthSignupAgent_WarnsUnderPADToken(t *testing.T) {
	stub, _ := setupAgentSignupEnv(t)
	t.Setenv("PAD_TOKEN", "pad_envtoken")
	_, stderr, err := runAgentSignup(t, "table", "--agent", "--name", "Claude", "--accept-terms")
	if err != nil {
		t.Fatalf("signup: %v", err)
	}
	if !strings.Contains(stderr, "PAD_TOKEN") {
		t.Errorf("no PAD_TOKEN warning on stderr: %q", stderr)
	}
	if stub.postAuth != "" {
		t.Errorf("signup POST sent PAD_TOKEN: %q", stub.postAuth)
	}
}

func TestAuthSignupAgent_DisabledServer404(t *testing.T) {
	stub, _ := setupAgentSignupEnv(t)
	stub.off = true
	_, _, err := runAgentSignup(t, "table", "--agent", "--name", "Claude", "--accept-terms")
	if err == nil || !strings.Contains(err.Error(), "agent signup is not enabled on "+stub.URL) {
		t.Fatalf("err = %v", err)
	}
	if stub.posts != 0 {
		t.Errorf("%d POSTs to a server with signup off", stub.posts)
	}
}

func TestAuthSignupAgent_JSONRedactsToken(t *testing.T) {
	stub, _ := setupAgentSignupEnv(t)
	out, _, err := runAgentSignup(t, "json", "--agent", "--name", "Claude", "--accept-terms")
	if err != nil {
		t.Fatalf("signup: %v", err)
	}
	if strings.Contains(out, agentSignupTestToken) {
		t.Fatalf("JSON output carries the token:\n%s", out)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	if _, ok := got["token"]; ok {
		t.Error("token key present")
	}
	if got["credentials_saved"] != true {
		t.Errorf("credentials_saved = %v", got["credentials_saved"])
	}
	mcp, _ := got["mcp"].(map[string]any)
	if mcp == nil || mcp["url"] != stub.URL+"/mcp" {
		t.Errorf("mcp = %v", got["mcp"])
	}
	if _, ok := mcp["header"]; ok {
		t.Error("mcp.header present")
	}
	claim, _ := got["claim"].(map[string]any)
	if claim == nil || claim["code"] != "BCDF-GHJK-LMNP" {
		t.Errorf("claim = %v", got["claim"])
	}
	if c := readSavedCreds(t, stub.URL); c == nil || c.Token != agentSignupTestToken {
		t.Errorf("credentials not saved: %+v", c)
	}
}

func TestAuthClaimLink_Prints(t *testing.T) {
	stub, home := setupAgentSignupEnv(t)
	writeCredStore(t, home, stub.URL, agentSignupTestToken)
	out, _, err := runAuthLeaf(t, authClaimLinkCmd(), "table")
	if err != nil {
		t.Fatalf("claim-link: %v", err)
	}
	for _, want := range []string{stub.URL + "/claim/FRESH", "QRST-VWXZ-BCDF", stub.URL + "/activate", "2026-12-30T10:00:00Z", "Show your human"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	out, _, err = runAuthLeaf(t, authClaimLinkCmd(), "json")
	if err != nil {
		t.Fatalf("claim-link json: %v", err)
	}
	var got struct {
		Claim struct {
			URL string `json:"url"`
		} `json:"claim"`
		Directive string `json:"directive"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || got.Claim.URL != stub.URL+"/claim/FRESH" || got.Directive == "" {
		t.Errorf("json = %s (%v)", out, err)
	}
}

func TestAuthClaimLink_NotUnclaimedMarker(t *testing.T) {
	stub, home := setupAgentSignupEnv(t)
	writeCredStore(t, home, stub.URL, "padsess_human")
	stub.rotate404 = true
	_, stderr, err := runAuthLeaf(t, authClaimLinkCmd(), "json")
	if err == nil {
		t.Fatal("claim-link on an ordinary account returned nil")
	}
	marker := cli.StructuredErrorMarker + `{"error":{"code":"account_not_unclaimed"`
	if !strings.Contains(stderr, marker) {
		t.Errorf("stderr lacks the account_not_unclaimed marker: %q", stderr)
	}
	if !strings.Contains(err.Error(), "No unclaimed account") {
		t.Errorf("err = %v", err)
	}
}

func TestAuthClaimLink_RateLimitedMarker(t *testing.T) {
	stub, home := setupAgentSignupEnv(t)
	writeCredStore(t, home, stub.URL, agentSignupTestToken)
	stub.rotate429 = true
	_, _, err := runAuthLeaf(t, authClaimLinkCmd(), "json")
	if err == nil {
		t.Fatal("429 returned nil")
	}
	var buf strings.Builder
	writeRootStructuredError(&buf, err)
	if !strings.Contains(buf.String(), `"code":"rate_limited"`) {
		t.Errorf("root marker for the 429 = %q", buf.String())
	}
}

func TestAuthSignupAgent_FreshConfigSavesClientConfig(t *testing.T) {
	t.Run("table", func(t *testing.T) {
		stub, home := setupAgentSignupFreshConfig(t)
		out, stderr, err := runAgentSignupWithURL(t, "table", stub.URL, "--agent", "--name", "Claude", "--accept-terms")
		if err != nil {
			t.Fatalf("signup: %v", err)
		}
		if stderr != "" {
			t.Errorf("unexpected stderr: %q", stderr)
		}
		cfgPath := filepath.Join(home, ".pad", "config.toml")
		if _, err := os.Stat(cfgPath); err != nil {
			t.Fatalf("expected config file at %s: %v", cfgPath, err)
		}
		loaded, err := config.Load()
		if err != nil {
			t.Fatalf("config.Load: %v", err)
		}
		if !loaded.LoadedFromFile || !loaded.IsConfigured() {
			t.Fatalf("reloaded config not configured from file: LoadedFromFile=%v IsConfigured=%v", loaded.LoadedFromFile, loaded.IsConfigured())
		}
		if loaded.Mode != config.ModeRemote {
			t.Errorf("mode = %q, want %q", loaded.Mode, config.ModeRemote)
		}
		if loaded.URL != stub.URL || loaded.BaseURL() != stub.URL {
			t.Errorf("url=%q baseURL=%q, want %q", loaded.URL, loaded.BaseURL(), stub.URL)
		}
		// Follow-up command without --url resolves through getConfiguredConfig.
		nextCfg := getConfiguredConfig()
		if !nextCfg.IsConfigured() || nextCfg.BaseURL() != stub.URL {
			t.Errorf("getConfiguredConfig() IsConfigured=%v BaseURL=%q, want true and %q", nextCfg.IsConfigured(), nextCfg.BaseURL(), stub.URL)
		}
		if !strings.Contains(out, "Next: pad bootstrap --workspace claude-workspace") {
			t.Errorf("output lacks plain Next line:\n%s", out)
		}
		if strings.Contains(out, "--url") {
			t.Errorf("Next line unexpectedly carries --url:\n%s", out)
		}
	})

	t.Run("json", func(t *testing.T) {
		stub, home := setupAgentSignupFreshConfig(t)
		out, stderr, err := runAgentSignupWithURL(t, "json", stub.URL, "--agent", "--name", "Claude", "--accept-terms")
		if err != nil {
			t.Fatalf("signup: %v", err)
		}
		if stderr != "" {
			t.Errorf("unexpected stderr: %q", stderr)
		}
		if strings.Contains(out, agentSignupTestToken) {
			t.Fatalf("JSON output carries the token:\n%s", out)
		}
		var got map[string]any
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("not JSON: %v\n%s", err, out)
		}
		if got["credentials_saved"] != true {
			t.Errorf("credentials_saved = %v, want true", got["credentials_saved"])
		}
		if got["config_saved"] != true {
			t.Errorf("config_saved = %v, want true", got["config_saved"])
		}
		if _, err := os.Stat(filepath.Join(home, ".pad", "config.toml")); err != nil {
			t.Fatalf("expected config.toml: %v", err)
		}
	})
}

func TestAuthSignupAgent_ExistingConfigUnchanged(t *testing.T) {
	initial := []byte("mode = \"remote\"\nurl = \"https://other.example.com\"\n")

	t.Run("table", func(t *testing.T) {
		stub, home := setupAgentSignupFreshConfig(t)
		cfgDir := filepath.Join(home, ".pad")
		if err := os.MkdirAll(cfgDir, 0700); err != nil {
			t.Fatal(err)
		}
		cfgPath := filepath.Join(cfgDir, "config.toml")
		if err := os.WriteFile(cfgPath, initial, 0600); err != nil {
			t.Fatal(err)
		}

		out, stderr, err := runAgentSignupWithURL(t, "table", stub.URL, "--agent", "--name", "Claude", "--accept-terms")
		if err != nil {
			t.Fatalf("signup: %v", err)
		}
		if stderr != "" {
			t.Errorf("unexpected stderr: %q", stderr)
		}
		gotBytes, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(gotBytes) != string(initial) {
			t.Errorf("config.toml modified:\ngot:\n%s\nwant:\n%s", gotBytes, initial)
		}
		wantNext := "Next: pad bootstrap --url " + stub.URL + " --workspace claude-workspace"
		if !strings.Contains(out, wantNext) {
			t.Errorf("output lacks %q:\n%s", wantNext, out)
		}
	})

	t.Run("json", func(t *testing.T) {
		stub, home := setupAgentSignupFreshConfig(t)
		cfgDir := filepath.Join(home, ".pad")
		if err := os.MkdirAll(cfgDir, 0700); err != nil {
			t.Fatal(err)
		}
		cfgPath := filepath.Join(cfgDir, "config.toml")
		if err := os.WriteFile(cfgPath, initial, 0600); err != nil {
			t.Fatal(err)
		}

		out, stderr, err := runAgentSignupWithURL(t, "json", stub.URL, "--agent", "--name", "Claude", "--accept-terms")
		if err != nil {
			t.Fatalf("signup: %v", err)
		}
		if stderr != "" {
			t.Errorf("unexpected stderr: %q", stderr)
		}
		gotBytes, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(gotBytes) != string(initial) {
			t.Errorf("config.toml modified:\ngot:\n%s\nwant:\n%s", gotBytes, initial)
		}
		var got map[string]any
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("not JSON: %v\n%s", err, out)
		}
		if got["credentials_saved"] != true {
			t.Errorf("credentials_saved = %v, want true", got["credentials_saved"])
		}
		if got["config_saved"] != false {
			t.Errorf("config_saved = %v, want false", got["config_saved"])
		}
	})
}

func TestAuthSignupAgent_EnvConfigWritesNoFile(t *testing.T) {
	t.Run("table", func(t *testing.T) {
		_, home := setupAgentSignupEnv(t)
		out, _, err := runAgentSignup(t, "table", "--agent", "--name", "Claude", "--accept-terms")
		if err != nil {
			t.Fatalf("signup: %v", err)
		}
		if _, err := os.Stat(filepath.Join(home, ".pad", "config.toml")); !os.IsNotExist(err) {
			t.Errorf("config.toml should not be written when PAD_URL is set (stat err = %v)", err)
		}
		if !strings.Contains(out, "Next: pad bootstrap --workspace claude-workspace") {
			t.Errorf("output lacks plain Next line:\n%s", out)
		}
		if strings.Contains(out, "--url") {
			t.Errorf("Next line unexpectedly carries --url:\n%s", out)
		}
	})

	t.Run("json", func(t *testing.T) {
		_, home := setupAgentSignupEnv(t)
		out, _, err := runAgentSignup(t, "json", "--agent", "--name", "Claude", "--accept-terms")
		if err != nil {
			t.Fatalf("signup: %v", err)
		}
		if _, err := os.Stat(filepath.Join(home, ".pad", "config.toml")); !os.IsNotExist(err) {
			t.Errorf("config.toml should not be written when PAD_URL is set (stat err = %v)", err)
		}
		var got map[string]any
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("not JSON: %v\n%s", err, out)
		}
		if got["credentials_saved"] != true {
			t.Errorf("credentials_saved = %v, want true", got["credentials_saved"])
		}
		if got["config_saved"] != false {
			t.Errorf("config_saved = %v, want false", got["config_saved"])
		}
	})
}

func TestAuthSignupAgent_PreviewAndRefusalsWriteNoConfig(t *testing.T) {
	assertNoConfig := func(t *testing.T, home string) {
		t.Helper()
		if _, err := os.Stat(filepath.Join(home, ".pad", "config.toml")); !os.IsNotExist(err) {
			t.Errorf("config.toml unexpectedly exists (stat err = %v)", err)
		}
	}

	t.Run("preview without accept-terms", func(t *testing.T) {
		stub, home := setupAgentSignupFreshConfig(t)
		_, _, err := runAgentSignupWithURL(t, "table", stub.URL, "--agent", "--name", "Claude")
		if err == nil || !strings.Contains(err.Error(), "--accept-terms") {
			t.Fatalf("err = %v, want one naming --accept-terms", err)
		}
		assertNoConfig(t, home)
		if readSavedCreds(t, stub.URL) != nil {
			t.Error("credentials saved on preview")
		}
		if _, err := os.Stat(filepath.Join(home, ".pad", "credentials.json")); !os.IsNotExist(err) {
			t.Errorf("credentials.json unexpectedly exists (stat err = %v)", err)
		}
	})

	t.Run("missing --agent", func(t *testing.T) {
		stub, home := setupAgentSignupFreshConfig(t)
		_, _, err := runAgentSignupWithURL(t, "table", stub.URL, "--name", "Claude", "--accept-terms")
		if err == nil {
			t.Fatal("expected error without --agent")
		}
		assertNoConfig(t, home)
	})

	t.Run("missing --name", func(t *testing.T) {
		stub, home := setupAgentSignupFreshConfig(t)
		_, _, err := runAgentSignupWithURL(t, "table", stub.URL, "--agent", "--accept-terms")
		if err == nil {
			t.Fatal("expected error without --name")
		}
		assertNoConfig(t, home)
	})

	t.Run("disabled server 404", func(t *testing.T) {
		stub, home := setupAgentSignupFreshConfig(t)
		stub.off = true
		_, _, err := runAgentSignupWithURL(t, "table", stub.URL, "--agent", "--name", "Claude", "--accept-terms")
		if err == nil {
			t.Fatal("expected error on 404")
		}
		assertNoConfig(t, home)
	})

	t.Run("existing credentials refused", func(t *testing.T) {
		stub, home := setupAgentSignupFreshConfig(t)
		writeCredStore(t, home, stub.URL, "padsess_existing")
		_, _, err := runAgentSignupWithURL(t, "table", stub.URL, "--agent", "--name", "Claude", "--accept-terms")
		if err == nil || !strings.Contains(err.Error(), "logout") {
			t.Fatalf("err = %v, want refusal naming logout", err)
		}
		assertNoConfig(t, home)
	})
}

func TestAuthSignupAgent_ConfigSaveFailureWarnsAndContinues(t *testing.T) {
	injectFailure := func(t *testing.T) {
		t.Helper()
		prev := saveAgentSignupConfigFile
		saveAgentSignupConfigFile = func(*config.Config) error {
			return errors.New("disk full")
		}
		t.Cleanup(func() { saveAgentSignupConfigFile = prev })
	}

	t.Run("table", func(t *testing.T) {
		stub, _ := setupAgentSignupFreshConfig(t)
		injectFailure(t)

		out, stderr, err := runAgentSignupWithURL(t, "table", stub.URL, "--agent", "--name", "Claude", "--accept-terms")
		if err != nil {
			t.Fatalf("signup failed on config save error: %v", err)
		}
		if c := readSavedCreds(t, stub.URL); c == nil || c.Token != agentSignupTestToken {
			t.Fatalf("credentials not saved: %+v", c)
		}
		lines := strings.Split(strings.TrimRight(stderr, "\n"), "\n")
		if len(lines) != 1 || !strings.Contains(lines[0], "pad auth configure") {
			t.Errorf("stderr = %q, want one warning line naming pad auth configure", stderr)
		}
		wantNext := "Next: pad bootstrap --url " + stub.URL + " --workspace claude-workspace"
		if !strings.Contains(out, wantNext) {
			t.Errorf("output lacks %q:\n%s", wantNext, out)
		}
	})

	t.Run("json", func(t *testing.T) {
		stub, _ := setupAgentSignupFreshConfig(t)
		injectFailure(t)

		out, stderr, err := runAgentSignupWithURL(t, "json", stub.URL, "--agent", "--name", "Claude", "--accept-terms")
		if err != nil {
			t.Fatalf("signup failed on config save error: %v", err)
		}
		if strings.Contains(out, agentSignupTestToken) {
			t.Fatalf("JSON output carries the token:\n%s", out)
		}
		lines := strings.Split(strings.TrimRight(stderr, "\n"), "\n")
		if len(lines) != 1 || !strings.Contains(lines[0], "pad auth configure") {
			t.Errorf("stderr = %q, want one warning line naming pad auth configure", stderr)
		}
		var got map[string]any
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatalf("not JSON: %v\n%s", err, out)
		}
		if got["credentials_saved"] != true {
			t.Errorf("credentials_saved = %v, want true", got["credentials_saved"])
		}
		if got["config_saved"] != false {
			t.Errorf("config_saved = %v, want false", got["config_saved"])
		}
	})
}

func TestAuthSignupConfigureValuesForBaseURL(t *testing.T) {
	tests := []struct {
		name     string
		base     string
		wantMode string
		wantURL  string
	}{
		{
			name:     "cloud exact",
			base:     config.CloudBaseURL,
			wantMode: config.ModeCloud,
			wantURL:  config.CloudBaseURL,
		},
		{
			name:     "cloud with trailing slash",
			base:     config.CloudBaseURL + "/",
			wantMode: config.ModeCloud,
			wantURL:  config.CloudBaseURL,
		},
		{
			name:     "remote host",
			base:     "https://pad.example.com",
			wantMode: config.ModeRemote,
			wantURL:  "https://pad.example.com",
		},
		{
			name:     "remote with trailing slash",
			base:     "http://127.0.0.1:7777/",
			wantMode: config.ModeRemote,
			wantURL:  "http://127.0.0.1:7777",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			values, err := configureValuesForBaseURL(tc.base)
			if err != nil {
				t.Fatalf("configureValuesForBaseURL(%q): %v", tc.base, err)
			}
			if values.Mode != tc.wantMode {
				t.Errorf("values.Mode = %q, want %q", values.Mode, tc.wantMode)
			}
			cfg := config.DefaultConfig()
			if err := applyConfigureValues(cfg, &values); err != nil {
				t.Fatalf("applyConfigureValues: %v", err)
			}
			if cfg.Mode != tc.wantMode || cfg.URL != tc.wantURL {
				t.Errorf("applied mode=%q url=%q, want mode=%q url=%q", cfg.Mode, cfg.URL, tc.wantMode, tc.wantURL)
			}
		})
	}
}

// A server chosen only by the directory's .pad.toml must not become the
// global default: PAD_TOKEN is withheld only from .pad.toml overrides, so
// promoting the URL into config.toml would send the env token there.
func TestAuthSignupAgent_PadTomlURLNotPersisted(t *testing.T) {
	for _, format := range []string{"table", "json"} {
		t.Run(format, func(t *testing.T) {
			stub, home := setupAgentSignupFreshConfig(t)
			t.Chdir(t.TempDir())
			writePadTomlURL(t, stub.URL)
			out, _, err := runAgentSignup(t, format, "--agent", "--name", "Claude", "--accept-terms")
			if err != nil {
				t.Fatalf("signup: %v", err)
			}
			if stub.posts != 1 {
				t.Fatalf("signup did not reach the .pad.toml server (%d posts)", stub.posts)
			}
			if _, err := os.Stat(filepath.Join(home, ".pad", "config.toml")); !os.IsNotExist(err) {
				t.Fatalf("config.toml written from a .pad.toml URL (stat err = %v)", err)
			}
			if format == "json" {
				var got map[string]any
				if err := json.Unmarshal([]byte(out), &got); err != nil {
					t.Fatalf("not JSON: %v\n%s", err, out)
				}
				if got["config_saved"] != false {
					t.Errorf("config_saved = %v, want false", got["config_saved"])
				}
				return
			}
			// Run from this directory, the plain command reaches the
			// .pad.toml server; --url would make it an explicit choice and
			// send PAD_TOKEN there.
			if want := "Next: pad bootstrap --workspace claude-workspace"; !strings.Contains(out, want) {
				t.Errorf("output lacks %q:\n%s", want, out)
			}
			if strings.Contains(out, "--url") {
				t.Errorf("Next line carries --url for a .pad.toml server:\n%s", out)
			}
		})
	}
}

func TestAgentSignupNextCommand_QuotesUnsafe(t *testing.T) {
	cases := []struct {
		base, slug string
		resolves   bool
		want       string
	}{
		{"https://app.getpad.dev", "w-1", true, "pad bootstrap --workspace w-1"},
		{"https://pad.example.com:8443/", "w", false, "pad bootstrap --url https://pad.example.com:8443 --workspace w"},
		{"https://x.test/$(touch pwned)", "w", false, `pad bootstrap --url 'https://x.test/$(touch pwned)' --workspace w`},
		{"https://x.test/a'b", "w;rm", false, `pad bootstrap --url 'https://x.test/a'\''b' --workspace 'w;rm'`},
	}
	for _, c := range cases {
		if got := agentSignupNextCommand(c.base, c.slug, c.resolves); got != c.want {
			t.Errorf("agentSignupNextCommand(%q, %q, %v) = %q, want %q", c.base, c.slug, c.resolves, got, c.want)
		}
	}
}

// An explicit --url that the global config also names still needs --url in
// the hint when the directory's .pad.toml points the plain command elsewhere.
func TestAuthSignupAgent_PadTomlElsewhereKeepsURL(t *testing.T) {
	stub, home := setupAgentSignupFreshConfig(t)
	cfgDir := filepath.Join(home, ".pad")
	if err := os.MkdirAll(cfgDir, 0700); err != nil {
		t.Fatal(err)
	}
	initial := []byte("mode = \"remote\"\nurl = \"" + stub.URL + "\"\n")
	if err := os.WriteFile(filepath.Join(cfgDir, "config.toml"), initial, 0600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	writePadTomlURL(t, "http://127.0.0.1:9")
	out, _, err := runAgentSignupWithURL(t, "table", stub.URL, "--agent", "--name", "Claude", "--accept-terms")
	if err != nil {
		t.Fatalf("signup: %v", err)
	}
	if want := "Next: pad bootstrap --url " + stub.URL + " --workspace claude-workspace"; !strings.Contains(out, want) {
		t.Errorf("output lacks %q:\n%s", want, out)
	}
}
