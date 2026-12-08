package events

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/redisns"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// BUG-3762: with the epoch form enabled, the client-visible SSE event ID is
// gen<<31 | n so cursors from an abandoned id space are numerically disjoint
// from the new space and refused as sync_required instead of being served from
// the wrong position.

func TestAnOldSpaceCursorIsRefusedAfterACounterReset(t *testing.T) {
	b, mr := newFlippedRedisBus(t)
	ctx := context.Background()
	seqKey := redisns.Default.Name(redisSeqSuffix)

	ch, _, _ := b.Subscribe(ctx, "ws-1")
	defer b.Unsubscribe(ch)
	waitForSubscribers(t, mr, redisns.Default.Name(redisChannelSuffix)+"ws-1", true)

	for i := 1; i <= 5; i++ {
		if err := b.Publish(Event{Type: ItemUpdated, WorkspaceID: "ws-1", ItemID: "old-" + strconv.Itoa(i)}); err != nil {
			t.Fatalf("publish old-%d: %v", i, err)
		}
	}
	oldEvs := receiveN(t, ch, 5)
	cursor := oldEvs[4].ID

	mr.Del(seqKey)

	for i := 1; i <= 6; i++ {
		if err := b.Publish(Event{Type: ItemUpdated, WorkspaceID: "ws-1", ItemID: "new-" + strconv.Itoa(i)}); err != nil {
			t.Fatalf("publish new-%d: %v", i, err)
		}
	}
	newEvs := receiveN(t, ch, 6)

	if got := b.EventsSince("ws-1", cursor); got != nil {
		t.Fatalf("old-space cursor %d must be refused after a counter reset, got %v", cursor, eventIDs(got))
	}

	subCh, missed, _, _ := b.SubscribeAndReplaySince(ctx, "ws-1", cursor, 0)
	if subCh != nil {
		defer b.Unsubscribe(subCh)
	}
	if missed != nil {
		t.Fatalf("SubscribeAndReplaySince(%d) must refuse an old-space cursor (nil replay), got %v", cursor, eventIDs(missed))
	}

	if want := fixedSeed<<31 + 5; cursor != want {
		t.Fatalf("old 5th event ID = %d, want %d", cursor, want)
	}
	if want := (fixedSeed+1)<<31 + 6; newEvs[5].ID != want {
		t.Fatalf("new 6th event ID = %d, want %d", newEvs[5].ID, want)
	}
	// Control: a cursor inside the new space is still served.
	got := b.EventsSince("ws-1", (fixedSeed+1)<<31+5)
	if len(got) != 1 || got[0].ID != (fixedSeed+1)<<31+6 {
		t.Fatalf("control: new-space cursor must be served [%d], got %v", (fixedSeed+1)<<31+6, eventIDs(got))
	}
}

func TestAnEqualCursorAcrossSpacesIsRefused(t *testing.T) {
	b, mr := newFlippedRedisBus(t)
	ctx := context.Background()
	seqKey := redisns.Default.Name(redisSeqSuffix)

	ch, _, _ := b.Subscribe(ctx, "ws-1")
	defer b.Unsubscribe(ch)
	waitForSubscribers(t, mr, redisns.Default.Name(redisChannelSuffix)+"ws-1", true)

	for i := 1; i <= 6; i++ {
		if err := b.Publish(Event{Type: ItemUpdated, WorkspaceID: "ws-1", ItemID: "old-" + strconv.Itoa(i)}); err != nil {
			t.Fatalf("publish old-%d: %v", i, err)
		}
	}
	oldEvs := receiveN(t, ch, 6)
	cursor := oldEvs[5].ID

	mr.Del(seqKey)

	for i := 1; i <= 7; i++ {
		if err := b.Publish(Event{Type: ItemUpdated, WorkspaceID: "ws-1", ItemID: "new-" + strconv.Itoa(i)}); err != nil {
			t.Fatalf("publish new-%d: %v", i, err)
		}
	}
	newEvs := receiveN(t, ch, 7)

	if got := b.EventsSince("ws-1", cursor); got != nil {
		t.Fatalf("old-space cursor %d must be refused after reset into a space reaching 7, got %v", cursor, eventIDs(got))
	}

	if want := fixedSeed<<31 + 6; cursor != want {
		t.Fatalf("old 6th event ID = %d, want %d", cursor, want)
	}
	if want := (fixedSeed+1)<<31 + 7; newEvs[6].ID != want {
		t.Fatalf("new 7th event ID = %d, want %d", newEvs[6].ID, want)
	}
	got := b.EventsSince("ws-1", (fixedSeed+1)<<31+6)
	if len(got) != 1 || got[0].ID != (fixedSeed+1)<<31+7 {
		t.Fatalf("control: new-space cursor must be served [%d], got %v", (fixedSeed+1)<<31+7, eventIDs(got))
	}
}

func TestAFreshReplicaRefusesAnOldSpaceCursor(t *testing.T) {
	b1, mr := newFlippedRedisBus(t)
	ctx := context.Background()
	seqKey := redisns.Default.Name(redisSeqSuffix)
	channel := redisns.Default.Name(redisChannelSuffix) + "ws-1"

	ch1, _, _ := b1.Subscribe(ctx, "ws-1")
	defer b1.Unsubscribe(ch1)
	waitForSubscribers(t, mr, channel, true)

	for i := 1; i <= 5; i++ {
		if err := b1.Publish(Event{Type: ItemUpdated, WorkspaceID: "ws-1", ItemID: "old-" + strconv.Itoa(i)}); err != nil {
			t.Fatalf("publish old-%d: %v", i, err)
		}
	}
	oldEvs := receiveN(t, ch1, 5)
	oldCursor := oldEvs[4].ID

	// Counter resets before the second replica starts, so b2 only ever sees
	// the new generation.
	mr.Del(seqKey)

	client2 := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client2.Close() })
	b2 := NewRedisBusWithKeys(client2, redisns.Default, true, false)
	b2.nowUnix = func() int64 { return fixedSeed }
	t.Cleanup(b2.Close)

	ch2, _, _ := b2.Subscribe(ctx, "ws-1")
	defer b2.Unsubscribe(ch2)
	waitForSubscriberCount(t, mr, channel, 2)

	for i := 1; i <= 6; i++ {
		if err := b2.Publish(Event{Type: ItemUpdated, WorkspaceID: "ws-1", ItemID: "new-" + strconv.Itoa(i)}); err != nil {
			t.Fatalf("publish new-%d: %v", i, err)
		}
	}
	newEvs := receiveN(t, ch2, 6)

	if got := b2.EventsSince("ws-1", oldCursor); got != nil {
		t.Fatalf("fresh replica must refuse old-space cursor %d, got %v", oldCursor, eventIDs(got))
	}
	subCh, missed, _, _ := b2.SubscribeAndReplaySince(ctx, "ws-1", oldCursor, 0)
	if subCh != nil {
		defer b2.Unsubscribe(subCh)
	}
	if missed != nil {
		t.Fatalf("fresh replica SubscribeAndReplaySince(%d) must refuse old-space cursor, got %v", oldCursor, eventIDs(missed))
	}

	if want := fixedSeed<<31 + 5; oldCursor != want {
		t.Fatalf("old 5th event ID = %d, want %d", oldCursor, want)
	}
	if want := (fixedSeed+1)<<31 + 6; newEvs[5].ID != want {
		t.Fatalf("new 6th event ID = %d, want %d", newEvs[5].ID, want)
	}
	got := b2.EventsSince("ws-1", (fixedSeed+1)<<31+5)
	if len(got) != 1 || got[0].ID != (fixedSeed+1)<<31+6 {
		t.Fatalf("control: fresh replica must serve new-space cursor, got %v", eventIDs(got))
	}
}

func TestDecodePayloadRejectsValuesOutsideTheSpace(t *testing.T) {
	body, err := json.Marshal(Event{Type: ItemUpdated, WorkspaceID: "ws-1"})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	t.Run("max sequence accepted", func(t *testing.T) {
		_, epoch, ev, err := decodePayload("1|2147483647|" + string(body))
		if err != nil {
			t.Fatalf("want n=2147483647 accepted, got error: %v", err)
		}
		if epoch != 1 || ev.ID != 2147483647 {
			t.Fatalf("want epoch=1 id=2147483647, got epoch=%d id=%d", epoch, ev.ID)
		}
	})

	t.Run("sequence above max rejected", func(t *testing.T) {
		if _, _, _, err := decodePayload("1|2147483648|" + string(body)); err == nil {
			t.Fatal("want n=2147483648 rejected, got nil error")
		}
	})

	t.Run("max generation accepted", func(t *testing.T) {
		_, epoch, ev, err := decodePayload("4294967295|1|" + string(body))
		if err != nil {
			t.Fatalf("want epoch=4294967295 accepted, got error: %v", err)
		}
		if epoch != 4294967295 || ev.ID != 1 {
			t.Fatalf("want epoch=4294967295 id=1, got epoch=%d id=%d", epoch, ev.ID)
		}
	})

	t.Run("generation above max rejected", func(t *testing.T) {
		if _, _, _, err := decodePayload("4294967296|1|" + string(body)); err == nil {
			t.Fatal("want epoch=4294967296 rejected, got nil error")
		}
	})
}

func TestTheSequenceRollsOverAtTheSpaceCeiling(t *testing.T) {
	b, mr := newFlippedRedisBus(t)
	seqKey := redisns.Default.Name(redisSeqSuffix)
	epochKey := redisns.Default.Name(redisEpochSuffix)
	next := listen(t, b.client, redisns.Default.Name(redisChannelSuffix)+"ws-1")

	// First publish establishes the clock-seeded initial generation.
	if err := b.Publish(Event{Type: ItemUpdated, WorkspaceID: "ws-1", ItemID: "init"}); err != nil {
		t.Fatalf("init publish: %v", err)
	}
	if _, epoch, _, err := decodePayload(next()); err != nil || epoch != fixedSeed {
		t.Fatalf("fixture: want initial generation %d, got epoch=%d err=%v", fixedSeed, epoch, err)
	}

	if err := mr.Set(seqKey, "2147483646"); err != nil {
		t.Fatalf("set seq: %v", err)
	}

	if err := b.Publish(Event{Type: ItemUpdated, WorkspaceID: "ws-1", ItemID: "at-ceiling"}); err != nil {
		t.Fatalf("publish at ceiling: %v", err)
	}
	firstRaw := next()
	if !strings.HasPrefix(firstRaw, "1700000000|2147483647|") {
		t.Fatalf("want first raw payload prefixed with 1700000000|2147483647|, got %q", firstRaw)
	}

	if err := b.Publish(Event{Type: ItemUpdated, WorkspaceID: "ws-1", ItemID: "rolled-over"}); err != nil {
		t.Fatalf("publish after rollover: %v", err)
	}
	secondRaw := next()
	if !strings.HasPrefix(secondRaw, "1700000001|1|") {
		t.Fatalf("want second raw payload prefixed with 1700000001|1|, got %q", secondRaw)
	}

	if got, err := mr.Get(seqKey); err != nil || got != "1" {
		t.Fatalf("seq key after rollover = %q (err %v), want 1", got, err)
	}
	if got, err := mr.Get(epochKey); err != nil || got != "1700000001" {
		t.Fatalf("epoch key after rollover = %q (err %v), want 1700000001", got, err)
	}
}

func TestTheGenerationCeilingIsTheCompositionWidth(t *testing.T) {
	genKey := redisns.Default.Name(redisEpochGenSuffix)
	epochKey := redisns.Default.Name(redisEpochSuffix)
	wantSeed := strconv.FormatInt(fixedSeed, 10)

	t.Run("stored gen 4294967294 increments to 4294967295", func(t *testing.T) {
		b, _ := newSeededFlippedBus(t)
		next := listen(t, b.client, redisns.Default.Name(redisChannelSuffix)+"ws-1")
		ctx := context.Background()

		if err := b.Publish(Event{Type: ItemUpdated, WorkspaceID: "ws-1"}); err != nil {
			t.Fatalf("init publish: %v", err)
		}
		if _, _, _, err := decodePayload(next()); err != nil {
			t.Fatalf("init decode: %v", err)
		}

		if err := b.client.Set(ctx, genKey, "4294967294", 0).Err(); err != nil {
			t.Fatalf("seed gen: %v", err)
		}
		if err := b.client.Del(ctx, epochKey).Err(); err != nil {
			t.Fatalf("del epoch: %v", err)
		}

		if err := b.Publish(Event{Type: ItemUpdated, WorkspaceID: "ws-1", ItemID: "max-gen"}); err != nil {
			t.Fatalf("publish: %v", err)
		}
		_, epoch, _, err := decodePayload(next())
		if err != nil {
			t.Fatalf("decode: %v", err)
		}
		if epoch != 4294967295 {
			t.Fatalf("want epoch 4294967295, got %d", epoch)
		}
		if stored, err := b.client.Get(ctx, genKey).Result(); err != nil || stored != "4294967295" {
			t.Fatalf("stored gen = %q (err %v), want 4294967295", stored, err)
		}
	})

	t.Run("stored gen 4294967295 is repaired to the pinned seed", func(t *testing.T) {
		b, _ := newSeededFlippedBus(t)
		next := listen(t, b.client, redisns.Default.Name(redisChannelSuffix)+"ws-1")
		ctx := context.Background()

		if err := b.Publish(Event{Type: ItemUpdated, WorkspaceID: "ws-1"}); err != nil {
			t.Fatalf("init publish: %v", err)
		}
		if _, _, _, err := decodePayload(next()); err != nil {
			t.Fatalf("init decode: %v", err)
		}

		if err := b.client.Set(ctx, genKey, "4294967295", 0).Err(); err != nil {
			t.Fatalf("seed gen: %v", err)
		}
		if err := b.client.Del(ctx, epochKey).Err(); err != nil {
			t.Fatalf("del epoch: %v", err)
		}

		if err := b.Publish(Event{Type: ItemUpdated, WorkspaceID: "ws-1", ItemID: "repaired-at-max"}); err != nil {
			t.Fatalf("publish: %v", err)
		}
		_, epoch, _, err := decodePayload(next())
		if err != nil {
			t.Fatalf("decode: %v", err)
		}
		if epoch != fixedSeed {
			t.Fatalf("want repaired epoch %d, got %d", fixedSeed, epoch)
		}
		if stored, err := b.client.Get(ctx, genKey).Result(); err != nil || stored != wantSeed {
			t.Fatalf("stored gen = %q (err %v), want %s", stored, err, wantSeed)
		}
	})

	t.Run("stored gen 99999999999 is repaired to the pinned seed and publish succeeds", func(t *testing.T) {
		b, _ := newSeededFlippedBus(t)
		next := listen(t, b.client, redisns.Default.Name(redisChannelSuffix)+"ws-1")
		ctx := context.Background()

		if err := b.Publish(Event{Type: ItemUpdated, WorkspaceID: "ws-1"}); err != nil {
			t.Fatalf("init publish: %v", err)
		}
		if _, _, _, err := decodePayload(next()); err != nil {
			t.Fatalf("init decode: %v", err)
		}

		if err := b.client.Set(ctx, genKey, "99999999999", 0).Err(); err != nil {
			t.Fatalf("seed gen: %v", err)
		}
		if err := b.client.Del(ctx, epochKey).Err(); err != nil {
			t.Fatalf("del epoch: %v", err)
		}

		if err := b.Publish(Event{Type: ItemUpdated, WorkspaceID: "ws-1", ItemID: "repaired-11-digits"}); err != nil {
			t.Fatalf("publish must succeed rather than refuse: %v", err)
		}
		_, epoch, ev, err := decodePayload(next())
		if err != nil {
			t.Fatalf("decode: %v", err)
		}
		if epoch != fixedSeed || ev.ItemID != "repaired-11-digits" {
			t.Fatalf("want repaired epoch %d and item repaired-11-digits, got epoch=%d item=%q", fixedSeed, epoch, ev.ItemID)
		}
		if stored, err := b.client.Get(ctx, genKey).Result(); err != nil || stored != wantSeed {
			t.Fatalf("stored gen = %q (err %v), want %s", stored, err, wantSeed)
		}
	})

	t.Run("epoch key 4294967296 rotates", func(t *testing.T) {
		b, mr := newSeededFlippedBus(t)
		next := listen(t, b.client, redisns.Default.Name(redisChannelSuffix)+"ws-1")

		if err := b.Publish(Event{Type: ItemUpdated, WorkspaceID: "ws-1"}); err != nil {
			t.Fatalf("init publish: %v", err)
		}
		if _, _, _, err := decodePayload(next()); err != nil {
			t.Fatalf("init decode: %v", err)
		}

		if err := mr.Set(epochKey, "4294967296"); err != nil {
			t.Fatalf("set epoch: %v", err)
		}

		if err := b.Publish(Event{Type: ItemUpdated, WorkspaceID: "ws-1", ItemID: "rotated-epoch"}); err != nil {
			t.Fatalf("publish: %v", err)
		}
		_, epoch, _, err := decodePayload(next())
		if err != nil {
			t.Fatalf("decode: %v", err)
		}
		if epoch != fixedSeed+1 {
			t.Fatalf("want rotated epoch %d, got %d", fixedSeed+1, epoch)
		}
		if stored, err := mr.Get(epochKey); err != nil || stored != strconv.FormatInt(fixedSeed+1, 10) {
			t.Fatalf("stored epoch = %q (err %v), want %d", stored, err, fixedSeed+1)
		}
	})

	t.Run("clampGenerationSeed caps at 4294967295", func(t *testing.T) {
		if got := clampGenerationSeed(1 << 62); got != "4294967295" {
			t.Fatalf("clampGenerationSeed(1<<62) = %q, want 4294967295", got)
		}
	})
}

func TestABareMessageAfterAdoptionTakesTheCurrentSpace(t *testing.T) {
	b := newTestRedisBus(t)
	obs := &recordingObserver{}
	b.SetObserver(obs)
	ch, gen := liveGen(t, b, "ws-1")

	// Adopt generation 3.
	b.fanOutFromRedis(gen, 3, Event{ID: 10, Type: ItemUpdated, WorkspaceID: "ws-1", ItemID: "adopted"})
	first := receiveN(t, ch, 1)[0]
	if want := int64(3)<<31 + 10; first.ID != want {
		t.Fatalf("adopted event ID = %d, want %d", first.ID, want)
	}

	// A bare message with n in range takes the current space.
	b.fanOutFromRedis(gen, 0, Event{ID: 11, Type: ItemUpdated, WorkspaceID: "ws-1", ItemID: "bare-ok"})
	bare := receiveN(t, ch, 1)[0]
	if want := int64(3)<<31 + 11; bare.ID != want {
		t.Fatalf("bare message after adoption arrived with ID %d, want %d", bare.ID, want)
	}
	if got := b.EventsSince("ws-1", int64(3)<<31+10); len(got) != 1 || got[0].ID != int64(3)<<31+11 {
		t.Fatalf("replay must hold composed bare event [%d], got %v", int64(3)<<31+11, eventIDs(got))
	}

	// A bare message with n >= 2^31 ends that workspace's coverage and is not
	// delivered.
	b.fanOutFromRedis(gen, 0, Event{ID: 1 << 31, Type: ItemUpdated, WorkspaceID: "ws-1", ItemID: "bare-overflow"})
	select {
	case ev := <-ch:
		t.Fatalf("bare message with n >= 2^31 must not be delivered, got %+v", ev)
	case <-time.After(50 * time.Millisecond):
	}
	if got := b.EventsSince("ws-1", int64(3)<<31+11); got != nil {
		t.Fatalf("bare message with n >= 2^31 must end workspace coverage, got %v", eventIDs(got))
	}
	_, resets := obs.snapshot()
	if len(resets) != 1 || resets[0] != ResetReasonUndecodableMessage {
		t.Fatalf("want one %s reset, got %v", ResetReasonUndecodableMessage, resets)
	}
}

func TestAnOptOutBusKeepsRawIDs(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	b := NewRedisBusWithKeys(client, redisns.Default, false, false)
	t.Cleanup(b.Close)

	ctx := context.Background()
	seqKey := redisns.Default.Name(redisSeqSuffix)
	ch, _, _ := b.Subscribe(ctx, "ws-1")
	defer b.Unsubscribe(ch)
	waitForSubscribers(t, mr, redisns.Default.Name(redisChannelSuffix)+"ws-1", true)

	for i := 1; i <= 3; i++ {
		if err := b.Publish(Event{Type: ItemUpdated, WorkspaceID: "ws-1", ItemID: "optout-" + strconv.Itoa(i)}); err != nil {
			t.Fatalf("publish %d: %v", i, err)
		}
	}
	evs := receiveN(t, ch, 3)

	rawSeq, err := mr.Get(seqKey)
	if err != nil {
		t.Fatalf("read seq key: %v", err)
	}
	stored, err := strconv.ParseInt(rawSeq, 10, 64)
	if err != nil {
		t.Fatalf("parse seq key %q: %v", rawSeq, err)
	}
	if evs[2].ID != stored {
		t.Fatalf("opt-out bus received ID %d, want stored counter value %d", evs[2].ID, stored)
	}
	if got := b.EventsSince("ws-1", 2); len(got) != 1 || got[0].ID != 3 {
		t.Fatalf("opt-out bus replay must use raw IDs, got %v", eventIDs(got))
	}
}
