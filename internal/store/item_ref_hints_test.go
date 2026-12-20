package store

import (
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func createRefHintUser(t *testing.T, s *Store, email, username string) *models.User {
	t.Helper()
	u, err := s.CreateUser(models.UserCreate{
		Email:    email,
		Name:     username,
		Username: username,
		Password: "pw-test-12345",
	})
	if err != nil {
		t.Fatalf("CreateUser(%s): %v", email, err)
	}
	return u
}

func createMemberWorkspaceWithTask(t *testing.T, s *Store, name, ownerID string, members []string, prefix string) (*models.Workspace, *models.Collection, *models.Item) {
	t.Helper()
	ws, err := s.CreateWorkspace(models.WorkspaceCreate{
		Name:    name,
		OwnerID: ownerID,
	})
	if err != nil {
		t.Fatalf("CreateWorkspace(%s): %v", name, err)
	}
	if err := s.AddWorkspaceMember(ws.ID, ownerID, "owner"); err != nil {
		t.Fatalf("AddWorkspaceMember(owner, %s): %v", name, err)
	}
	for _, uid := range members {
		if err := s.AddWorkspaceMember(ws.ID, uid, "viewer"); err != nil {
			t.Fatalf("AddWorkspaceMember(%s, %s): %v", uid, name, err)
		}
	}
	coll, err := s.CreateCollection(ws.ID, models.CollectionCreate{
		Name:   "Tasks",
		Prefix: prefix,
	})
	if err != nil {
		t.Fatalf("CreateCollection(%s): %v", name, err)
	}
	item, err := s.CreateItem(ws.ID, coll.ID, models.ItemCreate{
		Title: "Item one",
	})
	if err != nil {
		t.Fatalf("CreateItem(%s): %v", name, err)
	}
	return ws, coll, item
}

func TestFindMemberItemRefCandidates(t *testing.T) {
	t.Parallel()
	s := testStore(t)

	owner := createRefHintUser(t, s, "refcand-owner@example.com", "refcandowner")
	caller := createRefHintUser(t, s, "refcand-caller@example.com", "refcandcaller")

	wsCurrent, _, _ := createMemberWorkspaceWithTask(t, s, "Alpha Current", owner.ID, []string{caller.ID}, "TASK")
	wsZulu, _, itemZulu := createMemberWorkspaceWithTask(t, s, "Zulu Target", owner.ID, []string{caller.ID}, "TASK")
	wsBravo, _, itemBravo := createMemberWorkspaceWithTask(t, s, "Bravo Target", owner.ID, []string{caller.ID}, "TASK")
	wsCharlie, _, itemCharlie := createMemberWorkspaceWithTask(t, s, "Charlie Target", owner.ID, []string{caller.ID}, "TASK")
	// Workspace where caller is NOT a member.
	_, _, _ = createMemberWorkspaceWithTask(t, s, "Delta Secret", owner.ID, nil, "TASK")

	// Finds items in member workspaces, excludes current and non-member workspaces,
	// matches prefix case-insensitively, and orders by workspace slug ascending.
	got, err := s.FindMemberItemRefCandidates(caller.ID, wsCurrent.ID, "task", *itemBravo.ItemNumber, 5)
	if err != nil {
		t.Fatalf("FindMemberItemRefCandidates: %v", err)
	}
	want := []ItemRefCandidate{
		{WorkspaceID: wsBravo.ID, WorkspaceSlug: wsBravo.Slug, ItemID: itemBravo.ID},
		{WorkspaceID: wsCharlie.ID, WorkspaceSlug: wsCharlie.Slug, ItemID: itemCharlie.ID},
		{WorkspaceID: wsZulu.ID, WorkspaceSlug: wsZulu.Slug, ItemID: itemZulu.ID},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d candidates (%+v), want %d (%+v)", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("candidate[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}

	// Honors the limit.
	limited, err := s.FindMemberItemRefCandidates(caller.ID, wsCurrent.ID, "TASK", *itemBravo.ItemNumber, 2)
	if err != nil {
		t.Fatalf("FindMemberItemRefCandidates(limit=2): %v", err)
	}
	if len(limited) != 2 {
		t.Fatalf("got %d limited candidates, want 2: %+v", len(limited), limited)
	}
	if limited[0] != want[0] || limited[1] != want[1] {
		t.Errorf("limited candidates = %+v, want %+v", limited, want[:2])
	}
}

func TestFindMemberItemRefCandidatesSoftDeleted(t *testing.T) {
	t.Parallel()

	t.Run("soft-deleted item", func(t *testing.T) {
		t.Parallel()
		s := testStore(t)
		owner := createRefHintUser(t, s, "sd-item-owner@example.com", "sditemowner")
		caller := createRefHintUser(t, s, "sd-item-caller@example.com", "sditemcaller")
		wsCurrent, _, _ := createMemberWorkspaceWithTask(t, s, "Current", owner.ID, []string{caller.ID}, "BUG")
		_, _, itemB := createMemberWorkspaceWithTask(t, s, "Target", owner.ID, []string{caller.ID}, "TASK")

		if err := s.DeleteItem(itemB.ID); err != nil {
			t.Fatalf("DeleteItem: %v", err)
		}
		got, err := s.FindMemberItemRefCandidates(caller.ID, wsCurrent.ID, "TASK", *itemB.ItemNumber, 5)
		if err != nil {
			t.Fatalf("FindMemberItemRefCandidates: %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("expected 0 candidates for soft-deleted item, got %+v", got)
		}
	})

	t.Run("soft-deleted collection", func(t *testing.T) {
		t.Parallel()
		s := testStore(t)
		owner := createRefHintUser(t, s, "sd-coll-owner@example.com", "sdcollowner")
		caller := createRefHintUser(t, s, "sd-coll-caller@example.com", "sdcollcaller")
		wsCurrent, _, _ := createMemberWorkspaceWithTask(t, s, "Current", owner.ID, []string{caller.ID}, "BUG")
		_, collB, itemB := createMemberWorkspaceWithTask(t, s, "Target", owner.ID, []string{caller.ID}, "TASK")

		if err := s.DeleteCollection(collB.ID, ""); err != nil {
			t.Fatalf("DeleteCollection: %v", err)
		}
		got, err := s.FindMemberItemRefCandidates(caller.ID, wsCurrent.ID, "TASK", *itemB.ItemNumber, 5)
		if err != nil {
			t.Fatalf("FindMemberItemRefCandidates: %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("expected 0 candidates for archived collection, got %+v", got)
		}
	})

	t.Run("soft-deleted workspace", func(t *testing.T) {
		t.Parallel()
		s := testStore(t)
		owner := createRefHintUser(t, s, "sd-ws-owner@example.com", "sdwsowner")
		caller := createRefHintUser(t, s, "sd-ws-caller@example.com", "sdwscaller")
		wsCurrent, _, _ := createMemberWorkspaceWithTask(t, s, "Current", owner.ID, []string{caller.ID}, "BUG")
		wsTarget, _, itemB := createMemberWorkspaceWithTask(t, s, "Target", owner.ID, []string{caller.ID}, "TASK")

		if err := s.DeleteWorkspace(wsTarget.Slug); err != nil {
			t.Fatalf("DeleteWorkspace: %v", err)
		}
		got, err := s.FindMemberItemRefCandidates(caller.ID, wsCurrent.ID, "TASK", *itemB.ItemNumber, 5)
		if err != nil {
			t.Fatalf("FindMemberItemRefCandidates: %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("expected 0 candidates for soft-deleted workspace, got %+v", got)
		}
	})
}
