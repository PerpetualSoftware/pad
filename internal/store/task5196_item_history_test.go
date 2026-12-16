package store

import (
	"slices"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func TestItemHistoryRoundTrip(t *testing.T) {
	s := testStore(t)
	u := createTestUser(t, s, "history@example.test", "History", "")
	if !u.ItemHistory {
		t.Error("item history must default on")
	}
	for _, enabled := range []bool{false, true} {
		updated, err := s.UpdateUser(u.ID, models.UserUpdate{ItemHistory: &enabled})
		if err != nil || updated.ItemHistory != enabled {
			t.Fatalf("setting %t failed: %v", enabled, err)
		}
		if _, err := s.UpdateUser(u.ID, models.UserUpdate{TouchEditButton: ptrBool(!enabled)}); err != nil {
			t.Fatal(err)
		}
		got, err := s.GetUser(u.ID)
		if err != nil || got.ItemHistory != enabled || got.TouchEditButton == enabled {
			t.Fatalf("reading %t failed: %v", enabled, err)
		}
	}
}

func TestItemHistorySearchUsersScan(t *testing.T) {
	s := testStore(t)
	a := createTestUser(t, s, "first@example.test", "First", "")
	b := createTestUser(t, s, "second@example.test", "Second", "")
	if _, err := s.UpdateUser(a.ID, models.UserUpdate{ItemHistory: ptrBool(false), TouchEditButton: ptrBool(true)}); err != nil {
		t.Fatal(err)
	}
	rows, err := s.SearchUsers(AdminUserSearchParams{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	users := map[string]AdminUserListEntry{}
	for _, row := range rows.Users {
		users[row.ID] = row
	}
	if users[a.ID].ItemHistory || !users[a.ID].TouchEditButton || !users[b.ID].ItemHistory || users[b.ID].TouchEditButton {
		t.Error("SearchUsers mixed up account preferences")
	}
}

func TestItemHistorySchemaAheadGuard(t *testing.T) {
	prev := AllowSchemaAhead
	AllowSchemaAhead = false
	t.Cleanup(func() { AllowSchemaAhead = prev })
	for _, tc := range []struct{ dir, name string }{
		{"migrations", "212_user_item_history.sql"},
		{"pgmigrations", "165_user_item_history.sql"},
	} {
		t.Run(tc.dir, func(t *testing.T) {
			fs := migrationsFS
			if tc.dir == "pgmigrations" {
				fs = pgMigrationsFS
			}
			names, err := readMigrationNames(fs, tc.dir)
			if err != nil {
				t.Fatal(err)
			}
			i := slices.Index(names, tc.name)
			if i < 1 {
				t.Fatalf("missing %s", tc.name)
			}
			applied := map[string]bool{}
			for _, name := range names[:i+1] {
				applied[name] = true
			}
			err = guardSchemaAhead(applied, names[:i])
			if err == nil || !strings.Contains(err.Error(), tc.name) {
				t.Fatalf("expected schema ahead error for %s, got %v", tc.name, err)
			}
		})
	}
}
