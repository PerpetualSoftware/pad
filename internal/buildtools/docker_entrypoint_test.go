package buildtools

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDockerEntrypoint(t *testing.T) {
	type testCase struct {
		name      string
		env       []string
		nonRoot   bool
		wantCode  int
		wantError string
		wantCalls string
	}
	cases := []testCase{
		{
			name: "unchanged_ids", env: []string{"PUID=1000", "PGID=1000"},
			wantCalls: "chown -R 1000:1000 /data\nsu-exec pad true\n",
		},
		{
			name: "remapped_ids", env: []string{"PUID=99", "PGID=100"},
			wantCalls: "groupmod -o -g 100 pad\nusermod -o -u 99 -g 100 pad\nchown -R 99:100 /data\nsu-exec pad true\n",
		},
		{
			name: "maximum_ids", env: []string{"PUID=4294967294", "PGID=4294967294"},
			wantCalls: "groupmod -o -g 4294967294 pad\nusermod -o -u 4294967294 -g 4294967294 pad\nchown -R 4294967294:4294967294 /data\nsu-exec pad true\n",
		},
		{
			name:      "unset_ids",
			wantCalls: "groupmod -o -g 100 pad\nusermod -o -u 99 -g 100 pad\nchown -R 99:100 /data\nsu-exec pad true\n",
		},
		{
			name: "non_root_passthrough", env: []string{"PUID=00"}, nonRoot: true,
			wantCalls: "true\n",
		},
	}
	for _, id := range []struct {
		name, other, rootWord, kind string
	}{
		{"PUID", "PGID", "root", "uid"},
		{"PGID", "PUID", "root group", "gid"},
	} {
		for _, invalid := range []struct {
			value, reason string
		}{
			{"0", "root"},
			{"00", "root"},
			{"000", "root"},
			{"0000000000", "root"},
			{"007", "leading zeros"},
			{"0099", "leading zeros"},
			{"", "positive integer"},
			{"abc", "positive integer"},
			{"-1", "positive integer"},
			{"1x", "positive integer"},
			{"4294967295", "range"},
			{"99999999999", "range"},
			{"18446744073709551616", "range"},
		} {
			var message string
			switch invalid.reason {
			case "root":
				message = fmt.Sprintf("%s=%s (%s) is rejected — set a non-zero %s to keep pad unprivileged", id.name, invalid.value, id.rootWord, id.kind)
			case "leading zeros":
				message = fmt.Sprintf("%s must not have leading zeros, got '%s'", id.name, invalid.value)
			case "positive integer":
				message = fmt.Sprintf("%s must be a positive integer, got '%s'", id.name, invalid.value)
			case "range":
				message = fmt.Sprintf("%s out of range (max 4294967294), got '%s'", id.name, invalid.value)
			}
			cases = append(cases, testCase{
				name:      id.name + "=" + invalid.value,
				env:       []string{id.name + "=" + invalid.value, id.other + "=1000"},
				wantCode:  1,
				wantError: "docker-entrypoint: " + message,
			})
		}
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, stderr, calls := runDockerEntrypoint(t, tc.env, tc.nonRoot)
			if code != tc.wantCode {
				t.Errorf("exit code = %d, want %d; stderr=%q", code, tc.wantCode, stderr)
			}
			if tc.wantError == "" {
				if stderr != "" {
					t.Errorf("unexpected stderr: %q", stderr)
				}
			} else if !strings.Contains(stderr, tc.wantError) {
				t.Errorf("stderr = %q, want substring %q", stderr, tc.wantError)
			}
			if calls != tc.wantCalls {
				t.Errorf("calls = %q, want %q", calls, tc.wantCalls)
			}
		})
	}
}

func runDockerEntrypoint(t *testing.T, env []string, nonRoot bool) (int, string, string) {
	t.Helper()
	if _, err := os.Stat("/bin/sh"); os.IsNotExist(err) {
		t.Skip("/bin/sh is unavailable")
	} else if err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "docker-entrypoint.sh"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	writeStub := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	uid := "0"
	if nonRoot {
		uid = "1000"
	}
	writeStub("id", fmt.Sprintf(`case "$*" in
    '-u') printf '%%s\n' '%s' ;;
    '-u pad'|'-g pad') printf '1000\n' ;;
    *) exit 1 ;;
esac
`, uid))
	// printf is a shell builtin; every external command uses an isolated stub.
	// Relative logs stay in cmd.Dir, without adding variables to the minimal env.
	for _, name := range []string{"groupmod", "usermod", "chown", "su-exec"} {
		writeStub(name, fmt.Sprintf("printf '%%s %%s\\n' '%s' \"$*\" >> calls.log\nexit 0\n", name))
	}
	writeStub("true", "printf 'true\\n' >> calls.log\nexit 0\n")
	cmd := exec.Command("/bin/sh", script, "true")
	cmd.Dir = dir
	cmd.Env = append([]string{"PATH=" + bin}, env...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if _, ok := err.(*exec.ExitError); !ok {
			t.Fatalf("run entrypoint: %v", err)
		}
	}
	calls, err := os.ReadFile(filepath.Join(dir, "calls.log"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return cmd.ProcessState.ExitCode(), stderr.String(), string(calls)
}
