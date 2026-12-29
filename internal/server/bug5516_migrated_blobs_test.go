package server

import (
	"context"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store/storetest"
)

// TestBUG5516_SweepKeepsMigratedBlobs: a blob older than the grace period whose
// row arrived through the PostgreSQL migration's copy survives both sweeps.
func TestBUG5516_SweepKeepsMigratedBlobs(t *testing.T) {
	t.Parallel()
	srv, slug := testServerWithAttachments(t)
	item := createItem(t, srv, slug, "tasks", map[string]interface{}{"title": "Has a file"})
	content := []byte("migrated file")
	hash, key := putRowlessBlob(t, srv, content)

	src := storetest.NewSQLite(t)
	ws, err := src.CreateWorkspace(models.WorkspaceCreate{Name: "Source"})
	if err != nil {
		t.Fatal(err)
	}
	sourceItem := "source-item"
	att := &models.Attachment{
		WorkspaceID: ws.ID,
		ItemID:      &sourceItem,
		UploadedBy:  "source-user",
		StorageKey:  key,
		ContentHash: hash,
		MimeType:    "application/octet-stream",
		SizeBytes:   int64(len(content)),
		Filename:    "kept.bin",
		CreatedAt:   time.Now().Add(-90 * 24 * time.Hour),
	}
	if err := src.CreateAttachment(att); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.store.CopyWorkspaceAttachments(src, src.Q(), ws.ID, workspaceIDForSlug(t, srv, slug),
		map[string]string{sourceItem: item.ID}); err != nil {
		t.Fatal(err)
	}

	// A cutoff in the future makes the blob older than the grace period.
	cutoff := time.Now().Add(time.Hour)
	if _, err := srv.runRowlessBlobSweep(context.Background(), cutoff); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.runOrphanGCSweep(context.Background(), cutoff); err != nil {
		t.Fatal(err)
	}
	if err := statBlob(t, srv, key); err != nil {
		t.Errorf("the migrated blob was deleted: %v", err)
	}
	got, err := srv.store.GetAttachment(att.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.DeletedAt != nil || got.ItemID == nil || *got.ItemID != item.ID {
		t.Errorf("migrated row = %+v, want it live and attached to %s", got, item.ID)
	}
}
