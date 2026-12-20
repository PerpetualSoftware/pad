package events

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEventActorUserIDJSONRoundTrip(t *testing.T) {
	in := Event{
		ID:          42,
		Type:        CommentCreated,
		WorkspaceID: "ws-1",
		ItemID:      "item-1",
		Collection:  "tasks",
		Title:       "Example item",
		Actor:       "user",
		ActorName:   "Alice",
		ActorUserID: "user-123",
		Source:      "web",
		Timestamp:   1700000000,
	}

	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("marshal event: %v", err)
	}
	if !strings.Contains(string(raw), `"actor_user_id":"user-123"`) {
		t.Fatalf("marshaled event missing actor_user_id for Redis transport: %s", raw)
	}

	var out Event
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal event: %v", err)
	}
	if out.ActorUserID != in.ActorUserID {
		t.Fatalf("ActorUserID after round-trip = %q, want %q", out.ActorUserID, in.ActorUserID)
	}
	if out.ActorIsViewer {
		t.Fatalf("ActorIsViewer after round-trip = true, want false")
	}
}
