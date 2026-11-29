package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/collections"
	"github.com/PerpetualSoftware/pad/internal/models"
)

// TASK-4926: a start playbook's start_when names the condition its start
// holds under.

func startWhenItem(t *testing.T, f *startFixture, title, mode, when string) *models.Item {
	t.Helper()
	it := f.item(t, title, mode, "active", "")
	if when == "" {
		return it
	}
	got, err := f.srv.store.UpdateItem(it.ID, models.ItemUpdate{FieldsPatch: map[string]any{"start_when": when}})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// markTemplateItems makes every item in the workspace read as seeded, so the
// workspace needs onboarding again.
func markTemplateItems(t *testing.T, f *startFixture) {
	t.Helper()
	if _, err := f.srv.store.DB().Exec(`UPDATE items SET source = 'template' WHERE workspace_id = ?`, f.ws.ID); err != nil {
		t.Fatal(err)
	}
}

// The blank template offers onboard only until the workspace has an item of
// its own.
func TestStartWhen_BlankOnboardSuppressedAfterSetup(t *testing.T) {
	s := testServer(t)
	s.SetSessionPresence(NewMemorySessionPresence())
	slug, _ := task3462Workspace(t, s, "Blank when", "blank")
	onboard := task3462ItemByTitle(t, s, slug, "playbooks", "Onboard a workspace")
	if startFields(&onboard)["start_when"] != "needs_onboarding" {
		t.Fatalf("seeded onboard fields: %s", onboard.Fields)
	}
	b := task4918Bootstrap(t, s, slug)
	if b["needs_onboarding"] != true || startBlock(t, b)["ref"] != onboard.Ref {
		t.Fatalf("fresh workspace: needs_onboarding %v, start %v", b["needs_onboarding"], b["start"])
	}
	rr := doRequest(s, "POST", "/api/v1/workspaces/"+slug+"/collections/conventions/items", map[string]any{"title": "Our own rule"})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rr.Code, rr.Body.String())
	}
	b = task4918Bootstrap(t, s, slug)
	if st, ok := b["start"]; ok || b["needs_onboarding"] == true {
		t.Fatalf("set-up workspace: needs_onboarding %v, start %v", b["needs_onboarding"], st)
	}
}

// A suppressed start claims nothing and falls through to no other candidate;
// an unknown condition fails closed; the condition holding surfaces it.
func TestStartWhen_SuppressedStartDoesNotClaimOffer(t *testing.T) {
	t.Run("not claimed", func(t *testing.T) {
		f := newStartFixture(t)
		it := startWhenItem(t, f, "Onboard", "offer", "needs_onboarding")
		if _, ok := f.bootstrap(t, startWorkerA, "")["start"]; ok {
			t.Fatal("a start whose condition does not hold was surfaced")
		}
		if _, err := f.srv.store.UpdateItem(it.ID, models.ItemUpdate{FieldsPatch: map[string]any{"start_when": nil}}); err != nil {
			t.Fatal(err)
		}
		assertStartPending(t, f.bootstrap(t, startWorkerA, ""), true)
	})
	t.Run("no fallthrough", func(t *testing.T) {
		f := newStartFixture(t)
		startWhenItem(t, f, "First", "offer", "needs_onboarding")
		f.item(t, "Second", "run", "active", "")
		if st, ok := f.bootstrap(t, startWorkerA, "")["start"]; ok {
			t.Fatalf("fell through to another candidate: %v", st)
		}
	})
	t.Run("unknown value fails closed", func(t *testing.T) {
		f := newStartFixture(t)
		startWhenItem(t, f, "Odd", "run", "always")
		markTemplateItems(t, f)
		if st, ok := f.bootstrap(t, startWorkerA, "")["start"]; ok {
			t.Fatalf("unknown condition surfaced: %v", st)
		}
	})
	t.Run("holds", func(t *testing.T) {
		f := newStartFixture(t)
		it := startWhenItem(t, f, "Onboard", "offer", "needs_onboarding")
		markTemplateItems(t, f)
		b := f.bootstrap(t, startWorkerA, "")
		if startBlock(t, b)["ref"] != it.Ref {
			t.Fatalf("start = %v", b["start"])
		}
		assertStartPending(t, b, true)
	})
}

// Setting, changing or clearing start_when on a start playbook is owner-only.
func TestStartWhen_EditorCannotChangeCondition(t *testing.T) {
	for _, tc := range []struct {
		name  string
		when  string
		patch any
	}{
		{"set", "", "needs_onboarding"},
		{"clear null", "needs_onboarding", nil},
		{"clear empty", "needs_onboarding", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStartFixture(t)
			it := startWhenItem(t, f, "Begin", "offer", tc.when)
			rr := f.request("PATCH", "/items/"+it.Ref, "", startEditor(t, f), map[string]any{"fields_patch": map[string]any{"start_when": tc.patch}})
			if rr.Code != http.StatusForbidden || !strings.Contains(rr.Body.String(), "start_owner_only") || !strings.Contains(rr.Body.String(), "start condition") {
				t.Fatalf("editor: %d %s", rr.Code, rr.Body.String())
			}
			got, _ := f.srv.store.GetItem(it.ID)
			if got.Fields != it.Fields {
				t.Fatalf("changed: %s -> %s", it.Fields, got.Fields)
			}
			if rr := f.request("PATCH", "/items/"+it.Ref, "", f.token, map[string]any{"fields_patch": map[string]any{"start_when": tc.patch}}); rr.Code != http.StatusOK {
				t.Fatalf("owner: %d %s", rr.Code, rr.Body.String())
			}
		})
	}
	t.Run("no start mode", func(t *testing.T) {
		f := newStartFixture(t)
		it := f.item(t, "Plain", "", "active", "")
		if rr := f.request("PATCH", "/items/"+it.Ref, "", startEditor(t, f), map[string]any{"fields_patch": map[string]any{"start_when": "needs_onboarding"}}); rr.Code != http.StatusOK {
			t.Fatalf("editor on a playbook without start: %d %s", rr.Code, rr.Body.String())
		}
	})
}

// An editor's library update keeps the owner's condition.
func TestBuiltinUpdate_EditorKeepsStartWhen(t *testing.T) {
	s := testServer(t)
	owner := mustUser(t, s, "keepwhen-owner@example.com", "keepwhenowner", "")
	ws := mustWorkspace(t, s, "Keep when", owner.ID)
	if err := s.store.SeedCollectionsFromTemplate(ws.ID, "blank"); err != nil {
		t.Fatal(err)
	}
	items, err := s.store.ListItems(ws.ID, models.ItemListParams{CollectionSlug: "playbooks"})
	if err != nil {
		t.Fatal(err)
	}
	var onboard *models.Item
	for i := range items {
		if items[i].Title == "Onboard a workspace" {
			onboard = &items[i]
		}
	}
	if onboard == nil {
		t.Fatal("no onboard playbook")
	}
	stageOldSeed(t, s, *onboard, "playbook/onboard", "the old onboard body", map[string]any{"start": "offer", "start_when": "needs_onboarding"})
	editor := mustUser(t, s, "keepwhen-editor@example.com", "keepwheneditor", "")
	if err := s.store.AddWorkspaceMember(ws.ID, editor.ID, "editor"); err != nil {
		t.Fatal(err)
	}
	tok := startToken(t, s, editor)
	as := func(method, path string, body any) (int, string) {
		rr := doRequestWithHeaders(s, method, "/api/v1/workspaces/"+ws.Slug+path, body, map[string]string{"Authorization": "Bearer " + tok})
		return rr.Code, rr.Body.String()
	}
	code, body := as("GET", "/items/"+onboard.Slug+"/builtin", nil)
	if code != http.StatusOK {
		t.Fatalf("state: %d %s", code, body)
	}
	var st builtinStateResponse
	if err := json.Unmarshal([]byte(body), &st); err != nil {
		t.Fatal(err)
	}
	if st.State != collections.BuiltinUpdateAvailable {
		t.Fatalf("state %s, want update_available", st.State)
	}
	if code, body := as("POST", "/items/"+onboard.Slug+"/builtin/update", map[string]any{"expected_seq": st.Seq}); code != http.StatusOK {
		t.Fatalf("editor update: %d %s", code, body)
	}
	got, _ := s.store.GetItem(onboard.ID)
	lib, _ := collections.LookupBuiltin("playbook/onboard")
	fields := startFields(got)
	if got.Content != lib.Content || fields["start"] != "offer" || fields["start_when"] != "needs_onboarding" {
		t.Fatalf("after update: start %v, start_when %v, library body %v", fields["start"], fields["start_when"], got.Content == lib.Content)
	}
}

// Guard: where the playbooks schema does not declare start_when, a start_when
// value is ordinary data and the start fires as before.
func TestStartWhen_IgnoredWithoutSchemaField(t *testing.T) {
	f := newStartFixture(t)
	var schema models.CollectionSchema
	if err := json.Unmarshal([]byte(f.coll.Schema), &schema); err != nil {
		t.Fatal(err)
	}
	kept := schema.Fields[:0]
	for _, fd := range schema.Fields {
		if fd.Key != "start_when" {
			kept = append(kept, fd)
		}
	}
	schema.Fields = kept
	b, _ := json.Marshal(schema)
	if _, err := f.srv.store.DB().Exec(`UPDATE collections SET schema = ? WHERE id = ?`, string(b), f.coll.ID); err != nil {
		t.Fatal(err)
	}
	it := startWhenItem(t, f, "Begin", "run", "needs_onboarding")
	if st := startBlock(t, f.bootstrap(t, startWorkerA, "")); st["ref"] != it.Ref {
		t.Fatalf("start = %v", st)
	}
}
