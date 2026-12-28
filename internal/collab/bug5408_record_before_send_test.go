package collab

import (
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// A version restore that finalizes a round while the caller is still recording
// the send leaves nothing to send in that round: the patch goes out once, in
// the election after the restore rolled back.
func TestBUG5408_RestoreDuringRecordDoesNotSendTwice(t *testing.T) {
	const itemID = "item-5408"
	bus := NewMemoryOpBus()
	defer bus.Close()
	mgr := NewRoomManager(&fakeOpLog{}, bus)
	defer mgr.Close()
	srv := newCollabTestServer(t, mgr)
	defer srv.Close()

	conn := dialWSBracket(t, srv, itemID)
	defer conn.Close()
	var requests atomic.Int32
	go func() {
		for {
			mt, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var ctl ControlMessage
			if mt != websocket.TextMessage || json.Unmarshal(data, &ctl) != nil || ctl.Type != ControlMessageApplierRequest {
				continue
			}
			requests.Add(1)
			before, after := "a", "b"
			for _, m := range []ControlMessage{
				{Type: ControlMessageApplierApplyStart, RequestID: ctl.RequestID},
				{Type: ControlMessageApplierAck, RequestID: ctl.RequestID, Before: &before, After: &after},
			} {
				b, _ := json.Marshal(m)
				_ = conn.WriteMessage(websocket.TextMessage, b)
			}
		}
	}()
	waitElectable(t, mgr, itemID, 1)
	room := roomFor(t, mgr, itemID)
	room.mu.Lock()
	for _, rc := range room.conns {
		rc.patchCapable.Store(true)
	}
	room.mu.Unlock()

	rolledBack := errors.New("simulated restore rollback")
	var recorded int
	var restoreErr error
	type result struct {
		ack *PatchAck
		err error
	}
	done := make(chan result, 1)
	go func() {
		ack, err := mgr.ApplyExternalPatch(itemID, "patch-5408", json.RawMessage(`[{"old":"a","new":"b"}]`), func(string) error {
			recorded++
			if recorded == 1 {
				restoreErr = mgr.ForceRefreshRoom(itemID, func() (int64, int64, error) { return 0, 0, rolledBack }, nil)
			}
			return nil
		})
		done <- result{ack, err}
	}()
	var got result
	select {
	case got = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("ApplyExternalPatch did not return")
	}

	if !errors.Is(restoreErr, rolledBack) {
		t.Fatalf("premise restore: %v", restoreErr)
	}
	if got.err != nil || got.ack == nil || got.ack.After != "b" {
		t.Errorf("patch after the rollback: %+v %v", got.ack, got.err)
	}
	if recorded != 2 {
		t.Errorf("beforeSend ran %d times, want 2", recorded)
	}
	if n := requests.Load(); n != 1 {
		t.Errorf("the tab received %d requests, want 1", n)
	}
	room.pendingMu.Lock()
	defer room.pendingMu.Unlock()
	if n := len(room.pendingAcks); n != 0 {
		t.Errorf("%d pending ack entries left behind", n)
	}
}
