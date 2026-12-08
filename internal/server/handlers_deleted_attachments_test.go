package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
	"github.com/go-chi/chi/v5"
)

type deletedListResponse struct {
	Attachments []struct {
		ID           string    `json:"id"`
		DeletedAt    time.Time `json:"deleted_at"`
		CanRestore   *bool     `json:"can_restore"`
		Reason       string    `json:"restore_blocked_reason"`
		RestoreUntil time.Time `json:"restore_until"`
		PurgeAt      time.Time `json:"purge_at"`
	} `json:"attachments"`
	Total  int `json:"total"`
	Limit  int `json:"limit"`
	Offset int `json:"offset"`
	Window int `json:"restore_window_seconds"`
}

func deletedRequest(ws string, user *models.User, role, method, path, id string, bearer bool) *http.Request {
	req := httptest.NewRequest(method, path, nil)
	ctx := context.WithValue(req.Context(), ctxResolvedWorkspaceID, ws)
	ctx = context.WithValue(ctx, ctxCurrentUser, user)
	ctx = context.WithValue(ctx, ctxWorkspaceRole, role)
	rc := chi.NewRouteContext()
	rc.URLParams.Add("attachmentID", id)
	ctx = context.WithValue(ctx, chi.RouteCtxKey, rc)
	req = req.WithContext(ctx)
	if bearer {
		req.Header.Set("Authorization", "Bearer test-context")
	}
	return req
}

// Walk the registered route and invoke its handler with the same injected
// principal as the existing delete/restore authorization fixtures. Missing
// registration returns a real 404 in the pre-implementation run.
func deletedListAs(t *testing.T, srv *Server, ws string, user *models.User, role, query string, bearer bool) *httptest.ResponseRecorder {
	t.Helper()
	rr := httptest.NewRecorder()
	var handler http.Handler
	srv.ensureRouter()
	if err := chi.Walk(srv.router, func(method, route string, h http.Handler, _ ...func(http.Handler) http.Handler) error {
		if method == "GET" && strings.HasSuffix(route, "/deleted-attachments") {
			handler = h
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	req := deletedRequest(ws, user, role, "GET", "/deleted-attachments"+query, "", bearer)
	if handler == nil {
		http.NotFound(rr, req)
	} else {
		handler.ServeHTTP(rr, req)
	}
	return rr
}

func decodeDeleted(t *testing.T, rr *httptest.ResponseRecorder) deletedListResponse {
	t.Helper()
	if rr.Code != 200 {
		t.Fatalf("list: %d %s", rr.Code, rr.Body.String())
	}
	var out deletedListResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Attachments == nil {
		t.Fatal("attachments must be an array")
	}
	var raw struct {
		Attachments []map[string]json.RawMessage `json:"attachments"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	for i, row := range out.Attachments {
		if row.CanRestore != nil && *row.CanRestore {
			if _, present := raw.Attachments[i]["restore_blocked_reason"]; present {
				t.Fatal("allowed row includes restore_blocked_reason")
			}
		}
	}
	return out
}

func deletedMatrix(t *testing.T, driver store.DriverType, restore bool) {
	t.Helper()
	var srv *Server
	if driver == store.DriverSQLite {
		srv = testServer(t)
	} else {
		srv = accountDeleteServer(t, driver)
	}
	f := newDeleteAuthzFixture(t, srv)
	hiddenCol, err := srv.store.CreateCollection(f.wsID, models.CollectionCreate{Name: "Hidden", Schema: `{"fields":[]}`})
	if err != nil {
		t.Fatal(err)
	}
	hidden, err := srv.store.CreateItem(f.wsID, hiddenCol.ID, models.ItemCreate{Title: "Hidden", Fields: `{}`})
	if err != nil {
		t.Fatal(err)
	}
	archived, err := srv.store.CreateItem(f.wsID, f.colID, models.ItemCreate{Title: "Archived", Fields: `{}`})
	if err != nil {
		t.Fatal(err)
	}
	add := func(item string) string {
		a := &models.Attachment{WorkspaceID: f.wsID, ItemID: &item, UploadedBy: "system", StorageKey: "fs:" + item, ContentHash: item, MimeType: "text/plain", SizeBytes: 1, Filename: "test.txt"}
		if err := srv.store.CreateAttachment(a); err != nil {
			t.Fatal(err)
		}
		return a.ID
	}
	hiddenAtt, archivedAtt := add(hidden.ID), add(archived.ID)
	if _, err := srv.store.DB().Exec(srv.store.D().Rebind(`UPDATE items SET deleted_at = ? WHERE id = ?`), time.Now().UTC().Format(time.RFC3339), archived.ID); err != nil {
		t.Fatal(err)
	}
	ids := []string{f.attID, f.orphan, hiddenAtt, archivedAtt}
	for _, id := range ids {
		tombstone(t, srv, f.wsID, id)
	}
	foreignWS, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "Foreign"})
	if err != nil {
		t.Fatal(err)
	}
	foreignCol, err := srv.store.CreateCollection(foreignWS.ID, models.CollectionCreate{Name: "Foreign", Schema: `{"fields":[]}`})
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := srv.store.CreateItem(foreignWS.ID, foreignCol.ID, models.ItemCreate{Title: "Foreign", Fields: `{}`})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, role                string
		restricted, grant, bearer bool
	}{
		{"owner", "owner", false, false, false}, {"restricted", "editor", true, false, false},
		{"viewer", "viewer", false, false, false}, {"granted", "viewer", false, true, false},
		{"guest", "guest", false, true, false}, {"bearer-admin", "viewer", true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			user := mkUser(t, srv, tc.name+"@deleted.test")
			if tc.bearer {
				user.Role = "admin"
				if _, err := srv.store.DB().Exec(srv.store.D().Rebind(`UPDATE users SET role = 'admin' WHERE id = ?`), user.ID); err != nil {
					t.Fatal(err)
				}
			}
			if tc.role != "guest" {
				if err := srv.store.AddWorkspaceMember(f.wsID, user.ID, tc.role); err != nil {
					t.Fatal(err)
				}
			}
			if tc.restricted {
				if err := srv.store.SetMemberCollectionAccess(f.wsID, user.ID, "specific", []string{f.colID}); err != nil {
					t.Fatal(err)
				}
			}
			if tc.grant {
				if _, err := srv.store.CreateItemGrant(f.wsID, f.itemID, user.ID, "edit", user.ID); err != nil {
					t.Fatal(err)
				}
			}
			rr := deletedListAs(t, srv, f.wsID, user, tc.role, "", tc.bearer)
			if tc.role == "guest" {
				if rr.Code != 403 {
					t.Fatalf("guest status=%d", rr.Code)
				}
				return
			}
			out := decodeDeleted(t, rr)
			expected := map[string]string{f.attID: "", f.orphan: "", hiddenAtt: "", archivedAtt: ""}
			if tc.restricted {
				delete(expected, f.orphan)
				delete(expected, hiddenAtt)
			}
			if tc.role == "viewer" {
				for id := range expected {
					expected[id] = "needs_edit_permission"
				}
				if !tc.restricted {
					expected[f.orphan] = "needs_editor_role"
				}
				if tc.grant {
					expected[f.attID] = ""
				}
			}
			if out.Total != len(expected) || len(out.Attachments) != len(expected) {
				t.Fatalf("total=%d rows=%d want %d", out.Total, len(out.Attachments), len(expected))
			}
			seen := map[string]bool{}
			for _, row := range out.Attachments {
				reason, ok := expected[row.ID]
				if !ok || seen[row.ID] {
					t.Fatalf("unexpected/duplicate %s", row.ID)
				}
				seen[row.ID] = true
				if row.CanRestore == nil || *row.CanRestore != (reason == "") || row.Reason != reason {
					t.Fatalf("row %s can=%v reason=%q want %q", row.ID, row.CanRestore, row.Reason, reason)
				}
				if restore {
					req := deletedRequest(f.wsID, user, tc.role, "POST", "/restore", row.ID, tc.bearer)
					result := httptest.NewRecorder()
					srv.handleRestoreWorkspaceAttachment(result, req)
					if (result.Code == 200) != *row.CanRestore {
						t.Fatalf("row %s can=%v restore=%d %s", row.ID, *row.CanRestore, result.Code, result.Body.String())
					}
					if result.Code == 200 {
						tombstone(t, srv, f.wsID, row.ID)
					}
				}
			}
			if tc.restricted {
				var baseline string
				for _, id := range []string{hidden.ID, "nonexistent", foreign.ID} {
					result := deletedListAs(t, srv, f.wsID, user, tc.role, "?item_id="+id, tc.bearer)
					empty := decodeDeleted(t, result)
					if empty.Total != 0 || len(empty.Attachments) != 0 {
						t.Fatal("item oracle leaked rows")
					}
					if baseline == "" {
						baseline = result.Body.String()
					} else if result.Body.String() != baseline {
						t.Fatal("empty oracle bodies differ")
					}
				}
				empty := decodeDeleted(t, deletedListAs(t, srv, f.wsID, user, tc.role, "?item=unattached&limit=300&offset=-1", tc.bearer))
				if empty.Total != 0 || empty.Limit != 200 || empty.Offset != 0 || empty.Window <= 0 {
					t.Fatalf("restricted unattached: %+v", empty)
				}
			}
		})
	}
}

func TestListDeletedAttachments_OracleMatrix(t *testing.T) {
	t.Parallel()
	for _, driver := range []store.DriverType{store.DriverSQLite, store.DriverPostgres} {
		t.Run(string(driver), func(t *testing.T) { deletedMatrix(t, driver, false) })
	}
}
func TestListDeletedAttachments_CanRestoreMatchesRestoreDoor(t *testing.T) {
	t.Parallel()
	for _, driver := range []store.DriverType{store.DriverSQLite, store.DriverPostgres} {
		t.Run(string(driver), func(t *testing.T) { deletedMatrix(t, driver, true) })
	}
}
func TestListDeletedAttachments_WindowFromConfig(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	f := newDeleteAuthzFixture(t, srv)
	srv.SetOrphanGCConfig(0, 2*time.Hour)
	user := mkUser(t, srv, "window@deleted.test")
	if err := srv.store.AddWorkspaceMember(f.wsID, user.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	for id, age := range map[string]time.Duration{f.attID: 100 * time.Minute, f.orphan: 110 * time.Minute} {
		if _, err := srv.store.DB().Exec(srv.store.D().Rebind(`UPDATE attachments SET deleted_at = ? WHERE id = ?`), now.Add(-age).Format(time.RFC3339), id); err != nil {
			t.Fatal(err)
		}
	}
	out := decodeDeleted(t, deletedListAs(t, srv, f.wsID, user, "owner", "", false))
	if out.Window != 6300 || out.Total != 1 || len(out.Attachments) != 1 {
		t.Fatalf("window result=%+v", out)
	}
	row := out.Attachments[0]
	deleted := now.Add(-100 * time.Minute)
	if row.ID != f.attID || !row.DeletedAt.Equal(deleted) || !row.RestoreUntil.Equal(deleted.Add(105*time.Minute)) || !row.PurgeAt.Equal(deleted.Add(2*time.Hour)) {
		t.Fatalf("timestamps=%+v", row)
	}
}

func TestDeletedAttachmentBytesNotServed(t *testing.T) {
	t.Parallel()
	t.Run("app-content", func(t *testing.T) {
		f := appAPIFixture(t, "read")
		tombstone(t, f.srv, f.ws.ID, f.attachment)
		for _, method := range []string{"GET", "HEAD"} {
			for _, variant := range []string{"", "original", "thumb-sm", "thumb-md"} {
				probe := func(id string) *httptest.ResponseRecorder {
					return doRequestWithHeaders(f.srv, method, f.path("/attachments/"+id+"/content?variant="+variant), nil, map[string]string{"Authorization": "Bearer " + f.token})
				}
				got, missing := probe(f.attachment), probe("missing")
				if got.Code != 404 || got.Code != missing.Code || got.Body.String() != missing.Body.String() {
					t.Fatalf("app %s %s deleted=%d %q missing=%d %q", method, variant, got.Code, got.Body.String(), missing.Code, missing.Body.String())
				}
			}
		}
	})
	f := newShareAssetFixture(t)
	id, _ := f.seedImage(t, f.itemID, 42)
	f.setContent(t, f.itemID, imageRef(id))
	link := f.createLink(t, "item", f.itemID, nil)
	variant, err := f.srv.store.GetAttachmentVariant(f.wsID, id, "thumb-md")
	if err != nil || variant == nil {
		t.Fatalf("variant: %v %v", variant, err)
	}
	tombstone(t, f.srv, f.wsID, id)
	for _, role := range []string{"owner", "viewer"} {
		user := mkUser(t, f.srv, role+"@bytes.test")
		if err := f.srv.store.AddWorkspaceMember(f.wsID, user.ID, role); err != nil {
			t.Fatal(err)
		}
		export := httptest.NewRecorder()
		f.srv.handleExportWorkspaceBundle(export, deletedRequest(f.wsID, user, role, "GET", "/export?format=tar", "", false))
		if role == "viewer" {
			if export.Code != 403 {
				t.Fatalf("viewer export=%d", export.Code)
			}
		} else {
			if export.Code != 200 {
				t.Fatalf("export=%d %s", export.Code, export.Body.String())
			}
			files := readBundle(t, export.Body.Bytes())
			var manifest models.AttachmentManifest
			if err := json.Unmarshal(files["attachments/manifest.json"], &manifest); err != nil {
				t.Fatal(err)
			}
			if len(files) != 2 || len(manifest.Entries) != 0 {
				t.Fatalf("export contains deleted blobs: %v", keys(files))
			}
		}
		derived := httptest.NewRecorder()
		missing := httptest.NewRecorder()
		f.srv.handleGetAttachment(derived, deletedRequest(f.wsID, user, role, "GET", "/attachment", variant.ID, false))
		f.srv.handleGetAttachment(missing, deletedRequest(f.wsID, user, role, "GET", "/attachment", "missing", false))
		if derived.Code != 404 || derived.Body.String() != missing.Body.String() {
			t.Fatal("direct thumbnail tombstone is not a lookup miss")
		}
		for _, method := range []string{"GET", "HEAD"} {
			for _, variant := range []string{"", "original", "thumb-sm", "thumb-md", "unknown"} {
				t.Run(role+"/"+method+"/"+variant, func(t *testing.T) {
					probe := func(attID string) *httptest.ResponseRecorder {
						rr := httptest.NewRecorder()
						f.srv.handleGetAttachment(rr, deletedRequest(f.wsID, user, role, method, "/attachment?variant="+variant, attID, false))
						return rr
					}
					got, missing := probe(id), probe("missing")
					if got.Code != 404 || got.Code != missing.Code || got.Body.String() != missing.Body.String() {
						t.Fatalf("deleted=%d %q missing=%d %q", got.Code, got.Body.String(), missing.Code, missing.Body.String())
					}
					got = f.getAsset(link.Token, id, "variant="+variant)
					missing = f.getAsset(link.Token, "missing", "variant="+variant)
					if got.Code != 404 || got.Code != missing.Code || got.Body.String() != missing.Body.String() {
						t.Fatalf("share deleted=%d %q missing=%d %q", got.Code, got.Body.String(), missing.Code, missing.Body.String())
					}
				})
			}
		}
	}
}

func TestServerCapabilitiesAdvertisesAttachmentDeletedList(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	rr := doRequest(srv, "GET", "/api/v1/server/capabilities", nil)
	var caps map[string]any
	parseJSON(t, rr, &caps)
	if caps["attachment_deleted_list"] != true {
		t.Fatalf("attachment_deleted_list=%v", caps["attachment_deleted_list"])
	}
}
