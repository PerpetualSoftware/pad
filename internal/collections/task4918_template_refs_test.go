package collections

import (
	"encoding/json"
	"strings"
	"testing"
	"testing/fstest"
)

// TASK-4918: a template may ship a start playbook, key its seeds, refer to an
// earlier seed's ref with {{ref:<key>}}, and carry an operating doc.

func task4918FS(manifest string, bodies map[string]string) fstest.MapFS {
	f := fstest.MapFS{
		"index.json":            {Data: []byte(`["example"]`)},
		"example/template.json": {Data: []byte(manifest)},
		"example/body.md":       {Data: []byte("x\n")},
	}
	for name, body := range bodies {
		f["example/"+name] = &fstest.MapFile{Data: []byte(body + "\n")}
	}
	return f
}

const task4918Playbooks = `{"use":"playbooks","sort_order":1,"triggers":["manual"],"scopes":["all"]}`

func task4918Load(t *testing.T, manifest string, bodies map[string]string) (WorkspaceTemplate, error) {
	t.Helper()
	got, err := loadTemplates(task4918FS(`{"name":"example",`+manifest[1:], bodies))
	if err != nil {
		return WorkspaceTemplate{}, err
	}
	return got[0], nil
}

func TestTemplateManifest_RejectsBadStart(t *testing.T) {
	noSlot := `{"name":"Playbooks","slug":"playbooks","traits":{"artifact_kind":{"kind":"playbook"}},"schema":{"fields":[{"key":"status","type":"select","options":["active"]}]}}`
	for _, tc := range []struct{ name, manifest, message string }{
		{"bad value", `{"collections":[` + task4918Playbooks + `],"playbooks":[{"key":"p","title":"P","body":"example/body.md","fields":{"start":"always"}}]}`, `start must be "run" or "offer"`},
		{"on a convention", `{"collections":[` + task4918Playbooks + `],"conventions":[{"key":"c","title":"C","body":"example/body.md","fields":{"start":"run"}}]}`, "only allowed on a playbook"},
		{"on a seed item", `{"collections":[` + task4918Playbooks + `],"seed_items":[{"collection":"playbooks","title":"S","fields":{"start":"run"}}]}`, "only allowed on a playbook"},
		{"two start playbooks", `{"collections":[` + task4918Playbooks + `],"playbooks":[{"key":"a","title":"A","body":"example/body.md","fields":{"start":"run"}},{"key":"b","title":"B","body":"example/body.md","fields":{"start":"offer"}}]}`, "more than one start playbook"},
		{"no playbook collection", `{"playbooks":[{"key":"p","title":"P","body":"example/body.md","fields":{"start":"run"}}]}`, "declaring the start select"},
		{"collection without the slot", `{"collections":[` + noSlot + `],"playbooks":[{"key":"p","title":"P","body":"example/body.md","fields":{"start":"run"}}]}`, "declaring the start select"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := task4918Load(t, tc.manifest, nil)
			if err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("expected %q error, got %v", tc.message, err)
			}
		})
	}
	// The accepted shape loads, and keeps start in the playbook's fields.
	got, err := task4918Load(t, `{"collections":[`+task4918Playbooks+`],"playbooks":[{"key":"p","title":"P","body":"example/body.md","fields":{"start":"run","status":"active"}}]}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Playbooks[0].Fields, `"start":"run"`) {
		t.Fatalf("start lost: %s", got.Playbooks[0].Fields)
	}
}

func TestTemplateManifest_RefPlaceholderErrors(t *testing.T) {
	base := `{"collections":[{"use":"defaults"}],"seed_items":[{"key":"intro","collection":"docs","title":"Intro","body":"example/intro.md"}],"conventions":[{"key":"c/one","title":"One","body":"example/conv.md"}],"playbooks":[{"key":"p/one","title":"Run","body":"example/pb.md"}]}`
	for _, tc := range []struct {
		name    string
		bodies  map[string]string
		message string
	}{
		{"malformed unclosed", map[string]string{"intro.md": "x", "conv.md": "see {{ref:intro", "pb.md": "y"}, "malformed"},
		{"malformed key", map[string]string{"intro.md": "x", "conv.md": "see {{ref:Intro Doc}}", "pb.md": "y"}, "malformed"},
		{"unknown", map[string]string{"intro.md": "x", "conv.md": "see {{ref:nope}}", "pb.md": "y"}, `unknown seed key "nope"`},
		{"forward", map[string]string{"intro.md": "x", "conv.md": "see {{ref:p/one}}", "pb.md": "y"}, "not created before it"},
		{"self", map[string]string{"intro.md": "x", "conv.md": "y", "pb.md": "see {{ref:p/one}}"}, "not created before it"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := task4918Load(t, base, tc.bodies)
			if err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("expected %q error, got %v", tc.message, err)
			}
		})
	}
	ok := map[string]string{"intro.md": "x", "conv.md": "see {{ref:intro}}", "pb.md": "see {{ref:intro}} and {{ref:c/one}}"}
	if _, err := task4918Load(t, base, ok); err != nil {
		t.Errorf("backward refs refused: %v", err)
	}
	t.Run("in fields", func(t *testing.T) {
		m := `{"collections":[{"use":"defaults"}],"seed_items":[{"key":"intro","collection":"docs","title":"Intro"}],"playbooks":[{"key":"p/one","title":"Run","body":"example/body.md","fields":{"note":"{{ref:intro}}"}}]}`
		_, err := task4918Load(t, m, nil)
		if err == nil || !strings.Contains(err.Error(), "placeholder in fields") {
			t.Fatalf("expected fields error, got %v", err)
		}
	})
	t.Run("inlined operating doc", func(t *testing.T) {
		m := `{"collections":[` + task4918Playbooks + `],"operating_doc":{"key":"how","title":"How","body":"example/doc.md"},"playbooks":[{"key":"p/one","title":"Run","body":"example/pb.md","fields":{"start":"run"}}]}`
		_, err := task4918Load(t, m, map[string]string{"doc.md": "doc", "pb.md": "read {{ref:how}}"})
		if err == nil || !strings.Contains(err.Error(), "inlined") {
			t.Fatalf("expected inlined error, got %v", err)
		}
	})
}

func TestTemplateManifest_SeedItemKey(t *testing.T) {
	got, err := task4918Load(t, `{"collections":[{"use":"docs","sort_order":0}],"seed_items":[{"key":"intro/doc-1","collection":"docs","title":"Intro"},{"collection":"docs","title":"Plain"}]}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.SeedItems[0].Key != "intro/doc-1" || got.SeedItems[1].Key != "" {
		t.Fatalf("keys: %+v", got.SeedItems)
	}
	// An unkeyed seed item encodes exactly as before, so the golden holds.
	b, _ := json.Marshal(got.SeedItems[1])
	if strings.Contains(string(b), `"Key"`) {
		t.Fatalf("an unkeyed seed item encodes a key: %s", b)
	}
	for _, tc := range []struct{ name, manifest, message string }{
		{"bad shape", `{"collections":[{"use":"docs","sort_order":0}],"seed_items":[{"key":"Intro","collection":"docs","title":"I"}]}`, "invalid key"},
		{"trailing separator", `{"collections":[{"use":"docs","sort_order":0}],"seed_items":[{"key":"intro/","collection":"docs","title":"I"}]}`, "invalid key"},
		{"duplicate across seeds", `{"collections":[{"use":"defaults"}],"seed_items":[{"key":"p/one","collection":"docs","title":"I"}],"playbooks":[{"key":"p/one","title":"Run","body":"example/body.md"}]}`, `duplicate seed key "p/one"`},
		{"undeclared collection", `{"collections":[{"use":"docs","sort_order":0}],"seed_items":[{"key":"intro","collection":"tasks","title":"I"}]}`, "not declared"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := task4918Load(t, tc.manifest, nil)
			if err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("expected %q error, got %v", tc.message, err)
			}
		})
	}
}

func TestTemplateManifest_OperatingDocInDocs(t *testing.T) {
	for name, colls := range map[string]string{
		"docs":     `{"use":"docs","sort_order":0},` + task4918Playbooks,
		"defaults": `{"use":"defaults"}`,
	} {
		t.Run(name, func(t *testing.T) {
			m := `{"collections":[` + colls + `],"seed_items":[{"collection":"docs","title":"Sample"}],"operating_doc":{"key":"how","title":"How we work","body":"example/doc.md","fields":{"status":"published"}},"playbooks":[{"key":"p/start","title":"Start","body":"example/pb.md","fields":{"start":"run"}}]}`
			got, err := task4918Load(t, m, map[string]string{"doc.md": "the doc", "pb.md": "read {{ref:how}}"})
			if err != nil {
				t.Fatal(err)
			}
			if len(got.SeedItems) != 2 {
				t.Fatalf("seed items: %+v", got.SeedItems)
			}
			doc := got.SeedItems[0]
			if doc.CollectionSlug != "docs" || doc.Key != "how" || doc.Title != "How we work" || doc.Content != "the doc" || doc.Fields != `{"status":"published"}` {
				t.Fatalf("operating doc seed: %+v", doc)
			}
			if got.Playbooks[0].Content != "read {{ref:how}}" {
				t.Fatalf("start playbook body changed: %q", got.Playbooks[0].Content)
			}
		})
	}
	// An inline collection slugged docs is not a docs collection: with no
	// start playbook the doc has nowhere to go.
	inline := `{"collections":[{"name":"Docs","slug":"docs"}],"operating_doc":{"key":"how","title":"How","body":"example/body.md"}}`
	if _, err := task4918Load(t, inline, nil); err == nil || !strings.Contains(err.Error(), "needs a docs collection or a start playbook") {
		t.Fatalf("inline docs accepted: %v", err)
	}
}

func TestTemplateManifest_OperatingDocInlined(t *testing.T) {
	m := `{"collections":[` + task4918Playbooks + `],"operating_doc":{"key":"how","title":"How","body":"example/doc.md"},"playbooks":[{"key":"p/other","title":"Other","body":"example/body.md"},{"key":"p/start","title":"Start","body":"example/pb.md","fields":{"start":"offer"}}]}`
	got, err := task4918Load(t, m, map[string]string{"doc.md": "the doc", "pb.md": "the steps"})
	if err != nil {
		t.Fatal(err)
	}
	want := "## Step 1: How this workspace works\n\nthe doc\n\n## Step 2 onward\n\nthe steps"
	if got.Playbooks[1].Content != want {
		t.Fatalf("composed body:\n%q\nwant\n%q", got.Playbooks[1].Content, want)
	}
	if got.Playbooks[0].Content != "x" || len(got.SeedItems) != 0 {
		t.Fatalf("other seeds changed: %+v", got)
	}
	noStart := `{"collections":[` + task4918Playbooks + `],"operating_doc":{"key":"how","title":"How","body":"example/doc.md"},"playbooks":[{"key":"p/other","title":"Other","body":"example/body.md"}]}`
	if _, err := task4918Load(t, noStart, map[string]string{"doc.md": "the doc"}); err == nil || !strings.Contains(err.Error(), "needs a docs collection or a start playbook") {
		t.Fatalf("expected placement error, got %v", err)
	}
}

// An operating doc cannot be inlined into a library start playbook. The seed
// keeps the library's key, so a changed body would name a second text under
// it, and a later library update would replace the body, dropping the doc.
func TestTemplateManifest_OperatingDocNotInlinedIntoLibrary(t *testing.T) {
	m := `{"collections":[` + task4918Playbooks + `],"operating_doc":{"key":"how","title":"How","body":"example/doc.md"},"playbooks":[{"from_library":"Onboard a workspace","fields":{"start":"offer"}}]}`
	if _, err := task4918Load(t, m, map[string]string{"doc.md": "the doc"}); err == nil || !strings.Contains(err.Error(), "library playbook") {
		t.Fatalf("expected a refusal to inline into a library playbook, got %v", err)
	}
}

// A library update never sets or clears start, so start is outside the hash.
func TestBuiltinHash_IgnoresStart(t *testing.T) {
	e, _ := LookupBuiltin("playbook/ship")
	h := e.Hash()
	var fields map[string]any
	if err := json.Unmarshal([]byte(e.Fields), &fields); err != nil {
		t.Fatal(err)
	}
	fields["start"] = "run"
	b, _ := json.Marshal(fields)
	withStart := e
	withStart.Fields = string(b)
	if withStart.Hash() != h {
		t.Error("start moved the hash")
	}
	for _, k := range withStart.UpdateFieldKeys() {
		if k == "start" {
			t.Error("start is an update field")
		}
	}
	if ih, _ := e.ItemStateHash(e.Content, string(b)); ih != h {
		t.Error("an item's start moved its state hash")
	}
}

// Guard: nothing Pad ships carries a placeholder today. A shipped body that
// gains one loses its built-in origin, so that must be a deliberate change.
func TestRefPlaceholder_NoShippedBody(t *testing.T) {
	check := func(where, body string) {
		if strings.Contains(body, "{{ref:") {
			t.Errorf("%s carries a {{ref:}} placeholder", where)
		}
	}
	for _, cat := range ConventionLibrary() {
		for _, c := range cat.Conventions {
			check("library convention "+c.Title, c.Content)
		}
	}
	for _, cat := range PlaybookLibrary() {
		for _, p := range cat.Playbooks {
			check("library playbook "+p.Title, p.Content)
		}
	}
	o := OnboardSeedPlaybook()
	check("onboard seed", o.Content+o.Fields)
	for _, tpl := range ListAllTemplates() {
		for _, s := range tpl.SeedItems {
			check(tpl.Name+" seed item "+s.Title, s.Content+s.Fields)
		}
		for _, c := range tpl.Conventions {
			check(tpl.Name+" convention "+c.Title, c.Content+c.Fields)
		}
		for _, p := range tpl.Playbooks {
			check(tpl.Name+" playbook "+p.Title, p.Content+p.Fields)
		}
	}
}

// A from_library seed may carry a fields overlay that sets start, and only
// start; the start checks apply to it like any other seed.
func TestTemplateManifest_LibraryStartOverlay(t *testing.T) {
	got, err := task4918Load(t, `{"collections":[`+task4918Playbooks+`],"playbooks":[{"from_library":"Onboard a workspace","fields":{"start":"offer"}}]}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	lib := seedPlaybookFromLibrary(OnboardPlaybook())
	pb := got.Playbooks[0]
	if v, has, _ := seedStart(pb.Fields); !has || v != "offer" || pb.Key != lib.Key || pb.Content != lib.Content {
		t.Fatalf("overlay seed: %+v", pb)
	}
	if (BuiltinEntry{Key: pb.Key, Content: pb.Content, Fields: pb.Fields}).Hash() != (BuiltinEntry{Key: lib.Key, Content: lib.Content, Fields: lib.Fields}).Hash() {
		t.Error("the start overlay moved the built-in hash")
	}
	for _, tc := range []struct{ name, manifest, message string }{
		{"other key", `{"collections":[` + task4918Playbooks + `],"playbooks":[{"from_library":"Onboard a workspace","fields":{"status":"draft"}}]}`, "may only set start"},
		{"bad value", `{"collections":[` + task4918Playbooks + `],"playbooks":[{"from_library":"Onboard a workspace","fields":{"start":"always"}}]}`, `start must be "run" or "offer"`},
		{"convention", `{"collections":[` + task4918Playbooks + `],"conventions":[{"from_library":"Conventional commit format","fields":{"start":"run"}}]}`, "only allowed on a playbook"},
		{"no start select", `{"playbooks":[{"from_library":"Onboard a workspace","fields":{"start":"offer"}}]}`, "declaring the start select"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := task4918Load(t, tc.manifest, nil)
			if err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("expected %q error, got %v", tc.message, err)
			}
		})
	}
}

// The blank template, and only it, ships a start playbook: onboard, offered.
func TestTemplates_OnlyBlankSeedsStart(t *testing.T) {
	for _, tpl := range ListAllTemplates() {
		var starts []SeedPlaybook
		for _, p := range tpl.Playbooks {
			if _, has, _ := seedStart(p.Fields); has {
				starts = append(starts, p)
			}
		}
		if tpl.Name != "blank" {
			if len(starts) != 0 {
				t.Errorf("template %s seeds a start playbook", tpl.Name)
			}
			continue
		}
		if len(starts) != 1 || starts[0].Key != "playbook/onboard" {
			t.Fatalf("blank start playbooks: %+v", starts)
		}
		if v, _, _ := seedStart(starts[0].Fields); v != "offer" {
			t.Fatalf("blank onboard start = %v", v)
		}
		e, _ := LookupBuiltin("playbook/onboard")
		if (BuiltinEntry{Key: starts[0].Key, Content: starts[0].Content, Fields: starts[0].Fields}).Hash() != e.Hash() {
			t.Error("blank's onboard seed is not the registered onboard text")
		}
	}
}
