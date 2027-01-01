package mcp

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

func TestStdioLiftsTrailingHint(t *testing.T) {
	t.Run("lifts trailing Hint line after usage block and flag error", func(t *testing.T) {
		stderr := `Usage:
  pad item comment <ref> [message] [flags]

Flags:
  -h, --help   help for comment

Error: unknown flag: --body
Hint: the message is the second argument: pad item comment <ref> [message], or pass --stdin
`
		res := classifyExecError(context.Background(), []string{"item", "comment"}, errors.New("exit status 1"), stderr, nil)
		env := decodeEnvelope(t, res)
		if env.Error.Code != ErrValidationFailed {
			t.Fatalf("Code = %q, want %q", env.Error.Code, ErrValidationFailed)
		}
		wantPrefix := "the message is the second argument: pad item comment <ref> [message], or pass --stdin"
		if !strings.HasPrefix(env.Error.Hint, wantPrefix) {
			t.Errorf("Hint = %q, want prefix %q", env.Error.Hint, wantPrefix)
		}
		if strings.Contains(env.Error.Hint, "Usage:") {
			t.Errorf("Hint leaked Usage block: %q", env.Error.Hint)
		}
		if strings.Contains(env.Error.Hint, "Hint: ") {
			t.Errorf("Hint should not retain literal 'Hint: ' prefix: %q", env.Error.Hint)
		}
		if !strings.Contains(env.Error.Hint, "unknown flag: --body") {
			t.Errorf("Hint dropped flag error text: %q", env.Error.Hint)
		}
	})

	t.Run("mid-stderr Hint line is left as is", func(t *testing.T) {
		stderr := "Hint: not at the end\nError: unknown flag: --body\n"
		res := classifyExecError(context.Background(), []string{"item", "comment"}, errors.New("exit status 1"), stderr, nil)
		env := decodeEnvelope(t, res)
		if env.Error.Code != ErrValidationFailed {
			t.Fatalf("Code = %q, want %q", env.Error.Code, ErrValidationFailed)
		}
		if !strings.Contains(env.Error.Hint, "Hint: not at the end") {
			t.Errorf("expected mid-stderr Hint line to remain untouched, got %q", env.Error.Hint)
		}
	})

	t.Run("skipped for no_workspace", func(t *testing.T) {
		stderr := "Error: no workspace linked. Run 'pad workspace init' to create one\n" +
			"Hint: pass --workspace <slug> (pad workspace list shows yours), or run pad workspace link <slug> here\n"
		res := classifyExecError(context.Background(), []string{"item", "list"}, errors.New("exit status 1"), stderr, nil)
		env := decodeEnvelope(t, res)
		if env.Error.Code != ErrNoWorkspace {
			t.Fatalf("Code = %q, want %q", env.Error.Code, ErrNoWorkspace)
		}
		if strings.Contains(env.Error.Hint, "pad workspace link") {
			t.Errorf("no_workspace should skip CLI trailing hint, got %q", env.Error.Hint)
		}
	})

	t.Run("skipped for unknown_workspace", func(t *testing.T) {
		stderr := "Error: workspace 'acem' not found\nHint: did you mean workspace \"acme\"?\n"
		res := classifyExecError(context.Background(), []string{"item", "list"}, errors.New("exit status 1"), stderr, nil)
		env := decodeEnvelope(t, res)
		if env.Error.Code != ErrUnknownWorkspace {
			t.Fatalf("Code = %q, want %q", env.Error.Code, ErrUnknownWorkspace)
		}
		if strings.Contains(env.Error.Hint, `did you mean workspace "acme"?`) {
			t.Errorf("unknown_workspace should skip CLI trailing hint, got %q", env.Error.Hint)
		}
	})

	t.Run("does not duplicate hint already present", func(t *testing.T) {
		stderr := structuredErrorMarker + `{"error":{"code":"rate_limited","message":"Too many requests","hint":"Wait 5s before retrying."}}` + "\n" +
			"Hint: Wait 5s before retrying.\n"
		res := classifyExecError(context.Background(), []string{"item", "list"}, errors.New("exit status 1"), stderr, nil)
		env := decodeEnvelope(t, res)
		if strings.Count(env.Error.Hint, "Wait 5s before retrying.") != 1 {
			t.Errorf("hint was duplicated: %q", env.Error.Hint)
		}
	})
}

func TestRemoteMergesUpstreamHint(t *testing.T) {
	t.Run("prepends upstream hint on not_found", func(t *testing.T) {
		body := []byte(`{"error":{"code":"not_found","message":"Collection not found","hint":"did you mean collection \"tasks\"?"}}`)
		res := classifyHTTPStatusKind(
			context.Background(),
			"item list",
			"/api/v1/workspaces/ws/collections/taks/items",
			http.StatusNotFound,
			body,
			nil,
			ResourceCollection,
			"taks",
		)
		env := decodeEnvelope(t, res)
		if env.Error.Code != ErrNotFound {
			t.Fatalf("Code = %q, want %q", env.Error.Code, ErrNotFound)
		}
		wantPrefix := `did you mean collection "tasks"? `
		if !strings.HasPrefix(env.Error.Hint, wantPrefix) {
			t.Errorf("Hint = %q, want prefix %q", env.Error.Hint, wantPrefix)
		}
		if !strings.Contains(env.Error.Hint, "pad_collection list") {
			t.Errorf("expected existing hint to follow upstream hint, got %q", env.Error.Hint)
		}
	})

	t.Run("prepends upstream hint on validation error", func(t *testing.T) {
		body := []byte(`{"error":{"code":"validation_error","message":"invalid status","hint":"valid statuses: open, done"}}`)
		res := classifyHTTPStatusKind(
			context.Background(),
			"item update",
			"/api/v1/workspaces/ws/items/TASK-1",
			http.StatusBadRequest,
			body,
			nil,
			ResourceItem,
			"TASK-1",
		)
		env := decodeEnvelope(t, res)
		if env.Error.Code != ErrValidationFailed {
			t.Fatalf("Code = %q, want %q", env.Error.Code, ErrValidationFailed)
		}
		if !strings.HasPrefix(env.Error.Hint, "valid statuses: open, done") {
			t.Errorf("Hint = %q, want upstream hint prepended", env.Error.Hint)
		}
	})

	// BUG-5596: the word "workspace" in the hint is not a workspace 404.
	t.Run("item found in another workspace stays item_not_found", func(t *testing.T) {
		body := []byte(`{"error":{"code":"not_found","message":"Item not found","hint":"TASK-5 is in workspace \"x\", which you can read; retry there."}}`)
		res := classifyHTTPStatus(context.Background(), "item show", http.StatusNotFound, body, nil)
		env := decodeEnvelope(t, res)
		if env.Error.Code != ErrItemNotFound {
			t.Fatalf("Code = %q, want %q", env.Error.Code, ErrItemNotFound)
		}
		if !strings.HasPrefix(env.Error.Hint, `TASK-5 is in workspace "x", which you can read; retry there.`) {
			t.Errorf("Hint = %q, want the upstream hint first", env.Error.Hint)
		}
	})

	t.Run("skips upstream hint for unknown_workspace", func(t *testing.T) {
		body := []byte(`{"error":{"code":"not_found","message":"Workspace not found","hint":"did you mean workspace \"acme\"?"}}`)
		res := classifyHTTPStatusKind(
			context.Background(),
			"item list",
			"/api/v1/workspaces/acem/items",
			http.StatusNotFound,
			body,
			nil,
			ResourceWorkspace,
			"acem",
		)
		env := decodeEnvelope(t, res)
		if env.Error.Code != ErrUnknownWorkspace {
			t.Fatalf("Code = %q, want %q", env.Error.Code, ErrUnknownWorkspace)
		}
		if strings.Contains(env.Error.Hint, `did you mean workspace "acme"?`) {
			t.Errorf("unknown_workspace should skip upstream hint, got %q", env.Error.Hint)
		}
	})
}

func TestPrependHintKeepsResultMeta(t *testing.T) {
	res := NewErrorResult(ErrorPayload{Code: ErrPermissionDenied, Message: "denied"})
	res.Meta = mcp.NewMetaFromMap(map[string]any{"mcp/www_authenticate": []string{"Bearer x"}})
	out := prependHintToResult(res, "try again signed in")
	if got := envelopeFrom(out).Error.Hint; got != "try again signed in" {
		t.Fatalf("hint = %q, want the prepended hint", got)
	}
	if out.Meta == nil || out.Meta.AdditionalFields["mcp/www_authenticate"] == nil {
		t.Fatalf("result meta was dropped: %+v", out.Meta)
	}
}
