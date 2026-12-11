package server

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

type capRefusal struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details"`
}

func decodeCapRefusal(t *testing.T, code int, body []byte) capRefusal {
	t.Helper()
	planLimitRefusal(t, body, code)
	var env struct {
		Error capRefusal `json:"error"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatal(err)
	}
	return env.Error
}

// An upload refused because of recently deleted files: the 403 says why and
// when there will be room, and the refused blob is reclaimed. The limit is 40
// bytes, so the bound is 500 MB and 40 bytes.
func TestTASK3631_UploadRefusedForRecentlyDeletedFiles(t *testing.T) {
	t.Parallel()
	srv, ws, token := refusedBlobServer(t)
	created := time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Second)
	gone := &models.Attachment{WorkspaceID: ws.ID, StorageKey: "fs:gone", ContentHash: "gone", MimeType: "text/plain",
		SizeBytes: 600 << 20, Filename: "gone.txt", CreatedAt: created}
	if err := srv.store.CreateAttachment(gone); err != nil {
		t.Fatal(err)
	}
	if err := srv.store.SoftDeleteAttachment(ws.ID, gone.ID); err != nil {
		t.Fatal(err)
	}

	rr := capUpload(srv, ws.Slug, token, []byte(strings.Repeat("a", 20)))
	e := decodeCapRefusal(t, rr.Code, rr.Body.Bytes())
	available := created.Add(store.DefaultAttachmentGrace)
	want := "This file (20 B) can't be added yet. Recently deleted files are kept for a while so they can be restored, and they are using 600 MB of storage in the owner's account. There will be room for it after " + available.Format("January 2, 2006") + "."
	if e.Message != want {
		t.Errorf("message = %q\nwant      %q", e.Message, want)
	}
	for key, v := range map[string]any{
		"reason": "recently_deleted_files", "recently_deleted_bytes": float64(600 << 20), "available_at": available.Format(time.RFC3339),
		"limit": float64(40), "current": float64(0), "requested": float64(20), "plan": "pro", "payer_is_you": true,
	} {
		if e.Details[key] != v {
			t.Errorf("details[%q] = %v, want %v", key, e.Details[key], v)
		}
	}
	if keys := fsBackendKeys(t, srv); len(keys) != 0 {
		t.Errorf("blobs on disk after the refused upload: %v, want none", keys)
	}

	// A refusal by the limit on live files is unchanged, deleted files or not.
	rr = capUpload(srv, ws.Slug, token, []byte(strings.Repeat("b", 41)))
	e = decodeCapRefusal(t, rr.Code, rr.Body.Bytes())
	if want := "This file (41 B) would take the owner's account past its 40 B storage limit on the Pro plan (0 B used). Existing files stay available; deleting files frees space."; e.Message != want {
		t.Errorf("live-limit message = %q\nwant %q", e.Message, want)
	}
	if got, want := slices.Sorted(maps.Keys(e.Details)), []string{"current", "feature", "limit", "payer_is_you", "plan", "requested", "upgrade_url"}; !slices.Equal(got, want) {
		t.Errorf("live-limit details keys = %v, want %v", got, want)
	}

	// The grace configured on the server is the window the check uses.
	srv.SetOrphanGCConfig(0, 24*time.Hour)
	if rr := capUpload(srv, ws.Slug, token, []byte(strings.Repeat("a", 20))); rr.Code != http.StatusCreated {
		t.Fatalf("upload with the deleted file outside the grace: %d %s", rr.Code, rr.Body.String())
	}
}

func TestTASK3631_RecentDeletesMessageNamesTheWorkspace(t *testing.T) {
	t.Parallel()
	got := planLimitMessage(nil, &store.LimitResult{Feature: "storage_bytes", Limit: 100 << 20, Plan: "free", Requested: 2 << 20,
		Scope: store.StorageScopeWorkspace, RecentlyDeletedBytes: 600 << 20, AvailableAt: time.Date(2027, 1, 5, 23, 59, 0, 0, time.UTC)})
	want := "This file (2 MB) can't be added yet. Recently deleted files are kept for a while so they can be restored, and they are using 600 MB of storage in this workspace. There will be room for it after January 5, 2027."
	if got != want {
		t.Errorf("message = %q\nwant      %q", got, want)
	}
}

// The store's window is the GC's effective grace, the floor included.
func TestTASK3631_StoreGraceFollowsTheOrphanGC(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	for _, configured := range []time.Duration{0, 48 * time.Hour, time.Minute} {
		srv.SetOrphanGCConfig(0, configured)
		if got, want := srv.store.AttachmentGrace(), srv.orphanGCGraceConfigured(); got != want {
			t.Errorf("configured %s: store grace = %s, GC grace = %s", configured, got, want)
		}
	}
}
