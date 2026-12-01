package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
	"github.com/go-chi/chi/v5"
)

// Restore-authorization tests (TASK-4937). Restore walks the delete
// handler's authorization ladder gate for gate, minus delete's rejection of
// tombstones, so every case in handlers_storage_delete_authz_test.go has a
// twin here, against a tombstoned row. The denial bodies must also be
// byte-identical to DELETE's for the same caller and row: both doors answer
// the same oracle questions, so neither may answer them differently.

// restoreAsUser issues POST /attachments/{id}/restore as a specific user and
// workspace role, bypassing the auth middleware the same way deleteAsUser
// does.
func restoreAsUser(srv *Server, wsID, attachmentID string, user *models.User, role string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/api/v1/workspaces/x/attachments/"+attachmentID+"/restore", nil)
	req.RemoteAddr = "127.0.0.1:1234"

	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("attachmentID", attachmentID)

	ctx := req.Context()
	ctx = context.WithValue(ctx, ctxResolvedWorkspaceID, wsID)
	ctx = context.WithValue(ctx, ctxCurrentUser, user)
	ctx = context.WithValue(ctx, ctxWorkspaceRole, role)
	ctx = context.WithValue(ctx, chi.RouteCtxKey, rctx)
	req = req.WithContext(ctx)

	rr := httptest.NewRecorder()
	srv.handleRestoreWorkspaceAttachment(rr, req)
	return rr
}

// newRestoreAuthzFixture is the delete fixture with both attachments
// tombstoned.
func newRestoreAuthzFixture(t *testing.T, srv *Server) authzFixture {
	t.Helper()
	f := newDeleteAuthzFixture(t, srv)
	tombstone(t, srv, f.wsID, f.attID)
	tombstone(t, srv, f.wsID, f.orphan)
	return f
}

func tombstone(t *testing.T, srv *Server, wsID, id string) {
	t.Helper()
	if err := srv.store.SoftDeleteAttachment(wsID, id); err != nil {
		t.Fatalf("SoftDeleteAttachment(%s): %v", id, err)
	}
}

func isTombstoned(t *testing.T, srv *Server, id string) bool {
	t.Helper()
	a, err := srv.store.GetAttachment(id)
	if err != nil || a == nil {
		t.Fatalf("GetAttachment(%s) = %v, %v", id, a, err)
	}
	return a.DeletedAt != nil
}

func TestRestoreAttachment_GrantBasedEditorCanRestore(t *testing.T) {
	t.Parallel()
	srv, _ := testServerWithAttachments(t)
	f := newRestoreAuthzFixture(t, srv)

	granted := mkUser(t, srv, "restore-granted@test.com")
	if _, err := srv.store.CreateItemGrant(f.wsID, f.itemID, granted.ID, "edit", granted.ID); err != nil {
		t.Fatalf("CreateItemGrant: %v", err)
	}

	rr := restoreAsUser(srv, f.wsID, f.attID, granted, "guest")
	if rr.Code != http.StatusOK {
		t.Fatalf("grant-based restore: status = %d, want 200; body = %s", rr.Code, rr.Body.String())
	}
	var got models.Attachment
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v; body = %s", err, rr.Body.String())
	}
	if got.ID != f.attID || got.DeletedAt != nil {
		t.Fatalf("restored row = %+v, want the live attachment", got)
	}
	if isTombstoned(t, srv, f.attID) {
		t.Fatal("row still tombstoned after a 200")
	}
}

func TestRestoreAttachment_ViewGrantCannotRestore(t *testing.T) {
	t.Parallel()
	srv, _ := testServerWithAttachments(t)
	f := newRestoreAuthzFixture(t, srv)

	viewer := mkUser(t, srv, "restore-viewonly@test.com")
	if _, err := srv.store.CreateItemGrant(f.wsID, f.itemID, viewer.ID, "view", viewer.ID); err != nil {
		t.Fatalf("CreateItemGrant: %v", err)
	}

	rr := restoreAsUser(srv, f.wsID, f.attID, viewer, "guest")
	if rr.Code != http.StatusForbidden {
		t.Fatalf("view-grant restore: status = %d, want 403; body = %s", rr.Code, rr.Body.String())
	}
	if !isTombstoned(t, srv, f.attID) {
		t.Fatal("a refused restore revived the row")
	}
}

func TestRestoreAttachment_InvisibleItemIs404Not403(t *testing.T) {
	t.Parallel()
	srv, _ := testServerWithAttachments(t)
	f := newRestoreAuthzFixture(t, srv)

	stranger := mkUser(t, srv, "restore-stranger@test.com")
	rr := restoreAsUser(srv, f.wsID, f.attID, stranger, "guest")
	if rr.Code != http.StatusNotFound {
		t.Fatalf("invisible-item restore: status = %d, want 404; body = %s", rr.Code, rr.Body.String())
	}
}

func TestRestoreAttachment_ForeignItemGrantCannotReachAcrossWorkspaces(t *testing.T) {
	t.Parallel()
	srv, _ := testServerWithAttachments(t)
	bFixture := newDeleteAuthzFixture(t, srv)

	wsA, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "RestoreVictimA"})
	if err != nil {
		t.Fatalf("CreateWorkspace A: %v", err)
	}
	crossed := &models.Attachment{
		WorkspaceID: wsA.ID,
		ItemID:      &bFixture.itemID,
		UploadedBy:  "system",
		StorageKey:  "fs:restore-crossed",
		ContentHash: "restorehash-crossed",
		MimeType:    "image/png",
		SizeBytes:   64,
		Filename:    "crossed.png",
	}
	if err := srv.store.CreateAttachment(crossed); err != nil {
		t.Fatalf("CreateAttachment crossed: %v", err)
	}
	tombstone(t, srv, wsA.ID, crossed.ID)

	attacker := mkUser(t, srv, "restore-cross-ws@test.com")
	if err := srv.store.AddWorkspaceMember(wsA.ID, attacker.ID, "viewer"); err != nil {
		t.Fatalf("AddWorkspaceMember A: %v", err)
	}
	if _, err := srv.store.CreateItemGrant(bFixture.wsID, bFixture.itemID, attacker.ID, "edit", attacker.ID); err != nil {
		t.Fatalf("CreateItemGrant B: %v", err)
	}

	rr := restoreAsUser(srv, wsA.ID, crossed.ID, attacker, "viewer")
	if rr.Code != http.StatusNotFound {
		t.Fatalf("cross-workspace restore: status = %d, want 404; body = %s", rr.Code, rr.Body.String())
	}
	if !isTombstoned(t, srv, crossed.ID) {
		t.Fatal("a B edit grant revived an attachment in A")
	}
}

func TestRestoreAttachment_OrphanStillRequiresEditorRole(t *testing.T) {
	t.Parallel()
	srv, _ := testServerWithAttachments(t)
	f := newRestoreAuthzFixture(t, srv)

	granted := mkUser(t, srv, "restore-orphan-probe@test.com")
	if err := srv.store.AddWorkspaceMember(f.wsID, granted.ID, "viewer"); err != nil {
		t.Fatalf("AddWorkspaceMember: %v", err)
	}
	if _, err := srv.store.CreateItemGrant(f.wsID, f.itemID, granted.ID, "edit", granted.ID); err != nil {
		t.Fatalf("CreateItemGrant: %v", err)
	}
	rr := restoreAsUser(srv, f.wsID, f.orphan, granted, "viewer")
	if rr.Code != http.StatusForbidden {
		t.Fatalf("orphan restore by a viewer holding an unrelated item grant: status = %d, want 403; body = %s",
			rr.Code, rr.Body.String())
	}

	editor := mkUser(t, srv, "restore-editor@test.com")
	if err := srv.store.AddWorkspaceMember(f.wsID, editor.ID, "editor"); err != nil {
		t.Fatalf("AddWorkspaceMember: %v", err)
	}
	rr = restoreAsUser(srv, f.wsID, f.orphan, editor, "editor")
	if rr.Code != http.StatusOK {
		t.Fatalf("orphan restore by editor: status = %d, want 200; body = %s", rr.Code, rr.Body.String())
	}
}

// TestRestoreAttachment_DenialBodiesMatchDelete covers ladder rows 1-7: for
// the same caller and row, restore answers with exactly the bytes delete
// answers. Each case is asked of DELETE while the row is live (delete
// rejects tombstones before its gates) and of restore once it is
// tombstoned; a denial changes nothing, so the row is the same row.
func TestRestoreAttachment_DenialBodiesMatchDelete(t *testing.T) {
	t.Parallel()
	srv, _ := testServerWithAttachments(t)
	f := newDeleteAuthzFixture(t, srv)

	otherWS, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "RestoreDenialForeign"})
	if err != nil {
		t.Fatalf("CreateWorkspace foreign: %v", err)
	}
	otherCol, err := srv.store.CreateCollection(otherWS.ID, models.CollectionCreate{Name: "Tasks", Schema: `{"fields":[]}`})
	if err != nil {
		t.Fatalf("CreateCollection foreign: %v", err)
	}
	otherItem, err := srv.store.CreateItem(otherWS.ID, otherCol.ID, models.ItemCreate{Title: "Foreign", Fields: `{}`})
	if err != nil {
		t.Fatalf("CreateItem foreign: %v", err)
	}
	foreignParent := &models.Attachment{
		WorkspaceID: f.wsID, ItemID: &otherItem.ID, UploadedBy: "system",
		StorageKey: "fs:restore-denial-foreign", ContentHash: "restorehash-denial-foreign",
		MimeType: "image/png", SizeBytes: 64, Filename: "foreign-parent.png",
	}
	if err := srv.store.CreateAttachment(foreignParent); err != nil {
		t.Fatalf("CreateAttachment foreignParent: %v", err)
	}
	// A row in the OTHER workspace, asked for from f.wsID: ladder row 2's
	// workspace mismatch.
	otherWSRow := &models.Attachment{
		WorkspaceID: otherWS.ID, UploadedBy: "system",
		StorageKey: "fs:restore-denial-otherws", ContentHash: "restorehash-denial-otherws",
		MimeType: "image/png", SizeBytes: 64, Filename: "other-ws.png",
	}
	if err := srv.store.CreateAttachment(otherWSRow); err != nil {
		t.Fatalf("CreateAttachment otherWSRow: %v", err)
	}
	sideCol, err := srv.store.CreateCollection(f.wsID, models.CollectionCreate{Name: "Side", Schema: `{"fields":[]}`})
	if err != nil {
		t.Fatalf("CreateCollection side: %v", err)
	}

	owner := mkUser(t, srv, "restore-denial-owner@test.com")
	if err := srv.store.AddWorkspaceMember(f.wsID, owner.ID, "owner"); err != nil {
		t.Fatalf("AddWorkspaceMember owner: %v", err)
	}
	stranger := mkUser(t, srv, "restore-denial-stranger@test.com")
	restricted := mkUser(t, srv, "restore-denial-restricted@test.com")
	if err := srv.store.AddWorkspaceMember(f.wsID, restricted.ID, "editor"); err != nil {
		t.Fatalf("AddWorkspaceMember restricted: %v", err)
	}
	if err := srv.store.SetMemberCollectionAccess(f.wsID, restricted.ID, "specific", []string{sideCol.ID}); err != nil {
		t.Fatalf("SetMemberCollectionAccess: %v", err)
	}
	viewGrant := mkUser(t, srv, "restore-denial-viewgrant@test.com")
	if _, err := srv.store.CreateItemGrant(f.wsID, f.itemID, viewGrant.ID, "view", viewGrant.ID); err != nil {
		t.Fatalf("CreateItemGrant view: %v", err)
	}
	orphanViewer := mkUser(t, srv, "restore-denial-orphanviewer@test.com")
	if err := srv.store.AddWorkspaceMember(f.wsID, orphanViewer.ID, "viewer"); err != nil {
		t.Fatalf("AddWorkspaceMember orphanViewer: %v", err)
	}

	type denial struct {
		label    string
		attID    string
		rowWS    string // workspace the row lives in, for the tombstone
		user     *models.User
		role     string
		wantCode int
	}
	cases := []denial{
		{"1 missing id", "", "", owner, "owner", http.StatusBadRequest},
		{"2 absent row", "00000000-0000-0000-0000-000000000000", "", owner, "owner", http.StatusNotFound},
		{"2 row in another workspace", otherWSRow.ID, otherWS.ID, owner, "owner", http.StatusNotFound},
		{"3 foreign parent item", foreignParent.ID, f.wsID, owner, "owner", http.StatusNotFound},
		{"4 invisible parent item", f.attID, f.wsID, stranger, "guest", http.StatusNotFound},
		{"5 edit permission denied", f.attID, f.wsID, viewGrant, "guest", http.StatusForbidden},
		{"6 orphan as restricted editor", f.orphan, f.wsID, restricted, "editor", http.StatusNotFound},
		{"7 orphan below editor", f.orphan, f.wsID, orphanViewer, "viewer", http.StatusForbidden},
	}

	deleteBodies := make([]string, len(cases))
	for i, tc := range cases {
		rr := deleteAsUser(srv, f.wsID, tc.attID, tc.user, tc.role)
		if rr.Code != tc.wantCode {
			t.Fatalf("%s: DELETE status = %d, want %d; body = %s", tc.label, rr.Code, tc.wantCode, rr.Body.String())
		}
		deleteBodies[i] = rr.Body.String()
	}
	tombstoned := map[string]bool{}
	for _, tc := range cases {
		if tc.rowWS != "" && !tombstoned[tc.attID] {
			tombstone(t, srv, tc.rowWS, tc.attID)
			tombstoned[tc.attID] = true
		}
	}
	for i, tc := range cases {
		rr := restoreAsUser(srv, f.wsID, tc.attID, tc.user, tc.role)
		if rr.Code != tc.wantCode {
			t.Errorf("%s: restore status = %d, want %d; body = %s", tc.label, rr.Code, tc.wantCode, rr.Body.String())
			continue
		}
		if got := rr.Body.String(); got != deleteBodies[i] {
			t.Errorf("%s: restore body = %q, delete body = %q — must be byte-identical", tc.label, got, deleteBodies[i])
		}
	}
	for id := range tombstoned {
		if !isTombstoned(t, srv, id) {
			t.Errorf("a denied restore revived %s", id)
		}
	}
}

func TestRestoreAttachment_OrphanRefusedToRestrictedMember(t *testing.T) {
	t.Parallel()
	srv, _ := testServerWithAttachments(t)
	f := newRestoreAuthzFixture(t, srv)

	owner := mkUser(t, srv, "restore-orphan-baseline@test.com")
	if err := srv.store.AddWorkspaceMember(f.wsID, owner.ID, "owner"); err != nil {
		t.Fatalf("AddWorkspaceMember baseline: %v", err)
	}
	missing := restoreAsUser(srv, f.wsID, "00000000-0000-0000-0000-000000000000", owner, "owner")
	if missing.Code != http.StatusNotFound {
		t.Fatalf("baseline missing attachment: status = %d, want 404", missing.Code)
	}

	for _, role := range []string{"editor", "viewer"} {
		user := mkUser(t, srv, "restore-orphan-restricted-"+role+"@test.com")
		if err := srv.store.AddWorkspaceMember(f.wsID, user.ID, role); err != nil {
			t.Fatalf("AddWorkspaceMember %s: %v", role, err)
		}
		if err := srv.store.SetMemberCollectionAccess(f.wsID, user.ID, "specific", []string{f.colID}); err != nil {
			t.Fatalf("SetMemberCollectionAccess %s: %v", role, err)
		}
		rr := restoreAsUser(srv, f.wsID, f.orphan, user, role)
		if rr.Code != http.StatusNotFound {
			t.Errorf("restricted %s orphan restore: status = %d, want 404", role, rr.Code)
		}
		if got, want := rr.Body.String(), missing.Body.String(); got != want {
			t.Errorf("restricted %s orphan restore body = %q, lookup-miss body = %q — must be byte-identical", role, got, want)
		}
	}
	if !isTombstoned(t, srv, f.orphan) {
		t.Fatal("a restricted member revived the orphan")
	}
}

// The derived-row 400 sits after every gate, and is worded for restore.
func TestRestoreAttachment_DerivedRowIsNotAnOracle(t *testing.T) {
	t.Parallel()
	srv, _ := testServerWithAttachments(t)
	f := newDeleteAuthzFixture(t, srv)

	variant := "thumb-md"
	derived := &models.Attachment{
		WorkspaceID: f.wsID, ItemID: &f.itemID, ParentID: &f.attID, Variant: &variant,
		UploadedBy: "system", StorageKey: "fs:restore-derived", ContentHash: "restorehash-derived",
		MimeType: "image/png", SizeBytes: 32, Filename: "bound.thumb-md.png",
	}
	if err := srv.store.CreateAttachment(derived); err != nil {
		t.Fatalf("CreateAttachment derived: %v", err)
	}
	tombstone(t, srv, f.wsID, f.attID) // cascades to the variant

	owner := mkUser(t, srv, "restore-derived-owner@test.com")
	if err := srv.store.AddWorkspaceMember(f.wsID, owner.ID, "owner"); err != nil {
		t.Fatalf("AddWorkspaceMember owner: %v", err)
	}
	authorized := restoreAsUser(srv, f.wsID, derived.ID, owner, "owner")
	if authorized.Code != http.StatusBadRequest {
		t.Fatalf("authorized derived restore: status = %d, want 400; body = %s", authorized.Code, authorized.Body.String())
	}
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(authorized.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if env.Error.Code != "derived_attachment" || env.Error.Message != "Cannot restore a thumbnail directly — restore the original." {
		t.Errorf("derived refusal = %+v", env.Error)
	}
	if !isTombstoned(t, srv, derived.ID) {
		t.Fatal("a derived-row restore revived the variant")
	}

	restricted := mkUser(t, srv, "restore-derived-restricted@test.com")
	if err := srv.store.AddWorkspaceMember(f.wsID, restricted.ID, "editor"); err != nil {
		t.Fatalf("AddWorkspaceMember restricted: %v", err)
	}
	otherCol, err := srv.store.CreateCollection(f.wsID, models.CollectionCreate{Name: "Other", Schema: `{"fields":[]}`})
	if err != nil {
		t.Fatalf("CreateCollection: %v", err)
	}
	if err := srv.store.SetMemberCollectionAccess(f.wsID, restricted.ID, "specific", []string{otherCol.ID}); err != nil {
		t.Fatalf("SetMemberCollectionAccess: %v", err)
	}
	probe := restoreAsUser(srv, f.wsID, derived.ID, restricted, "editor")
	if probe.Code != http.StatusNotFound {
		t.Fatalf("restricted derived restore: status = %d, want 404", probe.Code)
	}
	probeMissing := restoreAsUser(srv, f.wsID, "00000000-0000-0000-0000-000000000000", restricted, "editor")
	if got, want := probe.Body.String(), probeMissing.Body.String(); got != want {
		t.Errorf("restricted derived denial body = %q, lookup-miss body = %q — must be byte-identical", got, want)
	}
}

// A live original answers 200 with the row and changes nothing.
func TestRestoreAttachment_LiveOriginalIsIdempotent(t *testing.T) {
	t.Parallel()
	srv, _ := testServerWithAttachments(t)
	f := newDeleteAuthzFixture(t, srv)
	owner := mkUser(t, srv, "restore-live-owner@test.com")
	if err := srv.store.AddWorkspaceMember(f.wsID, owner.ID, "owner"); err != nil {
		t.Fatalf("AddWorkspaceMember: %v", err)
	}
	for i := 0; i < 2; i++ {
		rr := restoreAsUser(srv, f.wsID, f.attID, owner, "owner")
		if rr.Code != http.StatusOK {
			t.Fatalf("restore of a live original #%d: status = %d, want 200; body = %s", i, rr.Code, rr.Body.String())
		}
		var got models.Attachment
		if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil || got.ID != f.attID || got.DeletedAt != nil {
			t.Fatalf("restore of a live original #%d returned %+v (%v)", i, got, err)
		}
	}
}

// Past the restore window the answer is 410 attachment_expired with the
// window in details, even though GC has not reclaimed the row yet.
func TestRestoreAttachment_PastWindowIs410WithoutGC(t *testing.T) {
	t.Parallel()
	srv, _ := testServerWithAttachments(t)
	f := newRestoreAuthzFixture(t, srv)
	owner := mkUser(t, srv, "restore-expired-owner@test.com")
	if err := srv.store.AddWorkspaceMember(f.wsID, owner.ID, "owner"); err != nil {
		t.Fatalf("AddWorkspaceMember: %v", err)
	}
	old := time.Now().Add(-31 * 24 * time.Hour).UTC().Format(time.RFC3339)
	if _, err := srv.store.DB().Exec(`UPDATE attachments SET deleted_at = ? WHERE id = ?`, old, f.attID); err != nil {
		t.Fatalf("backdate: %v", err)
	}

	rr := restoreAsUser(srv, f.wsID, f.attID, owner, "owner")
	if rr.Code != http.StatusGone {
		t.Fatalf("expired restore: status = %d, want 410; body = %s", rr.Code, rr.Body.String())
	}
	var env struct {
		Error struct {
			Code    string         `json:"code"`
			Details map[string]any `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	want := (defaultOrphanGCGrace - orphanGCRefStaleWindow).Seconds()
	if env.Error.Code != "attachment_expired" || env.Error.Details["restore_window_seconds"] != want {
		t.Fatalf("expired refusal = %+v, want attachment_expired with restore_window_seconds %v", env.Error, want)
	}
	if !isTombstoned(t, srv, f.attID) {
		t.Fatal("an expired restore revived the row")
	}
}

// Over the storage limit the restore is refused with the plan-limit 403 and
// the row stays tombstoned.
func TestRestoreAttachment_OverLimitIs403AndLeavesTombstone(t *testing.T) {
	t.Parallel()
	srv, _ := testServerWithAttachments(t)
	srv.cloudMode = true

	owner := mkUser(t, srv, "restore-cap-owner@test.com")
	if _, err := srv.store.SetUserPlan(owner.ID, store.PlanWrite{Plan: "pro", Source: store.PlanSourceManual, Force: true}); err != nil {
		t.Fatal(err)
	}
	if err := srv.store.SetUserPlanOverrides(owner.ID, `{"storage_bytes":40}`); err != nil {
		t.Fatal(err)
	}
	ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "RestoreCapped", OwnerID: owner.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.store.AddWorkspaceMember(ws.ID, owner.ID, "owner"); err != nil {
		t.Fatal(err)
	}
	mk := func(name string, size int64) *models.Attachment {
		a := &models.Attachment{WorkspaceID: ws.ID, UploadedBy: owner.ID, StorageKey: "fs:" + name, ContentHash: "cap-" + name,
			MimeType: "text/plain", SizeBytes: size, Filename: name + ".txt"}
		if err := srv.store.CreateAttachment(a); err != nil {
			t.Fatalf("CreateAttachment %s: %v", name, err)
		}
		return a
	}
	gone := mk("gone", 30)
	tombstone(t, srv, ws.ID, gone.ID)
	mk("fill", 30)

	rr := restoreAsUser(srv, ws.ID, gone.ID, owner, "owner")
	if rr.Code != http.StatusForbidden {
		t.Fatalf("over-limit restore: status = %d, want 403; body = %s", rr.Code, rr.Body.String())
	}
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil || env.Error.Code != "plan_limit_exceeded" {
		t.Fatalf("over-limit refusal = %s, want plan_limit_exceeded", rr.Body.String())
	}
	if !isTombstoned(t, srv, gone.ID) {
		t.Fatal("an over-limit restore revived the row")
	}
}

// A restore drops the cached storage summary, as delete does, so the usage
// bar rises on the next read.
func TestRestoreAttachment_InvalidatesStorageCache(t *testing.T) {
	t.Parallel()
	srv, _ := testServerWithAttachments(t)
	f := newRestoreAuthzFixture(t, srv)
	owner := mkUser(t, srv, "restore-cache-owner@test.com")
	if err := srv.store.AddWorkspaceMember(f.wsID, owner.ID, "owner"); err != nil {
		t.Fatalf("AddWorkspaceMember: %v", err)
	}
	srv.storageInfoCache.set(f.wsID, &store.WorkspaceStorageInfo{})
	if rr := restoreAsUser(srv, f.wsID, f.attID, owner, "owner"); rr.Code != http.StatusOK {
		t.Fatalf("restore: %d %s", rr.Code, rr.Body.String())
	}
	if srv.storageInfoCache.get(f.wsID) != nil {
		t.Fatal("storage cache still holds the pre-restore summary")
	}
}

// The route is mounted under the workspace subrouter.
func TestRestoreAttachment_RouteIsMounted(t *testing.T) {
	t.Parallel()
	srv, slug := testServerWithAttachments(t)
	rr := doRequest(srv, "POST", "/api/v1/workspaces/"+slug+"/attachments/00000000-0000-0000-0000-000000000000/restore", nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("POST restore on a missing id: status = %d, want the handler's 404; body = %s", rr.Code, rr.Body.String())
	}
	var env struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil || env.Error.Message != "Attachment not found" {
		t.Fatalf("body = %s, want the attachment handler's not-found (a bare router 404 means the route is missing)", rr.Body.String())
	}
}

func TestServerCapabilitiesAdvertisesAttachmentRestore(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	rr := doRequest(srv, "GET", "/api/v1/server/capabilities", nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("capabilities: %d %s", rr.Code, rr.Body.String())
	}
	var caps map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &caps); err != nil {
		t.Fatal(err)
	}
	if caps["attachment_restore"] != true {
		t.Fatalf("attachment_restore = %v, want true", caps["attachment_restore"])
	}
}

// On Pad Cloud the restore handler enforces the owner's storage limit only.
// An app install already at its attachment file cap, in a workspace under
// that limit, does not block restoring one of the install's deleted uploads.
func TestRestoreAttachment_AppAtFileCapStillRestores(t *testing.T) {
	t.Parallel()
	srv, _ := testServerWithAttachments(t)
	srv.cloudMode = true

	owner := mkUser(t, srv, "restore-appcap-owner@test.com")
	if _, err := srv.store.SetUserPlan(owner.ID, store.PlanWrite{Plan: "free", Source: store.PlanSourceManual, Force: true}); err != nil {
		t.Fatalf("SetUserPlan: %v", err)
	}
	ws, err := srv.store.CreateWorkspace(models.WorkspaceCreate{Name: "RestoreAppCap", OwnerID: owner.ID})
	if err != nil {
		t.Fatalf("CreateWorkspace: %v", err)
	}
	if err := srv.store.AddWorkspaceMember(ws.ID, owner.ID, "owner"); err != nil {
		t.Fatalf("AddWorkspaceMember: %v", err)
	}
	col, err := srv.store.CreateCollection(ws.ID, models.CollectionCreate{Name: "Tasks", Schema: `{"fields":[]}`})
	if err != nil {
		t.Fatalf("CreateCollection: %v", err)
	}
	item, err := srv.store.CreateItem(ws.ID, col.ID, models.ItemCreate{Title: "Holds app files", Fields: `{}`})
	if err != nil {
		t.Fatalf("CreateItem: %v", err)
	}

	db, d := srv.store.DB(), srv.store.D()
	ts := time.Now().UTC().Format(time.RFC3339)
	install := "restore-appcap-install"
	if _, err := db.Exec(d.Rebind(`INSERT INTO app_installs (id, workspace_id, origin, state, auth_epoch, created_at, updated_at) VALUES (?, ?, ?, 'active', 1, ?, ?)`),
		install, ws.ID, "https://app.example", ts, ts); err != nil {
		t.Fatalf("insert install: %v", err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	target := ""
	for i := int64(0); i <= store.AppAttachmentMaxFiles; i++ {
		id := fmt.Sprintf("restore-appcap-%04d", i)
		if target == "" {
			target = id
		}
		if _, err := tx.Exec(d.Rebind(`INSERT INTO attachments (id, workspace_id, item_id, uploaded_by, storage_key, content_hash,
			mime_type, size_bytes, filename, created_at, filename_source, imported, via_app)
			VALUES (?, ?, ?, ?, ?, ?, 'text/plain', 1, 'app.txt', ?, 'caller', 0, ?)`),
			id, ws.ID, item.ID, owner.ID, "fs:"+id, id, ts, install); err != nil {
			t.Fatalf("seed app row: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	tombstone(t, srv, ws.ID, target)

	var live int64
	if err := db.QueryRow(d.Rebind(`SELECT COUNT(*) FROM attachments WHERE via_app = ? AND parent_id IS NULL AND deleted_at IS NULL`), install).Scan(&live); err != nil {
		t.Fatal(err)
	}
	if live != store.AppAttachmentMaxFiles {
		t.Fatalf("install has %d live files before the restore, want its cap %d", live, store.AppAttachmentMaxFiles)
	}

	rr := restoreAsUser(srv, ws.ID, target, owner, "owner")
	if rr.Code != http.StatusOK {
		t.Fatalf("restore with the install at its file cap: status = %d, want 200; body = %s", rr.Code, rr.Body.String())
	}
	if isTombstoned(t, srv, target) {
		t.Fatal("row still tombstoned after a 200")
	}
}
