package store

import (
	"os"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// TASK-4988: users.touch_edit_button, a per-user display preference that
// defaults off. It decides whether the item body is read-only on a touch
// device until the user taps Edit. Migration 204 (SQLite) / 159 (Postgres).

func task4988TouchEdit(t *testing.T, s *Store, id string) bool {
	t.Helper()
	u, err := s.GetUser(id)
	if err != nil || u == nil {
		t.Fatalf("GetUser(%s): %v", id, err)
	}
	return u.TouchEditButton
}

func TestTASK4988_DefaultsOff(t *testing.T) {
	s := testStore(t)
	t.Logf("dialect: %s", s.dialect.Driver())
	if os.Getenv("PAD_TEST_POSTGRES_URL") != "" && s.dialect.Driver() != DriverPostgres {
		t.Fatalf("PAD_TEST_POSTGRES_URL is set but the store is %s", s.dialect.Driver())
	}
	u := createTestUser(t, s, "default4988@example.com", "Default", "")
	if u.TouchEditButton {
		t.Error("CreateUser answered touch_edit_button on for a new user")
	}
	if task4988TouchEdit(t, s, u.ID) {
		t.Error("a new user starts with touch_edit_button on; the default is off")
	}
}

func TestTASK4988_UpdateUserRoundTrip(t *testing.T) {
	s := testStore(t)
	a := createTestUser(t, s, "a4988@example.com", "A", "")
	b := createTestUser(t, s, "b4988@example.com", "B", "")

	u, err := s.UpdateUser(a.ID, models.UserUpdate{TouchEditButton: ptrBool(true)})
	if err != nil || u == nil || !u.TouchEditButton {
		t.Fatalf("set on: %v %+v", err, u)
	}
	if !task4988TouchEdit(t, s, a.ID) {
		t.Error("GetUser lost touch_edit_button after the write")
	}
	if task4988TouchEdit(t, s, b.ID) {
		t.Error("setting A turned B on")
	}

	// A nil field leaves it alone: a name-only update, an empty update and a
	// chat-only update.
	name := "Renamed"
	if u, err = s.UpdateUser(a.ID, models.UserUpdate{Name: &name}); err != nil || !u.TouchEditButton {
		t.Fatalf("name-only update: %v %+v", err, u)
	}
	if u, err = s.UpdateUser(a.ID, models.UserUpdate{}); err != nil || !u.TouchEditButton {
		t.Fatalf("empty update: %v %+v", err, u)
	}
	if u, err = s.UpdateUser(a.ID, models.UserUpdate{ChatEnabled: ptrBool(true)}); err != nil || !u.TouchEditButton || !u.ChatEnabled {
		t.Fatalf("chat-only update: %v %+v", err, u)
	}
	if !task4988TouchEdit(t, s, a.ID) {
		t.Error("an update that did not name it changed touch_edit_button")
	}

	// Writing it does not move the neighbouring preference.
	if u, err = s.UpdateUser(a.ID, models.UserUpdate{TouchEditButton: ptrBool(false)}); err != nil || u.TouchEditButton {
		t.Fatalf("set off: %v %+v", err, u)
	}
	if got, _ := s.GetUser(a.ID); got.TouchEditButton || !got.ChatEnabled {
		t.Errorf("after set off: touch=%v chat=%v, want false/true", got.TouchEditButton, got.ChatEnabled)
	}
}

// SearchUsers scans the same columns positionally; a column-order miss shows
// up as a mis-scanned neighbour (DayStartMinute / UnclaimedUntil) or a scan
// error.
func TestTASK4988_SearchUsersScan(t *testing.T) {
	s := testStore(t)
	a := createTestUser(t, s, "scan-a4988@example.com", "Scan A", "")
	b := createTestUser(t, s, "scan-b4988@example.com", "Scan B", "")
	tz := "Europe/London"
	dayStart := 450
	if _, err := s.UpdateUser(a.ID, models.UserUpdate{
		TouchEditButton: ptrBool(true), ChatEnabled: ptrBool(true), Timezone: &tz, DayStartMinute: &dayStart,
	}); err != nil {
		t.Fatal(err)
	}

	res, err := s.SearchUsers(AdminUserSearchParams{Limit: 50})
	if err != nil {
		t.Fatalf("SearchUsers: %v", err)
	}
	byID := map[string]AdminUserListEntry{}
	for _, e := range res.Users {
		byID[e.ID] = e
	}
	ea, eb := byID[a.ID], byID[b.ID]
	if !ea.TouchEditButton || eb.TouchEditButton {
		t.Errorf("SearchUsers touch_edit_button: a=%v b=%v, want true/false", ea.TouchEditButton, eb.TouchEditButton)
	}
	if !ea.ChatEnabled || ea.Timezone == nil || *ea.Timezone != tz ||
		ea.DayStartMinute == nil || *ea.DayStartMinute != 450 || ea.UnclaimedUntil != "" {
		t.Errorf("SearchUsers mis-scanned a neighbour of touch_edit_button: %+v", ea.User)
	}
	if eb.ChatEnabled || eb.Timezone != nil || eb.DayStartMinute != nil {
		t.Errorf("SearchUsers mis-scanned B: %+v", eb.User)
	}
}

// A binary older than this migration must refuse a database that has it, with
// the documented schema-ahead message. There is no special downgrade handling:
// Pad is forward-only, and the override is `pad start --force`.
func TestTASK4988_SchemaAheadGuard(t *testing.T) {
	cases := []struct {
		name    string
		applied string
		fsNames func() ([]string, error)
	}{
		{"sqlite", "204_user_touch_edit_button.sql",
			func() ([]string, error) { return readMigrationNames(migrationsFS, "migrations") }},
		{"postgres", "159_user_touch_edit_button.sql",
			func() ([]string, error) { return readMigrationNames(pgMigrationsFS, "pgmigrations") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			names, err := tc.fsNames()
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, n := range names {
				found = found || n == tc.applied
			}
			if !found {
				t.Fatalf("%s is not embedded", tc.applied)
			}
			// The old binary ships every migration before the new file; the
			// database has those plus the new file. Later migrations are left
			// out of both, so this does not break when 205 or 160 lands.
			var old []string
			applied := map[string]bool{}
			for _, n := range names {
				if n < tc.applied {
					old = append(old, n)
					applied[n] = true
				}
			}
			applied[tc.applied] = true
			wantNewer := old[len(old)-1]
			prev := AllowSchemaAhead
			AllowSchemaAhead = false
			t.Cleanup(func() { AllowSchemaAhead = prev })
			err = guardSchemaAhead(applied, old)
			if err == nil {
				t.Fatal("an old binary started on a database with the new migration")
			}
			msg := err.Error()
			for _, part := range []string{
				"database schema is newer than this pad binary",
				"1 migration(s)",
				"(" + tc.applied + ")",
				"the newest known to this binary is " + wantNewer,
				"`pad start --force` (or PAD_ALLOW_SCHEMA_AHEAD=1)",
			} {
				if !strings.Contains(msg, part) {
					t.Errorf("error lacks %q: %s", part, msg)
				}
			}
		})
	}
}
