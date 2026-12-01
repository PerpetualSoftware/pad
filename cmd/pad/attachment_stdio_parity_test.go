package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/cli"
	"github.com/PerpetualSoftware/pad/internal/cmdhelp"
	"github.com/PerpetualSoftware/pad/internal/mcp"
	"github.com/PerpetualSoftware/pad/internal/models"
)

// Every refusal the attachment delete and restore routes answer reaches an
// agent with the same error code on both MCP transports, and with the same
// details where the remote one carries them. The stdio side runs the real
// command tree in a subprocess (TestMain's helper mode), so its stderr is what
// cobra and the root error writer print; the remote side runs the HTTP
// dispatcher. Both send the pad_attachment action to the same stub server.

// Response bodies as internal/server writes them:
//   - 404: writeAttachmentNotFound (handlers_attachments.go)
//   - 403 forbidden: requireMinRole / requireEditPermission via writeForbidden
//     (server.go), details.reason
//   - 403 plan_limit_exceeded: writePlanLimitErrorNote with the storage_bytes
//     sentence of planLimitMessage and planLimitDetails (handlers_cloud.go)
//   - 400 derived_attachment, 410 attachment_expired: handlers_storage.go
var attachmentRefusals = map[string]struct {
	status int
	body   string
}{
	"not_found": {http.StatusNotFound,
		`{"error":{"code":"not_found","message":"Attachment not found"}}`},
	"forbidden": {http.StatusForbidden,
		`{"error":{"code":"forbidden","message":"Insufficient permissions","details":{"reason":"role"}}}`},
	"plan_limit": {http.StatusForbidden,
		`{"error":{"code":"plan_limit_exceeded","message":"This file (2 MB) would take this workspace past its 1 GB storage limit on the Free plan (1 GB used). Existing files stay available; deleting files frees space.","details":{"feature":"storage_bytes","limit":1073741824,"current":1073741824,"plan":"free","upgrade_url":"/settings/billing"}}}`},
	"derived_delete": {http.StatusBadRequest,
		`{"error":{"code":"derived_attachment","message":"Cannot delete a thumbnail directly — delete the original."}}`},
	"derived_restore": {http.StatusBadRequest,
		`{"error":{"code":"derived_attachment","message":"Cannot restore a thumbnail directly — restore the original."}}`},
	"expired": {http.StatusGone,
		`{"error":{"code":"attachment_expired","message":"This attachment was deleted too long ago to restore.","details":{"restore_window_seconds":2591100}}}`},
}

// refusingAttachmentServer advertises attachment_restore, answers every HEAD
// 404 (delete --yes sends the DELETE anyway), and answers the write with the
// refusal.
func refusingAttachmentServer(status int, body string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/server/capabilities"):
			_, _ = w.Write([]byte(`{"attachment_restore":true}`))
		case r.Method == http.MethodHead:
			w.WriteHeader(http.StatusNotFound)
		case strings.Contains(r.URL.Path, "/attachments/"):
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

func attachmentToolAction(t *testing.T, action string) mcp.ActionFn {
	t.Helper()
	for _, tool := range mcp.Catalog {
		if tool.Name == "pad_attachment" {
			if fn, ok := tool.Actions[action]; ok {
				return fn
			}
		}
	}
	t.Fatalf("pad_attachment has no %q action", action)
	return nil
}

func TestAttachmentShowNotFound_StdioMatchesRemote(t *testing.T) {
	t.Setenv(padHelperEnv, "1")
	t.Setenv("HOME", t.TempDir()) // no real credentials or config reach the stub
	bin, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	root := newRootCmd()
	doc := cmdhelp.Build(root, root, cmdhelp.Options{Binary: "pad", MaxDepth: -1})
	ref := attachmentRefusals["not_found"]
	srv := httptest.NewServer(refusingAttachmentServer(ref.status, ref.body))
	defer srv.Close()
	fn := attachmentToolAction(t, "show")

	for _, variant := range []string{"", "thumb-sm"} {
		name := variant
		if name == "" {
			name = "original"
		}
		t.Run(name, func(t *testing.T) {
			input := map[string]any{"workspace": "ws", "attachment_id": "att-1"}
			if variant != "" {
				input["variant"] = variant
			}
			stdio := mcp.ActionEnv{Doc: doc, Workspace: mcp.NewWorkspaceState("ws"),
				Dispatcher: &mcp.ExecDispatcher{Binary: bin}, RootFlags: map[string]string{"url": srv.URL}}
			remote := mcp.ActionEnv{Doc: doc, Workspace: mcp.NewWorkspaceState("ws"),
				Dispatcher: &mcp.HTTPHandlerDispatcher{Handler: srv.Config.Handler,
					UserResolver: func(context.Context) *models.User { return &models.User{ID: "u-1"} }}}
			for name, env := range map[string]mcp.ActionEnv{"stdio": stdio, "remote": remote} {
				res, err := fn(context.Background(), input, env)
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				e, ok := res.StructuredContent.(mcp.ErrorEnvelope)
				if !ok {
					t.Fatalf("%s should have been refused; got %T", name, res.StructuredContent)
				}
				if e.Error.Code != mcp.ErrNotFound {
					t.Errorf("%s code = %q (message %q), want %q", name, e.Error.Code, e.Error.Message, mcp.ErrNotFound)
				}
			}
		})
	}
}

func TestAttachmentShowServerError_Stdio(t *testing.T) {
	t.Setenv(padHelperEnv, "1")
	t.Setenv("HOME", t.TempDir())
	bin, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	root := newRootCmd()
	doc := cmdhelp.Build(root, root, cmdhelp.Options{Binary: "pad", MaxDepth: -1})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	env := mcp.ActionEnv{Doc: doc, Workspace: mcp.NewWorkspaceState("ws"),
		Dispatcher: &mcp.ExecDispatcher{Binary: bin}, RootFlags: map[string]string{"url": srv.URL}}
	res, err := attachmentToolAction(t, "show")(context.Background(),
		map[string]any{"workspace": "ws", "attachment_id": "att-1"}, env)
	if err != nil {
		t.Fatal(err)
	}
	e, ok := res.StructuredContent.(mcp.ErrorEnvelope)
	if !ok {
		t.Fatalf("show should have been refused; got %T", res.StructuredContent)
	}
	if e.Error.Code != mcp.ErrServerError {
		t.Errorf("stdio code = %q (message %q), want %q", e.Error.Code, e.Error.Message, mcp.ErrServerError)
	}
}

func TestAttachmentWriteRefusals_StdioMatchesRemote(t *testing.T) {
	t.Setenv(padHelperEnv, "1")
	t.Setenv("HOME", t.TempDir()) // no real credentials or config reach the stub
	bin, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	root := newRootCmd()
	doc := cmdhelp.Build(root, root, cmdhelp.Options{Binary: "pad", MaxDepth: -1})

	rows := []struct {
		action, refusal string
		want            mcp.ErrorCode
		detailKeys      []string
	}{
		{"delete", "not_found", mcp.ErrNotFound, nil},
		{"delete", "forbidden", mcp.ErrPermissionDenied, []string{"reason"}},
		{"delete", "derived_delete", mcp.ErrValidationFailed, nil},
		{"restore", "not_found", mcp.ErrNotFound, nil},
		{"restore", "forbidden", mcp.ErrPermissionDenied, []string{"reason"}},
		{"restore", "plan_limit", mcp.ErrPlanLimitExceeded, []string{"feature", "limit", "current", "plan", "upgrade_url"}},
		{"restore", "derived_restore", mcp.ErrValidationFailed, nil},
		{"restore", "expired", mcp.ErrAttachmentExpired, []string{"restore_window_seconds"}},
	}
	for _, r := range rows {
		t.Run(r.action+"/"+r.refusal, func(t *testing.T) {
			ref := attachmentRefusals[r.refusal]
			srv := httptest.NewServer(refusingAttachmentServer(ref.status, ref.body))
			defer srv.Close()
			input := map[string]any{"workspace": "ws", "attachment_id": "att-1"}
			fn := attachmentToolAction(t, r.action)

			stdio := mcp.ActionEnv{Doc: doc, Workspace: mcp.NewWorkspaceState("ws"),
				Dispatcher: &mcp.ExecDispatcher{Binary: bin}, RootFlags: map[string]string{"url": srv.URL}}
			remote := mcp.ActionEnv{Doc: doc, Workspace: mcp.NewWorkspaceState("ws"),
				Dispatcher: &mcp.HTTPHandlerDispatcher{Handler: srv.Config.Handler,
					UserResolver: func(context.Context) *models.User { return &models.User{ID: "u-1"} }}}

			got := map[string]mcp.ErrorEnvelope{}
			for name, env := range map[string]mcp.ActionEnv{"stdio": stdio, "remote": remote} {
				res, err := fn(context.Background(), input, env)
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				e, ok := res.StructuredContent.(mcp.ErrorEnvelope)
				if !ok {
					t.Fatalf("PRECONDITION: %s should have been refused; got %T", name, res.StructuredContent)
				}
				got[name] = e
			}
			for name, e := range got {
				if e.Error.Code != r.want {
					t.Errorf("%s code = %q (message %q, hint %q), want %q",
						name, e.Error.Code, e.Error.Message, e.Error.Hint, r.want)
				}
			}
			for _, key := range r.detailKeys {
				var s, h map[string]any
				_ = json.Unmarshal(got["stdio"].Error.Details, &s)
				_ = json.Unmarshal(got["remote"].Error.Details, &h)
				if h[key] == nil || s[key] != h[key] {
					t.Errorf("details[%q]: stdio %v, remote %v; want the same, present value", key, s[key], h[key])
				}
			}
		})
	}
}

// The marker is for single-id attachment show, delete or restore: the same
// 404 and plan-limit errors from other commands reach the root writer unmarked.
func TestAttachmentRefusalMarker_OnlyForAttachmentShowDeleteRestore(t *testing.T) {
	notFound := &cli.APIError{Code: "not_found", Message: "Item not found", Status: http.StatusNotFound}
	planLimit := &cli.APIError{Code: "plan_limit_exceeded", Message: "limit", Status: http.StatusForbidden,
		Details: json.RawMessage(`{"feature":"storage_bytes","limit":1,"current":1,"plan":"free"}`)}
	for _, apiErr := range []*cli.APIError{notFound, planLimit} {
		var bare, wrapped strings.Builder
		writeRootStructuredError(&bare, apiErr)
		if strings.Contains(bare.String(), cli.StructuredErrorMarker) {
			t.Errorf("%s from another command was marked: %q", apiErr.Code, bare.String())
		}
		writeRootStructuredError(&wrapped, attachmentBatchError(1, 1, apiErr, "restore"))
		if !strings.Contains(wrapped.String(), cli.StructuredErrorMarker+`{"error":{"code":"`+apiErr.Code+`"`) {
			t.Errorf("%s from an attachment write was not marked: %q", apiErr.Code, wrapped.String())
		}
	}
}
