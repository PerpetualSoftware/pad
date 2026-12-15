package store

import (
	"slices"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func TestGrantHolderIDsIncludeArchivedResources(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	owner := createTestUser(t, s, "owner@example.com", "Owner", "password123")
	direct := createTestUser(t, s, "direct@example.com", "Direct", "password123")
	nested := createTestUser(t, s, "nested@example.com", "Nested", "password123")
	both := createTestUser(t, s, "both@example.com", "Both", "password123")
	ws := createTestWorkspace(t, s, "Shared")
	coll := createTestCollection(t, s, ws.ID, "Research")
	item := createTestItem(t, s, ws.ID, coll.ID, "Article", "")
	for _, id := range []string{direct.ID, both.ID} {
		if _, err := s.CreateCollectionGrant(ws.ID, coll.ID, id, "view", owner.ID); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{nested.ID, both.ID} {
		if _, err := s.CreateItemGrant(ws.ID, item.ID, id, "view", owner.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DeleteItem(item.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteCollection(coll.ID, ""); err != nil {
		t.Fatal(err)
	}

	check := func(got []string, err error, want ...string) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("grant holders = %v, want %v", got, want)
		}
	}
	ids, err := s.ListGrantHolderIDsForItem(item.ID)
	check(ids, err, nested.ID, both.ID)
	ids, err = s.ListGrantHolderIDsForCollection(coll.ID)
	check(ids, err, direct.ID, nested.ID, both.ID)
}

// TestResolveUserPermission_GrantsDoNotCrossWorkspaces pins PLAN-2391 DR-5.
//
// A guest holds grants in workspace B only. Resolving with workspace A's ID
// while passing B's item/collection ID — the shape a caller produces when it
// trusts a resource ID that was never verified to belong to the request's
// workspace — must resolve to no permission at all. Before the fix the item
// and collection grant lookups matched on the resource ID alone, so B's grant
// answered for a request scoped to A.
//
// The positive half of each assertion (same grant, correct workspace) is what
// keeps the added predicate from being a silent lockout of legitimate guests.
func TestResolveUserPermission_GrantsDoNotCrossWorkspaces(t *testing.T) {
	t.Parallel()
	s := testStore(t)

	owner := createTestUser(t, s, "owner@example.com", "Owner", "password123")
	guest := createTestUser(t, s, "guest@example.com", "Guest", "password123")

	wsA, err := s.CreateWorkspace(models.WorkspaceCreate{Name: "Workspace A", OwnerID: owner.ID})
	if err != nil {
		t.Fatalf("create workspace A: %v", err)
	}
	wsB, err := s.CreateWorkspace(models.WorkspaceCreate{Name: "Workspace B", OwnerID: owner.ID})
	if err != nil {
		t.Fatalf("create workspace B: %v", err)
	}

	collB := createTestCollection(t, s, wsB.ID, "Tasks")
	itemB := createTestItem(t, s, wsB.ID, collB.ID, "Secret B Item", "")

	if _, err := s.CreateItemGrant(wsB.ID, itemB.ID, guest.ID, "edit", owner.ID); err != nil {
		t.Fatalf("create item grant: %v", err)
	}

	// Item grant, wrong workspace → denied.
	perm, err := s.ResolveUserPermission(wsA.ID, guest.ID, itemB.ID, "")
	if err != nil {
		t.Fatalf("resolve (foreign workspace, item grant): %v", err)
	}
	if perm != "" {
		t.Fatalf("item grant in workspace B resolved for a request scoped to workspace A: got %q, want \"\"", perm)
	}

	// Item grant, own workspace → still works.
	perm, err = s.ResolveUserPermission(wsB.ID, guest.ID, itemB.ID, "")
	if err != nil {
		t.Fatalf("resolve (own workspace, item grant): %v", err)
	}
	if perm != "edit" {
		t.Fatalf("item grant did not resolve in its own workspace: got %q, want \"edit\"", perm)
	}

	// Same boundary for the collection grant lookup.
	if _, err := s.CreateCollectionGrant(wsB.ID, collB.ID, guest.ID, "view", owner.ID); err != nil {
		t.Fatalf("create collection grant: %v", err)
	}

	perm, err = s.ResolveUserPermission(wsA.ID, guest.ID, "", collB.ID)
	if err != nil {
		t.Fatalf("resolve (foreign workspace, collection grant): %v", err)
	}
	if perm != "" {
		t.Fatalf("collection grant in workspace B resolved for a request scoped to workspace A: got %q, want \"\"", perm)
	}

	perm, err = s.ResolveUserPermission(wsB.ID, guest.ID, "", collB.ID)
	if err != nil {
		t.Fatalf("resolve (own workspace, collection grant): %v", err)
	}
	if perm != "view" {
		t.Fatalf("collection grant did not resolve in its own workspace: got %q, want \"view\"", perm)
	}
}
