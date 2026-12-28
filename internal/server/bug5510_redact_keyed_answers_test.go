package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/store"
)

// BUG-5510: redaction covers what an idempotency key stores for each keyed
// write whose answer carries item text.

func bug5510RedactItem(t *testing.T, srv *Server, workspaceID, itemID, text string) {
	t.Helper()
	m, err := store.CompileRedactMatcher(text, false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := srv.store.RedactItem(context.Background(), store.RedactParams{WorkspaceID: workspaceID, ItemID: itemID, Matcher: m, OverwritePending: true}); err != nil {
		t.Fatalf("redact: %v", err)
	}
}

func bug5510Answer(t *testing.T, srv *Server, key string) string {
	t.Helper()
	var response string
	if err := srv.store.DB().QueryRow(`SELECT response FROM idempotency_keys WHERE key = ?`, key).Scan(&response); err != nil {
		t.Fatal(err)
	}
	return response
}

func TestBUG5510_RedactReachesKeyedAnswers(t *testing.T) {
	t.Parallel()
	t.Run("patch", func(t *testing.T) {
		t.Parallel()
		f := newPatchFixture(t, testServer(t), "the zqx5510k7 ran\n")
		body := map[string]any{"edits": edits("ran", "RAN")}
		if code, out, _ := f.patchKey(t, "k", body); code != http.StatusOK {
			t.Fatalf("patch: %d %v", code, out)
		}
		if !strings.Contains(bug5510Answer(t, f.srv, "k"), "zqx5510k7") {
			t.Fatal("precondition: the stored diff holds the text")
		}
		bug5510RedactItem(t, f.srv, f.item.WorkspaceID, f.item.ID, "zqx5510k7")
		if got := bug5510Answer(t, f.srv, "k"); strings.Contains(got, "zqx5510k7") {
			t.Errorf("stored answer = %s", got)
		}
		if code, out, hdr := f.patchKey(t, "k", body); code != http.StatusOK || hdr.Get("Idempotent-Replayed") != "true" {
			t.Errorf("replay after the redaction: %d %v", code, out)
		}
	})
	t.Run("push", func(t *testing.T) {
		t.Parallel()
		srv := testServer(t)
		slug, item, tok, _ := setupWatchTestUser(t, srv)
		srv.SetWatchEventsBus(&capturingBus{})
		if r := pushOnce(t, srv, slug, item.Slug, tok.Token, "k"); r.StatusCode != http.StatusOK {
			t.Fatalf("push: %d", r.StatusCode)
		}
		if !strings.Contains(bug5510Answer(t, srv, "k"), "triage this") {
			t.Fatal("precondition: the stored answer holds the message")
		}
		bug5510RedactItem(t, srv, item.WorkspaceID, item.ID, "triage this")
		if got := bug5510Answer(t, srv, "k"); strings.Contains(got, "triage this") {
			t.Errorf("stored answer = %s", got)
		}
	})
	t.Run("copy", func(t *testing.T) {
		t.Parallel()
		f := newCopyPreflightFixture(t)
		body := f.resolvableBody()
		body["op_key"] = "k"
		if rr := f.callCopy(f.owner, reqOpts{}, body); rr.Code != http.StatusCreated {
			t.Fatalf("copy: %d %s", rr.Code, rr.Body.String())
		}
		read := func() ItemCopyResult {
			var r ItemCopyResult
			if err := json.Unmarshal([]byte(bug5510Answer(t, f.srv, "k")), &r); err != nil || r.Item == nil {
				t.Fatalf("stored answer: %v", err)
			}
			return r
		}
		first := read()
		if first.Source.Title != "The Source" || first.Item.Title != "The Source" {
			t.Fatalf("precondition: titles %q and %q", first.Source.Title, first.Item.Title)
		}
		// The copy is an item of its own: each redaction reaches its own part.
		bug5510RedactItem(t, f.srv, f.wsA.ID, f.source.ID, "The Source")
		if r := read(); strings.Contains(r.Source.Title, "The Source") || r.Item.Title != "The Source" {
			t.Errorf("after redacting the source: titles %q and %q", r.Source.Title, r.Item.Title)
		}
		bug5510RedactItem(t, f.srv, f.wsB.ID, first.Item.ID, "The Source")
		if r := read(); strings.Contains(r.Item.Title, "The Source") {
			t.Errorf("after redacting the copy: title %q", r.Item.Title)
		}
	})
}
