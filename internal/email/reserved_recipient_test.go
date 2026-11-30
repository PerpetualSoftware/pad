package email

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// TestSender_DropsReservedRecipients: a recipient in a reserved domain (bot
// principals, unclaimed accounts) is dropped before any request is made, in
// any case or with stray whitespace, and the send reports success.
func TestSender_DropsReservedRecipients(t *testing.T) {
	var hits atomic.Int64
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(mailerooResponse{Success: true, Message: "sent"})
	}))
	defer ts.Close()
	s := newTestSender(ts)
	for _, to := range []string{
		"agent+x@unclaimed.pad.invalid",
		" Agent+X@UNCLAIMED.PAD.INVALID ",
		"app+x@apps.pad.invalid",
		"app+x@Apps.Pad.Invalid",
	} {
		if err := s.Send(context.Background(), to, "N", "S", "<p>b</p>", "b"); err != nil {
			t.Errorf("Send(%q): %v", to, err)
		}
		if err := s.SendPasswordReset(context.Background(), to, "N", "https://example.com/r/x"); err != nil {
			t.Errorf("SendPasswordReset(%q): %v", to, err)
		}
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("%d requests reached the provider for reserved recipients", n)
	}
	if err := s.Send(context.Background(), "person@example.com", "N", "S", "<p>b</p>", "b"); err != nil {
		t.Fatal(err)
	}
	if n := hits.Load(); n != 1 {
		t.Fatalf("an ordinary recipient: %d requests, want 1", n)
	}
}
