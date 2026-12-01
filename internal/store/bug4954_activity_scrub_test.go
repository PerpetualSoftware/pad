package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// Account deletion removes the account's IP addresses, user agents and
// personal metadata from activities, and workspace-less activities rows age
// out after WorkspacelessActivityRetention.

const (
	bug4954IP = "203.0.113.7"
	bug4954UA = "bug4954-agent/1.0"
)

type bug4954Row struct {
	userID, ip, ua string
	meta           map[string]any
	rawMeta        string
}

// bug4954Seed writes one activities row with an IP, a user agent and the given
// metadata, created at the given time.
func bug4954Seed(t *testing.T, s *Store, workspaceID, userID, action, metadata string, at time.Time) string {
	t.Helper()
	id := newID()
	if _, err := s.db.Exec(s.q(`
		INSERT INTO activities (id, workspace_id, action, actor, source, metadata, user_id, ip_address, user_agent, created_at)
		VALUES (?, ?, ?, 'user', 'web', ?, ?, ?, ?, ?)`),
		id, nilIfEmpty(workspaceID), action, metadata, nilIfEmpty(userID), bug4954IP, bug4954UA, at.UTC().Format(time.RFC3339)); err != nil {
		t.Fatalf("seed activity: %v", err)
	}
	return id
}

func bug4954Read(t *testing.T, s *Store, id string) (bug4954Row, bool) {
	t.Helper()
	var r bug4954Row
	err := s.db.QueryRow(s.q(`SELECT COALESCE(user_id, ''), COALESCE(ip_address, ''), COALESCE(user_agent, ''), metadata FROM activities WHERE id = ?`), id).
		Scan(&r.userID, &r.ip, &r.ua, &r.rawMeta)
	if err == sql.ErrNoRows {
		return r, false
	}
	if err != nil {
		t.Fatalf("read activity %s: %v", id, err)
	}
	r.meta = map[string]any{}
	_ = json.Unmarshal([]byte(r.rawMeta), &r.meta)
	return r, true
}

// bug4954AssertScrubbed checks a row survived with no identity, IP, user agent
// or personal metadata key, and kept its non-personal keys.
func bug4954AssertScrubbed(t *testing.T, s *Store, id, label string, keep ...string) {
	t.Helper()
	r, ok := bug4954Read(t, s, id)
	if !ok {
		t.Fatalf("%s: the row was deleted, want it kept and scrubbed", label)
	}
	if r.userID != "" || r.ip != "" || r.ua != "" {
		t.Errorf("%s: user_id=%q ip=%q ua=%q, want all empty", label, r.userID, r.ip, r.ua)
	}
	for _, k := range activityPersonalMetadataKeys {
		if _, has := r.meta[k]; has {
			t.Errorf("%s: metadata still has %q: %s", label, k, r.rawMeta)
		}
	}
	for _, k := range keep {
		if _, has := r.meta[k]; !has {
			t.Errorf("%s: metadata lost non-personal key %q: %s", label, k, r.rawMeta)
		}
	}
}

// bug4954AssertUntouched checks a row is exactly as seeded.
func bug4954AssertUntouched(t *testing.T, s *Store, id, label string, before bug4954Row) {
	t.Helper()
	r, ok := bug4954Read(t, s, id)
	if !ok {
		t.Fatalf("%s: the row was deleted", label)
	}
	if r.userID != before.userID || r.ip != before.ip || r.ua != before.ua || r.rawMeta != before.rawMeta {
		t.Errorf("%s changed: got %+v, want %+v", label, r, before)
	}
}

func bug4954Workspace(t *testing.T, s *Store, ownerID, name string) *models.Workspace {
	t.Helper()
	ws, err := s.CreateWorkspace(models.WorkspaceCreate{Name: name, OwnerID: ownerID})
	if err != nil {
		t.Fatal(err)
	}
	return ws
}

// Every path that deletes a users row scrubs that account's activities rows,
// workspace-less and workspace rows alike, and leaves another account's rows
// alone.
func TestBUG4954_DeleteScrubsActivities(t *testing.T) {
	type victim struct {
		id, email, workspaceID string
		del                    func(t *testing.T)
	}
	cases := []struct {
		name  string
		setup func(t *testing.T, s *Store, bystander *models.User) victim
	}{
		{"self delete", func(t *testing.T, s *Store, by *models.User) victim {
			u := createTestUser(t, s, "self-4954@example.test", "Self", "password123")
			ws := bug4954Workspace(t, s, by.ID, "Shared self")
			return victim{u.ID, u.Email, ws.ID, func(t *testing.T) {
				if _, err := s.DeleteAccountAtomicReportCtx(context.Background(), u.ID); err != nil {
					t.Fatal(err)
				}
			}}
		}},
		{"signup rollback", func(t *testing.T, s *Store, by *models.User) victim {
			u := createTestUser(t, s, "rollback-4954@example.test", "Rollback", "password123")
			ws := bug4954Workspace(t, s, by.ID, "Shared rollback")
			return victim{u.ID, u.Email, ws.ID, func(t *testing.T) {
				if err := s.DeleteAccountAtomic(u.ID); err != nil {
					t.Fatal(err)
				}
			}}
		}},
		{"agent signup expiry", func(t *testing.T, s *Store, _ *models.User) victim {
			f := newClaimFixture(t, s)
			at := time.Now().UTC()
			expireClaimFixture(t, f, at.Add(-time.Hour))
			return victim{f.prov.ID, f.prov.Email, f.ws.ID, func(t *testing.T) {
				got, err := s.ExpireAgentSignups(at, 100)
				if err != nil || len(got) != 1 || !got[0].Deleted {
					t.Fatalf("expire: %+v, %v", got, err)
				}
			}}
		}},
		{"bot purged with its owner", func(t *testing.T, s *Store, _ *models.User) victim {
			owner := createTestUser(t, s, "owner-4954@example.test", "Owner", "password123")
			ws := bug4954Workspace(t, s, owner.ID, "Doomed")
			bot := task3392Bot(t, s, "inst-4954")
			task3392Member(t, s, ws.ID, bot.ID, "editor")
			return victim{bot.ID, bot.Email, ws.ID, func(t *testing.T) {
				if _, err := s.DeleteAccountAtomicReport(owner.ID); err != nil {
					t.Fatal(err)
				}
				if u, _ := s.GetUser(bot.ID); u != nil {
					t.Fatal("the bot was not purged")
				}
			}}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := testStore(t)
			by := createTestUser(t, s, "bystander-4954@example.test", "Bystander", "password123")
			byWS := bug4954Workspace(t, s, by.ID, "Bystander space")
			v := tc.setup(t, s, by)
			at := time.Now().Add(-time.Hour)

			vLess := bug4954Seed(t, s, "", v.id, models.ActionLogin,
				`{"email":"`+v.email+`","provider":"github","old_ip":"198.51.100.1"}`, at)
			vWS := bug4954Seed(t, s, v.workspaceID, v.id, "updated",
				`{"email":"`+v.email+`","name":"tok","session_ip":"198.51.100.2","stripe_customer_id":"cus_1","field":"status"}`, at)
			bLess := bug4954Seed(t, s, "", by.ID, models.ActionLogin, `{"email":"`+by.Email+`","provider":"github"}`, at)
			bWS := bug4954Seed(t, s, byWS.ID, by.ID, "updated", `{"email":"`+by.Email+`","field":"status"}`, at)
			bLessBefore, _ := bug4954Read(t, s, bLess)
			bWSBefore, _ := bug4954Read(t, s, bWS)

			v.del(t)

			bug4954AssertScrubbed(t, s, vLess, "workspace-less row", "provider")
			bug4954AssertScrubbed(t, s, vWS, "workspace row", "field")
			bug4954AssertUntouched(t, s, bLess, "bystander workspace-less row", bLessBefore)
			bug4954AssertUntouched(t, s, bWS, "bystander workspace row", bWSBefore)
		})
	}
}

// Workspace-less rows naming the deleted account's email, written with no
// user_id (failed sign-in attempts), are scrubbed when the address matches
// the way users.email is normalised; another address is not. A row another
// account wrote that names the address loses the address and keeps that
// account's IP and user agent.
func TestBUG4954_DeleteScrubsWorkspacelessRowsNamingTheEmail(t *testing.T) {
	s := testStore(t)
	v := createTestUser(t, s, "Kate.Case@Example.test", "Kate", "password123")
	if v.Email != "kate.case@example.test" {
		t.Fatalf("users.email = %q, want the normalised form", v.Email)
	}
	admin := createTestUser(t, s, "admin-4954@example.test", "Admin", "password123")
	other := createTestUser(t, s, "other-4954@example.test", "Other", "password123")
	otherWS := bug4954Workspace(t, s, other.ID, "Other space")
	at := time.Now().Add(-time.Hour)

	cased := bug4954Seed(t, s, "", "", models.ActionLoginFailed, `{"email":"  KATE.case@example.TEST ","reason":"bad"}`, at)
	oauth := bug4954Seed(t, s, "", "", models.ActionOAuthLoginFailed, `{"email":"kate.case@example.test","provider":"github"}`, at)
	// U+212A KELVIN SIGN lowers to k in Go, not in SQL LOWER.
	kelvin := bug4954Seed(t, s, "", "", models.ActionLoginFailed, `{"email":"Kate.case@example.test","reason":"bad"}`, at)
	byAdmin := bug4954Seed(t, s, "", admin.ID, "admin_action", `{"email":"KATE.CASE@example.test","target_user_id":"x"}`, at)

	untouched := map[string]string{}
	untouched["another person's failed sign-in"] = bug4954Seed(t, s, "", "", models.ActionLoginFailed, `{"email":"Someone.Else@example.test","reason":"bad"}`, at)
	untouched["a non-ASCII address that differs"] = bug4954Seed(t, s, "", "", models.ActionLoginFailed, `{"email":"Katie.case@example.test"}`, at)
	untouched["a superstring of the address"] = bug4954Seed(t, s, "", "", models.ActionLoginFailed, `{"email":"xkate.case@example.test"}`, at)
	untouched["a workspace row naming the address"] = bug4954Seed(t, s, otherWS.ID, other.ID, "member_invited", `{"email":"kate.case@example.test"}`, at)
	untouched["a row with no email key"] = bug4954Seed(t, s, "", "", models.ActionLoginFailed, `{"reason":"kate.case@example.test"}`, at)
	before := map[string]bug4954Row{}
	for label, id := range untouched {
		before[label], _ = bug4954Read(t, s, id)
	}

	if err := s.DeleteAccountAtomic(v.ID); err != nil {
		t.Fatal(err)
	}

	bug4954AssertScrubbed(t, s, cased, "differently cased failed sign-in", "reason")
	bug4954AssertScrubbed(t, s, oauth, "failed OAuth sign-in", "provider")
	bug4954AssertScrubbed(t, s, kelvin, "Unicode-cased failed sign-in", "reason")
	r, _ := bug4954Read(t, s, byAdmin)
	if _, has := r.meta["email"]; has {
		t.Errorf("admin's row still names the address: %s", r.rawMeta)
	}
	if r.userID != admin.ID || r.ip != bug4954IP || r.ua != bug4954UA {
		t.Errorf("admin's row lost the admin's identity: %+v", r)
	}
	for label, id := range untouched {
		bug4954AssertUntouched(t, s, id, label, before[label])
	}
}

// The agent claim moves the provisional account's workspace rows to the
// claimer (IP and user agent kept: they are the claimer's workspace history
// now) and erases the provisional account, whose workspace-less rows are not
// moved and are scrubbed with it.
func TestBUG4954_ClaimScrubsProvisionalWorkspacelessRows(t *testing.T) {
	s := testStore(t)
	f := newClaimFixture(t, s)
	at := time.Now().Add(-time.Hour)
	less := bug4954Seed(t, s, "", f.prov.ID, models.ActionRegister, `{"email":"`+f.prov.Email+`","method":"agent"}`, at)
	inWS := bug4954Seed(t, s, f.ws.ID, f.prov.ID, "created", `{"field":"title"}`, at)

	if _, err := s.ClaimAgentSignup(f.input()); err != nil {
		t.Fatal(err)
	}

	bug4954AssertScrubbed(t, s, less, "provisional workspace-less row", "method")
	r, ok := bug4954Read(t, s, inWS)
	if !ok || r.userID != f.claimer.ID || r.ip != bug4954IP || r.ua != bug4954UA {
		t.Errorf("re-pointed workspace row: ok=%v %+v, want the claimer's with IP and user agent kept", ok, r)
	}
}

// Metadata that is not valid JSON does not stop the deletion; it cannot have a
// key removed, so it is emptied. SQLite only: jsonb cannot hold invalid JSON.
func TestBUG4954_ScrubToleratesInvalidMetadata(t *testing.T) {
	s := testStore(t)
	if s.dialect.Driver() == DriverPostgres {
		t.Skip("jsonb cannot hold invalid JSON")
	}
	u := createTestUser(t, s, "invalid-4954@example.test", "Invalid", "password123")
	bad := bug4954Seed(t, s, "", u.ID, models.ActionLogin, `not json invalid-4954@example.test`, time.Now())
	array := bug4954Seed(t, s, "", u.ID, models.ActionLogin, `["invalid-4954@example.test"]`, time.Now())
	if err := s.DeleteAccountAtomic(u.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{bad, array} {
		r, ok := bug4954Read(t, s, id)
		if !ok || r.ip != "" || r.ua != "" || r.userID != "" || r.rawMeta != "{}" {
			t.Errorf("row %s: ok=%v %+v, want kept with metadata {} and no IP, user agent or user", id, ok, r)
		}
	}
}

// Workspace-less rows past the retention are swept; younger ones and
// workspace rows are not.
func TestBUG4954_SweepWorkspacelessActivities(t *testing.T) {
	s := testStore(t)
	u := createTestUser(t, s, "sweep-4954@example.test", "Sweep", "password123")
	ws := bug4954Workspace(t, s, u.ID, "Sweep space")
	now := time.Now().UTC()
	old := now.Add(-91 * 24 * time.Hour)
	young := now.Add(-89 * 24 * time.Hour)

	oldLess := bug4954Seed(t, s, "", u.ID, models.ActionLogin, `{}`, old)
	youngLess := bug4954Seed(t, s, "", u.ID, models.ActionLogin, `{}`, young)
	oldWS := bug4954Seed(t, s, ws.ID, u.ID, "updated", `{}`, old)

	n, err := s.SweepWorkspacelessActivities(now)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("swept %d rows, want 1", n)
	}
	if _, ok := bug4954Read(t, s, oldLess); ok {
		t.Error("a 91-day-old workspace-less row survived the sweep")
	}
	if _, ok := bug4954Read(t, s, youngLess); !ok {
		t.Error("an 89-day-old workspace-less row was swept")
	}
	if _, ok := bug4954Read(t, s, oldWS); !ok {
		t.Error("a 91-day-old workspace row was swept")
	}
}

// The sweep drains a backlog in batches, and a row a comment links to is
// skipped rather than failing every batch behind it.
func TestBUG4954_SweepBatchesAndSkipsLinkedRows(t *testing.T) {
	s := testStore(t)
	u := createTestUser(t, s, "batch-4954@example.test", "Batch", "password123")
	ws := bug4954Workspace(t, s, u.ID, "Batch space")
	now := time.Now().UTC()
	old := now.Add(-100 * 24 * time.Hour)
	var ids []string
	for i := 0; i < 5; i++ {
		ids = append(ids, bug4954Seed(t, s, "", u.ID, models.ActionLogin, `{}`, old.Add(time.Duration(i)*time.Minute)))
	}
	linked := bug4954Seed(t, s, "", u.ID, models.ActionLogin, `{}`, old.Add(-time.Hour))
	item := bug4954Item(t, s, ws.ID)
	if _, err := s.db.Exec(s.q(`INSERT INTO comments (id, workspace_id, item_id, author, body, created_by, source, activity_id, created_at, updated_at) VALUES (?, ?, ?, 'a', 'b', 'user', 'web', ?, ?, ?)`),
		newID(), ws.ID, item, linked, now.Format(time.RFC3339), now.Format(time.RFC3339)); err != nil {
		t.Fatalf("link a comment: %v", err)
	}

	n, err := s.sweepWorkspacelessActivities(now, 2, 2)
	if err != nil || n != 4 {
		t.Fatalf("first pass swept %d, %v; want 4 (two batches of two)", n, err)
	}
	n, err = s.sweepWorkspacelessActivities(now, 2, 2)
	if err != nil || n != 1 {
		t.Fatalf("second pass swept %d, %v; want 1", n, err)
	}
	for _, id := range ids {
		if _, ok := bug4954Read(t, s, id); ok {
			t.Errorf("row %s survived", id)
		}
	}
	if _, ok := bug4954Read(t, s, linked); !ok {
		t.Error("the row a comment links to was deleted")
	}
}

func bug4954Item(t *testing.T, s *Store, workspaceID string) string {
	t.Helper()
	colls, err := s.ListCollections(workspaceID)
	if err != nil || len(colls) == 0 {
		if err := s.SeedCollectionsFromTemplate(workspaceID, "startup"); err != nil {
			t.Fatal(err)
		}
		colls, err = s.ListCollections(workspaceID)
		if err != nil || len(colls) == 0 {
			t.Fatalf("collections: %v", err)
		}
	}
	it, err := s.CreateItem(workspaceID, colls[0].ID, models.ItemCreate{Title: "linked"})
	if err != nil {
		t.Fatal(err)
	}
	return it.ID
}
