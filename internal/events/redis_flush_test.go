package events

import (
	"context"
	"strconv"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/redisns"
	"github.com/redis/go-redis/v9"
)

func TestAnOldCursorIsRefusedAfterAFlushFromGenerationOne(t *testing.T) {
	b1, mr := newSeededFlippedBus(t)
	ctx := context.Background()
	seqKey := redisns.Default.Name(redisSeqSuffix)
	epochKey := redisns.Default.Name(redisEpochSuffix)
	genKey := redisns.Default.Name(redisEpochGenSuffix)
	channel := redisns.Default.Name(redisChannelSuffix) + "ws-1"

	// Simulate an existing deployment still on generation 1 (never rotated).
	if err := mr.Set(seqKey, "1"); err != nil {
		t.Fatalf("seed seq: %v", err)
	}
	if err := mr.Set(epochKey, "1"); err != nil {
		t.Fatalf("seed epoch: %v", err)
	}
	if err := mr.Set(genKey, "1"); err != nil {
		t.Fatalf("seed gen: %v", err)
	}

	ch1, _, _ := b1.Subscribe(ctx, "ws-1")
	defer b1.Unsubscribe(ch1)
	waitForSubscribers(t, mr, channel, true)

	for i := 1; i <= 3; i++ {
		if err := b1.Publish(Event{Type: ItemUpdated, WorkspaceID: "ws-1", ItemID: "old-" + strconv.Itoa(i)}); err != nil {
			t.Fatalf("publish old-%d: %v", i, err)
		}
	}
	oldEvs := receiveN(t, ch1, 3)
	oldCursor := oldEvs[1].ID // gen 1, seq 3
	if want := int64(1)<<31 | 3; oldCursor != want {
		t.Fatalf("fixture: want old cursor %d, got %d", want, oldCursor)
	}

	// FlushAll wipes seq, epoch, and event_epoch_gen.
	mr.FlushAll()

	// A fresh replica connects after the flush and publishes with the pinned clock seed.
	client2 := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client2.Close() })
	b2 := NewRedisBusWithKeys(client2, redisns.Default, true, false)
	b2.nowUnix = func() int64 { return fixedSeed }
	t.Cleanup(b2.Close)

	ch2, _, _ := b2.Subscribe(ctx, "ws-1")
	defer b2.Unsubscribe(ch2)
	waitForSubscriberCount(t, mr, channel, 2)

	for i := 1; i <= 5; i++ {
		if err := b2.Publish(Event{Type: ItemUpdated, WorkspaceID: "ws-1", ItemID: "new-" + strconv.Itoa(i)}); err != nil {
			t.Fatalf("publish new-%d: %v", i, err)
		}
	}
	newEvs := receiveN(t, ch2, 5)

	newGenStr, err := mr.Get(genKey)
	if err != nil {
		t.Fatalf("read new gen: %v", err)
	}
	newGen, err := strconv.ParseInt(newGenStr, 10, 64)
	if err != nil {
		t.Fatalf("parse new gen %q: %v", newGenStr, err)
	}
	if newGen < fixedSeed {
		t.Fatalf("post-flush generation = %d, want >= pinned seed %d", newGen, fixedSeed)
	}

	if got := b2.EventsSince("ws-1", oldCursor); got != nil {
		t.Fatalf("fresh replica EventsSince(%d) must refuse pre-flush gen-1 cursor, got %v", oldCursor, eventIDs(got))
	}
	subCh, missed, _, _ := b2.SubscribeAndReplaySince(ctx, "ws-1", oldCursor, 0)
	if subCh != nil {
		defer b2.Unsubscribe(subCh)
	}
	if missed != nil {
		t.Fatalf("fresh replica SubscribeAndReplaySince(%d) must refuse pre-flush gen-1 cursor, got %v", oldCursor, eventIDs(missed))
	}

	// Control: a cursor in the post-flush space is served.
	if got := b2.EventsSince("ws-1", newEvs[2].ID); len(got) != 2 || got[0].ID != newEvs[3].ID || got[1].ID != newEvs[4].ID {
		t.Fatalf("control: post-flush cursor %d must be served [%d %d], got %v", newEvs[2].ID, newEvs[3].ID, newEvs[4].ID, eventIDs(got))
	}
}

func TestAnOldCursorIsRefusedAfterAFlushOnLaterSecond(t *testing.T) {
	b1, mr := newSeededFlippedBus(t)
	ctx := context.Background()
	genKey := redisns.Default.Name(redisEpochGenSuffix)
	channel := redisns.Default.Name(redisChannelSuffix) + "ws-1"

	ch1, _, _ := b1.Subscribe(ctx, "ws-1")
	defer b1.Unsubscribe(ch1)
	waitForSubscribers(t, mr, channel, true)

	for i := 1; i <= 3; i++ {
		if err := b1.Publish(Event{Type: ItemUpdated, WorkspaceID: "ws-1", ItemID: "old-" + strconv.Itoa(i)}); err != nil {
			t.Fatalf("publish old-%d: %v", i, err)
		}
	}
	oldEvs := receiveN(t, ch1, 3)
	oldCursor := oldEvs[2].ID
	if want := fixedSeed<<31 | 3; oldCursor != want {
		t.Fatalf("fixture: want old cursor %d, got %d", want, oldCursor)
	}

	mr.FlushAll()

	client2 := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client2.Close() })
	b2 := NewRedisBusWithKeys(client2, redisns.Default, true, false)
	b2.nowUnix = func() int64 { return fixedSeed + 1 }
	t.Cleanup(b2.Close)

	ch2, _, _ := b2.Subscribe(ctx, "ws-1")
	defer b2.Unsubscribe(ch2)
	waitForSubscriberCount(t, mr, channel, 2)

	for i := 1; i <= 5; i++ {
		if err := b2.Publish(Event{Type: ItemUpdated, WorkspaceID: "ws-1", ItemID: "new-" + strconv.Itoa(i)}); err != nil {
			t.Fatalf("publish new-%d: %v", i, err)
		}
	}
	newEvs := receiveN(t, ch2, 5)

	if got, err := mr.Get(genKey); err != nil || got != strconv.FormatInt(fixedSeed+1, 10) {
		t.Fatalf("post-flush gen = %q (err %v), want %d", got, err, fixedSeed+1)
	}
	if got := b2.EventsSince("ws-1", oldCursor); got != nil {
		t.Fatalf("fresh replica EventsSince(%d) must refuse pre-flush cursor, got %v", oldCursor, eventIDs(got))
	}
	if got := b2.EventsSince("ws-1", newEvs[2].ID); len(got) != 2 || got[0].ID != newEvs[3].ID || got[1].ID != newEvs[4].ID {
		t.Fatalf("control: post-flush cursor %d must be served [%d %d], got %v", newEvs[2].ID, newEvs[3].ID, newEvs[4].ID, eventIDs(got))
	}
}
