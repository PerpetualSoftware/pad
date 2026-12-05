package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/server"
	"github.com/PerpetualSoftware/pad/internal/store/storetest"
)

// pad_attachment delete and restore (TASK-4937).

func attachmentAction(t *testing.T, action string) ActionFn {
	t.Helper()
	fn, ok := padAttachmentTool.Actions[action]
	if !ok {
		t.Fatalf("pad_attachment has no %q action", action)
	}
	return fn
}

// The stdio delete runs `pad attachment delete`, which asks before it
// deletes; a subprocess cannot answer, so the action always passes --yes.
func TestAttachmentDelete_StdioNeverPrompts(t *testing.T) {
	disp := &fakeDispatcher{}
	env := ActionEnv{Doc: liveCmdhelpDoc(t), Workspace: NewWorkspaceState("docapp"), Dispatcher: disp}
	in := map[string]any{"attachment_id": "att-1"}
	if _, err := attachmentAction(t, "delete")(context.Background(), in, env); err != nil {
		t.Fatal(err)
	}
	if strings.Join(disp.gotPath, " ") != "attachment delete" {
		t.Fatalf("path = %v, want attachment delete", disp.gotPath)
	}
	if !contains(disp.gotArgs, "--yes") || !contains(disp.gotArgs, "att-1") {
		t.Fatalf("args = %q, want --yes and the id", disp.gotArgs)
	}
	if _, set := in["yes"]; set {
		t.Error("the action mutated the caller's input map")
	}
}

func TestAttachmentRestore_StdioDispatch(t *testing.T) {
	disp := &fakeDispatcher{}
	env := ActionEnv{Doc: liveCmdhelpDoc(t), Workspace: NewWorkspaceState("docapp"), Dispatcher: disp}
	if _, err := attachmentAction(t, "restore")(context.Background(), map[string]any{"attachment_id": "att-1"}, env); err != nil {
		t.Fatal(err)
	}
	if strings.Join(disp.gotPath, " ") != "attachment restore" || !contains(disp.gotArgs, "att-1") {
		t.Fatalf("path %v args %q, want attachment restore att-1", disp.gotPath, disp.gotArgs)
	}
}

func TestAttachmentDeleteRestore_Annotations(t *testing.T) {
	if isReadOnlyAction("pad_attachment", "delete") || isReadOnlyAction("pad_attachment", "restore") {
		t.Fatal("delete and restore are writes")
	}
	if !isAdditiveWriteAction("pad_attachment", "restore") {
		t.Error("restore is an additive write")
	}
	if isAdditiveWriteAction("pad_attachment", "delete") {
		t.Error("delete is not additive")
	}
	ann := annotationForDef(padAttachmentTool)
	if ann.DestructiveHint == nil || !*ann.DestructiveHint || ann.ReadOnlyHint == nil || *ann.ReadOnlyHint {
		t.Fatalf("pad_attachment annotation = %+v, want destructive and not read-only", ann)
	}
	for _, action := range []string{"delete", "restore"} {
		if !CallNeedsWriteScope("pad_attachment", action) {
			t.Errorf("pad_attachment.%s does not need write scope", action)
		}
	}
}

// A read-scoped token cannot reach either write over /mcp.
func TestAttachmentDeleteRestore_ReadScopeRefused(t *testing.T) {
	for _, action := range []string{"delete", "restore"} {
		rec := &recordingHandler{t: t, wantStatus: http.StatusOK, respBody: `{}`}
		d := &HTTPHandlerDispatcher{Handler: rec, UserResolver: fixedUserResolver(&models.User{ID: "u1"})}
		ctx := server.WithTokenScopes(context.Background(), `["read"]`)
		ctx = WithDispatchInput(ctx, map[string]any{"workspace": "docapp", "attachment_id": "att-1"})
		res, err := d.Dispatch(ctx, []string{"attachment", action}, nil)
		if err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		if !res.IsError || envelopeFrom(res).Error.Code != ErrPermissionDenied {
			t.Errorf("%s with a read token: %s, want permission_denied", action, textOf(res))
		}
		if rec.requestCount != 0 {
			t.Errorf("%s with a read token reached the handler", action)
		}
	}
}

// Remote dispatch issues the routes the CLI does.
func TestAttachmentDeleteRestore_RemoteRoutes(t *testing.T) {
	for _, tc := range []struct {
		action, method, path, body string
		status                     int
	}{
		{"delete", http.MethodDelete, "/api/v1/workspaces/docapp/attachments/att-1", "", http.StatusNoContent},
		{"restore", http.MethodPost, "/api/v1/workspaces/docapp/attachments/att-1/restore",
			`{"id":"att-1","filename":"a.png","size_bytes":12}`, http.StatusOK},
	} {
		rec := &recordingHandler{t: t, wantStatus: tc.status, respBody: tc.body}
		d := &HTTPHandlerDispatcher{Handler: rec, UserResolver: fixedUserResolver(&models.User{ID: "u1"})}
		ctx := WithDispatchInput(context.Background(), map[string]any{"workspace": "docapp", "attachment_id": "att-1"})
		res, err := d.Dispatch(ctx, []string{"attachment", tc.action}, nil)
		if err != nil {
			t.Fatalf("%s: %v", tc.action, err)
		}
		if res.IsError {
			t.Fatalf("%s: %s", tc.action, textOf(res))
		}
		if rec.gotMethod != tc.method || rec.gotPath != tc.path {
			t.Errorf("%s: %s %s, want %s %s", tc.action, rec.gotMethod, rec.gotPath, tc.method, tc.path)
		}
		if !strings.Contains(textOf(res), `"id":"att-1"`) {
			t.Errorf("%s: result %s does not name the attachment", tc.action, textOf(res))
		}
	}
}

// A 404 from either write names the attachment, as show's does.
func TestAttachmentDeleteRestore_RemoteNotFoundNamesTheAttachment(t *testing.T) {
	for _, action := range []string{"delete", "restore"} {
		rec := &recordingHandler{t: t, wantStatus: http.StatusNotFound, respBody: `{"error":{"code":"not_found","message":"Attachment not found"}}`}
		d := &HTTPHandlerDispatcher{Handler: rec, UserResolver: fixedUserResolver(&models.User{ID: "u1"})}
		ctx := WithDispatchInput(context.Background(), map[string]any{"workspace": "docapp", "attachment_id": "att-404"})
		res, err := d.Dispatch(ctx, []string{"attachment", action}, nil)
		if err != nil {
			t.Fatal(err)
		}
		env := envelopeFrom(res)
		if env.Error.Code != ErrNotFound || !strings.Contains(env.Error.Hint, "att-404") {
			t.Errorf("%s 404 = %+v, want not_found naming att-404", action, env.Error)
		}
	}
}

// attachment_expired reaches the agent with the same code and details on
// both transports: HTTP classifies the 410 body, stdio lifts the CLI's
// structured marker.
func TestAttachmentExpired_CodeParity(t *testing.T) {
	body := `{"error":{"code":"attachment_expired","message":"This attachment is past its restore window.","details":{"restore_window_seconds":2591100}}}`

	httpRes := classifyHTTPStatusKind(context.Background(), "attachment restore", "/api/v1/workspaces/ws/attachments/a/restore",
		http.StatusGone, []byte(body), nil, ResourceAttachment, "a")
	stdioRes := extractStructuredCLIError("Error: past\n" + structuredErrorMarker + body + "\n")
	if stdioRes == nil {
		t.Fatal("stdio did not lift the attachment_expired marker")
	}
	h, s := envelopeFrom(httpRes).Error, envelopeFrom(stdioRes).Error
	if h.Code != ErrAttachmentExpired || s.Code != ErrAttachmentExpired {
		t.Fatalf("codes: http=%q stdio=%q, want attachment_expired on both", h.Code, s.Code)
	}
	for name, d := range map[string]json.RawMessage{"http": h.Details, "stdio": s.Details} {
		var details map[string]any
		if err := json.Unmarshal(d, &details); err != nil || details["restore_window_seconds"] != float64(2591100) {
			t.Errorf("%s details = %s, want restore_window_seconds", name, d)
		}
	}
}

// End to end against the server: delete then restore over /mcp, then a
// restore past the window answers attachment_expired.
func TestAttachmentDeleteRestore_RemoteAgainstTheServer(t *testing.T) {
	s := storetest.NewSQLite(t)
	srv := server.New(s)
	t.Cleanup(srv.Stop)
	owner, err := s.CreateUser(models.UserCreate{Email: "att-owner@example.com", Name: "Owner", Password: "correct-horse-battery-staple"})
	if err != nil {
		t.Fatal(err)
	}
	ws, err := s.CreateWorkspace(models.WorkspaceCreate{Name: "Att WS", Slug: "att-ws", OwnerID: owner.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddWorkspaceMember(ws.ID, owner.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	att := &models.Attachment{WorkspaceID: ws.ID, UploadedBy: owner.ID, StorageKey: "fs:mcp-att", ContentHash: "mcp-att",
		MimeType: "text/plain", SizeBytes: 5, Filename: "note.txt"}
	if err := s.CreateAttachment(att); err != nil {
		t.Fatal(err)
	}

	call := func(action string) *CallToolResult {
		t.Helper()
		disp := &HTTPHandlerDispatcher{Handler: http.HandlerFunc(srv.ServeHTTP), UserResolver: func(context.Context) *models.User { return owner }}
		env := ActionEnv{Doc: liveCmdhelpDoc(t), Workspace: NewWorkspaceState(ws.Slug), Dispatcher: disp}
		res, err := attachmentAction(t, action)(context.Background(), map[string]any{"workspace": ws.Slug, "attachment_id": att.ID}, env)
		if err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		return res
	}
	deletedAt := func() *time.Time {
		a, err := s.GetAttachment(att.ID)
		if err != nil || a == nil {
			t.Fatalf("GetAttachment: %v %v", a, err)
		}
		return a.DeletedAt
	}

	if res := call("delete"); res.IsError {
		t.Fatalf("delete: %s", textOf(res))
	}
	if deletedAt() == nil {
		t.Fatal("delete over /mcp left the row live")
	}
	if res := call("restore"); res.IsError || !strings.Contains(textOf(res), att.ID) {
		t.Fatalf("restore: %s", textOf(res))
	}
	if deletedAt() != nil {
		t.Fatal("restore over /mcp left the row tombstoned")
	}

	if res := call("delete"); res.IsError {
		t.Fatalf("second delete: %s", textOf(res))
	}
	old := time.Now().Add(-31 * 24 * time.Hour).UTC().Format(time.RFC3339)
	if _, err := s.DB().Exec(`UPDATE attachments SET deleted_at = ? WHERE id = ?`, old, att.ID); err != nil {
		t.Fatal(err)
	}
	res := call("restore")
	if env := envelopeFrom(res); env.Error.Code != ErrAttachmentExpired {
		t.Fatalf("expired restore = %s, want attachment_expired", textOf(res))
	}
}

func TestAttachmentListDeleted_StdioDispatch(t *testing.T) {
	disp := &fakeDispatcher{}
	env := ActionEnv{Doc: liveCmdhelpDoc(t), Workspace: NewWorkspaceState("docapp"), Dispatcher: disp}
	if _, err := attachmentAction(t, "list")(context.Background(), map[string]any{"deleted": true}, env); err != nil {
		t.Fatal(err)
	}
	if strings.Join(disp.gotPath, " ") != "attachment list" || !contains(disp.gotArgs, "--deleted") {
		t.Fatalf("path %v args %q, want attachment list --deleted", disp.gotPath, disp.gotArgs)
	}
}
