package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/fatih/color"

	"github.com/PerpetualSoftware/pad/internal/cli"
	padserver "github.com/PerpetualSoftware/pad/internal/server"
)

// TASK-5080: the admin and workspace writes that still printed text under
// --format json now print one JSON object. Text output is unchanged, and a
// refusal leaves stdout empty.

const acceptedInvitationJSON = `{"workspace_id":"w1","role":"editor","workspace_slug":"acme","owner_username":"dave","accepted":true}`

// adminWriteCases are the commands whose whole effect is one server call.
var adminWriteCases = []struct {
	name     string
	args     []string
	status   int
	body     string
	method   string
	path     string
	wantJSON string
	wantText string
}{
	{
		"watch remove", []string{"watch", "remove", "TASK-5"},
		200, `{"ref":"TASK-5","watched":false}`,
		"DELETE", "/workspaces/test/items/TASK-5/watch",
		`{"ref":"TASK-5","watched":false}`,
		"Stopped watching TASK-5\n",
	},
	{
		"webhook test", []string{"webhook", "test", "wh1"},
		200, `{"status":"sent","message":"Test payload dispatched"}`,
		"POST", "/workspaces/test/webhooks/wh1/test",
		`{"status":"sent","message":"Test payload dispatched"}`,
		"✓ Test payload sent to webhook wh1\n",
	},
	{
		"webhook delete", []string{"webhook", "delete", "wh1"},
		204, "",
		"DELETE", "/workspaces/test/webhooks/wh1",
		`{"id":"wh1","deleted":true}`,
		"✓ Webhook wh1 deleted\n",
	},
	{
		"token revoke", []string{"token", "revoke", "tok1"},
		204, "",
		"DELETE", "/auth/tokens/tok1",
		`{"id":"tok1","revoked":true}`,
		"✓ Token tok1 revoked\n",
	},
	{
		"workspace accept", []string{"workspace", "accept", "inv1"},
		200, acceptedInvitationJSON,
		"POST", "/me/invitations/inv1/accept",
		acceptedInvitationJSON,
		"✓ Joined acme as editor\n",
	},
	{
		"workspace join", []string{"workspace", "join", "code1"},
		200, acceptedInvitationJSON,
		"POST", "/invitations/code1/accept",
		acceptedInvitationJSON,
		"✓ Joined workspace as editor\n",
	},
	{
		"workspace join: no body", []string{"workspace", "join", "code1"},
		200, `null`,
		"POST", "/invitations/code1/accept",
		`{}`,
		"✓ Joined workspace as \n",
	},
	{
		"workspace decline", []string{"workspace", "decline", "inv1"},
		204, "",
		"POST", "/me/invitations/inv1/decline",
		`{"id":"inv1","declined":true}`,
		"Invitation declined.\n",
	},
}

func TestTASK5080_AdminWritesPrintOneObject(t *testing.T) {
	for _, tc := range adminWriteCases {
		t.Run(tc.name, func(t *testing.T) {
			reply := func(recordedCall) (int, string) { return tc.status, tc.body }
			out, stderr, err, calls := runSched(t, reply, "", append(append([]string{}, tc.args...), "--format", "json")...)
			if err != nil {
				t.Fatalf("%s --format json: %v (stderr %q)", tc.name, err, stderr)
			}
			if len(calls) != 1 || calls[0].method != tc.method || calls[0].path != tc.path {
				t.Fatalf("calls = %+v, want one %s %s", calls, tc.method, tc.path)
			}
			got := assertOneJSONValue(t, tc.name, out)
			var want any
			if err := json.Unmarshal([]byte(tc.wantJSON), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("JSON = %v, want %v", got, want)
			}
			if strings.Contains(out, strings.TrimSpace(tc.wantText)) {
				t.Errorf("the text line is on JSON stdout: %q", out)
			}
		})
	}
}

// Without --format json the output is what it was.
func TestTASK5080_AdminWritesTextUnchanged(t *testing.T) {
	for _, tc := range adminWriteCases {
		t.Run(tc.name, func(t *testing.T) {
			reply := func(recordedCall) (int, string) { return tc.status, tc.body }
			out, stderr, err, _ := runSched(t, reply, "", tc.args...)
			if err != nil {
				t.Fatalf("%s: %v (stderr %q)", tc.name, err, stderr)
			}
			if out != tc.wantText {
				t.Fatalf("text output = %q, want %q", out, tc.wantText)
			}
		})
	}
}

// With --format json, a refusal leaves stdout empty: the error is on stderr
// and the exit is non-zero.
func TestTASK5080_JSONRefusalLeavesStdoutEmpty(t *testing.T) {
	cases := []struct {
		name  string
		args  []string
		reply func(recordedCall) (int, string)
		want  string
	}{
		{"watch remove: not found", []string{"watch", "remove", "TASK-404"}, apiError(404, "not_found", "item not found", ""), "item not found"},
		{"webhook delete: not found", []string{"webhook", "delete", "ghost"}, apiError(404, "not_found", "Webhook not found", ""), "Webhook not found"},
		{"webhook test: not found", []string{"webhook", "test", "ghost"}, apiError(404, "not_found", "Webhook not found", ""), "Webhook not found"},
		{"token revoke: not found", []string{"token", "revoke", "ghost"}, apiError(404, "not_found", "Token not found", ""), "Token not found"},
		{"workspace decline: not found", []string{"workspace", "decline", "ghost"}, apiError(404, "not_found", "invitation not found", ""), "invitation not found"},
		{"workspace accept: expired", []string{"workspace", "accept", "inv1"}, apiError(410, "expired", "invitation has expired", ""), "invitation has expired"},
		{"workspace join: wrong account", []string{"workspace", "join", "code1"}, apiError(403, "invitation_email_mismatch", "this invitation is for another email", ""), "another email"},
		{"workspace switch: not found", []string{"workspace", "switch", "ghost"}, apiError(404, "not_found", "workspace not found", ""), "not found"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, stderr, err, _ := runSched(t, tc.reply, "", append(append([]string{}, tc.args...), "--format", "json")...)
			if err == nil {
				t.Fatalf("expected a refusal; stdout %q", out)
			}
			if out != "" {
				t.Fatalf("a refusal must leave stdout empty under --format json; got %q", out)
			}
			if !strings.Contains(stderr+err.Error(), tc.want) {
				t.Errorf("stderr %q / err %q lack %q", stderr, err, tc.want)
			}
		})
	}
}

// captureColorOutput points color.Output at a buffer for the test.
func captureColorOutput(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	orig := color.Output
	color.Output = &buf
	t.Cleanup(func() { color.Output = orig })
	return &buf
}

// dirCLI runs one pad command line in dir against handler, with an isolated
// home. It returns stdout, stderr and the error.
func dirCLI(t *testing.T, dir string, srv *httptest.Server, args ...string) (out, stderr string, err error) {
	t.Helper()
	isolateHome(t)
	t.Setenv("PAD_MODE", "")
	t.Chdir(dir)
	t.Setenv("PAD_URL", srv.URL)
	t.Setenv("PAD_TOKEN", "pad_test")
	withClosedStdin(t)
	root := newRootCmd()
	root.SilenceUsage, root.SilenceErrors = true, true
	t.Cleanup(func() { formatFlag = "table"; workspaceFlag = ""; urlFlag = "" })
	root.SetArgs(append([]string{"--url", srv.URL}, args...))
	colored := captureColorOutput(t)
	stderr = captureStderr(t, func() { out = captureStdout(t, func() { err = root.Execute() }) })
	// Colored writes go to color.Output, the process's stdout, not the
	// captured os.Stdout; append them so they count as stdout.
	return out + colored.String(), stderr, err
}

func acmeServer(t *testing.T) *httptest.Server {
	t.Helper()
	ws := map[string]any{"id": "w-acme", "name": "Acme", "slug": "acme"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/workspaces":
			_ = json.NewEncoder(w).Encode([]any{ws})
		case "/api/v1/workspaces/acme":
			_ = json.NewEncoder(w).Encode(ws)
		default:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":{"code":"not_found","message":"no"}}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// skillsInstalled checks skills_installed is an array of {tool, path}.
func skillsInstalled(t *testing.T, got map[string]any) []any {
	t.Helper()
	si, ok := got["skills_installed"].([]any)
	if !ok {
		t.Fatalf("skills_installed = %#v, want an array", got["skills_installed"])
	}
	for _, s := range si {
		m, _ := s.(map[string]any)
		if m["tool"] == nil || m["path"] == nil {
			t.Fatalf("skills_installed entry = %#v, want {tool, path}", s)
		}
	}
	return si
}

func TestTASK5080_WorkspaceSwitchJSON(t *testing.T) {
	dir := t.TempDir()
	out, stderr, err := dirCLI(t, dir, acmeServer(t), "workspace", "switch", "acme", "--format", "json")
	if err != nil {
		t.Fatalf("switch: %v (stderr %q)", err, stderr)
	}
	got := assertOneJSONValue(t, "workspace switch", out)
	want := map[string]any{"slug": "acme", "name": "Acme", "path": filepath.Join(dir, ".pad.toml")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("switch JSON = %v, want %v", got, want)
	}
	if readLink(t, dir)["workspace"] != "acme" {
		t.Fatal(".pad.toml does not name acme")
	}
}

func TestTASK5080_WorkspaceSwitchTextUnchanged(t *testing.T) {
	out, _, err := dirCLI(t, t.TempDir(), acmeServer(t), "workspace", "switch", "acme")
	if err != nil || out != "Switched to workspace \"Acme\"\n" {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

func TestTASK5080_WorkspaceLinkJSON(t *testing.T) {
	dir := t.TempDir()
	h := acmeServer(t)
	out, stderr, err := dirCLI(t, dir, h, "workspace", "link", "acme", "--format", "json")
	if err != nil {
		t.Fatalf("link: %v (stderr %q)", err, stderr)
	}
	got := assertOneJSONValue(t, "workspace link", out).(map[string]any)
	doc := readLink(t, dir)
	if doc["workspace"] != "acme" {
		t.Fatalf(".pad.toml = %v", doc)
	}
	if got["slug"] != "acme" || got["name"] != "Acme" || got["already_linked"] != false {
		t.Fatalf("link JSON = %v", got)
	}
	if got["server"] != doc["url"] || got["server"] == "" {
		t.Fatalf("server = %v, want the url written (%v)", got["server"], doc["url"])
	}
	if got["path"] != filepath.Join(dir, ".pad.toml") {
		t.Fatalf("path = %v", got["path"])
	}
	if si := skillsInstalled(t, got); len(si) == 0 {
		t.Fatalf("skills_installed is empty; the claude skill is installed in a fresh directory")
	}

	// Linked again: already_linked, nothing written, no path.
	out, stderr, err = dirCLI(t, dir, h, "workspace", "link", "acme", "--format", "json")
	if err != nil {
		t.Fatalf("relink: %v (stderr %q)", err, stderr)
	}
	got = assertOneJSONValue(t, "workspace link (linked)", out).(map[string]any)
	if got["already_linked"] != true || got["slug"] != "acme" {
		t.Fatalf("relink JSON = %v", got)
	}
	if _, has := got["path"]; has {
		t.Fatalf("relink JSON has a path but wrote nothing: %v", got)
	}
	skillsInstalled(t, got)
	if strings.Contains(out, "Already linked") {
		t.Fatalf("text on JSON stdout: %q", out)
	}
}

func TestTASK5080_WorkspaceLinkTextUnchanged(t *testing.T) {
	dir := t.TempDir()
	out, _, err := dirCLI(t, dir, acmeServer(t), "workspace", "link", "acme")
	if err != nil {
		t.Fatal(err)
	}
	want := "Linked to workspace \"Acme\" (slug: acme)\n  " + dir + "/.pad.toml\n"
	if !strings.HasPrefix(out, want) || !strings.Contains(out, "Installed /pad skill for") {
		t.Fatalf("text output = %q, want it to start %q and report the skill", out, want)
	}
}

// initServer is an authenticated local server holding workspaces by slug;
// POST /workspaces creates one named after the request.
func initServer(t *testing.T, existing ...string) (http.Handler, func() []string) {
	t.Helper()
	ws := map[string]map[string]any{}
	for _, s := range existing {
		ws[s] = map[string]any{"id": "w-" + s, "name": s, "slug": s}
	}
	var created []string
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		p := r.URL.Path
		switch {
		case p == "/api/v1/health":
			fmt.Fprint(w, `{"status":"ok"}`)
		case p == "/api/v1/auth/session":
			fmt.Fprint(w, `{"setup_required":false,"authenticated":true}`)
		case p == "/api/v1/workspaces" && r.Method == http.MethodGet:
			list := []any{}
			for _, v := range ws {
				list = append(list, v)
			}
			_ = json.NewEncoder(w).Encode(list)
		case p == "/api/v1/workspaces" && r.Method == http.MethodPost:
			var body struct {
				Name     string `json:"name"`
				Template string `json:"template"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			v := map[string]any{"id": "w-" + body.Name, "name": body.Name, "slug": body.Name}
			ws[body.Name] = v
			created = append(created, body.Name+":"+body.Template)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(v)
		case strings.HasPrefix(p, "/api/v1/workspaces/"):
			if v, ok := ws[strings.TrimPrefix(p, "/api/v1/workspaces/")]; ok {
				_ = json.NewEncoder(w).Encode(v)
				return
			}
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":{"code":"not_found","message":"no"}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":{"code":"not_found","message":"no"}}`)
		}
	}), func() []string { return created }
}

// runInit runs `pad workspace init` in dir against a local-mode server.
func runInit(t *testing.T, dir string, h http.Handler, args ...string) (out, stderr string, err error) {
	t.Helper()
	isolateHome(t)
	t.Chdir(dir)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	localHeadlessCfg(t, srv)
	t.Setenv("PAD_TOKEN", "pad_test")
	withClosedStdin(t)
	root := newRootCmd()
	root.SilenceUsage, root.SilenceErrors = true, true
	t.Cleanup(func() { formatFlag = "table"; workspaceFlag = "" })
	root.SetArgs(append([]string{"workspace", "init"}, args...))
	colored := captureColorOutput(t)
	stderr = captureStderr(t, func() { out = captureStdout(t, func() { err = root.Execute() }) })
	// Colored writes go to color.Output, the process's stdout, not the
	// captured os.Stdout; append them so they count as stdout.
	return out + colored.String(), stderr, err
}

func TestTASK5080_WorkspaceInitJSON(t *testing.T) {
	t.Run("created", func(t *testing.T) {
		dir := t.TempDir()
		h, created := initServer(t)
		out, stderr, err := runInit(t, dir, h, "newws", "--format", "json")
		if err != nil {
			t.Fatalf("init: %v (stderr %q)", err, stderr)
		}
		got := assertOneJSONValue(t, "workspace init", out).(map[string]any)
		if got["slug"] != "newws" || got["name"] != "newws" || got["created"] != true || got["already_linked"] != false {
			t.Fatalf("init JSON = %v", got)
		}
		if got["template"] != defaultTemplateName {
			t.Fatalf("template = %v, want %s", got["template"], defaultTemplateName)
		}
		if got["path"] != filepath.Join(dir, ".pad.toml") {
			t.Fatalf("path = %v", got["path"])
		}
		if si := skillsInstalled(t, got); len(si) == 0 {
			t.Fatal("skills_installed is empty; the claude skill is installed in a fresh directory")
		}
		if c := created(); len(c) != 1 || c[0] != "newws:"+defaultTemplateName {
			t.Fatalf("created = %v", c)
		}
		if readLink(t, dir)["workspace"] != "newws" {
			t.Fatal(".pad.toml does not name newws")
		}
	})
	t.Run("already linked", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, ".pad.toml"), []byte("workspace = \"acme\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		h, created := initServer(t, "acme")
		out, stderr, err := runInit(t, dir, h, "--format", "json")
		if err != nil {
			t.Fatalf("init: %v (stderr %q)", err, stderr)
		}
		got := assertOneJSONValue(t, "workspace init (linked)", out).(map[string]any)
		if got["slug"] != "acme" || got["created"] != false || got["already_linked"] != true {
			t.Fatalf("init JSON = %v", got)
		}
		for _, k := range []string{"path", "template"} {
			if _, has := got[k]; has {
				t.Fatalf("already-linked JSON has %s: %v", k, got)
			}
		}
		skillsInstalled(t, got)
		if len(created()) != 0 {
			t.Fatalf("created a workspace: %v", created())
		}
	})
	t.Run("linked by name", func(t *testing.T) {
		dir := t.TempDir()
		h, _ := initServer(t, "acme")
		out, stderr, err := runInit(t, dir, h, "acme", "--format", "json")
		if err != nil {
			t.Fatalf("init: %v (stderr %q)", err, stderr)
		}
		got := assertOneJSONValue(t, "workspace init (by name)", out).(map[string]any)
		if got["slug"] != "acme" || got["created"] != false || got["already_linked"] != false || got["path"] != filepath.Join(dir, ".pad.toml") {
			t.Fatalf("init JSON = %v", got)
		}
	})
}

func TestTASK5080_WorkspaceInitTextUnchanged(t *testing.T) {
	dir := t.TempDir()
	h, _ := initServer(t)
	out, _, err := runInit(t, dir, h, "newws")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Created workspace newws (slug: newws)\n  Linked to " + dir + "\n", "Installed /pad skill for", "/pad onboard"} {
		if !strings.Contains(out, want) {
			t.Fatalf("text output lacks %q:\n%s", want, out)
		}
	}
}

// importServer answers the JSON import with body and headers.
func importServer(body string, headers map[string]string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if strings.HasSuffix(r.URL.Path, "/auth/me") {
			fmt.Fprint(w, `{"id":"u1","name":"Viewer"}`)
			return
		}
		for k, v := range headers {
			w.Header().Set(k, v)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, body)
	}
}

func runImport(t *testing.T, h func(http.ResponseWriter, *http.Request), args ...string) (out, stderr string, err error) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "backup.json")
	if err := os.WriteFile(file, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Run("call", func(t *testing.T) {
		root := tzCLIWithLocal(t, h, time.UTC)
		out, stderr, err = tzRun(t, root, append([]string{"workspace", "import", file}, args...)...)
	})
	return out, stderr, err
}

func TestTASK5080_WorkspaceImportJSON(t *testing.T) {
	const plain = `{"id":"w9","name":"Restored","slug":"restored","description":"","settings":"{}","sort_order":0,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}`
	t.Run("lists never null", func(t *testing.T) {
		out, stderr, err := runImport(t, importServer(plain, nil), "--format", "json")
		if err != nil {
			t.Fatalf("import: %v (stderr %q)", err, stderr)
		}
		got := assertOneJSONValue(t, "workspace import", out).(map[string]any)
		if got["slug"] != "restored" || got["name"] != "Restored" {
			t.Fatalf("import JSON = %v", got)
		}
		for _, k := range []string{"dropped_unique_values", "dropped_schedules"} {
			if l, ok := got[k].([]any); !ok || len(l) != 0 {
				t.Fatalf("%s = %#v, want []", k, got[k])
			}
		}
		for _, k := range []string{"stale_bodies", "nul_repaired", "answer_lost"} {
			if _, has := got[k]; has {
				t.Fatalf("%s present on a plain import: %v", k, got)
			}
		}
		if strings.Contains(out, "Imported workspace") || strings.Contains(out, "All IDs regenerated") {
			t.Fatalf("text on JSON stdout: %s", out)
		}
	})
	t.Run("drops, stale bodies and the NUL count", func(t *testing.T) {
		body := strings.TrimSuffix(plain, "}") + `,"import_summary":{"in_bundle":{"collections":2,"items":3},"imported":{"collections":2,"items":3}},"dropped_unique_values":[{"item":"TASK-1","key":"ext_id","value":"X","holder":"TASK-2"}]}`
		out, stderr, err := runImport(t, importServer(body, map[string]string{
			padserver.StaleBodyImportHeader: "4",
			padserver.NULRepairHeader:       "7",
		}), "--repair-nul", "--format", "json")
		if err != nil {
			t.Fatalf("import: %v (stderr %q)", err, stderr)
		}
		got := assertOneJSONValue(t, "workspace import", out).(map[string]any)
		if got["stale_bodies"] != float64(4) || got["nul_repaired"] != float64(7) {
			t.Fatalf("stale_bodies = %v, nul_repaired = %v", got["stale_bodies"], got["nul_repaired"])
		}
		if du, _ := got["dropped_unique_values"].([]any); len(du) != 1 {
			t.Fatalf("dropped_unique_values = %#v", got["dropped_unique_values"])
		}
		if l, ok := got["dropped_schedules"].([]any); !ok || len(l) != 0 {
			t.Fatalf("dropped_schedules = %#v, want []", got["dropped_schedules"])
		}
		if _, ok := got["import_summary"].(map[string]any); !ok {
			t.Fatalf("import_summary = %#v", got["import_summary"])
		}
	})
	t.Run("empty lists from the server", func(t *testing.T) {
		body := strings.TrimSuffix(plain, "}") + `,"dropped_unique_values":[],"dropped_schedules":null}`
		out, stderr, err := runImport(t, importServer(body, nil), "--format", "json")
		if err != nil {
			t.Fatalf("import: %v (stderr %q)", err, stderr)
		}
		got := assertOneJSONValue(t, "workspace import", out).(map[string]any)
		for _, k := range []string{"dropped_unique_values", "dropped_schedules"} {
			if l, ok := got[k].([]any); !ok || len(l) != 0 {
				t.Fatalf("%s = %#v, want []", k, got[k])
			}
		}
	})
	t.Run("NUL count the server does not report", func(t *testing.T) {
		out, stderr, err := runImport(t, importServer(plain, nil), "--repair-nul", "--format", "json")
		if err != nil {
			t.Fatalf("import: %v (stderr %q)", err, stderr)
		}
		got := assertOneJSONValue(t, "workspace import", out).(map[string]any)
		v, has := got["nul_repaired"]
		if !has || v != nil {
			t.Fatalf("nul_repaired = %#v (present %v), want null", v, has)
		}
	})
}

func TestTASK5080_WorkspaceImportTextUnchanged(t *testing.T) {
	const plain = `{"id":"w9","name":"Restored","slug":"restored"}`
	out, _, err := runImport(t, importServer(plain, nil))
	if err != nil {
		t.Fatal(err)
	}
	want := "Imported workspace \"Restored\" (slug: restored)\n  Collections: imported\n  Items, comments, links, versions: imported\n  All IDs regenerated\n"
	if out != want {
		t.Fatalf("text output = %q, want %q", out, want)
	}
}

// A bundle whose answer was lost but whose import completed is reported from
// the import status.
func TestTASK5080_WorkspaceImportLostAnswerJSON(t *testing.T) {
	got := importLostAnswerJSON(&cli.ImportStatus{State: cli.ImportStateComplete, WorkspaceSlug: "imported", WorkspaceName: "Imported", OwnerUsername: "dave"})
	want := map[string]any{"slug": "imported", "name": "Imported", "owner_username": "dave", "answer_lost": true}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("lost-answer JSON = %v, want %v", got, want)
	}
}
