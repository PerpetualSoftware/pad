package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/cli"
	"github.com/spf13/cobra"
)

// TASK-4317 (DOC-5087 section 5): the monitor names the seqs it printed.

// h1 printed, 2 Mine, 3 a tombstone of an unprinted message, h4 printed: the
// ack covers 4 and lists 1 and 4 only.
func TestMonitorAckCarriesPrintedSeqsOnly(t *testing.T) {
	chatSessionEnv(t)
	mine := chatMsg("b", 2)
	mine.Mine = true
	f := &fakeChatSink{messages: []monitorChatMessage{chatMsg("a", 1), mine, {ID: "c", Seq: 3, Deleted: true}, chatMsg("d", 4)}}
	c := newSeededMonitorChat(f, newRecentSet(256, 10*60*1e9))
	var out bytes.Buffer
	c.handle(&out, watchStreamPayload{Conversation: 1, MessageID: "d", MessageSeq: 4})
	if f.acks != 1 || f.seq != 4 || !slices.Equal(f.received[0], []int64{1, 4}) {
		t.Fatalf("acks=%d seq=%d received=%v out=%q", f.acks, f.seq, f.received, out.String())
	}
	// A printed retraction is a line, but not a receipt.
	c.printedIDs["e"] = true
	f.messages = append(f.messages, monitorChatMessage{ID: "e", Seq: 5, Deleted: true})
	c.handle(&out, watchStreamPayload{Conversation: 1, MessageID: "e", MessageSeq: 5, Deleted: true})
	if !strings.Contains(out.String(), "message e retracted") || f.seq != 5 || len(f.received[len(f.received)-1]) != 0 {
		t.Fatalf("retraction ack received=%v out=%q", f.received, out.String())
	}
	// A failed print records nothing and acks nothing.
	f.messages = append(f.messages, chatMsg("g", 6))
	acks := f.acks
	c.handle(failChatWriter{}, watchStreamPayload{Conversation: 1, MessageID: "g", MessageSeq: 6})
	if f.acks != acks || len(c.receipts[1]) != 0 {
		t.Fatalf("failed print acked or recorded: acks=%d receipts=%v", f.acks, c.receipts)
	}
}

func TestMonitorKeepsReceiptsAcrossFailedAck(t *testing.T) {
	chatSessionEnv(t)
	f := &fakeChatSink{messages: []monitorChatMessage{chatMsg("a", 1), chatMsg("b", 2)}}
	c := newSeededMonitorChat(f, newRecentSet(256, 10*60*1e9))
	var out bytes.Buffer
	f.failAck = true
	c.handle(&out, watchStreamPayload{Conversation: 1, MessageID: "a", MessageSeq: 1})
	if f.acks != 1 || !slices.Equal(f.received[0], []int64{1}) || !slices.Equal(c.receipts[1], []int64{1}) {
		t.Fatalf("first ack received=%v kept=%v", f.received, c.receipts)
	}
	c.now = func() time.Time { return time.Now().Add(monitorChatFloorBackoff) }
	c.handle(&out, watchStreamPayload{Conversation: 1, MessageID: "b", MessageSeq: 2})
	if f.acks != 2 || !slices.Equal(f.received[1], []int64{1, 2}) || len(c.receipts[1]) != 0 {
		t.Fatalf("retry received=%v kept=%v", f.received, c.receipts)
	}
	// A duplicate event re-acks with nothing left to list.
	c.handle(&out, watchStreamPayload{Conversation: 1, MessageID: "b", MessageSeq: 2})
	if f.acks != 3 || len(f.received[2]) != 0 {
		t.Fatalf("duplicate received=%v", f.received)
	}
}

func TestMonitorReceiptsClearedOnIdentityChange(t *testing.T) {
	chatSessionEnv(t)
	f := &fakeChatSink{messages: []monitorChatMessage{chatMsg("a", 1)}}
	c := newSeededMonitorChat(f, newRecentSet(256, 10*60*1e9))
	f.failAck = true
	c.handle(&bytes.Buffer{}, watchStreamPayload{Conversation: 1, MessageID: "a", MessageSeq: 1})
	if !slices.Equal(c.receipts[1], []int64{1}) {
		t.Fatalf("kept %v", c.receipts)
	}
	c.setIdentity("https://other.example", "someone-else")
	if len(c.receipts) != 0 {
		t.Fatalf("receipts survive an identity change: %v", c.receipts)
	}
}

func TestMonitorReceiptsCapDropsOldest(t *testing.T) {
	c := newMonitorChat(nil, newRecentSet(4, 10*60*1e9))
	for seq := int64(1); seq <= monitorChatReceiptCap+5; seq++ {
		c.recordReceipt(1, seq)
	}
	c.recordReceipt(1, monitorChatReceiptCap+5) // a repeat is not listed twice
	got := c.receipts[1]
	if len(got) != monitorChatReceiptCap || got[0] != 6 || got[len(got)-1] != monitorChatReceiptCap+5 {
		t.Fatalf("len=%d first=%d last=%d", len(got), got[0], got[len(got)-1])
	}
}

// The wire ack carries seq and, when there is one, the received list: never
// the local direction choice.
func TestMonitorAckWireBody(t *testing.T) {
	chatSessionEnv(t)
	if _, err := cli.WriteChatDirection(); err != nil {
		t.Fatal(err)
	}
	if !cli.ChatDirectionOn() {
		t.Fatal("direction not on")
	}
	var bodies []map[string]any
	ts := setupPushTest(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/v1/me/conversations/12/delivered" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		raw, _ := io.ReadAll(r.Body)
		var in map[string]any
		if err := json.Unmarshal(raw, &in); err != nil {
			t.Error(err)
		}
		bodies = append(bodies, in)
		fmt.Fprint(w, `{"delivered_seq":4}`)
	}))
	sink := httpChatSink{client: cli.NewClientFromURL(ts.URL)}
	if err := sink.delivered(context.Background(), 12, 4, []int64{1, 4}); err != nil {
		t.Fatal(err)
	}
	if err := sink.delivered(context.Background(), 12, 4, nil); err != nil {
		t.Fatal(err)
	}
	keys := func(m map[string]any) string {
		var out []string
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return strings.Join(out, ",")
	}
	if len(bodies) != 2 || keys(bodies[0]) != "received,seq" || keys(bodies[1]) != "seq" {
		t.Fatalf("ack bodies %v", bodies)
	}
	if got, _ := json.Marshal(bodies[0]["received"]); string(got) != "[1,4]" {
		t.Fatalf("received %s", got)
	}
}

func chatShowText(t *testing.T, raw string) string {
	t.Helper()
	old := formatFlag
	formatFlag = "table"
	t.Cleanup(func() { formatFlag = old })
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	if err := printChatResponse(cmd, "show", json.RawMessage(raw)); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// pad chat show marks the newest own live message "(received)" when it has a
// receipt, and never carries an older message's receipt forward.
func TestChatShowReceivedOnNewestOwn(t *testing.T) {
	const rx = `"received":{"at":"2026-12-09T14:00:00Z","sessions":2}`
	got := chatShowText(t, `{"messages":[
		{"seq":1,"mine":true,"body":"older own",`+rx+`},
		{"seq":2,"author_agent_key":"rook","body":"agent reply"},
		{"seq":3,"mine":true,"body":"newest own",`+rx+`},
		{"seq":4,"mine":true,"deleted":true,"body":""}
	]}`)
	if !strings.Contains(got, "#3 human: newest own (received)\n") || strings.Count(got, "(received)") != 1 {
		t.Fatalf("got %q", got)
	}
	got = chatShowText(t, `{"messages":[
		{"seq":1,"mine":true,"body":"older own",`+rx+`},
		{"seq":2,"mine":true,"body":"newest own, unconfirmed"}
	]}`)
	if strings.Contains(got, "(received)") {
		t.Fatalf("an older receipt was carried forward: %q", got)
	}
	for _, word := range []string{"read", "seen", "delivered", "accepted"} {
		if strings.Contains(strings.ToLower(got), "("+word) {
			t.Fatalf("stronger word %q in %q", word, got)
		}
	}
}
