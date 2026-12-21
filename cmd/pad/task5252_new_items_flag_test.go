package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func TestTASK5252_ParseNewItemsFlag(t *testing.T) {
	for in, want := range map[string]string{
		"top":        models.NewItemsTop,
		"bottom":     models.NewItemsBottom,
		" TOP ":      models.NewItemsTop,
		" Bottom \t": models.NewItemsBottom,
	} {
		got, err := parseNewItemsFlag(in)
		if err != nil || got != want {
			t.Errorf("parseNewItemsFlag(%q) = (%q, %v), want (%q, nil)", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "middle", "first", "true"} {
		_, err := parseNewItemsFlag(bad)
		if err == nil {
			t.Errorf("parseNewItemsFlag(%q) = nil, want error", bad)
			continue
		}
		if !strings.Contains(err.Error(), "--new-items must be top or bottom") {
			t.Errorf("parseNewItemsFlag(%q) err = %q, want --new-items message", bad, err.Error())
		}
	}
}

func TestTASK5252_CollectionUpdateSendsNewItems(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want string // empty means settings should be absent
	}{
		{"bottom", []string{"queue", "--new-items", "bottom"}, "bottom"},
		{"top", []string{"queue", "--new-items=TOP"}, "top"},
		{"not given", []string{"queue", "--icon", "x"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var patches []map[string]any
			setupPushTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/server/capabilities" {
					_ = json.NewEncoder(w).Encode(map[string]any{"collection_new_items": true})
					return
				}
				settings := "{}"
				if r.Method == http.MethodPatch {
					var body map[string]any
					_ = json.NewDecoder(r.Body).Decode(&body)
					mu.Lock()
					patches = append(patches, body)
					mu.Unlock()
					if s, ok := body["settings"].(string); ok {
						settings = s
					}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"id": "c1", "slug": "queue", "name": "Queue", "settings": settings})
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
			raw, present := patches[0]["settings"]
			if tc.want == "" {
				if present {
					t.Fatalf("sent settings without --new-items: %v", patches[0])
				}
				return
			}
			if !present {
				t.Fatalf("PATCH omitted settings: %v", patches[0])
			}
			s, ok := raw.(string)
			if !ok {
				t.Fatalf("settings type = %T, want JSON string", raw)
			}
			if got := models.CollectionNewItemsJSON(s); got != tc.want {
				t.Fatalf("settings = %q, want new_items=%q", s, tc.want)
			}
		})
	}
}

func TestTASK5252_RefusesWithoutCapability(t *testing.T) {
	cases := []struct {
		name      string
		capStatus int
		capBody   string
	}{
		{"capability false", http.StatusOK, `{"collection_new_items":false}`},
		{"capability absent", http.StatusOK, `{"collection_resolution":true}`},
		{"capabilities 404", http.StatusNotFound, `{}`},
		{"capabilities 500", http.StatusInternalServerError, `{}`},
	}

	for _, tc := range cases {
		for _, mode := range []string{"create", "update"} {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				wrote := false
				setupPushTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/api/v1/server/capabilities" {
						w.WriteHeader(tc.capStatus)
						_, _ = w.Write([]byte(tc.capBody))
						return
					}
					wrote = true
					w.WriteHeader(http.StatusOK)
					_ = json.NewEncoder(w).Encode(map[string]any{"id": "c1", "slug": "queue", "name": "Queue", "settings": "{}"})
				}))

				var err error
				if mode == "create" {
					cmd := collectionsCreateCmd()
					cmd.SetArgs([]string{"Queue", "--new-items", "bottom"})
					cmd.SilenceUsage = true
					cmd.SilenceErrors = true
					err = cmd.Execute()
				} else {
					cmd := collectionsUpdateCmd()
					cmd.SetArgs([]string{"queue", "--new-items", "bottom"})
					cmd.SilenceUsage = true
					cmd.SilenceErrors = true
					err = cmd.Execute()
				}
				if err == nil || !strings.Contains(err.Error(), "this server cannot set --new-items; upgrade it") {
					t.Fatalf("err = %v, want upgrade refusal", err)
				}
				if wrote {
					t.Error("server write was sent despite missing capability")
				}
			})
		}
	}
}

func TestTASK5252_RefusesAnUnappliedNewItems(t *testing.T) {
	for _, mode := range []string{"create", "update"} {
		t.Run(mode, func(t *testing.T) {
			setupPushTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/server/capabilities" {
					_ = json.NewEncoder(w).Encode(map[string]any{"collection_new_items": true})
					return
				}
				if r.Method == http.MethodPost {
					w.WriteHeader(http.StatusCreated)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"id": "c1", "slug": "queue", "name": "Queue", "settings": "{}"})
			}))

			var err error
			if mode == "create" {
				cmd := collectionsCreateCmd()
				cmd.SetArgs([]string{"Queue", "--new-items", "bottom"})
				cmd.SilenceUsage = true
				cmd.SilenceErrors = true
				err = cmd.Execute()
			} else {
				cmd := collectionsUpdateCmd()
				cmd.SetArgs([]string{"queue", "--new-items", "bottom"})
				cmd.SilenceUsage = true
				cmd.SilenceErrors = true
				err = cmd.Execute()
			}
			if err == nil || !strings.Contains(err.Error(), "the server did not apply --new-items=bottom") {
				t.Fatalf("err = %v, want not-applied error", err)
			}
		})
	}
}
