package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/cli"
	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/server"
)

// TASK-5221: a body write with no version is refused with the same code, hint
// and details on both transports.

func TestTASK5221_RemoteUnguardedContentWriteRefused(t *testing.T) {
	f := newParentFixture(t)
	before, err := f.store.GetItem(f.child.ID)
	if err != nil {
		t.Fatal(err)
	}
	in := func(extra map[string]any) map[string]any {
		m := map[string]any{"workspace": f.workspace.Slug, "ref": f.child.Slug, "content": "agent body"}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}

	// The dispatcher here carries no client name, and still counts as an agent.
	res := f.dispatchResult(t, in(map[string]any{"status": "done"}))
	env, ok := res.StructuredContent.(ErrorEnvelope)
	if !res.IsError || !ok || env.Error.Code != "content_write_unguarded" {
		t.Fatalf("want content_write_unguarded, got %s", textOf(res))
	}
	if env.Error.Hint != ContentWriteUnguardedHint || !strings.Contains(env.Error.Message, "nothing was written") {
		t.Fatalf("message %q, hint %q", env.Error.Message, env.Error.Hint)
	}
	var d map[string]any
	_ = json.Unmarshal(env.Error.Details, &d)
	if d["ref"] != before.Ref || d["content_write"] != true || d["actual_seq"] != float64(before.Seq) {
		t.Fatalf("details = %v", d)
	}
	after, err := f.store.GetItem(f.child.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Seq != before.Seq || after.Content != before.Content || after.Fields != before.Fields {
		t.Fatalf("a refused write changed the item: %+v", after)
	}

	if unguardedFlag(t, f.dispatchResult(t, in(map[string]any{"expected_seq": float64(before.Seq)}))) {
		t.Fatal("a guarded resend was flagged")
	}
}

// A call carrying the ChatGPT marker is refused too (TASK-5281), and its
// projected hint offers only what update_item takes.
func TestTASK5281_ChatGPTSurfaceIsRefused(t *testing.T) {
	f := newParentFixture(t)
	d := &HTTPHandlerDispatcher{
		Handler:      f.srv,
		UserResolver: func(context.Context) *models.User { return f.owner },
	}
	ctx := WithDispatchInput(server.WithChatGPTSurface(context.Background()),
		map[string]any{"workspace": f.workspace.Slug, "ref": f.child.Slug, "content": "from ChatGPT"})
	res, err := d.Dispatch(ctx, []string{"item", "update"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	res = projectChatGPTError(res)
	var env struct {
		Error struct{ Code, Message, Hint string }
	}
	if err := json.Unmarshal([]byte(textOf(res)), &env); err != nil {
		t.Fatal(err)
	}
	if !res.IsError || env.Error.Code != string(ErrContentWriteUnguarded) {
		t.Fatalf("want content_write_unguarded, got %s", textOf(res))
	}
	for field, text := range map[string]string{"message": env.Error.Message, "hint": env.Error.Hint} {
		if !strings.Contains(text, "expected_seq") || strings.Contains(text, "replace") || strings.Contains(text, "--") {
			t.Errorf("%s = %q, want expected_seq and neither replace nor a flag", field, text)
		}
	}
}

// Stdio, through the CLI's own writer and the lines the command adds after it.
func TestTASK5221_StdioUnguardedRefusalClassifies(t *testing.T) {
	apiErr := &cli.APIError{
		Code: "content_write_unguarded", Message: "TASK-2: this body write was refused and nothing was written",
		Details: json.RawMessage(`{"ref":"TASK-2","content_write":true,"actual_seq":7}`),
	}
	var stderr bytes.Buffer
	cli.WriteContentWriteUnguardedError(&stderr, apiErr, apiErr.AsContentWriteUnguarded())
	stderr.WriteString("This session is not registered (pad session register), so pad cannot send the version you read. Pass --expected-seq yourself.\n")
	res := classifyExecError(context.Background(), []string{"item", "update"}, apiErr, stderr.String(), nil)
	env := res.StructuredContent.(ErrorEnvelope)
	if !res.IsError || env.Error.Code != ErrContentWriteUnguarded || env.Error.Message != apiErr.Message || env.Error.Hint != ContentWriteUnguardedHint {
		t.Fatalf("stdio envelope = %+v", env.Error)
	}
	var d map[string]any
	_ = json.Unmarshal(env.Error.Details, &d)
	if len(d) != 3 || d["ref"] != "TASK-2" || d["content_write"] != true || d["actual_seq"] != float64(7) {
		t.Fatalf("stdio details = %v", d)
	}
}

func TestTASK5221_CLIAndMCPAgreeOnTheUnguardedHint(t *testing.T) {
	if cli.ContentWriteUnguardedHint != ContentWriteUnguardedHint {
		t.Errorf("hints differ:\n cli %q\n mcp %q", cli.ContentWriteUnguardedHint, ContentWriteUnguardedHint)
	}
}

// The pending-edits hints offer overwrite_pending_edits and a CLI command,
// neither of which the ChatGPT catalog has. The server's message for that door
// already says what to do, so it stands alone (TASK-5281).
func TestTASK5281_ChatGPTPendingFlushDropsTheHint(t *testing.T) {
	const message = "TASK-2 is being edited in Pad right now. Try again shortly."
	for _, hint := range []string{ContentPendingFlushHint, ContentSetAsideHint} {
		res := projectChatGPTError(NewErrorResult(ErrorPayload{Code: ErrContentPendingFlush, Message: message, Hint: hint}))
		text := textOf(res)
		if !res.IsError || !strings.Contains(text, message) || !strings.Contains(text, string(ErrContentPendingFlush)) {
			t.Fatalf("the refusal lost its code or message: %s", text)
		}
		if strings.Contains(text, `"hint"`) || strings.Contains(text, "overwrite_pending_edits") {
			t.Errorf("the refusal names something update_item does not take: %s", text)
		}
	}
}
