package server

import (
	"net/http"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// The dispatcher matches against a JSON array, so the comma-separated form the
// CLI documents has to be stored as one.
func TestCreateWebhook_StoresTheEventFilterAsAnArray(t *testing.T) {
	srv, ws, ownerCookie, _ := bug3340Setup(t)
	base := "/api/v1/workspaces/" + ws.Slug + "/webhooks"
	for _, tc := range []struct{ name, events, want string }{
		{"comma-separated", "item.created, item.updated", `["item.created","item.updated"]`},
		{"JSON array", `["item.created","item.updated"]`, `["item.created","item.updated"]`},
		{"omitted", "", `["*"]`},
		{"only commas", " , ", ""},
		{"empty array", "[]", ""},
		{"malformed array", "[item.created", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rr := doRequestWithCookie(srv, "POST", base, map[string]string{"url": "https://8.8.8.8/hook", "events": tc.events}, ownerCookie)
			if tc.want == "" {
				if rr.Code != http.StatusBadRequest {
					t.Fatalf("create: %d %s, want 400", rr.Code, rr.Body.String())
				}
				return
			}
			if rr.Code != http.StatusCreated {
				t.Fatalf("create: %d %s, want 201", rr.Code, rr.Body.String())
			}
			var hook models.Webhook
			parseJSON(t, rr, &hook)
			if hook.Events != tc.want {
				t.Errorf("events = %s, want %s", hook.Events, tc.want)
			}
		})
	}
}
