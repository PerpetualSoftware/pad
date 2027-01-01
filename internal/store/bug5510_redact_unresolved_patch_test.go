package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// BUG-5510: redaction covers the idempotency record of a patch that was sent
// to an open editor and never settled, which has no item_patches row.

const bug5510Text = "zqx5510k7"

func bug5510Redact(t *testing.T, s *Store, workspaceID, itemID string) *RedactMatcher {
	t.Helper()
	m, err := CompileRedactMatcher(bug5510Text, false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.RedactItem(context.Background(), RedactParams{WorkspaceID: workspaceID, ItemID: itemID, Matcher: m, Actor: models.Activity{Actor: "user", Source: "cli"}}); err != nil {
		t.Fatalf("redact: %v", err)
	}
	return m
}

func bug5510Claim(t *testing.T, s *Store, workspaceID, key string) *IdemClaim {
	t.Helper()
	c, err := s.ClaimIdempotencyKey(workspaceID, "u", key, "patch", "h", time.Minute)
	if err != nil {
		t.Fatalf("claim %s: %v", key, err)
	}
	return c
}

func TestBUG5510_RedactReachesAnUnresolvedPatch(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Idem5510")
	col := createTestCollection(t, s, ws.ID, "Tasks")
	body := "before " + bug5510Text + " after"
	item := createTestItem(t, s, ws.ID, col.ID, "Subject", body)
	other := createTestItem(t, s, ws.ID, col.ID, "Other", body)
	for key, id := range map[string]string{"subject": item.ID, "other": other.ID} {
		c := bug5510Claim(t, s, ws.ID, key)
		if _, err := s.MarkIdempotencyKeyUnknown(ws.ID, "u", key, c.Token, "patch-"+key, "conn-"+key, id); err != nil {
			t.Fatal(err)
		}
		if err := s.ReleaseIdempotencyKey(ws.ID, "u", key, c.Token); err != nil {
			t.Fatal(err)
		}
	}

	m := bug5510Redact(t, s, ws.ID, item.ID)

	var held int
	if err := s.db.QueryRow(s.q(`SELECT COUNT(*) FROM idempotency_keys WHERE key <> 'other' AND (base_body LIKE ? OR response LIKE ?)`),
		"%"+bug5510Text+"%", "%"+bug5510Text+"%").Scan(&held); err != nil {
		t.Fatal(err)
	}
	if held != 0 {
		t.Errorf("%d idempotency_keys rows of the redacted item still hold the text, want 0", held)
	}
	r := bug5510Claim(t, s, ws.ID, "subject")
	if r.Outcome != IdemUnknown || r.PatchID != "patch-subject" || r.ConnID != "conn-subject" {
		t.Errorf("retry after the redaction: %+v, want the same unknown patch and connection", r)
	}
	if want := strings.ReplaceAll(body, bug5510Text, m.Marker()); r.BaseBody != want {
		t.Errorf("base body = %q, want %q", r.BaseBody, want)
	}
	o := bug5510Claim(t, s, ws.ID, "other")
	if o.Outcome != IdemUnknown || o.PatchID != "patch-other" || o.ConnID != "conn-other" || o.BaseSeq != other.Seq || o.BaseBody != body {
		t.Errorf("another item's record changed: %+v", o)
	}
}

func TestBUG5510_MarkAfterRedactionStoresTheRedactedBody(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	ws := createTestWorkspace(t, s, "Idem5510b")
	col := createTestCollection(t, s, ws.ID, "Tasks")
	item := createTestItem(t, s, ws.ID, col.ID, "Subject", "before "+bug5510Text+" after")
	c := bug5510Claim(t, s, ws.ID, "k")

	m := bug5510Redact(t, s, ws.ID, item.ID)

	if _, err := s.MarkIdempotencyKeyUnknown(ws.ID, "u", "k", c.Token, "p", "conn", item.ID); err != nil {
		t.Fatal(err)
	}
	var base string
	if err := s.db.QueryRow(s.q(`SELECT base_body FROM idempotency_keys WHERE workspace_id = ? AND key = 'k'`), ws.ID).Scan(&base); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(base, bug5510Text) || !strings.Contains(base, m.Marker()) {
		t.Errorf("base body = %q, want the marker %q in place of the text", base, m.Marker())
	}
}
