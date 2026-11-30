package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// TASK-4930: the remote MCP dispatcher's unclaimed-account hook refuses a
// write before the request is built, as permission_denied with reason
// account_unclaimed, the answer the server's own gate maps to.
func TestHTTPHandlerDispatcher_UnclaimedAccount_BlocksRefusedWrite(t *testing.T) {
	user := &models.User{ID: "u1", Email: "agent+u1@unclaimed.pad.invalid", UnclaimedUntil: "2030-01-01T00:00:00Z"}
	rec := &recordingHandler{t: t}
	var asked []string
	d := &HTTPHandlerDispatcher{
		Handler:      rec,
		UserResolver: fixedUserResolver(user),
		RequireClaimedAccount: func(u *models.User, method, path string) bool {
			asked = append(asked, method+" "+path)
			return u.IsUnclaimed() && method != http.MethodGet
		},
	}
	ctx := WithDispatchInput(context.Background(), map[string]any{
		"workspace": "agent-space",
		"email":     "friend@example.com",
	})
	res, err := d.Dispatch(ctx, []string{"workspace", "invite"}, nil)
	if err != nil {
		t.Fatalf("Dispatch: %v", err)
	}
	if !res.IsError {
		t.Fatalf("expected a refusal, got %#v", res)
	}
	if rec.requestCount != 0 {
		t.Errorf("the handler ran %d times behind a refusal", rec.requestCount)
	}
	if len(asked) != 1 || asked[0] != "POST /api/v1/workspaces/agent-space/members/invite" {
		t.Errorf("the hook was asked %v", asked)
	}
	env, ok := res.StructuredContent.(ErrorEnvelope)
	if !ok {
		t.Fatalf("no envelope: %#v", res.StructuredContent)
	}
	var details struct {
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(env.Error.Details, &details)
	if env.Error.Code != ErrPermissionDenied || details.Reason != "account_unclaimed" || env.Error.Hint != PermissionAccountUnclaimedHint {
		t.Errorf("got code=%q reason=%q hint=%q", env.Error.Code, details.Reason, env.Error.Hint)
	}
}

// The hook is not consulted for reads, and a nil hook gates nothing.
func TestHTTPHandlerDispatcher_UnclaimedAccount_ReadsAndNilHookPass(t *testing.T) {
	user := &models.User{ID: "u1", UnclaimedUntil: "2030-01-01T00:00:00Z"}
	for _, hook := range []func(*models.User, string, string) bool{
		nil,
		func(_ *models.User, method, _ string) bool { return method != http.MethodGet },
	} {
		rec := &recordingHandler{t: t}
		d := &HTTPHandlerDispatcher{Handler: rec, UserResolver: fixedUserResolver(user), RequireClaimedAccount: hook}
		ctx := WithDispatchInput(context.Background(), map[string]any{"workspace": "agent-space"})
		if _, err := d.Dispatch(ctx, []string{"item", "list"}, nil); err != nil {
			t.Fatalf("Dispatch: %v", err)
		}
		if rec.requestCount == 0 {
			t.Error("a read did not reach the handler")
		}
	}
}
