package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// TestChildrenSummary: summary=true leaves out each child's body and
// has_children. Both are there without it. A restricted member runs another
// has_children path than a full one.
func TestChildrenSummary(t *testing.T) {
	t.Parallel()
	bothBackends(t, func(t *testing.T, srv *Server) {
		const password = "correct-horse-battery-staple"
		ownerCookie := bootstrapFirstUser(t, srv, "owner@test.com", "Owner")
		rr := doRequestWithCookie(srv, "POST", "/api/v1/workspaces", map[string]string{"name": "Children summary", "template": "startup"}, ownerCookie)
		if rr.Code != http.StatusCreated {
			t.Fatalf("create workspace: %d %s", rr.Code, rr.Body.String())
		}
		var ws models.Workspace
		parseJSON(t, rr, &ws)
		tasks, err := srv.store.GetCollectionBySlug(ws.ID, "tasks")
		if err != nil || tasks == nil {
			t.Fatalf("tasks: %v", err)
		}
		var chain []*models.Item
		for _, title := range []string{"Parent", "Child", "Grandchild"} {
			it, err := srv.store.CreateItem(ws.ID, tasks.ID, models.ItemCreate{Title: title, Content: "body of " + title, Fields: `{"status":"open"}`})
			if err != nil {
				t.Fatal(err)
			}
			if len(chain) > 0 {
				if _, err := srv.store.SetParentLink(ws.ID, it.ID, chain[len(chain)-1].ID, "test"); err != nil {
					t.Fatal(err)
				}
			}
			chain = append(chain, it)
		}
		limited, err := srv.store.CreateUser(models.UserCreate{Email: "limited@test.com", Name: "Limited", Username: "limited", Password: password})
		if err != nil {
			t.Fatal(err)
		}
		if err := srv.store.AddWorkspaceMember(ws.ID, limited.ID, "editor"); err != nil {
			t.Fatal(err)
		}
		if err := srv.store.SetMemberCollectionAccess(ws.ID, limited.ID, "specific", []string{tasks.ID}); err != nil {
			t.Fatal(err)
		}
		for name, cookie := range map[string]string{"full member": ownerCookie, "restricted member": loginUser(t, srv, "limited@test.com", password)} {
			t.Run(name, func(t *testing.T) {
				row := func(query string) map[string]any {
					t.Helper()
					rr := doRequestWithCookie(srv, "GET", "/api/v1/workspaces/"+ws.Slug+"/items/"+chain[0].Ref+"/children"+query, nil, cookie)
					var rows []map[string]any
					if err := json.Unmarshal(rr.Body.Bytes(), &rows); err != nil || rr.Code != http.StatusOK || len(rows) != 1 {
						t.Fatalf("children%s: %d %s", query, rr.Code, rr.Body.String())
					}
					return rows[0]
				}
				full, summary := row(""), row("?summary=true")
				if full["content"] != "body of Child" || full["has_children"] != true {
					t.Errorf("without summary: %v", full)
				}
				for _, key := range []string{"content_state", "has_children"} {
					if v, ok := summary[key]; ok {
						t.Errorf("summary carries %s: %v", key, v)
					}
				}
				if body, _ := summary["content"].(string); body != "" {
					t.Errorf("summary carries a body: %q", body)
				}
				if summary["ref"] != chain[1].Ref || summary["title"] != "Child" || summary["fields"] != full["fields"] {
					t.Errorf("summary dropped more than the body: %v", summary)
				}
			})
		}
	})
}
