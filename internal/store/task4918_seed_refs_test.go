package store

import (
	"encoding/json"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/PerpetualSoftware/pad/internal/collections"
	"github.com/PerpetualSoftware/pad/internal/models"
)

// TASK-4918: a template seed's {{ref:<key>}} becomes the ref of the item the
// keyed seed made (or already had), and a ref-bearing seed is no built-in.

func task4918Template(t *testing.T) collections.WorkspaceTemplate {
	t.Helper()
	f := fstest.MapFS{
		"index.json":            {Data: []byte(`["example"]`)},
		"example/template.json": {Data: []byte(`{"name":"example","collections":[{"use":"defaults"}],"seed_items":[{"key":"how","collection":"docs","title":"How we work","body":"example/doc.md"}],"playbooks":[{"key":"example/playbook/start","title":"Start here","body":"example/pb.md","fields":{"status":"active","start":"run","invocation_slug":"start-here"}}]}`)},
		"example/doc.md":        {Data: []byte("The doc.\n")},
		"example/pb.md":         {Data: []byte("Read {{ref:how}} first.\n")},
	}
	got, err := collections.LoadTemplatesForTesting(f)
	if err != nil {
		t.Fatal(err)
	}
	return got[0]
}

func task4918Item(t *testing.T, s *Store, wsID, coll, title string) []models.Item {
	t.Helper()
	items, err := s.ListItems(wsID, models.ItemListParams{CollectionSlug: coll})
	if err != nil {
		t.Fatal(err)
	}
	var out []models.Item
	for _, it := range items {
		if it.Title == title {
			out = append(out, it)
		}
	}
	return out
}

func TestSeedTemplate_RefSubstituted(t *testing.T) {
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Refs 4918")
	tmpl := task4918Template(t)
	if err := s.SeedFromTemplateForTesting(ws.ID, "example", &tmpl); err != nil {
		t.Fatal(err)
	}
	docs := task4918Item(t, s, ws.ID, "docs", "How we work")
	pbs := task4918Item(t, s, ws.ID, "playbooks", "Start here")
	if len(docs) != 1 || len(pbs) != 1 {
		t.Fatalf("seeded %d docs, %d playbooks", len(docs), len(pbs))
	}
	pb, err := s.GetItem(pbs[0].ID)
	if err != nil || pb == nil {
		t.Fatalf("get playbook: %v", err)
	}
	if docs[0].Ref == "" || pb.Content != "Read "+docs[0].Ref+" first." {
		t.Fatalf("body = %q, want the doc ref %q", pb.Content, docs[0].Ref)
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(pb.Fields), &fields); err != nil {
		t.Fatal(err)
	}
	if fields["start"] != "run" {
		t.Fatalf("start = %v, want run", fields["start"])
	}
	origin, err := s.GetItemBuiltinOrigin(pb.ID)
	if err != nil {
		t.Fatal(err)
	}
	if origin != nil {
		t.Fatalf("a ref-bearing seed recorded a built-in origin: %+v", origin)
	}
}

func TestSeedTemplate_RefUsesExistingItem(t *testing.T) {
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Refs existing 4918")
	if err := s.SeedCollectionsFromTemplate(ws.ID, ""); err != nil {
		t.Fatal(err)
	}
	docs, err := s.GetCollectionBySlug(ws.ID, "docs")
	if err != nil || docs == nil {
		t.Fatalf("docs: %v", err)
	}
	// A different doc first, so the existing one's ref is not the ref a fresh
	// seed would mint.
	if _, err := s.CreateItem(ws.ID, docs.ID, models.ItemCreate{Title: "Other"}); err != nil {
		t.Fatal(err)
	}
	existing, err := s.CreateItem(ws.ID, docs.ID, models.ItemCreate{Title: "How we work", Content: "Theirs."})
	if err != nil {
		t.Fatal(err)
	}
	tmpl := task4918Template(t)
	for i := 0; i < 2; i++ {
		if err := s.SeedFromTemplateForTesting(ws.ID, "example", &tmpl); err != nil {
			t.Fatalf("seed %d: %v", i, err)
		}
	}
	got := task4918Item(t, s, ws.ID, "docs", "How we work")
	if len(got) != 1 || got[0].ID != existing.ID {
		t.Fatalf("docs titled How we work: %+v", got)
	}
	if doc, _ := s.GetItem(existing.ID); doc == nil || doc.Content != "Theirs." {
		t.Fatalf("the existing doc's body was rewritten: %+v", doc)
	}
	pbs := task4918Item(t, s, ws.ID, "playbooks", "Start here")
	if len(pbs) != 1 {
		t.Fatalf("playbooks: %d", len(pbs))
	}
	pb, _ := s.GetItem(pbs[0].ID)
	if existing.Ref == "" || pb.Content != "Read "+existing.Ref+" first." {
		t.Fatalf("body = %q, want the existing ref %q", pb.Content, existing.Ref)
	}
}

func TestSeedTemplate_RefTitleFallback(t *testing.T) {
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Refs fallback 4918")
	tmpl := task4918Template(t)
	// The keyed seed's collection is not in the workspace: it makes no item.
	var kept []collections.DefaultCollection
	for _, c := range tmpl.Collections {
		if c.Slug != "docs" {
			kept = append(kept, c)
		}
	}
	tmpl.Collections = kept
	if err := s.SeedFromTemplateForTesting(ws.ID, "example", &tmpl); err != nil {
		t.Fatal(err)
	}
	pbs := task4918Item(t, s, ws.ID, "playbooks", "Start here")
	if len(pbs) != 1 {
		t.Fatalf("playbooks: %d", len(pbs))
	}
	pb, _ := s.GetItem(pbs[0].ID)
	if pb.Content != "Read How we work first." || strings.Contains(pb.Content, "{{ref:") {
		t.Fatalf("body = %q, want the title", pb.Content)
	}
}
