package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// TASK-4924: the start rules read an archived playbook collection too.

// archivedStartFixture is a start fixture whose playbook collection is a
// custom one, so it can be archived.
func archivedStartFixture(t *testing.T) *startFixture {
	t.Helper()
	f := newStartFixture(t)
	if _, err := f.srv.store.DB().Exec(`UPDATE collections SET is_default = ? WHERE id = ?`, false, f.coll.ID); err != nil {
		t.Fatal(err)
	}
	return f
}
func archiveStartCollection(t *testing.T, f *startFixture) {
	t.Helper()
	if err := f.srv.store.DeleteCollection(f.coll.ID, ""); err != nil {
		t.Fatal(err)
	}
}

// An editor's body edit to a run playbook in an archived playbook collection
// still lowers it to offer, so restoring the collection brings back no
// unprompted run of a body no owner wrote.
func TestStartDemote_ArchivedPlaybookCollection(t *testing.T) {
	f := archivedStartFixture(t)
	it := startBody(t, f, f.item(t, "Begin", "run", "active", ""), "original")
	archiveStartCollection(t, f)
	rr := f.request("PATCH", "/items/"+it.Slug, "", startEditor(t, f), map[string]any{"content": "an editor's body"})
	assertStartWrite(t, f, it, rr, true, "offer")
	if _, err := f.srv.store.RestoreCollection(f.ws.ID, f.coll.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.srv.store.GetItem(it.ID); startMode(got) != "offer" {
		t.Fatalf("after collection restore: start %q", startMode(got))
	}
}

// Restoring a designated playbook into an archived playbook collection takes
// the owner rule, single and bulk.
func TestStartSlot_ArchivedCollectionRestoreItem(t *testing.T) {
	f := archivedStartFixture(t)
	it := f.item(t, "Begin", "run", "active", "")
	if err := f.srv.store.DeleteItem(it.ID); err != nil {
		t.Fatal(err)
	}
	archiveStartCollection(t, f)
	tok := startEditor(t, f)
	if rr := f.request("POST", "/items/"+it.Slug+"/restore", "", tok, nil); rr.Code != http.StatusForbidden || !strings.Contains(rr.Body.String(), "start_owner_only") {
		t.Fatalf("editor restore: %d %s", rr.Code, rr.Body.String())
	}
	if rr := f.request("POST", "/items/bulk", "", tok, map[string]any{"op": "restore", "ids": []string{it.ID}}); !strings.Contains(rr.Body.String(), "start_owner_only") {
		t.Fatalf("editor bulk restore: %d %s", rr.Code, rr.Body.String())
	}
	if got, _ := f.srv.store.GetItemIncludeDeleted(it.ID); got == nil || got.DeletedAt == nil {
		t.Fatalf("restored: %+v", got)
	}
}

// Changing the role of a designated playbook in an archived playbook
// collection takes the owner rule, single and bulk.
func TestStartSlot_ArchivedCollectionRoleChange(t *testing.T) {
	f := archivedStartFixture(t)
	it := f.item(t, "Begin", "run", "active", "")
	role, err := f.srv.store.CreateAgentRole(f.ws.ID, models.AgentRoleCreate{Name: "Review", Slug: "review"})
	if err != nil {
		t.Fatal(err)
	}
	archiveStartCollection(t, f)
	tok := startEditor(t, f)
	if rr := f.request("PATCH", "/items/"+it.Slug, "", tok, map[string]any{"agent_role_id": role.ID}); rr.Code != http.StatusForbidden || !strings.Contains(rr.Body.String(), "start_owner_only") {
		t.Fatalf("editor role change: %d %s", rr.Code, rr.Body.String())
	}
	if rr := f.request("POST", "/items/bulk", "", tok, map[string]any{"op": "assign", "agent_role_id": role.ID, "ids": []string{it.ID}}); !strings.Contains(rr.Body.String(), "start_owner_only") {
		t.Fatalf("editor bulk assign: %d %s", rr.Code, rr.Body.String())
	}
	if got, _ := f.srv.store.GetItem(it.ID); got.AgentRoleID != nil {
		t.Fatalf("role changed: %+v", got)
	}
}
