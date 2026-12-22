package mcp

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/cli"
	"github.com/PerpetualSoftware/pad/internal/cmdhelp"
)

// Tests that `pad mcp serve --profile X` keeps its identity (TASK-5255).

// flagValues returns every value args gives --name, up to the `--` that ends
// the flags.
func flagValues(args []string, name string) []string {
	var out []string
	for i, a := range args {
		if a == "--" {
			break
		}
		if a == "--"+name && i+1 < len(args) {
			out = append(out, args[i+1])
		}
	}
	return out
}

// An agent's tool input can neither replace nor suppress the profile the
// server was started with, even for a command that declares such a flag.
func TestProfile_ToolInputCannotChangeTheStartupProfile(t *testing.T) {
	root := map[string]string{"url": "", "profile": "bot"}
	for name, cmd := range map[string]cmdhelp.Command{
		"undeclared": {},
		"declared":   {Flags: map[string]cmdhelp.Flag{"profile": {Type: "string"}}},
	} {
		for _, input := range []map[string]any{
			nil,
			{"profile": "default"},
			{"profile": ""},
			{"profile": nil},
		} {
			args, err := BuildCLIArgs(cmd, input, "ws", root)
			if err != nil {
				t.Fatal(err)
			}
			if got := flagValues(args, "profile"); !reflect.DeepEqual(got, []string{"bot"}) {
				t.Errorf("%s, input %v: --profile values %q, want only the startup one (%q)", name, input, got, args)
			}
			if got := mergeDispatchInput(input, "ws", root)["profile"]; got != "bot" {
				t.Errorf("merged input %v: profile = %v, want the startup one", input, got)
			}
		}
		// Nor can it choose one when the server was started without.
		args, err := BuildCLIArgs(cmd, map[string]any{"profile": "bot"}, "ws", map[string]string{"profile": ""})
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(args, "--profile") {
			t.Errorf("%s: the input chose a profile: %q", name, args)
		}
	}
	if _, ok := mergeDispatchInput(map[string]any{"profile": "bot"}, "ws", map[string]string{"profile": ""})["profile"]; ok {
		t.Error("merged input: the input chose a profile")
	}
}

func TestProfile_ResourcesCarryIt(t *testing.T) {
	r := &resources{rootArgs: rootFlagsToArgs(map[string]string{"url": "", "profile": "bot"})}
	if want := []string{"--profile", "bot"}; !reflect.DeepEqual(r.rootArgs, want) {
		t.Errorf("rootArgs = %q, want %q", r.rootArgs, want)
	}
}

func TestProfile_InstallWritesIt(t *testing.T) {
	for _, agent := range []string{"cursor", "codex", "claude-desktop"} {
		t.Run(agent, func(t *testing.T) {
			inst := &Installer{Binary: "/bin/pad", Home: t.TempDir(), GOOS: "linux", Profile: "bot"}
			path, modified, err := inst.Install(agent)
			if err != nil || !modified {
				t.Fatalf("Install = %v, %v", modified, err)
			}
			readArgs := func() []any {
				t.Helper()
				if agent == "codex" {
					return readTOML(t, path)[codexServersKey].(map[string]any)[MCPServerKey].(map[string]any)["args"].([]any)
				}
				return readConfig(t, path)["mcpServers"].(map[string]any)[MCPServerKey].(map[string]any)["args"].([]any)
			}
			if got, want := readArgs(), []any{"mcp", "serve", "--profile", "bot"}; !reflect.DeepEqual(got, want) {
				t.Errorf("args = %v, want %v", got, want)
			}
			if _, modified, err := inst.Install(agent); err != nil || modified {
				t.Errorf("same install again = %v, %v; want already up to date", modified, err)
			}
			installed := false
			for _, row := range (&Installer{Home: inst.Home, GOOS: "linux"}).Status() {
				if row.Name == agent {
					installed = row.Installed && row.Command == "/bin/pad"
				}
			}
			if !installed {
				t.Error("status does not report the entry as installed")
			}
			// Another profile is a change, not "already up to date".
			inst.Profile, inst.TextOnly = "me", true
			if _, modified, err := inst.Install(agent); err != nil || !modified {
				t.Errorf("install with another profile = %v, %v; want modified", modified, err)
			}
			if got, want := readArgs(), []any{"mcp", "serve", "--text-only", "--profile", "me"}; !reflect.DeepEqual(got, want) {
				t.Errorf("args = %v, want %v", got, want)
			}
			if _, removed, err := (&Installer{Home: inst.Home, GOOS: "linux"}).Uninstall(agent); err != nil || !removed {
				t.Errorf("Uninstall = %v, %v", removed, err)
			}
		})
	}
}

// Naming the profile in a sign-in message must not change the error code an
// agent branches on.
func TestProfile_SignInMessagesKeepTheirErrorCode(t *testing.T) {
	t.Cleanup(cli.ClearProfileFlag)
	code := func(stderr string) ErrorCode {
		t.Helper()
		res := classifyExecError(context.Background(), []string{"item", "list"}, errors.New("exit status 1"), stderr, nil)
		env, ok := res.StructuredContent.(ErrorEnvelope)
		if !ok {
			t.Fatalf("no envelope for %q: %#v", stderr, res.StructuredContent)
		}
		return env.Error.Code
	}
	for _, tc := range []struct{ plain, named string }{
		{"Error: not logged in. Run 'pad auth login'",
			"Error: not logged in as profile \"bot\" (saved for this server: default). Run 'pad auth login --profile bot'"},
		{"Error: session expired. Run 'pad auth login'", "Error: session expired. Run 'pad auth login --profile bot'"},
		{"Error: Authentication required\nHint: https://x.example refused the stored sign-in. Run pad auth login to sign in again",
			"Error: Authentication required\nHint: https://x.example refused the stored sign-in. Run pad auth login --profile bot to sign in again"},
		{"Hint: no sign-in is stored for https://x.example. Run pad auth login, or check --url",
			"Hint: no sign-in is stored for https://x.example. Run pad auth login --profile bot, or check --url"},
		{"Error: not authenticated. Run 'pad auth login' in an interactive terminal",
			"Error: not authenticated. Run 'pad auth login --profile bot' in an interactive terminal"},
	} {
		if p, n := code(tc.plain), code(tc.named); p != n {
			t.Errorf("code %q became %q for %q", p, n, tc.named)
		}
	}
	if got := code("Error: Authentication required\nHint: Run pad auth login --profile bot"); got != ErrAuthRequired {
		t.Errorf("401 hint code = %q, want %q", got, ErrAuthRequired)
	}
	err := func() error { cli.SetProfileFlag(""); _, err := cli.ActiveProfile(); return err }()
	if got := code("Error: " + err.Error()); got != ErrValidationFailed {
		t.Errorf("invalid --profile code = %q, want %q", got, ErrValidationFailed)
	}

	cli.SetProfileFlag("bot")
	res := classifyExecError(context.Background(), []string{"item", "list"}, errors.New("exit status 1"), "Error: Authentication required", nil)
	if got := res.StructuredContent.(ErrorEnvelope).Error.Message; got != "Authentication required. Run `pad auth login --profile bot` to sign in." {
		t.Errorf("message = %q", got)
	}
}
