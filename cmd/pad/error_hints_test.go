package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/PerpetualSoftware/pad/internal/cli"
	"github.com/PerpetualSoftware/pad/internal/config"
)

func lastNonEmptyLine(s string) string {
	lines := strings.Split(s, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if trimmed := strings.TrimSpace(lines[i]); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func TestUnknownSubcommandHint(t *testing.T) {
	preserveRootFlagGlobals(t)
	t.Setenv("PAD_NO_HINTS", "")

	t.Run("item lst keeps error text and hints pad item list", func(t *testing.T) {
		root := newRootCmd()
		var out, errBuf bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&errBuf)
		root.SetArgs([]string{"item", "lst"})

		cmd, err := root.ExecuteC()
		if err == nil {
			t.Fatal("expected error for `pad item lst`, got nil")
		}
		wantErr := `unknown command "lst" for "pad item"`
		if err.Error() != wantErr {
			t.Errorf("err.Error() = %q, want %q", err.Error(), wantErr)
		}
		writeHintLine(&errBuf, cmd, err)
		gotLast := lastNonEmptyLine(errBuf.String())
		wantHint := "Hint: did you mean: pad item list?"
		if gotLast != wantHint {
			t.Errorf("last stderr line = %q, want %q\nfull stderr:\n%s", gotLast, wantHint, errBuf.String())
		}
	})

	t.Run("item link keeps TASK-4987 text and wins over new suggestion", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := runRoot([]string{"item", "link", "TASK-1", "IDEA-2"}, &out, &errBuf)
		if code == 0 {
			t.Fatal("expected nonzero exit for `pad item link`")
		}
		stderr := errBuf.String()
		if !strings.Contains(stderr, `unknown command "link" for "pad item"; to link items use:`) {
			t.Errorf("expected TASK-4987 text in stderr, got:\n%s", stderr)
		}
		if strings.Contains(stderr, "Hint:") {
			t.Errorf("expected no extra Hint line for `pad item link`, got:\n%s", stderr)
		}
	})

	t.Run("destructive subcommands are never suggested", func(t *testing.T) {
		for _, typo := range []string{"delet", "mve", "restr", "bulk-updat"} {
			var out, errBuf bytes.Buffer
			_ = runRoot([]string{"item", typo}, &out, &errBuf)
			last := lastNonEmptyLine(errBuf.String())
			for _, forbidden := range []string{"delete", "move", "restore", "bulk-update", "purge"} {
				if strings.HasPrefix(last, "Hint:") && strings.Contains(last, forbidden) {
					t.Errorf("typo %q suggested destructive command %q: %q", typo, forbidden, last)
				}
			}
		}
	})
}

func TestRootGuessHint(t *testing.T) {
	preserveRootFlagGlobals(t)
	t.Setenv("PAD_NO_HINTS", "")

	cases := []struct {
		arg      string
		wantHint string
	}{
		{"version", "Hint: pad --version"},
		{"list", "Hint: pad item list <collection>"},
		{"show", "Hint: pad item show <ref>"},
		{"create", `Hint: pad item create <collection> "title"`},
		{"comment", `Hint: pad item comment <ref> "message"`},
		{"search", "Hint: pad item search <query>"},
		{"status", "Hint: pad project dashboard"},
	}

	for _, tc := range cases {
		t.Run(tc.arg, func(t *testing.T) {
			var out, errBuf bytes.Buffer
			code := runRoot([]string{tc.arg}, &out, &errBuf)
			if code == 0 {
				t.Fatalf("expected nonzero exit for `pad %s`", tc.arg)
			}
			gotLast := lastNonEmptyLine(errBuf.String())
			if gotLast != tc.wantHint {
				t.Errorf("last stderr line = %q, want %q\nfull stderr:\n%s", gotLast, tc.wantHint, errBuf.String())
			}
		})
	}
}

func TestRootGuessTargetsExist(t *testing.T) {
	if len(rootGuessTable) == 0 {
		t.Fatal("rootGuessTable is empty")
	}
	root := newRootCmd()
	root.InitDefaultVersionFlag()

	for key, entry := range rootGuessTable {
		t.Run(key, func(t *testing.T) {
			if entry.flag != "" {
				if f := root.Flags().Lookup(entry.flag); f == nil {
					t.Errorf("root guess %q targets missing root flag --%s", key, entry.flag)
				}
				return
			}
			if len(entry.path) == 0 {
				t.Fatalf("root guess %q has neither flag nor command path", key)
			}
			found, rem, err := root.Find(entry.path)
			if err != nil {
				t.Fatalf("root.Find(%v) error: %v", entry.path, err)
			}
			if len(rem) != 0 {
				t.Fatalf("root.Find(%v) left unmatched args %v", entry.path, rem)
			}
			wantPath := "pad " + strings.Join(entry.path, " ")
			if found == nil || found.CommandPath() != wantPath {
				t.Fatalf("root.Find(%v) resolved to %v, want %q", entry.path, found, wantPath)
			}
		})
	}
}

func TestFlagHintCommentBody(t *testing.T) {
	preserveRootFlagGlobals(t)
	t.Setenv("PAD_NO_HINTS", "")

	for _, args := range [][]string{
		{"item", "comment", "TASK-5", "--body", "hello"},
		{"item", "comment", "TASK-5", "--message", "hello"},
		{"item", "comment", "TASK-5", "--text", "hello"},
		{"item", "comment", "TASK-5", "-m", "hello"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			var out, errBuf bytes.Buffer
			code := runRoot(args, &out, &errBuf)
			if code == 0 {
				t.Fatalf("expected nonzero exit for %v", args)
			}
			stderr := errBuf.String()
			if !strings.Contains(stderr, "Usage:") {
				t.Errorf("expected usage block on flag error, got:\n%s", stderr)
			}
			last := lastNonEmptyLine(stderr)
			if !strings.HasPrefix(last, "Hint: ") {
				t.Fatalf("expected trailing Hint line, got %q\nfull stderr:\n%s", last, stderr)
			}
			if !strings.Contains(last, "second argument") || !strings.Contains(last, "pad item comment <ref> [message]") || !strings.Contains(last, "--stdin") {
				t.Errorf("hint %q should name message argument, command use, and --stdin", last)
			}
		})
	}

	t.Run("create with --body hints --content or --stdin", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		_ = runRoot([]string{"item", "create", "tasks", "Title", "--body", "hello"}, &out, &errBuf)
		last := lastNonEmptyLine(errBuf.String())
		want := `Hint: use --content "..." or --stdin`
		if last != want {
			t.Errorf("last stderr line = %q, want %q", last, want)
		}
	})

	t.Run("create with --fields hints --field", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		_ = runRoot([]string{"item", "create", "tasks", "Title", "--fields", "a=b"}, &out, &errBuf)
		last := lastNonEmptyLine(errBuf.String())
		want := "Hint: use --field key=value (repeatable)"
		if last != want {
			t.Errorf("last stderr line = %q, want %q", last, want)
		}
	})
}

func TestFlagHintNearest(t *testing.T) {
	preserveRootFlagGlobals(t)
	t.Setenv("PAD_NO_HINTS", "")

	var out, errBuf bytes.Buffer
	code := runRoot([]string{"item", "list", "--workpace", "acme"}, &out, &errBuf)
	if code == 0 {
		t.Fatal("expected nonzero exit for unknown flag --workpace")
	}
	last := lastNonEmptyLine(errBuf.String())
	want := "Hint: did you mean --workspace?"
	if last != want {
		t.Errorf("last stderr line = %q, want %q\nfull stderr:\n%s", last, want, errBuf.String())
	}

	t.Run("unmatched unknown flag produces no hint", func(t *testing.T) {
		var out2, errBuf2 bytes.Buffer
		_ = runRoot([]string{"item", "list", "--zzzzzz"}, &out2, &errBuf2)
		if strings.Contains(errBuf2.String(), "Hint:") {
			t.Errorf("expected no hint for --zzzzzz, got:\n%s", errBuf2.String())
		}
	})
}

func TestHintsDisabled(t *testing.T) {
	preserveRootFlagGlobals(t)
	t.Setenv("PAD_NO_HINTS", "")

	t.Run("flag suppresses hint", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := runRoot([]string{"--no-hints", "item", "lst"}, &out, &errBuf)
		if code == 0 {
			t.Fatal("expected nonzero exit")
		}
		if strings.Contains(errBuf.String(), "Hint:") {
			t.Errorf("expected no Hint line with --no-hints, got:\n%s", errBuf.String())
		}
	})

	for _, val := range []string{"1", "true", "TRUE", "yes", "Yes"} {
		t.Run("env PAD_NO_HINTS="+val, func(t *testing.T) {
			t.Setenv("PAD_NO_HINTS", val)
			var out, errBuf bytes.Buffer
			_ = runRoot([]string{"item", "lst"}, &out, &errBuf)
			if strings.Contains(errBuf.String(), "Hint:") {
				t.Errorf("expected no Hint line with PAD_NO_HINTS=%s, got:\n%s", val, errBuf.String())
			}
		})
	}

	t.Run("argv --no-hints after a flag parse failure still suppresses hint", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		_ = runRoot([]string{"item", "comment", "TASK-5", "--body", "hi", "--no-hints"}, &out, &errBuf)
		if strings.Contains(errBuf.String(), "Hint:") {
			t.Errorf("expected no Hint line when --no-hints follows unknown flag, got:\n%s", errBuf.String())
		}
	})

	t.Run("--no-hints after bare -- is not honored", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		_ = runRoot([]string{"item", "comment", "TASK-5", "--body", "hi", "--", "--no-hints"}, &out, &errBuf)
		last := lastNonEmptyLine(errBuf.String())
		if !strings.HasPrefix(last, "Hint: ") {
			t.Errorf("expected Hint line when --no-hints appears after --, got:\n%s", errBuf.String())
		}
	})

	t.Run("--format json keeps stdout empty on error and writes hint to stderr", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := runRoot([]string{"--format", "json", "item", "lst"}, &out, &errBuf)
		if code == 0 {
			t.Fatal("expected nonzero exit")
		}
		if out.Len() != 0 {
			t.Errorf("expected empty stdout under --format json on error, got %q", out.String())
		}
		if lastNonEmptyLine(errBuf.String()) != "Hint: did you mean: pad item list?" {
			t.Errorf("expected Hint on stderr, got:\n%s", errBuf.String())
		}
	})

	t.Run("root help shows --no-hints", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := runRoot([]string{"--help"}, &out, &errBuf)
		if code != 0 {
			t.Fatalf("expected exit 0 for --help, got %d; stderr: %s", code, errBuf.String())
		}
		if !strings.Contains(out.String(), "--no-hints") {
			t.Errorf("root --help output missing --no-hints:\n%s", out.String())
		}
	})
}

func TestWriteHintLineLast(t *testing.T) {
	preserveRootFlagGlobals(t)
	t.Setenv("PAD_NO_HINTS", "")

	apiErr := &cli.APIError{
		Code:    "not_found",
		Message: "Item not found",
		Hint:    `did you mean item "TASK-12"?`,
	}
	err := &cli.OpKeyError{Key: "op-key-123", Err: apiErr}

	t.Run("hint prints after structured error and op-key line", func(t *testing.T) {
		var stderr bytes.Buffer
		writeRootStructuredError(&stderr, err)
		writeHintLine(&stderr, nil, err)

		lines := strings.Split(strings.TrimRight(stderr.String(), "\n"), "\n")
		if len(lines) < 2 {
			t.Fatalf("expected op-key line and hint line, got:\n%s", stderr.String())
		}
		if !strings.Contains(lines[len(lines)-2], "op-key-123") {
			t.Errorf("expected op-key line immediately before hint, got lines=%q", lines)
		}
		want := `Hint: did you mean item "TASK-12"?`
		if lines[len(lines)-1] != want {
			t.Errorf("last line = %q, want %q", lines[len(lines)-1], want)
		}
	})

	t.Run("nothing printed when disabled while op-key line stays", func(t *testing.T) {
		t.Setenv("PAD_NO_HINTS", "1")
		var stderr bytes.Buffer
		writeRootStructuredError(&stderr, err)
		writeHintLine(&stderr, nil, err)

		got := stderr.String()
		if !strings.Contains(got, "op-key-123") {
			t.Errorf("expected op-key line untouched when hints disabled, got:\n%s", got)
		}
		if strings.Contains(got, "Hint:") {
			t.Errorf("expected no Hint line when disabled, got:\n%s", got)
		}
	})
}

func TestNoWorkspaceHint(t *testing.T) {
	t.Run("prints hint after existing Error line and exits 1", func(t *testing.T) {
		bin, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		// Run a command that calls getWorkspace() from an unlinked directory.
		// Using a dummy local URL avoids config errors before getWorkspace runs,
		// and item show calls getClient() then getWorkspace(); use a command or
		// a local stub server so getClient() succeeds and getWorkspace() fires.
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		}))
		defer srv.Close()

		cmd := exec.Command(bin, "--url", srv.URL, "item", "show", "TASK-1")
		cmd.Dir = t.TempDir()
		cmd.Env = append(os.Environ(), padHelperEnv+"=1", "HOME="+t.TempDir(), "PAD_NO_HINTS=")
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr

		runErr := cmd.Run()
		if runErr == nil {
			t.Fatal("expected exit status 1 when no workspace is linked")
		}
		var exitErr *exec.ExitError
		if !errors.As(runErr, &exitErr) || exitErr.ExitCode() != 1 {
			t.Fatalf("exit code = %v, want 1; stderr:\n%s", runErr, stderr.String())
		}
		lines := strings.Split(strings.TrimRight(stderr.String(), "\n"), "\n")
		if len(lines) < 2 {
			t.Fatalf("expected Error line and Hint line, got:\n%s", stderr.String())
		}
		if !strings.HasPrefix(lines[0], "Error: no workspace linked.") {
			t.Errorf("first line = %q, want Error: no workspace linked...", lines[0])
		}
		wantHint := "Hint: pass --workspace <slug> (pad workspace list shows yours), or run pad workspace link <slug> here"
		if lines[len(lines)-1] != wantHint {
			t.Errorf("last line = %q, want %q", lines[len(lines)-1], wantHint)
		}
	})

	t.Run("suppressed when hints disabled", func(t *testing.T) {
		preserveRootFlagGlobals(t)
		t.Setenv("PAD_NO_HINTS", "1")
		var buf bytes.Buffer
		writeWorkspaceDetectError(&buf, errors.New("no workspace linked. Run 'pad workspace init' to create one"))
		got := buf.String()
		if !strings.Contains(got, "Error: no workspace linked.") {
			t.Errorf("expected Error line, got %q", got)
		}
		if strings.Contains(got, "Hint:") {
			t.Errorf("expected no Hint line when disabled, got %q", got)
		}
	})
}

func TestWorkspaceGuessHint(t *testing.T) {
	preserveRootFlagGlobals(t)
	t.Setenv("PAD_NO_HINTS", "")

	newTestServer := func(t *testing.T, status int, workspaces []map[string]any) (*httptest.Server, *int) {
		t.Helper()
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v1/workspaces" {
				calls++
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				if status == http.StatusOK {
					_ = json.NewEncoder(w).Encode(workspaces)
				} else {
					_, _ = w.Write([]byte(`{"error":{"code":"internal","message":"boom"}}`))
				}
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))
		t.Cleanup(srv.Close)
		return srv, &calls
	}

	stubClient := func(t *testing.T, srv *httptest.Server) {
		t.Helper()
		prev := newWorkspaceHintClient
		newWorkspaceHintClient = func() *cli.Client {
			c := cli.NewClientFromURL(srv.URL)
			c.SetHTTPClient(srv.Client())
			return c
		}
		t.Cleanup(func() { newWorkspaceHintClient = prev })
	}

	t.Run("near slug suggests workspace", func(t *testing.T) {
		srv, calls := newTestServer(t, http.StatusOK, []map[string]any{
			{"slug": "acme"},
			{"slug": "docs"},
		})
		stubClient(t, srv)
		workspaceFlag = "acem"

		var stderr bytes.Buffer
		apiErr := &cli.APIError{
			Code:    "not_found",
			Message: "Workspace not found",
			Details: json.RawMessage(`{"scope":"workspace"}`),
		}
		writeHintLine(&stderr, nil, apiErr)
		if *calls != 1 {
			t.Errorf("workspace list calls = %d, want 1", *calls)
		}
		want := `Hint: did you mean workspace "acme"?`
		if got := lastNonEmptyLine(stderr.String()); got != want {
			t.Errorf("last line = %q, want %q", got, want)
		}
	})

	t.Run("near slug from detected .pad.toml suggests workspace", func(t *testing.T) {
		srv, calls := newTestServer(t, http.StatusOK, []map[string]any{
			{"slug": "acme"},
			{"slug": "docs"},
		})
		stubClient(t, srv)
		workspaceFlag = ""
		dir := t.TempDir()
		if err := cli.WriteWorkspaceLink(dir, "acem", ""); err != nil {
			t.Fatal(err)
		}
		t.Chdir(dir)

		var stderr bytes.Buffer
		apiErr := &cli.APIError{
			Code:    "not_found",
			Message: "Workspace not found",
			Details: json.RawMessage(`{"scope":"workspace"}`),
		}
		writeHintLine(&stderr, nil, apiErr)
		if *calls != 1 {
			t.Errorf("workspace list calls = %d, want 1", *calls)
		}
		want := `Hint: did you mean workspace "acme"?`
		if got := lastNonEmptyLine(stderr.String()); got != want {
			t.Errorf("last line = %q, want %q", got, want)
		}
	})

	t.Run("no near slug lists first 8 workspaces", func(t *testing.T) {
		ws := make([]map[string]any, 0, 10)
		for _, slug := range []string{"w1", "w2", "w3", "w4", "w5", "w6", "w7", "w8", "w9", "w10"} {
			ws = append(ws, map[string]any{"slug": slug})
		}
		srv, _ := newTestServer(t, http.StatusOK, ws)
		stubClient(t, srv)
		workspaceFlag = "completely-different"

		var stderr bytes.Buffer
		apiErr := &cli.APIError{
			Code:    "not_found",
			Message: "Workspace not found",
			Details: json.RawMessage(`{"scope":"workspace"}`),
		}
		writeHintLine(&stderr, nil, apiErr)
		want := "Hint: your workspaces: w1, w2, w3, w4, w5, w6, w7, w8"
		if got := lastNonEmptyLine(stderr.String()); got != want {
			t.Errorf("last line = %q, want %q", got, want)
		}
	})

	t.Run("lookup error prints no hint and nothing else", func(t *testing.T) {
		srv, _ := newTestServer(t, http.StatusInternalServerError, nil)
		stubClient(t, srv)
		workspaceFlag = "acem"

		var stderr bytes.Buffer
		apiErr := &cli.APIError{
			Code:    "not_found",
			Message: "Workspace not found",
			Details: json.RawMessage(`{"scope":"workspace"}`),
		}
		writeHintLine(&stderr, nil, apiErr)
		if stderr.Len() != 0 {
			t.Errorf("expected empty stderr on lookup error, got %q", stderr.String())
		}
	})

	t.Run("existing APIError.Hint wins without calling workspace list", func(t *testing.T) {
		srv, calls := newTestServer(t, http.StatusOK, []map[string]any{{"slug": "acme"}})
		stubClient(t, srv)
		workspaceFlag = "acem"

		var stderr bytes.Buffer
		apiErr := &cli.APIError{
			Code:    "not_found",
			Message: "Workspace not found",
			Hint:    "server hint wins",
			Details: json.RawMessage(`{"scope":"workspace"}`),
		}
		writeHintLine(&stderr, nil, apiErr)
		if *calls != 0 {
			t.Errorf("workspace list calls = %d, want 0 when APIError.Hint is set", *calls)
		}
		if got := lastNonEmptyLine(stderr.String()); got != "Hint: server hint wins" {
			t.Errorf("last line = %q, want %q", got, "Hint: server hint wins")
		}
	})
}

// suggestedNames pulls the command or flag names out of a "did you mean"
// hint, e.g. "did you mean: pad remind child list?" or "did you mean --a, --b?".
func suggestedNames(hint string) []string {
	hint = strings.TrimSuffix(strings.TrimSpace(hint), "?")
	hint = strings.TrimPrefix(hint, "did you mean:")
	hint = strings.TrimPrefix(hint, "did you mean")
	var out []string
	for _, part := range strings.Split(hint, ",") {
		fields := strings.Fields(part)
		if len(fields) == 0 {
			continue
		}
		out = append(out, strings.TrimPrefix(fields[len(fields)-1], "--"))
	}
	return out
}

func walkVisibleCommands(c *cobra.Command, fn func(*cobra.Command)) {
	for _, sub := range c.Commands() {
		if sub.Hidden {
			continue
		}
		fn(sub)
		walkVisibleCommands(sub, fn)
	}
}

func TestSubcommandHintNeverSuggestsDestructive(t *testing.T) {
	root := newRootCmd()
	checked := 0
	walkVisibleCommands(root, func(c *cobra.Command) {
		name := c.Name()
		if !isDestructiveCommandName(name) || len(name) < 3 || !c.HasParent() {
			return
		}
		input := name[:len(name)-1]
		hint := subcommandHint(c.Parent(), input)
		for _, s := range suggestedNames(hint) {
			if isDestructiveCommandName(s) {
				t.Errorf("%s %q: hint %q suggests destructive %q", c.Parent().CommandPath(), input, hint, s)
			}
		}
		checked++
	})
	if checked == 0 {
		t.Fatal("no destructive commands found in the tree; the census checked nothing")
	}

	remind, _, err := root.Find([]string{"remind", "child"})
	if err != nil {
		t.Fatalf("find pad remind child: %v", err)
	}
	if hint := subcommandHint(remind, "remov"); strings.Contains(hint, "remove") {
		t.Errorf("pad remind child remov: hint %q suggests remove", hint)
	}
}

func TestFlagHintNeverSuggestsDestructive(t *testing.T) {
	root := newRootCmd()
	checked := 0
	walkVisibleCommands(root, func(c *cobra.Command) {
		c.Flags().VisitAll(func(f *pflag.Flag) {
			if f.Hidden || !isDestructiveFlagName(f.Name) || len(f.Name) < 3 {
				return
			}
			input := f.Name[:len(f.Name)-1]
			hint := flagHint(c, input)
			for _, s := range suggestedNames(hint) {
				if isDestructiveFlagName(s) {
					t.Errorf("%s --%s: hint %q suggests destructive --%s", c.CommandPath(), input, hint, s)
				}
			}
			checked++
		})
	})
	if checked == 0 {
		t.Fatal("no destructive flags found in the tree; the census checked nothing")
	}
}

func TestSetRootStreamsLeavesProcessStreamsToCobra(t *testing.T) {
	root := newRootCmd()
	setRootStreams(root, os.Stdout, os.Stderr)
	if root.OutOrStderr() != io.Writer(os.Stderr) {
		t.Errorf("OutOrStderr() moved off stderr when runRoot got the process streams")
	}

	var out, errOut bytes.Buffer
	root = newRootCmd()
	setRootStreams(root, &out, &errOut)
	if root.OutOrStdout() != io.Writer(&out) || root.ErrOrStderr() != io.Writer(&errOut) {
		t.Errorf("custom writers were not applied")
	}
}

func TestUnauthorizedHint(t *testing.T) {
	preserveRootFlagGlobals(t)
	t.Setenv("PAD_NO_HINTS", "")

	stub := func(t *testing.T, cfg *config.Config, stored bool) {
		t.Helper()
		prevCfg := unauthorizedHintConfig
		prevStored := unauthorizedHintSignInStored
		unauthorizedHintConfig = func() *config.Config { return cfg }
		unauthorizedHintSignInStored = func(string) bool { return stored }
		t.Cleanup(func() {
			unauthorizedHintConfig = prevCfg
			unauthorizedHintSignInStored = prevStored
		})
	}

	localCfg := &config.Config{
		Mode:           config.ModeLocal,
		URL:            "http://127.0.0.1:7777",
		LoadedFromFile: true,
	}
	remoteCfg := &config.Config{
		Mode:           config.ModeRemote,
		URL:            "https://app.getpad.dev",
		LoadedFromFile: true,
	}

	unauthErr := &cli.APIError{
		Code:    "unauthorized",
		Message: "Authentication required",
		Status:  http.StatusUnauthorized,
	}

	t.Run("local server with nothing stored", func(t *testing.T) {
		stub(t, localCfg, false)
		var stderr bytes.Buffer
		writeHintLine(&stderr, nil, unauthErr)
		want := "Hint: http://127.0.0.1:7777 is the local server pad starts when no .pad.toml names another, and no sign-in is stored for it. To reach another server, run from a directory linked to it or pass --url; to use this one, run pad auth login"
		if got := lastNonEmptyLine(stderr.String()); got != want {
			t.Errorf("last line = %q\nwant      = %q", got, want)
		}
	})

	t.Run("local server with sign-in stored", func(t *testing.T) {
		stub(t, localCfg, true)
		var stderr bytes.Buffer
		writeHintLine(&stderr, nil, unauthErr)
		want := "Hint: http://127.0.0.1:7777 is the local server pad starts when no .pad.toml names another, and it refused the stored sign-in. Run pad auth login to sign in again, or to reach another server, run from a directory linked to it or pass --url"
		if got := lastNonEmptyLine(stderr.String()); got != want {
			t.Errorf("last line = %q\nwant      = %q", got, want)
		}
	})

	t.Run("remote server with nothing stored", func(t *testing.T) {
		stub(t, remoteCfg, false)
		var stderr bytes.Buffer
		writeHintLine(&stderr, nil, unauthErr)
		want := "Hint: no sign-in is stored for https://app.getpad.dev. Run pad auth login, or check --url, PAD_URL and .pad.toml if you meant another server"
		if got := lastNonEmptyLine(stderr.String()); got != want {
			t.Errorf("last line = %q\nwant      = %q", got, want)
		}
	})

	t.Run("remote server with sign-in stored", func(t *testing.T) {
		stub(t, remoteCfg, true)
		var stderr bytes.Buffer
		writeHintLine(&stderr, nil, unauthErr)
		want := "Hint: https://app.getpad.dev refused the stored sign-in. Run pad auth login to sign in again, or check --url, PAD_URL and .pad.toml if you meant another server"
		if got := lastNonEmptyLine(stderr.String()); got != want {
			t.Errorf("last line = %q\nwant      = %q", got, want)
		}
	})

	t.Run("StatusError 401 prints hint", func(t *testing.T) {
		stub(t, remoteCfg, true)
		var stderr bytes.Buffer
		writeHintLine(&stderr, nil, &cli.StatusError{Status: http.StatusUnauthorized, Body: "Unauthorized"})
		want := "Hint: https://app.getpad.dev refused the stored sign-in. Run pad auth login to sign in again, or check --url, PAD_URL and .pad.toml if you meant another server"
		if got := lastNonEmptyLine(stderr.String()); got != want {
			t.Errorf("last line = %q\nwant      = %q", got, want)
		}
	})

	t.Run("APIError 401 with empty Code prints hint", func(t *testing.T) {
		stub(t, remoteCfg, false)
		var stderr bytes.Buffer
		writeHintLine(&stderr, nil, &cli.APIError{Status: http.StatusUnauthorized, Message: "Unauthorized"})
		want := "Hint: no sign-in is stored for https://app.getpad.dev. Run pad auth login, or check --url, PAD_URL and .pad.toml if you meant another server"
		if got := lastNonEmptyLine(stderr.String()); got != want {
			t.Errorf("last line = %q\nwant      = %q", got, want)
		}
	})

	for _, code := range []string{"session_ip_changed", "session_ua_changed"} {
		t.Run("401 "+code+" prints no hint", func(t *testing.T) {
			stub(t, remoteCfg, true)
			var stderr bytes.Buffer
			writeHintLine(&stderr, nil, &cli.APIError{
				Code:    code,
				Message: "Session changed",
				Status:  http.StatusUnauthorized,
			})
			if strings.Contains(stderr.String(), "Hint:") {
				t.Errorf("expected no Hint line for %s, got %q", code, stderr.String())
			}
		})
	}

	t.Run("403 forbidden prints no hint", func(t *testing.T) {
		stub(t, remoteCfg, true)
		var stderr bytes.Buffer
		writeHintLine(&stderr, nil, &cli.APIError{
			Code:    "forbidden",
			Message: "Forbidden",
			Status:  http.StatusForbidden,
		})
		if strings.Contains(stderr.String(), "Hint:") {
			t.Errorf("expected no Hint line for 403 forbidden, got %q", stderr.String())
		}
	})

	t.Run("server-supplied hint wins", func(t *testing.T) {
		stub(t, remoteCfg, true)
		var stderr bytes.Buffer
		writeHintLine(&stderr, nil, &cli.APIError{
			Code:    "unauthorized",
			Message: "Authentication required",
			Hint:    "server says x",
			Status:  http.StatusUnauthorized,
		})
		want := "Hint: server says x"
		if got := lastNonEmptyLine(stderr.String()); got != want {
			t.Errorf("last line = %q, want %q", got, want)
		}
	})

	t.Run("under pad auth prints no hint", func(t *testing.T) {
		stub(t, remoteCfg, false)
		root := &cobra.Command{Use: "pad"}
		auth := &cobra.Command{Use: "auth"}
		login := &cobra.Command{Use: "login"}
		root.AddCommand(auth)
		auth.AddCommand(login)

		var stderr bytes.Buffer
		writeHintLine(&stderr, login, unauthErr)
		if strings.Contains(stderr.String(), "Hint:") {
			t.Errorf("expected no Hint line under pad auth, got %q", stderr.String())
		}
	})

	t.Run("nil config prints no hint", func(t *testing.T) {
		stub(t, nil, false)
		var stderr bytes.Buffer
		writeHintLine(&stderr, nil, unauthErr)
		if strings.Contains(stderr.String(), "Hint:") {
			t.Errorf("expected no Hint line with nil config, got %q", stderr.String())
		}
	})

	t.Run("PAD_NO_HINTS=1 prints no hint", func(t *testing.T) {
		stub(t, remoteCfg, false)
		t.Setenv("PAD_NO_HINTS", "1")
		var stderr bytes.Buffer
		writeHintLine(&stderr, nil, unauthErr)
		if strings.Contains(stderr.String(), "Hint:") {
			t.Errorf("expected no Hint line when PAD_NO_HINTS=1, got %q", stderr.String())
		}
	})

	t.Run("trailing slash in URL is trimmed", func(t *testing.T) {
		stub(t, &config.Config{
			Mode:           config.ModeRemote,
			URL:            "https://app.getpad.dev///",
			LoadedFromFile: true,
		}, false)
		var stderr bytes.Buffer
		writeHintLine(&stderr, nil, unauthErr)
		want := "Hint: no sign-in is stored for https://app.getpad.dev. Run pad auth login, or check --url, PAD_URL and .pad.toml if you meant another server"
		if got := lastNonEmptyLine(stderr.String()); got != want {
			t.Errorf("last line = %q\nwant      = %q", got, want)
		}
	})

	t.Run("userinfo in URL is never printed", func(t *testing.T) {
		stub(t, &config.Config{
			Mode:           config.ModeRemote,
			URL:            "https://alice:s3cret@app.getpad.dev/",
			LoadedFromFile: true,
		}, true)
		var stderr bytes.Buffer
		writeHintLine(&stderr, nil, unauthErr)
		out := stderr.String()
		if strings.Contains(out, "s3cret") || strings.Contains(out, "alice") {
			t.Errorf("hint leaked userinfo: %q", out)
		}
		want := "Hint: https://app.getpad.dev refused the stored sign-in. Run pad auth login to sign in again, or check --url, PAD_URL and .pad.toml if you meant another server"
		if got := lastNonEmptyLine(out); got != want {
			t.Errorf("last line = %q\nwant      = %q", got, want)
		}
	})

	t.Run("defaultSignInStored", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		t.Setenv("PAD_TOKEN", "")
		cli.NotePadTomlURLOverride("", "")
		t.Cleanup(func() { cli.NotePadTomlURLOverride("", "") })

		const serverURL = "https://app.getpad.dev"
		if defaultSignInStored(serverURL) {
			t.Error("defaultSignInStored() = true with empty credentials store and PAD_TOKEN unset, want false")
		}

		t.Setenv("PAD_TOKEN", "pad_test_token")
		if !defaultSignInStored(serverURL) {
			t.Error("defaultSignInStored() = false with PAD_TOKEN set, want true")
		}
	})
}
