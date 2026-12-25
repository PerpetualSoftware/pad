package store

import (
	"database/sql"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// seedRenameThumb adds a thumbnail row of parentID in ws.
func seedRenameThumb(t *testing.T, s *Store, ws *models.Workspace, parentID, variant, mime, filename string) string {
	t.Helper()
	a := &models.Attachment{
		WorkspaceID: ws.ID, ParentID: &parentID, Variant: &variant, UploadedBy: "u",
		StorageKey: "fs:" + newID(), ContentHash: newID(), MimeType: mime, SizeBytes: 1,
		Filename: filename, FilenameSource: "derived",
	}
	if err := s.CreateAttachment(a); err != nil {
		t.Fatal(err)
	}
	return a.ID
}

func assertAttachmentName(t *testing.T, s *Store, id, wantName, wantSource string) {
	t.Helper()
	a, err := s.GetAttachment(id)
	if err != nil || a == nil {
		t.Fatalf("GetAttachment(%s) = %v, %v", id, a, err)
	}
	if a.Filename != wantName || a.FilenameSource != wantSource {
		t.Errorf("stored %q (%s), want %q (%s)", a.Filename, a.FilenameSource, wantName, wantSource)
	}
}

func TestRenameAttachment_ThumbnailsFollow(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Rename")
	other := createTestWorkspace(t, s, "Rename other")
	orig := seedAttachmentNamed(t, s, ws, "photo.webp")
	bystander := seedAttachmentNamed(t, s, ws, "bystander.webp")
	sm := seedRenameThumb(t, s, ws, orig.ID, "thumb-sm", "image/png", "photo.thumb-sm.png")
	md := seedRenameThumb(t, s, ws, orig.ID, "thumb-md", "image/jpeg", "photo.thumb-md.jpg")
	// parent_id has no same-workspace constraint, so this row can exist.
	foreign := seedRenameThumb(t, s, other, orig.ID, "thumb-sm", "image/png", "photo.thumb-sm.png")

	got, err := s.RenameAttachment(ws.ID, orig.ID, "beach.webp", "caller")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != orig.ID || got.Filename != "beach.webp" || got.FilenameSource != "caller" || got.ContentHash != orig.ContentHash {
		t.Errorf("returned row = %+v", got)
	}
	assertAttachmentName(t, s, orig.ID, "beach.webp", "caller")
	assertAttachmentName(t, s, sm, "beach.thumb-sm.png", "derived")
	assertAttachmentName(t, s, md, "beach.thumb-md.jpg", "derived")
	assertAttachmentName(t, s, foreign, "photo.thumb-sm.png", "derived")
	assertAttachmentName(t, s, bystander.ID, "bystander.webp", "unknown")
}

// The store keeps its own insert rule: whatever name it is handed, the stored
// one is servable and its source says whether it was changed.
func TestRenameAttachment_Source(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Rename sources")
	for _, c := range append([]attachmentFilenameCase{
		{"plain.txt", "normalised", "plain.txt", "normalised"},
	}, callerFilenames...) {
		a := seedAttachmentNamed(t, s, ws, "before.txt")
		got, err := s.RenameAttachment(ws.ID, a.ID, c.name, c.source)
		if err != nil {
			t.Fatalf("%q: %v", c.name, err)
		}
		c.check(t, s, s.db, got)
	}
}

func TestRenameAttachment_NoRow(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Rename none")
	other := createTestWorkspace(t, s, "Rename none other")
	live := seedAttachmentNamed(t, s, ws, "live.txt")
	thumb := seedRenameThumb(t, s, ws, live.ID, "thumb-sm", "image/png", "live.thumb-sm.png")
	deleted := seedAttachmentNamed(t, s, ws, "deleted.txt")
	if err := s.SoftDeleteAttachment(ws.ID, deleted.ID); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ label, wsID, id, name, source string }{
		{"absent", ws.ID, newID(), "", ""},
		{"another workspace", other.ID, live.ID, "live.txt", "unknown"},
		{"thumbnail", ws.ID, thumb, "live.thumb-sm.png", "derived"},
		{"deleted", ws.ID, deleted.ID, "deleted.txt", "unknown"},
	} {
		if a, err := s.RenameAttachment(c.wsID, c.id, "new.txt", "caller"); !errors.Is(err, sql.ErrNoRows) || a != nil {
			t.Errorf("%s: RenameAttachment = %v, %v, want sql.ErrNoRows", c.label, a, err)
		}
		if c.name != "" {
			assertAttachmentName(t, s, c.id, c.name, c.source)
		}
	}
}

// Whichever rename lands last, the original and its thumbnails share one stem.
func TestRenameAttachment_ConcurrentKeepsOneStem(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Rename race")
	orig := seedAttachmentNamed(t, s, ws, "start.png")
	sm := seedRenameThumb(t, s, ws, orig.ID, "thumb-sm", "image/png", "start.thumb-sm.png")
	md := seedRenameThumb(t, s, ws, orig.ID, "thumb-md", "image/png", "start.thumb-md.png")
	for range 25 {
		start := make(chan struct{})
		var wg sync.WaitGroup
		for _, name := range []string{"left.png", "right.png"} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if _, err := s.RenameAttachment(ws.ID, orig.ID, name, "caller"); err != nil {
					t.Errorf("rename to %s: %v", name, err)
				}
			}()
		}
		close(start)
		wg.Wait()
		a, err := s.GetAttachment(orig.ID)
		if err != nil {
			t.Fatal(err)
		}
		stem := strings.TrimSuffix(a.Filename, ".png")
		if stem != "left" && stem != "right" {
			t.Fatalf("original is %q after both renames", a.Filename)
		}
		assertAttachmentName(t, s, sm, stem+".thumb-sm.png", "derived")
		assertAttachmentName(t, s, md, stem+".thumb-md.png", "derived")
		if t.Failed() {
			return
		}
	}
}
