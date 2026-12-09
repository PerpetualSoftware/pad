package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestMain_RelativeDataDirChild is the child side: it runs the real main()
// with the arguments RELATIVE_DATA_DIR_CHILD selects, so the exit status the
// parent sees is the one a user would.
func TestMain_RelativeDataDirChild(t *testing.T) {
	switch os.Getenv("RELATIVE_DATA_DIR_CHILD") {
	case "":
		t.Skip("child-process entry point")
	case "server":
		runMainWith("server", "start", "--host", "127.0.0.1", "--port", os.Getenv("RELATIVE_DATA_DIR_PORT"))
	case "mcp":
		runMainWith("mcp", "serve")
	case "watch":
		runMainWith("watch", "--stream", "--for-session")
	case "cli":
		runMainWith("item", "list", "--workspace", "w")
	}
}

// runMainWith runs the real main() with these arguments. main may os.Exit;
// this is a child process, and the parent reads only its output and status.
func runMainWith(args ...string) {
	os.Args = append([]string{os.Args[0]}, args...)
	main()
}

// closedPort returns a loopback port nothing listens on, so a child that got
// past the refusal could reach no server.
func closedPort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	_ = ln.Close()
	return port
}

type refusalRun struct {
	code           int
	stdout, stderr string
}

func runRelativeDataDirChild(t *testing.T, which string, env ...string) refusalRun {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run", "^TestMain_RelativeDataDirChild$", "-test.count=1")
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(),
		"RELATIVE_DATA_DIR_CHILD="+which,
		"HOME="+t.TempDir(),
		"PAD_HOST=127.0.0.1",
		"PAD_PORT="+closedPort(t),
		"PAD_URL=",
	)
	cmd.Env = append(cmd.Env, env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("child %q did not exit within the timeout:\n%s%s", which, stdout.String(), stderr.String())
	}
	code := 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("run child %q: %v", which, err)
	}
	return refusalRun{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// Every way into pad refuses a relative PAD_DATA_DIR or PAD_DB_PATH with the
// same message and a non-zero exit, before it serves or reaches a server.
func TestRelativeDataDirIsRefusedByEveryEntryPoint(t *testing.T) {
	held, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	heldPort := strconv.Itoa(held.Addr().(*net.TCPAddr).Port)

	for _, v := range []struct{ name, value, other string }{
		{"PAD_DATA_DIR", "data", "PAD_DB_PATH="},
		{"PAD_DB_PATH", "db/pad.db", "PAD_DATA_DIR="},
	} {
		for _, which := range []string{"server", "mcp", "watch", "cli"} {
			t.Run(v.name+"/"+which, func(t *testing.T) {
				r := runRelativeDataDirChild(t, which, v.name+"="+v.value, v.other, "RELATIVE_DATA_DIR_PORT="+heldPort)
				if r.code == 0 {
					t.Fatalf("exit 0; want a refusal\nstdout:\n%s\nstderr:\n%s", r.stdout, r.stderr)
				}
				// The child's cwd is a fresh temp dir; only the tail of the
				// resolved path is fixed.
				prefix := v.name + ` must be an absolute path, got "` + v.value + `" (from this directory it would be `
				suffix := string(filepath.Separator) + filepath.FromSlash(v.value) + ")"
				i := strings.Index(r.stderr, prefix)
				if i < 0 {
					t.Fatalf("stderr does not carry the refusal %q:\n%s", prefix, r.stderr)
				}
				line := r.stderr[i:]
				if j := strings.IndexByte(line, '\n'); j >= 0 {
					line = line[:j]
				}
				if !strings.HasSuffix(line, suffix) {
					t.Fatalf("refusal line %q does not end with %q", line, suffix)
				}
				if which == "mcp" && r.stdout != "" {
					t.Fatalf("mcp serve wrote to its stdout before refusing:\n%s", r.stdout)
				}
				if which == "server" && strings.Contains(r.stderr, "level=") {
					t.Fatalf("server start logged before refusing:\n%s", r.stderr)
				}
			})
		}
	}
}
