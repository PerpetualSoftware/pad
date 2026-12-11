package appstore

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

// TASK-3631: recently deleted files refuse an app upload at its row insert,
// not at admission (the content hash is unknown there), and the refused
// upload takes its blob with it.
func TestTASK3631_AppUploadRefusedForRecentlyDeletedFiles(t *testing.T) {
	ctx := context.Background()
	f := newCappedUploadFixture(t, true, "20") // the bound is 500 MB and 20 bytes
	f.a.opts.Reclaimer = reclaimRecorder(func(_, key string) {
		if err := f.blobs.Delete(ctx, key); err != nil {
			t.Error(err)
		}
	})
	gone := &models.Attachment{WorkspaceID: f.ws.ID, StorageKey: "fs:gone", ContentHash: "gone", MimeType: "text/plain",
		SizeBytes: 500<<20 + 10, Filename: "gone.txt"}
	if err := f.s.CreateAttachment(gone); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SoftDeleteAttachment(f.ws.ID, gone.ID); err != nil {
		t.Fatal(err)
	}

	body := []byte(strings.Repeat("p", 11))
	pending, err := f.a.StageUpload(ctx, f.spec, f.mine.ID, AppUpload{Body: bytes.NewReader(body), DeclaredSize: int64(len(body)), Filename: "p.txt"}, f.actor)
	if err != nil {
		t.Fatalf("admission refused on recently deleted files: %v", err)
	}
	defer pending.Close()
	if n := blobFiles(t, f.blobDir); n != 1 {
		t.Fatalf("blobs on disk after staging = %d, want 1", n)
	}
	_, err = pending.Insert(ctx)
	if !errors.Is(err, store.ErrAppStorageLimit) {
		t.Fatalf("insert past the bound: err = %v, want ErrAppStorageLimit", err)
	}
	if strings.ContainsAny(err.Error(), "0123456789") {
		t.Errorf("the refusal carries a number: %q", err)
	}
	pending.Close()
	if n := blobFiles(t, f.blobDir); n != 0 {
		t.Errorf("blobs on disk after the refused upload = %d, want 0", n)
	}

	if _, err := f.upload(ctx, f.spec, f.mine.ID, body[:10], "q.txt"); err != nil {
		t.Fatalf("landing on the bound: %v", err)
	}
}
