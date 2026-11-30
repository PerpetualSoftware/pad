package store

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"testing"
	"time"
)

func expireClaimFixture(t *testing.T, f claimFixture, at time.Time) {
	t.Helper()
	f.exec(t, `UPDATE users SET unclaimed_until=? WHERE id=?`, signupTime(at), f.prov.ID)
	f.exec(t, `UPDATE agent_signups SET expires_at=? WHERE user_id=?`, signupTime(at), f.prov.ID)
}

func assertExpiredClaimFixture(t *testing.T, f claimFixture) {
	t.Helper()
	if u, err := f.s.GetUser(f.prov.ID); err != nil || u != nil {
		t.Fatalf("expired user remains: present=%t err=%v", u != nil, err)
	}
	var deleted sql.NullString
	if err := f.s.db.QueryRow(f.s.q(`SELECT deleted_at FROM workspaces WHERE id=?`), f.ws.ID).Scan(&deleted); err != nil || !deleted.Valid {
		t.Fatalf("workspace must remain soft-deleted: %v, %v", deleted, err)
	}
	if signup, err := f.s.GetAgentSignup(f.prov.ID); err != nil || signup != nil {
		t.Fatalf("signup remains: present=%t err=%v", signup != nil, err)
	}
	if token, err := f.s.ValidateToken(f.token.Token); err != nil || token != nil {
		t.Fatalf("expired token validates: present=%t err=%v", token != nil, err)
	}
}

func TestExpireAgentSignups_DeletesAndSoftDeletesWorkspace(t *testing.T) {
	s := testStore(t)
	expired, live := newClaimFixture(t, s), newClaimFixture(t, s)
	at := time.Now().UTC()
	expireClaimFixture(t, expired, at.Add(-time.Hour))
	got, err := s.ExpireAgentSignups(at, 100)
	if err != nil || len(got) != 1 {
		t.Fatalf("expiry: %+v, %v", got, err)
	}
	if got[0].UserID != expired.prov.ID || got[0].WorkspaceID != expired.ws.ID || !got[0].Deleted {
		t.Fatalf("wrong result: %+v", got[0])
	}
	assertExpiredClaimFixture(t, expired)
	live.intact(t)
	if u, err := s.GetUser(live.prov.ID); err != nil || u == nil || u.DisabledAt != "" {
		t.Fatalf("live user changed: present=%t err=%v", u != nil, err)
	}
	var deleted sql.NullString
	if err := s.db.QueryRow(s.q(`SELECT deleted_at FROM workspaces WHERE id=?`), live.ws.ID).Scan(&deleted); err != nil || deleted.Valid {
		t.Fatalf("live workspace changed: %v, %v", deleted, err)
	}
	if token, err := s.ValidateToken(live.token.Token); err != nil || token == nil {
		t.Fatalf("live token invalid: %v", err)
	}
}

func TestExpireAgentSignups_SkipsClaimedRace(t *testing.T) {
	t.Run("claim first", func(t *testing.T) {
		f := newClaimFixture(t, testStore(t))
		if _, err := f.s.ClaimAgentSignup(f.input()); err != nil {
			t.Fatal(err)
		}
		got, err := f.s.ExpireAgentSignups(time.Now().Add(8*24*time.Hour), 100)
		if err != nil || len(got) != 0 {
			t.Fatalf("expiry after claim: %+v, %v", got, err)
		}
		if u, err := f.s.GetUser(f.claimer.ID); err != nil || u == nil {
			t.Fatalf("claimer missing: %v", err)
		}
		ws, err := f.s.GetWorkspaceByID(f.ws.ID)
		if err != nil || ws == nil || ws.OwnerID != f.claimer.ID || ws.DeletedAt != nil {
			t.Fatalf("claimed workspace changed: %+v, %v", ws, err)
		}
	})
	t.Run("expiry first", func(t *testing.T) {
		f := newClaimFixture(t, testStore(t))
		at := time.Now().UTC()
		// Keep the secret eligible: its removal, not its timestamp, rejects the claim.
		f.exec(t, `UPDATE users SET unclaimed_until=? WHERE id=?`, signupTime(at), f.prov.ID)
		got, err := f.s.ExpireAgentSignups(at, 100)
		if err != nil || len(got) != 1 {
			t.Fatalf("expiry: %+v, %v", got, err)
		}
		if _, err := f.s.ClaimAgentSignup(f.input()); !errors.Is(err, ErrAgentClaimNotFound) {
			t.Fatalf("claim after expiry: %v", err)
		}
	})
}

func TestExpireAgentSignups_RetriesDisabledLeftover(t *testing.T) {
	f := newClaimFixture(t, testStore(t))
	at := time.Now().UTC()
	expireClaimFixture(t, f, at.Add(-time.Hour))
	if err := f.s.DisableUserAndRevokeAccess(f.prov.ID); err != nil {
		t.Fatal(err)
	}
	f.exec(t, `DELETE FROM agent_signups WHERE user_id=?`, f.prov.ID)
	got, err := f.s.ExpireAgentSignups(at, 100)
	if err != nil || len(got) != 1 || got[0].UserID != f.prov.ID || got[0].WorkspaceID != f.ws.ID {
		t.Fatalf("retry: %+v, %v", got, err)
	}
	assertExpiredClaimFixture(t, f)
}

func TestExpireAgentSignups_RespectsLimit(t *testing.T) {
	s := testStore(t)
	at := time.Now().UTC()
	fixtures := []claimFixture{newClaimFixture(t, s), newClaimFixture(t, s), newClaimFixture(t, s)}
	// Identical deadlines also exercise the deterministic user-id tie breaker.
	for _, f := range fixtures {
		expireClaimFixture(t, f, at.Add(-time.Hour))
	}
	sort.Slice(fixtures, func(i, j int) bool { return fixtures[i].prov.ID < fixtures[j].prov.ID })
	got, err := s.ExpireAgentSignups(at, 2)
	if err != nil || len(got) != 2 {
		t.Fatalf("first batch: %+v, %v", got, err)
	}
	for i := range got {
		if got[i].UserID != fixtures[i].prov.ID {
			t.Fatalf("batch order: %+v", got)
		}
		assertExpiredClaimFixture(t, fixtures[i])
	}
	fixtures[2].intact(t)
	got, err = s.ExpireAgentSignups(at, 2)
	if err != nil || len(got) != 1 || got[0].UserID != fixtures[2].prov.ID {
		t.Fatalf("second batch: %+v, %v", got, err)
	}
	assertExpiredClaimFixture(t, fixtures[2])
}

func TestExpireAgentSignups_ConcurrentWithClaim(t *testing.T) {
	s := testStore(t)
	for i := 0; i < 20; i++ {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			f := newClaimFixture(t, s)
			at := time.Now().UTC()
			// Both operations are eligible, regardless of scheduling.
			f.exec(t, `UPDATE users SET unclaimed_until=? WHERE id=?`, signupTime(at.Add(-time.Hour)), f.prov.ID)
			start := make(chan struct{})
			claimDone := make(chan error, 1)
			go func() {
				<-start
				_, err := s.ClaimAgentSignup(f.input())
				claimDone <- err
			}()
			close(start)
			got, err := s.ExpireAgentSignups(at, 100)
			claimErr := <-claimDone
			if err != nil || (claimErr != nil && !errors.Is(claimErr, ErrAgentClaimNotFound)) {
				t.Fatalf("expiry err=%v, claim err=%v", err, claimErr)
			}
			expiryWon := len(got) == 1 && got[0].UserID == f.prov.ID && got[0].Deleted
			if len(got) > 1 || (claimErr == nil) == expiryWon {
				t.Fatalf("want exactly one winner: expiry=%+v, claim err=%v", got, claimErr)
			}
		})
	}
}

func TestExpireAgentSignups_ContinuesAfterDeleteFailure(t *testing.T) {
	s := testStore(t)
	first, second := newClaimFixture(t, s), newClaimFixture(t, s)
	at := time.Now().UTC()
	expireClaimFixture(t, first, at.Add(-2*time.Hour))
	expireClaimFixture(t, second, at.Add(-time.Hour))
	// Exhaust the first account deletion's retries, then allow the next user.
	attempts := 0
	s.deadlockInjector = func(site string, _ int) bool {
		if site != "delete_account" {
			return false
		}
		attempts++
		return attempts <= deadlockRetryAttempts
	}
	got, err := s.ExpireAgentSignups(at, 100)
	// The failed one is still reported (disabled, not deleted) so the caller
	// kicks its connections.
	if !errors.Is(err, errInjectedDeadlock) || len(got) != 2 ||
		got[0].UserID != first.prov.ID || got[0].Deleted || got[0].WorkspaceID != first.ws.ID ||
		got[1].UserID != second.prov.ID || !got[1].Deleted {
		t.Fatalf("partial batch: %+v, %v", got, err)
	}
	assertExpiredClaimFixture(t, second)
	u, err := s.GetUser(first.prov.ID)
	if err != nil || u == nil || u.DisabledAt == "" {
		t.Fatalf("failed deletion must leave a disabled user: present=%t err=%v", u != nil, err)
	}
	if token, err := s.ValidateToken(first.token.Token); err != nil || token != nil {
		t.Fatalf("failed deletion token validates: present=%t err=%v", token != nil, err)
	}
	if signup, err := s.GetAgentSignup(first.prov.ID); err != nil || signup != nil {
		t.Fatalf("failed deletion signup remains: present=%t err=%v", signup != nil, err)
	}
	s.deadlockInjector = nil
	got, err = s.ExpireAgentSignups(at, 100)
	if err != nil || len(got) != 1 || got[0].UserID != first.prov.ID || got[0].WorkspaceID != first.ws.ID || !got[0].Deleted {
		t.Fatalf("retry failed deletion: %+v, %v", got, err)
	}
	assertExpiredClaimFixture(t, first)
}
