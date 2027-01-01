package mcpnotes

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

const (
	testNone     = "kind: none\n\nReworded a description.\n"
	testBehavior = "kind: behavior\n\nA refusal now applies\nto every call.\n"
	testAdditive = "kind: additive\n\nA new action.\n"
	testLog      = "# Changelog\n\n" + marker + "\n\n## Before per-change notes\n\nOld text.\n"
	testGolden   = GoldenDir + "/stdio_tools_list.json"
)

// repo is a throwaway git repository that holds the files the command reads.
type repo struct {
	t   *testing.T
	dir string
}

func newRepo(t *testing.T) *repo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available") // The Nix build's sandbox has none.
	}
	// Inherited GIT_* variables (a hook sets GIT_DIR) would point git at
	// another repository.
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "GIT_") {
			t.Setenv(name, "")
			os.Unsetenv(name)
		}
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)

	r := &repo{t, t.TempDir()}
	r.git("init", "-q", "-b", "main")
	r.git("config", "user.name", "test")
	r.git("config", "user.email", "test@example.com")
	script, err := os.ReadFile("../../scripts/release-previous-tag.sh")
	if err != nil {
		t.Fatal(err)
	}
	r.write("scripts/release-previous-tag.sh", string(script))
	if err := os.Chmod(filepath.Join(r.dir, "scripts/release-previous-tag.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	r.write(NotesDir+"/README.md", "The format.\n")
	r.commit()
	r.git("tag", "v0.1.0") // A release from before the files existed.
	r.write(NumberFile, "0.145\n")
	r.write(ChangelogFile, testLog)
	r.write(testGolden, "{}\n")
	r.commit()
	return r
}

func (r *repo) git(args ...string) string {
	r.t.Helper()
	out, err := git(r.dir, args...)
	if err != nil {
		r.t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

func (r *repo) write(file, content string) {
	r.t.Helper()
	path := filepath.Join(r.dir, file)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r *repo) note(name, content string) { r.t.Helper(); r.write(NotesDir+"/"+name, content) }

func (r *repo) remove(file string) {
	r.t.Helper()
	if err := os.Remove(filepath.Join(r.dir, file)); err != nil {
		r.t.Fatal(err)
	}
}

func (r *repo) read(file string) string {
	r.t.Helper()
	b, err := os.ReadFile(filepath.Join(r.dir, file))
	if err != nil {
		r.t.Fatal(err)
	}
	return string(b)
}

func (r *repo) commit() {
	r.t.Helper()
	r.git("add", "-A")
	r.git("commit", "-q", "--allow-empty", "-m", "change")
}

func (r *repo) release(version string) {
	r.t.Helper()
	if err := Release(r.dir, version, io.Discard); err != nil {
		r.t.Fatal(err)
	}
}

func TestCheck(t *testing.T) {
	const moved = "{\"moved\":true}\n"
	tests := []struct {
		name    string
		base    func(r *repo) // on main, before the branch
		branch  func(r *repo)
		wantErr string // "" passes
		wantOut string
	}{
		{
			name:    "golden moved without a note",
			branch:  func(r *repo) { r.write(testGolden, moved) },
			wantErr: "no note records it",
		},
		{
			name:   "golden moved with a note",
			branch: func(r *repo) { r.write(testGolden, moved); r.note("a.md", testAdditive) },
		},
		{
			name:    "revert deletes the note",
			base:    func(r *repo) { r.note("a.md", testAdditive); r.write(testGolden, moved) },
			branch:  func(r *repo) { r.remove(NotesDir + "/a.md"); r.write(testGolden, "{}\n") },
			wantOut: "::warning::This change deletes the pending MCP note a.md.",
		},
		{
			name:    "hand-edited history",
			branch:  func(r *repo) { r.write(ChangelogFile, testLog+"More.\n") },
			wantErr: "written by make mcp-release",
		},
		{
			name:    "hand-edited number",
			branch:  func(r *repo) { r.write(NumberFile, "0.146\n") },
			wantErr: "written by make mcp-release",
		},
		{
			name: "command output with a later note pending",
			base: func(r *repo) { r.note("a.md", testAdditive) },
			branch: func(r *repo) {
				r.release("0.2.0")
				r.commit()
				r.git("checkout", "-q", "main")
				r.note("later.md", testBehavior)
				r.commit()
				r.git("checkout", "-q", "branch")
				r.git("merge", "-q", "--no-edit", "main")
			},
		},
		{
			name: "main merged into the branch",
			branch: func(r *repo) {
				r.write("other.txt", "x\n")
				r.commit()
				r.git("checkout", "-q", "main")
				r.write(testGolden, moved)
				r.note("a.md", testAdditive)
				r.commit()
				r.release("0.2.0")
				r.commit()
				r.git("checkout", "-q", "branch")
				r.git("merge", "-q", "--no-edit", "main")
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newRepo(t)
			if tt.base != nil {
				tt.base(r)
				r.commit()
			}
			r.git("checkout", "-q", "-b", "branch")
			tt.branch(r)
			r.commit()
			var out strings.Builder
			err := Check(r.dir, r.git("rev-parse", "main"), r.git("rev-parse", "branch"), &out)
			if tt.wantErr == "" && err != nil || tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Errorf("error = %v, want %q", err, tt.wantErr)
			}
			if got := out.String(); tt.wantOut == "" && got != "" || !strings.Contains(got, tt.wantOut) {
				t.Errorf("output = %q, want %q", got, tt.wantOut)
			}
		})
	}
}

func TestRelease(t *testing.T) {
	t.Run("mixed notes and a higher number in another tag", func(t *testing.T) {
		r := newRepo(t)
		r.git("checkout", "-q", "-b", "other")
		r.write(NumberFile, "0.150\n")
		r.commit()
		r.git("tag", "v0.9.0")
		r.git("checkout", "-q", "main")
		r.note("b.md", testAdditive)
		r.note("a.md", testAdditive+"\nMore.\n")
		r.note("c.md", testBehavior)
		r.note("d.md", testNone)
		r.release("0.2.0")

		want := strings.Replace(testLog, marker+"\n", marker+`

## 0.151 (Pad 0.2.0)

### Behavior

- A refusal now applies
  to every call.

### Additive

- A new action.

  More.
- A new action.

### No new number

- Reworded a description.
`, 1)
		if got := r.read(ChangelogFile); got != want {
			t.Errorf("changelog:\n%s\nwant:\n%s", got, want)
		}
		if got := r.read(NumberFile); got != "0.151\n" {
			t.Errorf("number = %q", got)
		}
		if names, err := pendingNames(r.dir); err != nil || len(names) != 0 {
			t.Errorf("notes left: %v, %v", names, err)
		}
	})

	t.Run("only none notes", func(t *testing.T) {
		r := newRepo(t)
		r.note("a.md", testNone)
		r.release("0.2.0")
		if got := r.read(NumberFile); got != "0.145\n" {
			t.Errorf("number = %q", got)
		}
		if !strings.Contains(r.read(ChangelogFile), "\n## 0.145, no new number (Pad 0.2.0)\n") {
			t.Errorf("changelog:\n%s", r.read(ChangelogFile))
		}
	})

	t.Run("no notes", func(t *testing.T) {
		r := newRepo(t)
		r.release("0.2.0")
		if status := r.git("status", "--porcelain"); status != "" {
			t.Errorf("files changed: %s", status)
		}
	})

	t.Run("the previous release's section is missing", func(t *testing.T) {
		r := newRepo(t)
		r.git("checkout", "-q", "-b", "release")
		r.note("a.md", testAdditive)
		r.release("0.2.0")
		r.commit()
		r.git("tag", "v0.2.0")
		r.git("checkout", "-q", "main")
		r.note("b.md", testAdditive)
		r.commit()
		err := Release(r.dir, "0.3.0", io.Discard)
		if err == nil || !strings.Contains(err.Error(), "Merge its PR first") {
			t.Errorf("error = %v", err)
		}
		if status := r.git("status", "--porcelain"); status != "" {
			t.Errorf("files changed: %s", status)
		}
	})
}

func TestReleaseCheck(t *testing.T) {
	r := newRepo(t)
	if err := ReleaseCheck(r.dir); err != nil {
		t.Errorf("only the README: %v", err)
	}
	r.note("a.md", testNone)
	if err := ReleaseCheck(r.dir); err == nil || !strings.Contains(err.Error(), "a.md") {
		t.Errorf("a pending note: %v", err)
	}
}

func TestAdvertised(t *testing.T) {
	for _, tt := range []struct{ name, note, want string }{
		{"no notes", "", "0.145"},
		{"none", testNone, "0.145"},
		{"behavior", testBehavior, "0.145+dev"},
	} {
		notes := fstest.MapFS{"unreleased/README.md": {Data: []byte("The format.\n")}}
		if tt.note != "" {
			notes["unreleased/a.md"] = &fstest.MapFile{Data: []byte(tt.note)}
		}
		if got := Advertised("0.145\n", notes); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}
