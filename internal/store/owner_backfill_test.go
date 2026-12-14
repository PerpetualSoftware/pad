package store

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func TestOwnerBackfill_OpenDBAssignsNoAdmin(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "backfill.db")
	s1, err := New(dbPath)
	if err != nil {
		t.Fatalf("open initial store: %v", err)
	}

	admin, err := s1.CreateUser(models.UserCreate{
		Email: "bf-admin@example.test", Name: "BF Admin", Password: "correct-horse-battery-staple", Role: "admin",
	})
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	member := createTestUser(t, s1, "bf-member@example.test", "BF Member", "correct-horse-battery-staple")

	wsOrphan, err := s1.CreateWorkspace(models.WorkspaceCreate{Name: "Orphan WS"})
	if err != nil {
		t.Fatalf("create orphan ws: %v", err)
	}
	wsWithMember, err := s1.CreateWorkspace(models.WorkspaceCreate{Name: "Member WS"})
	if err != nil {
		t.Fatalf("create member ws: %v", err)
	}
	if err := s1.AddWorkspaceMember(wsWithMember.ID, member.ID, "editor"); err != nil {
		t.Fatalf("add member: %v", err)
	}
	// Clear owner_id on both workspaces before re-opening.
	if _, err := s1.db.Exec(s1.q(`UPDATE workspaces SET owner_id = NULL WHERE id IN (?, ?)`), wsOrphan.ID, wsWithMember.ID); err != nil {
		t.Fatalf("clear owner_id: %v", err)
	}
	if err := s1.Close(); err != nil {
		t.Fatalf("close s1: %v", err)
	}

	// Re-open the database: must backfill wsWithMember from its existing member,
	// and must assign NO admin to wsOrphan.
	s2, err := New(dbPath)
	if err != nil {
		t.Fatalf("re-open store: %v", err)
	}
	defer s2.Close()

	var withMemberOwner sql.NullString
	if err := s2.db.QueryRow(s2.q(`SELECT owner_id FROM workspaces WHERE id = ?`), wsWithMember.ID).Scan(&withMemberOwner); err != nil {
		t.Fatalf("read wsWithMember owner_id: %v", err)
	}
	if withMemberOwner.String != member.ID {
		t.Errorf("wsWithMember owner_id = %q, want %q", withMemberOwner.String, member.ID)
	}

	var orphanOwner sql.NullString
	if err := s2.db.QueryRow(s2.q(`SELECT owner_id FROM workspaces WHERE id = ?`), wsOrphan.ID).Scan(&orphanOwner); err != nil {
		t.Fatalf("read wsOrphan owner_id: %v", err)
	}
	if orphanOwner.String != "" {
		t.Errorf("re-opening DB assigned owner_id %q to orphan workspace (admin=%q), want empty", orphanOwner.String, admin.ID)
	}
	var orphanMembers int
	if err := s2.db.QueryRow(s2.q(`SELECT COUNT(*) FROM workspace_members WHERE workspace_id = ?`), wsOrphan.ID).Scan(&orphanMembers); err != nil {
		t.Fatalf("count orphan members: %v", err)
	}
	if orphanMembers != 0 {
		t.Errorf("re-opening DB added %d member(s) to orphan workspace, want 0", orphanMembers)
	}
}

func TestOwnerBackfill_AdminFallbackSkipsDisabledAdmin(t *testing.T) {
	t.Parallel()
	s := testStore(t)

	// Create two admins: disable the earlier one, keep the second active.
	admin1, err := s.CreateUser(models.UserCreate{
		Email: "bf-admin1@example.test", Name: "Disabled Admin", Password: "correct-horse-battery-staple", Role: "admin",
	})
	if err != nil {
		t.Fatalf("create admin1: %v", err)
	}
	admin2, err := s.CreateUser(models.UserCreate{
		Email: "bf-admin2@example.test", Name: "Active Admin", Password: "correct-horse-battery-staple", Role: "admin",
	})
	if err != nil {
		t.Fatalf("create admin2: %v", err)
	}
	// Make admin1 strictly older than admin2, then disable admin1.
	if _, err := s.db.Exec(s.q(`UPDATE users SET created_at = '2020-01-01T00:00:00Z' WHERE id = ?`), admin1.ID); err != nil {
		t.Fatalf("backdate admin1: %v", err)
	}
	if err := s.DisableUserAndRevokeAccess(admin1.ID); err != nil {
		t.Fatalf("disable admin1: %v", err)
	}

	// Create two orphaned workspaces: one with no members, one with a bot member only.
	wsNoMembers, err := s.CreateWorkspace(models.WorkspaceCreate{Name: "No Members WS"})
	if err != nil {
		t.Fatalf("create wsNoMembers: %v", err)
	}
	wsNoOwner, err := s.CreateWorkspace(models.WorkspaceCreate{Name: "No Owner WS"})
	if err != nil {
		t.Fatalf("create wsNoOwner: %v", err)
	}
	bot, err := s.CreateUser(models.UserCreate{
		Email: "bf-bot@example.test", Name: "Bot", Password: "correct-horse-battery-staple", Role: "member",
	})
	if err != nil {
		t.Fatalf("create bot: %v", err)
	}
	if err := s.AddWorkspaceMember(wsNoOwner.ID, bot.ID, "editor"); err != nil {
		t.Fatalf("add bot: %v", err)
	}
	if _, err := s.db.Exec(s.q(`UPDATE users SET kind = ? WHERE id = ?`), models.UserKindApp, bot.ID); err != nil {
		t.Fatalf("make bot an app user: %v", err)
	}
	if _, err := s.db.Exec(s.q(`UPDATE workspaces SET owner_id = NULL WHERE id IN (?, ?)`), wsNoMembers.ID, wsNoOwner.ID); err != nil {
		t.Fatalf("clear owner_id: %v", err)
	}

	// FindOwnerlessWorkspaces lists both.
	ids, err := s.FindOwnerlessWorkspaces()
	if err != nil {
		t.Fatalf("FindOwnerlessWorkspaces: %v", err)
	}
	if len(ids) != 2 {
		t.Fatalf("FindOwnerlessWorkspaces = %v, want 2 workspaces", ids)
	}

	// Running BackfillWorkspaceOwnersToAdmin assigns admin2 (NOT disabled admin1).
	if err := s.BackfillWorkspaceOwnersToAdmin(); err != nil {
		t.Fatalf("BackfillWorkspaceOwnersToAdmin: %v", err)
	}
	for _, wsID := range []string{wsNoMembers.ID, wsNoOwner.ID} {
		var ownerID sql.NullString
		if err := s.db.QueryRow(s.q(`SELECT owner_id FROM workspaces WHERE id = ?`), wsID).Scan(&ownerID); err != nil {
			t.Fatalf("read owner_id for %s: %v", wsID, err)
		}
		if ownerID.String != admin2.ID {
			t.Errorf("workspace %s owner_id = %q, want active admin %q (disabled=%q)", wsID, ownerID.String, admin2.ID, admin1.ID)
		}
		m, err := s.GetWorkspaceMember(wsID, admin2.ID)
		if err != nil || m == nil || m.Role != "owner" {
			t.Errorf("workspace %s active admin member = %+v (err=%v), want owner", wsID, m, err)
		}
		mDisabled, err := s.GetWorkspaceMember(wsID, admin1.ID)
		if err != nil || mDisabled != nil {
			t.Errorf("workspace %s must not assign disabled admin: member=%+v err=%v", wsID, mDisabled, err)
		}
	}
}
