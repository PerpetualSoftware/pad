package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/collab"
	"github.com/PerpetualSoftware/pad/internal/models"
)

// BUG-5605: a patch an open editor confirmed is recorded only when the item's
// restore boundary has not moved since the patch was sent.

func bug5605Count(t *testing.T, srv *Server, query string, args ...any) int {
	t.Helper()
	var n int
	if err := srv.store.DB().QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// The redaction commits after the editor confirmed the patch and before the
// row write's transaction begins.
func TestBUG5605_RedactionBeforeTheRowWrite(t *testing.T) {
	t.Run("with a key", func(t *testing.T) { redactionBeforeTheRowWrite(t, "k-5605") })
	t.Run("without a key", func(t *testing.T) { redactionBeforeTheRowWrite(t, "") })
}

func redactionBeforeTheRowWrite(t *testing.T, key string) {
	t.Helper()
	const token = "zqx5605k7"
	srv := testServerWithCollab(t)
	f, tab := newPatchTabFixture(t, srv, "the "+token+" ran\n")

	hookRuns := 0
	var appliedAtHook int32
	var redactedSeq int64
	restore := srv.store.SetAfterItemPreLockReadHookForTesting(func(string) {
		srv.store.SetAfterItemPreLockReadHookForTesting(nil)
		hookRuns++
		appliedAtHook = tab.applied.Load()
		bug5510RedactItem(t, srv, f.item.WorkspaceID, f.item.ID, token)
		redactedSeq = f.current(t).Seq
	})
	code, out, _ := f.patchKey(t, key, map[string]any{"edits": edits(token+" ran", token+" ran, then slept")})
	restore()
	if hookRuns != 1 || appliedAtHook != 1 || tab.applied.Load() != 1 {
		t.Fatalf("premise: the redaction follows the one apply; hook runs %d, applied %d then %d", hookRuns, appliedAtHook, tab.applied.Load())
	}

	e, _ := out["error"].(map[string]any)
	d, _ := e["details"].(map[string]any)
	if code != http.StatusConflict || e["code"] != "patch_outcome_unknown" || d["content_outcome"] != contentOutcomeUnknown {
		t.Errorf("answer: %d %v, want 409 patch_outcome_unknown with an unknown outcome", code, out)
	}
	if b, _ := json.Marshal(out); strings.Contains(string(b), token) {
		t.Errorf("the answer holds the token: %s", b)
	}
	if n := bug5605Count(t, srv, `SELECT COUNT(*) FROM item_patches WHERE item_id = ?`, f.item.ID); n != 0 {
		t.Errorf("item_patches rows for the item = %d, want 0", n)
	}
	if n := bug5605Count(t, srv, `SELECT COUNT(*) FROM item_patches WHERE edits LIKE ?`, "%"+token+"%"); n != 0 {
		t.Errorf("item_patches rows holding the token = %d, want 0", n)
	}
	if got := f.current(t).Seq; got != redactedSeq {
		t.Errorf("item seq = %d, want the redaction's %d", got, redactedSeq)
	}
	if key == "" {
		return
	}
	var state, stored string
	if err := srv.store.DB().QueryRow(`SELECT state, COALESCE(response, '') || COALESCE(base_body, '') FROM idempotency_keys WHERE key = ?`, key).Scan(&state, &stored); err != nil {
		t.Fatal(err)
	}
	if state != "unknown" {
		t.Errorf("key state = %q, want unknown", state)
	}
	if strings.Contains(stored, token) {
		t.Errorf("the key's row holds the token: %s", stored)
	}
}

// The boundary moves after the handler read the item and before the send that
// the editor confirms. That editor already holds the restored text, so the
// patch is recorded.
func TestBUG5605_RestoreBeforeTheSendDoesNotRefuse(t *testing.T) {
	t.Run("with a key", func(t *testing.T) { restoreBeforeTheSend(t, "k-5605-before") })
	t.Run("without a key", func(t *testing.T) { restoreBeforeTheSend(t, "") })
}

func restoreBeforeTheSend(t *testing.T, key string) {
	t.Helper()
	const body = "the fox ran\n"
	srv := testServerWithCollab(t)
	f, tab := newPatchTabFixture(t, srv, body)

	// The first send is superseded without being applied. While the room is
	// held, the boundary moves in the store; the room is then released with its
	// tab still connected, so the patch is sent again. The body the boundary is
	// stamped with is the one the tab holds.
	release := errors.New("release the room without a refresh")
	held := make(chan error, 1)
	var boundary int64
	tab.setOnAsk(func(collab.ControlMessage) bool {
		tab.setOnAsk(nil)
		held <- srv.collab.ForceRefreshRoom(f.item.ID, func() (int64, int64, error) {
			text := body
			u, err := srv.store.UpdateItem(f.item.ID, models.ItemUpdate{Content: &text, MarkRestoreBoundary: true})
			if err != nil {
				return 0, 0, err
			}
			boundary = u.Seq
			return 0, 0, release
		}, nil)
		return true
	})

	code, out, _ := f.patchKey(t, key, map[string]any{"edits": edits("fox", "fox, then a dog,")})
	if err := <-held; !errors.Is(err, release) {
		t.Fatalf("premise: the boundary moves while the room is held: %v", err)
	}
	if boundary <= f.item.Seq || tab.asked.Load() != 2 || tab.applied.Load() != 1 {
		t.Fatalf("premise: the patch is sent again past the boundary and applied once; boundary %d, item read at %d, asked %d, applied %d",
			boundary, f.item.Seq, tab.asked.Load(), tab.applied.Load())
	}
	if code != http.StatusOK {
		t.Fatalf("patch: %d %v, want 200", code, out)
	}
	if n := bug5605Count(t, srv, `SELECT COUNT(*) FROM item_patches WHERE item_id = ?`, f.item.ID); n != 1 {
		t.Errorf("item_patches rows for the item = %d, want 1", n)
	}
}
