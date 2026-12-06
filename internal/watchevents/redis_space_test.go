package watchevents

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

const testWatchSeed int64 = 1_700_000_000

func wid(n int64) int64 { return testWatchSeed<<31 | n }

func newBusOn(t *testing.T, mr *miniredis.Miniredis, size int) *RedisBus {
	t.Helper()
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	b := NewRedisBusWithReplaySize(client, size)
	b.nowUnix = func() int64 { return testWatchSeed }
	t.Cleanup(b.Close)
	return b
}

func receiveWatchN(t *testing.T, ch <-chan Notification, n int) []Notification {
	t.Helper()
	out := make([]Notification, 0, n)
	for i := 0; i < n; i++ {
		select {
		case got, ok := <-ch:
			if !ok {
				t.Fatalf("subscriber channel closed after %d of %d notifications", i, n)
			}
			out = append(out, got)
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for notification %d of %d", i+1, n)
		}
	}
	return out
}

func TestAnOldCursorIsRefusedAfterAFlushOnAFreshReplica(t *testing.T) {
	a, mr := newMiniredisBus(t, 64)
	chA, _, err := a.Subscribe()
	if err != nil {
		t.Fatalf("subscribe A: %v", err)
	}
	defer a.Unsubscribe(chA)

	for i := 1; i <= 3; i++ {
		if err := a.Publish(Notification{Kind: KindComment, ItemRef: "OLD-" + strconv.Itoa(i)}); err != nil {
			t.Fatalf("publish old %d: %v", i, err)
		}
	}
	oldNotifs := receiveWatchN(t, chA, 3)
	oldCursor := oldNotifs[2].ID

	mr.FlushAll()

	b := newBusOn(t, mr, 64)
	b.nowUnix = func() int64 { return testWatchSeed + 1 }
	chB, _, err := b.Subscribe()
	if err != nil {
		t.Fatalf("subscribe B: %v", err)
	}
	defer b.Unsubscribe(chB)

	for i := 1; i <= 5; i++ {
		if err := b.Publish(Notification{Kind: KindComment, ItemRef: "NEW-" + strconv.Itoa(i)}); err != nil {
			t.Fatalf("publish new %d: %v", i, err)
		}
	}
	newNotifs := receiveWatchN(t, chB, 5)

	if got := b.EventsSince(oldCursor); got != nil {
		t.Fatalf("fresh replica EventsSince(%d) must refuse pre-flush cursor, got %v", oldCursor, ids(got))
	}
	subCh, missed, _, err := b.SubscribeAndReplaySince(context.Background(), oldCursor)
	if err != nil {
		t.Fatalf("SubscribeAndReplaySince old: %v", err)
	}
	defer b.Unsubscribe(subCh)
	if missed != nil {
		t.Fatalf("fresh replica SubscribeAndReplaySince(%d) must refuse pre-flush cursor, got %v", oldCursor, ids(missed))
	}

	// Control: B serves a cursor from its own post-flush space.
	if got := b.EventsSince(newNotifs[2].ID); len(got) != 2 || got[0].ID != newNotifs[3].ID || got[1].ID != newNotifs[4].ID {
		t.Fatalf("control EventsSince(%d): got %v, want [%d %d]", newNotifs[2].ID, ids(got), newNotifs[3].ID, newNotifs[4].ID)
	}
	ctrlCh, ctrlMissed, _, err := b.SubscribeAndReplaySince(context.Background(), newNotifs[2].ID)
	if err != nil {
		t.Fatalf("SubscribeAndReplaySince control: %v", err)
	}
	defer b.Unsubscribe(ctrlCh)
	if len(ctrlMissed) != 2 || ctrlMissed[0].ID != newNotifs[3].ID || ctrlMissed[1].ID != newNotifs[4].ID {
		t.Fatalf("control SubscribeAndReplaySince(%d): got %v, want [%d %d]", newNotifs[2].ID, ids(ctrlMissed), newNotifs[3].ID, newNotifs[4].ID)
	}
}

func TestAnOldCursorIsRefusedAfterSeqEviction(t *testing.T) {
	a, mr := newMiniredisBus(t, 64)
	chA, _, err := a.Subscribe()
	if err != nil {
		t.Fatalf("subscribe A: %v", err)
	}
	defer a.Unsubscribe(chA)

	for i := 1; i <= 3; i++ {
		if err := a.Publish(Notification{Kind: KindComment, ItemRef: "OLD-" + strconv.Itoa(i)}); err != nil {
			t.Fatalf("publish old %d: %v", i, err)
		}
	}
	oldNotifs := receiveWatchN(t, chA, 3)
	oldCursor := oldNotifs[2].ID

	// Delete only the sequence key; the epoch key remains in Redis.
	mr.Del(a.keys.Name(redisWatchSeqSuffix))

	b := newBusOn(t, mr, 64)
	b.nowUnix = func() int64 { return testWatchSeed + 1 }
	chB, _, err := b.Subscribe()
	if err != nil {
		t.Fatalf("subscribe B: %v", err)
	}
	defer b.Unsubscribe(chB)

	for i := 1; i <= 5; i++ {
		if err := b.Publish(Notification{Kind: KindComment, ItemRef: "NEW-" + strconv.Itoa(i)}); err != nil {
			t.Fatalf("publish new %d: %v", i, err)
		}
	}
	newNotifs := receiveWatchN(t, chB, 5)

	if got := b.EventsSince(oldCursor); got != nil {
		t.Fatalf("EventsSince(%d) must refuse pre-eviction cursor, got %v", oldCursor, ids(got))
	}
	subCh, missed, _, err := b.SubscribeAndReplaySince(context.Background(), oldCursor)
	if err != nil {
		t.Fatalf("SubscribeAndReplaySince old: %v", err)
	}
	defer b.Unsubscribe(subCh)
	if missed != nil {
		t.Fatalf("SubscribeAndReplaySince(%d) must refuse pre-eviction cursor, got %v", oldCursor, ids(missed))
	}

	// Control: B serves its own post-eviction cursor through both entry points.
	if got := b.EventsSince(newNotifs[2].ID); len(got) != 2 || got[0].ID != newNotifs[3].ID || got[1].ID != newNotifs[4].ID {
		t.Fatalf("control EventsSince(%d): got %v, want [%d %d]", newNotifs[2].ID, ids(got), newNotifs[3].ID, newNotifs[4].ID)
	}
	ctrlCh, ctrlMissed, _, err := b.SubscribeAndReplaySince(context.Background(), newNotifs[2].ID)
	if err != nil {
		t.Fatalf("SubscribeAndReplaySince control: %v", err)
	}
	defer b.Unsubscribe(ctrlCh)
	if len(ctrlMissed) != 2 || ctrlMissed[0].ID != newNotifs[3].ID || ctrlMissed[1].ID != newNotifs[4].ID {
		t.Fatalf("control SubscribeAndReplaySince(%d): got %v, want [%d %d]", newNotifs[2].ID, ids(ctrlMissed), newNotifs[3].ID, newNotifs[4].ID)
	}
}

func TestAnOldCursorAboveTheObservedPeakIsRefused(t *testing.T) {
	a := newLocalOnlyBus(64)
	defer a.Close()
	b := newLocalOnlyBus(64)
	defer b.Close()

	chA, _, err := a.Subscribe()
	if err != nil {
		t.Fatalf("subscribe A: %v", err)
	}
	defer a.Unsubscribe(chA)

	// Both replicas observe 1..3 of the old space.
	for i := int64(1); i <= 3; i++ {
		n := Notification{ID: i, Kind: KindComment, ItemRef: "OLD"}
		a.fanOutFromRedis("1700000000", n, a.currentGen())
		b.fanOutFromRedis("1700000000", n, b.currentGen())
	}
	// Only A observes the tail 4..5; B misses it, so B's observed peak is 3.
	for i := int64(4); i <= 5; i++ {
		a.fanOutFromRedis("1700000000", Notification{ID: i, Kind: KindComment, ItemRef: "OLD"}, a.currentGen())
	}
	oldA := receiveWatchN(t, chA, 5)
	oldCursorAboveBPeak := oldA[3].ID // id 4 in old space, above B's peak of 3

	// Space resets into generation 1700000001; B receives 1..5.
	chB, _, err := b.Subscribe()
	if err != nil {
		t.Fatalf("subscribe B: %v", err)
	}
	defer b.Unsubscribe(chB)
	for i := int64(1); i <= 5; i++ {
		b.fanOutFromRedis("1700000001", Notification{ID: i, Kind: KindComment, ItemRef: "NEW"}, b.currentGen())
	}
	newB := receiveWatchN(t, chB, 5)

	if got := b.EventsSince(oldCursorAboveBPeak); got != nil {
		t.Fatalf("cursor %d above B's observed old peak must be refused, got %v", oldCursorAboveBPeak, ids(got))
	}
	if got := b.EventsSince(newB[3].ID); len(got) != 1 || got[0].ID != newB[4].ID {
		t.Fatalf("control: new-space cursor %d must be served [%d], got %v", newB[3].ID, newB[4].ID, ids(got))
	}
}

func TestAGenerationRegressionStillServesTheNewSpace(t *testing.T) {
	b := newLocalOnlyBus(64)
	defer b.Close()

	ch, _, err := b.Subscribe()
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer b.Unsubscribe(ch)

	for i := int64(1); i <= 5; i++ {
		b.fanOutFromRedis("2000", Notification{ID: i, Kind: KindComment, ItemRef: "HI"}, b.currentGen())
	}
	oldNotifs := receiveWatchN(t, ch, 5)

	for i := int64(1); i <= 3; i++ {
		b.fanOutFromRedis("1000", Notification{ID: i, Kind: KindComment, ItemRef: "LO"}, b.currentGen())
	}
	newNotifs := receiveWatchN(t, ch, 3)

	if got := b.EventsSince(oldNotifs[0].ID); got != nil {
		t.Fatalf("old higher-generation cursor %d must be refused after regression, got %v", oldNotifs[0].ID, ids(got))
	}
	got := b.EventsSince(newNotifs[0].ID)
	if len(got) != 2 || got[0].ID != newNotifs[1].ID || got[1].ID != newNotifs[2].ID {
		t.Fatalf("new-space cursor %d after generation regression must be served [%d %d], got %v",
			newNotifs[0].ID, newNotifs[1].ID, newNotifs[2].ID, ids(got))
	}
}

func TestPublishMintsAClockSeededGeneration(t *testing.T) {
	b, mr := newMiniredisBus(t, 64)
	now := testWatchSeed
	b.nowUnix = func() int64 { return now }
	seqKey := b.keys.Name(redisWatchSeqSuffix)
	epochKey := b.keys.Name(redisWatchEpochSuffix)

	// 1. Fresh publish mints the exact pinned seed.
	if err := b.Publish(Notification{Kind: KindComment, ItemRef: "TASK-1"}); err != nil {
		t.Fatalf("first publish: %v", err)
	}
	if got, err := mr.Get(epochKey); err != nil || got != "1700000000" {
		t.Fatalf("first epoch = %q (err %v), want 1700000000", got, err)
	}

	// 2. Deleting seq at the same wall-clock second rotates to max(cur+1, seed) = cur+1.
	mr.Del(seqKey)
	if err := b.Publish(Notification{Kind: KindComment, ItemRef: "TASK-2"}); err != nil {
		t.Fatalf("same-second rotation publish: %v", err)
	}
	if got, err := mr.Get(epochKey); err != nil || got != "1700000001" {
		t.Fatalf("same-second rotated epoch = %q (err %v), want 1700000001", got, err)
	}

	// 3. Deleting seq after the clock advances rotates to max(cur+1, seed) = seed.
	now = testWatchSeed + 10
	mr.Del(seqKey)
	if err := b.Publish(Notification{Kind: KindComment, ItemRef: "TASK-3"}); err != nil {
		t.Fatalf("later-second rotation publish: %v", err)
	}
	if got, err := mr.Get(epochKey); err != nil || got != "1700000010" {
		t.Fatalf("later-second rotated epoch = %q (err %v), want 1700000010", got, err)
	}

	// 4. Deleting seq when epoch is already at maxGen (2^32-1) wraps to seed.
	if err := mr.Set(epochKey, "4294967295"); err != nil {
		t.Fatalf("set maxGen epoch: %v", err)
	}
	mr.Del(seqKey)
	if err := b.Publish(Notification{Kind: KindComment, ItemRef: "TASK-4"}); err != nil {
		t.Fatalf("maxGen rotation publish: %v", err)
	}
	if got, err := mr.Get(epochKey); err != nil || got != "1700000010" {
		t.Fatalf("maxGen rotated epoch = %q (err %v), want seed 1700000010", got, err)
	}

	// 5. A legacy UUID epoch converts to the seed while seq continues.
	if err := mr.Set(epochKey, "550e8400-e29b-41d4-a716-446655440000"); err != nil {
		t.Fatalf("set legacy uuid: %v", err)
	}
	if err := mr.Set(seqKey, "41"); err != nil {
		t.Fatalf("set seq: %v", err)
	}
	if err := b.Publish(Notification{Kind: KindComment, ItemRef: "TASK-5"}); err != nil {
		t.Fatalf("uuid conversion publish: %v", err)
	}
	if got, err := mr.Get(epochKey); err != nil || got != "1700000010" {
		t.Fatalf("converted uuid epoch = %q (err %v), want 1700000010", got, err)
	}
	if gotSeq, err := mr.Get(seqKey); err != nil || gotSeq != "42" {
		t.Fatalf("seq after uuid conversion = %q (err %v), want 42", gotSeq, err)
	}

	// 6. A wrong-typed epoch key is repaired in place without aborting publish.
	mr.Del(epochKey)
	if _, err := mr.Lpush(epochKey, "not-an-epoch"); err != nil {
		t.Fatalf("corrupt epoch key: %v", err)
	}
	if err := b.Publish(Notification{Kind: KindComment, ItemRef: "TASK-6"}); err != nil {
		t.Fatalf("publish with wrong-typed epoch key must repair and succeed, got %v", err)
	}
	if gotType := mr.Type(epochKey); gotType != "string" {
		t.Fatalf("repaired epoch type = %q, want string", gotType)
	}
	if got, err := mr.Get(epochKey); err != nil || got != "1700000010" {
		t.Fatalf("repaired epoch = %q (err %v), want 1700000010", got, err)
	}
}

func TestSequenceRollsOverAtCeiling(t *testing.T) {
	b, mr := newMiniredisBus(t, 64)
	seqKey := b.keys.Name(redisWatchSeqSuffix)
	epochKey := b.keys.Name(redisWatchEpochSuffix)

	ch, _, err := b.Subscribe()
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer b.Unsubscribe(ch)

	if err := b.Publish(Notification{Kind: KindComment, ItemRef: "INIT"}); err != nil {
		t.Fatalf("init publish: %v", err)
	}
	receiveWatchN(t, ch, 1)
	genBeforeStr, err := mr.Get(epochKey)
	if err != nil {
		t.Fatalf("get epoch before: %v", err)
	}
	genBefore, err := strconv.ParseInt(genBeforeStr, 10, 64)
	if err != nil {
		t.Fatalf("epoch before %q is not numeric: %v", genBeforeStr, err)
	}

	if err := mr.Set(seqKey, "2147483646"); err != nil {
		t.Fatalf("set seq near ceiling: %v", err)
	}

	// Publish at ceiling: 2^31 - 1 stays in the same generation.
	if err := b.Publish(Notification{Kind: KindComment, ItemRef: "AT-CEILING"}); err != nil {
		t.Fatalf("publish at ceiling: %v", err)
	}
	atCeiling := receiveWatchN(t, ch, 1)[0]
	if want := genBefore<<31 | 2147483647; atCeiling.ID != want {
		t.Fatalf("at-ceiling ID = %d, want %d", atCeiling.ID, want)
	}

	// Next publish rolls over to seq 1 in the next generation.
	if err := b.Publish(Notification{Kind: KindComment, ItemRef: "ROLLED"}); err != nil {
		t.Fatalf("publish after rollover: %v", err)
	}
	rolled := receiveWatchN(t, ch, 1)[0]
	if gotSeq, err := mr.Get(seqKey); err != nil || gotSeq != "1" {
		t.Fatalf("seq after rollover = %q (err %v), want 1", gotSeq, err)
	}
	genAfterStr, err := mr.Get(epochKey)
	if err != nil {
		t.Fatalf("get epoch after: %v", err)
	}
	genAfter, err := strconv.ParseInt(genAfterStr, 10, 64)
	if err != nil || genAfter <= genBefore {
		t.Fatalf("epoch after rollover = %q (err %v), want > %d", genAfterStr, err, genBefore)
	}
	if want := genAfter<<31 | 1; rolled.ID != want {
		t.Fatalf("rolled-over ID = %d, want %d", rolled.ID, want)
	}
}

func TestDecodePayloadSpaceBounds(t *testing.T) {
	body, err := json.Marshal(Notification{Kind: KindComment, ItemRef: "TASK-1"})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	t.Run("max sequence accepted", func(t *testing.T) {
		ep, n, err := decodePayload("1|2147483647|" + string(body))
		if err != nil {
			t.Fatalf("want n=2^31-1 accepted, got err: %v", err)
		}
		if ep != "1" || n.ID != 2147483647 {
			t.Fatalf("got epoch=%q id=%d, want 1 / 2147483647", ep, n.ID)
		}
	})

	t.Run("sequence above max rejected", func(t *testing.T) {
		if _, _, err := decodePayload("1|2147483648|" + string(body)); err == nil {
			t.Fatal("want n=2^31 rejected for numeric epoch, got nil")
		}
	})

	t.Run("max generation accepted", func(t *testing.T) {
		ep, n, err := decodePayload("4294967295|1|" + string(body))
		if err != nil {
			t.Fatalf("want gen=2^32-1 accepted, got err: %v", err)
		}
		if ep != "4294967295" || n.ID != 1 {
			t.Fatalf("got epoch=%q id=%d, want 4294967295 / 1", ep, n.ID)
		}
	})

	t.Run("generation above max rejected", func(t *testing.T) {
		if _, _, err := decodePayload("4294967296|1|" + string(body)); err == nil {
			t.Fatal("want gen=2^32 rejected, got nil")
		}
	})

	t.Run("zero generation rejected", func(t *testing.T) {
		if _, _, err := decodePayload("0|1|" + string(body)); err == nil {
			t.Fatal("want gen=0 rejected, got nil")
		}
	})

	t.Run("zero sequence rejected for numeric epoch", func(t *testing.T) {
		if _, _, err := decodePayload("1|0|" + string(body)); err == nil {
			t.Fatal("want n=0 rejected for numeric epoch, got nil")
		}
	})

	t.Run("legacy UUID accepts large id", func(t *testing.T) {
		const legacyUUID = "550e8400-e29b-41d4-a716-446655440000"
		ep, n, err := decodePayload(legacyUUID + "|2147483648|" + string(body))
		if err != nil {
			t.Fatalf("legacy UUID must still accept large id, got err: %v", err)
		}
		if ep != legacyUUID || n.ID != 2147483648 {
			t.Fatalf("got epoch=%q id=%d, want %s / 2147483648", ep, n.ID, legacyUUID)
		}
	})
}

func TestLegacyEpochKeepsRawIDs(t *testing.T) {
	t.Run("legacy UUID delivers raw ids", func(t *testing.T) {
		b := newLocalOnlyBus(64)
		defer b.Close()
		ch, _, err := b.Subscribe()
		if err != nil {
			t.Fatalf("subscribe: %v", err)
		}
		defer b.Unsubscribe(ch)

		const legacyUUID = "550e8400-e29b-41d4-a716-446655440000"
		for i := int64(1); i <= 3; i++ {
			b.fanOutFromRedis(legacyUUID, Notification{ID: i, Kind: KindComment, ItemRef: "LEG"}, b.currentGen())
		}
		got := receiveWatchN(t, ch, 3)
		for i, n := range got {
			if n.ID != int64(i+1) {
				t.Fatalf("legacy notification %d has ID %d, want raw %d", i, n.ID, i+1)
			}
		}
		replay := b.EventsSince(1)
		if len(replay) != 2 || replay[0].ID != 2 || replay[1].ID != 3 {
			t.Fatalf("legacy replay from 1 = %v, want [2 3]", ids(replay))
		}
	})

	t.Run("numeric then legacy is not refused forever", func(t *testing.T) {
		b := newLocalOnlyBus(64)
		defer b.Close()
		ch, _, err := b.Subscribe()
		if err != nil {
			t.Fatalf("subscribe: %v", err)
		}
		defer b.Unsubscribe(ch)

		for i := int64(1); i <= 3; i++ {
			b.fanOutFromRedis("1700000000", Notification{ID: i, Kind: KindComment, ItemRef: "NUM"}, b.currentGen())
		}
		oldNum := receiveWatchN(t, ch, 3)

		const legacyUUID = "550e8400-e29b-41d4-a716-446655440000"
		for i := int64(1); i <= 3; i++ {
			b.fanOutFromRedis(legacyUUID, Notification{ID: i, Kind: KindComment, ItemRef: "LEG"}, b.currentGen())
		}
		receiveWatchN(t, ch, 3)

		if got := b.EventsSince(oldNum[0].ID); got != nil {
			t.Fatalf("old numeric cursor %d must be refused after rollback to legacy, got %v", oldNum[0].ID, ids(got))
		}
		replay := b.EventsSince(1)
		if len(replay) != 2 || replay[0].ID != 2 || replay[1].ID != 3 {
			t.Fatalf("legacy cursor 1 after numeric-to-legacy change must be served [2 3], got %v", ids(replay))
		}
	})
}

func TestOldBinaryPublishUnderNumericEpoch(t *testing.T) {
	b, mr := newMiniredisBus(t, 64)
	ch, _, err := b.Subscribe()
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer b.Unsubscribe(ch)

	// Seed a numeric epoch in Redis as a new binary would.
	epochKey := b.keys.Name(redisWatchEpochSuffix)
	if err := mr.Set(epochKey, strconv.FormatInt(testWatchSeed, 10)); err != nil {
		t.Fatalf("set numeric epoch: %v", err)
	}

	// Exact pre-change publish script from an older binary during a rolling deploy.
	oldScript := redis.NewScript(`
if redis.call('SET', KEYS[3], '1', 'NX', 'EX', ARGV[2]) == false then
  return 0
end
redis.call('SET', KEYS[4], ARGV[3], 'NX')
local epoch = redis.call('GET', KEYS[4])
local id = redis.call('INCR', KEYS[1])
redis.call('PUBLISH', KEYS[2], epoch .. '|' .. id .. '|' .. ARGV[1])
return id
`)

	for i := 1; i <= 3; i++ {
		body, err := json.Marshal(Notification{Kind: KindComment, ItemRef: "OLD-BIN-" + strconv.Itoa(i)})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		keys := []string{
			b.keys.Name(redisWatchSeqSuffix),
			b.keys.Name(redisWatchChannelSuffix),
			b.keys.Name(redisWatchDedupeSuffix) + "old-bin-" + strconv.Itoa(i),
			epochKey,
		}
		if err := oldScript.Run(b.ctx, b.client, keys, string(body), redisWatchDedupeTTLSeconds, "legacy-uuid-candidate").Err(); err != nil {
			t.Fatalf("old script publish %d: %v", i, err)
		}
	}

	got := receiveWatchN(t, ch, 3)
	for i, n := range got {
		want := wid(int64(i + 1))
		if n.ID != want {
			t.Fatalf("notification %d ID = %d, want composed %d", i, n.ID, want)
		}
	}
	replay := b.EventsSince(wid(1))
	if len(replay) != 2 || replay[0].ID != wid(2) || replay[1].ID != wid(3) {
		t.Fatalf("replay from %d = %v, want [%d %d]", wid(1), ids(replay), wid(2), wid(3))
	}
}
