package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// Per-user recently viewed items (TASK-5110).

var recentT0 = time.Date(2031, 3, 10, 9, 0, 0, 0, time.UTC)

type recentFixture struct {
	s    *Store
	user *models.User
	ws   *models.Workspace
	coll *models.Collection
}

func newRecentFixture(t *testing.T) recentFixture {
	t.Helper()
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Recent")
	return recentFixture{s: s, user: createTestUser(t, s, "recent@example.test", "Recent", "pw-test-12345"),
		ws: ws, coll: createTestCollection(t, s, ws.ID, "Tasks")}
}

func (f recentFixture) items(t *testing.T, n int) []string {
	t.Helper()
	ids := make([]string, n)
	for i := range ids {
		ids[i] = createTestItem(t, f.s, f.ws.ID, f.coll.ID, fmt.Sprintf("Item %d", i), "").ID
	}
	return ids
}

func (f recentFixture) record(t *testing.T, userID string, views ...RecentItemView) {
	t.Helper()
	if err := f.s.RecordRecentItems(userID, views); err != nil {
		t.Fatalf("RecordRecentItems: %v", err)
	}
}

func (f recentFixture) listed(t *testing.T, userID string) []string {
	t.Helper()
	list, err := f.s.ListRecentItems(context.Background(), userID)
	if err != nil {
		t.Fatalf("ListRecentItems: %v", err)
	}
	ids := make([]string, 0, len(list))
	for _, it := range list {
		ids = append(ids, it.ItemID)
	}
	return ids
}

func (f recentFixture) stored(t *testing.T, userID string) int {
	t.Helper()
	var n int
	if err := f.s.db.QueryRow(f.s.q(`SELECT COUNT(*) FROM user_recent_items WHERE user_id = ?`), userID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func wantRecentIDs(t *testing.T, what string, got, want []string) {
	t.Helper()
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: got %v, want %v", what, got, want)
	}
}

func TestRecentItems_ListCarriesLabels(t *testing.T) {
	t.Parallel()
	f := newRecentFixture(t)
	item := createTestItem(t, f.s, f.ws.ID, f.coll.ID, "Labelled", "")
	at := recentT0.Add(123456789 * time.Nanosecond)
	f.record(t, f.user.ID, RecentItemView{item.ID, at})

	list, err := f.s.ListRecentItems(context.Background(), f.user.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %v", list, err)
	}
	want := RecentItem{ItemPlace: ItemPlace{item.ID, f.ws.ID, f.coll.ID}, Ref: item.Ref, Title: "Labelled",
		CollectionSlug: f.coll.Slug, CollectionName: f.coll.Name, Icon: f.coll.Icon, Fields: item.Fields, ViewedAt: at}
	if item.Ref == "" || list[0] != want {
		t.Fatalf("got %+v, want %+v", list[0], want)
	}
}

func TestRecentItems_OlderViewNeverMovesBack(t *testing.T) {
	t.Parallel()
	f := newRecentFixture(t)
	ids := f.items(t, 2)
	f.record(t, f.user.ID, RecentItemView{ids[0], recentT0}, RecentItemView{ids[1], recentT0.Add(-time.Minute)})
	f.record(t, f.user.ID, RecentItemView{ids[0], recentT0.Add(-time.Hour)})
	wantRecentIDs(t, "after an older view", f.listed(t, f.user.ID), ids)

	f.record(t, f.user.ID, RecentItemView{ids[1], recentT0.Add(time.Minute)})
	wantRecentIDs(t, "after a newer view", f.listed(t, f.user.ID), []string{ids[1], ids[0]})
}

func TestRecentItems_TrimsToFiftyPerUser(t *testing.T) {
	t.Parallel()
	f := newRecentFixture(t)
	other := createTestUser(t, f.s, "recent-other@example.test", "Other", "pw-test-12345")
	ids := f.items(t, RecentItemsCap+5)

	// The other user's rows are older and newer than everything the first user
	// views, so a trim that counts or deletes across users shows either way.
	f.record(t, other.ID, RecentItemView{ids[0], recentT0.Add(-24 * time.Hour)}, RecentItemView{ids[1], recentT0.Add(24 * time.Hour)})
	for start := 0; start < len(ids); start += RecentItemsCap {
		var batch []RecentItemView
		for i := start; i < min(start+RecentItemsCap, len(ids)); i++ {
			batch = append(batch, RecentItemView{ids[i], recentT0.Add(time.Duration(i) * time.Second)})
		}
		f.record(t, f.user.ID, batch...)
	}

	var want []string
	for i := len(ids) - 1; i >= 5; i-- {
		want = append(want, ids[i])
	}
	wantRecentIDs(t, "newest fifty", f.listed(t, f.user.ID), want)
	if n := f.stored(t, f.user.ID); n != RecentItemsCap {
		t.Errorf("stored rows = %d, want %d", n, RecentItemsCap)
	}
	wantRecentIDs(t, "other user", f.listed(t, other.ID), []string{ids[1], ids[0]})
}

// Two batches of fifty different items, held together just before their commits
// when nothing serializes them: each then trims a list that does not show the
// other's rows, and a hundred rows stay. With the user lock the second batch
// cannot reach its commit while the first is open, so the first gives up waiting.
func TestRecentItems_ConcurrentBatchesStayCapped(t *testing.T) {
	t.Parallel()
	f := newRecentFixture(t)
	ids := f.items(t, 2*RecentItemsCap)

	var mu sync.Mutex
	arrived := 0
	both := make(chan struct{})
	f.s.deadlockInjector = func(site string, attempt int) bool {
		if site != "record_recent_items" || attempt != 1 {
			return false
		}
		mu.Lock()
		arrived++
		if arrived == 2 {
			close(both)
		}
		mu.Unlock()
		select {
		case <-both:
		case <-time.After(750 * time.Millisecond):
		}
		return false
	}

	errs := make(chan error, 2)
	for b := 0; b < 2; b++ {
		var batch []RecentItemView
		for i := 0; i < RecentItemsCap; i++ {
			// Interleaved, so the newest fifty come from both batches.
			n := 2*i + b
			batch = append(batch, RecentItemView{ids[n], recentT0.Add(time.Duration(n) * time.Second)})
		}
		go func() { errs <- f.s.RecordRecentItems(f.user.ID, batch) }()
	}
	for b := 0; b < 2; b++ {
		if err := <-errs; err != nil {
			t.Errorf("batch: %v", err)
		}
	}
	if arrived != 2 {
		t.Fatalf("instrument: %d batches reached the commit hook, want 2", arrived)
	}
	if n := f.stored(t, f.user.ID); n != RecentItemsCap {
		t.Fatalf("stored rows = %d, want %d", n, RecentItemsCap)
	}
	var want []string
	for i := len(ids) - 1; i >= RecentItemsCap; i-- {
		want = append(want, ids[i])
	}
	wantRecentIDs(t, "newest fifty of both", f.listed(t, f.user.ID), want)
}

func TestRecentItems_DeadlockIsRetried(t *testing.T) {
	t.Parallel()
	f := newRecentFixture(t)
	ids := f.items(t, 1)
	f.s.deadlockInjector = func(site string, attempt int) bool { return site == "record_recent_items" && attempt == 1 }
	f.record(t, f.user.ID, RecentItemView{ids[0], recentT0})
	wantRecentIDs(t, "after one deadlock", f.listed(t, f.user.ID), ids)
}

func TestRecentItems_HidesArchivedItemAndCollection(t *testing.T) {
	t.Parallel()
	f := newRecentFixture(t)
	other := createTestCollection(t, f.s, f.ws.ID, "Ideas")
	kept := f.items(t, 1)[0]
	inOther := createTestItem(t, f.s, f.ws.ID, other.ID, "Idea", "").ID
	f.record(t, f.user.ID, RecentItemView{kept, recentT0.Add(time.Second)}, RecentItemView{inOther, recentT0})
	places := func() []string {
		t.Helper()
		ps, err := f.s.LiveItemPlaces(context.Background(), []string{kept, inOther, "no-such-item"})
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, p := range ps {
			ids = append(ids, p.ItemID)
		}
		sort.Strings(ids)
		return ids
	}
	all := []string{kept, inOther}
	sorted := append([]string(nil), all...)
	sort.Strings(sorted)
	wantRecentIDs(t, "all live", f.listed(t, f.user.ID), all)
	wantRecentIDs(t, "live places", places(), sorted)

	if err := f.s.DeleteItem(kept); err != nil {
		t.Fatal(err)
	}
	wantRecentIDs(t, "archived item", f.listed(t, f.user.ID), []string{inOther})
	wantRecentIDs(t, "archived item places", places(), []string{inOther})
	if _, err := f.s.RestoreItem(kept); err != nil {
		t.Fatal(err)
	}

	// Only the collection row is archived here, so the filter on it is what hides the item.
	if _, err := f.s.db.Exec(f.s.q(`UPDATE collections SET deleted_at = ? WHERE id = ?`), now(), other.ID); err != nil {
		t.Fatal(err)
	}
	wantRecentIDs(t, "archived collection", f.listed(t, f.user.ID), []string{kept})
	wantRecentIDs(t, "archived collection places", places(), []string{kept})
	if _, err := f.s.RestoreCollection(f.ws.ID, other.ID); err != nil {
		t.Fatal(err)
	}
	wantRecentIDs(t, "all restored", f.listed(t, f.user.ID), all)
}

func TestRecentItems_CascadesOnPurge(t *testing.T) {
	t.Parallel()
	f := newRecentFixture(t)
	ids := f.items(t, 2)
	f.record(t, f.user.ID, RecentItemView{ids[0], recentT0}, RecentItemView{ids[1], recentT0})
	if n := f.stored(t, f.user.ID); n != 2 {
		t.Fatalf("instrument: %d rows before the purge, want 2", n)
	}
	if err := f.s.DeleteWorkspace(f.ws.Slug); err != nil {
		t.Fatal(err)
	}
	if err := f.s.PurgeWorkspaceData(f.ws.ID); err != nil {
		t.Fatalf("purge: %v", err)
	}
	if n := f.stored(t, f.user.ID); n != 0 {
		t.Fatalf("rows after the purge = %d, want 0", n)
	}
}

func TestRecentItems_PurgedItemIsSkipped(t *testing.T) {
	t.Parallel()
	f := newRecentFixture(t)
	ids := f.items(t, 1)
	f.record(t, f.user.ID, RecentItemView{newID(), recentT0.Add(time.Second)}, RecentItemView{ids[0], recentT0})
	wantRecentIDs(t, "the rest of the batch", f.listed(t, f.user.ID), ids)
}

// The purge is uncommitted when the view is recorded, so the record sees the
// item and must wait for the outcome rather than fail its foreign key.
func TestRecentItems_PurgeInFlightIsSkipped(t *testing.T) {
	t.Parallel()
	f := newRecentFixture(t)
	if f.s.dialect.Driver() != DriverPostgres {
		t.Skip("SQLite serializes writers, so no purge can be in flight during the write")
	}
	ids := f.items(t, 2)
	tx, err := f.s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(f.s.q(`DELETE FROM items WHERE id = ?`), ids[0]); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- f.s.RecordRecentItems(f.user.ID, []RecentItemView{{ids[0], recentT0}, {ids[1], recentT0}})
	}()
	waitForLockWait(t, f.s, "user_recent_items", done)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("record beside a purge: %v", err)
	}
	wantRecentIDs(t, "the rest of the batch", f.listed(t, f.user.ID), ids[1:])
}

func TestRecentItems_UnknownUser(t *testing.T) {
	t.Parallel()
	f := newRecentFixture(t)
	err := f.s.RecordRecentItems(newID(), []RecentItemView{{f.items(t, 1)[0], recentT0}})
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("err = %v, want sql.ErrNoRows", err)
	}
}

func TestRecentItems_ClearIsPerUserAndIdempotent(t *testing.T) {
	t.Parallel()
	f := newRecentFixture(t)
	other := createTestUser(t, f.s, "recent-other@example.test", "Other", "pw-test-12345")
	ids := f.items(t, 1)
	f.record(t, f.user.ID, RecentItemView{ids[0], recentT0})
	f.record(t, other.ID, RecentItemView{ids[0], recentT0})
	for i := 0; i < 2; i++ {
		if err := f.s.ClearRecentItems(f.user.ID); err != nil {
			t.Fatalf("clear %d: %v", i, err)
		}
		wantRecentIDs(t, "cleared", f.listed(t, f.user.ID), nil)
	}
	wantRecentIDs(t, "other user", f.listed(t, other.ID), ids)
}
