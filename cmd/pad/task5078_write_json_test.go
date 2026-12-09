package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// TASK-5078: five write commands that are on the MCP surface printed text
// under --format json, so a stdio MCP caller got no object back. Each now
// prints the same object the remote transport returns. A refusal is not
// touched: it goes to stderr, exits non-zero and leaves stdout empty.

const movedItemJSON = `{
	"id": "i1", "workspace_id": "w1", "collection_id": "c-ideas",
	"collection_slug": "ideas", "ref": "IDEA-9", "title": "Moved thing", "slug": "moved-thing",
	"fields": "{\"status\":\"new\",\"n\":12}",
	"tags": "[\"a\"]",
	"warnings": {
		"not_unique": [{"key":"ext_id","value":"X-1","holder":"TASK-2","message":"ext_id X-1 was dropped: TASK-2 already holds it"}],
		"dropped_fields": ["effort"]
	}
}`

func moveStub(c recordedCall) (int, string) {
	if c.method == "POST" && strings.HasSuffix(c.path, "/items/TASK-5/move") {
		return 200, movedItemJSON
	}
	return 404, `{"error":{"code":"not_found","message":"no such route"}}`
}

func TestTASK5078_ItemMoveJSONIsTheMovedItem(t *testing.T) {
	out, stderr, err, calls := runSched(t, moveStub, "", "item", "move", "TASK-5", "ideas", "--format", "json")
	if err != nil {
		t.Fatalf("item move --format json: %v (stderr %q)", err, stderr)
	}
	if len(calls) != 1 {
		t.Fatalf("calls = %+v, want exactly the move", calls)
	}
	if strings.HasPrefix(out, "Moved ") || strings.Contains(out, "\n  dropped: ") {
		t.Errorf("JSON stdout carries the text lines:\n%s", out)
	}
	got := assertOneJSONValue(t, "item move", out).(map[string]any)
	fields, ok := got["fields"].(map[string]any)
	if !ok || fields["status"] != "new" {
		t.Fatalf("fields = %#v, want a native object with status new", got["fields"])
	}
	if tags, ok := got["tags"].([]any); !ok || len(tags) != 1 || tags[0] != "a" {
		t.Fatalf("tags = %#v, want a native array [a]", got["tags"])
	}
	if got["ref"] != "IDEA-9" || got["title"] != "Moved thing" {
		t.Fatalf("not the moved item: %v", got)
	}
	w, _ := got["warnings"].(map[string]any)
	nu, _ := w["not_unique"].([]any)
	if len(nu) != 1 {
		t.Fatalf("warnings = %#v, want one not_unique entry", got["warnings"])
	}
	if msg, _ := nu[0].(map[string]any)["message"].(string); !strings.Contains(msg, "TASK-2 already holds it") {
		t.Fatalf("not_unique message = %q", msg)
	}
	if df, _ := w["dropped_fields"].([]any); len(df) != 1 || df[0] != "effort" {
		t.Fatalf("dropped_fields = %#v", w["dropped_fields"])
	}
}

// The text output is unchanged.
func TestTASK5078_ItemMoveTextOutputUnchanged(t *testing.T) {
	out, stderr, err, _ := runSched(t, moveStub, "", "item", "move", "TASK-5", "ideas", "--format", "table")
	if err != nil {
		t.Fatalf("item move: %v (stderr %q)", err, stderr)
	}
	want := "Moved \"Moved thing\" to ideas\n  dropped: " + itemCopyLine("ext_id X-1 was dropped: TASK-2 already holds it") + "\n"
	if out != want {
		t.Fatalf("text output = %q, want %q", out, want)
	}
}

// With --format json, a refusal leaves stdout empty on every one of the five
// commands: the error and its hints are on stderr.
func TestTASK5078_JSONRefusalLeavesStdoutEmpty(t *testing.T) {
	artifactPath := filepath.Join(t.TempDir(), "a.pad.md")
	if err := os.WriteFile(artifactPath, []byte("---\nkind: convention\n---\nbody\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name       string
		args       []string
		reply      func(recordedCall) (int, string)
		wantStderr string
	}{
		{
			"item move: missing required field",
			[]string{"item", "move", "TASK-5", "bugs"},
			func(c recordedCall) (int, string) {
				if strings.HasSuffix(c.path, "/copy/preflight") {
					b, _ := json.Marshal(fullPreflight())
					return 200, string(b)
				}
				return 400, `{"error":{"code":"missing_required_fields","message":"Required fields missing: required field \"priority\" has no value"}}`
			},
			"--field",
		},
		{
			"item import: refused",
			[]string{"item", "import", artifactPath},
			apiError(400, "validation_failed", "artifact refused", ""),
			"artifact refused",
		},
		{
			"collection delete: default collection",
			[]string{"collection", "delete", "tasks"},
			apiError(409, "conflict", "cannot delete a default collection", ""),
			"cannot delete a default collection",
		},
		{
			"role delete: not found",
			[]string{"role", "delete", "ghost"},
			apiError(404, "not_found", "role not found", ""),
			"role not found",
		},
		{
			"workspace invite: plan limit",
			[]string{"workspace", "invite", "a@example.com"},
			func(recordedCall) (int, string) {
				return 403, `{"error":{"code":"plan_limit_exceeded","message":"member limit reached","details":{"limit":"members","current":3,"max":3}}}`
			},
			"member limit reached",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, stderr, err, _ := runSched(t, tc.reply, "", append(append([]string{}, tc.args...), "--format", "json")...)
			if err == nil {
				t.Fatalf("expected a refusal; stdout %q", out)
			}
			if out != "" {
				t.Fatalf("a refusal must leave stdout empty under --format json; got %q", out)
			}
			if !strings.Contains(stderr+err.Error(), tc.wantStderr) {
				t.Errorf("stderr %q / err %q lack %q", stderr, err, tc.wantStderr)
			}
		})
	}
}

func TestTASK5078_ItemImportNeverPrintsNullWarnings(t *testing.T) {
	artifactPath := filepath.Join(t.TempDir(), "a.pad.md")
	if err := os.WriteFile(artifactPath, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, body string
		want       []any
	}{
		{"null", `{"ref":"CONVE-1","slug":"c-1","warnings":null}`, []any{}},
		{"absent", `{"ref":"CONVE-1","slug":"c-1"}`, []any{}},
		{"present", `{"ref":"CONVE-1","slug":"c-1","warnings":["a foreign value was cleared"]}`, []any{"a foreign value was cleared"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, stderr, err, _ := runSched(t, func(recordedCall) (int, string) { return 201, tc.body }, "", "item", "import", artifactPath, "--format", "json")
			if err != nil {
				t.Fatalf("item import: %v (stderr %q)", err, stderr)
			}
			got := assertOneJSONValue(t, "item import", out).(map[string]any)
			if got["ref"] != "CONVE-1" || got["slug"] != "c-1" {
				t.Fatalf("result = %v", got)
			}
			if !reflect.DeepEqual(got["warnings"], tc.want) {
				t.Fatalf("warnings = %#v, want %#v (raw %s)", got["warnings"], tc.want, out)
			}
			if strings.Contains(out, "Imported ") {
				t.Errorf("text line in JSON stdout: %s", out)
			}
		})
	}
}

func TestTASK5078_WorkspaceInvitePassesTheResultThrough(t *testing.T) {
	const body = `{"invited":true,"code":"abc123","email":"a@example.com","role":"viewer","join_url":"https://pad.example/join/abc123"}`
	out, stderr, err, calls := runSched(t, func(recordedCall) (int, string) { return 201, body }, "", "workspace", "invite", "a@example.com", "--role", "viewer", "--format", "json")
	if err != nil {
		t.Fatalf("workspace invite: %v (stderr %q)", err, stderr)
	}
	if len(calls) != 1 || calls[0].path != "/workspaces/test/members/invite" {
		t.Fatalf("calls = %+v", calls)
	}
	got := assertOneJSONValue(t, "workspace invite", out)
	var want any
	_ = json.Unmarshal([]byte(body), &want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("invite JSON = %v, want the server result %v", got, want)
	}
	if strings.Contains(out, "Invited") || strings.Contains(out, "Share this link") {
		t.Errorf("text in JSON stdout: %s", out)
	}
}

func TestTASK5078_RoleAndCollectionDeleteShapes(t *testing.T) {
	t.Run("role delete", func(t *testing.T) {
		out, stderr, err, calls := runSched(t, func(recordedCall) (int, string) { return 200, `{"status":"deleted"}` }, "", "role", "delete", "reviewer", "--format", "json")
		if err != nil {
			t.Fatalf("role delete: %v (stderr %q)", err, stderr)
		}
		if len(calls) != 1 || calls[0].method != "DELETE" || calls[0].path != "/workspaces/test/agent-roles/reviewer" {
			t.Fatalf("calls = %+v", calls)
		}
		if got := assertOneJSONValue(t, "role delete", out); !reflect.DeepEqual(got, map[string]any{"status": "deleted"}) {
			t.Fatalf("role delete JSON = %v, want {status: deleted}", got)
		}
	})
	t.Run("collection delete", func(t *testing.T) {
		out, stderr, err, calls := runSched(t, func(recordedCall) (int, string) { return 204, "" }, "", "collection", "delete", "experiments", "--format", "json")
		if err != nil {
			t.Fatalf("collection delete: %v (stderr %q)", err, stderr)
		}
		if len(calls) != 1 || calls[0].method != "DELETE" || calls[0].path != "/workspaces/test/collections/experiments" {
			t.Fatalf("calls = %+v", calls)
		}
		if got := assertOneJSONValue(t, "collection delete", out); !reflect.DeepEqual(got, map[string]any{"slug": "experiments", "archived": true}) {
			t.Fatalf("collection delete JSON = %v, want {slug: experiments, archived: true}", got)
		}
	})
	// The text output is unchanged.
	t.Run("text unchanged", func(t *testing.T) {
		out, _, err, _ := runSched(t, func(recordedCall) (int, string) { return 204, "" }, "", "collection", "delete", "experiments", "--format", "table")
		if err != nil || out != "Archived collection experiments (restore with: pad collection restore experiments)\n" {
			t.Fatalf("out=%q err=%v", out, err)
		}
		out, _, err, _ = runSched(t, func(recordedCall) (int, string) { return 200, `{"status":"deleted"}` }, "", "role", "delete", "reviewer", "--format", "table")
		if err != nil || out != "Deleted role reviewer\n" {
			t.Fatalf("out=%q err=%v", out, err)
		}
	})
}
