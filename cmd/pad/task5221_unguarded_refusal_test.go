package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/cli"
	"github.com/PerpetualSoftware/pad/internal/store/storetest"
)

// An agent session's body write with no version is refused by a real server
// (428 content_write_unguarded); these run the real command against one.

func newAgentEnv(t *testing.T, worker string) *jsonContractEnv {
	t.Helper()
	t.Setenv("PAD_AGENT", "helper")
	t.Setenv("PAD_WORKER_ID", worker)
	if worker == "" {
		if err := os.Unsetenv("PAD_WORKER_ID"); err != nil {
			t.Fatal(err)
		}
	}
	env := newJSONContractEnv(t, storetest.NewSQLite)
	prev := http.DefaultTransport
	http.DefaultTransport = &http.Transport{}
	t.Cleanup(func() { http.DefaultTransport = prev })
	cli.SetDisplayLocationResolver(nil)
	t.Cleanup(func() { cli.SetDisplayLocationResolver(nil) })
	return env
}

func (e *jsonContractEnv) body(t *testing.T, ref string) string {
	t.Helper()
	out, stderr, err := e.run(t, "item", "show", ref)
	if err != nil {
		t.Fatalf("show: %v (stderr %q)", err, stderr)
	}
	var it struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal([]byte(out), &it); err != nil {
		t.Fatalf("decode %q: %v", out, err)
	}
	return it.Content
}

// wantRefusal checks the marker the stdio MCP transport lifts and the text a
// person or an agent reads.
func wantRefusal(t *testing.T, out, stderr string, err error, ref string) {
	t.Helper()
	if err == nil {
		t.Fatalf("a refused write exited zero: stdout %q stderr %q", out, stderr)
	}
	if out != "" {
		t.Errorf("a refused write printed a result: %q", out)
	}
	first, rest, _ := strings.Cut(stderr, "\n")
	payload, ok := strings.CutPrefix(first, cli.StructuredErrorMarker)
	if !ok {
		t.Fatalf("no structured marker line first: %q", stderr)
	}
	var env struct {
		Error struct {
			Code    string         `json:"code"`
			Message string         `json:"message"`
			Hint    string         `json:"hint"`
			Details map[string]any `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(payload), &env); err != nil {
		t.Fatal(err)
	}
	d := env.Error.Details
	if env.Error.Code != "content_write_unguarded" || env.Error.Hint == "" || d["ref"] != ref || d["content_write"] != true || d["actual_seq"] == nil {
		t.Errorf("marker = %s", payload)
	}
	if !strings.Contains(rest, env.Error.Message) || !strings.Contains(rest, "--expected-seq") || !strings.Contains(rest, "pad item show "+ref) {
		t.Errorf("human text lacks the message or the way out: %q", rest)
	}
	if strings.Contains(stderr, "warning: unguarded content write") {
		t.Errorf("a refused write also printed the warning for one that landed: %q", stderr)
	}
}

func TestUpdateUnguardedAgentWriteIsRefused(t *testing.T) {
	const notRegistered = "This session is not registered (pad session register), so pad cannot send the version you read."
	t.Run("unregistered session", func(t *testing.T) {
		env := newAgentEnv(t, "")
		out, stderr, err := env.run(t, "item", "update", env.refA, "--content", "new body")
		wantRefusal(t, out, stderr, err, env.refA)
		if !strings.Contains(stderr, notRegistered+" Pass --expected-seq") {
			t.Errorf("stderr does not say why and lead to --expected-seq: %q", stderr)
		}
		if got := env.body(t, env.refA); got != "" {
			t.Errorf("body = %q", got)
		}
	})
	t.Run("registered session that read nothing", func(t *testing.T) {
		env := newAgentEnv(t, readWorker)
		out, stderr, err := env.run(t, "item", "update", env.refA, "--content", "new body")
		wantRefusal(t, out, stderr, err, env.refA)
		if strings.Contains(stderr, "not registered") {
			t.Errorf("stderr %q", stderr)
		}
	})
	t.Run("damaged read memory", func(t *testing.T) {
		env := newAgentEnv(t, readWorker)
		env.body(t, env.refA)
		if err := os.WriteFile(os.Getenv("HOME")+"/.pad/read-memory/"+readWorker+".json", []byte("garbage"), 0600); err != nil {
			t.Fatal(err)
		}
		out, stderr, err := env.run(t, "item", "update", env.refA, "--content", "new body")
		wantRefusal(t, out, stderr, err, env.refA)
		if !strings.Contains(stderr, "(read memory unavailable: ") || !strings.Contains(stderr, ") Pass --expected-seq") {
			t.Errorf("stderr %q", stderr)
		}
	})
}

// The usual flows never meet the refusal: a create or a show in the session
// guards the update after it.
func TestRegisteredSessionReadThenUpdatePasses(t *testing.T) {
	env := newAgentEnv(t, readWorker)
	out, stderr, err := env.run(t, "item", "create", "task", "Made here", "--content", "first")
	if err != nil {
		t.Fatalf("create: %v (stderr %q)", err, stderr)
	}
	var made struct {
		Ref string `json:"ref"`
	}
	if err := json.Unmarshal([]byte(out), &made); err != nil || made.Ref == "" {
		t.Fatalf("create printed %q: %v", out, err)
	}
	for _, step := range []struct{ name, ref string }{{"create then update", made.Ref}, {"show then update", env.refA}} {
		if step.ref == env.refA {
			env.body(t, env.refA)
		}
		if _, stderr, err := env.run(t, "item", "update", step.ref, "--content", "second"); err != nil {
			t.Fatalf("%s: %v (stderr %q)", step.name, err, stderr)
		}
		if got := env.body(t, step.ref); got != "second" {
			t.Fatalf("%s: body = %q", step.name, got)
		}
	}
}

// A person at the CLI is warned, not refused, and is not told that a later
// release will change that.
func TestUpdateUnguardedPersonIsWarned(t *testing.T) {
	env := newAgentEnv(t, "")
	t.Setenv("PAD_AGENT", "")
	t.Setenv("CLAUDECODE", "")
	_, stderr, err := env.run(t, "item", "update", env.refA, "--content", "typed by hand")
	if err != nil {
		t.Fatalf("update: %v (stderr %q)", err, stderr)
	}
	if !strings.Contains(stderr, "warning: unguarded content write") || !strings.Contains(stderr, "agent session") || strings.Contains(stderr, "future release") {
		t.Fatalf("stderr %q", stderr)
	}
}

// A CLI that predates the code takes the generic API error path. Emulated by
// renaming the code on the way through, so the text is the server's own.
func TestUpdateRefusalTextIsEnoughWithoutTheCode(t *testing.T) {
	env := newAgentEnv(t, "")
	target, err := url.Parse(env.url)
	if err != nil {
		t.Fatal(err)
	}
	refusals := 0
	proxy := httptest.NewServer(&httputil.ReverseProxy{
		Rewrite:   func(r *httputil.ProxyRequest) { r.SetURL(target) },
		Transport: &http.Transport{},
		ModifyResponse: func(resp *http.Response) error {
			if resp.StatusCode != http.StatusPreconditionRequired {
				return nil
			}
			refusals++
			b, err := io.ReadAll(resp.Body)
			if err != nil {
				return err
			}
			b = bytes.Replace(b, []byte(`"content_write_unguarded"`), []byte(`"code_this_cli_lacks"`), 1)
			resp.Body = io.NopCloser(bytes.NewReader(b))
			resp.ContentLength = int64(len(b))
			resp.Header.Del("Content-Length")
			return nil
		},
	})
	t.Cleanup(proxy.Close)

	var stdout, rootErr bytes.Buffer
	code := 0
	stderr := captureStderr(t, func() {
		code = runRoot([]string{"item", "update", env.refA, "--content", "new body", "--workspace", "demo", "--url", proxy.URL}, &stdout, &rootErr)
	})
	stderr += rootErr.String()
	if refusals != 1 {
		t.Fatalf("the write met %d refusals, want 1: %q", refusals, stderr)
	}
	if code == 0 {
		t.Fatal("exit code 0")
	}
	for _, want := range []string{env.refA, "nothing was written", "--expected-seq", "--replace", "CURRENT body"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q: %q", want, stderr)
		}
	}
}
