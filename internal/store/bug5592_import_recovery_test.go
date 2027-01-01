package store

import (
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// importingWorkspace is a workspace whose bundle import stopped after the
// commit, with its last heartbeat age ago.
func importingWorkspace(t *testing.T, s *Store, ownerID string, age time.Duration) *models.Workspace {
	t.Helper()
	data := &models.WorkspaceExport{Version: models.WorkspaceExportVersion}
	data.Workspace.Name = "Dead Import"
	ws, err := s.ImportWorkspace(data, "", ownerID, "web", WithImportingMark())
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	beat := time.Now().Add(-age).UTC().Format(time.RFC3339)
	if _, err := s.db.Exec(s.q(`UPDATE workspace_import_status SET created_at = ? WHERE workspace_id = ?`), beat, ws.ID); err != nil {
		t.Fatalf("age the heartbeat: %v", err)
	}
	return ws
}

func storedImportStatus(t *testing.T, s *Store, workspaceID string) string {
	t.Helper()
	var status string
	if err := s.db.QueryRow(s.q(`SELECT status FROM workspace_import_status WHERE workspace_id = ?`), workspaceID).Scan(&status); err != nil {
		t.Fatalf("read import status: %v", err)
	}
	return status
}

func TestImportRecovery_BUG5592_AttachesTheImporter(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	importer := createTestUser(t, s, "dead-import@example.test", "Importer", "correct-horse-battery-staple")
	ws := importingWorkspace(t, s, importer.ID, 11*time.Minute)
	cutoff := time.Now().Add(-10 * time.Minute)

	if st, err := s.GetWorkspaceImportStatus(ws.ID); err != nil || st != nil {
		t.Errorf("a running import is visible to readers: %+v (err=%v)", st, err)
	}
	ids, err := s.ListDeadImports(cutoff)
	if err != nil || len(ids) != 1 || ids[0] != ws.ID {
		t.Fatalf("ListDeadImports = %v (err=%v), want the workspace", ids, err)
	}
	res, err := s.RecoverDeadImport(ws.ID, cutoff, "the note")
	if err != nil || !res.Attached || res.OwnerID != importer.ID {
		t.Fatalf("RecoverDeadImport = %+v (err=%v), want the importer attached", res, err)
	}
	if m, err := s.GetWorkspaceMember(ws.ID, importer.ID); err != nil || m == nil || m.Role != "owner" {
		t.Errorf("importer member = %+v (err=%v), want owner", m, err)
	}
	if st, err := s.GetWorkspaceImportStatus(ws.ID); err != nil || st == nil || st.Status != ImportStatusPartial || st.Note != "the note" {
		t.Errorf("import status = %+v (err=%v), want partial with the note", st, err)
	}
}

func TestImportRecovery_BUG5592_LeavesAFreshImport(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	importer := createTestUser(t, s, "live-import@example.test", "Importer", "correct-horse-battery-staple")
	ws := importingWorkspace(t, s, importer.ID, 9*time.Minute)
	cutoff := time.Now().Add(-10 * time.Minute)

	if ids, err := s.ListDeadImports(cutoff); err != nil || len(ids) != 0 {
		t.Errorf("ListDeadImports = %v (err=%v), want none", ids, err)
	}
	// The claim checks the age itself: a heartbeat can land after the list.
	if res, err := s.RecoverDeadImport(ws.ID, cutoff, "the note"); err != nil || res.Claimed {
		t.Errorf("RecoverDeadImport = %+v (err=%v), want nothing claimed", res, err)
	}
	if got := storedImportStatus(t, s, ws.ID); got != importStatusImporting {
		t.Errorf("status = %q, want %q", got, importStatusImporting)
	}
	if m, err := s.GetWorkspaceMember(ws.ID, importer.ID); err != nil || m != nil {
		t.Errorf("importer member = %+v (err=%v), want none", m, err)
	}
}

func TestImportRecovery_BUG5592_KeepsExistingMembers(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	importer := createTestUser(t, s, "joined-import@example.test", "Importer", "correct-horse-battery-staple")
	other := createTestUser(t, s, "joined-other@example.test", "Other", "correct-horse-battery-staple")
	ws := importingWorkspace(t, s, importer.ID, 11*time.Minute)
	if err := s.AddWorkspaceMember(ws.ID, other.ID, "editor"); err != nil {
		t.Fatalf("add member: %v", err)
	}

	res, err := s.RecoverDeadImport(ws.ID, time.Now().Add(-10*time.Minute), "the note")
	if err != nil || !res.Claimed || res.Attached {
		t.Fatalf("RecoverDeadImport = %+v (err=%v), want claimed and nobody attached", res, err)
	}
	members, err := s.ListWorkspaceMembers(ws.ID)
	if err != nil || len(members) != 1 || members[0].UserID != other.ID || members[0].Role != "editor" {
		t.Errorf("members = %+v (err=%v), want only the existing editor", members, err)
	}
	if got := storedImportStatus(t, s, ws.ID); got != ImportStatusPartial {
		t.Errorf("status = %q, want %q", got, ImportStatusPartial)
	}
}

func TestOwnerBackfill_BUG5592_SkipsAnImportingWorkspace(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	admin, err := s.CreateUser(models.UserCreate{
		Email: "import-admin@example.test", Name: "Admin", Password: "correct-horse-battery-staple", Role: "admin",
	})
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	importer := createTestUser(t, s, "backfill-import@example.test", "Importer", "correct-horse-battery-staple")
	owned := importingWorkspace(t, s, importer.ID, time.Hour)
	ownerless := importingWorkspace(t, s, "", time.Hour)

	if err := s.BackfillWorkspaceOwnersToAdmin(); err != nil {
		t.Fatalf("BackfillWorkspaceOwnersToAdmin: %v", err)
	}
	for _, ws := range []*models.Workspace{owned, ownerless} {
		if m, err := s.GetWorkspaceMember(ws.ID, admin.ID); err != nil || m != nil {
			t.Errorf("the admin was given %s: %+v (err=%v)", ws.Slug, m, err)
		}
	}
	got, err := s.GetWorkspaceByID(ownerless.ID)
	if err != nil || got == nil || got.OwnerID != "" {
		t.Errorf("ownerless workspace = %+v (err=%v), want owner_id left empty", got, err)
	}
}
