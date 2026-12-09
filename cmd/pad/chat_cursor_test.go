package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/cli"
)

const (
	cursorWorkerA = "wk_0123456789abcdef0123456789abcdef"
	cursorWorkerB = "wk_fedcba9876543210fedcba9876543210"
)

var cursorTestIdentity = monitorChatIdentity{baseURL: "http://pad.test", userID: "u1"}

func cursorResolve(id monitorChatIdentity) func(context.Context) (monitorChatIdentity, error) {
	return func(context.Context) (monitorChatIdentity, error) { return id, nil }
}

// sharedFloorSink models the server: one delivered floor per agent, advanced
// by any session's acknowledgement and read back by every session's first
// contact.
type sharedFloorSink struct{ fakeChatSink }

func (s *sharedFloorSink) conversationFloor(_ context.Context, n int) (int64, string, error) {
	s.floorReads.Add(1)
	return s.deliveredSeq, fakeConversationID(n), nil
}

// armedCursorSession is one armed session: a monitor that prepared its cursor
// under worker (or none) against sink.
func armedCursorSession(t *testing.T, sink chatSink, worker string) (*monitorChat, *bytes.Buffer) {
	t.Helper()
	c := newMonitorChat(sink, newRecentSet(256, 10*time.Minute))
	var warn bytes.Buffer
	if c.prepareCursor(context.Background(), worker, cursorResolve(cursorTestIdentity), sink, &warn) {
		t.Fatalf("prepare asked for a retry; warn=%q", warn.String())
	}
	return c, &warn
}

func cursorFile(t *testing.T, worker string) *cli.ChatCursor {
	t.Helper()
	cur, err := cli.LoadChatCursor(worker)
	if err != nil || cur == nil {
		t.Fatalf("cursor file for %s = %v, %v", worker, cur, err)
	}
	return cur
}

func printedLines(out *bytes.Buffer, id string) int {
	return strings.Count(out.String(), "fetched "+id+"\n")
}

// A and B are armed (seeded) before the message exists. A prints and acks it,
// so the shared floor is 1; B's first floor fetch comes after that ack, and B
// must still print the message.
func TestMonitorChatTwoSessionsOneAgentBothPrint(t *testing.T) {
	chatSessionEnv(t)
	srv := &sharedFloorSink{fakeChatSink{heads: []chatHead{{Number: 1, ID: fakeConversationID(1), Seq: 0}}}}
	a, _ := armedCursorSession(t, srv, cursorWorkerA)
	b, _ := armedCursorSession(t, srv, cursorWorkerB)
	srv.messages = []monitorChatMessage{chatMsg("m1", 1)}

	var outA, outB bytes.Buffer
	a.handle(&outA, floorEvent(1, 1))
	if printedLines(&outA, "m1") != 1 || srv.deliveredSeq != 1 {
		t.Fatalf("A must print and ack m1: floor=%d output=%q", srv.deliveredSeq, outA.String())
	}
	b.handle(&outB, floorEvent(1, 1))
	if printedLines(&outB, "m1") != 1 {
		t.Fatalf("B must also print m1 although A already acked it: output=%q", outB.String())
	}
}

// A session restarted under the same worker id resumes from its own cursor,
// whatever a sibling has acked: no re-print and no skip.
func TestMonitorChatClearResumesOwnCursor(t *testing.T) {
	for _, shared := range []int64{1, 5} {
		t.Run(fmt.Sprintf("shared-floor-%d", shared), func(t *testing.T) {
			chatSessionEnv(t)
			srv := &sharedFloorSink{fakeChatSink{heads: []chatHead{{Number: 1, ID: fakeConversationID(1), Seq: 0}}}}
			for i := int64(1); i <= 5; i++ {
				srv.messages = append(srv.messages, chatMsg(fmt.Sprintf("m%d", i), i))
			}
			before, _ := armedCursorSession(t, srv, cursorWorkerA)
			var first bytes.Buffer
			before.handle(&first, floorEvent(1, 3))
			if got := cursorFile(t, cursorWorkerA).Conversations[1].Seq; got != 3 {
				t.Fatalf("cursor after handling 1-3 = %d", got)
			}
			srv.deliveredSeq = shared // a sibling's acks, unrelated to this session

			after, _ := armedCursorSession(t, srv, cursorWorkerA)
			var out bytes.Buffer
			after.handle(&out, floorEvent(1, 5))
			if printedLines(&out, "m4") != 1 || printedLines(&out, "m5") != 1 || strings.Count(out.String(), "fetched ") != 2 {
				t.Fatalf("restarted session must print exactly m4 and m5: %q", out.String())
			}
		})
	}
}

// A session that never connected starts at the conversation's head.
func TestMonitorChatFreshSessionStartsAtHead(t *testing.T) {
	chatSessionEnv(t)
	f := &fakeChatSink{heads: []chatHead{{Number: 1, ID: fakeConversationID(1), Seq: 7}}}
	for i := int64(1); i <= 8; i++ {
		f.messages = append(f.messages, chatMsg(fmt.Sprintf("m%d", i), i))
	}
	c, _ := armedCursorSession(t, f, cursorWorkerA)
	if got := cursorFile(t, cursorWorkerA).Conversations[1]; got.Seq != 7 || got.ID != fakeConversationID(1) {
		t.Fatalf("seed = %+v", got)
	}
	var out bytes.Buffer
	c.handle(&out, floorEvent(1, 8))
	if strings.Count(out.String(), "fetched ") != 1 || printedLines(&out, "m8") != 1 || !slices.Equal(f.after, []int64{7}) {
		t.Fatalf("a fresh session must not replay history: after=%v output=%q", f.after, out.String())
	}
}

// A conversation created after the seed has no entry: it starts at zero, so
// its first message is not skipped.
func TestMonitorChatConversationAfterSeedStartsAtZero(t *testing.T) {
	chatSessionEnv(t)
	f := &fakeChatSink{messages: []monitorChatMessage{chatMsg("m1", 1)}}
	c, _ := armedCursorSession(t, f, cursorWorkerA)
	var out bytes.Buffer
	c.handle(&out, floorEvent(2, 1))
	if printedLines(&out, "m1") != 1 || !slices.Equal(f.after, []int64{0}) {
		t.Fatalf("new conversation must start at 0: after=%v output=%q", f.after, out.String())
	}
	if got := cursorFile(t, cursorWorkerA).Conversations[2]; got.Seq != 1 || got.ID != fakeConversationID(2) {
		t.Fatalf("entry for the new conversation = %+v", got)
	}
}

// A stored entry whose conversation id differs from the server's (a reused
// number) is not trusted: the session starts at zero.
func TestMonitorChatCursorIDMismatchStartsAtZero(t *testing.T) {
	chatSessionEnv(t)
	stale := cli.NewChatCursor(cursorTestIdentity.baseURL, cursorTestIdentity.userID)
	stale.Conversations[1] = cli.ChatCursorEntry{ID: "an-older-conversation", Seq: 9}
	if err := stale.Save(cursorWorkerA); err != nil {
		t.Fatal(err)
	}
	f := &fakeChatSink{messages: []monitorChatMessage{chatMsg("m1", 1), chatMsg("m2", 2)}}
	c, _ := armedCursorSession(t, f, cursorWorkerA)
	var out bytes.Buffer
	c.handle(&out, floorEvent(1, 2))
	if strings.Count(out.String(), "fetched ") != 2 || !slices.Equal(f.after, []int64{0}) {
		t.Fatalf("id mismatch must start at 0: after=%v output=%q", f.after, out.String())
	}
	if got := cursorFile(t, cursorWorkerA).Conversations[1]; got.ID != fakeConversationID(1) || got.Seq != 2 {
		t.Fatalf("entry must now name the real conversation: %+v", got)
	}
}

// A file written for another server or account is not resumed: it is replaced
// by a seed at head.
func TestMonitorChatCursorOtherIdentityFileReseeds(t *testing.T) {
	chatSessionEnv(t)
	other := cli.NewChatCursor("http://elsewhere", "u9")
	other.Conversations[1] = cli.ChatCursorEntry{ID: fakeConversationID(1), Seq: 5}
	if err := other.Save(cursorWorkerA); err != nil {
		t.Fatal(err)
	}
	f := &fakeChatSink{heads: []chatHead{{Number: 1, ID: fakeConversationID(1), Seq: 2}}}
	armedCursorSession(t, f, cursorWorkerA)
	got := cursorFile(t, cursorWorkerA)
	if got.UserID != "u1" || got.BaseURL != cursorTestIdentity.baseURL || got.Conversations[1].Seq != 2 {
		t.Fatalf("file = %+v", got)
	}
}

// The cursor only ever holds what this process handled: a fill that stops at
// a gap persists the contiguous run, not the event's sequence.
func TestMonitorChatCursorPersistsHandledRunOnly(t *testing.T) {
	chatSessionEnv(t)
	f := &fakeChatSink{
		heads:    []chatHead{{Number: 1, ID: fakeConversationID(1), Seq: 0}},
		messages: []monitorChatMessage{chatMsg("m1", 1), chatMsg("m2", 2), chatMsg("m4", 4)},
	}
	c, _ := armedCursorSession(t, f, cursorWorkerA)
	var out bytes.Buffer
	c.handle(&out, floorEvent(1, 4))
	if strings.Count(out.String(), "fetched ") != 2 || c.delivered[1] != 2 {
		t.Fatalf("setup: delivered=%d output=%q", c.delivered[1], out.String())
	}
	if got := cursorFile(t, cursorWorkerA).Conversations[1].Seq; got != 2 {
		t.Fatalf("cursor = %d, want the handled run's end (2)", got)
	}
	if !slices.Equal(f.ackSeqs, []int64{2}) {
		t.Fatalf("acks = %v", f.ackSeqs)
	}
}

// A tombstone consumed directly advances the cursor with the ack.
func TestMonitorChatCursorTombstoneAdvances(t *testing.T) {
	chatSessionEnv(t)
	f := &fakeChatSink{heads: []chatHead{{Number: 1, ID: fakeConversationID(1), Seq: 0}}}
	c, _ := armedCursorSession(t, f, cursorWorkerA)
	p := floorEvent(1, 1)
	p.Deleted = true
	c.handle(&bytes.Buffer{}, p)
	if got := cursorFile(t, cursorWorkerA).Conversations[1].Seq; got != 1 || !slices.Equal(f.ackSeqs, []int64{1}) {
		t.Fatalf("cursor = %d acks = %v", got, f.ackSeqs)
	}
}

// An identity change discards the cursor; the next prepare seeds a new one.
func TestMonitorChatIdentityChangeDropsCursor(t *testing.T) {
	chatSessionEnv(t)
	f := &fakeChatSink{heads: []chatHead{{Number: 1, ID: fakeConversationID(1), Seq: 4}}}
	c, _ := armedCursorSession(t, f, cursorWorkerA)
	if c.cursor == nil {
		t.Fatal("cursor not prepared")
	}
	c.setIdentity(cursorTestIdentity.baseURL, "u2")
	if c.cursor != nil {
		t.Fatal("an identity change must drop the cursor")
	}
	if c.prepareCursor(context.Background(), cursorWorkerA, cursorResolve(monitorChatIdentity{cursorTestIdentity.baseURL, "u2"}), f, &bytes.Buffer{}) || c.cursor == nil {
		t.Fatal("the next prepare must seed a cursor")
	}
	if got := cursorFile(t, cursorWorkerA); got.UserID != "u2" || got.Conversations[1].Seq != 4 {
		t.Fatalf("file = %+v", got)
	}
}

// A failed save never blocks output or the ack, is reported once, and is
// retried: a duplicate event persists what an earlier handle already printed.
func TestMonitorChatCursorFailedSaveRetries(t *testing.T) {
	chatSessionEnv(t)
	f := &fakeChatSink{
		heads:    []chatHead{{Number: 1, ID: fakeConversationID(1), Seq: 0}},
		messages: []monitorChatMessage{chatMsg("m1", 1), chatMsg("m2", 2)},
	}
	c, warn := armedCursorSession(t, f, cursorWorkerA)
	path, err := cli.ChatCursorPath(cursorWorkerA)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(path)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte("in the way"), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	c.handle(&out, floorEvent(1, 1))
	c.handle(&out, floorEvent(1, 2))
	if printedLines(&out, "m1") != 1 || printedLines(&out, "m2") != 1 || !slices.Equal(f.ackSeqs, []int64{1, 2}) {
		t.Fatalf("a failed save must not block output or acks: acks=%v output=%q", f.ackSeqs, out.String())
	}
	if strings.Count(warn.String(), "\n") != 1 {
		t.Fatalf("one warning expected, got %q", warn.String())
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	c.handle(&out, floorEvent(1, 2)) // a duplicate: nothing new to print
	if printedLines(&out, "m2") != 1 {
		t.Fatalf("duplicate reprinted: %q", out.String())
	}
	if got := cursorFile(t, cursorWorkerA).Conversations[1].Seq; got != 2 {
		t.Fatalf("retry must persist the handled seq, got %d", got)
	}
}

// Prepare: a transient failure reports retry (the caller bounds it, see
// cursorPrepareBudget), a 4xx or a file error falls back to the shared floor
// with one stderr line.
func TestWatchPrepareCursorTransientRetries404FallsBack(t *testing.T) {
	transient := []error{
		errors.New("dial tcp: connection refused"),
		context.DeadlineExceeded,
		&cli.StatusError{Status: 503},
		&cli.APIError{Status: 500, Message: "boom"},
		&cli.APIError{Status: 429, Message: "slow down"},
	}
	for i, e := range transient {
		t.Run(fmt.Sprintf("transient-%d", i), func(t *testing.T) {
			chatSessionEnv(t)
			f := &fakeChatSink{headsErr: e}
			c := newMonitorChat(f, newRecentSet(256, time.Minute))
			var warn bytes.Buffer
			if !c.prepareCursor(context.Background(), cursorWorkerA, cursorResolve(cursorTestIdentity), f, &warn) || c.cursor != nil || warn.Len() != 0 {
				t.Fatalf("transient %v must retry silently: cursor=%v warn=%q", e, c.cursor, warn.String())
			}
			if path, _ := cli.ChatCursorPath(cursorWorkerA); fileExists(path) {
				t.Fatal("no file may be written on a transient failure")
			}
		})
	}
	fallback := []error{&cli.APIError{Status: 404, Message: "gone"}, &cli.StatusError{Status: 403}, &cli.APIError{Status: 401, Message: "no"}}
	for i, e := range fallback {
		t.Run(fmt.Sprintf("fallback-%d", i), func(t *testing.T) {
			chatSessionEnv(t)
			f := &fakeChatSink{headsErr: e, floor: 1, messages: []monitorChatMessage{chatMsg("m1", 1), chatMsg("m2", 2)}}
			c := newMonitorChat(f, newRecentSet(256, time.Minute))
			var warn bytes.Buffer
			for range 2 {
				if c.prepareCursor(context.Background(), cursorWorkerA, cursorResolve(cursorTestIdentity), f, &warn) || c.cursor != nil {
					t.Fatalf("a 4xx must fall back: cursor=%v", c.cursor)
				}
			}
			if strings.Count(warn.String(), "\n") != 1 {
				t.Fatalf("exactly one stderr line expected: %q", warn.String())
			}
			var out bytes.Buffer
			c.handle(&out, floorEvent(1, 2))
			if strings.Count(out.String(), "fetched ") != 1 || !slices.Equal(f.after, []int64{1}) {
				t.Fatalf("fallback must use the shared floor: after=%v output=%q", f.after, out.String())
			}
		})
	}
	t.Run("identity-4xx", func(t *testing.T) {
		chatSessionEnv(t)
		f := &fakeChatSink{}
		c := newMonitorChat(f, newRecentSet(256, time.Minute))
		var warn bytes.Buffer
		resolve := func(context.Context) (monitorChatIdentity, error) {
			return monitorChatIdentity{}, &cli.APIError{Status: 401, Message: "no"}
		}
		if c.prepareCursor(context.Background(), cursorWorkerA, resolve, f, &warn) || c.cursor != nil || warn.Len() == 0 {
			t.Fatalf("identity 401 must fall back with a line: %q", warn.String())
		}
	})
	t.Run("identity-transient", func(t *testing.T) {
		chatSessionEnv(t)
		f := &fakeChatSink{}
		c := newMonitorChat(f, newRecentSet(256, time.Minute))
		resolve := func(context.Context) (monitorChatIdentity, error) {
			return monitorChatIdentity{}, errors.New("timeout")
		}
		if !c.prepareCursor(context.Background(), cursorWorkerA, resolve, f, &bytes.Buffer{}) {
			t.Fatal("a transient identity failure must retry")
		}
	})
	t.Run("file-error", func(t *testing.T) {
		chatSessionEnv(t)
		path, _ := cli.ChatCursorPath(cursorWorkerA)
		if err := os.MkdirAll(filepath.Dir(filepath.Dir(path)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Dir(path), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
		f := &fakeChatSink{heads: []chatHead{{Number: 1, ID: fakeConversationID(1)}}}
		c := newMonitorChat(f, newRecentSet(256, time.Minute))
		var warn bytes.Buffer
		if c.prepareCursor(context.Background(), cursorWorkerA, cursorResolve(cursorTestIdentity), f, &warn) || c.cursor != nil || strings.Count(warn.String(), "\n") != 1 {
			t.Fatalf("file error must fall back with one line: cursor=%v warn=%q", c.cursor, warn.String())
		}
	})
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Guard: a session with no worker id keeps today's shared floor, byte for
// byte, and touches no cursor state.
func TestMonitorChatWorkerlessKeepsSharedFloor(t *testing.T) {
	chatSessionEnv(t)
	f := &fakeChatSink{floor: 1, heads: []chatHead{{Number: 1, ID: fakeConversationID(1), Seq: 0}}, messages: []monitorChatMessage{chatMsg("m1", 1), chatMsg("m2", 2)}}
	c, warn := armedCursorSession(t, f, "")
	if c.cursor != nil || warn.Len() != 0 {
		t.Fatalf("workerless session must have no cursor: %v %q", c.cursor, warn.String())
	}
	var out bytes.Buffer
	c.handle(&out, floorEvent(1, 2))
	if strings.Count(out.String(), "fetched ") != 1 || printedLines(&out, "m2") != 1 || !slices.Equal(f.after, []int64{1}) || !slices.Equal(f.ackSeqs, []int64{2}) {
		t.Fatalf("shared floor semantics changed: after=%v acks=%v output=%q", f.after, f.ackSeqs, out.String())
	}
	home, _ := os.UserHomeDir()
	if fileExists(filepath.Join(home, ".pad", "chat-cursor")) {
		t.Fatal("a workerless session must not create the cursor directory")
	}
}

var cursorOtherIdentity = monitorChatIdentity{baseURL: cursorTestIdentity.baseURL, userID: "u2"}

// F1: the account changes between two connections of one process. The second
// prepare must re-seed for the new account, not reuse the first one's cursor.
func TestWatchPrepareCursorIdentityChangeBetweenConnectionsReseeds(t *testing.T) {
	chatSessionEnv(t)
	f := &fakeChatSink{heads: []chatHead{{Number: 1, ID: fakeConversationID(1), Seq: 4}}}
	c, _ := armedCursorSession(t, f, cursorWorkerA)
	first := c.cursor
	if first == nil || !first.Matches(cursorTestIdentity.baseURL, "u1") {
		t.Fatalf("first cursor = %+v", first)
	}
	f.heads = []chatHead{{Number: 1, ID: fakeConversationID(1), Seq: 9}}
	if c.prepareCursor(context.Background(), cursorWorkerA, cursorResolve(cursorOtherIdentity), f, &bytes.Buffer{}) {
		t.Fatal("prepare asked for a retry")
	}
	if c.cursor == nil || c.cursor == first || !c.cursor.Matches(cursorOtherIdentity.baseURL, "u2") {
		t.Fatalf("cursor must be re-seeded for u2, got %+v", c.cursor)
	}
	if got := c.cursor.Conversations[1].Seq; got != 9 {
		t.Fatalf("re-seeded at %d, want the new head 9", got)
	}
	if got := cursorFile(t, cursorWorkerA); got.UserID != "u2" || got.Conversations[1].Seq != 9 {
		t.Fatalf("file = %+v", got)
	}
	// The same identity on the next connection reuses the cursor with no
	// server call.
	f.heads, f.headsErr = nil, errors.New("must not be asked")
	again := c.cursor
	if c.prepareCursor(context.Background(), cursorWorkerA, cursorResolve(cursorOtherIdentity), f, &bytes.Buffer{}) || c.cursor != again {
		t.Fatal("an unchanged identity must keep the cursor")
	}
}

// F1: the account changes inside one connection. The shared floor must not
// stand in for the dropped cursor: nothing prints, and the connection is
// asked to end exactly once.
func TestMonitorChatIdentityChangeWithinConnectionRequestsReconnect(t *testing.T) {
	for _, via := range []string{"floor", "summary"} {
		t.Run(via, func(t *testing.T) {
			chatSessionEnv(t)
			f := &sharedFloorSink{fakeChatSink{
				heads:    []chatHead{{Number: 1, ID: fakeConversationID(1)}},
				messages: []monitorChatMessage{chatMsg("m1", 1), chatMsg("m2", 2)},
				total:    2,
			}}
			f.deliveredSeq = 2 // the shared floor already covers everything
			c, _ := armedCursorSession(t, f, cursorWorkerA)
			reconnects := 0
			c.requestReconnect = func() { reconnects++ }
			c.sink = nil
			c.resolveIdentity = func(context.Context) (monitorChatIdentity, chatSink) { return cursorOtherIdentity, f }
			var out bytes.Buffer
			if via == "summary" {
				c.summary(&out)
			}
			c.handle(&out, floorEvent(1, 3))
			c.handle(&out, floorEvent(1, 3))
			if reconnects != 1 {
				t.Fatalf("requestReconnect called %d times, want 1", reconnects)
			}
			if strings.Contains(out.String(), "fetched ") || f.fetches != 0 || f.acks != 0 {
				t.Fatalf("the shared floor was used: fetches=%d acks=%d out=%q", f.fetches, f.acks, out.String())
			}
			if c.cursor != nil || !c.cursorLost {
				t.Fatalf("cursor=%v lost=%v", c.cursor, c.cursorLost)
			}
			// The reconnect re-prepares for the new identity and clears the loss.
			if c.prepareCursor(context.Background(), cursorWorkerA, cursorResolve(cursorOtherIdentity), f, &bytes.Buffer{}) || c.cursor == nil || c.cursorLost {
				t.Fatalf("re-prepare: cursor=%v lost=%v", c.cursor, c.cursorLost)
			}
		})
	}
}

// A session that never had a cursor (workerless, or a deliberate fallback)
// takes an identity change as before: no reconnect.
func TestMonitorChatIdentityChangeWithoutCursorKeepsSharedFloor(t *testing.T) {
	chatSessionEnv(t)
	f := &fakeChatSink{floor: 1, messages: []monitorChatMessage{chatMsg("m1", 1), chatMsg("m2", 2)}}
	c, _ := armedCursorSession(t, f, "")
	reconnects := 0
	c.requestReconnect = func() { reconnects++ }
	c.sink = nil
	c.resolveIdentity = func(context.Context) (monitorChatIdentity, chatSink) { return cursorOtherIdentity, f }
	var out bytes.Buffer
	c.handle(&out, floorEvent(1, 2))
	if reconnects != 0 || printedLines(&out, "m2") != 1 {
		t.Fatalf("reconnects=%d out=%q", reconnects, out.String())
	}
}

// F2: an answer naming no user will not change by asking again.
func TestWatchPrepareCursorNoUserIDFallsBackWithoutRetry(t *testing.T) {
	chatSessionEnv(t)
	f := &fakeChatSink{}
	c := newMonitorChat(f, newRecentSet(256, time.Minute))
	var warn bytes.Buffer
	resolve := cursorIdentityResolver("http://pad.test", func(context.Context) (*cli.LoginUser, error) { return &cli.LoginUser{}, nil })
	if c.prepareCursor(context.Background(), cursorWorkerA, resolve, f, &warn) || c.cursor != nil || strings.Count(warn.String(), "\n") != 1 {
		t.Fatalf("no user id must fall back with one line: cursor=%v warn=%q", c.cursor, warn.String())
	}
	if chatCursorTransient(errChatNoUserID) {
		t.Fatal("errChatNoUserID must not be transient")
	}
}

// F2: three consecutive transient failures stop holding the stream back; the
// stream opens with no cursor and one stderr line.
func TestWatchPrepareBudgetOpensAfterThreeTransientFailures(t *testing.T) {
	chatSessionEnv(t)
	f := &fakeChatSink{headsErr: &cli.APIError{Status: 503, Message: "down"}}
	c := newMonitorChat(f, newRecentSet(256, time.Minute))
	var budget cursorPrepareBudget
	var warn bytes.Buffer
	var held []bool
	for range chatCursorPrepareAttempts {
		retry := c.prepareCursor(context.Background(), cursorWorkerA, cursorResolve(cursorTestIdentity), f, &bytes.Buffer{})
		if !retry {
			t.Fatal("a 503 must be reported transient")
		}
		held = append(held, budget.holdBack(retry, &warn))
	}
	if !slices.Equal(held, []bool{true, true, false}) {
		t.Fatalf("hold decisions = %v, want two holds then open", held)
	}
	if c.cursor != nil {
		t.Fatal("the stream must open with no cursor")
	}
	if strings.Count(warn.String(), "\n") != 1 || !strings.Contains(warn.String(), "unavailable for now") {
		t.Fatalf("stderr = %q", warn.String())
	}
	// Pushes are not held again while the failure persists; the line is once per process.
	if budget.holdBack(true, &warn) || strings.Count(warn.String(), "\n") != 1 {
		t.Fatalf("further failures must not hold the stream back or repeat the line: %q", warn.String())
	}
	// The shared floor serves the connection.
	f.floor = 1
	f.messages = []monitorChatMessage{chatMsg("m1", 1), chatMsg("m2", 2)}
	var out bytes.Buffer
	c.handle(&out, floorEvent(1, 2))
	if printedLines(&out, "m2") != 1 || !slices.Equal(f.after, []int64{1}) {
		t.Fatalf("shared floor not used: after=%v out=%q", f.after, out.String())
	}
	// A later connection upgrades once the server answers.
	f.headsErr = nil
	f.heads = []chatHead{{Number: 1, ID: fakeConversationID(1), Seq: 2}}
	retry := c.prepareCursor(context.Background(), cursorWorkerA, cursorResolve(cursorTestIdentity), f, &bytes.Buffer{})
	if budget.holdBack(retry, &warn) || c.cursor == nil {
		t.Fatalf("the next connection must upgrade: cursor=%v", c.cursor)
	}
}

// F2: a success after two transient failures sets the cursor and resets the
// count, so a later outage gets the full allowance again.
func TestWatchPrepareBudgetSuccessResets(t *testing.T) {
	chatSessionEnv(t)
	f := &fakeChatSink{headsErr: errors.New("connection refused"), heads: []chatHead{{Number: 1, ID: fakeConversationID(1), Seq: 3}}}
	c := newMonitorChat(f, newRecentSet(256, time.Minute))
	var budget cursorPrepareBudget
	var warn bytes.Buffer
	for range 2 {
		retry := c.prepareCursor(context.Background(), cursorWorkerA, cursorResolve(cursorTestIdentity), f, &warn)
		if !budget.holdBack(retry, &warn) {
			t.Fatal("a transient failure within the allowance must hold the connection back")
		}
	}
	f.headsErr = nil
	retry := c.prepareCursor(context.Background(), cursorWorkerA, cursorResolve(cursorTestIdentity), f, &warn)
	if budget.holdBack(retry, &warn) || c.cursor == nil || budget.failures != 0 || warn.Len() != 0 {
		t.Fatalf("success must set the cursor and reset: cursor=%v failures=%d warn=%q", c.cursor, budget.failures, warn.String())
	}
	// A fresh outage is allowed two holds again.
	c.cursor, c.cursorWorker = nil, ""
	f.headsErr = errors.New("connection refused")
	path, _ := cli.ChatCursorPath(cursorWorkerA)
	_ = os.Remove(path)
	retry = c.prepareCursor(context.Background(), cursorWorkerA, cursorResolve(cursorTestIdentity), f, &warn)
	if !budget.holdBack(retry, &warn) {
		t.Fatal("the count must have been reset")
	}
}
