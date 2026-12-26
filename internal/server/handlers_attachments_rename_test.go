package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// renameAsUser issues PATCH /attachments/{id} with a raw body as a specific
// user and workspace role, the way deleteAsUser issues a delete.
func renameAsUser(srv *Server, wsID, attachmentID, body string, user *models.User, role string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("PATCH", "/api/v1/workspaces/x/attachments/"+attachmentID, strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:1234"

	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("attachmentID", attachmentID)

	ctx := req.Context()
	ctx = context.WithValue(ctx, ctxResolvedWorkspaceID, wsID)
	ctx = context.WithValue(ctx, ctxCurrentUser, user)
	ctx = context.WithValue(ctx, ctxWorkspaceRole, role)
	ctx = context.WithValue(ctx, chi.RouteCtxKey, rctx)

	rr := httptest.NewRecorder()
	srv.handleRenameAttachment(rr, req.WithContext(ctx))
	return rr
}

// renameVia renames through the router and returns the row in the answer.
func renameVia(t *testing.T, srv *Server, slug, id, filename string) models.Attachment {
	t.Helper()
	rr := doRequest(srv, "PATCH", "/api/v1/workspaces/"+slug+"/attachments/"+id, map[string]any{"filename": filename})
	if rr.Code != http.StatusOK {
		t.Fatalf("rename to %q: %d %s", filename, rr.Code, rr.Body.String())
	}
	var a models.Attachment
	parseJSON(t, rr, &a)
	return a
}

func assertStoredFilename(t *testing.T, srv *Server, id, want string) {
	t.Helper()
	a, err := srv.store.GetAttachment(id)
	if err != nil || a == nil {
		t.Fatalf("GetAttachment(%s) = %v, %v", id, a, err)
	}
	if a.Filename != want {
		t.Errorf("stored filename = %q, want %q", a.Filename, want)
	}
}

func mkMember(t *testing.T, srv *Server, wsID, email, role string) *models.User {
	t.Helper()
	u := mkUser(t, srv, email)
	if err := srv.store.AddWorkspaceMember(wsID, u.ID, role); err != nil {
		t.Fatalf("AddWorkspaceMember %s: %v", email, err)
	}
	return u
}

func TestRenameAttachment_EditGrantCanRename(t *testing.T) {
	t.Parallel()
	srv, _ := testServerWithAttachments(t)
	f := newDeleteAuthzFixture(t, srv)
	granted := mkUser(t, srv, "rename-granted@test.com")
	if _, err := srv.store.CreateItemGrant(f.wsID, f.itemID, granted.ID, "edit", granted.ID); err != nil {
		t.Fatal(err)
	}
	rr := renameAsUser(srv, f.wsID, f.attID, `{"filename":"beach.png"}`, granted, "guest")
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rr.Code, rr.Body.String())
	}
	var got models.Attachment
	parseJSON(t, rr, &got)
	if got.ID != f.attID || got.Filename != "beach.png" || got.MimeType != "image/png" {
		t.Errorf("answered row = %+v", got)
	}
	assertStoredFilename(t, srv, f.attID, "beach.png")
}

// Every refusal carries the bytes delete answers for the same caller and row,
// whether the body is a good rename or not JSON at all: the body is read only
// after the gates.
func TestRenameAttachment_DenialBodiesMatchDelete(t *testing.T) {
	t.Parallel()
	srv, _ := testServerWithAttachments(t)
	f := newDeleteAuthzFixture(t, srv)
	other := newDeleteAuthzFixture(t, srv)

	seed := func(itemID, parentID *string, variant string) string {
		a := &models.Attachment{
			WorkspaceID: f.wsID, ItemID: itemID, ParentID: parentID, UploadedBy: "system",
			StorageKey: "fs:rename", ContentHash: "renamehash", MimeType: "image/png", SizeBytes: 64, Filename: "seed.png",
		}
		if variant != "" {
			a.Variant = &variant
		}
		if err := srv.store.CreateAttachment(a); err != nil {
			t.Fatal(err)
		}
		return a.ID
	}
	foreignParent := seed(&other.itemID, nil, "")
	thumb := seed(&f.itemID, &f.attID, "thumb-sm")
	deleted := seed(&f.itemID, nil, "")
	tombstone(t, srv, f.wsID, deleted)

	sideCol, err := srv.store.CreateCollection(f.wsID, models.CollectionCreate{Name: "Side", Schema: `{"fields":[]}`})
	if err != nil {
		t.Fatal(err)
	}
	owner := mkMember(t, srv, f.wsID, "rename-owner@test.com", "owner")
	viewer := mkMember(t, srv, f.wsID, "rename-viewer@test.com", "viewer")
	restricted := mkMember(t, srv, f.wsID, "rename-restricted@test.com", "editor")
	if err := srv.store.SetMemberCollectionAccess(f.wsID, restricted.ID, "specific", []string{sideCol.ID}); err != nil {
		t.Fatal(err)
	}
	stranger := mkUser(t, srv, "rename-stranger@test.com")
	viewGrant := mkUser(t, srv, "rename-viewgrant@test.com")
	if _, err := srv.store.CreateItemGrant(f.wsID, f.itemID, viewGrant.ID, "view", viewGrant.ID); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		label, attID string
		user         *models.User
		role         string
		wantCode     int
	}{
		{"missing id", "", owner, "owner", http.StatusBadRequest},
		{"absent row", "00000000-0000-0000-0000-000000000000", owner, "owner", http.StatusNotFound},
		{"row in another workspace", other.attID, owner, "owner", http.StatusNotFound},
		{"unattached row in another workspace", other.orphan, owner, "owner", http.StatusNotFound},
		{"deleted row", deleted, owner, "owner", http.StatusNotFound},
		{"foreign parent item", foreignParent, owner, "owner", http.StatusNotFound},
		{"hidden parent item", f.attID, stranger, "guest", http.StatusNotFound},
		{"hidden thumbnail", thumb, stranger, "guest", http.StatusNotFound},
		{"thumbnail for a restricted editor", thumb, restricted, "editor", http.StatusNotFound},
		{"thumbnail with a view grant", thumb, viewGrant, "guest", http.StatusForbidden},
		{"view grant", f.attID, viewGrant, "guest", http.StatusForbidden},
		{"unattached for a restricted editor", f.orphan, restricted, "editor", http.StatusNotFound},
		{"unattached below editor", f.orphan, viewer, "viewer", http.StatusForbidden},
	} {
		want := deleteAsUser(srv, f.wsID, tc.attID, tc.user, tc.role)
		if want.Code != tc.wantCode {
			t.Fatalf("%s: delete = %d, want %d; body = %s", tc.label, want.Code, tc.wantCode, want.Body.String())
		}
		for _, body := range []string{`{"filename":"new.png"}`, `{not json`} {
			rr := renameAsUser(srv, f.wsID, tc.attID, body, tc.user, tc.role)
			if rr.Code != want.Code || rr.Body.String() != want.Body.String() {
				t.Errorf("%s, body %s: rename = %d %q, delete = %d %q",
					tc.label, body, rr.Code, rr.Body.String(), want.Code, want.Body.String())
			}
		}
	}
	assertStoredFilename(t, srv, f.attID, "bound.png")
	assertStoredFilename(t, srv, f.orphan, "orphan.png")
	assertStoredFilename(t, srv, other.orphan, "orphan.png")
	assertStoredFilename(t, srv, thumb, "seed.png")
	assertStoredFilename(t, srv, deleted, "seed.png")

	// Past the gates: a thumbnail is a usage error, an unattached file renames.
	rr := renameAsUser(srv, f.wsID, thumb, `{not json`, owner, "owner")
	if rr.Code != http.StatusBadRequest || veErrorCode(rr) != "derived_attachment" {
		t.Errorf("thumbnail as owner: %d %s, want 400 derived_attachment", rr.Code, rr.Body.String())
	}
	if rr := renameAsUser(srv, f.wsID, f.orphan, `{"filename":"loose.png"}`, owner, "owner"); rr.Code != http.StatusOK {
		t.Errorf("unattached as owner: %d %s, want 200", rr.Code, rr.Body.String())
	}
}

func TestRenameAttachment_ArchivedItem(t *testing.T) {
	t.Parallel()
	srv, _ := testServerWithAttachments(t)
	f := newDeleteAuthzFixture(t, srv)
	owner := mkMember(t, srv, f.wsID, "rename-archived@test.com", "owner")
	if err := srv.store.DeleteItem(f.itemID); err != nil {
		t.Fatal(err)
	}
	if rr := renameAsUser(srv, f.wsID, f.attID, `{"filename":"kept.png"}`, owner, "owner"); rr.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", rr.Code, rr.Body.String())
	}
	assertStoredFilename(t, srv, f.attID, "kept.png")
}

func TestRenameAttachment_ReadTokenRefused(t *testing.T) {
	t.Parallel()
	srv, _ := testServerWithAttachments(t)
	f := newDeleteAuthzFixture(t, srv)
	owner := mkMember(t, srv, f.wsID, "rename-token@test.com", "owner")
	ws, err := srv.store.GetWorkspaceByID(f.wsID)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		scopes string
		want   int
	}{{`["read"]`, http.StatusForbidden}, {`["write"]`, http.StatusOK}} {
		tok, err := srv.store.CreateAPIToken(owner.ID, models.APITokenCreate{Name: c.scopes, Scopes: c.scopes}, 90, 365)
		if err != nil {
			t.Fatal(err)
		}
		rr := veDoBearer(srv, "PATCH", "/api/v1/workspaces/"+ws.Slug+"/attachments/"+f.attID, map[string]any{"filename": "token.png"}, tok.Token)
		if rr.Code != c.want {
			t.Errorf("%s token: %d %s, want %d", c.scopes, rr.Code, rr.Body.String(), c.want)
		}
	}
}

func TestAttachmentRenameName(t *testing.T) {
	t.Parallel()
	const (
		empty    = "Enter a file name."
		slash    = `A file name can't contain / or \.`
		unusable = "That name can't be used. Enter a different one."
		keepPDF  = "Keep the file ending (.pdf)."
		noEnding = "This file has no ending, so its name can't contain a dot."
		noStem   = "Enter a name before the file ending (.pdf)."
		tooLong  = "That name is too long."
	)
	long := strings.Repeat("a", 251)
	for _, c := range []struct{ stored, raw, name, source, refusal string }{
		{"a.pdf", "b.pdf", "b.pdf", "caller", ""},
		{"a.pdf", "Meeting: notes.PDF", "Meeting: notes.PDF", "caller", ""},
		{"a.PDF", "b.pdf", "b.pdf", "caller", ""},
		{"a.pdf", "  b.pdf ", "b.pdf", "normalised", ""},
		{"a.pdf", `my "best".pdf`, "my best.pdf", "normalised", ""},
		{"a.pdf", "nul.pdf", "_nul.pdf", "normalised", ""},
		{"a.pdf", "b.pdf..", "b.pdf", "normalised", ""},
		{"a.pdf", "", "", "", empty},
		{"a.pdf", " \t ", "", "", empty},
		{"a.pdf", "x/b.pdf", "", "", slash},
		{"a.pdf", `x\b.pdf`, "", "", slash},
		{"a.pdf", "\u202e\u202e", "", "", unusable},
		{"a.pdf", "..", "", "", unusable},
		{"a.pdf", "b\x00.pdf", "", "", unusable},
		{"a.pdf", "b.png", "", "", keepPDF},
		{"a.pdf", "b", "", "", keepPDF},
		{"a.pdf", "b.pdf.svg", "", "", keepPDF},
		// The ending is read after normalizing, so a hidden character neither
		// smuggles another ending in nor makes the right one look wrong.
		{"a.pdf", "b.p\u202edf", "b.pdf", "normalised", ""},
		{"a.pdf", "b.p\vdf", "b.pdf", "normalised", ""},
		{"a.pdf", "b.s\u202evg", "", "", keepPDF},
		{"a.pdf", ".pdf", "", "", noStem},
		{"a.pdf", "\u202e .pdf", "", "", noStem},
		{"a.pdf", long + ".pdf", long + ".pdf", "caller", ""},
		{"a.pdf", long + "a.pdf", "", "", tooLong},
		{"a.pdf", strings.Repeat("\u00e9", 126) + ".pdf", "", "", tooLong},
		// Rows stored before names were normalized: the served ending counts.
		{"x.s\vvg", "y.bin", "y.bin", "caller", ""},
		{"x.s\vvg", "y.svg", "", "", "Keep the file ending (.bin)."},
		{"x.p\u202edf", "y.pdf", "y.pdf", "caller", ""},
		{"x.\u017fvg", "y.svg", "", "", "Keep the file ending (.\u017fvg)."},
		{"notes", "minutes", "minutes", "caller", ""},
		{"notes", "minutes.", "minutes", "normalised", ""},
		{"notes", "notes v1.2", "", "", noEnding},
		{"notes", "minutes.txt", "", "", noEnding},
		{"...", "minutes", "minutes", "caller", ""},
	} {
		name, source, refusal := attachmentRenameName(c.stored, c.raw)
		if name != c.name || source != c.source || refusal != c.refusal {
			t.Errorf("attachmentRenameName(%q, %q) = %q, %q, %q; want %q, %q, %q",
				c.stored, c.raw, name, source, refusal, c.name, c.source, c.refusal)
		}
	}
}

func TestRenameAttachment_BodyAndNameRefusals(t *testing.T) {
	t.Parallel()
	srv, slug := testServerWithAttachments(t)
	id, _, _ := uploadHelper(t, srv, slug, "screen.png", realPNG())
	wsID := mustWorkspaceID(t, srv, slug)
	owner := mkMember(t, srv, wsID, "rename-body@test.com", "owner")
	for _, c := range []struct{ body, code string }{
		{``, "bad_request"},
		{`{not json`, "bad_request"},
		{`{}`, "bad_request"},
		{`{"filename":null}`, "bad_request"},
		{`{"filename":7}`, "bad_request"},
		{`{"filename":""}`, "invalid_filename"},
		{`{"filename":"screen.pdf"}`, "invalid_filename"},
	} {
		rr := renameAsUser(srv, wsID, id, c.body, owner, "owner")
		if rr.Code != http.StatusBadRequest || veErrorCode(rr) != c.code {
			t.Errorf("body %q: %d %s, want 400 %s", c.body, rr.Code, rr.Body.String(), c.code)
		}
	}
	assertStoredFilename(t, srv, id, "screen.png")
}

// The answer carries the stored name, which is not always the one sent.
func TestRenameAttachment_AnswersWithStoredName(t *testing.T) {
	t.Parallel()
	srv, slug, wsID, itemID := mimeDispoFixture(t)
	pdf := seedStoredRow(t, srv, wsID, itemID, "application/pdf", "report.pdf", []byte("%PDF-1.4\n"), "", "")
	legacy := seedStoredRow(t, srv, wsID, itemID, "text/xml", "x.s\vvg", []byte(svgBytes), "", "")
	for _, c := range []struct{ id, send, want string }{
		{pdf, `the "final" one.pdf`, "the final one.pdf"},
		{pdf, "nul.pdf", "_nul.pdf"},
		{legacy, "drawing.bin", "drawing.bin"},
	} {
		if got := renameVia(t, srv, slug, c.id, c.send); got.Filename != c.want {
			t.Errorf("rename to %q answered %q, want %q", c.send, got.Filename, c.want)
		}
		assertStoredFilename(t, srv, c.id, c.want)
	}
}

// The served type and the disposition kind come from the stored MIME type, so
// a rename changes only the name; a revalidation carries the new one too.
func TestRenameAttachment_Download(t *testing.T) {
	t.Parallel()
	srv, slug, wsID, itemID := mimeDispoFixture(t)
	for _, c := range []struct{ mime, from, to, kind string }{
		{"application/pdf", "report.pdf", "minutes.pdf", "inline"},
		{"text/xml", "data.xml", "feed.xml", "attachment"},
	} {
		id := seedStoredRow(t, srv, wsID, itemID, c.mime, c.from, []byte("body of "+c.from), "", "")
		before := serveAttachment(t, srv, slug, id, "GET", "")
		renameVia(t, srv, slug, id, c.to)
		after := serveAttachment(t, srv, slug, id, "GET", "")
		if b, a := before.Header().Get("Content-Type"), after.Header().Get("Content-Type"); a != b || a == "" {
			t.Errorf("%s: Content-Type %q became %q", c.from, b, a)
		}
		for name, rr := range map[string]*httptest.ResponseRecorder{c.from: before, c.to: after} {
			d := rr.Header().Get("Content-Disposition")
			if !strings.HasPrefix(d, c.kind) || !strings.Contains(d, name) {
				t.Errorf("Content-Disposition = %q, want %s naming %s", d, c.kind, name)
			}
		}
		again := attachmentGet(srv, "GET", "/api/v1/workspaces/"+slug+"/attachments/"+id, before.Header().Get("ETag"))
		if again.Code != http.StatusNotModified {
			t.Fatalf("revalidation = %d, want 304", again.Code)
		}
		if d := again.Header().Get("Content-Disposition"); !strings.Contains(d, c.to) {
			t.Errorf("304 Content-Disposition = %q, want it to name %s", d, c.to)
		}
	}
}

func TestRenameAttachment_ExportImport(t *testing.T) {
	t.Parallel()
	src, slug := testServerWithAttachments(t)
	png, _, _ := uploadHelper(t, src, slug, "screen.png", realPNG())
	txt, _, _ := uploadHelper(t, src, slug, "notes.txt", []byte("plain text\n"))
	renameVia(t, src, slug, png, "beach.PNG")
	renameVia(t, src, slug, txt, `my "minutes".txt`)
	bundle := doRequest(src, "GET", "/api/v1/workspaces/"+slug+"/export?format=tar", nil)
	if bundle.Code != http.StatusOK {
		t.Fatalf("export: %d %s", bundle.Code, bundle.Body.String())
	}

	dest, _ := testServerWithAttachments(t)
	rr := postBundle(dest, "Renamed", bundle.Body.Bytes())
	if rr.Code != http.StatusCreated {
		t.Fatalf("import: %d %s", rr.Code, rr.Body.String())
	}
	var ws models.Workspace
	parseJSON(t, rr, &ws)
	var list struct {
		Attachments []struct {
			Filename string `json:"filename"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal(doRequest(dest, "GET", "/api/v1/workspaces/"+ws.Slug+"/attachments", nil).Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, a := range list.Attachments {
		got[a.Filename] = true
	}
	if len(got) != 2 || !got["beach.PNG"] || !got["my minutes.txt"] {
		t.Errorf("imported names = %v, want beach.PNG and my minutes.txt", got)
	}
}
