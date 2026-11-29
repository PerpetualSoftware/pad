package collections

import (
	"strings"
	"testing"
	"testing/fstest"
)

func manifestTestFS(manifest string) fstest.MapFS {
	return fstest.MapFS{
		"index.json":            {Data: []byte(`["example"]`)},
		"example/template.json": {Data: []byte(manifest)},
		"example/body.md":       {Data: []byte("x\n")},
	}
}

func TestTemplateManifests_RejectUnknownKeys(t *testing.T) {
	for name, manifest := range map[string]string{
		"template":     `{"name":"example","extra":true}`,
		"convention":   `{"name":"example","conventions":[{"body":"example/body.md","extra":true}]}`,
		"playbook":     `{"name":"example","playbooks":[{"body":"example/body.md","extra":true}]}`,
		"seed item":    `{"name":"example","seed_items":[{"extra":true}]}`,
		"schema field": `{"name":"example","collections":[{"schema":{"fields":[{"key":"status","extra":true}]}}]}`,
		"settings":     `{"name":"example","collections":[{"settings":{"extra":true}}]}`,
		"traits":       `{"name":"example","collections":[{"traits":{"extra":true}}]}`,
		"builder":      `{"name":"example","collections":[{"use":"tasks","sort_order":0,"extra":true}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadTemplates(manifestTestFS(manifest))
			if err == nil || !strings.Contains(err.Error(), `unknown field "extra"`) {
				t.Fatalf("expected unknown field error, got %v", err)
			}
		})
	}
}

func TestTemplateManifests_RejectInvalidData(t *testing.T) {
	for _, tc := range []struct{ name, manifest, message string }{
		{"unknown use", `{"collections":[{"use":"unknown","sort_order":0}]}`, "unknown builder"},
		{"both seed sources", `{"conventions":[{"body":"example/body.md","from_library":"Conventional commit format"}]}`, "exactly one"},
		{"both playbook sources", `{"playbooks":[{"body":"example/body.md","from_library":"Plan a new initiative"}]}`, "exactly one"},
		{"neither seed source", `{"conventions":[{}]}`, "exactly one"},
		{"missing body", `{"seed_items":[{"body":"example/missing.md"}]}`, "missing.md"},
		{"parent body", `{"seed_items":[{"body":"example/../body.md"}]}`, "invalid body path"},
		{"absolute body", `{"seed_items":[{"body":"/body.md"}]}`, "invalid body path"},
		{"missing convention", `{"conventions":[{"from_library":"no such convention"}]}`, "unknown library convention"},
		{"missing playbook", `{"playbooks":[{"from_library":"no such playbook"}]}`, "unknown library playbook"},
		{"tasks triggers", `{"collections":[{"use":"tasks","sort_order":0,"triggers":[]}]}`, "unknown field"},
		{"docs scopes", `{"collections":[{"use":"docs","sort_order":0,"scopes":[]}]}`, "unknown field"},
		{"defaults sort", `{"collections":[{"use":"defaults","sort_order":0}]}`, "unknown field"},
		{"missing triggers", `{"collections":[{"use":"conventions","sort_order":0,"scopes":[]}]}`, "triggers and scopes"},
		{"missing scopes", `{"collections":[{"use":"playbooks","sort_order":0,"triggers":[]}]}`, "triggers and scopes"},
		{"missing sort", `{"collections":[{"use":"tasks"}]}`, "sort_order"},
		{"library overrides", `{"conventions":[{"from_library":"Conventional commit format","title":"override"}]}`, "from_library"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manifest := `{"name":"example",` + tc.manifest[1:]
			_, err := loadTemplates(manifestTestFS(manifest))
			if err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("expected %q error, got %v", tc.message, err)
			}
		})
	}
}

func TestTemplateManifests_IndexMatchesDirectories(t *testing.T) {
	for _, tc := range []struct {
		name    string
		change  func(fstest.MapFS)
		message string
	}{
		{"unlisted directory", func(f fstest.MapFS) { f["unlisted/template.json"] = &fstest.MapFile{Data: []byte(`{}`)} }, "unlisted directory"},
		{"missing directory", func(f fstest.MapFS) { f["index.json"].Data = []byte(`["example","missing"]`) }, "missing directory"},
		{"duplicate name", func(f fstest.MapFS) { f["index.json"].Data = []byte(`["example","example"]`) }, "duplicate"},
		{"name mismatch", func(f fstest.MapFS) { f["example/template.json"].Data = []byte(`{"name":"different"}`) }, "name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := manifestTestFS(`{"name":"example"}`)
			tc.change(f)
			_, err := loadTemplates(f)
			if err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("expected %q error, got %v", tc.message, err)
			}
		})
	}
}

func TestTemplateManifests_BodyTrim(t *testing.T) {
	for _, tc := range []struct{ body, want string }{{"x\n\n", "x\n"}, {"x", "x"}} {
		t.Run(tc.body, func(t *testing.T) {
			f := manifestTestFS(`{"name":"example","conventions":[{"body":"example/body.md"}],"playbooks":[{"body":"example/body.md"}],"seed_items":[{"body":"example/body.md"},{}]}`)
			f["example/body.md"].Data = []byte(tc.body)
			got, err := loadTemplates(f)
			if err != nil {
				t.Fatal(err)
			}
			if got[0].Conventions[0].Content != tc.want || got[0].Playbooks[0].Content != tc.want || got[0].SeedItems[0].Content != tc.want || got[0].SeedItems[1].Content != "" {
				t.Fatalf("incorrect body trim: %+v", got[0])
			}
		})
	}
}

func TestTemplateManifests_PreserveFieldsAndSlices(t *testing.T) {
	f := manifestTestFS(`{"name":"example","conventions":[],"seed_items":[{"fields": { "z":"\u003c", "a":"<>&" }}]}`)
	got, err := loadTemplates(f)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].SeedItems[0].Fields != `{"z":"\u003c","a":"<>&"}` {
		t.Fatalf("fields changed: %s", got[0].SeedItems[0].Fields)
	}
	if got[0].Conventions == nil || got[0].Playbooks != nil || got[0].Collections != nil {
		t.Fatalf("nil/empty slices changed: %+v", got[0])
	}
}
