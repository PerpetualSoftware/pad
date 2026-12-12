package store

import (
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

type attachmentFilenameCase struct {
	name, source, wantName, wantSource string
}

var callerFilenames = []attachmentFilenameCase{
	{"x\u202Egvs.txt", "caller", "xgvs.txt", "normalised"},
	{"x.s\u202Evg", "caller", "x.bin", "normalised"},
	{"Meeting: notes.pdf", "caller", "Meeting: notes.pdf", "caller"},
	{"", "caller", "upload.bin", "substituted"},
}

func (c attachmentFilenameCase) check(t *testing.T, s *Store, db rowQueryer, a *models.Attachment) {
	t.Helper()
	var name, source string
	if err := db.QueryRow(s.q("SELECT filename, filename_source FROM attachments WHERE id = ?"), a.ID).Scan(&name, &source); err != nil {
		t.Fatal(err)
	}
	if name != c.wantName || source != c.wantSource {
		t.Errorf("%q (%s) stored as %q (%s), want %q (%s)", c.name, c.source, name, source, c.wantName, c.wantSource)
	}
	if a.Filename != name || a.FilenameSource != source {
		t.Errorf("returned %q (%s), stored %q (%s)", a.Filename, a.FilenameSource, name, source)
	}
}

func TestCreateAttachmentFilename(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Filenames")
	for _, c := range callerFilenames {
		a := &models.Attachment{
			WorkspaceID: ws.ID, UploadedBy: "u", StorageKey: "fs:" + newID(), ContentHash: newID(),
			MimeType: "text/plain", SizeBytes: 1, Filename: c.name, FilenameSource: c.source,
		}
		if err := s.CreateAttachment(a); err != nil {
			t.Fatal(err)
		}
		c.check(t, s, s.db, a)
	}
}

func TestCreateAttachmentVariantFilename(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Variant filenames")
	parent := seedAttachmentNamed(t, s, ws, "photo.png")
	derived := attachmentFilenameCase{"thumb\u202E.png", "derived", "thumb.png", "derived"}
	for _, c := range append(callerFilenames, derived) {
		variant := newID()
		a := &models.Attachment{
			WorkspaceID: ws.ID, ParentID: &parent.ID, Variant: &variant,
			StorageKey: "fs:" + newID(), ContentHash: newID(), MimeType: "image/png", SizeBytes: 1,
			Filename: c.name, FilenameSource: c.source,
		}
		if ok, err := s.CreateAttachmentVariantIfParentLive(a); err != nil || !ok {
			t.Fatalf("CreateAttachmentVariantIfParentLive returned %v, %v", ok, err)
		}
		c.check(t, s, s.db, a)
	}
}

func TestFencedCreateAttachmentFilename(t *testing.T) {
	t.Parallel()
	f := newFenceFixture(t)
	u := createTestUser(t, f.s, "upload@example.com", "Uploader", "test-password")
	actor := FencedActor{Kind: "user", UserID: u.ID}
	tx, err := f.s.BeginFenced(t.Context(), f.spec())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	item, err := tx.CreateItem(FencedItemCreate{CollectionID: f.companion.ID, Title: "Files", Actor: actor})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range callerFilenames {
		a, err := tx.CreateAttachment(FencedAttachmentCreate{
			ItemID: item.ID, Actor: actor, StorageKey: "fs:" + newID(), ContentHash: newID(),
			MimeType: "text/plain", Size: 1, Filename: c.name, FilenameSource: c.source,
		})
		if err != nil {
			t.Fatal(err)
		}
		c.check(t, f.s, tx.tx, a)
	}
}
