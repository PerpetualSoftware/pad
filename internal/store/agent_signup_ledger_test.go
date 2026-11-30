package store

import (
	"testing"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

func assertAgentSignupCounts(t *testing.T, s *Store, net string, now time.Time, want int) {
	t.Helper()
	global, err := s.CountAgentSignupsSince(now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if global != want {
		t.Errorf("global count = %d, want %d", global, want)
	}
	fromNet, err := s.CountAgentSignupsFromNetSince(net, now.Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if fromNet != want {
		t.Errorf("network count = %d, want %d", fromNet, want)
	}
}

func TestAgentSignupCounts_ClaimDoesNotFreeSlot(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	now := time.Now().UTC()
	u, ws := newUnclaimedFixture(t, s)
	signup, err := s.GetAgentSignup(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	claimer := createTestUser(t, s, "claimer@example.test", "Claimer", "correct-horse-battery")
	f := claimFixture{s: s, prov: u, ws: ws, claimer: claimer, hash: signup.ClaimTokenHash}
	f.exec(t, `UPDATE users SET email_verified_at = ?, plan = 'free' WHERE id = ?`, signupTime(now), claimer.ID)
	assertAgentSignupCounts(t, s, signup.SignupNet, now, 1)
	if _, err := s.ClaimAgentSignup(f.input()); err != nil {
		t.Fatal(err)
	}
	assertAgentSignupCounts(t, s, signup.SignupNet, now, 1)
}

func TestAgentSignupCounts_AccountDeleteDoesNotFreeSlot(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	now := time.Now().UTC()
	u, _ := newUnclaimedFixture(t, s)
	assertAgentSignupCounts(t, s, "192.0.2.0/24", now, 1)
	if err := s.DeleteAccountAtomic(u.ID); err != nil {
		t.Fatal(err)
	}
	assertAgentSignupCounts(t, s, "192.0.2.0/24", now, 1)
}

func insertAgentSignupAt(t *testing.T, s *Store, net string, createdAt time.Time) {
	t.Helper()
	until := createdAt.Add(7 * 24 * time.Hour)
	u, err := s.CreateUnclaimedUser("Test Agent", until)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := s.CreateWorkspace(models.WorkspaceCreate{Name: "Agent WS", OwnerID: u.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.InsertAgentSignup(AgentSignup{
		UserID: u.ID, WorkspaceID: ws.ID, AgentName: "Test Agent", Template: "startup",
		ClaimTokenHash: "token-" + u.ID, ClaimCodeHash: "code-" + u.ID,
		SignupNet: net, CreatedAt: createdAt, ExpiresAt: until,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestAgentSignupLedger_PrunesOldRows(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	now := time.Now().UTC()
	insertAgentSignupAt(t, s, "192.0.2.0/24", now.Add(-8*24*time.Hour))
	insertAgentSignupAt(t, s, "192.0.2.0/24", now)
	var rows int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM agent_signup_ledger`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Errorf("ledger count = %d, want 1", rows)
	}
	count, err := s.CountAgentSignupsSince(now.Add(-9 * 24 * time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Errorf("global count = %d, want 1", count)
	}
}

func TestAgentSignupCounts_WindowAndNet(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	now := time.Now().UTC().Truncate(time.Second)
	const netA, netB = "192.0.2.0/24", "198.51.100.0/24"
	insertAgentSignupAt(t, s, netA, now.Add(-25*time.Hour))
	insertAgentSignupAt(t, s, netA, now.Add(-24*time.Hour))
	insertAgentSignupAt(t, s, netA, now.Add(-2*time.Hour))
	insertAgentSignupAt(t, s, netA, now)
	insertAgentSignupAt(t, s, netB, now)
	for _, tc := range []struct {
		net  string
		want int
	}{{netA, 2}, {netB, 1}, {"203.0.113.0/24", 0}} {
		count, err := s.CountAgentSignupsFromNetSince(tc.net, now.Add(-24*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if count != tc.want {
			t.Errorf("network %s count = %d, want %d", tc.net, count, tc.want)
		}
	}
	count, err := s.CountAgentSignupsSince(now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Errorf("global count = %d, want 2", count)
	}
}

// The retention holds without a new signup: the periodic prune deletes rows
// past it and keeps the rest.
func TestPruneAgentSignupLedger_WithoutNewSignup(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	now := time.Now().UTC()
	insertAgentSignupAt(t, s, "192.0.2.0/24", now.Add(-8*24*time.Hour))
	insertAgentSignupAt(t, s, "192.0.2.0/24", now.Add(-6*24*time.Hour))
	// Both rows are inside the retention measured from the newer insert, so
	// neither insert pruned anything.
	var rows int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM agent_signup_ledger`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 2 {
		t.Fatalf("ledger count before prune = %d, want 2", rows)
	}
	n, err := s.PruneAgentSignupLedger(now)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("pruned = %d, want 1", n)
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM agent_signup_ledger`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Errorf("ledger count after prune = %d, want 1", rows)
	}
}
