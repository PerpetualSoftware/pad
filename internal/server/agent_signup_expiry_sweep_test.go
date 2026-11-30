package server

import (
	"database/sql"
	"encoding/json"
	"testing"
	"time"
)

func TestAppPendingSweep_ExpiresUnclaimedAccount(t *testing.T) {
	t.Parallel()
	testAppPendingSweepExpiry(t, false)
}

func TestAppPendingSweep_ExpiryRunsAfterPendingInstallSweepFails(t *testing.T) {
	t.Parallel()
	testAppPendingSweepExpiry(t, true)
}

func testAppPendingSweepExpiry(t *testing.T, failPending bool) {
	t.Helper()
	f := newAgentClaimFixture(t)
	old := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	for _, q := range []string{
		`UPDATE users SET unclaimed_until=? WHERE id=?`,
		`UPDATE agent_signups SET expires_at=? WHERE user_id=?`,
	} {
		if _, err := f.s.store.DB().Exec(q, old, f.agent.user.ID); err != nil {
			t.Fatal(err)
		}
	}
	if failPending {
		if _, err := f.s.store.DB().Exec(`ALTER TABLE app_install_pending RENAME TO unavailable_pending`); err != nil {
			t.Fatal(err)
		}
		if _, err := f.s.store.SweepExpiredPendingInstalls(); err == nil {
			t.Fatal("pending install sweep must fail")
		}
	}
	f.s.runAppPendingSweep()
	if u, err := f.s.store.GetUser(f.agent.user.ID); err != nil || u != nil {
		t.Fatalf("expired user remains: present=%t err=%v", u != nil, err)
	}
	var deleted sql.NullString
	if err := f.s.store.DB().QueryRow(`SELECT deleted_at FROM workspaces WHERE id=?`, f.agent.ws.ID).Scan(&deleted); err != nil || !deleted.Valid {
		t.Fatalf("workspace must remain soft-deleted: %v, %v", deleted, err)
	}
	// A second pass must not emit another expiry event.
	f.s.runAppPendingSweep()
	var count int
	var metadata, actor, source, userID string
	if err := f.s.store.DB().QueryRow(`SELECT COUNT(*),MAX(metadata),MAX(actor),MAX(source),COALESCE(MAX(user_id),'') FROM activities WHERE action='agent_signup_expired'`).
		Scan(&count, &metadata, &actor, &source, &userID); err != nil {
		t.Fatal(err)
	}
	if count != 1 || actor != "system" || source != "system" || userID != "" {
		t.Fatalf("expiry audit: count=%d actor=%q source=%q user_id=%q", count, actor, source, userID)
	}
	var meta map[string]string
	if err := json.Unmarshal([]byte(metadata), &meta); err != nil {
		t.Fatal(err)
	}
	if len(meta) != 2 || meta["deleted_user_id"] != f.agent.user.ID || meta["workspace_id"] != f.agent.ws.ID {
		t.Fatalf("expiry metadata: %s", metadata)
	}
}
