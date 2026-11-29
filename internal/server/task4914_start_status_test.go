package server

import (
	"strings"
	"testing"
)

func TestTask4914_StartStatus(t *testing.T) {
	for _, tc := range []struct {
		name, mode, before, after string
		owner, bulk, refused      bool
	}{
		{"EditorActivateRefused", "offer", "draft", "active", false, false, true},
		{"EditorDeactivateAllowed", "offer", "active", "draft", false, false, false},
		{"OwnerActivateAllowed", "offer", "draft", "active", true, false, false},
		{"UndesignatedActivateAllowed", "", "draft", "active", false, false, false},
		{"BulkActivateRefused", "offer", "draft", "active", false, true, true},
		{"BulkDeactivateAllowed", "offer", "active", "draft", false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStartFixture(t)
			it := f.item(t, "Begin", tc.mode, tc.before, "")
			tok := startEditor(t, f)
			if tc.owner {
				tok = f.token
			}
			method, path, body := "PATCH", "/items/"+it.Ref, map[string]any{"fields_patch": map[string]any{"status": tc.after}}
			if tc.bulk {
				method = "POST"
				path = "/items/bulk"
				body = map[string]any{"ids": []string{it.ID}, "op": "move", "status": tc.after}
			}
			rr := f.request(method, path, "", tok, body)
			if tc.refused {
				if !tc.bulk && rr.Code != 403 {
					t.Fatalf("status: %d %s", rr.Code, rr.Body.String())
				}
				if !strings.Contains(rr.Body.String(), "start_owner_only") || !strings.Contains(rr.Body.String(), "Only workspace owners may make a start playbook active") {
					t.Fatalf("refusal: %s", rr.Body.String())
				}
			} else if rr.Code != 200 {
				t.Fatalf("write: %d %s", rr.Code, rr.Body.String())
			}
			got, _ := f.srv.store.GetItem(it.ID)
			want := tc.after
			if tc.refused {
				want = tc.before
			}
			if startFields(got)["status"] != want {
				t.Fatalf("fields: %s", got.Fields)
			}
		})
	}
}
