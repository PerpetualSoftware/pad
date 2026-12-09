package buildtools

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// A relative PAD_DATA_DIR or PAD_DB_PATH is refused with config.Load's
// message before the script stages, writes the refresh marker or stops
// anything: the running server still answers as itself, no binary is
// installed and no marker is left. The value is refused whether it is in the
// caller's environment or only in the running server's, which the script
// captures and adopts before the stop.
func TestInstallRefresh_RefusesARelativeDataDirBeforeStopping(t *testing.T) {
	requireScriptDeps(t)
	for _, tc := range []struct {
		name       string
		varName    string
		value      string
		serverOnly bool
	}{
		{"caller PAD_DATA_DIR", "PAD_DATA_DIR", "data", false},
		{"caller PAD_DB_PATH", "PAD_DB_PATH", "db/pad.db", false},
		{"server PAD_DATA_DIR", "PAD_DATA_DIR", "data", true},
		{"server PAD_DB_PATH", "PAD_DB_PATH", "db/pad.db", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.serverOnly {
				if _, err := os.Stat("/proc/self/environ"); err != nil {
					t.Skip("the server environment is captured from /proc")
				}
			}
			home, dir := t.TempDir(), t.TempDir()
			serverDir, callerDir := realDir(t, t.TempDir()), realDir(t, t.TempDir())
			name := uniqueName(t)
			defer killStub(t, name)
			port := freePort(t)
			const commit = "abc1234"

			built := installStub(t, dir, name)
			installed := filepath.Join(home, "bin", name)
			if err := os.MkdirAll(filepath.Dir(installed), 0o755); err != nil {
				t.Fatal(err)
			}
			absDir := filepath.Join(home, "abs-data")
			e := stubEnv{version: "pad version dev (" + commit + " x)", healthy: "1",
				argvLog: filepath.Join(home, "argv.log"), port: port, home: home, dataDir: absDir}
			relative := []string{"PAD_DATA_DIR=", "PAD_DB_PATH=", tc.varName + "=" + tc.value}

			pre := exec.Command(built, "server", "start", "--host", "127.0.0.1")
			pre.Env = e.env()
			if tc.serverOnly {
				pre.Env = append(pre.Env, relative...)
			}
			pre.Dir = serverDir
			startPreServer(t, pre, "127.0.0.1", port)
			prePid := strconv.Itoa(pre.Process.Pid)

			var extra []string
			if !tc.serverOnly {
				extra = relative
			}
			res := runScriptIn(t, e, callerDir, built, installed, commit, extra...)
			if res.err == nil {
				t.Fatalf("refresh succeeded with a relative %s\nstdout=%s\nstderr=%s", tc.varName, res.stdout, res.stderr)
			}
			// A value adopted from the server is named where that server
			// resolves it, not where the caller would.
			want := tc.varName + ` must be an absolute path, got "` + tc.value + `" (from this directory it would be ` + filepath.Join(callerDir, tc.value) + `)`
			if tc.serverOnly {
				want = tc.varName + ` must be an absolute path, got "` + tc.value + `" (the running server resolves it to ` + filepath.Join(serverDir, tc.value) + `)`
			}
			if !strings.Contains(res.stderr, want) {
				t.Errorf("stderr does not carry the refusal %q:\n%s", want, res.stderr)
			}
			if tc.serverOnly && !strings.Contains(res.stderr, "The running server (pid "+prePid+") was started with it") {
				t.Errorf("the refusal does not say the value came from the running server (pid %s):\n%s", prePid, res.stderr)
			}
			if !tc.serverOnly && strings.Contains(res.stdout, "captured server") {
				t.Errorf("the script captured the server before refusing:\n%s", res.stdout)
			}
			if got, err := pidAnswersAt(port); err != nil || got != prePid {
				t.Fatalf("the running server did not survive untouched: %q, %v; want pid %s", got, err, prePid)
			}
			if _, err := os.Stat(installed); !os.IsNotExist(err) {
				t.Errorf("the binary was installed at %s (stat err=%v)", installed, err)
			}
			for _, root := range []string{home, serverDir, callerDir} {
				_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
					if err == nil && strings.HasPrefix(d.Name(), "refresh.lock") {
						t.Errorf("a refresh marker was written: %s", p)
					}
					return nil
				})
			}
		})
	}
}
