package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/mcp"
)

// padHelperEnv makes this test binary behave as the `pad` CLI, so the stdio
// transport can shell out to the REAL command tree and read its REAL stderr.
const padHelperEnv = "PAD_TEST_BINARY_AS_CLI"

func TestMain(m *testing.M) {
	// Fix the machine zone once before any goroutine can call time.Now.
	// 12 hours behind UTC is 26 hours from Kiritimati (UTC+14), so a command
	// that used the machine day could never agree with that user's day.
	// Nothing may assign time.Local later.
	time.Local = time.FixedZone("Machine", -12*3600)
	if os.Getenv(padHelperEnv) == "1" {
		// Same shape as main(): the root command's own error printing and
		// exit status, with the argv the dispatcher passed.
		os.Exit(runRoot(os.Args[1:], os.Stdout, os.Stderr))
	}
	// A developer's own PAD_PROFILE must not choose the login tests read. Not
	// done for a helper process above: a test sets it there on purpose.
	_ = os.Unsetenv("PAD_PROFILE")
	os.Exit(m.Run())
}

// BUG-3142, the classifier half, end to end: ExecDispatcher runs the real
// command tree, which refuses the argv before any command body runs (so no
// server is contacted), and the envelope must say validation_failed — not the
// retryable server_error it said before.
//
// The flag-parse row is the one that carried a second defect: the root's flag
// error hook prints cobra's usage block BEFORE the "Error:" line, and the usage
// strip truncated at "Usage:", deleting the message. Only real stderr can show
// that ordering, which is why this runs the binary instead of a string.
func TestStdioArgvRefusalsClassifyAsValidationFailed(t *testing.T) {
	t.Setenv(padHelperEnv, "1")
	bin, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	d := &mcp.ExecDispatcher{Binary: bin}

	rows := []struct {
		name    string
		cmdPath []string
		argv    []string
	}{
		// The pre-fix vector for `item search "-ship it"`: a flag-parse refusal.
		{"flag parse", []string{"item", "search"}, []string{"-ship it", "--format", "json"}},
		// An arg-count refusal, which prints no usage block at all.
		{"arg count", []string{"item", "show"}, []string{"--format", "json", "--", "TASK-1", "TASK-2"}},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			res, err := d.Dispatch(context.Background(), r.cmdPath, r.argv)
			if err != nil {
				t.Fatalf("Dispatch: %v", err)
			}
			env, ok := res.StructuredContent.(mcp.ErrorEnvelope)
			if !ok {
				t.Fatalf("PRECONDITION: the argv should have been refused; got %T", res.StructuredContent)
			}
			if env.Error.Code != mcp.ErrValidationFailed {
				t.Fatalf("code = %q (message %q, hint %q), want %q",
					env.Error.Code, env.Error.Message, env.Error.Hint, mcp.ErrValidationFailed)
			}
			if env.Error.Hint == "" {
				t.Fatalf("the envelope carries no hint, so the refusal's own text was lost")
			}
		})
	}
}

// BUG-3147, end to end: a 429 on any command reaches a stdio caller as
// rate_limited, with the server's Retry-After, instead of server_error. The
// fake server answers with the bytes internal/server's writeRateLimitResponse
// writes (middleware_ratelimit.go: the Retry-After header, then writeError's
// {"error":{"code","message"}} body), since that function is unexported.
func TestStdioRateLimitClassifiesAsRateLimited(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "7")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"code":"rate_limited","message":"Too many requests. Please try again later."}}`))
	}))
	defer srv.Close()

	t.Setenv(padHelperEnv, "1")
	t.Setenv("HOME", t.TempDir()) // no real credentials or config reach the fake
	bin, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	d := &mcp.ExecDispatcher{Binary: bin}
	res, err := d.Dispatch(context.Background(), []string{"item", "show"},
		[]string{"--url", srv.URL, "--workspace", "ws", "--format", "json", "--", "TASK-1"})
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	env, ok := res.StructuredContent.(mcp.ErrorEnvelope)
	if !ok {
		t.Fatalf("PRECONDITION: the call should have failed; got %T", res.StructuredContent)
	}
	if env.Error.Code != mcp.ErrRateLimited {
		t.Fatalf("code = %q (message %q, hint %q), want %q",
			env.Error.Code, env.Error.Message, env.Error.Hint, mcp.ErrRateLimited)
	}
	var details struct {
		RetryAfterSeconds int `json:"retry_after_seconds"`
	}
	if err := json.Unmarshal(env.Error.Details, &details); err != nil || details.RetryAfterSeconds != 7 {
		t.Fatalf("details = %s, want retry_after_seconds 7 (err %v)", env.Error.Details, err)
	}
}

// BUG-2829, end to end on stdio: a 413 on a write reaches the caller as
// too_large with the server's own code in details.reason, instead of
// server_error. The fake answers with the bytes writeItemRenameCascadeTooLarge
// writes (writeError's {"error":{"code","message"}} body at 413). The command
// is `item update` with a title, the door that cascade refusal comes through.
func TestStdioPayloadTooLargeClassifiesAsTooLarge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		_, _ = w.Write([]byte(`{"error":{"code":"rename_cascade_too_large","message":"Renaming this item would rewrite links in too many items."}}`))
	}))
	defer srv.Close()

	t.Setenv(padHelperEnv, "1")
	t.Setenv("HOME", t.TempDir())
	bin, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	d := &mcp.ExecDispatcher{Binary: bin}
	res, err := d.Dispatch(context.Background(), []string{"item", "update"},
		[]string{"--url", srv.URL, "--workspace", "ws", "--format", "json", "--title", "Renamed", "--", "TASK-1"})
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	env, ok := res.StructuredContent.(mcp.ErrorEnvelope)
	if !ok {
		t.Fatalf("PRECONDITION: the call should have failed; got %T", res.StructuredContent)
	}
	if env.Error.Code != mcp.ErrTooLarge {
		t.Fatalf("code = %q (message %q, hint %q), want %q",
			env.Error.Code, env.Error.Message, env.Error.Hint, mcp.ErrTooLarge)
	}
	var details struct {
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(env.Error.Details, &details); err != nil || details.Reason != "rename_cascade_too_large" {
		t.Fatalf("details = %s, want reason rename_cascade_too_large (err %v)", env.Error.Details, err)
	}
}

// BUG-3252, end to end on stdio: delete-comment on a comment with replies,
// against a server that predates comment tombstones, reaches the caller as
// comment_has_replies with the reply count and the hint, instead of
// server_error. The fake answers with the bytes
// handleDeleteComment writes for the refusal, and advertises the capability
// comment-delete checks before sending.
func TestStdioCommentHasRepliesClassifies(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v1/server/capabilities" {
			_, _ = w.Write([]byte(`{"item_scoped_comment_writes":true}`))
			return
		}
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":{"code":"comment_has_replies","message":"this comment has 1 reply; delete the reply first","details":{"comment_id":"c-1","reply_count":1}}}`))
	}))
	defer srv.Close()

	t.Setenv(padHelperEnv, "1")
	t.Setenv("HOME", t.TempDir())
	bin, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	d := &mcp.ExecDispatcher{Binary: bin}
	res, err := d.Dispatch(context.Background(), []string{"item", "comment-delete"},
		[]string{"--url", srv.URL, "--workspace", "ws", "--format", "json", "--", "TASK-1", "c-1"})
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	env, ok := res.StructuredContent.(mcp.ErrorEnvelope)
	if !ok {
		t.Fatalf("PRECONDITION: the call should have failed; got %T", res.StructuredContent)
	}
	if env.Error.Code != mcp.ErrCommentHasReplies {
		t.Fatalf("code = %q (message %q, hint %q), want %q",
			env.Error.Code, env.Error.Message, env.Error.Hint, mcp.ErrCommentHasReplies)
	}
	if env.Error.Hint != mcp.CommentHasRepliesHint {
		t.Fatalf("hint = %q, want the shared CommentHasRepliesHint", env.Error.Hint)
	}
	var details struct {
		ReplyCount int `json:"reply_count"`
	}
	if err := json.Unmarshal(env.Error.Details, &details); err != nil || details.ReplyCount != 1 {
		t.Fatalf("details = %s, want reply_count 1 (err %v)", env.Error.Details, err)
	}
}

// BUG-3252 tombstone, end to end on stdio: edit-comment addressed to a
// tombstone reaches the caller as comment_deleted with the shared hint,
// instead of server_error. The fake answers with the bytes writeCommentDeleted
// writes.
func TestStdioCommentDeletedClassifies(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v1/server/capabilities" {
			_, _ = w.Write([]byte(`{"item_scoped_comment_writes":true}`))
			return
		}
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":{"code":"comment_deleted","message":"this comment was deleted; it cannot be edited, replied to or reacted to","details":{"comment_id":"c-1"}}}`))
	}))
	defer srv.Close()

	t.Setenv(padHelperEnv, "1")
	t.Setenv("HOME", t.TempDir())
	bin, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	d := &mcp.ExecDispatcher{Binary: bin}
	res, err := d.Dispatch(context.Background(), []string{"item", "comment-edit"},
		[]string{"--url", srv.URL, "--workspace", "ws", "--format", "json", "--", "TASK-1", "c-1", "revived"})
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	env, ok := res.StructuredContent.(mcp.ErrorEnvelope)
	if !ok {
		t.Fatalf("PRECONDITION: the call should have failed; got %T", res.StructuredContent)
	}
	if env.Error.Code != mcp.ErrCommentDeleted {
		t.Fatalf("code = %q (message %q, hint %q), want %q",
			env.Error.Code, env.Error.Message, env.Error.Hint, mcp.ErrCommentDeleted)
	}
	if env.Error.Hint != mcp.CommentDeletedHint {
		t.Fatalf("hint = %q, want the shared CommentDeletedHint", env.Error.Hint)
	}
}

// BUG-3496, end to end on stdio: a claim on an item another holder leases
// reaches the caller as lease_held with the holder and expiry, instead of
// server_error. The fake answers with the bytes writeLeaseHeldError writes.
func TestStdioLeaseHeldClassifies(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":{"code":"lease_held","message":"item is leased to claude-code#3f9a12","details":{"ref":"TASK-1","holder":"claude-code#3f9a12","acquired_at":"2026-10-08T10:00:00Z","expires_at":"2026-10-08T10:30:00Z"}}}`))
	}))
	defer srv.Close()

	t.Setenv(padHelperEnv, "1")
	t.Setenv("HOME", t.TempDir())
	bin, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	d := &mcp.ExecDispatcher{Binary: bin}
	res, err := d.Dispatch(context.Background(), []string{"item", "claim"},
		[]string{"--url", srv.URL, "--workspace", "ws", "--format", "json", "--", "TASK-1"})
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	env, ok := res.StructuredContent.(mcp.ErrorEnvelope)
	if !ok {
		t.Fatalf("PRECONDITION: the call should have failed; got %T", res.StructuredContent)
	}
	if env.Error.Code != mcp.ErrLeaseHeld {
		t.Fatalf("code = %q (message %q, hint %q), want %q",
			env.Error.Code, env.Error.Message, env.Error.Hint, mcp.ErrLeaseHeld)
	}
	if env.Error.Hint != mcp.LeaseHeldHint {
		t.Fatalf("hint = %q, want the shared LeaseHeldHint", env.Error.Hint)
	}
	var details struct {
		Holder    string `json:"holder"`
		ExpiresAt string `json:"expires_at"`
	}
	if err := json.Unmarshal(env.Error.Details, &details); err != nil ||
		details.Holder != "claude-code#3f9a12" || details.ExpiresAt != "2026-10-08T10:30:00Z" {
		t.Fatalf("details = %s, want the holder and expires_at (err %v)", env.Error.Details, err)
	}
}
