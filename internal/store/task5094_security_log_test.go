package store

import (
	"database/sql"
	"slices"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func securityActivity(t *testing.T, s *Store, userID, workspaceID, action, metadata string) string {
	t.Helper()
	id, err := s.CreateActivity(models.Activity{UserID: userID, WorkspaceID: workspaceID, Action: action, Actor: "user", Source: "web", Metadata: metadata})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func securitySubject(t *testing.T, s *Store, id string) sql.NullString {
	t.Helper()
	var subject sql.NullString
	if err := s.db.QueryRow(s.q("SELECT subject_user_id FROM activities WHERE id = ?"), id).Scan(&subject); err != nil {
		t.Fatal(err)
	}
	return subject
}

func TestActivitySubject_Rules(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	u := createTestUser(t, s, "actor@example.test", "Actor", "password123")
	v := createTestUser(t, s, "target@example.test", "Target", "password123")
	ws := createTestWorkspace(t, s, "Subject")
	target := `{"target_user_id":"` + v.ID + `"}`
	for _, tc := range []struct{ action, workspace, metadata, want string }{
		{models.ActionLogin, "", target, u.ID},
		{models.ActionUserDisabled, "", target, v.ID},
		{models.ActionUserEnabled, "", "", ""},
		{models.ActionRoleChanged, "", `{"target_user_id":"missing"}`, ""},
		{models.ActionRoleChanged, ws.ID, target, ""},
		{models.ActionLogout, "", target, ""},
		{models.ActionTokenRevoked, "", target, v.ID},
		{models.ActionTokenRevoked, "", "", u.ID},
		{models.ActionTokenRevoked, "", `{"target_user_id":"missing"}`, u.ID},
	} {
		id := securityActivity(t, s, u.ID, tc.workspace, tc.action, tc.metadata)
		if got := securitySubject(t, s, id); got != (sql.NullString{String: tc.want, Valid: tc.want != ""}) {
			t.Errorf("%+v: got subject %+v", tc, got)
		}
	}
}

func TestListSecurityLog_ScopedAndKeyset(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	u := createTestUser(t, s, "user@example.test", "User", "password123")
	v := createTestUser(t, s, "admin@example.test", "Admin", "password123")
	ws := createTestWorkspace(t, s, "Log")
	target := `{"target_user_id":"` + u.ID + `"}`
	want := []string{securityActivity(t, s, v.ID, "", models.ActionPasswordResetByAdmin, target)}
	for range 4 {
		want = append(want, securityActivity(t, s, u.ID, "", models.ActionLogin, ""))
	}
	securityActivity(t, s, v.ID, "", models.ActionLogin, "")
	securityActivity(t, s, u.ID, ws.ID, "updated", "")
	// Even a stale subject cannot expose a workspace or unlisted action.
	for _, id := range []string{securityActivity(t, s, v.ID, ws.ID, models.ActionRoleChanged, target), securityActivity(t, s, u.ID, "", models.ActionLogout, "")} {
		if _, err := s.db.Exec(s.q("UPDATE activities SET subject_user_id = ? WHERE id = ?"), u.ID, id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec("UPDATE activities SET created_at = '2026-01-01T00:00:00Z'"); err != nil {
		t.Fatal(err)
	}
	slices.Sort(want)
	slices.Reverse(want)
	p := models.ActivityListParams{Limit: 1}
	for _, id := range want {
		rows, err := s.ListSecurityLog(u.ID, p)
		if err != nil || len(rows) != 1 || rows[0].ID != id {
			t.Fatalf("want %s, got %+v, %v", id, rows, err)
		}
		p.Before, p.BeforeID = rows[0].CreatedAt, rows[0].ID
	}
	if rows, err := s.ListSecurityLog(u.ID, p); err != nil || len(rows) != 0 {
		t.Fatalf("past last page: %+v, %v", rows, err)
	}
}

func securityMigration(t *testing.T, pg bool) string {
	t.Helper()
	fs, path := migrationsFS, "migrations/213_activity_subject.sql"
	if pg {
		fs, path = pgMigrationsFS, "pgmigrations/166_activity_subject.sql"
	}
	data, err := fs.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// securityActionsAfterBackfill are newer than the backfill migration, so no
// row it touches can hold them.
var securityActionsAfterBackfill = map[string]bool{
	models.ActionPasskeyAdded:   true,
	models.ActionPasskeyRemoved: true,
}

func TestSecurityLogMigrationBackfillMatchesWriter(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	u := createTestUser(t, s, "actor@example.test", "Actor", "password123")
	v := createTestUser(t, s, "target@example.test", "Target", "password123")
	ws := createTestWorkspace(t, s, "Backfill")
	pg := s.dialect.Driver() == DriverPostgres
	before := map[string]sql.NullString{}
	seed := func(action, workspace, meta string) {
		id := securityActivity(t, s, u.ID, workspace, action, meta)
		before[id] = securitySubject(t, s, id)
	}
	target := `{"target_user_id":"` + v.ID + `"}`
	for action := range models.SecurityLogSubjects {
		if !securityActionsAfterBackfill[action] {
			seed(action, "", target)
		}
	}
	seed(models.ActionRoleChanged, ws.ID, target)
	seed(models.ActionLogout, "", target)
	for _, action := range []string{models.ActionRoleChanged, models.ActionTokenRevoked} {
		seed(action, "", `{"target_user_id":"missing"}`)
		seed(action, "", "{}")
		if !pg {
			seed(action, "", "invalid json")
		}
	}
	if _, err := s.db.Exec("UPDATE activities SET subject_user_id = NULL"); err != nil {
		t.Fatal(err)
	}
	if err := execMulti(s.db, securityMigration(t, pg)); err != nil {
		t.Fatal(err)
	}
	for id, want := range before {
		if got := securitySubject(t, s, id); got != want {
			t.Errorf("%s: migrated %+v, writer %+v", id, got, want)
		}
	}
}

func TestSecurityLogMigrationCoversEveryAction(t *testing.T) {
	for _, pg := range []bool{false, true} {
		sqlText := securityMigration(t, pg)
		for action := range models.SecurityLogSubjects {
			if !securityActionsAfterBackfill[action] && !strings.Contains(sqlText, "'"+action+"'") {
				t.Errorf("postgres=%v: missing %s", pg, action)
			}
		}
	}
}

func TestScrubClearsSubject(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	u := createTestUser(t, s, "user@example.test", "User", "password123")
	v := createTestUser(t, s, "admin@example.test", "Admin", "password123")
	id := securityActivity(t, s, v.ID, "", models.ActionUserDisabled, `{"target_user_id":"`+u.ID+`"}`)
	if securitySubject(t, s, id).String != u.ID {
		t.Fatal("missing subject before deletion")
	}
	if err := s.DeleteAccountAtomic(u.ID); err != nil {
		t.Fatal(err)
	}
	if securitySubject(t, s, id).Valid {
		t.Fatal("deleted account still linked")
	}
}

func TestDeleteTokenReturnsDeleted(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	u := createTestUser(t, s, "owner@example.test", "Owner", "password123")
	ws := createTestWorkspace(t, s, "Tokens")
	for name, del := range map[string]func(string) (*models.APIToken, error){
		"workspace": func(id string) (*models.APIToken, error) { return s.DeleteAPITokenScoped(id, ws.ID) },
		"user":      func(id string) (*models.APIToken, error) { return s.DeleteUserAPIToken(id, u.ID) },
		"pinned":    func(id string) (*models.APIToken, error) { return s.DeleteUserAPITokenInWorkspace(id, u.ID, ws.ID) },
	} {
		key, err := s.CreateAPIToken(u.ID, models.APITokenCreate{Name: name, WorkspaceID: ws.ID}, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		got, err := del(key.ID)
		if err != nil || got == nil || got.ID != key.ID || got.UserID != u.ID || got.Name != name || got.Prefix != key.Prefix {
			t.Fatalf("%s: deleted row %+v, %v", name, got, err)
		}
		if _, err := del(key.ID); err != sql.ErrNoRows {
			t.Errorf("%s: second delete: %v", name, err)
		}
	}
}
