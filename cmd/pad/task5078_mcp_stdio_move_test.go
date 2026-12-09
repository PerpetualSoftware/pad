package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/cmdhelp"
	"github.com/PerpetualSoftware/pad/internal/mcp"
	"github.com/PerpetualSoftware/pad/internal/models"
)

// TASK-5078: pad_item move over stdio runs `pad item move --format json`.
// It used to get a text line back, so structuredContent was empty and the
// warnings.not_unique the server instructions promise never reached an agent
// on this transport, only on the remote one. Both transports now return the
// moved item with its warnings.
func TestTASK5078_StdioItemMoveReturnsStructuredWarnings(t *testing.T) {
	h, get := recordingStub(moveStub)
	root := tzCLIWithLocal(t, h, time.UTC)
	t.Setenv(padHelperEnv, "1")
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var fn mcp.ActionFn
	for _, def := range mcp.Catalog {
		if def.Name == "pad_item" {
			fn = def.Actions["move"]
		}
	}
	if fn == nil {
		t.Fatal("pad_item has no move action")
	}
	input := map[string]any{"workspace": "test", "ref": "TASK-5", "target_collection": "ideas"}
	doc := cmdhelp.Build(root, root, cmdhelp.Options{Binary: "pad", MaxDepth: -1})
	env := mcp.ActionEnv{Doc: doc, Workspace: mcp.NewWorkspaceState("test"), Dispatcher: &mcp.ExecDispatcher{Binary: bin}}

	stdio, err := fn(context.Background(), input, env)
	if err != nil {
		t.Fatal(err)
	}
	if stdio.IsError {
		t.Fatalf("stdio move is an error: %+v (calls %+v)", stdio, get())
	}
	assertMoveResult(t, "stdio", stdio)

	// The remote transport, against the same stub.
	rh, _ := recordingStub(moveStub)
	env.Dispatcher = &mcp.HTTPHandlerDispatcher{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body == nil {
			r.Body = http.NoBody
		}
		rh(w, r)
	}), UserResolver: func(context.Context) *models.User { return &models.User{ID: "u"} }}
	remote, err := fn(context.Background(), input, env)
	if err != nil {
		t.Fatal(err)
	}
	assertMoveResult(t, "remote", remote)
}

func assertMoveResult(t *testing.T, transport string, res *mcp.CallToolResult) {
	t.Helper()
	if res.IsError {
		t.Fatalf("%s: isError: %+v", transport, res)
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var sc struct {
		Ref      string `json:"ref"`
		Warnings struct {
			NotUnique []struct {
				Message string `json:"message"`
			} `json:"not_unique"`
		} `json:"warnings"`
	}
	if err := json.Unmarshal(raw, &sc); err != nil || sc.Ref != "IDEA-9" {
		t.Fatalf("%s: structuredContent = %s (err %v), want the moved item", transport, raw, err)
	}
	if len(sc.Warnings.NotUnique) != 1 || !strings.Contains(sc.Warnings.NotUnique[0].Message, "TASK-2 already holds it") {
		t.Fatalf("%s: structuredContent.warnings.not_unique = %s", transport, raw)
	}
}
