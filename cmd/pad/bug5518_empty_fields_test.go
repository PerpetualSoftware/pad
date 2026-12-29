package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// BUG-5518: stdio MCP passes an optional empty argument through as an empty
// flag value. That must leave the stored schema alone, not replace it with a
// schema that has no fields.
func TestBUG5518_CollectionUpdateIgnoresAnEmptySchemaFlag(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string // text the schema member must contain; "" = member absent
	}{
		{"empty fields", []string{"jobs", "--description", "New", "--fields", ""}, ""},
		{"blank fields", []string{"jobs", "--description", "New", "--fields", "  "}, ""},
		{"empty schema", []string{"jobs", "--description", "New", "--schema", ""}, ""},
		{"fields with a value", []string{"jobs", "--fields", "status:select:open,done"}, `"status"`},
		{"explicit clear", []string{"jobs", "--schema", `{"fields":[]}`}, `"fields":[]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var patches []map[string]any
			setupPushTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPatch {
					var body map[string]any
					_ = json.NewDecoder(r.Body).Decode(&body)
					mu.Lock()
					patches = append(patches, body)
					mu.Unlock()
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"id": "c1", "slug": "jobs", "name": "Jobs", "settings": "{}"})
			}))

			cmd := collectionsUpdateCmd()
			cmd.SetArgs(tc.args)
			cmd.SilenceUsage = true
			cmd.SilenceErrors = true
			if err := cmd.Execute(); err != nil {
				t.Fatalf("update: %v", err)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(patches) != 1 {
				t.Fatalf("PATCH count = %d, want 1", len(patches))
			}
			schema, present := patches[0]["schema"]
			if tc.want == "" {
				if present {
					t.Fatalf("sent a schema for an empty flag: %v", patches[0])
				}
				return
			}
			if s, _ := schema.(string); !strings.Contains(s, tc.want) {
				t.Fatalf("schema = %v, want it to contain %s", schema, tc.want)
			}
		})
	}
}
