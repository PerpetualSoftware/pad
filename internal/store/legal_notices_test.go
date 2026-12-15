package store

import (
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func TestLegalNotices_FirstWriteWins(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	user := createTestUser(t, s, "legal-first@example.test", "First", "pw-test-12345")

	seen, err := s.HasSeenLegalNotice(user.ID, "2026-05")
	if err != nil {
		t.Fatalf("HasSeenLegalNotice before write: %v", err)
	}
	if seen {
		t.Fatal("expected unseen before first write")
	}

	if err := s.RecordLegalNoticeSeen(user.ID, "2026-05"); err != nil {
		t.Fatalf("first RecordLegalNoticeSeen: %v", err)
	}

	// Pin the first row to a known earlier timestamp so the second write runs
	// at a strictly later time without sleeping.
	const earlier = "2025-01-01T00:00:00Z"
	if _, err := s.db.Exec(s.q(`UPDATE user_legal_notices SET seen_at = ? WHERE user_id = ? AND version = ?`), earlier, user.ID, "2026-05"); err != nil {
		t.Fatalf("pin seen_at: %v", err)
	}

	if err := s.RecordLegalNoticeSeen(user.ID, "2026-05"); err != nil {
		t.Fatalf("second RecordLegalNoticeSeen: %v", err)
	}

	seen, err = s.HasSeenLegalNotice(user.ID, "2026-05")
	if err != nil {
		t.Fatalf("HasSeenLegalNotice after write: %v", err)
	}
	if !seen {
		t.Fatal("expected seen after write")
	}

	rows, err := s.ListLegalNoticesSeen(user.ID)
	if err != nil {
		t.Fatalf("ListLegalNoticesSeen: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("got %d rows, want 1: %+v", len(rows), rows)
	}
	if rows[0].Version != "2026-05" || rows[0].SeenAt != earlier {
		t.Fatalf("got %+v, want version 2026-05 seen_at %s", rows[0], earlier)
	}
}

func TestLegalNotices_PerVersionOrder(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	user := createTestUser(t, s, "legal-order@example.test", "Order", "pw-test-12345")

	empty, err := s.ListLegalNoticesSeen(user.ID)
	if err != nil {
		t.Fatalf("ListLegalNoticesSeen empty: %v", err)
	}
	if empty == nil || len(empty) != 0 {
		t.Fatalf("expected non-nil empty slice, got %#v", empty)
	}

	for _, v := range []string{"v3", "v2-b", "v2-a", "v1"} {
		if err := s.RecordLegalNoticeSeen(user.ID, v); err != nil {
			t.Fatalf("RecordLegalNoticeSeen %s: %v", v, err)
		}
	}

	// Assign distinct timestamps and a tie to verify ordering by seen_at, then version.
	times := map[string]string{
		"v1":   "2026-01-01T00:00:00Z",
		"v2-b": "2026-02-01T00:00:00Z",
		"v2-a": "2026-02-01T00:00:00Z",
		"v3":   "2026-03-01T00:00:00Z",
	}
	for v, ts := range times {
		if _, err := s.db.Exec(s.q(`UPDATE user_legal_notices SET seen_at = ? WHERE user_id = ? AND version = ?`), ts, user.ID, v); err != nil {
			t.Fatalf("update seen_at %s: %v", v, err)
		}
	}

	got, err := s.ListLegalNoticesSeen(user.ID)
	if err != nil {
		t.Fatalf("ListLegalNoticesSeen: %v", err)
	}
	want := []models.LegalNoticeSeen{
		{Version: "v1", SeenAt: "2026-01-01T00:00:00Z"},
		{Version: "v2-a", SeenAt: "2026-02-01T00:00:00Z"},
		{Version: "v2-b", SeenAt: "2026-02-01T00:00:00Z"},
		{Version: "v3", SeenAt: "2026-03-01T00:00:00Z"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d rows, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("row %d: got %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestLegalNotices_DeletedWithAccount(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	user := createTestUser(t, s, "legal-del@example.test", "Del", "pw-test-12345")
	other := createTestUser(t, s, "legal-keep@example.test", "Keep", "pw-test-12345")

	if err := s.RecordLegalNoticeSeen(user.ID, "2026-05"); err != nil {
		t.Fatalf("record user: %v", err)
	}
	if err := s.RecordLegalNoticeSeen(other.ID, "2026-05"); err != nil {
		t.Fatalf("record other: %v", err)
	}

	if err := s.DeleteAccountAtomic(user.ID); err != nil {
		t.Fatalf("DeleteAccountAtomic: %v", err)
	}

	var count int
	if err := s.db.QueryRow(s.q(`SELECT COUNT(*) FROM user_legal_notices WHERE user_id = ?`), user.ID).Scan(&count); err != nil {
		t.Fatalf("count deleted user rows: %v", err)
	}
	if count != 0 {
		t.Fatalf("got %d rows after account deletion, want 0", count)
	}

	otherRows, err := s.ListLegalNoticesSeen(other.ID)
	if err != nil {
		t.Fatalf("list other user: %v", err)
	}
	if len(otherRows) != 1 || otherRows[0].Version != "2026-05" {
		t.Fatalf("other user rows = %+v, want 1 row for 2026-05", otherRows)
	}
}
