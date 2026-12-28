package main

import (
	"context"
	"os"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/mcp"
)

// A stdio MCP server with no agent name and no registered session still refuses
// a body write that names no version, as remote MCP does (BUG-5393).
func TestStdioUnnamedUnguardedWriteIsRefused(t *testing.T) {
	env := newAgentEnv(t, "")
	t.Setenv("PAD_AGENT", "")
	t.Setenv("CLAUDECODE", "")
	t.Setenv(padHelperEnv, "1")
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	d := &mcp.ExecDispatcher{Binary: bin}
	update := func(extra ...string) *mcp.CallToolResult {
		t.Helper()
		args := append([]string{"--url", env.url, "--workspace", "demo", "--format", "json", "--content", "new body"}, extra...)
		res, err := d.Dispatch(context.Background(), []string{"item", "update"}, append(args, "--", env.refA))
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	res := update()
	refusal, _ := res.StructuredContent.(mcp.ErrorEnvelope)
	if !res.IsError || refusal.Error.Code != mcp.ErrContentWriteUnguarded {
		t.Fatalf("want content_write_unguarded, got %+v", res.StructuredContent)
	}
	if got := env.body(t, env.refA); got != "" {
		t.Fatalf("a refused write changed the body to %q", got)
	}
	if res := update("--replace"); res.IsError {
		t.Fatalf("a deliberate overwrite was refused: %+v", res.StructuredContent)
	}
	if got := env.body(t, env.refA); got != "new body" {
		t.Fatalf("body = %q", got)
	}
}
