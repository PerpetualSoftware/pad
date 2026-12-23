package store

import (
	"fmt"
	"math"
	"slices"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/collections"
	"github.com/PerpetualSoftware/pad/internal/models"
)

// BUG-5295: a created collection takes the position after the workspace's last
// live one, so a seeded workspace lists its collections in the order its
// template declares.

func bug5295List(t *testing.T, s *Store, workspaceID string) (slugs []string, orders []int) {
	t.Helper()
	colls, err := s.ListCollections(workspaceID)
	if err != nil {
		t.Fatalf("ListCollections: %v", err)
	}
	for _, c := range colls {
		slugs = append(slugs, c.Slug)
		orders = append(orders, c.SortOrder)
	}
	return slugs, orders
}

func bug5295Create(t *testing.T, s *Store, workspaceID, name string) *models.Collection {
	t.Helper()
	c, err := s.CreateCollection(workspaceID, models.CollectionCreate{Name: name})
	if err != nil {
		t.Fatalf("CreateCollection(%s): %v", name, err)
	}
	return c
}

func TestBUG5295_SeededCollectionsKeepTemplateOrder(t *testing.T) {
	type seedCase struct {
		name string
		defs []collections.DefaultCollection
	}
	cases := []seedCase{{"", collections.Defaults()}}
	for _, tmpl := range collections.ListAllTemplates() {
		cases = append(cases, seedCase{tmpl.Name, tmpl.Collections})
	}
	if len(cases) < 2 {
		t.Fatal("no templates to check")
	}

	for _, tc := range cases {
		t.Run(fmt.Sprintf("template=%q", tc.name), func(t *testing.T) {
			s := testStore(t)
			ws := createTestWorkspace(t, s, "Seeded")
			if err := s.SeedCollectionsFromTemplate(ws.ID, tc.name); err != nil {
				t.Fatalf("SeedCollectionsFromTemplate: %v", err)
			}

			declared := slices.Clone(tc.defs)
			slices.SortStableFunc(declared, func(a, b collections.DefaultCollection) int {
				return a.SortOrder - b.SortOrder
			})
			var want []string
			for _, d := range declared {
				want = append(want, d.Slug)
			}

			got, orders := bug5295List(t, s, ws.ID)
			if !slices.Equal(got, want) {
				t.Errorf("listed order = %v, want the declared order %v", got, want)
			}
			for i := 1; i < len(orders); i++ {
				if orders[i] <= orders[i-1] {
					t.Errorf("sort_order values = %v, want strictly increasing", orders)
					break
				}
			}
		})
	}
}

func TestBUG5295_CreatedCollectionIsListedLast(t *testing.T) {
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Append")
	if err := s.SeedCollectionsFromTemplate(ws.ID, "startup"); err != nil {
		t.Fatalf("SeedCollectionsFromTemplate: %v", err)
	}
	seeded, _ := bug5295List(t, s, ws.ID)

	// Names that sort first, so the name tie-break cannot put them last.
	bug5295Create(t, s, ws.ID, "Aardvarks")
	got, orders := bug5295List(t, s, ws.ID)
	if want := append(slices.Clone(seeded), "aardvarks"); !slices.Equal(got, want) {
		t.Fatalf("after a create: listed %v (sort_order %v), want %v", got, orders, want)
	}

	// Reverse the whole list, with gaps between the positions.
	reversed := slices.Clone(got)
	slices.Reverse(reversed)
	for i, slug := range reversed {
		c, err := s.GetCollectionBySlug(ws.ID, slug)
		if err != nil || c == nil {
			t.Fatalf("GetCollectionBySlug(%s) = %v, %v", slug, c, err)
		}
		order := i * 10
		if _, err := s.UpdateCollection(c.ID, models.CollectionUpdate{SortOrder: &order}); err != nil {
			t.Fatalf("UpdateCollection(%s): %v", slug, err)
		}
	}
	bug5295Create(t, s, ws.ID, "Aalto")
	got, orders = bug5295List(t, s, ws.ID)
	if want := append(reversed, "aalto"); !slices.Equal(got, want) {
		t.Errorf("after a reorder and a create: listed %v (sort_order %v), want %v", got, orders, want)
	}
}

func TestBUG5295_PositionsArePerWorkspace(t *testing.T) {
	s := testStore(t)
	first := createTestWorkspace(t, s, "First")
	second := createTestWorkspace(t, s, "Second")
	for _, name := range []string{"One", "Two", "Three"} {
		bug5295Create(t, s, first.ID, name)
	}
	if _, orders := bug5295List(t, s, first.ID); !slices.Equal(orders, []int{0, 1, 2}) {
		t.Errorf("first workspace sort_order = %v, want [0 1 2]", orders)
	}
	if c := bug5295Create(t, s, second.ID, "Other"); c.SortOrder != 0 {
		t.Errorf("first collection of the second workspace has sort_order %d, want 0", c.SortOrder)
	}
}

func TestBUG5295_CreateAfterDeletingTheLastCollection(t *testing.T) {
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Deleted Last")
	bug5295Create(t, s, ws.ID, "Zeta")
	bug5295Create(t, s, ws.ID, "Yankee")
	last := bug5295Create(t, s, ws.ID, "Xray")
	if err := s.DeleteCollection(last.ID, ""); err != nil {
		t.Fatalf("DeleteCollection: %v", err)
	}
	bug5295Create(t, s, ws.ID, "Whiskey")
	bug5295Create(t, s, ws.ID, "Victor")

	got, orders := bug5295List(t, s, ws.ID)
	if want := []string{"zeta", "yankee", "whiskey", "victor"}; !slices.Equal(got, want) {
		t.Errorf("listed %v, want %v", got, want)
	}
	if want := []int{0, 1, 2, 3}; !slices.Equal(orders, want) {
		t.Errorf("sort_order values = %v, want %v", orders, want)
	}
}

// An update accepts any position, and sort_order is a 32-bit integer on
// Postgres, so the position after the highest one must not overflow it.
func TestBUG5295_CreateAfterTheHighestPosition(t *testing.T) {
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Ceiling")
	first := bug5295Create(t, s, ws.ID, "First")
	ceiling := math.MaxInt32
	if _, err := s.UpdateCollection(first.ID, models.CollectionUpdate{SortOrder: &ceiling}); err != nil {
		t.Fatalf("UpdateCollection: %v", err)
	}
	if c := bug5295Create(t, s, ws.ID, "Second"); c.SortOrder != ceiling {
		t.Errorf("sort_order = %d, want it held at %d", c.SortOrder, ceiling)
	}
}

func TestBUG5295_TiedCollectionsAreListedByName(t *testing.T) {
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Tied")
	for _, name := range []string{"Golf", "Foxtrot", "Echo", "Delta", "Charlie", "Bravo", "Alpha", "Alpha"} {
		bug5295Create(t, s, ws.ID, name)
	}
	if _, err := s.db.Exec(s.q(`UPDATE collections SET sort_order = 0, created_at = ? WHERE workspace_id = ?`),
		"2026-01-01T00:00:00Z", ws.ID); err != nil {
		t.Fatalf("tie the collections: %v", err)
	}

	// Two share a name; the slug, unique in a workspace, decides between them.
	want := []string{"alpha", "alpha-2", "bravo", "charlie", "delta", "echo", "foxtrot", "golf"}
	for call := 1; call <= 3; call++ {
		if got, _ := bug5295List(t, s, ws.ID); !slices.Equal(got, want) {
			t.Errorf("ListCollections call %d = %v, want %v", call, got, want)
		}
		traited, err := s.ListTraitedCollections(ws.ID)
		if err != nil {
			t.Fatalf("ListTraitedCollections: %v", err)
		}
		var got []string
		for _, c := range traited {
			got = append(got, c.Slug)
		}
		if !slices.Equal(got, want) {
			t.Errorf("ListTraitedCollections call %d = %v, want %v", call, got, want)
		}
	}
}
