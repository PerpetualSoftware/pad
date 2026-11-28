package events

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestMemoryBusExpiresIdleUnsubscribedReplayBuffer(t *testing.T) {
	bus := NewWithReplay(8, time.Minute)
	now := time.Date(2026, time.November, 28, 0, 0, 0, 0, time.UTC)
	bus.now = func() time.Time { return now }

	id := publishReplayExpiryEvent(t, bus, "ws-a", ItemCreated)
	now = now.Add(time.Minute + time.Second)
	publishReplayExpiryEvent(t, bus, "ws-b", ItemCreated)

	bus.replayMu.RLock()
	_, hasA := bus.replayBuffers["ws-a"]
	_, hasB := bus.replayBuffers["ws-b"]
	bus.replayMu.RUnlock()
	if hasA {
		t.Error("idle unsubscribed workspace still has a replay buffer")
	}
	if !hasB {
		t.Error("published workspace has no replay buffer")
	}
	if events := bus.EventsSince("ws-a", id); events != nil {
		t.Errorf("expired workspace resume = %v, want nil gap", events)
	}
	if events := bus.EventsSince("ws-a", 0); events == nil || len(events) != 0 {
		t.Errorf("expired workspace fresh replay = %v, want non-nil empty slice", events)
	}
}

func TestMemoryBusKeepsIdleReplayBufferWithSubscriber(t *testing.T) {
	bus := NewWithReplay(8, time.Minute)
	now := time.Date(2026, time.November, 28, 0, 0, 0, 0, time.UTC)
	bus.now = func() time.Time { return now }
	ch, _, outcome := bus.Subscribe(context.Background(), "ws-a")
	if outcome != SubscribeOK {
		t.Fatalf("Subscribe = %v, want SubscribeOK", outcome)
	}
	defer bus.Unsubscribe(ch)

	id := publishReplayExpiryEvent(t, bus, "ws-a", ItemCreated)
	now = now.Add(time.Minute + time.Second)
	publishReplayExpiryEvent(t, bus, "ws-b", ItemCreated)

	bus.replayMu.RLock()
	_, hasA := bus.replayBuffers["ws-a"]
	bus.replayMu.RUnlock()
	if !hasA {
		t.Error("subscribed workspace lost its replay buffer")
	}
	if events := bus.EventsSince("ws-a", id); events == nil || len(events) != 0 {
		t.Errorf("subscribed workspace resume = %v, want non-nil empty slice", events)
	}

	bus.Unsubscribe(ch)
	now = now.Add(time.Minute + time.Second)
	publishReplayExpiryEvent(t, bus, "ws-c", ItemCreated)
	bus.replayMu.RLock()
	_, hasA = bus.replayBuffers["ws-a"]
	bus.replayMu.RUnlock()
	if hasA {
		t.Error("idle workspace still has a replay buffer after unsubscribe")
	}
}

func TestMemoryBusKeepsRecentlyPublishedReplayBuffer(t *testing.T) {
	bus := NewWithReplay(8, time.Minute)
	now := time.Date(2026, time.November, 28, 0, 0, 0, 0, time.UTC)
	bus.now = func() time.Time { return now }

	id := publishReplayExpiryEvent(t, bus, "ws-a", ItemCreated)
	now = now.Add(45 * time.Second)
	updatedID := publishReplayExpiryEvent(t, bus, "ws-a", ItemUpdated)
	now = now.Add(30 * time.Second)
	publishReplayExpiryEvent(t, bus, "ws-b", ItemCreated)

	bus.replayMu.RLock()
	_, hasA := bus.replayBuffers["ws-a"]
	bus.replayMu.RUnlock()
	if !hasA {
		t.Error("recently published workspace lost its replay buffer")
	}
	if events := bus.EventsSince("ws-a", id); len(events) != 1 || events[0].ID != updatedID {
		t.Errorf("recently published workspace resume = %v, want update with ID %d", events, updatedID)
	}
}

func TestMemoryBusReplayExpiryDisabledWithZeroMaxAge(t *testing.T) {
	bus := NewWithReplay(8, 0)
	now := time.Date(2026, time.November, 28, 0, 0, 0, 0, time.UTC)
	bus.now = func() time.Time { return now }

	id := publishReplayExpiryEvent(t, bus, "ws-a", ItemCreated)
	now = now.Add(time.Hour)
	publishReplayExpiryEvent(t, bus, "ws-b", ItemCreated)

	bus.replayMu.RLock()
	_, hasA := bus.replayBuffers["ws-a"]
	bus.replayMu.RUnlock()
	if !hasA {
		t.Error("workspace lost its replay buffer with expiry disabled")
	}
	if events := bus.EventsSince("ws-a", id); events == nil || len(events) != 0 {
		t.Errorf("workspace resume with expiry disabled = %v, want non-nil empty slice", events)
	}
}

func TestMemoryBusReplayBuffersBoundedUnderChurn(t *testing.T) {
	bus := NewWithReplay(8, time.Minute)
	now := time.Date(2026, time.November, 28, 0, 0, 0, 0, time.UTC)
	bus.now = func() time.Time { return now }

	for i := 0; i < 100; i++ {
		publishReplayExpiryEvent(t, bus, fmt.Sprintf("ws-%d", i), ItemCreated)
		bus.replayMu.RLock()
		count := len(bus.replayBuffers)
		bus.replayMu.RUnlock()
		if count > 25 {
			t.Fatalf("after %d workspaces, replay buffer count = %d, want <= 25", i+1, count)
		}
		now = now.Add(time.Minute / 10)
	}
}

func publishReplayExpiryEvent(t *testing.T, bus *MemoryBus, workspaceID, eventType string) int64 {
	t.Helper()
	if err := bus.Publish(Event{Type: eventType, WorkspaceID: workspaceID}); err != nil {
		t.Fatalf("Publish(%q): %v", workspaceID, err)
	}
	events := bus.EventsSince(workspaceID, 0)
	if len(events) == 0 {
		t.Fatalf("Publish(%q) did not retain the event", workspaceID)
	}
	return events[len(events)-1].ID
}
