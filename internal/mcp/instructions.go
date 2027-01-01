package mcp

import (
	_ "embed"
	"strings"
	"sync"
)

// Instructions is the server-level instructions string advertised to
// MCP clients in the initialize response. Tells agents WHEN to reach
// for pad and gives a quick orientation to the tool surface and
// resources — same role the description text plays in tools/list,
// but at the server level so a host can show it before the first
// tool call.
//
// The Svelte MCP server in the dogfooding session that triggered
// PLAN-969 explicitly told the model "use this whenever Svelte
// development is involved." Pad does the same: a short, MCP-aware
// adaptation of skills/pad/SKILL.md's opener, embedded at build
// time so there's a single source of truth.
//
// Both ExecDispatcher (stdio) and HTTPHandlerDispatcher (HTTP) read
// this same string — the local handshake passes it via
// server.WithInstructions in NewServer (server.go); the future
// remote handshake in PLAN-943 will do the same.
//
// It is built on first use, because the catalog is filled in init functions.
var Instructions = sync.OnceValue(buildInstructions)

//go:embed instructions.md
var instructionsSource string

// buildInstructions turns instructions.md into the text clients get. The file
// keeps each sentence of a tool bullet on its own indented line and leaves the
// action list out, so two changes to one tool rarely touch the same line.
func buildInstructions() string {
	text := strings.ReplaceAll(instructionsSource, "\n  ", " ")
	lines := strings.Split(text, "\n")
	for _, def := range Catalog {
		for i, line := range lines {
			if strings.HasPrefix(line, "- `"+def.Name+"` ") {
				lines[i] = strings.Replace(line, "{actions}", strings.Join(sortedActionNames(def), " / "), 1)
			}
		}
	}
	return strings.Join(lines, "\n")
}

// AppsInstructions is appended only on the remote HTTP Apps surface.
//
//go:embed apps_instructions.md
var AppsInstructions string
