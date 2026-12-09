package store

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// TASK-4317 (DOC-5087 section 5): chat delivery receipts.

func receiptWorker(i int) string { return fmt.Sprintf("wk_%032x", i) }

func receiptRows(t *testing.T, s *Store, convID string) map[int64]int {
	t.Helper()
	rows, err := s.db.Query(s.q(`SELECT seq, COUNT(*) FROM conversation_message_receipts WHERE conversation_id = ? GROUP BY seq`), convID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[int64]int{}
	for rows.Next() {
		var seq int64
		var n int
		if err := rows.Scan(&seq, &n); err != nil {
			t.Fatal(err)
		}
		out[seq] = n
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func receiptPage(t *testing.T, s *Store, actor models.ConversationActor, convID string) map[int64]models.ConversationMessage {
	t.Helper()
	page, err := s.ListConversationMessages(actor, convID, nil, nil, 200)
	if err != nil {
		t.Fatal(err)
	}
	out := map[int64]models.ConversationMessage{}
	for _, m := range page.Messages {
		out[m.Seq] = m
	}
	return out
}

func ackReceipts(t *testing.T, s *Store, actor models.ConversationActor, convID string, seq int64, session string, received ...int64) (int64, int) {
	t.Helper()
	floor, n, err := s.MarkConversationDeliveredReceipts(actor, convID, models.ConversationDelivery{Seq: seq, Received: received, Session: session})
	if err != nil {
		t.Fatalf("ack %d %v: %v", seq, received, err)
	}
	return floor, n
}

type receiptFixture struct {
	conv         *models.Conversation
	human, agent models.ConversationActor
}

func newReceiptFixture(t *testing.T, s *Store, name string) receiptFixture {
	u := chatUser(t, s, name)
	f := receiptFixture{conv: chatDM(t, s, u, "rook"), human: models.ConversationActor{UserID: u.ID}, agent: models.ConversationActor{UserID: u.ID, AgentKey: "rook"}}
	return f
}

// h1, a2 (the agent), h3: an ack naming 1, 2 and 3 records 1 and 3 only.
func TestReceiptsRecordedOnlyForListedPrintedSeqs(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	f := newReceiptFixture(t, s, "alice")
	chatSend(t, s, f.conv.ID, f.human, "h1", "", nil)
	chatSend(t, s, f.conv.ID, f.agent, "a2", "", nil)
	chatSend(t, s, f.conv.ID, f.human, "h3", "", nil)
	chatSend(t, s, f.conv.ID, f.human, "h4 not printed", "", nil)

	floor, n := ackReceipts(t, s, f.agent, f.conv.ID, 3, receiptWorker(1), 1, 2, 3)
	if floor != 3 || n != 2 {
		t.Fatalf("floor=%d recorded=%d, want 3 and 2", floor, n)
	}
	if got := receiptRows(t, s, f.conv.ID); len(got) != 2 || got[1] != 1 || got[3] != 1 {
		t.Fatalf("rows %v, want seqs 1 and 3", got)
	}
	// An ack that lists nothing records nothing, even though the floor covers 4.
	if floor, n := ackReceipts(t, s, f.agent, f.conv.ID, 4, receiptWorker(1)); floor != 4 || n != 0 {
		t.Fatalf("listless ack floor=%d recorded=%d", floor, n)
	}
	page := receiptPage(t, s, f.human, f.conv.ID)
	for _, seq := range []int64{1, 3} {
		if r := page[seq].Received; r == nil || r.Sessions != 1 || r.At.IsZero() {
			t.Fatalf("seq %d received = %+v", seq, r)
		}
	}
	// The newest own message has no receipt: nothing is carried forward.
	if page[4].Received != nil {
		t.Fatalf("seq 4 has no receipt row but shows %+v", page[4].Received)
	}
	if page[2].Received != nil {
		t.Fatalf("the agent message is not the human's own: %+v", page[2].Received)
	}
	// The agent reads the same rows and sees no receipts: they are the author's.
	for seq, m := range receiptPage(t, s, f.agent, f.conv.ID) {
		if m.Received != nil {
			t.Fatalf("agent view of seq %d carries received %+v", seq, m.Received)
		}
	}
}

func TestReceiptsCappedByFloorAndSkipDeleted(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	f := newReceiptFixture(t, s, "alice")
	for i := 1; i <= 3; i++ {
		chatSend(t, s, f.conv.ID, f.human, fmt.Sprintf("h%d", i), "", nil)
	}
	if _, _, err := s.DeleteConversationMessage(f.human, f.conv.ID, 2); err != nil {
		t.Fatal(err)
	}
	// seq 9 is above last_seq, so the returned floor is 3 and 9 is not recorded.
	floor, n := ackReceipts(t, s, f.agent, f.conv.ID, 9, "", 1, 2, 9)
	if floor != 3 || n != 1 {
		t.Fatalf("floor=%d recorded=%d, want 3 and 1", floor, n)
	}
	if got := receiptRows(t, s, f.conv.ID); len(got) != 1 || got[1] != 1 {
		t.Fatalf("rows %v, want seq 1 only", got)
	}

	// A receipt row that exists is not shown once its message is deleted.
	ackReceipts(t, s, f.agent, f.conv.ID, 3, "", 3)
	if _, _, err := s.DeleteConversationMessage(f.human, f.conv.ID, 3); err != nil {
		t.Fatal(err)
	}
	page := receiptPage(t, s, f.human, f.conv.ID)
	if page[3].Received != nil || page[2].Received != nil {
		t.Fatalf("tombstones show receipts: 2=%+v 3=%+v", page[2].Received, page[3].Received)
	}
	if page[1].Received == nil {
		t.Fatal("seq 1 lost its receipt")
	}
}

func TestReceiptFirstTimeWins(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	f := newReceiptFixture(t, s, "alice")
	chatSend(t, s, f.conv.ID, f.human, "h1", "", nil)
	if _, n := ackReceipts(t, s, f.agent, f.conv.ID, 1, receiptWorker(1), 1); n != 1 {
		t.Fatalf("first ack recorded %d", n)
	}
	first := receiptPage(t, s, f.human, f.conv.ID)[1].Received
	if first == nil {
		t.Fatal("no receipt")
	}
	time.Sleep(5 * time.Millisecond)
	if _, n := ackReceipts(t, s, f.agent, f.conv.ID, 1, receiptWorker(1), 1); n != 0 {
		t.Fatalf("replayed ack recorded %d", n)
	}
	ackReceipts(t, s, f.agent, f.conv.ID, 1, receiptWorker(2), 1)
	got := receiptPage(t, s, f.human, f.conv.ID)[1].Received
	if got == nil || !got.At.Equal(first.At) || got.Sessions != 2 {
		t.Fatalf("after replay and a second session: %+v, first %+v", got, first)
	}
}

func TestReceiptDistinctSessions(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	f := newReceiptFixture(t, s, "alice")
	chatSend(t, s, f.conv.ID, f.human, "h1", "", nil)
	chatSend(t, s, f.conv.ID, f.human, "h2", "", nil)
	for _, session := range []string{receiptWorker(1), receiptWorker(2), "", ""} {
		ackReceipts(t, s, f.agent, f.conv.ID, 1, session, 1)
	}
	if r := receiptPage(t, s, f.human, f.conv.ID)[1].Received; r == nil || r.Sessions != 3 {
		t.Fatalf("two workers plus workerless = %+v, want 3", r)
	}
	// At most 16 rows per message, however many sessions claim it.
	for i := 1; i <= 20; i++ {
		ackReceipts(t, s, f.agent, f.conv.ID, 2, receiptWorker(100+i), 2)
	}
	if got := receiptRows(t, s, f.conv.ID)[2]; got != models.MaxConversationReceiptRows {
		t.Fatalf("seq 2 holds %d rows, want %d", got, models.MaxConversationReceiptRows)
	}
}

func TestHumanAckRecordsNoReceipt(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	f := newReceiptFixture(t, s, "alice")
	chatSend(t, s, f.conv.ID, f.agent, "a1", "", nil)
	chatSend(t, s, f.conv.ID, f.human, "h2", "", nil)
	if floor, n := ackReceipts(t, s, f.human, f.conv.ID, 1, "", 1); floor != 1 || n != 0 {
		t.Fatalf("human ack floor=%d recorded=%d", floor, n)
	}
	// An agent never records a receipt for its own message.
	if _, n := ackReceipts(t, s, f.agent, f.conv.ID, 1, "", 1); n != 0 {
		t.Fatalf("agent own-message receipt recorded %d", n)
	}
	if got := receiptRows(t, s, f.conv.ID); len(got) != 0 {
		t.Fatalf("rows %v", got)
	}
}

func TestReceiptValidationAfterMembership(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	f := newReceiptFixture(t, s, "alice")
	other := chatUser(t, s, "bob")
	chatSend(t, s, f.conv.ID, f.human, "h1", "", nil)
	chatSend(t, s, f.conv.ID, f.human, "h2", "", nil)
	tooMany := make([]int64, models.MaxConversationReceipts+1)
	for i := range tooMany {
		tooMany[i] = 1
	}
	for _, tc := range []struct {
		name     string
		seq      int64
		received []int64
		session  string
	}{
		{"zero", 2, []int64{0}, ""},
		{"above seq", 1, []int64{2}, ""},
		{"duplicate", 2, []int64{1, 1}, ""},
		{"too many", 2, tooMany, ""},
		{"bad session", 2, []int64{1}, "not-a-worker"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := models.ConversationDelivery{Seq: tc.seq, Received: tc.received, Session: tc.session}
			// A non-member gets not-found before any validation.
			if _, _, err := s.MarkConversationDeliveredReceipts(models.ConversationActor{UserID: other.ID, AgentKey: "rook"}, f.conv.ID, d); !errors.Is(err, ErrConversationNotFound) {
				t.Fatalf("non-member: %v", err)
			}
			if _, _, err := s.MarkConversationDeliveredReceipts(f.agent, f.conv.ID, d); !errors.Is(err, ErrInvalidConversationInput) {
				t.Fatalf("member: %v", err)
			}
		})
	}
	// A refused ack advanced nothing.
	if got := receiptRows(t, s, f.conv.ID); len(got) != 0 {
		t.Fatalf("rows %v", got)
	}
	var delivered int64
	if err := s.db.QueryRow(s.q(`SELECT delivered_seq FROM conversation_members WHERE conversation_id = ? AND agent_key = 'rook'`), f.conv.ID).Scan(&delivered); err != nil || delivered != 0 {
		t.Fatalf("delivered_seq = %d after refused acks: %v", delivered, err)
	}
}

func TestReceiptsCascadeWithConversation(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	f := newReceiptFixture(t, s, "alice")
	chatSend(t, s, f.conv.ID, f.human, "h1", "", nil)
	ackReceipts(t, s, f.agent, f.conv.ID, 1, "", 1)
	if err := s.DeleteAccountAtomic(f.human.UserID); err != nil {
		t.Fatal(err)
	}
	if got := receiptRows(t, s, f.conv.ID); len(got) != 0 {
		t.Fatalf("rows survive the account delete: %v", got)
	}
}
