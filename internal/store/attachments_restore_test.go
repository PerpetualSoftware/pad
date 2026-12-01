package store

import (
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// Store-level tests for RestoreAttachment and the workspace-scoped
// SoftDeleteAttachment (TASK-4937).

// attRestoreFixture is one workspace holding an original with two thumbnail
// variants, plus a second workspace for cross-workspace rows.
type attRestoreFixture struct {
	s        *Store
	wsID     string
	otherWS  string
	original *models.Attachment
	variants []*models.Attachment
}

func newAttRestoreFixture(t *testing.T) *attRestoreFixture {
	t.Helper()
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Restore")
	other := createTestWorkspace(t, s, "Restore Other")
	f := &attRestoreFixture{s: s, wsID: ws.ID, otherWS: other.ID}
	f.original = &models.Attachment{
		WorkspaceID: ws.ID, UploadedBy: "u", StorageKey: "fs:restore-orig", ContentHash: "restore-orig",
		MimeType: "image/png", SizeBytes: 100, Filename: "orig.png",
	}
	if err := s.CreateAttachment(f.original); err != nil {
		t.Fatalf("CreateAttachment original: %v", err)
	}
	for _, v := range []string{models.AttachmentVariantThumbSm, models.AttachmentVariantThumbMd} {
		variant := v
		a := &models.Attachment{
			WorkspaceID: ws.ID, UploadedBy: "u", StorageKey: "fs:restore-" + v, ContentHash: "restore-" + v,
			MimeType: "image/png", SizeBytes: 10, Filename: "orig." + v + ".png",
			ParentID: &f.original.ID, Variant: &variant,
		}
		if err := s.CreateAttachment(a); err != nil {
			t.Fatalf("CreateAttachment %s: %v", v, err)
		}
		f.variants = append(f.variants, a)
	}
	return f
}

// foreignVariant inserts a row in the OTHER workspace whose parent_id names
// this fixture's original: the shape a malformed or copied row can take,
// since parent_id has no foreign key and no same-workspace constraint.
func (f *attRestoreFixture) foreignVariant(t *testing.T) *models.Attachment {
	t.Helper()
	v := models.AttachmentVariantThumbSm
	a := &models.Attachment{
		WorkspaceID: f.otherWS, UploadedBy: "u", StorageKey: "fs:restore-foreign", ContentHash: "restore-foreign",
		MimeType: "image/png", SizeBytes: 10, Filename: "foreign.png",
		ParentID: &f.original.ID, Variant: &v,
	}
	if err := f.s.CreateAttachment(a); err != nil {
		t.Fatalf("CreateAttachment foreign variant: %v", err)
	}
	return a
}

func (f *attRestoreFixture) deletedAt(t *testing.T, id string) *time.Time {
	t.Helper()
	a, err := f.s.GetAttachment(id)
	if err != nil || a == nil {
		t.Fatalf("GetAttachment(%s) = %v, %v", id, a, err)
	}
	return a.DeletedAt
}

// withinWindow is a cutoff an hour in the past: a row tombstoned now is
// inside the restore window.
func withinWindow() time.Time { return time.Now().Add(-time.Hour) }

func TestRestoreAttachment_RestoresOriginalAndVariants(t *testing.T) {
	t.Parallel()
	f := newAttRestoreFixture(t)
	if err := f.s.SoftDeleteAttachment(f.wsID, f.original.ID); err != nil {
		t.Fatalf("SoftDeleteAttachment: %v", err)
	}
	for _, v := range f.variants {
		if f.deletedAt(t, v.ID) == nil {
			t.Fatalf("variant %s not tombstoned by the cascade", v.ID)
		}
	}

	got, err := f.s.RestoreAttachment(f.wsID, f.original.ID, withinWindow())
	if err != nil {
		t.Fatalf("RestoreAttachment: %v", err)
	}
	if got == nil || got.ID != f.original.ID || got.DeletedAt != nil {
		t.Fatalf("returned row = %+v, want the live original", got)
	}
	if f.deletedAt(t, f.original.ID) != nil {
		t.Error("original still tombstoned after restore")
	}
	for _, v := range f.variants {
		if f.deletedAt(t, v.ID) != nil {
			t.Errorf("variant %s still tombstoned after restore", v.ID)
		}
	}
}

func TestRestoreAttachment_ForeignWorkspaceVariantUntouched(t *testing.T) {
	t.Parallel()
	f := newAttRestoreFixture(t)
	foreign := f.foreignVariant(t)

	// The delete cascade is workspace-scoped: the foreign row stays live.
	if err := f.s.SoftDeleteAttachment(f.wsID, f.original.ID); err != nil {
		t.Fatalf("SoftDeleteAttachment: %v", err)
	}
	if f.deletedAt(t, foreign.ID) != nil {
		t.Fatal("deleting an original tombstoned a row in another workspace")
	}

	// And so is the restore: a foreign tombstone carrying the same parent_id
	// stays tombstoned.
	if err := f.s.SoftDeleteAttachment(f.otherWS, foreign.ID); err != nil {
		t.Fatalf("SoftDeleteAttachment foreign: %v", err)
	}
	if _, err := f.s.RestoreAttachment(f.wsID, f.original.ID, withinWindow()); err != nil {
		t.Fatalf("RestoreAttachment: %v", err)
	}
	if f.deletedAt(t, foreign.ID) == nil {
		t.Error("restoring an original revived a row in another workspace")
	}
}

func TestSoftDeleteAttachment_OtherWorkspaceIsNoRows(t *testing.T) {
	t.Parallel()
	f := newAttRestoreFixture(t)
	if err := f.s.SoftDeleteAttachment(f.otherWS, f.original.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("SoftDeleteAttachment from another workspace = %v, want sql.ErrNoRows", err)
	}
	if f.deletedAt(t, f.original.ID) != nil {
		t.Error("a delete addressed to another workspace tombstoned the row")
	}
}

func TestRestoreAttachment_LiveRowIsReturnedUnchanged(t *testing.T) {
	t.Parallel()
	f := newAttRestoreFixture(t)
	got, err := f.s.RestoreAttachment(f.wsID, f.original.ID, withinWindow())
	if err != nil {
		t.Fatalf("RestoreAttachment on a live row: %v", err)
	}
	if got == nil || got.ID != f.original.ID || got.DeletedAt != nil {
		t.Fatalf("returned row = %+v, want the live original", got)
	}
}

func TestRestoreAttachment_PastCutoffIsExpired(t *testing.T) {
	t.Parallel()
	f := newAttRestoreFixture(t)
	if err := f.s.SoftDeleteAttachment(f.wsID, f.original.ID); err != nil {
		t.Fatalf("SoftDeleteAttachment: %v", err)
	}
	// A cutoff in the future puts the tombstone before it: past the window.
	_, err := f.s.RestoreAttachment(f.wsID, f.original.ID, time.Now().Add(time.Hour))
	if !errors.Is(err, ErrAttachmentRestoreExpired) {
		t.Fatalf("err = %v, want ErrAttachmentRestoreExpired", err)
	}
	if f.deletedAt(t, f.original.ID) == nil {
		t.Error("an expired restore revived the row")
	}
}

func TestRestoreAttachment_WrongWorkspaceOrMissingIsNoRows(t *testing.T) {
	t.Parallel()
	f := newAttRestoreFixture(t)
	if err := f.s.SoftDeleteAttachment(f.wsID, f.original.ID); err != nil {
		t.Fatalf("SoftDeleteAttachment: %v", err)
	}
	if _, err := f.s.RestoreAttachment(f.otherWS, f.original.ID, withinWindow()); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("restore from another workspace = %v, want sql.ErrNoRows", err)
	}
	if f.deletedAt(t, f.original.ID) == nil {
		t.Error("a restore addressed to another workspace revived the row")
	}
	if _, err := f.s.RestoreAttachment(f.wsID, newID(), withinWindow()); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("restore of a missing id = %v, want sql.ErrNoRows", err)
	}
}

func TestRestoreAttachment_ClaimAfterRestoreClaimsNothing(t *testing.T) {
	t.Parallel()
	f := newAttRestoreFixture(t)
	if err := f.s.SoftDeleteAttachment(f.wsID, f.original.ID); err != nil {
		t.Fatalf("SoftDeleteAttachment: %v", err)
	}
	if _, err := f.s.RestoreAttachment(f.wsID, f.original.ID, withinWindow()); err != nil {
		t.Fatalf("RestoreAttachment: %v", err)
	}
	claimed, err := f.s.ClaimSoftDeletedAttachment(f.original.ID, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("ClaimSoftDeletedAttachment: %v", err)
	}
	if claimed {
		t.Fatal("the GC claim took a restored row")
	}
	if a, _ := f.s.GetAttachment(f.original.ID); a == nil {
		t.Fatal("restored row is gone")
	}
}

func TestRestoreAttachment_RestoreAfterClaimIsNoRows(t *testing.T) {
	t.Parallel()
	f := newAttRestoreFixture(t)
	if err := f.s.SoftDeleteAttachment(f.wsID, f.original.ID); err != nil {
		t.Fatalf("SoftDeleteAttachment: %v", err)
	}
	claimed, err := f.s.ClaimSoftDeletedAttachment(f.original.ID, time.Now().Add(time.Hour))
	if err != nil || !claimed {
		t.Fatalf("ClaimSoftDeletedAttachment = %v, %v; want a claim", claimed, err)
	}
	if _, err := f.s.RestoreAttachment(f.wsID, f.original.ID, withinWindow()); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("restore after the claim = %v, want sql.ErrNoRows", err)
	}
}

// Over the storage limit the restore is refused and the row stays
// tombstoned. Only the original's size counts, matching upload.
func TestRestoreAttachment_OverLimitLeavesTombstone(t *testing.T) {
	t.Parallel()
	f := newStorageFixture(t, "free")
	limit := int64(DefaultFreeLimits.StorageBytes)

	a := &models.Attachment{ID: newID(), WorkspaceID: f.wsID, ItemID: &f.itemID, StorageKey: "fs:" + newID(), ContentHash: newID(),
		MimeType: "application/octet-stream", SizeBytes: 10, Filename: "f.bin"}
	if err := f.s.CreateAttachmentForLiveItem(a, WithPlanLimit()); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := f.s.SoftDeleteAttachment(f.wsID, a.ID); err != nil {
		t.Fatalf("SoftDeleteAttachment: %v", err)
	}
	// Fill to five bytes short of the limit: the 10-byte original no longer fits.
	if err := f.add(limit-5, true, WithPlanLimit()); err != nil {
		t.Fatalf("fill: %v", err)
	}

	_, err := f.s.RestoreAttachment(f.wsID, a.ID, withinWindow(), WithPlanLimit())
	ple := planLimitErr(t, err)
	if ple.Result.Requested != 10 || ple.Result.Feature != "storage_bytes" {
		t.Fatalf("refusal = %+v, want 10 requested bytes of storage_bytes", ple.Result)
	}
	got, err := f.s.GetAttachment(a.ID)
	if err != nil || got == nil || got.DeletedAt == nil {
		t.Fatalf("row after the refused restore = %+v, %v; want it still tombstoned", got, err)
	}

	// Without the option (self-hosted callers) the same restore lands.
	if _, err := f.s.RestoreAttachment(f.wsID, a.ID, withinWindow()); err != nil {
		t.Fatalf("unlimited restore: %v", err)
	}
}

// Only the original's size is checked, not the variants': a restore whose
// original fits lands even when its variants would not.
func TestRestoreAttachment_LimitCountsOnlyTheOriginal(t *testing.T) {
	t.Parallel()
	f := newStorageFixture(t, "free")
	limit := int64(DefaultFreeLimits.StorageBytes)

	a := &models.Attachment{ID: newID(), WorkspaceID: f.wsID, ItemID: &f.itemID, StorageKey: "fs:" + newID(), ContentHash: newID(),
		MimeType: "image/png", SizeBytes: 10, Filename: "f.png"}
	if err := f.s.CreateAttachmentForLiveItem(a, WithPlanLimit()); err != nil {
		t.Fatalf("create: %v", err)
	}
	v := models.AttachmentVariantThumbMd
	variant := &models.Attachment{ID: newID(), WorkspaceID: f.wsID, ItemID: &f.itemID, StorageKey: "fs:" + newID(), ContentHash: newID(),
		MimeType: "image/png", SizeBytes: 1000, Filename: "f.thumb.png", ParentID: &a.ID, Variant: &v}
	if err := f.s.CreateAttachment(variant); err != nil {
		t.Fatalf("variant: %v", err)
	}
	if err := f.s.SoftDeleteAttachment(f.wsID, a.ID); err != nil {
		t.Fatalf("SoftDeleteAttachment: %v", err)
	}
	if err := f.add(limit-10, true, WithPlanLimit()); err != nil {
		t.Fatalf("fill: %v", err)
	}
	if _, err := f.s.RestoreAttachment(f.wsID, a.ID, withinWindow(), WithPlanLimit()); err != nil {
		t.Fatalf("restore whose original fits exactly: %v", err)
	}
}

// Restore enforces the workspace storage limit and nothing else: an app
// install's attachment caps (AppAttachmentMaxFiles, AppAttachmentMaxBytes)
// bound app uploads, not a restore. An install already at its file cap, in a
// workspace under its storage limit, gets its deleted upload back.
func TestRestoreAttachment_AppAtFileCapStillRestores(t *testing.T) {
	t.Parallel()
	f := newStorageFixture(t, "free")
	install := insertTestInstall(t, f.s, f.wsID, "active", 1)

	tx, err := f.s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	ts := now()
	ids := make([]string, AppAttachmentMaxFiles+1)
	for i := range ids {
		ids[i] = newID()
		if _, err := tx.Exec(f.s.q(`INSERT INTO attachments (id, workspace_id, item_id, uploaded_by, storage_key, content_hash,
			mime_type, size_bytes, filename, created_at, filename_source, imported, via_app)
			VALUES (?, ?, ?, ?, ?, ?, 'text/plain', 1, 'app.txt', ?, 'caller', 0, ?)`),
			ids[i], f.wsID, f.itemID, f.owner.ID, "fs:"+ids[i], ids[i], ts, install); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	target := ids[0]
	if err := f.s.SoftDeleteAttachment(f.wsID, target); err != nil {
		t.Fatalf("SoftDeleteAttachment: %v", err)
	}

	liveAppFiles := func() int64 {
		t.Helper()
		var n int64
		if err := f.s.db.QueryRow(f.s.q(`SELECT COUNT(*) FROM attachments
			WHERE via_app = ? AND parent_id IS NULL AND deleted_at IS NULL`), install).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := liveAppFiles(); n != AppAttachmentMaxFiles {
		t.Fatalf("install has %d live files before the restore, want its cap %d", n, AppAttachmentMaxFiles)
	}

	got, err := f.s.RestoreAttachment(f.wsID, target, withinWindow(), WithPlanLimit())
	if err != nil {
		t.Fatalf("restore with the install at its file cap: %v", err)
	}
	if got == nil || got.DeletedAt != nil {
		t.Fatalf("returned row = %+v, want it live", got)
	}
	if n := liveAppFiles(); n != AppAttachmentMaxFiles+1 {
		t.Fatalf("install has %d live files after the restore, want %d", n, AppAttachmentMaxFiles+1)
	}
}
