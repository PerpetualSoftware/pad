package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/config"
)

// TestRelativeDataDirMCPChild is the child side: it loads config as any `pad`
// command does and, on the refusal, fails the way the CLI does.
func TestRelativeDataDirMCPChild(t *testing.T) {
	if os.Getenv("RELATIVE_DATA_DIR_MCP_CHILD") != "1" {
		t.Skip("child-process entry point")
	}
	if _, err := config.Load(); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	fmt.Fprintln(os.Stderr, "Error: config loaded; the refusal did not happen")
	os.Exit(1)
}

// A dispatched child refused for a relative PAD_DATA_DIR fails, and the
// refusal is what the agent reads: it names the variable and the fix.
func TestDispatchedChildRefusalReachesTheAgent(t *testing.T) {
	wrapper := filepath.Join(t.TempDir(), "pad")
	script := fmt.Sprintf("#!/bin/sh\nexec %q -test.run '^TestRelativeDataDirMCPChild$' -test.count=1\n", os.Args[0])
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RELATIVE_DATA_DIR_MCP_CHILD", "1")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PAD_DATA_DIR", "data")
	t.Setenv("PAD_DB_PATH", "")
	t.Chdir(t.TempDir())
	abs, err := filepath.Abs("data")
	if err != nil {
		t.Fatal(err)
	}
	want := `PAD_DATA_DIR must be an absolute path, got "data" (from this directory it would be ` + abs + `)`

	res, err := (&ExecDispatcher{Binary: wrapper}).Dispatch(context.Background(), []string{"item", "list"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res == nil || !res.IsError {
		t.Fatalf("the refused child did not produce an error result: %+v", res)
	}
	txt := textOf(res)
	var env struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(txt), &env); err != nil {
		t.Fatalf("the error result is not the JSON envelope: %v: %s", err, txt)
	}
	if !strings.Contains(env.Error.Message, want) {
		t.Fatalf("the agent-facing error does not carry the refusal\n got %q\nwant it to contain %q", env.Error.Message, want)
	}
}
