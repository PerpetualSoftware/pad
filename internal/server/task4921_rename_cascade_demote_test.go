package server

import (
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func TestTask4921_RenameCascadeDemote(t *testing.T) {
	for _, tc := range []struct {
		name  string
		mode  string
		owner bool
	}{
		{"EditorRenameDemotesLinker", "run", false},
		{"OwnerRenameDemotesLinker", "run", true},
		{"OfferLinkerUnchanged", "offer", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStartFixture(t)
			linker := startBody(t, f, f.item(t, "Begin", tc.mode, "active", ""), "Run [[Target]] first")
			target := f.item(t, "Target", "", "draft", "")
			token := f.token
			if !tc.owner {
				token = startEditor(t, f)
			}
			rr := f.request("PATCH", "/items/"+target.Ref, "", token, map[string]any{"title": "Renamed"})
			if rr.Code != 200 {
				t.Fatalf("rename: %d %s", rr.Code, rr.Body.String())
			}
			got, err := f.srv.store.GetItem(linker.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Content != "Run [[Renamed]] first" {
				t.Errorf("body = %q", got.Content)
			}
			if startMode(got) != "offer" {
				t.Errorf("start = %q, want offer", startMode(got))
			}
			if tc.mode == "run" {
				assertStartActivity(t, f.srv, linker.ID, "system")
			} else {
				acts, err := f.srv.store.ListDocumentActivity(linker.ID, models.ActivityListParams{})
				if err != nil {
					t.Fatal(err)
				}
				n := 0
				for _, a := range acts {
					if strings.Contains(a.Metadata, "start: run → offer") {
						n++
					}
				}
				if n != 0 {
					t.Fatalf("demotion activities = %d, want 0", n)
				}
			}
		})
	}

	t.Run("NonSlotCollectionUnchanged", func(t *testing.T) {
		f := newStartFixture(t)
		coll, err := f.srv.store.CreateCollection(f.ws.ID, models.CollectionCreate{Name: "Plain", Slug: "plain", Schema: `{"fields":[]}`, Traits: `{}`})
		if err != nil {
			t.Fatal(err)
		}
		linker, err := f.srv.store.CreateItem(f.ws.ID, coll.ID, models.ItemCreate{Title: "Begin", Fields: `{"start":"run"}`, Content: "See [[Target]]"})
		if err != nil {
			t.Fatal(err)
		}
		target := f.item(t, "Target", "", "draft", "")
		rr := f.request("PATCH", "/items/"+target.Ref, "", startEditor(t, f), map[string]any{"title": "Renamed"})
		if rr.Code != 200 {
			t.Fatalf("rename: %d %s", rr.Code, rr.Body.String())
		}
		got, err := f.srv.store.GetItem(linker.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Content != "See [[Renamed]]" || startMode(got) != "run" {
			t.Errorf("body = %q, start = %q", got.Content, startMode(got))
		}
		acts, err := f.srv.store.ListDocumentActivity(linker.ID, models.ActivityListParams{})
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, a := range acts {
			if strings.Contains(a.Metadata, "start: run → offer") {
				n++
			}
		}
		if n != 0 {
			t.Fatalf("demotion activities = %d, want 0", n)
		}
	})

	for _, tc := range []struct {
		name        string
		withContent bool
		wantMode    string
	}{
		{"SelfReferenceTitleOnlyRenameDemotes", false, "offer"},
		{"SelfReferenceTitleWithContentKeepsRun", true, "run"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStartFixture(t)
			it := startBody(t, f, f.item(t, "Begin", "run", "active", ""), "Loop back to [[Begin]]")
			body := map[string]any{"title": "Again"}
			if tc.withContent {
				body["content"] = "Loop back to [[Again]]"
			}
			rr := f.request("PATCH", "/items/"+it.Ref, "", f.token, body)
			if rr.Code != 200 {
				t.Fatalf("rename: %d %s", rr.Code, rr.Body.String())
			}
			got, err := f.srv.store.GetItem(it.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.Content != "Loop back to [[Again]]" || startMode(got) != tc.wantMode {
				t.Errorf("body = %q, start = %q, want %q", got.Content, startMode(got), tc.wantMode)
			}
			if !tc.withContent {
				assertStartActivity(t, f.srv, it.ID, "system")
			} else {
				acts, err := f.srv.store.ListDocumentActivity(it.ID, models.ActivityListParams{})
				if err != nil {
					t.Fatal(err)
				}
				n := 0
				for _, a := range acts {
					if strings.Contains(a.Metadata, "start: run → offer") {
						n++
					}
				}
				if n != 0 {
					t.Fatalf("demotion activities = %d, want 0", n)
				}
			}
		})
	}

	t.Run("DemoteKeepsOtherValues", func(t *testing.T) {
		f := newStartFixture(t)
		linker, err := f.srv.store.CreateItem(f.ws.ID, f.coll.ID, models.ItemCreate{
			Title: "Begin", Content: "Run [[Target]] first",
			Fields: `{"start":"run","status":"active","invocation_slug":"begin","n":9007199254740993}`,
		})
		if err != nil {
			t.Fatal(err)
		}
		target := f.item(t, "Target", "", "draft", "")
		rr := f.request("PATCH", "/items/"+target.Ref, "", startEditor(t, f), map[string]any{"title": "Renamed"})
		if rr.Code != 200 {
			t.Fatalf("rename: %d %s", rr.Code, rr.Body.String())
		}
		got, err := f.srv.store.GetItem(linker.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Content != "Run [[Renamed]] first" {
			t.Errorf("body = %q", got.Content)
		}
		if !strings.Contains(got.Fields, "9007199254740993") || startMode(got) != "offer" {
			t.Errorf("fields = %s, want preserved integer and start offer", got.Fields)
		}
		assertStartActivity(t, f.srv, linker.ID, "system")
	})
}

func TestTask4921_ArchivedCollectionDemotes(t *testing.T) {
	f := newStartFixture(t)
	linker := startBody(t, f, f.item(t, "Begin", "run", "active", ""), "Run [[Target]] first")
	plain, err := f.srv.store.CreateCollection(f.ws.ID, models.CollectionCreate{Name: "Plain", Slug: "plain", Schema: `{"fields":[]}`, Traits: `{}`})
	if err != nil {
		t.Fatal(err)
	}
	target, err := f.srv.store.CreateItem(f.ws.ID, plain.ID, models.ItemCreate{Title: "Target", Fields: `{}`})
	if err != nil {
		t.Fatal(err)
	}
	// The playbooks collection is a default one, which the archive API
	// refuses, so archive it directly: the cascade must still see its schema.
	if _, err := f.srv.store.DB().Exec(f.srv.store.D().Rebind(`UPDATE collections SET deleted_at = updated_at WHERE id = ?`), f.coll.ID); err != nil {
		t.Fatal(err)
	}
	rr := f.request("PATCH", "/items/"+target.Ref, "", startEditor(t, f), map[string]any{"title": "Renamed"})
	if rr.Code != 200 {
		t.Fatalf("rename: %d %s", rr.Code, rr.Body.String())
	}
	if _, err := f.srv.store.DB().Exec(f.srv.store.D().Rebind(`UPDATE collections SET deleted_at = NULL WHERE id = ?`), f.coll.ID); err != nil {
		t.Fatal(err)
	}
	got, err := f.srv.store.GetItem(linker.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Content != "Run [[Renamed]] first" || startMode(got) != "offer" {
		t.Fatalf("body = %q, start = %q, want rewritten and offer", got.Content, startMode(got))
	}
	assertStartActivity(t, f.srv, linker.ID, "system")
}
