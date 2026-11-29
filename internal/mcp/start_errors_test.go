package mcp

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestStartSlotErrorCodeParity(t *testing.T) {
	for _, tc := range []struct {
		code   string
		status int
	}{{"start_owner_only", 403}, {"start_playbook_taken", 409}} {
		body := fmt.Sprintf(`{"error":{"code":%q,"message":"clear start on PLAYB-1 first","details":{"holder_ref":"PLAYB-1"}}}`, tc.code)
		for _, result := range []*CallToolResult{classifyHTTPStatus(context.Background(), "item update", tc.status, []byte(body), nil), classifyExecError(context.Background(), []string{"item", "update"}, errors.New("exit status 1"), structuredErrorMarker+body, nil)} {
			env, ok := result.StructuredContent.(ErrorEnvelope)
			if !ok || string(env.Error.Code) != tc.code || string(env.Error.Details) != `{"holder_ref":"PLAYB-1"}` {
				t.Fatalf("%s: %+v", tc.code, result)
			}
		}
	}
}
