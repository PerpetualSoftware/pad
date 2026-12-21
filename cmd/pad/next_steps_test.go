package main

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/cli"
	"github.com/PerpetualSoftware/pad/internal/hints"
	"github.com/PerpetualSoftware/pad/internal/models"
)

func mustEncodedNextHeader(t *testing.T, ns hints.NextSet) string {
	t.Helper()
	s, ok := hints.EncodeHeader(ns)
	if !ok {
		t.Fatalf("EncodeHeader(%+v) returned ok=false", ns)
	}
	return s
}

func TestItemListJSONStdoutUnchanged(t *testing.T) {
	preserveRootFlagGlobals(t)
	t.Setenv("PAD_NO_HINTS", "")
	t.Setenv("PAD_HINTS_EMIT", "")

	nextHdr := mustEncodedNextHeader(t, hints.NextSet{
		WS: "acme",
		Next: []hints.Next{
			{Action: hints.ActionDeps, Count: 2, Args: map[string]string{"ref": "TASK-1", "scope": "list"}},
			{Action: hints.ActionAssign, Count: 3},
		},
	})
	items := []models.Item{
		{ID: "i1", Ref: "TASK-1", Slug: "task-1", Title: "One", CollectionSlug: "tasks", Fields: `{"status":"open"}`},
	}

	var sendHeader bool
	srv := setupFormatRoutingTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Pad-Has-More", "false")
		if sendHeader {
			w.Header().Set("X-Pad-Next-Steps", nextHdr)
		}
		_ = json.NewEncoder(w).Encode(items)
	}))
	client := cli.NewClientFromURLWithAgentName(srv.URL, "")
	client.SetHTTPClient(srv.Client())

	runList := func(withHeader bool) (string, string) {
		sendHeader = withHeader
		formatFlag = "json"
		cmd := listCmdWithClient(func() *cli.Client { return client })
		cmd.SetArgs([]string{"--limit", "10"})
		var execErr error
		var out string
		errOut := captureStderr(t, func() {
			out = captureStdout(t, func() { execErr = cmd.Execute() })
		})
		if execErr != nil {
			t.Fatalf("list failed (withHeader=%v): %v", withHeader, execErr)
		}
		return out, errOut
	}

	outWithout, errWithout := runList(false)
	outWith, errWith := runList(true)

	if outWith != outWithout {
		t.Fatalf("JSON stdout changed when hints were present:\nwithout: %q\nwith:    %q", outWithout, outWith)
	}
	if errWithout != "" {
		t.Errorf("unexpected stderr without hints: %q", errWithout)
	}
	if !strings.Contains(errWith, "Next: 2 blocked; first: pad item deps TASK-1 --workspace demo\n") {
		t.Errorf("stderr missing deps Next line: %q", errWith)
	}
	if !strings.Contains(errWith, "Next: 3 unassigned (action: assign)\n") {
		t.Errorf("stderr missing assign Next line: %q", errWith)
	}
}

func TestItemShowMarkdownStdoutVerbatim(t *testing.T) {
	preserveRootFlagGlobals(t)
	t.Setenv("PAD_NO_HINTS", "")
	t.Setenv("PAD_HINTS_EMIT", "")

	body := "exact markdown body\nwithout extra trailing newline"
	nextHdr := mustEncodedNextHeader(t, hints.NextSet{
		WS: "acme",
		Next: []hints.Next{
			{Action: hints.ActionComments, Count: 2, Args: map[string]string{"ref": "DOC-1"}},
		},
	})

	var sawHintsHeader string
	setupFormatRoutingTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/items/DOC-1") {
			sawHintsHeader = r.Header.Get("X-Pad-Hints")
			w.Header().Set("X-Pad-Next-Steps", nextHdr)
			_ = json.NewEncoder(w).Encode(models.Item{Ref: "DOC-1", Slug: "doc-1", Title: "Doc", Content: body})
			return
		}
		_ = json.NewEncoder(w).Encode([]models.Backlink{})
	}))
	formatFlag = "markdown"

	cmd := showCmd()
	cmd.SetArgs([]string{"DOC-1"})
	var execErr error
	var out string
	errOut := captureStderr(t, func() {
		out = captureStdout(t, func() { execErr = cmd.Execute() })
	})
	if execErr != nil {
		t.Fatalf("show failed: %v", execErr)
	}
	if sawHintsHeader != "next" {
		t.Errorf("show request X-Pad-Hints = %q, want \"next\"", sawHintsHeader)
	}
	if out != body {
		t.Errorf("markdown stdout = %q, want verbatim %q", out, body)
	}
	if !strings.Contains(errOut, "Next: 2 comments: pad item comments DOC-1 --workspace demo\n") {
		t.Errorf("stderr missing Next line: %q", errOut)
	}
}

func TestNoHintsSuppressesAndSendsOff(t *testing.T) {
	preserveRootFlagGlobals(t)
	t.Setenv("PAD_NO_HINTS", "")
	t.Setenv("PAD_HINTS_EMIT", "")

	nextHdr := mustEncodedNextHeader(t, hints.NextSet{
		WS: "acme",
		Next: []hints.Next{
			{Action: hints.ActionAssign, Count: 5},
		},
	})
	var gotHeader string
	srv := setupFormatRoutingTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeader = r.Header.Get("X-Pad-Hints")
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Pad-Has-More", "false")
		w.Header().Set("X-Pad-Next-Steps", nextHdr)
		_ = json.NewEncoder(w).Encode([]models.Item{})
	}))
	client := cli.NewClientFromURLWithAgentName(srv.URL, "")
	client.SetHTTPClient(srv.Client())

	noHintsFlag = true
	formatFlag = "json"
	cmd := listCmdWithClient(func() *cli.Client { return client })
	cmd.SetArgs([]string{"--limit", "10"})
	var execErr error
	errOut := captureStderr(t, func() {
		_ = captureStdout(t, func() { execErr = cmd.Execute() })
	})
	if execErr != nil {
		t.Fatalf("list failed: %v", execErr)
	}
	if gotHeader != "off" {
		t.Errorf("X-Pad-Hints = %q, want \"off\"", gotHeader)
	}
	if strings.Contains(errOut, "Next:") || strings.Contains(errOut, "pad-next:") {
		t.Errorf("expected no hints on stderr with --no-hints, got %q", errOut)
	}
}

func TestAutoPageRequestsNoHints(t *testing.T) {
	preserveRootFlagGlobals(t)
	t.Setenv("PAD_NO_HINTS", "")
	t.Setenv("PAD_HINTS_EMIT", "")

	var headers []string
	nextHdr := mustEncodedNextHeader(t, hints.NextSet{
		WS:   "acme",
		Next: []hints.Next{{Action: hints.ActionAssign, Count: 1}},
	})
	srv := setupFormatRoutingTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers = append(headers, r.Header.Get("X-Pad-Hints"))
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Pad-Has-More", "false")
		w.Header().Set("X-Pad-Next-Steps", nextHdr)
		_ = json.NewEncoder(w).Encode([]models.Item{})
	}))
	client := cli.NewClientFromURLWithAgentName(srv.URL, "")
	client.SetHTTPClient(srv.Client())

	// --format json without --limit triggers autoPage.
	formatFlag = "json"
	cmd := listCmdWithClient(func() *cli.Client { return client })
	cmd.SetArgs([]string{})
	var execErr error
	errOut := captureStderr(t, func() {
		_ = captureStdout(t, func() { execErr = cmd.Execute() })
	})
	if execErr != nil {
		t.Fatalf("auto-page list failed: %v", execErr)
	}
	if len(headers) == 0 {
		t.Fatal("expected at least one HTTP request")
	}
	for i, h := range headers {
		if h != "" {
			t.Errorf("auto-page request %d sent X-Pad-Hints=%q, want empty", i, h)
		}
	}
	if strings.Contains(errOut, "Next:") || strings.Contains(errOut, "pad-next:") {
		t.Errorf("auto-page must not print next steps, got stderr %q", errOut)
	}
}

func TestEmitJSONMachineLine(t *testing.T) {
	preserveRootFlagGlobals(t)
	t.Setenv("PAD_NO_HINTS", "")
	t.Setenv("PAD_HINTS_EMIT", "json")

	ns := hints.NextSet{
		WS: "acme",
		Next: []hints.Next{
			{Action: hints.ActionDeps, Count: 2, Args: map[string]string{"ref": "TASK-7", "scope": "list"}},
		},
	}
	nextHdr := mustEncodedNextHeader(t, ns)
	srv := setupFormatRoutingTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Pad-Has-More", "true")
		w.Header().Set("X-Pad-Next-Offset", "10")
		w.Header().Set("X-Pad-Next-Steps", nextHdr)
		_ = json.NewEncoder(w).Encode([]models.Item{})
	}))
	client := cli.NewClientFromURLWithAgentName(srv.URL, "")
	client.SetHTTPClient(srv.Client())

	formatFlag = "json"
	cmd := listCmdWithClient(func() *cli.Client { return client })
	cmd.SetArgs([]string{"--limit", "10"})
	var execErr error
	errOut := captureStderr(t, func() {
		_ = captureStdout(t, func() { execErr = cmd.Execute() })
	})
	if execErr != nil {
		t.Fatalf("list failed: %v", execErr)
	}
	if strings.Contains(errOut, "Next:") {
		t.Errorf("PAD_HINTS_EMIT=json must not emit Next: lines, got %q", errOut)
	}
	last := lastNonEmptyLine(errOut)
	want := "pad-next: " + nextHdr
	if last != want {
		t.Errorf("final stderr line = %q, want %q\nfull stderr:\n%s", last, want, errOut)
	}
}

func TestWorkspaceFlagInHint(t *testing.T) {
	preserveRootFlagGlobals(t)
	t.Setenv("PAD_NO_HINTS", "")
	t.Setenv("PAD_HINTS_EMIT", "")

	nextHdr := mustEncodedNextHeader(t, hints.NextSet{
		WS: "other-ws",
		Next: []hints.Next{
			{Action: hints.ActionDeps, Count: 1, Args: map[string]string{"ref": "TASK-3", "scope": "list"}},
		},
	})
	srv := setupFormatRoutingTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Pad-Has-More", "false")
		w.Header().Set("X-Pad-Next-Steps", nextHdr)
		_ = json.NewEncoder(w).Encode([]models.Item{})
	}))
	client := cli.NewClientFromURLWithAgentName(srv.URL, "")
	client.SetHTTPClient(srv.Client())

	workspaceFlag = "other-ws"
	formatFlag = "json"
	cmd := listCmdWithClient(func() *cli.Client { return client })
	cmd.SetArgs([]string{"--limit", "10"})
	var execErr error
	errOut := captureStderr(t, func() {
		_ = captureStdout(t, func() { execErr = cmd.Execute() })
	})
	if execErr != nil {
		t.Fatalf("list failed: %v", execErr)
	}
	want := "Next: 1 blocked; first: pad item deps TASK-3 --workspace other-ws"
	if !strings.Contains(errOut, want) {
		t.Errorf("stderr = %q, want %q", errOut, want)
	}
}

func TestMCPServeNoHintsSetsEnv(t *testing.T) {
	preserveRootFlagGlobals(t)
	t.Setenv("PAD_NO_HINTS", "")
	t.Setenv("HOME", t.TempDir())

	// Redirect stdin to an empty file so mcp serve hits immediate EOF and exits cleanly.
	rPipe, wPipe, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_ = wPipe.Close()
	origStdin := os.Stdin
	os.Stdin = rPipe
	t.Cleanup(func() {
		os.Stdin = origStdin
		_ = rPipe.Close()
	})

	root := newRootCmd()
	root.SetArgs([]string{"mcp", "serve", "--no-hints"})
	if err := root.Execute(); err != nil {
		t.Fatalf("pad mcp serve --no-hints: %v", err)
	}
	if got := os.Getenv("PAD_NO_HINTS"); got != "1" {
		t.Errorf("PAD_NO_HINTS = %q after `pad mcp serve --no-hints`, want \"1\"", got)
	}
}
