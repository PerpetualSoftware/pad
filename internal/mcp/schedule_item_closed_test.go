package mcp

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// BUG-5062: a new schedule on a closed item is 409 item_closed, and both
// transports keep the code and its details.
func TestScheduleCreateItemClosedErrorParity(t *testing.T) {
	const body = `{"error":{"code":"item_closed","message":"Refused","details":{"done_field":"status","item_status":"done"}}}`
	for _, cmd := range []string{"item remind", "item remind edit"} {
		for _, r := range []*CallToolResult{
			classifyHTTPStatus(context.Background(), cmd, 409, []byte(body), nil),
			classifyExecError(context.Background(), strings.Fields(cmd), errors.New("exit status 1"), structuredErrorMarker+" "+body+"\n", nil),
		} {
			env, ok := r.StructuredContent.(ErrorEnvelope)
			if !ok || env.Error.Code != ErrItemClosed || !strings.Contains(string(env.Error.Details), `"item_status":"done"`) {
				t.Fatalf("%s item_closed became %+v", cmd, r)
			}
		}
	}
}
