package collab

import (
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"
)

type lockProbingCompactedObserver struct {
	mgr    *RoomManager
	itemID string

	mu        sync.Mutex
	resumes   int
	refreshes []string
	states    []string
}

func (o *lockProbingCompactedObserver) ResumeJoined() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.resumes++
}

func (o *lockProbingCompactedObserver) ResumeForceRefreshed(reason string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.refreshes = append(o.refreshes, reason)
}

func (o *lockProbingCompactedObserver) CompactedResumeAdmitted() {
	mu := o.mgr.itemLock(o.itemID)
	state := "held"
	if mu.TryLock() {
		mu.Unlock()
		state = "unlocked"
	}
	o.mu.Lock()
	o.states = append(o.states, state)
	o.mu.Unlock()
}

func (o *lockProbingCompactedObserver) snapshot() (int, []string, []string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.resumes, append([]string(nil), o.refreshes...), append([]string(nil), o.states...)
}

// TestBUG3774_CompactedResumeObserverRunsOutsideItemLock verifies that
// CompactedResumeObserver.CompactedResumeAdmitted runs after Join releases
// itemLock, matching observer.go's contract.
func TestBUG3774_CompactedResumeObserverRunsOutsideItemLock(t *testing.T) {
	bus := NewMemoryOpBus()
	defer bus.Close()

	store := &fakeOpLog{
		compactedThrough: map[string]int64{
			"item-a": 3,
		},
	}
	for i := 1; i <= 3; i++ {
		if _, err := store.AppendYjsUpdate("item-a", []byte{yMessageSync, byte(i)}, "1"); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	// Drop rows 1 and 2 so MIN(id) is 3 (the compaction snapshot row).
	store.mu.Lock()
	store.rows = store.rows[2:]
	store.mu.Unlock()

	mgr := NewRoomManager(store, bus)
	defer mgr.Close()

	obs := &lockProbingCompactedObserver{mgr: mgr, itemID: "item-a"}
	mgr.SetObserver(obs)

	srv := newCollabTestServer(t, mgr)
	defer srv.Close()

	q := url.Values{}
	q.Set("since", strconv.FormatInt(1, 10))
	c := dialWSQuery(t, srv.URL, "item-a", q)
	defer c.Close()

	// Admitted: the snapshot row (id=3) is replayed, then the op_log_cursor frame.
	readBinaryWithin(t, c, time.Second)
	if ctl := readControlWithin(t, c, time.Second); ctl.Type != ControlMessageOpLogCursor {
		t.Fatalf("first control frame = %q, want %q", ctl.Type, ControlMessageOpLogCursor)
	}

	c.Close()
	mgr.Close()

	resumes, refreshes, states := obs.snapshot()
	if resumes != 1 {
		t.Errorf("resumes = %d, want 1", resumes)
	}
	if len(refreshes) != 0 {
		t.Errorf("refreshes = %v, want none", refreshes)
	}
	if len(states) != 1 {
		t.Fatalf("CompactedResumeAdmitted count = %d (%v), want 1", len(states), states)
	}
	if states[0] != "unlocked" {
		t.Errorf("CompactedResumeAdmitted observed itemLock = %q, want %q", states[0], "unlocked")
	}
}

// TestBUG3774_CompactedResumeEarlyReturnReportsOutsideLock verifies that an
// early return after compacted-resume admission (stale-seed force_refresh)
// still reports CompactedResumeAdmitted exactly once, outside itemLock.
func TestBUG3774_CompactedResumeEarlyReturnReportsOutsideLock(t *testing.T) {
	bus := NewMemoryOpBus()
	defer bus.Close()

	store := &fakeOpLog{
		compactedThrough: map[string]int64{
			"item-a": 3,
		},
	}
	for i := 1; i <= 3; i++ {
		if _, err := store.AppendYjsUpdate("item-a", []byte{yMessageSync, byte(i)}, "1"); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	store.mu.Lock()
	store.rows = store.rows[2:]
	store.mu.Unlock()

	mgr := NewRoomManager(store, bus)
	defer mgr.Close()
	mgr.SetLastRestoreSeq("item-a", 10)

	obs := &lockProbingCompactedObserver{mgr: mgr, itemID: "item-a"}
	mgr.SetObserver(obs)

	srv := newCollabTestServer(t, mgr)
	defer srv.Close()

	q := url.Values{}
	q.Set("since", "1")
	q.Set("content_seq", "5")
	c := dialWSQuery(t, srv.URL, "item-a", q)
	defer c.Close()

	if ctl := readControlWithin(t, c, time.Second); ctl.Type != ControlMessageForceRefresh {
		t.Fatalf("first control frame = %q, want %q", ctl.Type, ControlMessageForceRefresh)
	}

	c.Close()
	mgr.Close()

	resumes, refreshes, states := obs.snapshot()
	if resumes != 1 {
		t.Errorf("resumes = %d, want 1", resumes)
	}
	if len(refreshes) != 1 || refreshes[0] != ResumeRefreshRestored {
		t.Errorf("refreshes = %v, want [%q]", refreshes, ResumeRefreshRestored)
	}
	if len(states) != 1 {
		t.Fatalf("CompactedResumeAdmitted count = %d (%v), want 1", len(states), states)
	}
	if states[0] != "unlocked" {
		t.Errorf("CompactedResumeAdmitted observed itemLock = %q, want %q", states[0], "unlocked")
	}
}
