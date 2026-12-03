package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/collections"
	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

func TestBUG3692_CreateWorkspaceSeedPlanLimit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		cloud bool
	}{
		{name: "cloud", cloud: true},
		{name: "self_host"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := testServer(t)
			if tc.cloud {
				srv.SetCloudMode("test-cloud-secret")
			}
			bootstrapFirstUser(t, srv, "admin@test.com", "Admin")
			owner, err := srv.store.CreateUser(models.UserCreate{
				Email: "seed@test.com", Name: "Owner", Password: "correct-horse-battery-staple", Role: "member",
			})
			if err != nil {
				t.Fatalf("CreateUser: %v", err)
			}
			if _, err := srv.store.SetUserPlan(owner.ID, store.PlanWrite{Plan: "free", Source: store.PlanSourceManual, Force: true}); err != nil {
				t.Fatalf("SetUserPlan: %v", err)
			}
			if err := srv.store.SetUserPlanOverrides(owner.ID, `{"items_per_workspace":1}`); err != nil {
				t.Fatalf("SetUserPlanOverrides: %v", err)
			}
			token := loginUser(t, srv, "seed@test.com", "correct-horse-battery-staple")
			rr := doRequestWithCookie(srv, "POST", "/api/v1/workspaces", map[string]string{
				"name": "Seeded", "template": "startup",
			}, token)
			if rr.Code != http.StatusCreated {
				t.Fatalf("create workspace: status = %d, want 201: %s", rr.Code, rr.Body.String())
			}
			var response models.Workspace
			if err := json.Unmarshal(rr.Body.Bytes(), &response); err != nil {
				t.Fatalf("decode workspace: %v", err)
			}
			ws, err := srv.store.GetWorkspaceByID(response.ID)
			if err != nil || ws == nil {
				t.Fatalf("workspace missing: %v, %v", ws, err)
			}
			items, err := srv.store.ListItems(ws.ID, models.ItemListParams{})
			if err != nil {
				t.Fatalf("ListItems: %v", err)
			}
			tmpl := collections.GetTemplate("startup")
			want := len(tmpl.SeedItems) + len(tmpl.Conventions) + len(tmpl.Playbooks) + 1
			if want <= 1 {
				t.Fatal("startup must contain more than one starter item")
			}
			if tc.cloud {
				want = 1
			}
			if len(items) != want {
				t.Errorf("live items = %d, want %d", len(items), want)
			}
		})
	}
}
