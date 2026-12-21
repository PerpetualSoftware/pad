package store

import (
	"context"
	"math"
	"slices"
	"sync"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func setCollectionSettingsRaw(t *testing.T, s *Store, colID, raw string) {
	t.Helper()
	if _, err := s.db.Exec(s.q(`UPDATE collections SET settings = ? WHERE id = ?`), raw, colID); err != nil {
		t.Fatalf("update collection settings: %v", err)
	}
}

func setCollectionNewItemsBottom(t *testing.T, s *Store, colID string) {
	t.Helper()
	setCollectionSettingsRaw(t, s, colID, `{"new_items":"bottom"}`)
}

func TestNewItemBottom_NeverDraggedLane(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Bottom Never Dragged")
	col := createTestCollection(t, s, ws.ID, "Tasks")
	setCollectionNewItemsBottom(t, s, col.ID)

	// Empty collection: first bottom item lands at 1.
	first := createTestItem(t, s, ws.ID, col.ID, "first", "")
	if got := sortOrderOf(t, s, first.ID); got != 1 {
		t.Errorf("empty collection sort_order = %d, want 1", got)
	}

	// Reset all existing items to 0 to simulate a never-dragged lane.
	col2 := createTestCollection(t, s, ws.ID, "Bugs")
	setCollectionNewItemsBottom(t, s, col2.ID)
	for _, n := range []string{"a", "b", "c"} {
		it := createTestItem(t, s, ws.ID, col2.ID, n, "")
		setSortOrder(t, s, it.ID, 0)
	}
	fresh := createTestItem(t, s, ws.ID, col2.ID, "fresh", "")
	if got := sortOrderOf(t, s, fresh.ID); got != 1 {
		t.Errorf("never-dragged lane sort_order = %d, want 1", got)
	}
	items := listManual(t, s, ws.ID, col2.Slug)
	if len(items) != 4 || items[len(items)-1].ID != fresh.ID {
		t.Fatalf("new item is not last: %v", titles(items))
	}
}

func TestNewItemBottom_DraggedLane(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Bottom Dragged")
	col := createTestCollection(t, s, ws.ID, "Tasks")
	setCollectionNewItemsBottom(t, s, col.ID)

	a := createTestItem(t, s, ws.ID, col.ID, "a", "")
	b := createTestItem(t, s, ws.ID, col.ID, "b", "")
	c := createTestItem(t, s, ws.ID, col.ID, "c", "")
	setSortOrder(t, s, a.ID, -5)
	setSortOrder(t, s, b.ID, 2)
	setSortOrder(t, s, c.ID, 7)

	fresh := createTestItem(t, s, ws.ID, col.ID, "fresh", "")
	if got := sortOrderOf(t, s, fresh.ID); got != 8 {
		t.Errorf("sort_order = %d, want 8", got)
	}
	items := listManual(t, s, ws.ID, col.Slug)
	if got := titles(items); !slices.Equal(got, []string{"a", "b", "c", "fresh"}) {
		t.Fatalf("manual order = %v, want [a b c fresh]", got)
	}
}

func TestNewItemBottom_ChildStillAppends(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Bottom Children")
	col := createTestCollection(t, s, ws.ID, "Tasks")
	setCollectionNewItemsBottom(t, s, col.ID)

	parent, kids3 := tiedChildren(t, s, ws.ID, col.ID, "c1", "c2", "fresh")
	fresh := kids3[2]
	if got := sortOrderOf(t, s, fresh.ID); got != 0 {
		t.Errorf("child sort_order = %d, want 0", got)
	}
	kids, err := s.getChildItems(s.db, parent.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(kids) != 3 || kids[2].ID != fresh.ID {
		t.Errorf("getChildItems: new child not last: %v", titles(kids))
	}

	// Children with large sort_order must not inflate the parentless MAX.
	col2 := createTestCollection(t, s, ws.ID, "Bugs")
	setCollectionNewItemsBottom(t, s, col2.ID)
	p2 := createTestItem(t, s, ws.ID, col2.ID, "parent", "")
	setSortOrder(t, s, p2.ID, 4)
	kid := createChild(t, s, ws.ID, col2.ID, p2.ID, "kid")
	setSortOrder(t, s, kid.ID, 500)
	topLevel := createTestItem(t, s, ws.ID, col2.ID, "top-level", "")
	if got := sortOrderOf(t, s, topLevel.ID); got != 5 {
		t.Errorf("parentless sort_order = %d, want parentless max + 1 = 5", got)
	}
}

func TestNewItemBottom_ClampsAtTheIntegerCeiling(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Bottom Ceiling")
	col := createTestCollection(t, s, ws.ID, "Tasks")
	setCollectionNewItemsBottom(t, s, col.ID)

	it := createTestItem(t, s, ws.ID, col.ID, "ceiling", "")
	setSortOrder(t, s, it.ID, math.MaxInt32)

	fresh, err := s.CreateItem(ws.ID, col.ID, models.ItemCreate{Title: "fresh", Fields: `{"status":"open"}`})
	if err != nil {
		t.Fatalf("create at ceiling: %v", err)
	}
	if got := sortOrderOf(t, s, fresh.ID); got != math.MaxInt32 {
		t.Errorf("sort_order = %d, want ceiling %d", got, math.MaxInt32)
	}
}

func TestNewItemBottom_FencedCreate(t *testing.T) {
	t.Parallel()
	f := newFenceFixture(t)
	setCollectionNewItemsBottom(t, f.s, f.companion.ID)
	u := createTestUser(t, f.s, "fence-bottom@example.com", "Fence Bottom", "pw-123456789")
	old := createTestItem(t, f.s, f.ws.ID, f.companion.ID, "old", "")
	setSortOrder(t, f.s, old.ID, 3)

	ftx, err := f.s.BeginFenced(context.Background(), f.spec())
	if err != nil {
		t.Fatal(err)
	}
	defer ftx.Rollback()
	it, err := ftx.CreateItem(FencedItemCreate{
		CollectionID: f.companion.ID,
		Title:        "app",
		Fields:       "{}",
		Actor:        FencedActor{Kind: "user", UserID: u.ID},
	})
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := ftx.tx.QueryRow(f.s.q(`SELECT sort_order FROM items WHERE id = ?`), it.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 4 {
		t.Errorf("fenced create sort_order = %d, want 4", n)
	}
}

func TestNewItemBottom_AppendIgnoresSetting(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Bottom Append")
	col := createTestCollection(t, s, ws.ID, "Tasks")
	setCollectionNewItemsBottom(t, s, col.ID)

	existing := createTestItem(t, s, ws.ID, col.ID, "existing", "")
	setSortOrder(t, s, existing.ID, 10)

	seeded, err := s.CreateItem(ws.ID, col.ID, models.ItemCreate{
		Title:  "seeded",
		Fields: `{"status":"open"}`,
		Append: true,
	})
	if err != nil {
		t.Fatalf("append create: %v", err)
	}
	if got := sortOrderOf(t, s, seeded.ID); got != 0 {
		t.Errorf("append sort_order = %d, want 0", got)
	}
}

func TestNewItemBottom_CrossWorkspaceCopy(t *testing.T) {
	t.Parallel()
	f := newCopyFixture(t)
	setCollectionNewItemsBottom(t, f.s, f.colB.ID)

	for _, n := range []string{"x", "y"} {
		it := createTestItem(t, f.s, f.wsB.ID, f.colB.ID, n, "")
		setSortOrder(t, f.s, it.ID, 3)
	}
	src := createTestItem(t, f.s, f.wsA.ID, f.colA.ID, "src", "")
	req := f.req()
	req.SourceItemID = src.ID
	res := f.copy(t, req)
	if got := sortOrderOf(t, f.s, res.Item.ID); got != 4 {
		t.Errorf("copy sort_order = %d, want destination max + 1 = 4", got)
	}
	items := listManual(t, f.s, f.wsB.ID, f.colB.Slug)
	if len(items) != 3 || items[len(items)-1].ID != res.Item.ID {
		t.Errorf("copy is not last: %v", titles(items))
	}
}

func TestNewItemBottom_BadStoredValueIsTop(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Bottom Bad Value")
	col := createTestCollection(t, s, ws.ID, "Tasks")
	setCollectionSettingsRaw(t, s, col.ID, `{"new_items":5,"layout":"balanced"}`)

	seed := createTestItem(t, s, ws.ID, col.ID, "seed", "")
	setSortOrder(t, s, seed.ID, 4)

	fresh := createTestItem(t, s, ws.ID, col.ID, "fresh", "")
	if got := sortOrderOf(t, s, fresh.ID); got != 3 {
		t.Errorf("sort_order with bad stored setting = %d, want MIN - 1 = 3", got)
	}
}

func TestNewItemBottom_ConcurrentCreates(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Bottom Concurrent")
	col := createTestCollection(t, s, ws.ID, "Tasks")
	setCollectionNewItemsBottom(t, s, col.ID)

	seed := createTestItem(t, s, ws.ID, col.ID, "seed", "")
	setSortOrder(t, s, seed.ID, 0)

	var wg sync.WaitGroup
	ids := make([]string, 2)
	errs := make([]error, 2)
	for i := range ids {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			it, err := s.CreateItem(ws.ID, col.ID, models.ItemCreate{Title: "c", Fields: `{"status":"open"}`})
			errs[i] = err
			if it != nil {
				ids[i] = it.ID
			}
		}(i)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatalf("concurrent create: %v", err)
		}
	}
	a, b := sortOrderOf(t, s, ids[0]), sortOrderOf(t, s, ids[1])
	if a == b {
		t.Errorf("both creates took sort_order %d; want distinct", a)
	}
	if a <= 0 || b <= 0 {
		t.Errorf("sort_orders %d, %d must both be above the old maximum 0", a, b)
	}
}
