package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/config"
)

// BUG-5584: init and link must never leave a directory on a workspace or
// server the user did not ask for.

// failingPath answers 503 for GETs of path, counts workspace creations, and
// passes everything else to h.
func failingPath(h http.Handler, path string, creates *int) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/workspaces" {
			*creates++
		}
		if r.Method == http.MethodGet && r.URL.Path == path {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, `{"error":{"code":"unavailable","message":"try again later"}}`)
			return
		}
		h.ServeHTTP(w, r)
	})
}

func writePadToml(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, ".pad.toml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func assertPadToml(t *testing.T, dir, want string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(dir, ".pad.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Errorf(".pad.toml changed:\nbefore:\n%s\nafter:\n%s", want, got)
	}
}

// A failed lookup of the linked workspace does not make the link stale, even
// when the server has a workspace named like the directory.
func TestBUG5584_InitKeepsLinkWhenLookupFails(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "myproject")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	const link = "workspace = \"acme\"\n"
	writePadToml(t, dir, link)
	h, _ := initServer(t, "acme", "myproject")
	creates := 0

	out, _, err := runInit(t, dir, failingPath(h, "/api/v1/workspaces/acme", &creates))
	if err == nil {
		t.Errorf("init succeeded though the linked workspace could not be looked up:\n%s", out)
	} else if !strings.Contains(err.Error(), `"acme"`) || !strings.Contains(err.Error(), "http://") {
		t.Errorf("error %q does not name the linked workspace and the server", err)
	}
	assertPadToml(t, dir, link)
}

// Without the workspace list, init cannot know whether the workspace exists,
// so it creates nothing.
func TestBUG5584_InitCreatesNothingWhenListFails(t *testing.T) {
	dir := t.TempDir()
	h, _ := initServer(t)
	creates := 0

	out, _, err := runInit(t, dir, failingPath(h, "/api/v1/workspaces", &creates), "newws")
	if err == nil {
		t.Errorf("init succeeded though the list failed:\n%s", out)
	} else if !strings.Contains(err.Error(), "list workspaces: ") {
		t.Errorf("error = %q, want it to say the list failed", err)
	}
	if creates != 0 {
		t.Errorf("POST /workspaces sent %d times, want none", creates)
	}
	if _, err := os.Stat(filepath.Join(dir, ".pad.toml")); !os.IsNotExist(err) {
		t.Errorf(".pad.toml: stat error = %v, want it absent", err)
	}
}

func TestBUG5584_LinkMovesToTheRequestedWorkspace(t *testing.T) {
	dir := t.TempDir()
	h, _ := initServer(t, "acme", "beta")
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	writePadToml(t, dir, "workspace = \"acme\"\nurl = \""+srv.URL+"\"\n")

	out, stderr, err := dirCLI(t, dir, srv, "workspace", "link", "beta", "--format", "json")
	if err != nil {
		t.Fatalf("link: %v (stderr %q)", err, stderr)
	}
	got := assertOneJSONValue(t, "workspace link", out).(map[string]any)
	if got["slug"] != "beta" || got["already_linked"] != false {
		t.Errorf("link JSON = %v, want slug beta, already_linked false", got)
	}
	if doc := readLink(t, dir); doc["workspace"] != "beta" || doc["url"] != srv.URL {
		t.Errorf(".pad.toml = %v, want beta on %s", doc, srv.URL)
	}
}

// The same slug on another server is another workspace.
func TestBUG5584_InitRefusesAnotherServer(t *testing.T) {
	dir := t.TempDir()
	const serverA = "https://a.example.com"
	const link = "workspace = \"acme\"\nurl = \"" + serverA + "\"\n"
	writePadToml(t, dir, link)
	h, _ := initServer(t, "acme")
	srvB := httptest.NewServer(h)
	t.Cleanup(srvB.Close)

	out, _, err := dirCLI(t, dir, srvB, "workspace", "init", "--workspace", "acme")
	if err == nil {
		t.Errorf("init accepted a link to %s as one to %s:\n%s", serverA, srvB.URL, out)
	} else {
		for _, want := range []string{serverA, srvB.URL, "pad workspace link"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q lacks %q", err, want)
			}
		}
	}
	assertPadToml(t, dir, link)
}

// A settings-only file in a child directory does not hide the url of the
// parent's link.
func TestBUG5584_ChildSettingsKeepTheLinkedServer(t *testing.T) {
	setTempHomeMain(t)
	const linked = "https://linked.example.com"
	parent := t.TempDir()
	writePadToml(t, parent, "workspace = \"acme\"\nurl = \""+linked+"\"\n")
	child := filepath.Join(parent, "child")
	if err := os.Mkdir(child, 0o755); err != nil {
		t.Fatal(err)
	}
	writePadToml(t, child, "agent_name = \"reviewer\"\n")
	t.Chdir(child)

	cfg := config.DefaultConfig()
	applyPadTomlOverride(cfg)
	if cfg.BaseURL() != linked || cfg.Mode != config.ModeRemote {
		t.Errorf("client config = %s (%s), want %s (remote)", cfg.BaseURL(), cfg.Mode, linked)
	}
}
