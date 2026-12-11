package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/cli"
)

// TASK-3631: the details a storage refusal adds for recently deleted files
// reach an agent with the same code on both transports.
func TestPlanLimitRecentlyDeletedFilesDetailsSurvive(t *testing.T) {
	details := `{"feature":"storage_bytes","reason":"recently_deleted_files","recently_deleted_bytes":629145600,"available_at":"2027-01-05T10:00:00Z"}`
	var stderr bytes.Buffer
	cli.WritePlanLimitError(&stderr, &cli.APIError{Code: "plan_limit_exceeded", Message: "not yet", Details: json.RawMessage(details)})
	for transport, content := range map[string]any{
		"http":  classifyHTTPStatus(context.Background(), "attachment upload", 403, []byte(`{"error":{"code":"plan_limit_exceeded","message":"not yet","details":`+details+`}}`), nil).StructuredContent,
		"stdio": classifyExecError(context.Background(), []string{"attachment", "upload"}, errors.New("exit status 1"), stderr.String(), nil).StructuredContent,
	} {
		env, ok := content.(ErrorEnvelope)
		if !ok || env.Error.Code != ErrPlanLimitExceeded {
			t.Fatalf("%s: %+v, want plan_limit_exceeded", transport, content)
		}
		var got map[string]any
		if err := json.Unmarshal(env.Error.Details, &got); err != nil {
			t.Fatal(err)
		}
		if got["reason"] != "recently_deleted_files" || got["recently_deleted_bytes"] != float64(629145600) || got["available_at"] != "2027-01-05T10:00:00Z" {
			t.Errorf("%s: details = %v", transport, got)
		}
	}
}
