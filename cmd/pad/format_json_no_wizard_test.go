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

// TestMain_FormatJSONNoWizardChild is the child side: it forces the
// terminal check to "interactive" and runs a client command on an
// unconfigured machine with the --format FORMAT_JSON_NO_WIZARD_CHILD names.
func TestMain_FormatJSONNoWizardChild(t *testing.T) {
	format := os.Getenv("FORMAT_JSON_NO_WIZARD_CHILD")
	if format == "" {
		t.Skip("child-process entry point")
	}
	isInteractiveTerminal = func() bool { return true }
	runMainWith("item", "list", "--format", format)
}

type noWizardRun struct {
	code           int
	stdout, stderr string
}

// runFormatJSONNoWizardChild runs the child in an unconfigured environment:
// a fresh HOME, a fresh cwd with no .pad.toml, and no PAD_* or PUBLIC_URL
// variable (PAD_MODE, PAD_HOST, PAD_PORT, PAD_URL and PAD_CLOUD each make
// the client configured; the rest are dropped so nothing else leaks in).
// stdin is empty, so a wizard that starts ends on EOF.
func runFormatJSONNoWizardChild(t *testing.T, format string) noWizardRun {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run", "^TestMain_FormatJSONNoWizardChild$", "-test.count=1")
	cmd.Dir = t.TempDir()
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "PAD_") || strings.HasPrefix(kv, "PUBLIC_URL=") || strings.HasPrefix(kv, "HOME=") {
			continue
		}
		env = append(env, kv)
	}
	cmd.Env = append(env, "HOME="+t.TempDir(), "FORMAT_JSON_NO_WIZARD_CHILD="+format)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("child --format %s did not exit within the timeout:\nstdout:\n%s\nstderr:\n%s", format, stdout.String(), stderr.String())
	}
	code := 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("run child --format %s: %v", format, err)
	}
	return noWizardRun{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// A --format json caller is a program: on an unconfigured machine it gets
// the setup hint on stderr and exit 1, never the interactive wizard on
// stdout, even when a terminal is attached.
func TestFormatJSONNoWizard_UnconfiguredFailsFast(t *testing.T) {
	r := runFormatJSONNoWizardChild(t, "json")
	if r.code != 1 {
		t.Fatalf("exit %d; want 1\nstdout:\n%s\nstderr:\n%s", r.code, r.stdout, r.stderr)
	}
	if r.stdout != "" {
		t.Fatalf("stdout is not empty:\n%q\nstderr:\n%s", r.stdout, r.stderr)
	}
	if !strings.Contains(r.stderr, "Pad is not configured. Run 'pad auth configure' first.") {
		t.Fatalf("stderr lacks the setup hint:\n%s", r.stderr)
	}
}

// Control: with the same forced terminal, a table run does enter the
// wizard, so the json case is not passing because the seam is inert.
func TestFormatJSONNoWizard_TableStillEntersWizard(t *testing.T) {
	r := runFormatJSONNoWizardChild(t, "table")
	if !strings.Contains(r.stdout, "Pad is not configured yet.") {
		t.Fatalf("table run did not enter the wizard (exit %d)\nstdout:\n%s\nstderr:\n%s", r.code, r.stdout, r.stderr)
	}
}
