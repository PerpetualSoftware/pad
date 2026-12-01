package store

import (
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// BUG-4956: workspace audit rows for an invitation held the invitee's
// address until the workspace was purged. The migration removes the email
// key from those rows only. Migrations are version-tracked and already ran
// on the test store, so the test reruns the SHIPPED file on seeded rows.
func bug4956RunMigration(t *testing.T, s *Store) {
	t.Helper()
	var (
		data []byte
		err  error
	)
	if s.dialect.Driver() == DriverPostgres {
		data, err = pgMigrationsFS.ReadFile("pgmigrations/156_invitation_audit_drop_email.sql")
	} else {
		data, err = migrationsFS.ReadFile("migrations/200_invitation_audit_drop_email.sql")
	}
	if err != nil {
		t.Fatalf("read migration: %v", err)
	}
	if err := execMulti(s.db, string(data)); err != nil {
		t.Fatalf("run migration: %v", err)
	}
}

func TestBUG4956_MigrationDropsInviteeEmailFromWorkspaceInvitationRows(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	u := createTestUser(t, s, "owner-4956@example.test", "Owner", "password123")
	ws := bug4954Workspace(t, s, u.ID, "BUG-4956")
	now := time.Now()

	invited := bug4954Seed(t, s, ws.ID, u.ID, models.ActionMemberInvited,
		`{"email":"invitee-4956@example.test","role":"editor"}`, now)
	declined := bug4954Seed(t, s, ws.ID, "", models.ActionMemberInviteDeclined,
		`{"email":"decliner-4956@example.test","role":"viewer"}`, now)

	untouched := map[string]string{
		"workspace-less member_invited (admin resend)": bug4954Seed(t, s, "", u.ID, models.ActionMemberInvited,
			`{"email":"resend-4956@example.test","role":"editor"}`, now),
		"workspace member_removed": bug4954Seed(t, s, ws.ID, u.ID, models.ActionMemberRemoved,
			`{"email":"removed-4956@example.test"}`, now),
		"workspace member_invited, non-object metadata": bug4954Seed(t, s, ws.ID, u.ID, models.ActionMemberInvited,
			`["invitee-4956@example.test"]`, now),
		"workspace member_invited, no email key": bug4954Seed(t, s, ws.ID, u.ID, models.ActionMemberInvited,
			`{"invitation_id":"inv-1","role":"editor"}`, now),
	}
	if s.dialect.Driver() != DriverPostgres {
		// jsonb cannot hold invalid JSON; SQLite text can.
		untouched["workspace member_invited, invalid JSON"] = bug4954Seed(t, s, ws.ID, u.ID, models.ActionMemberInvited,
			`not json invitee-4956@example.test`, now)
	}
	before := map[string]bug4954Row{}
	for label, id := range untouched {
		r, ok := bug4954Read(t, s, id)
		if !ok {
			t.Fatalf("%s: seed row missing", label)
		}
		before[label] = r
	}
	invitedBefore, _ := bug4954Read(t, s, invited)

	bug4956RunMigration(t, s)

	for _, c := range []struct{ label, id, role string }{
		{"workspace member_invited", invited, "editor"},
		{"workspace member_invite_declined", declined, "viewer"},
	} {
		r, ok := bug4954Read(t, s, c.id)
		if !ok {
			t.Fatalf("%s: the row was deleted", c.label)
		}
		if _, has := r.meta["email"]; has {
			t.Errorf("%s: metadata still has email: %s", c.label, r.rawMeta)
		}
		if r.meta["role"] != c.role {
			t.Errorf("%s: metadata role = %v, want %q: %s", c.label, r.meta["role"], c.role, r.rawMeta)
		}
		if len(r.meta) != 1 {
			t.Errorf("%s: metadata %s, want only role left", c.label, r.rawMeta)
		}
	}
	// Only metadata moves: the other columns stay.
	if r, _ := bug4954Read(t, s, invited); r.userID != invitedBefore.userID || r.ip != invitedBefore.ip || r.ua != invitedBefore.ua {
		t.Errorf("migration changed a non-metadata column: got %+v, want %+v", r, invitedBefore)
	}
	for label, id := range untouched {
		bug4954AssertUntouched(t, s, id, label, before[label])
	}
}
