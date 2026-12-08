package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	mcpsrv "github.com/mark3labs/mcp-go/server"

	"github.com/PerpetualSoftware/pad/internal/models"
	padserver "github.com/PerpetualSoftware/pad/internal/server"
)

// BUG-3879: internal/server classifies a tool failure by code string, since
// it cannot import this package. These are the codes it must read as a
// refusal; a renamed constant would otherwise turn refusals into errors.
func TestToolOutcome_RefusalCodesAreDenied(t *testing.T) {
	for _, code := range []ErrorCode{ErrPermissionDenied, ErrAuthRequired, ErrRateLimited} {
		ctx, sink := padserver.WithMCPToolOutcomeSink(context.Background())
		padserver.RecordMCPToolOutcome(ctx, string(code), "")
		if status, kind, _ := sink.Outcome(); status != models.MCPAuditResultDenied || kind != string(code) {
			t.Errorf("%s audited as (%q, %q), want denied", code, status, kind)
		}
	}
}

func TestToolErrorCode(t *testing.T) {
	withReason := NewErrorResult(ErrorPayload{Code: ErrPermissionDenied, Message: "no", Details: json.RawMessage(`{"reason":"token_scope"}`)})
	listDetails := NewErrorResult(ErrorPayload{Code: ErrOpenChildren, Message: "open", Details: json.RawMessage(`[{"ref":"TASK-1"}]`)})
	textOnly := NewErrorResult(ErrorPayload{Code: ErrConflict, Message: "c"})
	textOnly.StructuredContent = nil
	cases := []struct {
		name              string
		res               *mcp.CallToolResult
		wantCode, wantWhy string
	}{
		{"structured, with reason", withReason, "permission_denied", "token_scope"},
		{"details that is not an object keeps the code", listDetails, "open_children", ""},
		{"text rendering only", textOnly, "conflict", ""},
		{"plain text error", errorResultf("boom"), "", ""},
	}
	for _, tc := range cases {
		code, why := toolErrorCode(tc.res)
		if code != tc.wantCode || why != tc.wantWhy {
			t.Errorf("%s: (%q, %q), want (%q, %q)", tc.name, code, why, tc.wantCode, tc.wantWhy)
		}
	}
}

// The middleware must be on every server NewServer builds, and outside
// WithRecovery, so a handler that panics or returns a Go error is still
// audited as a failure. Driven through the server's own message handling,
// as both transports do.
func TestToolOutcome_NewServerRecordsEveryEnding(t *testing.T) {
	srv := NewServer(Options{Version: "test"})
	srv.MCP().AddTool(mcp.NewTool("refuse"), func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return NewErrorResult(ErrorPayload{Code: ErrPermissionDenied, Message: "no"}), nil
	})
	srv.MCP().AddTool(mcp.NewTool("succeed"), func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return textResult("fine"), nil
	})
	srv.MCP().AddTool(mcp.NewTool("go_error"), func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return nil, errors.New("handler failed")
	})
	srv.MCP().AddTool(mcp.NewTool("panics"), func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		panic("handler panicked")
	})
	cases := []struct {
		tool       string
		wantFailed bool
		wantStatus models.MCPAuditResultStatus
		wantKind   string
	}{
		{"refuse", true, models.MCPAuditResultDenied, "permission_denied"},
		{"succeed", false, "", ""},
		{"go_error", true, models.MCPAuditResultError, "server_error"},
		{"panics", true, models.MCPAuditResultError, "server_error"},
		// Refused by mcp-go before any middleware runs.
		{"no_such_tool", true, models.MCPAuditResultError, "tool_not_found"},
	}
	for _, tc := range cases {
		ctx, sink := padserver.WithMCPToolOutcomeSink(context.Background())
		srv.MCP().HandleMessage(ctx, json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+tc.tool+`","arguments":{}}}`))
		status, kind, failed := sink.Outcome()
		if failed != tc.wantFailed || status != tc.wantStatus || kind != tc.wantKind {
			t.Errorf("%s: (%q, %q, failed=%v), want (%q, %q, failed=%v)", tc.tool, status, kind, failed, tc.wantStatus, tc.wantKind, tc.wantFailed)
		}
	}
}

// BUG-3879: the OnError hook is not scoped to tools/call,
// so a failed tools/list writes error, not ok. A cursor that is not one
// mcp-go issued fails the listing with INVALID_PARAMS.
func TestToolOutcome_AFailedToolsListIsAnError(t *testing.T) {
	srv := NewServer(Options{Version: "test"})
	srv.MCP().AddTool(mcp.NewTool("succeed"), func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return textResult("fine"), nil
	})
	ctx, sink := padserver.WithMCPToolOutcomeSink(context.Background())
	resp := srv.MCP().HandleMessage(ctx, json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"cursor":"not-a-cursor-mcp-go-issued"}}`))
	raw, _ := json.Marshal(resp)
	if !json.Valid(raw) || !bytes.Contains(raw, []byte(`"error"`)) {
		t.Fatalf("precondition: tools/list did not fail: %s", raw)
	}
	if status, kind, failed := sink.Outcome(); !failed || status != models.MCPAuditResultError || kind != "jsonrpc_error" {
		t.Fatalf("failed tools/list audited as (%q, %q, failed=%v), want (error, jsonrpc_error)", status, kind, failed)
	}
	// And a tools/list that succeeds stays ok.
	ctx, sink = padserver.WithMCPToolOutcomeSink(context.Background())
	srv.MCP().HandleMessage(ctx, json.RawMessage(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`))
	if _, _, failed := sink.Outcome(); failed {
		t.Fatal("a successful tools/list recorded a failure")
	}
}

// BUG-3894: recordJSONRPCError classifies wrapped resource upstream refusals
// (401, 403, 429) and buildAuthedRequest token-scope refusals the same way a
// tool call would, while keeping other statuses and sentinels unchanged.
func TestRecordJSONRPCError_ClassifiesResourceRefusals(t *testing.T) {
	d := &HTTPHandlerDispatcher{Handler: http.NewServeMux()}
	_, scopeBuildErr := d.buildAuthedRequest(
		padserver.WithTokenScopes(context.Background(), "null"),
		http.MethodGet,
		"/api/v1/workspaces/ws/dashboard",
		nil,
		&models.User{ID: "u"},
	)
	if scopeBuildErr == nil {
		t.Fatal("precondition: buildAuthedRequest with null scopes did not fail")
	}
	if want := "permission_denied: token scope does not permit GET on this resource"; scopeBuildErr.Error() != want {
		t.Fatalf("scope build error text = %q, want %q", scopeBuildErr.Error(), want)
	}

	cases := []struct {
		name       string
		err        error
		wantStatus models.MCPAuditResultStatus
		wantKind   string
	}{
		{
			name:       "wrapped 401 unauthorized",
			err:        fmt.Errorf("read pad://workspace/ws/items/TASK-1: %w", resourceHTTPError("/api/v1/workspaces/ws/items/TASK-1", http.StatusUnauthorized, []byte(`{"error":{"code":"unauthorized","message":"Invalid token"}}`))),
			wantStatus: models.MCPAuditResultDenied,
			wantKind:   "auth_required",
		},
		{
			name:       "wrapped 403 permission_denied with reason role",
			err:        fmt.Errorf("read pad://workspace/ws/items/TASK-1: %w", resourceHTTPError("/api/v1/workspaces/ws/items/TASK-1", http.StatusForbidden, []byte(`{"error":{"code":"permission_denied","message":"Insufficient role","details":{"reason":"role"}}}`))),
			wantStatus: models.MCPAuditResultDenied,
			wantKind:   "permission_denied:role",
		},
		{
			name:       "wrapped 403 forbidden with reason no_access",
			err:        fmt.Errorf("read pad://workspace/ws/dashboard: %w", resourceHTTPError("/api/v1/workspaces/ws/dashboard", http.StatusForbidden, []byte(`{"error":{"code":"forbidden","message":"You are not a member of this workspace","details":{"reason":"no_access"}}}`))),
			wantStatus: models.MCPAuditResultDenied,
			wantKind:   "permission_denied:no_access",
		},
		{
			name:       "wrapped 403 email_not_verified",
			err:        fmt.Errorf("read pad://workspace/ws/dashboard: %w", resourceHTTPError("/api/v1/workspaces/ws/dashboard", http.StatusForbidden, []byte(`{"error":{"code":"email_not_verified","message":"Verify your email address"}}`))),
			wantStatus: models.MCPAuditResultDenied,
			wantKind:   "email_not_verified",
		},
		{
			name:       "wrapped 403 plan_limit_exceeded stays error by policy",
			err:        fmt.Errorf("read pad://workspace/ws/dashboard: %w", resourceHTTPError("/api/v1/workspaces/ws/dashboard", http.StatusForbidden, []byte(`{"error":{"code":"plan_limit_exceeded","message":"Limit reached","details":{"feature":"items_per_workspace","limit":50}}}`))),
			wantStatus: models.MCPAuditResultError,
			wantKind:   "plan_limit_exceeded",
		},
		{
			name:       "wrapped 429 rate_limited",
			err:        fmt.Errorf("read pad://workspace/ws/items: %w", resourceHTTPError("/api/v1/workspaces/ws/items", http.StatusTooManyRequests, []byte(`{"error":{"code":"rate_limited","message":"Rate limit exceeded"}}`))),
			wantStatus: models.MCPAuditResultDenied,
			wantKind:   "rate_limited",
		},
		{
			name:       "wrapped 500 stays jsonrpc_error",
			err:        fmt.Errorf("read pad://workspace/ws/dashboard: %w", resourceHTTPError("/api/v1/workspaces/ws/dashboard", http.StatusInternalServerError, []byte(`{"error":{"code":"internal_error","message":"boom"}}`))),
			wantStatus: models.MCPAuditResultError,
			wantKind:   "jsonrpc_error",
		},
		{
			name:       "wrapped 404 stays jsonrpc_error",
			err:        fmt.Errorf("read pad://workspace/ws/items/TASK-999: %w", resourceHTTPError("/api/v1/workspaces/ws/items/TASK-999", http.StatusNotFound, []byte(`{"error":{"code":"not_found","message":"Item not found"}}`))),
			wantStatus: models.MCPAuditResultError,
			wantKind:   "jsonrpc_error",
		},
		{
			name:       "wrapped buildAuthedRequest token-scope refusal",
			err:        fmt.Errorf("read pad://workspace/ws/dashboard: %w", scopeBuildErr),
			wantStatus: models.MCPAuditResultDenied,
			wantKind:   "permission_denied:token_scope",
		},
		{
			name:       "ErrToolNotFound unchanged",
			err:        mcpsrv.ErrToolNotFound,
			wantStatus: models.MCPAuditResultError,
			wantKind:   "tool_not_found",
		},
		{
			name:       "ErrResourceNotFound unchanged",
			err:        mcpsrv.ErrResourceNotFound,
			wantStatus: models.MCPAuditResultError,
			wantKind:   "resource_not_found",
		},
		{
			name:       "ErrPromptNotFound unchanged",
			err:        mcpsrv.ErrPromptNotFound,
			wantStatus: models.MCPAuditResultError,
			wantKind:   "prompt_not_found",
		},
		{
			name:       "plain error unchanged",
			err:        errors.New("unexpected failure"),
			wantStatus: models.MCPAuditResultError,
			wantKind:   "jsonrpc_error",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, sink := padserver.WithMCPToolOutcomeSink(context.Background())
			recordJSONRPCError(ctx, 1, mcp.MethodResourcesRead, nil, tc.err)
			status, kind, failed := sink.Outcome()
			if !failed || status != tc.wantStatus || kind != tc.wantKind {
				t.Errorf("got (%q, %q, failed=%v), want (%q, %q, failed=true)",
					status, kind, failed, tc.wantStatus, tc.wantKind)
			}
		})
	}
}

// BUG-3894: resourceHTTPError keeps its exact Error() text formatting
// (GET <path>: HTTP <status>: <msg>, 500-char truncation with ellipsis, and
// StatusText fallback on empty body).
func TestResourceHTTPError_FormattingUnchanged(t *testing.T) {
	longBody := strings.Repeat("a", 550)
	cases := []struct {
		name   string
		path   string
		status int
		body   []byte
		want   string
	}{
		{
			name:   "short body trimmed",
			path:   "/api/v1/workspaces/ws/dashboard",
			status: http.StatusForbidden,
			body:   []byte("  forbidden body \n"),
			want:   "GET /api/v1/workspaces/ws/dashboard: HTTP 403: forbidden body",
		},
		{
			name:   "empty body falls back to StatusText",
			path:   "/api/v1/workspaces/ws/items/TASK-1",
			status: http.StatusTooManyRequests,
			body:   []byte("   "),
			want:   "GET /api/v1/workspaces/ws/items/TASK-1: HTTP 429: Too Many Requests",
		},
		{
			name:   "long body truncated at 500 bytes with ellipsis",
			path:   "/api/v1/workspaces/ws/items",
			status: http.StatusInternalServerError,
			body:   []byte(longBody),
			want:   "GET /api/v1/workspaces/ws/items: HTTP 500: " + longBody[:500] + "…",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resourceHTTPError(tc.path, tc.status, tc.body).Error(); got != tc.want {
				t.Errorf("Error() = %q, want %q", got, tc.want)
			}
		})
	}
}

// BUG-3894: every resource handler in resources.go preserves the typed fetcher
// error through %w wrapping so mcp-go's OnError hook records denied on all
// resource routes (including attachment HEAD metadata and GET bytes, and
// token-scope refusals from buildAuthedRequest).
func TestRecordJSONRPCError_AllResourceHandlersPropagateRefusals(t *testing.T) {
	uris := []string{
		"pad://workspace/ws/items/TASK-1",
		"pad://workspace/ws/items",
		"pad://workspace/ws/dashboard",
		"pad://workspace/ws/collections",
		"pad://workspace/ws/bootstrap",
		WorkspacesURI,
		"pad://workspace/ws/attachments/att-1",
	}

	t.Run("inner 403 no_access", func(t *testing.T) {
		mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":"forbidden","message":"No access","details":{"reason":"no_access"}}}`))
		})
		srv := NewServer(Options{Version: "test"})
		RegisterResources(srv.MCP(), newHTTPResourceFetcher(mux), nil)
		for _, uri := range uris {
			ctx, sink := padserver.WithMCPToolOutcomeSink(context.Background())
			srv.MCP().HandleMessage(ctx, json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"`+uri+`"}}`))
			status, kind, failed := sink.Outcome()
			if !failed || status != models.MCPAuditResultDenied || kind != "permission_denied:no_access" {
				t.Errorf("%s: got (%q, %q, failed=%v), want (denied, permission_denied:no_access)", uri, status, kind, failed)
			}
		}
	})

	t.Run("attachment bytes 403 after HEAD 200", func(t *testing.T) {
		mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodHead {
				w.Header().Set("Content-Type", "image/png")
				w.Header().Set("Content-Length", "128")
				w.WriteHeader(http.StatusOK)
				return
			}
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":"permission_denied","message":"Denied","details":{"reason":"no_access"}}}`))
		})
		srv := NewServer(Options{Version: "test"})
		RegisterResources(srv.MCP(), newHTTPResourceFetcher(mux), nil)
		ctx, sink := padserver.WithMCPToolOutcomeSink(context.Background())
		srv.MCP().HandleMessage(ctx, json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"pad://workspace/ws/attachments/att-1"}}`))
		status, kind, failed := sink.Outcome()
		if !failed || status != models.MCPAuditResultDenied || kind != "permission_denied:no_access" {
			t.Errorf("attachment GET 403: got (%q, %q, failed=%v), want (denied, permission_denied:no_access)", status, kind, failed)
		}
	})

	t.Run("token scope refusal in buildAuthedRequest", func(t *testing.T) {
		mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Errorf("unexpected inner HTTP call %s %s when token scope should refuse", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusOK)
		})
		srv := NewServer(Options{Version: "test"})
		RegisterResources(srv.MCP(), newHTTPResourceFetcher(mux), nil)
		for _, uri := range uris {
			ctx := padserver.WithTokenScopes(context.Background(), "null")
			ctx, sink := padserver.WithMCPToolOutcomeSink(ctx)
			srv.MCP().HandleMessage(ctx, json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"`+uri+`"}}`))
			status, kind, failed := sink.Outcome()
			if !failed || status != models.MCPAuditResultDenied || kind != "permission_denied:token_scope" {
				t.Errorf("%s: got (%q, %q, failed=%v), want (denied, permission_denied:token_scope)", uri, status, kind, failed)
			}
		}
	})
}
