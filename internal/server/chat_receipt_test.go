package server

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/watchevents"
)

// TASK-4317 (DOC-5087 section 5): chat delivery receipts over HTTP.

func receiptTestWorker(i int) string { return fmt.Sprintf("wk_%032x", i) }

func (f *chatFixture) ack(path, agent, worker string, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	r := httptest.NewRequest("POST", path+"/delivered", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+f.ownerTok)
	r.Header.Set("X-Pad-Agent", agent)
	if worker != "" {
		r.Header.Set("X-Pad-Worker", worker)
	}
	rr := httptest.NewRecorder()
	f.srv.ServeHTTP(rr, r)
	return rr
}

func (f *chatFixture) messagesBySeq(path, agent string) map[int]map[string]any {
	f.t.Helper()
	rr := f.request("GET", path+"/messages", agent, nil)
	f.must(rr, 200, "list")
	var out struct {
		Messages []map[string]any `json:"messages"`
	}
	parseJSON(f.t, rr, &out)
	bySeq := map[int]map[string]any{}
	for _, m := range out.Messages {
		bySeq[int(m["seq"].(float64))] = m
	}
	return bySeq
}

func TestDeliveredReceivedValidation(t *testing.T) {
	f := newChatFixture(t)
	p := f.ensure("rook")
	f.must(f.request("POST", p+"/messages", "", map[string]any{"body": "h1"}), 201, "send")
	f.must(f.request("POST", p+"/messages", "", map[string]any{"body": "h2"}), 201, "send")
	tooMany := make([]string, 201)
	for i := range tooMany {
		tooMany[i] = "1"
	}
	other := mkUser(t, f.srv, "outsider-receipt@example.com")
	tok := f.token(other)
	for _, body := range []string{
		`{"seq":2,"received":[0]}`,
		`{"seq":1,"received":[2]}`,
		`{"seq":2,"received":[1,1]}`,
		`{"seq":2,"received":[` + strings.Join(tooMany, ",") + `]}`,
		`{"seq":2,"received":"x"}`,
	} {
		// A non-member gets the byte-identical 404 before any 400.
		rr := rawReq(f.srv, "POST", p+"/delivered", tok, "", body)
		f.must(rr, 404, "non-member "+body)
		missing := rawReq(f.srv, "POST", strings.Replace(p, "/1", "/999", 1)+"/delivered", tok, "", body)
		if rr.Body.String() != missing.Body.String() {
			t.Fatalf("existence oracle for %s: %s / %s", body, rr.Body.String(), missing.Body.String())
		}
		f.must(f.request("POST", p+"/delivered", "owl", json.RawMessage(body)), 404, "other agent "+body)
		rr = f.ack(p, "rook", receiptTestWorker(1), body)
		f.must(rr, 400, "member "+body)
		if !strings.Contains(rr.Body.String(), "validation_error") {
			t.Fatal(rr.Body.String())
		}
	}
	// A refused ack moved nothing.
	rr := f.request("GET", p, "rook", nil)
	f.must(rr, 200, "get")
	if chatObject(t, rr)["delivered_seq"] != float64(0) {
		t.Fatal(rr.Body.String())
	}
	// The response shape is unchanged.
	rr = f.ack(p, "rook", receiptTestWorker(1), `{"seq":2,"received":[1,2]}`)
	f.must(rr, 200, "ack")
	if got := strings.TrimSpace(rr.Body.String()); got != `{"delivered_seq":2}` {
		t.Fatalf("ack response %s", got)
	}
}

func TestMessagesListReceivedOnlyMine(t *testing.T) {
	f := newChatFixture(t)
	p := f.ensure("rook")
	f.must(f.request("POST", p+"/messages", "", map[string]any{"body": "h1"}), 201, "send")
	f.must(f.request("POST", p+"/messages", "rook", map[string]any{"body": "a2"}), 201, "send")
	f.must(f.request("POST", p+"/messages", "", map[string]any{"body": "h3"}), 201, "send")
	f.must(f.request("POST", p+"/messages", "", map[string]any{"body": "h4"}), 201, "send")

	f.must(f.ack(p, "rook", receiptTestWorker(1), `{"seq":3,"received":[1,2,3]}`), 200, "ack 1")
	// A second session; a malformed worker header counts as the workerless session.
	f.must(f.ack(p, "rook", receiptTestWorker(2), `{"seq":3,"received":[1]}`), 200, "ack 2")
	f.must(f.ack(p, "rook", "wk_NOT-A-WORKER", `{"seq":3,"received":[1]}`), 200, "ack 3")
	f.must(f.ack(p, "rook", "", `{"seq":3,"received":[1]}`), 200, "ack 4")
	// A human's own ack never records a receipt.
	f.must(f.ack(p, "", "", `{"seq":4,"received":[2]}`), 200, "human ack")

	mine := f.messagesBySeq(p, "")
	r1, ok := mine[1]["received"].(map[string]any)
	if !ok || r1["sessions"] != float64(3) || r1["at"] == "" {
		t.Fatalf("seq 1 received = %v", mine[1]["received"])
	}
	if r3, ok := mine[3]["received"].(map[string]any); !ok || r3["sessions"] != float64(1) {
		t.Fatalf("seq 3 received = %v", mine[3]["received"])
	}
	for _, seq := range []int{2, 4} {
		if _, has := mine[seq]["received"]; has {
			t.Fatalf("seq %d carries received: %v", seq, mine[seq])
		}
	}
	for seq, m := range f.messagesBySeq(p, "rook") {
		if _, has := m["received"]; has {
			t.Fatalf("agent view of seq %d carries received: %v", seq, m)
		}
	}
	// A tombstone never shows a receipt, even with a row.
	f.must(f.request("DELETE", p+"/messages/3", "", nil), 200, "delete")
	if _, has := f.messagesBySeq(p, "")[3]["received"]; has {
		t.Fatal("tombstone shows received")
	}
}

func TestReceiptPublishesHumanHintOnce(t *testing.T) {
	f := newChatFixture(t)
	p := f.ensure("rook")
	f.must(f.request("POST", p+"/messages", "", map[string]any{"body": "SECRET-BODY-receipt"}), 201, "send")

	mark := f.mark()
	f.must(f.ack(p, "rook", receiptTestWorker(1), `{"seq":1,"received":[1]}`), 200, "ack")
	ns := f.srv.watchEvents.EventsSince(mark)
	if len(ns) != 1 {
		t.Fatalf("notices = %+v, want one", ns)
	}
	n := ns[0]
	if n.Kind != watchevents.KindChat || !n.ChatReceipt || n.TargetUserID != f.owner.ID || n.TargetAgentKey != "" || n.ConversationID == "" || n.ConversationNumber != 1 {
		t.Fatalf("hint %+v", n)
	}
	if n.AuthorUserID != "" || n.AuthorAgentKey != "" || n.MessageID != "" || n.MessageSeq != 0 || n.Excerpt != "" || n.ReplyToSeq != nil {
		t.Fatalf("hint carries author or message fields: %+v", n)
	}
	wire, err := json.Marshal(watchEventPayloadFor(nil, n))
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]any
	if err := json.Unmarshal(wire, &keys); err != nil {
		t.Fatal(err)
	}
	var got []string
	for k := range keys {
		got = append(got, k)
	}
	sort.Strings(got)
	if strings.Join(got, ",") != "conversation,conversation_id,id,kind,receipt,ts" || keys["receipt"] != true {
		t.Fatalf("hint wire %s", wire)
	}
	if strings.Contains(string(wire), "SECRET") || strings.Contains(string(wire), "author") {
		t.Fatalf("hint wire leaks: %s", wire)
	}
	// The human-target notice reaches the owner's chat_inbox stream only.
	if !watchStreamDelivers(nil, watchAccessVisibility{}, f.owner.ID, "", watchStreamPrefs{chatInbox: true}, n) ||
		watchStreamDelivers(nil, watchAccessVisibility{}, f.owner.ID, "", watchStreamPrefs{chat: true, armed: true, agentKey: "rook"}, n) {
		t.Fatal("receipt hint routed wrongly")
	}

	// Replays, a human ack and an ack listing nothing publish nothing.
	mark = f.mark()
	f.must(f.ack(p, "rook", receiptTestWorker(1), `{"seq":1,"received":[1]}`), 200, "replay")
	f.must(f.ack(p, "rook", receiptTestWorker(1), `{"seq":1}`), 200, "listless")
	f.must(f.ack(p, "", "", `{"seq":1,"received":[1]}`), 200, "human")
	if ns := f.srv.watchEvents.EventsSince(mark); len(ns) != 0 {
		t.Fatalf("published %+v", ns)
	}
}
