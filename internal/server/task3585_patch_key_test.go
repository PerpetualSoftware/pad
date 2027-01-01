package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/collab"
	"github.com/gorilla/websocket"
)

// TASK-3585: idempotency keys on patch.

func (f *patchFixture) patchKey(t *testing.T, key string, body map[string]any) (int, map[string]any, http.Header) {
	t.Helper()
	rr := doRequestWithHeaders(f.srv, "POST", f.path+"/patch", body, map[string]string{"Idempotency-Key": key})
	var out map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &out)
	return rr.Code, out, rr.Header()
}

// An insert-shaped edit keeps its anchor, so a plain retry would insert it
// twice. With a key, the retry replays the first answer.
func TestTASK3585_ReplayDoesNotApplyTwice(t *testing.T) {
	f := newPatchFixture(t, testServer(t), "the fox ran\n")
	body := map[string]any{"edits": edits("fox", "fox, then a dog,")}
	code, first, _ := f.patchKey(t, "k-1", body)
	if code != http.StatusOK {
		t.Fatalf("first: %d %v", code, first)
	}
	code, again, hdr := f.patchKey(t, "k-1", body)
	if code != http.StatusOK || hdr.Get("Idempotent-Replayed") != "true" || again["patch_id"] != first["patch_id"] || again["diff"] != first["diff"] {
		t.Fatalf("retry: %d %v %v", code, again, hdr)
	}
	if got := f.current(t).Content; got != "the fox, then a dog, ran\n" {
		t.Fatalf("the retry applied again: %q", got)
	}
	// The same key for a different request is refused.
	code, out, _ := f.patchKey(t, "k-1", map[string]any{"edits": edits("ran", "RAN")})
	if e, _ := out["error"].(map[string]any); code != http.StatusUnprocessableEntity || e["code"] != "idempotency_key_reused" {
		t.Fatalf("reused key: %d %v", code, out)
	}
	// op_key in the body is the same key, and is not part of the request.
	rr := doRequest(f.srv, "POST", f.path+"/patch", map[string]any{"edits": edits("fox", "fox, then a dog,"), "op_key": "k-1"})
	if rr.Code != http.StatusOK || rr.Header().Get("Idempotent-Replayed") != "true" {
		t.Fatalf("op_key: %d %s", rr.Code, rr.Body.String())
	}
}

// Refusals are not stored: a corrected retry with the same key proceeds.
func TestTASK3585_RefusalReleasesTheKey(t *testing.T) {
	f := newPatchFixture(t, testServer(t), "alpha\n")
	if code, out, _ := f.patchKey(t, "k-2", map[string]any{"edits": edits("nope", "x")}); code != http.StatusConflict {
		t.Fatalf("premise refusal: %d %v", code, out)
	}
	if code, out, hdr := f.patchKey(t, "k-2", map[string]any{"edits": edits("alpha", "ALPHA")}); code != http.StatusOK || hdr.Get("Idempotent-Replayed") != "" {
		t.Fatalf("corrected retry: %d %v", code, out)
	}
}

func TestTASK3585_InFlightKeyIsRefused(t *testing.T) {
	f := newPatchFixture(t, testServer(t), "alpha\n")
	// Another request holds the claim right now.
	hash := "held-by-someone-else"
	if _, err := f.srv.store.ClaimIdempotencyKey(f.item.WorkspaceID, "", "k-3", "item.patch", hash, time.Minute); err != nil {
		t.Fatal(err)
	}
	code, out, hdr := f.patchKey(t, "k-3", map[string]any{"edits": edits("alpha", "A")})
	e, _ := out["error"].(map[string]any)
	// A held key with a different hash reads as reused; what matters is that
	// nothing was written and no claim was stolen.
	if code < 400 || (e["code"] != "idempotency_in_flight" && e["code"] != "idempotency_key_reused") || f.current(t).Content != "alpha\n" {
		t.Fatalf("held key: %d %v %v", code, out, hdr)
	}
}

// fakeTab is a patch-capable tab that remembers what it applied (as the
// provider does) and can be told to ack late.
type fakeTab struct {
	conn    *websocket.Conn
	asked   atomic.Int32
	applied atomic.Int32
	acked   atomic.Int32
	lateAck atomic.Bool
	mu      sync.Mutex
	seen    map[string][2]string
	done    chan struct{}

	// patchIDs is every patch id the tab was asked to apply, in order. onAsk,
	// when set, runs as a request arrives; returning true means it dealt with
	// the request and the tab does nothing more. Both are guarded by mu.
	patchIDs []string
	onAsk    func(collab.ControlMessage) bool
}

func (ft *fakeTab) setOnAsk(fn func(collab.ControlMessage) bool) {
	ft.mu.Lock()
	defer ft.mu.Unlock()
	ft.onAsk = fn
}

func (ft *fakeTab) askedPatchIDs() []string {
	ft.mu.Lock()
	defer ft.mu.Unlock()
	return append([]string(nil), ft.patchIDs...)
}

func dialFakeTab(t *testing.T, baseURL, itemID, body string) *fakeTab {
	t.Helper()
	u, _ := url.Parse(baseURL)
	c, resp, err := websocket.DefaultDialer.Dial("ws://"+u.Host+"/api/v1/collab/"+itemID+"?applier_bracket=1&patch_capable=1", nil)
	if err != nil {
		status := ""
		if resp != nil {
			status = resp.Status
		}
		t.Fatalf("dial: %v (%s)", err, status)
	}
	ft := &fakeTab{conn: c, seen: map[string][2]string{}, done: make(chan struct{})}
	go func() {
		defer close(ft.done)
		for {
			mt, data, err := c.ReadMessage()
			if err != nil {
				return
			}
			var ctl collab.ControlMessage
			if mt != websocket.TextMessage || json.Unmarshal(data, &ctl) != nil || ctl.Type != collab.ControlMessageApplierRequest || ctl.PatchID == "" {
				continue
			}
			ft.asked.Add(1)
			send := func(m collab.ControlMessage) { b, _ := json.Marshal(m); _ = c.WriteMessage(websocket.TextMessage, b) }
			ft.mu.Lock()
			ft.patchIDs = append(ft.patchIDs, ctl.PatchID)
			onAsk := ft.onAsk
			ft.mu.Unlock()
			if onAsk != nil && onAsk(ctl) {
				continue
			}
			ft.mu.Lock()
			prev, ok := ft.seen[ctl.PatchID]
			ft.mu.Unlock()
			if !ok {
				var es []struct{ Old, New string }
				_ = json.Unmarshal(ctl.Edits, &es)
				after := body
				for _, e := range es {
					after = strings.Replace(after, e.Old, e.New, 1)
				}
				prev = [2]string{body, after}
				ft.applied.Add(1)
				ft.mu.Lock()
				ft.seen[ctl.PatchID] = prev
				ft.mu.Unlock()
			}
			send(collab.ControlMessage{Type: collab.ControlMessageApplierApplyStart, RequestID: ctl.RequestID})
			if !ok {
				_ = c.WriteMessage(websocket.BinaryMessage, []byte{0x00, 0x01, 0x02})
			}
			if ft.lateAck.Load() {
				time.Sleep(400 * time.Millisecond)
			}
			before, after := prev[0], prev[1]
			send(collab.ControlMessage{Type: collab.ControlMessageApplierAck, RequestID: ctl.RequestID, Before: &before, After: &after})
			ft.acked.Add(1)
		}
	}()
	return ft
}

func (ft *fakeTab) close() { _ = ft.conn.Close(); <-ft.done }

func waitPatchCapable(t *testing.T, srv *Server, itemID string) {
	t.Helper()
	deadline := time.Now().Add(applierProbeBudget)
	for !srv.collab.HasElectablePatchApplier(itemID) {
		if time.Now().After(deadline) {
			t.Fatal("no patch-capable applier became electable")
		}
		time.Sleep(applierProbePoll)
	}
}

// The unknown outcome resolves through the SAME connection: its tab re-acks
// the patch it applied, the retry answers 200, and it is applied once.
func TestTASK3585_UnknownResolvesThroughTheSameTab(t *testing.T) {
	restore := collab.SetApplierTimeoutsForTesting(150*time.Millisecond, 150*time.Millisecond)
	t.Cleanup(restore)
	srv := testServerWithCollab(t)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	f := newPatchFixture(t, srv, "the fox ran\n")
	tab := dialFakeTab(t, ts.URL, f.item.ID, f.current(t).Content)
	t.Cleanup(tab.close)
	waitPatchCapable(t, srv, f.item.ID)

	body := map[string]any{"edits": edits("fox", "fox, then a dog,")}
	tab.lateAck.Store(true)
	code, out, _ := f.patchKey(t, "k-u", body)
	if e, _ := out["error"].(map[string]any); code != http.StatusConflict || e["code"] != "patch_outcome_unknown" {
		t.Fatalf("premise: the first attempt's outcome is unknown; got %d %v", code, out)
	}
	tab.lateAck.Store(false)
	// The tab's late ack has gone out (as a browser's would have) before the
	// caller retries.
	for deadline := time.Now().Add(5 * time.Second); tab.acked.Load() < 1; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the tab never sent its late ack")
		}
	}
	code, out, _ = f.patchKey(t, "k-u", body)
	if code != http.StatusOK || out["diff"] == nil || out["content_state"] != contentOutcomeAppliedPendingFlush {
		t.Fatalf("retry through the same tab: %d %v", code, out)
	}
	if n := tab.applied.Load(); n != 1 {
		t.Fatalf("the tab applied the patch %d times", n)
	}
	// And now the key replays.
	if code, _, hdr := f.patchKey(t, "k-u", body); code != http.StatusOK || hdr.Get("Idempotent-Replayed") != "true" {
		t.Fatalf("replay after resolution: %d", code)
	}
}

// With that connection gone, the retry is NOT re-planned
// on another tab (an insert-shaped edit keeps its anchor); it answers
// patch_outcome_unknown with the current seq and a diff, and the other tab
// receives nothing.
func TestTASK3585_UnknownWithTheTabGoneIsNotReplanned(t *testing.T) {
	restore := collab.SetApplierTimeoutsForTesting(150*time.Millisecond, 150*time.Millisecond)
	t.Cleanup(restore)
	srv := testServerWithCollab(t)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	f := newPatchFixture(t, srv, "the fox ran\n")
	a := dialFakeTab(t, ts.URL, f.item.ID, f.current(t).Content)
	waitPatchCapable(t, srv, f.item.ID)
	body := map[string]any{"edits": edits("fox", "fox, then a dog,")}
	a.lateAck.Store(true)
	if code, out, _ := f.patchKey(t, "k-g", body); code != http.StatusConflict {
		t.Fatalf("premise unknown: %d %v", code, out)
	}
	a.close()
	b := dialFakeTab(t, ts.URL, f.item.ID, "the fox, then a dog, ran\n") // B holds A's change
	t.Cleanup(b.close)
	waitPatchCapable(t, srv, f.item.ID)

	code, out, _ := f.patchKey(t, "k-g", body)
	e, _ := out["error"].(map[string]any)
	d, _ := e["details"].(map[string]any)
	if code != http.StatusConflict || e["code"] != "patch_outcome_unknown" || d["seq"] == nil || d["diff"] == nil {
		t.Fatalf("retry with the tab gone: %d %v", code, out)
	}
	time.Sleep(150 * time.Millisecond)
	if n := b.asked.Load(); n != 0 {
		t.Fatalf("another tab was sent the patch %d time(s); it would insert it twice", n)
	}
}

func TestTASK3585_UnknownWithNoEditorLeftIsNotReplanned(t *testing.T) {
	restore := collab.SetApplierTimeoutsForTesting(150*time.Millisecond, 150*time.Millisecond)
	t.Cleanup(restore)
	srv := testServerWithCollab(t)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	f := newPatchFixture(t, srv, "the fox ran\n")
	tab := dialFakeTab(t, ts.URL, f.item.ID, f.current(t).Content)
	closeTab := sync.OnceFunc(tab.close)
	t.Cleanup(closeTab)
	waitPatchCapable(t, srv, f.item.ID)

	body := map[string]any{"edits": edits("fox", "fox, then a dog,")}
	tab.lateAck.Store(true)
	code, out, _ := f.patchKey(t, "k-flushed", body)
	if e, _ := out["error"].(map[string]any); code != http.StatusConflict || e["code"] != "patch_outcome_unknown" {
		t.Fatalf("first attempt: %d %v", code, out)
	}
	for deadline := time.Now().Add(5 * time.Second); tab.acked.Load() < 1; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the tab never sent its late ack")
		}
	}

	// Flush the edit so the pending-edit guard cannot block a direct write.
	const flushed = "the fox, then a dog, ran\n"
	maxID, ok, err := srv.store.MaxOpLogID(f.item.ID)
	if err != nil || !ok {
		t.Fatalf("MaxOpLogID: maxID=%d ok=%v err=%v", maxID, ok, err)
	}
	rr := doRequest(srv, "PATCH", f.path+"?source=collab-snapshot", map[string]any{
		"content":       flushed,
		"op_log_cursor": maxID,
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("snapshot flush: %d %s", rr.Code, rr.Body.String())
	}
	if pending, err := srv.store.ItemHasPendingContent(f.item.ID); err != nil || pending {
		t.Fatalf("after flush: pending=%v err=%v", pending, err)
	}

	closeTab()
	for deadline := time.Now().Add(applierProbeBudget); srv.collab.HasElectableApplier(f.item.ID); time.Sleep(applierProbePoll) {
		if time.Now().After(deadline) {
			t.Fatal("the closed tab is still electable")
		}
	}

	code, out, _ = f.patchKey(t, "k-flushed", body)
	e, _ := out["error"].(map[string]any)
	d, _ := e["details"].(map[string]any)
	if code != http.StatusConflict || e["code"] != "patch_outcome_unknown" || d["seq"] == nil || d["diff"] == nil {
		t.Errorf("retry with no editor left: got %d, want 409 patch_outcome_unknown with seq and diff, error=%v", code, e)
	}
	if got := f.current(t).Content; got != flushed {
		t.Errorf("stored content after retry: got %q, want %q", got, flushed)
	}
}

// patchKeyRow is the stored state of an idempotency key.
type patchKeyRow struct {
	state, patchID string
	leased         bool
	err            error
}

func readPatchKeyRow(srv *Server, key string) patchKeyRow {
	var row patchKeyRow
	var patchID, lease sql.NullString
	row.err = srv.store.DB().QueryRow(`SELECT state, patch_id, lease_until FROM idempotency_keys WHERE key = ?`, key).
		Scan(&row.state, &patchID, &lease)
	row.patchID, row.leased = patchID.String, lease.Valid
	return row
}

// newPatchTabFixture is a patch fixture with one patch-capable tab open on it.
func newPatchTabFixture(t *testing.T, srv *Server, body string) (*patchFixture, *fakeTab) {
	t.Helper()
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	f := newPatchFixture(t, srv, body)
	tab := dialFakeTab(t, ts.URL, f.item.ID, f.current(t).Content)
	t.Cleanup(tab.close)
	waitPatchCapable(t, srv, f.item.ID)
	return f, tab
}

// The tab applied the patch and the row write rolled back. The retry goes back
// to that tab with the same patch id, so the edit lands once.
func TestBUG5408_RolledBackRowWriteIsNotReapplied(t *testing.T) {
	srv := testServerWithCollab(t)
	f, tab := newPatchTabFixture(t, srv, "the fox ran\n")
	body := map[string]any{"edits": edits("fox", "fox, then a dog,")}

	restore := srv.store.SetItemUpdateCommitHookForTesting(func(*sql.Tx) error {
		return errors.New("simulated commit failure")
	})
	code, out, _ := f.patchKey(t, "k-rollback", body)
	restore()
	if code < 500 || tab.applied.Load() != 1 {
		t.Fatalf("premise: the tab applies and the row write fails; got %d %v, applied %d", code, out, tab.applied.Load())
	}

	code, out, _ = f.patchKey(t, "k-rollback", body)
	if code != http.StatusOK {
		t.Errorf("retry: %d %v", code, out)
	}
	if n := tab.applied.Load(); n != 1 {
		t.Errorf("the tab applied the patch %d times, want 1", n)
	}
	if n := tab.asked.Load(); n != 2 {
		t.Errorf("the tab was asked %d times, want 2", n)
	}
	if ids := tab.askedPatchIDs(); len(ids) != 2 || ids[0] != ids[1] {
		t.Errorf("the retry must carry the first attempt's patch id; got %v", ids)
	}
	if code, out, hdr := f.patchKey(t, "k-rollback", body); code != http.StatusOK || hdr.Get("Idempotent-Replayed") != "true" {
		t.Errorf("third call must replay: %d %v", code, out)
	}
}

// The row write rolled back and, by the retry, the tab no longer has the
// bodies of the patch it applied. It refuses without applying, the answer says
// the patch applied, and the key keeps its record.
func TestBUG5589_RetryTheTabAlreadyApplied(t *testing.T) {
	srv := testServerWithCollab(t)
	f, tab := newPatchTabFixture(t, srv, "the fox ran\n")
	body := map[string]any{"edits": edits("fox", "fox, then a dog,")}

	restore := srv.store.SetItemUpdateCommitHookForTesting(func(*sql.Tx) error {
		return errors.New("simulated commit failure")
	})
	code, out, _ := f.patchKey(t, "k-applied", body)
	restore()
	if code < 500 || tab.applied.Load() != 1 {
		t.Fatalf("premise: the tab applies and the row write fails; got %d %v, applied %d", code, out, tab.applied.Load())
	}

	tab.setOnAsk(func(ctl collab.ControlMessage) bool {
		b, _ := json.Marshal(collab.ControlMessage{Type: collab.ControlMessageApplierRefuse, RequestID: ctl.RequestID, Reason: "already_applied"})
		_ = tab.conn.WriteMessage(websocket.TextMessage, b)
		return true
	})
	code, out, _ = f.patchKey(t, "k-applied", body)
	e, _ := out["error"].(map[string]any)
	d, _ := e["details"].(map[string]any)
	if code != http.StatusConflict || e["code"] != "patch_outcome_unknown" || d["content_outcome"] != contentOutcomeAppliedPendingFlush {
		t.Errorf("retry: %d %v, want 409 patch_outcome_unknown with %s", code, out, contentOutcomeAppliedPendingFlush)
	}
	if n := tab.applied.Load(); n != 1 {
		t.Errorf("the tab applied the patch %d times, want 1", n)
	}
	ids := tab.askedPatchIDs()
	if len(ids) != 2 || ids[0] != ids[1] {
		t.Fatalf("the retry must carry the first attempt's patch id; got %v", ids)
	}
	if row := readPatchKeyRow(srv, "k-applied"); row.err != nil || row.state != "unknown" || row.patchID != ids[0] {
		t.Errorf("key after the answer: %+v, want unknown with patch id %s", row, ids[0])
	}
}

// Without a key nothing remembers the patch, so the answer must not invite a
// retry: the tab has already applied it.
func TestBUG5508_RowWriteFailureWithoutAKey(t *testing.T) {
	srv := testServerWithCollab(t)
	f, tab := newPatchTabFixture(t, srv, "the fox ran\n")

	restore := srv.store.SetItemUpdateCommitHookForTesting(func(*sql.Tx) error {
		return errors.New("simulated commit failure")
	})
	code, out, _ := f.patchKey(t, "", map[string]any{"edits": edits("fox", "fox, then a dog,")})
	restore()
	e, _ := out["error"].(map[string]any)
	d, _ := e["details"].(map[string]any)
	if code != http.StatusConflict || e["code"] != "patch_outcome_unknown" || d["content_outcome"] != contentOutcomeAppliedPendingFlush {
		t.Errorf("an applied patch with no row: %d %v, want 409 patch_outcome_unknown", code, out)
	}
	if dd, _ := d["diff"].(string); !strings.Contains(dd, "+the fox, then a dog, ran") {
		t.Errorf("details.diff = %q, want the applied edit", dd)
	}
	if n := tab.applied.Load(); n != 1 {
		t.Errorf("the tab applied the patch %d times, want 1", n)
	}
}

// By the time a tab sees the patch, the key already names it and is still
// leased, so nothing that fails afterwards can lose the record.
func TestBUG5408_PatchIsRecordedBeforeItIsSent(t *testing.T) {
	srv := testServerWithCollab(t)
	f, tab := newPatchTabFixture(t, srv, "the fox ran\n")
	type arrival struct {
		row     patchKeyRow
		patchID string
	}
	arrived := make(chan arrival, 1)
	tab.setOnAsk(func(ctl collab.ControlMessage) bool {
		select {
		case arrived <- arrival{readPatchKeyRow(srv, "k-before"), ctl.PatchID}:
		default:
		}
		return false
	})
	if code, out, _ := f.patchKey(t, "k-before", map[string]any{"edits": edits("fox", "fox, then a dog,")}); code != http.StatusOK {
		t.Fatalf("patch: %d %v", code, out)
	}
	got := <-arrived
	if got.row.err != nil {
		t.Fatal(got.row.err)
	}
	if got.row.state != "unknown" || got.row.patchID != got.patchID || !got.row.leased {
		t.Fatalf("key when patch %s arrived: %+v, want unknown, that patch id, and a lease", got.patchID, got.row)
	}
}

// A patch that cannot be recorded is not sent, and the key is free again.
func TestBUG5408_UnrecordedPatchIsNotSent(t *testing.T) {
	srv := testServerWithCollab(t)
	f, tab := newPatchTabFixture(t, srv, "the fox ran\n")
	if _, err := srv.store.DB().Exec(`CREATE TRIGGER bug5408_refuse_unknown BEFORE UPDATE ON idempotency_keys
		WHEN NEW.state = 'unknown' BEGIN SELECT RAISE(ABORT, 'simulated write failure'); END`); err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"edits": edits("fox", "fox, then a dog,")}
	code, out, _ := f.patchKey(t, "k-unrecorded", body)
	if code < 500 {
		t.Errorf("an unrecorded patch: %d %v, want 5xx", code, out)
	}
	if n := tab.asked.Load(); n != 0 {
		t.Errorf("the tab was sent an unrecorded patch %d time(s)", n)
	}
	if _, err := srv.store.DB().Exec(`DROP TRIGGER bug5408_refuse_unknown`); err != nil {
		t.Fatal(err)
	}
	code, out, _ = f.patchKey(t, "k-unrecorded", body)
	if code != http.StatusOK || tab.applied.Load() != 1 {
		t.Errorf("retry: %d %v, applied %d", code, out, tab.applied.Load())
	}
}

// A tab that refuses the patch changed nothing, so the key is released and a
// corrected request may use it.
func TestBUG5408_TabRefusalReleasesTheKey(t *testing.T) {
	srv := testServerWithCollab(t)
	f, tab := newPatchTabFixture(t, srv, "the fox ran\n")
	tab.setOnAsk(func(ctl collab.ControlMessage) bool {
		b, _ := json.Marshal(collab.ControlMessage{Type: collab.ControlMessageApplierRefuse, RequestID: ctl.RequestID, Reason: "anchor_missing"})
		_ = tab.conn.WriteMessage(websocket.TextMessage, b)
		return true
	})
	code, out, _ := f.patchKey(t, "k-refused", map[string]any{"edits": edits("wolf", "bear")})
	if e, _ := out["error"].(map[string]any); code != http.StatusConflict || e["code"] != "patch_anchor_missing" {
		t.Fatalf("premise refusal: %d %v", code, out)
	}
	tab.setOnAsk(nil)
	if code, out, _ := f.patchKey(t, "k-refused", map[string]any{"edits": edits("fox", "bear")}); code != http.StatusOK {
		t.Fatalf("corrected retry with the same key: %d %v", code, out)
	}
}

// The tab received the patch, a version restore superseded that send and
// rolled back, and the tab left. The second election finds no tab, but the
// patch was sent once, so the answer is unknown with or without a key,
// and a key's record stays.
func TestBUG5408_SupersededSendThenNoTabKeepsTheRecord(t *testing.T) {
	t.Run("with a key", func(t *testing.T) { supersededSendThenNoTab(t, "k-superseded") })
	t.Run("without a key", func(t *testing.T) { supersededSendThenNoTab(t, "") })
}

func supersededSendThenNoTab(t *testing.T, key string) {
	t.Helper()
	srv := testServer(t)
	bus := collab.NewMemoryOpBus()
	t.Cleanup(bus.Close)
	// A room is reclaimed as soon as its last connection is removed, which is
	// how the restore below knows the tab is gone.
	rm := collab.NewRoomManagerWithConfig(srv.store, bus, collab.RoomManagerConfig{GraceTTL: time.Millisecond})
	t.Cleanup(rm.Close)
	srv.SetCollabRoomManager(rm)
	f, tab := newPatchTabFixture(t, srv, "the fox ran\n")

	rolledBack := errors.New("simulated restore rollback")
	restored := make(chan error, 1)
	tab.setOnAsk(func(collab.ControlMessage) bool {
		// The commit callback runs after the restore has finalized the send
		// and while the second election waits for the restore to resolve.
		restored <- rm.ForceRefreshRoom(f.item.ID, func() (int64, int64, error) {
			_ = tab.conn.Close()
			for deadline := time.Now().Add(applierProbeBudget); rm.HasRoom(f.item.ID); time.Sleep(applierProbePoll) {
				if time.Now().After(deadline) {
					return 0, 0, errors.New("the closed tab never left the room")
				}
			}
			return 0, 0, rolledBack
		}, nil)
		return true
	})

	code, out, _ := f.patchKey(t, key, map[string]any{"edits": edits("fox", "fox, then a dog,")})
	if err := <-restored; !errors.Is(err, rolledBack) {
		t.Fatalf("premise restore: %v", err)
	}
	if ids := tab.askedPatchIDs(); len(ids) != 1 {
		t.Fatalf("premise: the patch is sent once; got %v", ids)
	}
	e, _ := out["error"].(map[string]any)
	d, _ := e["details"].(map[string]any)
	if code != http.StatusConflict || e["code"] != "patch_outcome_unknown" || d["content_outcome"] != contentOutcomeUnknown {
		t.Errorf("a patch that was sent once: %d %v, want 409 patch_outcome_unknown with an unknown outcome", code, out)
	}
	if key == "" {
		return
	}
	row := readPatchKeyRow(srv, key)
	if row.err != nil || row.state != "unknown" || row.patchID != tab.askedPatchIDs()[0] {
		t.Errorf("key after the answer: %+v, want unknown with patch id %s", row, tab.askedPatchIDs()[0])
	}
}
