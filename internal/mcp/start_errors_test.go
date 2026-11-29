package mcp

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestStartSlotErrorCodeParity(t *testing.T) {
	for _, tc := range []struct {
		code    string
		status  int
		message string
	}{{"start_owner_only", 403, "Only workspace owners may set, change or clear start or change the role of a start playbook"}, {"start_owner_only", 403, "Only workspace owners may make a start playbook active"}, {"start_playbook_taken", 409, "clear start on PLAYB-1 first"}} {
		body := fmt.Sprintf(`{"error":{"code":%q,"message":%q,"details":{"holder_ref":"PLAYB-1"}}}`, tc.code, tc.message)
		for _, result := range []*CallToolResult{classifyHTTPStatus(context.Background(), "item update", tc.status, []byte(body), nil), classifyExecError(context.Background(), []string{"item", "update"}, errors.New("exit status 1"), structuredErrorMarker+body, nil)} {
			env, ok := result.StructuredContent.(ErrorEnvelope)
			if !ok || string(env.Error.Code) != tc.code || string(env.Error.Details) != `{"holder_ref":"PLAYB-1"}` {
				t.Fatalf("%s: %+v", tc.code, result)
			}
		}
	}
}
