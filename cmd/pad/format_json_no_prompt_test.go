package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestCanPromptForConfigAndTemplate_FormatJSON(t *testing.T) {
	origFormat := formatFlag
	origInteractive := isInteractiveTerminal
	t.Cleanup(func() {
		formatFlag = origFormat
		isInteractiveTerminal = origInteractive
	})

	isInteractiveTerminal = func() bool { return true }

	formatFlag = "json"
	if canPromptForConfig() {
		t.Fatal("canPromptForConfig() = true under --format json with interactive terminal; want false")
	}
	if canPromptForTemplate() {
		t.Fatal("canPromptForTemplate() = true under --format json with interactive terminal; want false")
	}

	formatFlag = "table"
	if !canPromptForConfig() {
		t.Fatal("canPromptForConfig() = false under --format table with interactive terminal; want true")
	}
	if !canPromptForTemplate() {
		t.Fatal("canPromptForTemplate() = false under --format table with interactive terminal; want true")
	}

	isInteractiveTerminal = func() bool { return false }
	formatFlag = "table"
	if canPromptForConfig() {
		t.Fatal("canPromptForConfig() = true without interactive terminal; want false")
	}
	if canPromptForTemplate() {
		t.Fatal("canPromptForTemplate() = true without interactive terminal; want false")
	}
}

const formatJSONNoPromptEnv = "FORMAT_JSON_NO_PROMPT_ARGS"

// TestMain_FormatJSONNoPromptChild is the child entry point for re-exec tests:
// it forces the terminal check to interactive and invokes main() with the
// arguments passed via FORMAT_JSON_NO_PROMPT_ARGS.
func TestMain_FormatJSONNoPromptChild(t *testing.T) {
	raw := os.Getenv(formatJSONNoPromptEnv)
	if raw == "" {
		t.Skip("child-process entry point")
	}
	isInteractiveTerminal = func() bool { return true }
	runMainWith(strings.Split(raw, "\x1f")...)
}

type noPromptRun struct {
	code           int
	stdout, stderr string
}

// runFormatJSONNoPromptChild runs the CLI in an unconfigured environment with
// a fresh HOME, a fresh cwd, no PAD_* or PUBLIC_URL variables, and empty stdin.
func runFormatJSONNoPromptChild(t *testing.T, args ...string) noPromptRun {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run", "^TestMain_FormatJSONNoPromptChild$", "-test.count=1")
	cmd.Dir = t.TempDir()
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "PAD_") ||
			strings.HasPrefix(kv, "PUBLIC_URL=") ||
			strings.HasPrefix(kv, "HOME=") ||
			strings.HasPrefix(kv, formatJSONNoPromptEnv+"=") {
			continue
		}
		env = append(env, kv)
	}
	cmd.Env = append(env, "HOME="+t.TempDir(), formatJSONNoPromptEnv+"="+strings.Join(args, "\x1f"))
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("child %q did not exit within the timeout:\nstdout:\n%s\nstderr:\n%s", args, stdout.String(), stderr.String())
	}
	code := 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("run child %q: %v", args, err)
	}
	return noPromptRun{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func TestFormatJSONNoPrompt_AuthConfigure(t *testing.T) {
	r := runFormatJSONNoPromptChild(t, "auth", "configure", "--format", "json")
	if r.code == 0 {
		t.Fatalf("exit 0; want non-zero\nstdout:\n%s\nstderr:\n%s", r.stdout, r.stderr)
	}
	if r.stdout != "" {
		t.Fatalf("stdout is not empty:\n%q\nstderr:\n%s", r.stdout, r.stderr)
	}
	if !strings.Contains(r.stderr, "missing --mode: pass --mode, or run in an interactive terminal without --format json") {
		t.Fatalf("stderr lacks expected non-interactive error:\n%s", r.stderr)
	}
}

func TestFormatJSONNoPrompt_AuthConfigureTableControl(t *testing.T) {
	r := runFormatJSONNoPromptChild(t, "auth", "configure", "--format", "table")
	if !strings.Contains(r.stdout, "How should this client connect to Pad?") {
		t.Fatalf("table run did not print mode prompt (exit %d)\nstdout:\n%s\nstderr:\n%s", r.code, r.stdout, r.stderr)
	}
}

func TestFormatJSONNoPrompt_Init(t *testing.T) {
	r := runFormatJSONNoPromptChild(t, "init", "--format", "json")
	if r.code == 0 {
		t.Fatalf("exit 0; want non-zero\nstdout:\n%s\nstderr:\n%s", r.stdout, r.stderr)
	}
	if r.stdout != "" {
		t.Fatalf("stdout is not empty:\n%q\nstderr:\n%s", r.stdout, r.stderr)
	}
	if !strings.Contains(r.stderr, "Pad is not configured") {
		t.Fatalf("stderr lacks expected unconfigured error:\n%s", r.stderr)
	}
}

func TestFormatJSONNoPrompt_InitTableControl(t *testing.T) {
	r := runFormatJSONNoPromptChild(t, "init", "--format", "table")
	if !strings.Contains(r.stdout, "Welcome to Pad!") {
		t.Fatalf("table run did not print welcome prompt (exit %d)\nstdout:\n%s\nstderr:\n%s", r.code, r.stdout, r.stderr)
	}
}

func TestFormatJSONNoPrompt_AuthLogin(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{name: "default", args: []string{"auth", "login", "--format", "json"}},
		{name: "interactive", args: []string{"auth", "login", "-i", "--format", "json"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := runFormatJSONNoPromptChild(t, tc.args...)
			if r.code == 0 {
				t.Fatalf("exit 0; want non-zero\nstdout:\n%s\nstderr:\n%s", r.stdout, r.stderr)
			}
			if r.stdout != "" {
				t.Fatalf("stdout is not empty:\n%q\nstderr:\n%s", r.stdout, r.stderr)
			}
			if !strings.Contains(r.stderr, "has no --format json output") {
				t.Fatalf("stderr lacks expected json refusal:\n%s", r.stderr)
			}
		})
	}
}

// Without the headless flags, pad auth setup would start the browser or
// --cli-prompt bootstrap; under --format json it points at the headless form
// instead, before reaching any server.
func TestFormatJSONNoPrompt_AuthSetup(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{name: "browser", args: []string{"auth", "setup", "--format", "json"}},
		{name: "cli-prompt", args: []string{"auth", "setup", "--cli-prompt", "--format", "json"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := runFormatJSONNoPromptChild(t, tc.args...)
			if r.code == 0 {
				t.Fatalf("exit 0; want non-zero\nstdout:\n%s\nstderr:\n%s", r.stdout, r.stderr)
			}
			if r.stdout != "" {
				t.Fatalf("stdout is not empty:\n%q\nstderr:\n%s", r.stdout, r.stderr)
			}
			if !strings.Contains(r.stderr, "pad auth setup needs --email, --name and --password under --format json") {
				t.Fatalf("stderr lacks the headless hint:\n%s", r.stderr)
			}
		})
	}
}

// pad auth 2fa setup and disable prompt a person for a code or password and
// have no JSON output, so --format json is refused before any server contact.
func TestFormatJSONNoPrompt_AuthTwoFactor(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{name: "setup", args: []string{"auth", "2fa", "setup", "--format", "json"}},
		{name: "disable", args: []string{"auth", "2fa", "disable", "--format", "json"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := runFormatJSONNoPromptChild(t, tc.args...)
			if r.code == 0 {
				t.Fatalf("exit 0; want non-zero\nstdout:\n%s\nstderr:\n%s", r.stdout, r.stderr)
			}
			if r.stdout != "" {
				t.Fatalf("stdout is not empty:\n%q\nstderr:\n%s", r.stdout, r.stderr)
			}
			if !strings.Contains(r.stderr, "has no --format json output") {
				t.Fatalf("stderr lacks expected json refusal:\n%s", r.stderr)
			}
		})
	}
}

func TestFormatJSONNoPrompt_AuthTwoFactorTableControl(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{name: "setup", args: []string{"auth", "2fa", "setup", "--format", "table"}},
		{name: "disable", args: []string{"auth", "2fa", "disable", "--format", "table"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := runFormatJSONNoPromptChild(t, tc.args...)
			if strings.Contains(r.stderr, "has no --format json output") {
				t.Fatalf("table run was refused as json (exit %d)\nstdout:\n%s\nstderr:\n%s", r.code, r.stdout, r.stderr)
			}
		})
	}
}
