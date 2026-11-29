package mcp

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
)

func TestChatGPTProjection_OverviewKeepsStart(t *testing.T) {
	raw := `{"start":{"ref":"PLAYB-1","title":"Begin","invocation_slug":"begin","mode":"run","role":"implementer","session_tracked":true,"pending":true,"conflicts":["PLAYB-2","PLAYB-3"],"directive":"Run Begin before other work.","secret":"x"}}`
	var input map[string]any
	if err := json.Unmarshal([]byte(raw), &input); err != nil {
		t.Fatal(err)
	}
	got := projectChatGPTResult(ChatGPTTool{Name: "get_workspace_overview"}, nil, structuredResult(input, raw))
	want := input["start"].(map[string]any)
	delete(want, "secret")
	start := got.StructuredContent.(map[string]any)["start"]
	if !reflect.DeepEqual(start, want) {
		t.Errorf("projected start = %#v, want %#v", start, want)
	}
}

// Every ChatGPT tool has a response allow-list (TASK-3321 U3); a tool
// without one would fail closed at runtime, so it fails here first.
func TestChatGPTProjection_EveryToolHasAShape(t *testing.T) {
	for _, e := range ChatGPTCatalog {
		if _, ok := chatGPTResponseShapes[e.Name]; !ok {
			t.Errorf("%s has no response shape", e.Name)
		}
	}
	for name := range chatGPTResponseShapes {
		found := false
		for _, e := range ChatGPTCatalog {
			found = found || e.Name == name
		}
		if !found {
			t.Errorf("response shape for %s names no ChatGPT tool (stale)", name)
		}
	}
}

// An allow-list: a key the shape does not name is dropped, so a field added
// to an item tomorrow does not reach ChatGPT by default.
func TestChatGPTProjection_UnknownKeysAreDropped(t *testing.T) {
	in := map[string]any{"ref": "TASK-1", "title": "T", "a_new_internal_field": "x", "fields": map[string]any{"status": "open"}}
	got := itemShape.apply(in).(map[string]any)
	if _, leaked := got["a_new_internal_field"]; leaked {
		t.Errorf("an unlisted key passed the allow-list: %v", got)
	}
	if got["ref"] != "TASK-1" || got["fields"].(map[string]any)["status"] != "open" {
		t.Errorf("listed keys were not kept: %v", got)
	}
}

// A plan-limit refusal reaches ChatGPT without its upgrade text or billing
// link (OpenAI's no-upsell rule); other errors pass unchanged.
func TestChatGPTProjection_PlanLimitIsNeutral(t *testing.T) {
	upsell := NewErrorResult(ErrorPayload{
		Code:    ErrPlanLimitExceeded,
		Message: "You've reached the items limit on the free plan.",
		Hint:    "Upgrade to Pro at /settings/billing to remove this limit.",
	})
	got := projectChatGPTResult(ChatGPTTool{Name: "create_item"}, nil, upsell)
	b, _ := json.Marshal(got)
	for _, banned := range []string{"Upgrade", "Pro", "/settings/billing", "free plan"} {
		if strings.Contains(string(b), banned) {
			t.Errorf("the ChatGPT plan-limit refusal still says %q: %s", banned, b)
		}
	}
	if !got.IsError || !strings.Contains(string(b), string(ErrPlanLimitExceeded)) {
		t.Errorf("the refusal lost its error code or flag: %s", b)
	}
}

// Other errors keep their code, message and hint, lose any other member,
// and have ids masked.
func TestChatGPTProjection_ErrorsAreMinimized(t *testing.T) {
	src := NewErrorResult(ErrorPayload{
		Code:                ErrNotFound,
		Message:             "item 9b1c0a6e-1111-4222-8333-444455556666 not found",
		Hint:                "check the ref",
		Field:               "owner 9b1c0a6e-1111-4222-8333-444455556666",
		Expected:            "an item in 9b1c0a6e-1111-4222-8333-444455556666",
		AvailableWorkspaces: []WorkspaceHint{{Slug: "acme", Name: "Acme Launch"}},
		Details:             json.RawMessage(`{"assigned_user_email":"a@b.co"}`),
	})
	got := projectChatGPTResult(ChatGPTTool{Name: "get_item"}, nil, src)
	b, _ := json.Marshal(got)
	if !got.IsError || !strings.Contains(string(b), string(ErrNotFound)) || !strings.Contains(string(b), "check the ref") {
		t.Errorf("the error lost its code, flag or hint: %s", b)
	}
	// What a caller recovers with survives: the workspace list.
	if !strings.Contains(string(b), `"slug":"acme"`) || !strings.Contains(string(b), "Acme Launch") {
		t.Errorf("available_workspaces did not survive: %s", b)
	}
	if strings.Contains(string(b), "9b1c0a6e") || strings.Contains(string(b), "a@b.co") || strings.Contains(string(b), "details") {
		t.Errorf("the error still carries ids, emails or details: %s", b)
	}
}

// A success that is not JSON fails closed; archive_item, whose source
// answers no body, confirms without echoing an id.
func TestChatGPTProjection_NonJSONFailsClosed(t *testing.T) {
	if got := projectChatGPTResult(ChatGPTTool{Name: "get_item"}, nil, textResult("plain words")); !got.IsError {
		t.Errorf("a non-JSON success passed through: %+v", got)
	}
	got := projectChatGPTResult(ChatGPTTool{Name: "archive_item"},
		map[string]any{"ref": "9b1c0a6e-1111-4222-8333-444455556666"}, textResult(""))
	b, _ := json.Marshal(got.StructuredContent)
	if strings.Contains(string(b), "9b1c0a6e") || !strings.Contains(string(b), `"archived":true`) {
		t.Errorf("archive answer = %s, want archived:true without the id", b)
	}
}

// The text fallback is rewritten from the projected value, so a client that
// reads only text does not see what the structured content dropped.
func TestChatGPTProjection_TextFallbackIsProjected(t *testing.T) {
	raw := `{"ref":"TASK-1","id":"9b1c0a6e-1111-4222-8333-444455556666","assigned_user_email":"a@b.co"}`
	var v any
	_ = json.Unmarshal([]byte(raw), &v)
	got := projectChatGPTResult(ChatGPTTool{Name: "get_item"}, nil, structuredResult(v, raw))
	text := got.Content[0].(mcp.TextContent).Text
	if strings.Contains(text, "a@b.co") || strings.Contains(text, "9b1c0a6e") {
		t.Errorf("text fallback not projected: %s", text)
	}
}

// A display name that is an email address reaches ChatGPT as "a Pad user"
// in every person field, and nowhere else is a name touched (TASK-3321).
func TestChatGPTProjection_EmailShapedNamesAreMasked(t *testing.T) {
	v := map[string]any{
		"user":       map[string]any{"name": "jane@example.com"},
		"workspace":  map[string]any{"name": "Acme Launch"},
		"author":     "jane@example.com",
		"actor_name": "Jane Doe",
		"by_role":    []any{map[string]any{"role_name": "Dev", "assigned_users": []any{"jane@example.com", "Sam"}}},
	}
	maskEmailShapedNames(v, "")
	b, _ := json.Marshal(v)
	if strings.Contains(string(b), "@") {
		t.Errorf("an email-shaped name survived: %s", b)
	}
	for _, keep := range []string{"Acme Launch", "Jane Doe", `"Sam"`} {
		if !strings.Contains(string(b), keep) {
			t.Errorf("an ordinary name %s was masked: %s", keep, b)
		}
	}
}

// The mount's prerequisite gate (TASK-3321 U2b): the catalog is ready only
// when every tool has a response shape.
func TestChatGPTCatalogReady_RefusesAMissingShape(t *testing.T) {
	if err := ChatGPTCatalogReady(); err != nil {
		t.Fatalf("the shipped catalog is not ready: %v", err)
	}
	saved := chatGPTResponseShapes["get_item"]
	delete(chatGPTResponseShapes, "get_item")
	t.Cleanup(func() { chatGPTResponseShapes["get_item"] = saved })
	if err := ChatGPTCatalogReady(); err == nil {
		t.Fatal("a catalog with a tool lacking a response shape was reported ready")
	}
}
