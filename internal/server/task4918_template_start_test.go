package server

import (
	"encoding/json"
	"net/http"
	"testing"
	"testing/fstest"

	"github.com/PerpetualSoftware/pad/internal/collections"
	"github.com/PerpetualSoftware/pad/internal/models"
)

// TASK-4918: a template that ships a start playbook seeds a workspace whose
// bootstrap names it, and a library update never touches start.

func TestBootstrapStart_FromTemplateSeed(t *testing.T) {
	s := testServer(t)
	s.SetSessionPresence(NewMemorySessionPresence())
	u := mustUser(t, s, "tmplstart@example.com", "tmplstart", "")
	ws := mustWorkspace(t, s, "Template start", u.ID)
	f := fstest.MapFS{
		"index.json":            {Data: []byte(`["example"]`)},
		"example/template.json": {Data: []byte(`{"name":"example","collections":[{"use":"defaults"}],"operating_doc":{"key":"how","title":"How we work","body":"example/doc.md"},"playbooks":[{"key":"example/playbook/start","title":"Start here","body":"example/pb.md","fields":{"status":"active","start":"run","invocation_slug":"start-here"}}]}`)},
		"example/doc.md":        {Data: []byte("The doc.\n")},
		"example/pb.md":         {Data: []byte("Read {{ref:how}} first.\n")},
	}
	tmpls, err := collections.LoadTemplatesForTesting(f)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.SeedFromTemplateForTesting(ws.ID, "example", &tmpls[0]); err != nil {
		t.Fatal(err)
	}
	var pb, doc *models.Item
	items, err := s.store.ListItems(ws.ID, models.ItemListParams{})
	if err != nil {
		t.Fatal(err)
	}
	for i := range items {
		switch items[i].Title {
		case "Start here":
			pb = &items[i]
		case "How we work":
			doc = &items[i]
		}
	}
	if pb == nil || doc == nil {
		t.Fatalf("seeded items: %+v", items)
	}
	fx := &startFixture{srv: s, ws: ws, owner: u, token: startToken(t, s, u)}
	st := startBlock(t, fx.bootstrap(t, startWorkerA, ""))
	if st["ref"] != pb.Ref || st["mode"] != "run" || st["invocation_slug"] != "start-here" || st["conflicts"] != nil {
		t.Fatalf("start = %v, want %s with no conflicts", st, pb.Ref)
	}
	got, _ := s.store.GetItem(pb.ID)
	if got.Content != "Read "+doc.Ref+" first." {
		t.Fatalf("start playbook body = %q", got.Content)
	}
}

// An editor may take a library update on a start playbook: the update writes
// neither start nor a null for it, so it never trips the owner-only rule or
// clears the owner's designation, even when the item's seed carried start.
func TestBuiltinUpdate_EditorKeepsStart(t *testing.T) {
	s := testServer(t)
	owner := mustUser(t, s, "keepstart-owner@example.com", "keepstartowner", "")
	ws := mustWorkspace(t, s, "Keep start", owner.ID)
	if err := s.store.SeedCollectionsFromTemplate(ws.ID, "startup"); err != nil {
		t.Fatal(err)
	}
	items, err := s.store.ListItems(ws.ID, models.ItemListParams{CollectionSlug: "playbooks"})
	if err != nil {
		t.Fatal(err)
	}
	var ship *models.Item
	for i := range items {
		if items[i].Title == "Ship tasks" {
			ship = &items[i]
		}
	}
	if ship == nil {
		t.Fatal("no ship playbook")
	}
	// The owner's designation, and a seed that carried it, under an older
	// body: the library has something to offer.
	stageOldSeed(t, s, *ship, "playbook/ship", "the old ship body", map[string]any{"start": "offer"})

	editor := mustUser(t, s, "keepstart-editor@example.com", "keepstarteditor", "")
	if err := s.store.AddWorkspaceMember(ws.ID, editor.ID, "editor"); err != nil {
		t.Fatal(err)
	}
	tok := startToken(t, s, editor)
	as := func(method, path string, body any) (int, string) {
		rr := doRequestWithHeaders(s, method, "/api/v1/workspaces/"+ws.Slug+path, body, map[string]string{"Authorization": "Bearer " + tok})
		return rr.Code, rr.Body.String()
	}
	code, body := as("GET", "/items/"+ship.Slug+"/builtin", nil)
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
	if code, body := as("POST", "/items/"+ship.Slug+"/builtin/update", map[string]any{"expected_seq": st.Seq}); code != http.StatusOK {
		t.Fatalf("editor update: %d %s", code, body)
	}
	got, _ := s.store.GetItem(ship.ID)
	lib, _ := collections.LookupBuiltin("playbook/ship")
	var fields map[string]any
	_ = json.Unmarshal([]byte(got.Fields), &fields)
	if got.Content != lib.Content || fields["start"] != "offer" {
		t.Fatalf("after update: start %v, library body %v", fields["start"], got.Content == lib.Content)
	}
}

func task4918Bootstrap(t *testing.T, s *Server, wsSlug string) map[string]any {
	t.Helper()
	rr := doRequestWithHeaders(s, "GET", "/api/v1/workspaces/"+wsSlug+"/agent/bootstrap", nil, map[string]string{"X-Pad-Worker": startWorkerA})
	if rr.Code != http.StatusOK {
		t.Fatalf("bootstrap: %d %s", rr.Code, rr.Body.String())
	}
	var b map[string]any
	parseJSON(t, rr, &b)
	return b
}

// A workspace created from blank offers onboard at session start, and the
// seeded onboard still reads current against the library.
func TestBlankTemplate_StartOffersOnboard(t *testing.T) {
	s := testServer(t)
	s.SetSessionPresence(NewMemorySessionPresence())
	slug, _ := task3462Workspace(t, s, "Blank start", "blank")
	onboard := task3462ItemByTitle(t, s, slug, "playbooks", "Onboard a workspace")
	st := startBlock(t, task4918Bootstrap(t, s, slug))
	if st["ref"] != onboard.Ref || st["mode"] != "offer" || st["invocation_slug"] != "onboard" || st["conflicts"] != nil {
		t.Fatalf("start = %v, want onboard %s offered", st, onboard.Ref)
	}
	if b := task3462GetState(t, s, slug, onboard.Slug); b.State != collections.BuiltinCurrent {
		t.Fatalf("onboard built-in state %s, want current", b.State)
	}
}

// No other shipped template seeds a start playbook.
func TestTemplates_NoStartBlockExceptBlank(t *testing.T) {
	s := testServer(t)
	s.SetSessionPresence(NewMemorySessionPresence())
	for _, tpl := range collections.ListTemplates() {
		if tpl.Name == "blank" {
			continue
		}
		t.Run(tpl.Name, func(t *testing.T) {
			slug, _ := task3462Workspace(t, s, "No start "+tpl.Name, tpl.Name)
			if st, ok := task4918Bootstrap(t, s, slug)["start"]; ok {
				t.Fatalf("template %s has a start block: %v", tpl.Name, st)
			}
		})
	}
}

// Seeding applies the one-per-scope start rule: a re-seed into a workspace
// whose no-role scope already holds a start playbook lands its own start
// playbook without start, and the holder keeps the slot.
func TestSeedTemplate_StartSlotTaken(t *testing.T) {
	f := newStartFixture(t)
	held := f.item(t, "Ours", "run", "active", "")
	if err := f.srv.store.SeedCollectionsFromTemplate(f.ws.ID, "blank"); err != nil {
		t.Fatal(err)
	}
	items, err := f.srv.store.ListItems(f.ws.ID, models.ItemListParams{CollectionSlug: "playbooks"})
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
		t.Fatal("onboard not seeded")
	}
	if m := startMode(onboard); m != "" {
		t.Fatalf("onboard seeded with start %q into a taken slot", m)
	}
	if got, _ := f.srv.store.GetItem(held.ID); startMode(got) != "run" {
		t.Fatalf("the holder's start changed: %q", startMode(got))
	}
	st := startBlock(t, f.bootstrap(t, startWorkerA, ""))
	if st["ref"] != held.Ref || st["conflicts"] != nil {
		t.Fatalf("start = %v, want %s with no conflicts", st, held.Ref)
	}
}
