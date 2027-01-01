package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TASK-2005 drift guard.
//
// The MCP tool catalog (internal/mcp/catalog_*.go) is the source of truth for
// what tools and actions exist. Two documents must cover it, or agents
// under-discover tools:
//
//   - the server instructions handed to every MCP session, which must list
//     every action on the line of the tool it belongs to;
//   - README.md, which must have a table row for every tool.
//
// The action check is scoped to the tool's own line, so an action documented
// under one tool cannot satisfy the check for another.

// TestInstructionsMDCoversEveryCatalogAction asserts every tool in the live
// Catalog has a documentation bullet in instructions.md, and every one of
// its actions appears on that bullet.
func TestInstructionsMDCoversEveryCatalogAction(t *testing.T) {
	if len(Catalog) == 0 {
		t.Fatal("Catalog is empty — init() registration broke; drift guard cannot run")
	}

	text := Instructions() + "\n" + AppsInstructions
	if strings.Contains(text, "{actions}") {
		t.Error("an {actions} placeholder was not filled: the bullet's tool is not in the catalog, or the bullet has two")
	}
	for _, def := range append(append([]ToolDef{}, Catalog...), AppCatalog...) {
		line := findToolLine(text, "- `"+def.Name+"`")
		if line == "" {
			t.Errorf("tool %q is in the catalog but has no '- `%s` — …' bullet in instructions.md — document it under the '## Tool surface' section", def.Name, def.Name)
			continue
		}
		for action := range def.Actions {
			if !containsAction(line, action) {
				t.Errorf("action %q of tool %q is in the catalog but not documented on %q's instructions.md bullet — list the actions as {actions}", action, def.Name, def.Name)
			}
		}
	}
}

// TestReadmeTableCoversEveryCatalogTool asserts the README catalog table has a
// row for every tool in the live Catalog.
func TestReadmeTableCoversEveryCatalogTool(t *testing.T) {
	readme := readRepoFile(t, "README.md")

	for _, def := range append(append([]ToolDef{}, Catalog...), AppCatalog...) {
		if findToolLine(readme, "| `"+def.Name+"` |") == "" {
			t.Errorf("tool %q is in the catalog but has no '| `%s` | … |' row in the README catalog table", def.Name, def.Name)
		}
	}
}

// findToolLine returns the first line of doc whose trimmed form starts with
// prefix (the tool's documentation-line marker), or "" if none matches.
// Scoping the action search to a single line keeps one tool's actions from
// satisfying another tool's coverage check.
func findToolLine(doc, prefix string) string {
	for _, line := range strings.Split(doc, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), prefix) {
			return line
		}
	}
	return ""
}

// containsAction reports whether a tool's documentation line names the action.
func containsAction(line, action string) bool {
	return strings.Contains(line, action)
}

// readRepoFile reads a file relative to the repo root. Go runs tests with the
// package directory as the working directory, so the repo root is two levels
// up from internal/mcp.
func readRepoFile(t *testing.T, rel string) string {
	t.Helper()
	path := filepath.Join("..", "..", rel)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("cannot read %s (%s): %v", rel, path, err)
	}
	return string(b)
}
