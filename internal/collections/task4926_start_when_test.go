package collections

import (
	"encoding/json"
	"strings"
	"testing"
)

// TASK-4926: a start playbook may carry start_when, the condition its start
// holds under. needs_onboarding is the only value.

func TestTemplateManifest_StartWhen(t *testing.T) {
	startOnly := `{"name":"Playbooks","slug":"playbooks","traits":{"artifact_kind":{"kind":"playbook"}},"schema":{"fields":[{"key":"status","type":"select","options":["active"]},{"key":"start","type":"select","options":["run","offer"]}]}}`
	for _, tc := range []struct{ name, manifest, message string }{
		{"bad value", `{"collections":[` + task4918Playbooks + `],"playbooks":[{"key":"p","title":"P","body":"example/body.md","fields":{"start":"offer","start_when":"always"}}]}`, `start_when must be "needs_onboarding"`},
		{"without start", `{"collections":[` + task4918Playbooks + `],"playbooks":[{"key":"p","title":"P","body":"example/body.md","fields":{"start_when":"needs_onboarding"}}]}`, "start_when needs start"},
		{"on a convention", `{"collections":[` + task4918Playbooks + `],"conventions":[{"key":"c","title":"C","body":"example/body.md","fields":{"start_when":"needs_onboarding"}}]}`, "start_when is only allowed on a playbook"},
		{"on a seed item", `{"collections":[` + task4918Playbooks + `],"seed_items":[{"collection":"playbooks","title":"S","fields":{"start_when":"needs_onboarding"}}]}`, "start_when is only allowed on a playbook"},
		{"collection without the select", `{"collections":[` + startOnly + `],"playbooks":[{"key":"p","title":"P","body":"example/body.md","fields":{"start":"offer","start_when":"needs_onboarding"}}]}`, "declaring the start_when select"},
		{"library overlay other key", `{"collections":[` + task4918Playbooks + `],"playbooks":[{"from_library":"Onboard a workspace","fields":{"start":"offer","status":"draft"}}]}`, "may only set start and start_when"},
		{"library overlay without start", `{"collections":[` + task4918Playbooks + `],"playbooks":[{"from_library":"Onboard a workspace","fields":{"start_when":"needs_onboarding"}}]}`, "start_when needs start"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := task4918Load(t, tc.manifest, nil)
			if err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("expected %q error, got %v", tc.message, err)
			}
		})
	}
	// A body seed and a library overlay both load and keep the condition, and
	// the overlay keeps the library's hash.
	got, err := task4918Load(t, `{"collections":[`+task4918Playbooks+`],"playbooks":[{"key":"p","title":"P","body":"example/body.md","fields":{"start":"offer","start_when":"needs_onboarding"}}]}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Playbooks[0].Fields, `"start_when":"needs_onboarding"`) {
		t.Fatalf("start_when lost: %s", got.Playbooks[0].Fields)
	}
	got, err = task4918Load(t, `{"collections":[`+task4918Playbooks+`],"playbooks":[{"from_library":"Onboard a workspace","fields":{"start":"offer","start_when":"needs_onboarding"}}]}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	pb := got.Playbooks[0]
	lib := seedPlaybookFromLibrary(OnboardPlaybook())
	if !strings.Contains(pb.Fields, `"start_when":"needs_onboarding"`) || pb.Key != lib.Key || pb.Content != lib.Content {
		t.Fatalf("overlay seed: %+v", pb)
	}
	if (BuiltinEntry{Key: pb.Key, Content: pb.Content, Fields: pb.Fields}).Hash() != (BuiltinEntry{Key: lib.Key, Content: lib.Content, Fields: lib.Fields}).Hash() {
		t.Error("the start_when overlay moved the built-in hash")
	}
}

// A library update never sets or clears start_when, so it is outside the hash.
func TestBuiltinHash_IgnoresStartWhen(t *testing.T) {
	e, _ := LookupBuiltin("playbook/onboard")
	h := e.Hash()
	var fields map[string]any
	if err := json.Unmarshal([]byte(e.Fields), &fields); err != nil {
		t.Fatal(err)
	}
	fields["start_when"] = "needs_onboarding"
	b, _ := json.Marshal(fields)
	with := e
	with.Fields = string(b)
	if with.Hash() != h {
		t.Error("start_when moved the hash")
	}
	for _, k := range with.UpdateFieldKeys() {
		if k == "start_when" {
			t.Error("start_when is an update field")
		}
	}
	if ih, _ := e.ItemStateHash(e.Content, string(b)); ih != h {
		t.Error("an item's start_when moved its state hash")
	}
}

// The blank template's onboard offer holds only while the workspace needs
// onboarding.
func TestTemplates_BlankOnboardStartWhen(t *testing.T) {
	tpl := GetTemplate("blank")
	if tpl == nil {
		t.Fatal("no blank template")
	}
	for _, p := range tpl.Playbooks {
		if p.Key != "playbook/onboard" {
			continue
		}
		var fields map[string]any
		if err := json.Unmarshal([]byte(p.Fields), &fields); err != nil {
			t.Fatal(err)
		}
		if fields["start"] != "offer" || fields["start_when"] != "needs_onboarding" {
			t.Fatalf("blank onboard fields: %v", fields)
		}
		return
	}
	t.Fatal("blank seeds no onboard playbook")
}

func TestSchemaHasStartWhen(t *testing.T) {
	enc := func(fields ...map[string]any) string {
		b, _ := json.Marshal(map[string]any{"fields": fields})
		return string(b)
	}
	sel := func(key string, opts ...string) map[string]any {
		return map[string]any{"key": key, "type": "select", "options": opts}
	}
	for _, tc := range []struct {
		name   string
		schema string
		want   bool
	}{
		{"declared", enc(sel("start", "run", "offer"), sel("start_when", "needs_onboarding")), true},
		{"absent", enc(sel("start", "run", "offer")), false},
		{"text field", enc(map[string]any{"key": "start_when", "type": "text"}), false},
		{"other options", enc(sel("start_when", "always")), false},
		{"unreadable", "{", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := SchemaHasStartWhen(tc.schema); got != tc.want {
				t.Fatalf("SchemaHasStartWhen = %v, want %v", got, tc.want)
			}
		})
	}
	c := playbooksCollection(1, []string{"manual"}, []string{"all"})
	b, _ := json.Marshal(c.Schema)
	if !SchemaHasStartWhen(string(b)) {
		t.Fatal("the playbooks builder does not declare start_when")
	}
}
