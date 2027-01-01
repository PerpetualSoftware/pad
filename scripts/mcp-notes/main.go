// mcp-notes maintains the record of MCP tool surface changes. Run it from the
// repository root:
//
//	go run ./scripts/mcp-notes release X.Y.Z          # make mcp-release VERSION=X.Y.Z
//	go run ./scripts/mcp-notes check <base> <head>    # CI, pull requests
//	go run ./scripts/mcp-notes release-check          # CI, release branches
package main

import (
	"fmt"
	"os"

	"github.com/PerpetualSoftware/pad/internal/mcpnotes"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "mcp-notes:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	switch {
	case len(args) == 2 && args[0] == "release":
		return mcpnotes.Release(".", args[1], os.Stdout)
	case len(args) == 3 && args[0] == "check":
		return mcpnotes.Check(".", args[1], args[2], os.Stdout)
	case len(args) == 1 && args[0] == "release-check":
		return mcpnotes.ReleaseCheck(".")
	}
	return fmt.Errorf("usage: mcp-notes release X.Y.Z | check <base SHA> <head SHA> | release-check")
}
