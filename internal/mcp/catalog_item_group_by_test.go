package mcp

import (
	"context"
	"strings"
	"testing"
)

func TestPadItemGroupByAbsentFromCatalog(t *testing.T) {
	for _, param := range padItemTool.Schema.Params {
		if param.Name == "group_by" {
			t.Fatal("pad_item still exposes group_by")
		}
	}
}

func TestPadItemGroupByDroppedBeforeStdioDispatch(t *testing.T) {
	disp := &fakeDispatcher{}
	env := ActionEnv{Doc: liveCmdhelpDoc(t), Workspace: NewWorkspaceState("docapp"), Dispatcher: disp}
	res, err := padItemTool.Actions["list"](context.Background(), map[string]any{"group_by": "status"}, env)
	if err != nil || res != nil && res.IsError {
		t.Fatalf("list failed: %v, %+v", err, res)
	}
	args := strings.Join(disp.gotArgs, " ")
	if strings.Contains(args, "--group-by") {
		t.Fatalf("stdio forwards removed parameter: %s", args)
	}
	if !strings.Contains(args, "--format json") {
		t.Fatalf("stdio lost JSON output: %s", args)
	}
}
