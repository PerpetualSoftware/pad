package store

import (
	"strings"
	"testing"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// TASK-3868: RevokeAPITokenByPlaintext deletes the token a live pad_ key
// names and answers what it deleted; every key that does not authenticate
// today (unknown, expired, rotated away, app-owned, already revoked) is a
// no-op answering nil. Runs on SQLite, and on PostgreSQL under make test-pg.

func task3868Token(t *testing.T, s *Store, userID, name string) *models.APITokenWithSecret {
	t.Helper()
	tok, err := s.CreateAPIToken(userID, models.APITokenCreate{Name: name}, 0, 0)
	if err != nil {
		t.Fatalf("CreateAPIToken: %v", err)
	}
	return tok
}

func task3868RowExists(t *testing.T, s *Store, id string) bool {
	t.Helper()
	var n int
	if err := s.db.QueryRow(s.q(`SELECT COUNT(*) FROM api_tokens WHERE id = ?`), id).Scan(&n); err != nil {
		t.Fatalf("count token rows: %v", err)
	}
	return n == 1
}

func TestTask3868_RevokeLive(t *testing.T) {
	s := testStore(t)
	u := createTestUser(t, s, "revoke-live@example.com", "Live", "password123")
	tok := task3868Token(t, s, u.ID, "deploy")
	got, err := s.RevokeAPITokenByPlaintext(tok.Token)
	if err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if got == nil || got.ID != tok.ID || got.UserID != u.ID || got.Name != "deploy" || got.Prefix != tok.Prefix {
		t.Fatalf("revoke answered %+v, want the deleted token %s", got, tok.ID)
	}
	if task3868RowExists(t, s, tok.ID) {
		t.Fatal("the token row survived its revocation")
	}
	if v, err := s.ValidateToken(tok.Token); err != nil || v != nil {
		t.Fatalf("the revoked key still validates: %+v %v", v, err)
	}
}

func TestTask3868_RevokeTwice(t *testing.T) {
	s := testStore(t)
	u := createTestUser(t, s, "revoke-twice@example.com", "Twice", "password123")
	tok := task3868Token(t, s, u.ID, "twice")
	if got, err := s.RevokeAPITokenByPlaintext(tok.Token); err != nil || got == nil {
		t.Fatalf("first revoke: %+v %v", got, err)
	}
	if got, err := s.RevokeAPITokenByPlaintext(tok.Token); err != nil || got != nil {
		t.Fatalf("second revoke answered %+v %v, want nil, nil", got, err)
	}
}

func TestTask3868_UnknownKey(t *testing.T) {
	s := testStore(t)
	u := createTestUser(t, s, "revoke-unknown@example.com", "Unknown", "password123")
	tok := task3868Token(t, s, u.ID, "bystander")
	got, err := s.RevokeAPITokenByPlaintext("pad_" + strings.Repeat("0", 64))
	if err != nil || got != nil {
		t.Fatalf("unknown key answered %+v %v, want nil, nil", got, err)
	}
	if !task3868RowExists(t, s, tok.ID) {
		t.Fatal("an unknown key deleted a bystander token")
	}
}

func TestTask3868_ExpiredKept(t *testing.T) {
	s := testStore(t)
	u := createTestUser(t, s, "revoke-expired@example.com", "Expired", "password123")
	tok := task3868Token(t, s, u.ID, "expired")
	if _, err := s.db.Exec(s.q("UPDATE api_tokens SET expires_at = '2020-01-01T00:00:00Z' WHERE id = ?"), tok.ID); err != nil {
		t.Fatal(err)
	}
	got, err := s.RevokeAPITokenByPlaintext(tok.Token)
	if err != nil || got != nil {
		t.Fatalf("expired key answered %+v %v, want nil, nil", got, err)
	}
	if !task3868RowExists(t, s, tok.ID) {
		t.Fatal("an expired key's row was deleted; it does not authenticate, so it must be a no-op")
	}
}

func TestTask3868_RotatedOldSecret(t *testing.T) {
	s := testStore(t)
	u := createTestUser(t, s, "revoke-rotated@example.com", "Rotated", "password123")
	tok := task3868Token(t, s, u.ID, "rotated")
	rotated, err := s.RotateAPIToken(tok.ID, u.ID, 0, 0)
	if err != nil {
		t.Fatalf("rotate: %v", err)
	}
	if got, err := s.RevokeAPITokenByPlaintext(tok.Token); err != nil || got != nil {
		t.Fatalf("the rotated-away secret answered %+v %v, want nil, nil", got, err)
	}
	if v, err := s.ValidateToken(rotated.Token); err != nil || v == nil {
		t.Fatalf("the old secret revoked the rotated token: %+v %v", v, err)
	}
}

func TestTask3868_OnlyExactKey(t *testing.T) {
	s := testStore(t)
	u := createTestUser(t, s, "revoke-exact@example.com", "Exact", "password123")
	tok := task3868Token(t, s, u.ID, "exact")
	other := task3868Token(t, s, u.ID, "other")
	upper := "pad_" + strings.ToUpper(tok.Token[4:])
	if upper == tok.Token {
		t.Fatal("fixture: the key has no letters to fold")
	}
	if got, err := s.RevokeAPITokenByPlaintext(upper); err != nil || got != nil {
		t.Fatalf("an uppercase variant answered %+v %v, want nil, nil", got, err)
	}
	if v, err := s.ValidateToken(tok.Token); err != nil || v == nil {
		t.Fatalf("an uppercase variant revoked the key: %+v %v", v, err)
	}
	if got, err := s.RevokeAPITokenByPlaintext(tok.Token); err != nil || got == nil || got.ID != tok.ID {
		t.Fatalf("exact revoke: %+v %v", got, err)
	}
	if !task3868RowExists(t, s, other.ID) {
		t.Fatal("revoking one key deleted another token of the same owner")
	}
}

func TestTask3868_AppOwnedKept(t *testing.T) {
	s := testStore(t)
	u := createTestUser(t, s, "revoke-app@example.com", "App", "password123")
	tok := task3868Token(t, s, u.ID, "bot")
	if _, err := s.db.Exec(s.q(`UPDATE users SET kind = ? WHERE id = ?`), models.UserKindApp, u.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := s.RevokeAPITokenByPlaintext(tok.Token); err != nil || got != nil {
		t.Fatalf("an app-owned key answered %+v %v, want nil, nil", got, err)
	}
	if !task3868RowExists(t, s, tok.ID) {
		t.Fatal("an app-owned key's row was deleted; it does not authenticate as a pad_ key, so it must be a no-op")
	}
}
