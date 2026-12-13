package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

func TestRecentItemsSyncSwitch(t *testing.T) {
	t.Setenv("PAD_DISABLE_RATE_LIMITS", "1")

	t.Run("self-hosted defaults on and ignores setting=false", func(t *testing.T) {
		srv := testServer(t)
		adminTok := bootstrapFirstUser(t, srv, "sh-ri-admin@example.test", "SH Admin")

		// Session payload emits recent_items_sync: true on self-hosted by default.
		rr := doRequestWithCookie(srv, http.MethodGet, "/api/v1/auth/session", nil, adminTok)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET /auth/session: %d %s", rr.Code, rr.Body.String())
		}
		var sess map[string]any
		parseJSON(t, rr, &sess)
		if got, ok := sess["recent_items_sync"].(bool); !ok || !got {
			t.Fatalf("self-hosted session recent_items_sync = %#v, want true", sess["recent_items_sync"])
		}

		// Even if recent_items_sync is explicitly set to "false", self-hosted stays true.
		if err := srv.store.SetPlatformSetting("recent_items_sync", "false"); err != nil {
			t.Fatalf("SetPlatformSetting: %v", err)
		}
		rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/auth/session", nil, adminTok)
		parseJSON(t, rr, &sess)
		if got, ok := sess["recent_items_sync"].(bool); !ok || !got {
			t.Fatalf("self-hosted with setting=false: recent_items_sync = %#v, want true", sess["recent_items_sync"])
		}
		rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/me/recent-items", nil, adminTok)
		if rr.Code != http.StatusOK {
			t.Fatalf("self-hosted GET /me/recent-items: %d %s, want 200", rr.Code, rr.Body.String())
		}
		// The admin settings answer reports the effective value, not the stored one.
		rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/admin/settings", nil, adminTok)
		var settings map[string]string
		parseJSON(t, rr, &settings)
		if settings["recent_items_sync"] != "true" {
			t.Fatalf("self-hosted GET /admin/settings recent_items_sync = %q, want \"true\"", settings["recent_items_sync"])
		}
	})

	t.Run("cloud defaults off, 404s all endpoints, hides from export, and turns on via admin setting", func(t *testing.T) {
		srv := testServer(t)
		adminTok := bootstrapFirstUser(t, srv, "cl-ri-admin@example.test", "Cloud Admin")
		srv.cloudMode = true

		admin, err := srv.store.GetUserByEmail("cl-ri-admin@example.test")
		if err != nil || admin == nil {
			t.Fatalf("get admin: %v", err)
		}
		ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "Cloud RI WS", OwnerID: admin.ID})
		if err != nil {
			t.Fatalf("create ws: %v", err)
		}
		if err := srv.store.AddWorkspaceMember(ws.ID, admin.ID, "owner"); err != nil {
			t.Fatalf("add owner: %v", err)
		}
		coll, err := srv.store.CreateCollection(ws.ID, models.CollectionCreate{Name: "Tasks", Slug: "tasks", Prefix: "TASK", Schema: `{"fields":[]}`})
		if err != nil {
			t.Fatalf("create coll: %v", err)
		}
		item, err := srv.store.CreateItem(ws.ID, coll.ID, models.ItemCreate{Title: "Cloud Secret Recent Item"})
		if err != nil {
			t.Fatalf("create item: %v", err)
		}

		// Seed a stored row directly to prove off-mode neither reads nor deletes nor exports it.
		if err := srv.store.RecordRecentItems(admin.ID, []store.RecentItemView{{
			ItemID:   item.ID,
			ViewedAt: time.Now().UTC(),
		}}); err != nil {
			t.Fatalf("seed recent item: %v", err)
		}

		// 1. Session reports recent_items_sync: false by default on Cloud.
		rr := doRequestWithCookie(srv, http.MethodGet, "/api/v1/auth/session", nil, adminTok)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET /auth/session: %d %s", rr.Code, rr.Body.String())
		}
		var sess map[string]any
		parseJSON(t, rr, &sess)
		val, present := sess["recent_items_sync"]
		if !present {
			t.Fatalf("session missing recent_items_sync key: %s", rr.Body.String())
		}
		if b, ok := val.(bool); !ok || b {
			t.Fatalf("cloud default recent_items_sync = %#v, want false", val)
		}

		// 2. Admin settings GET surfaces recent_items_sync: "false".
		rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/admin/settings", nil, adminTok)
		if rr.Code != http.StatusOK {
			t.Fatalf("GET /admin/settings: %d %s", rr.Code, rr.Body.String())
		}
		var settings map[string]string
		parseJSON(t, rr, &settings)
		if settings["recent_items_sync"] != "false" {
			t.Errorf("GET /admin/settings recent_items_sync = %q, want \"false\"", settings["recent_items_sync"])
		}

		// 3. GET, POST, DELETE /me/recent-items all answer 404 not_found without reading or writing.
		for _, tc := range []struct {
			method string
			body   any
		}{
			{http.MethodGet, nil},
			{http.MethodPost, map[string]any{"views": []map[string]any{{"item_id": item.ID, "age_ms": 0}}}},
			{http.MethodDelete, nil},
		} {
			rr = doRequestWithCookie(srv, tc.method, "/api/v1/me/recent-items", tc.body, adminTok)
			if rr.Code != http.StatusNotFound || !strings.Contains(rr.Body.String(), `"not_found"`) {
				t.Errorf("cloud off %s /me/recent-items: status=%d body=%s, want 404 not_found", tc.method, rr.Code, rr.Body.String())
			}
		}
		// Seeded row survived the refused DELETE (nothing written/deleted).
		rows, err := srv.store.ListRecentItems(t.Context(), admin.ID)
		if err != nil || len(rows) != 1 {
			t.Fatalf("seeded row should remain untouched after 404 DELETE: len=%d err=%v", len(rows), err)
		}

		// 4. Account export leaves the list empty ("[]") — identical to when a user has none — without exposing the seeded row.
		expRR := doRequestWithCookie(srv, http.MethodGet, "/api/v1/auth/export", nil, adminTok)
		if expRR.Code != http.StatusOK {
			t.Fatalf("GET /auth/export: %d %s", expRR.Code, expRR.Body.String())
		}
		var exported map[string]json.RawMessage
		if err := json.Unmarshal(expRR.Body.Bytes(), &exported); err != nil {
			t.Fatalf("unmarshal export: %v", err)
		}
		if got := strings.TrimSpace(string(exported["recent_items"])); got != "[]" {
			t.Errorf("cloud off export recent_items = %q, want [] (matching empty user)", got)
		}

		// 5. Any value other than "true" keeps it off.
		for _, bad := range []string{"yes", "1", "TRUE", "false", ""} {
			if err := srv.store.SetPlatformSetting("recent_items_sync", bad); err != nil {
				t.Fatalf("SetPlatformSetting(%q): %v", bad, err)
			}
			if srv.recentItemsSync() {
				t.Errorf("recentItemsSync() with %q = true, want false", bad)
			}
		}

		// 6. Admin PATCH recent_items_sync: "true" turns it on.
		rr = doRequestWithCookie(srv, http.MethodPatch, "/api/v1/admin/settings", map[string]string{"recent_items_sync": "true"}, adminTok)
		if rr.Code != http.StatusOK {
			t.Fatalf("PATCH /admin/settings: %d %s", rr.Code, rr.Body.String())
		}
		rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/auth/session", nil, adminTok)
		parseJSON(t, rr, &sess)
		if got, ok := sess["recent_items_sync"].(bool); !ok || !got {
			t.Fatalf("after enable: session recent_items_sync = %#v, want true", sess["recent_items_sync"])
		}
		rr = doRequestWithCookie(srv, http.MethodGet, "/api/v1/me/recent-items", nil, adminTok)
		if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), item.ID) {
			t.Fatalf("after enable GET /me/recent-items: status=%d body=%s", rr.Code, rr.Body.String())
		}
		expRR = doRequestWithCookie(srv, http.MethodGet, "/api/v1/auth/export", nil, adminTok)
		if expRR.Code != http.StatusOK || !strings.Contains(expRR.Body.String(), "Cloud Secret Recent Item") {
			t.Fatalf("after enable GET /auth/export missing recent item: %d %s", expRR.Code, expRR.Body.String())
		}

		// 7. Store read error fails closed (false) on Cloud.
		if err := srv.store.Close(); err != nil {
			t.Fatalf("close store: %v", err)
		}
		if srv.recentItemsSync() {
			t.Fatal("recentItemsSync() on closed store = true, want false (fail closed)")
		}
	})
}
