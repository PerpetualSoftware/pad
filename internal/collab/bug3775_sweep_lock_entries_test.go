package collab

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

// TestBUG3775_SweepDropsUnpinnedItemLocks verifies that sweeping dormant items
// that no caller has pinned leaves no lingering entries in m.itemLocks, covering
// both pruned items and items held back by a keep callback.
func TestBUG3775_SweepDropsUnpinnedItemLocks(t *testing.T) {
	bus := NewMemoryOpBus()
	defer bus.Close()

	store := &fakeOpLog{}
	mgr := NewRoomManager(store, bus)
	defer mgr.Close()

	const n = 5
	old := time.Now().Add(-48 * time.Hour)
	store.mu.Lock()
	for i := 0; i < n; i++ {
		itemID := fmt.Sprintf("item-dormant-%d", i)
		store.rows = append(store.rows,
			fakeYjsRow(itemID, []byte{yMessageSync, byte(i + 1)}, "1", old),
		)
	}
	store.mu.Unlock()

	res, err := mgr.PruneSweepKeeping(24*time.Hour, func(itemID string) bool {
		return itemID == "item-dormant-0"
	})
	if err != nil {
		t.Fatalf("PruneSweepKeeping: %v", err)
	}
	if res.ItemsScanned != n {
		t.Fatalf("ItemsScanned = %d, want %d", res.ItemsScanned, n)
	}
	if res.ItemsKept != 1 {
		t.Fatalf("ItemsKept = %d, want 1", res.ItemsKept)
	}
	if res.ItemsPruned != n-1 {
		t.Fatalf("ItemsPruned = %d, want %d", res.ItemsPruned, n-1)
	}
	if res.Errors != 0 {
		t.Fatalf("Errors = %d, want 0", res.Errors)
	}

	mgr.itemLocksMu.Lock()
	gotLen := len(mgr.itemLocks)
	mgr.itemLocksMu.Unlock()
	if gotLen != 0 {
		t.Fatalf("len(mgr.itemLocks) after sweeping %d unpinned dormant items = %d, want 0", n, gotLen)
	}
}

// TestBUG3775_SweepPreservesPinnedItemLock verifies that an item touched by a
// non-sweeper caller (UnderItemLockIfNoRoom) keeps its itemLocks entry and the
// exact same mutex pointer across a prune sweep.
func TestBUG3775_SweepPreservesPinnedItemLock(t *testing.T) {
	bus := NewMemoryOpBus()
	defer bus.Close()

	store := &fakeOpLog{}
	mgr := NewRoomManager(store, bus)
	defer mgr.Close()

	const itemID = "item-pinned"
	store.mu.Lock()
	store.rows = append(store.rows,
		fakeYjsRow(itemID, []byte{yMessageSync, 0x01}, "1", time.Now().Add(-48*time.Hour)),
	)
	store.mu.Unlock()

	if err := mgr.UnderItemLockIfNoRoom(itemID, func() error { return nil }); err != nil {
		t.Fatalf("UnderItemLockIfNoRoom: %v", err)
	}
	before := mgr.itemLock(itemID)

	res, err := mgr.PruneSweep(24 * time.Hour)
	if err != nil {
		t.Fatalf("PruneSweep: %v", err)
	}
	if res.ItemsPruned != 1 {
		t.Fatalf("ItemsPruned = %d, want 1", res.ItemsPruned)
	}

	mgr.itemLocksMu.Lock()
	_, exists := mgr.itemLocks[itemID]
	mgr.itemLocksMu.Unlock()
	if !exists {
		t.Fatalf("pinned item %q missing from mgr.itemLocks after sweep", itemID)
	}

	after := mgr.itemLock(itemID)
	if after != before {
		t.Fatalf("itemLock(%q) pointer changed across sweep: before=%p after=%p", itemID, before, after)
	}
}

// TestBUG3775_SweepInterleavedWithItemLockPreservesEntryAndMutex verifies that
// when a non-sweeper caller fetches itemLock(id) while the sweeper holds the
// mutex, mutual exclusion holds, the entry stays in m.itemLocks after the sweep
// releases it, and subsequent itemLock(id) calls return the exact same mutex.
func TestBUG3775_SweepInterleavedWithItemLockPreservesEntryAndMutex(t *testing.T) {
	bus := NewMemoryOpBus()
	defer bus.Close()

	store := &fakeOpLog{}
	mgr := NewRoomManager(store, bus)
	defer mgr.Close()

	const itemID = "item-interleave"
	store.mu.Lock()
	store.rows = append(store.rows,
		fakeYjsRow(itemID, []byte{yMessageSync, 0x01}, "1", time.Now().Add(-48*time.Hour)),
	)
	store.mu.Unlock()

	inKeep := make(chan struct{})
	releaseKeep := make(chan struct{})
	sweepDone := make(chan error, 1)

	go func() {
		_, err := mgr.PruneSweepKeeping(24*time.Hour, func(id string) bool {
			if id == itemID {
				close(inKeep)
				<-releaseKeep
				return true
			}
			return false
		})
		sweepDone <- err
	}()

	select {
	case <-inKeep:
	case <-time.After(5 * time.Second):
		t.Fatal("sweeper never reached keep callback")
	}

	fetched := make(chan *sync.Mutex, 1)
	acquired := make(chan struct{})
	waiterDone := make(chan struct{})

	go func() {
		defer close(waiterDone)
		mu := mgr.itemLock(itemID)
		fetched <- mu
		mu.Lock()
		close(acquired)
		mu.Unlock()
	}()

	var waiterMu *sync.Mutex
	select {
	case waiterMu = <-fetched:
	case <-time.After(5 * time.Second):
		close(releaseKeep)
		t.Fatal("waiter goroutine never fetched itemLock")
	}

	// While the sweeper still holds the item mutex, the waiter must stay blocked.
	select {
	case <-acquired:
		close(releaseKeep)
		t.Fatal("waiter acquired itemLock while sweeper still held it")
	case <-time.After(50 * time.Millisecond):
	}

	close(releaseKeep)

	select {
	case err := <-sweepDone:
		if err != nil {
			t.Fatalf("PruneSweepKeeping: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("sweeper did not finish after release")
	}

	select {
	case <-waiterDone:
	case <-time.After(5 * time.Second):
		t.Fatal("waiter goroutine did not finish after sweeper released")
	}

	mgr.itemLocksMu.Lock()
	_, exists := mgr.itemLocks[itemID]
	mgr.itemLocksMu.Unlock()
	if !exists {
		t.Fatalf("interleaved item %q was deleted from mgr.itemLocks", itemID)
	}

	if got := mgr.itemLock(itemID); got != waiterMu {
		t.Fatalf("itemLock(%q) returned %p, want waiter's pointer %p", itemID, got, waiterMu)
	}
}
