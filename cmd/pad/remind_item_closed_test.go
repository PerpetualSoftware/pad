package main

import (
	"strings"
	"testing"
)

// BUG-5062: pad remind --start on a closed item prints the server's refusal,
// exits non-zero, and keeps the structured item_closed envelope for stdio MCP.
func TestRemindScheduleCreateItemClosed(t *testing.T) {
	const msg = "The item is closed, so a reminder or schedule on it would never fire or appear on the agenda. Reopen the item first."
	_, _, err, calls := runSched(t, apiError(409, "item_closed", msg, `{"done_field":"status","item_status":"done"}`), "", "item", "remind", "TASK-5", "--start", "2026-11-09T09:00")
	if err == nil || !strings.Contains(err.Error(), msg) {
		t.Fatalf("err=%v", err)
	}
	if len(calls) != 1 || calls[0].method != "POST" || calls[0].path != schedPath {
		t.Fatalf("calls=%+v", calls)
	}
	var marker strings.Builder
	writeRootStructuredError(&marker, err)
	if !strings.Contains(marker.String(), `"code":"item_closed"`) || !strings.Contains(marker.String(), `"item_status":"done"`) {
		t.Fatalf("lost envelope: %q", marker.String())
	}
}
