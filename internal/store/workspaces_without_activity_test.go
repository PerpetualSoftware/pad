package store

import (
	"reflect"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// GetUserWorkspacesWithoutActivityQ admits exactly the workspaces
// GetUserWorkspacesQ does, field for field, apart from UpdatedAt.
func TestGetUserWorkspacesWithoutActivityIsTheSameList(t *testing.T) {
	s := testStore(t)
	owner := createTestUser(t, s, "owner-wa@test.com", "Owner", "password123")
	user := createTestUser(t, s, "user-wa@test.com", "User", "password123")
	past := "2020-01-01T00:00:00Z"
	mk := func(name string) (*models.Workspace, *models.Collection, *models.Item) {
		ws, err := s.CreateWorkspace(models.WorkspaceCreate{Name: name, OwnerID: owner.ID})
		if err != nil {
			t.Fatal(err)
		}
		c := createTestCollection(t, s, ws.ID, "Tasks")
		it := createTestItem(t, s, ws.ID, c.ID, name+" item", "")
		if _, err := s.db.Exec(s.q(`UPDATE workspaces SET updated_at = ? WHERE id = ?`), past, ws.ID); err != nil {
			t.Fatal(err)
		}
		return ws, c, it
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	all, _, _ := mk("Member all")
	must(s.AddWorkspaceMember(all.ID, user.ID, "editor"))
	some, c, it := mk("Member specific")
	must(s.AddWorkspaceMember(some.ID, user.ID, "viewer"))
	must(s.SetMemberCollectionAccess(some.ID, user.ID, "specific", []string{c.ID}))
	// A member who also holds a grant is still listed once, as a member.
	_, err := s.CreateItemGrant(some.ID, it.ID, user.ID, "view", owner.ID)
	must(err)
	byCollection, c, _ := mk("Guest collection")
	_, err = s.CreateCollectionGrant(byCollection.ID, c.ID, user.ID, "view", owner.ID)
	must(err)
	byItem, _, it := mk("Guest item")
	_, err = s.CreateItemGrant(byItem.ID, it.ID, user.ID, "view", owner.ID)
	must(err)
	deadGrant, _, it := mk("Guest of a deleted item")
	_, err = s.CreateItemGrant(deadGrant.ID, it.ID, user.ID, "view", owner.ID)
	must(err)
	_, err = s.db.Exec(s.q(`UPDATE items SET deleted_at = ? WHERE id = ?`), past, it.ID)
	must(err)
	gone, _, _ := mk("Deleted workspace")
	must(s.AddWorkspaceMember(gone.ID, user.ID, "viewer"))
	_, err = s.db.Exec(s.q(`UPDATE workspaces SET deleted_at = ? WHERE id = ?`), past, gone.ID)
	must(err)
	mk("Not shared")
	must(s.UpdateWorkspaceSortOrder(user.ID, some.ID, 1))
	must(s.UpdateWorkspaceSortOrder(user.ID, all.ID, 2))

	with, err := s.GetUserWorkspacesQ(s.db, user.ID)
	must(err)
	without, err := s.GetUserWorkspacesWithoutActivityQ(s.db, user.ID)
	must(err)
	if len(with) != 4 || len(without) != 4 {
		t.Fatalf("workspaces = %d and %d, want 4", len(with), len(without))
	}
	byID := map[string]models.Workspace{}
	for _, ws := range without {
		if !ws.UpdatedAt.Equal(parseTime(past)) {
			t.Errorf("%s: UpdatedAt = %v, want the row's own", ws.Name, ws.UpdatedAt)
		}
		byID[ws.ID] = ws
	}
	for i, ws := range with {
		if !ws.UpdatedAt.After(parseTime(past)) {
			t.Errorf("%s: UpdatedAt = %v lost its item activity", ws.Name, ws.UpdatedAt)
		}
		if !ws.IsGuest && without[i].ID != ws.ID {
			t.Errorf("member order differs at %d: %s, %s", i, ws.Name, without[i].Name)
		}
		got := byID[ws.ID]
		ws.UpdatedAt, got.UpdatedAt = time.Time{}, time.Time{}
		if !reflect.DeepEqual(ws, got) {
			t.Errorf("with activity %+v\nwithout %+v", ws, got)
		}
	}
}
