package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// TASK-5384: both item lists send a preview in place of the body when asked,
// and the whole body otherwise.
func TestItemListsSendPreviewsOnRequest(t *testing.T) {
	srv := testServer(t)
	slug := createWSForTest(t, srv)
	body := "## First line\n\nThe rest of the body."
	createItem(t, srv, slug, "tasks", map[string]interface{}{"title": "Long one", "content": body})

	for _, path := range []string{"/items", "/collections/tasks/items"} {
		for _, tc := range []struct{ header, content, preview string }{
			{"", body, ""},
			{"preview", "", "First line"},
		} {
			rr := doRequestWithHeaders(srv, "GET", "/api/v1/workspaces/"+slug+path, nil,
				map[string]string{models.ContentPreviewHeader: tc.header})
			if rr.Code != http.StatusOK {
				t.Fatalf("%s: %d %s", path, rr.Code, rr.Body.String())
			}
			var items []models.Item
			parseJSON(t, rr, &items)
			found := false
			for _, it := range items {
				if !strings.HasPrefix(it.Title, "Long one") {
					continue
				}
				found = true
				if it.Content != tc.content || it.ContentPreview != tc.preview {
					t.Errorf("%s with %q: content %q, preview %q", path, tc.header, it.Content, it.ContentPreview)
				}
			}
			if !found {
				t.Errorf("%s with %q: the item is missing", path, tc.header)
			}
		}
	}
}
