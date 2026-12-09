package email

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TASK-3868: the notice sent when an exposure report revokes an API key. It
// names the key by name and prefix, escapes the name in HTML, and carries
// nothing a caller did not pass: never the secret, never the reporter.
func TestSendAPIKeyRevoked(t *testing.T) {
	var received mailerooPayload
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&received)
		_ = json.NewEncoder(w).Encode(mailerooResponse{Success: true, Message: "sent"})
	}))
	defer ts.Close()
	s := newTestSender(ts)

	at := time.Date(2026, 12, 9, 14, 5, 0, 0, time.FixedZone("X", 3*3600))
	keyName := `<b>deploy</b> & "ci"`
	if err := s.SendAPIKeyRevoked(context.Background(), "owner@example.com", "Owner", keyName, "pad_1a2b", at); err != nil {
		t.Fatalf("SendAPIKeyRevoked: %v", err)
	}
	if received.Subject != "A Pad API key was revoked" {
		t.Errorf("subject = %q", received.Subject)
	}
	if len(received.To) != 1 || received.To[0].Address != "owner@example.com" {
		t.Errorf("to = %+v", received.To)
	}
	for name, body := range map[string]string{"html": received.HTML, "plain": received.Plain} {
		if !strings.Contains(body, "pad_1a2b…") {
			t.Errorf("%s body does not name the prefix followed by an ellipsis:\n%s", name, body)
		}
		if !strings.Contains(body, "11:05 UTC") {
			t.Errorf("%s body does not give the UTC time:\n%s", name, body)
		}
		if !strings.Contains(body, "exposed") {
			t.Errorf("%s body does not say the key was reported as exposed:\n%s", name, body)
		}
		if !strings.Contains(strings.ToLower(body), "replace") {
			t.Errorf("%s body does not advise replacing the key:\n%s", name, body)
		}
	}
	if strings.Contains(received.HTML, "<b>deploy</b>") {
		t.Errorf("the key name reached the HTML body unescaped:\n%s", received.HTML)
	}
	if !strings.Contains(received.HTML, "&lt;b&gt;deploy&lt;/b&gt; &amp; &#34;ci&#34;") {
		t.Errorf("the escaped key name is missing from the HTML body:\n%s", received.HTML)
	}
	if !strings.Contains(received.Plain, keyName) {
		t.Errorf("the key name is missing from the plain body:\n%s", received.Plain)
	}
}
