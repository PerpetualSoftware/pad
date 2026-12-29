package collab

import (
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// BUG-5364: while a failed access re-check suspends a writable connection, its
// sync frames are dropped. A barrier used to be answered OK all the same, so
// the tab stopped protecting edits nothing had stored. Now the barrier is held
// until a clean re-check and then says whether frames were dropped. BUG-5524: a
// read-only connection that lost frames holds it too, until it can write again.

// bug5364Peer reads one connection on its own goroutine, so a test can assert
// that no barrier_ack arrived and go on reading (a gorilla read error, a
// deadline included, is permanent).
type bug5364Peer struct {
	*websocket.Conn
	acks chan ControlMessage
}

func (p *bug5364Peer) pump() {
	defer close(p.acks)
	for {
		mt, data, err := p.ReadMessage()
		if err != nil {
			return
		}
		var msg ControlMessage
		if mt == websocket.TextMessage && json.Unmarshal(data, &msg) == nil && msg.Type == ControlMessageBarrierAck {
			p.acks <- msg
		}
	}
}

func (p *bug5364Peer) wantAck(t *testing.T, n int64, ok bool) {
	t.Helper()
	select {
	case msg, open := <-p.acks:
		if !open {
			t.Fatalf("the connection closed before barrier %d was answered", n)
		}
		if msg.N != n || msg.OK == nil || *msg.OK != ok {
			t.Fatalf("barrier_ack = n %d ok %s, want n %d ok %v", msg.N, okString(msg.OK), n, ok)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("no barrier_ack, want n %d ok %v", n, ok)
	}
}

func (p *bug5364Peer) wantNoAck(t *testing.T) {
	t.Helper()
	select {
	case msg, open := <-p.acks:
		if !open {
			t.Fatal("the connection closed")
		}
		t.Fatalf("barrier %d was answered (ok %s), want no answer", msg.N, okString(msg.OK))
	case <-time.After(200 * time.Millisecond):
	}
}

// bug5364Room joins one peer (read-only with readonly) and returns it with the
// server side of its connection.
func bug5364Room(t *testing.T, readonly bool) (*RoomManager, *fakeOpLog, *bug5364Peer, *roomConn) {
	t.Helper()
	fake := &fakeOpLog{}
	bus := NewMemoryOpBus()
	t.Cleanup(func() { bus.Close() })
	mgr := NewRoomManager(fake, bus)
	srv := newCollabTestServer(t, mgr)
	t.Cleanup(srv.Close)
	dial := dialWS
	if readonly {
		dial = dialWSReadOnly
	}
	c := dial(t, srv, "item-5364")
	t.Cleanup(func() { c.Close() })
	initialCursor(t, c)
	p := &bug5364Peer{Conn: c, acks: make(chan ControlMessage, 1024)}
	go p.pump()
	bug2103WaitConns(t, mgr, "item-5364", 1) // the cursor frame goes out just before replayDone flips
	return mgr, fake, p, bug2103Conns(mgr, "item-5364")[0]
}

func TestBUG5364_ADropWhileSuspendedIsReportedAfterACleanCheck(t *testing.T) {
	mgr, fake, p, rc := bug5364Room(t, false)

	mgr.SuspendConnWrites("item-5364", rc.conn)
	sendSync(t, p.Conn, 0x01)
	sendBarrier(t, p.Conn, 1)
	p.wantNoAck(t)
	// A second failed check changes nothing.
	mgr.SuspendConnWrites("item-5364", rc.conn)
	p.wantNoAck(t)
	if n := fake.rowCount(); n != 0 {
		t.Fatalf("%d frame(s) persisted while writes were suspended", n)
	}

	mgr.SetConnWritable("item-5364", rc.conn, true)
	p.wantAck(t, 1, false)

	sendSync(t, p.Conn, 0x01) // the tab's resend
	sendBarrier(t, p.Conn, 2)
	p.wantAck(t, 2, true)
	if n := fake.rowCount(); n != 1 {
		t.Fatalf("the resend stored %d rows, want 1", n)
	}
}

func TestBUG5364_NoDropWhileSuspendedIsConfirmedAfterACleanCheck(t *testing.T) {
	mgr, fake, p, rc := bug5364Room(t, false)

	sendSync(t, p.Conn, 0x01)
	sendBarrier(t, p.Conn, 1)
	p.wantAck(t, 1, true)
	mgr.SuspendConnWrites("item-5364", rc.conn)
	sendBarrier(t, p.Conn, 2)
	p.wantNoAck(t)
	mgr.SetConnWritable("item-5364", rc.conn, true)
	p.wantAck(t, 2, true)
	if n := fake.rowCount(); n != 1 {
		t.Fatalf("%d rows stored, want 1", n)
	}
}

// A demotion does not answer the held barrier: ok=true would confirm the
// dropped frame, and ok=false would have it resent into the same drop.
func TestBUG5524_ADemotionKeepsTheBarrierUnanswered(t *testing.T) {
	mgr, fake, p, rc := bug5364Room(t, false)

	mgr.SuspendConnWrites("item-5364", rc.conn)
	sendSync(t, p.Conn, 0x01)
	sendBarrier(t, p.Conn, 1)
	p.wantNoAck(t)
	mgr.SetConnWritable("item-5364", rc.conn, false)
	p.wantNoAck(t)
	if n := fake.rowCount(); n != 0 {
		t.Fatalf("a demoted connection persisted %d frame(s)", n)
	}

	mgr.SetConnWritable("item-5364", rc.conn, true)
	p.wantAck(t, 1, false)
	sendSync(t, p.Conn, 0x01) // the tab's resend
	sendBarrier(t, p.Conn, 2)
	p.wantAck(t, 2, true)
	if n := fake.rowCount(); n != 1 {
		t.Fatalf("the resend stored %d rows, want 1", n)
	}
}

// A read-only connection's dropped frame is never confirmed, whether it was
// demoted without a failed check or joined read-only.
func TestBUG5524_AReadOnlyDropIsNotConfirmed(t *testing.T) {
	for name, joinReadOnly := range map[string]bool{"demoted": false, "joined read-only": true} {
		t.Run(name, func(t *testing.T) {
			mgr, fake, p, rc := bug5364Room(t, joinReadOnly)
			if !joinReadOnly {
				mgr.SetConnWritable("item-5364", rc.conn, false)
			}
			sendSync(t, p.Conn, 0x01)
			sendBarrier(t, p.Conn, 1)
			p.wantNoAck(t)
			if n := fake.rowCount(); n != 0 {
				t.Fatalf("a read-only connection persisted %d frame(s)", n)
			}
		})
	}
}

// The SyncStep1 every client opens with carries no edits, so dropping it is no
// loss: a viewer made an editor must not be told to resend its document.
func TestBUG5524_ADroppedHandshakeIsNotALoss(t *testing.T) {
	_, _, p, _ := bug5364Room(t, true)
	sendSync(t, p.Conn, ySyncStep1)
	sendBarrier(t, p.Conn, 1)
	p.wantAck(t, 1, true)
}

func TestBUG5364_OnlyTheLatestSuspendedBarrierIsAnswered(t *testing.T) {
	mgr, _, p, rc := bug5364Room(t, false)

	mgr.SuspendConnWrites("item-5364", rc.conn)
	sendSync(t, p.Conn, 0x01)
	sendBarrier(t, p.Conn, 1)
	sendSync(t, p.Conn, 0x02)
	sendBarrier(t, p.Conn, 2)
	p.wantNoAck(t)
	mgr.SetConnWritable("item-5364", rc.conn, true)
	p.wantAck(t, 2, false)
	p.wantNoAck(t)
}

// A drop by a restore's freeze or an eviction keeps its answer: OK, at once.
func TestBUG5364_OtherDropsAreStillAnsweredAtOnce(t *testing.T) {
	for name, arrange := range map[string]func(*RoomManager, *roomConn){
		"frozen":  func(_ *RoomManager, rc *roomConn) { rc.frozen.Store(true) },
		"evicted": func(_ *RoomManager, rc *roomConn) { rc.evicted.Store(true) },
	} {
		t.Run(name, func(t *testing.T) {
			mgr, fake, p, rc := bug5364Room(t, false)
			arrange(mgr, rc)
			sendSync(t, p.Conn, 0x01)
			sendBarrier(t, p.Conn, 1)
			p.wantAck(t, 1, true)
			if n := fake.rowCount(); n != 0 {
				t.Fatalf("a %s connection persisted %d frame(s)", name, n)
			}
		})
	}
}

// Frames and barriers racing the re-check: an OK answer never covers a frame
// that was dropped and not already reported by an earlier ok=false, and the
// answers go out in the barriers' order.
func TestBUG5364_AnOKNeverCoversAnUnreportedDrop(t *testing.T) {
	mgr, fake, p, rc := bug5364Room(t, false)
	const total = 250

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			mgr.SuspendConnWrites("item-5364", rc.conn)
			time.Sleep(200 * time.Microsecond)
			mgr.SetConnWritable("item-5364", rc.conn, true)
			time.Sleep(200 * time.Microsecond)
		}
	}()
	for i := int64(1); i <= total; i++ {
		sendSync(t, p.Conn, byte(i))
		sendBarrier(t, p.Conn, i)
		time.Sleep(100 * time.Microsecond)
	}
	close(stop)
	wg.Wait()

	var acks []ControlMessage
	for len(acks) == 0 || acks[len(acks)-1].N != total {
		select {
		case msg := <-p.acks:
			acks = append(acks, msg)
		case <-time.After(3 * time.Second):
			t.Fatalf("the last barrier was never answered (%d answers)", len(acks))
		}
	}
	stored := map[byte]bool{}
	fake.mu.Lock()
	for _, row := range fake.rows {
		stored[row.UpdateData[1]] = true
	}
	fake.mu.Unlock()
	if len(stored) == 0 || len(stored) == total {
		t.Fatalf("premise: %d of %d frames stored, want some dropped and some not", len(stored), total)
	}
	// A drop is reported by the first ok=false answered after it. That may be
	// the answer to a barrier sent BEFORE the frame, held and then answered as
	// the suspension ended, so the answer right before an OK can account for it.
	covered, last, prevOK := int64(0), int64(0), true
	for _, a := range acks {
		if a.N <= last {
			t.Fatalf("barrier %d was answered after barrier %d", a.N, last)
		}
		ok := a.OK != nil && *a.OK
		for j := covered + 1; j <= a.N; j++ {
			if ok && prevOK && !stored[byte(j)] {
				t.Fatalf("barrier %d was answered OK, but frame %d was dropped and never reported", a.N, j)
			}
		}
		covered, last, prevOK = a.N, a.N, ok
	}
}
