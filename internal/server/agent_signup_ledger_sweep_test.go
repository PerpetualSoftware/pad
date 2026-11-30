package server

import (
	"testing"
	"time"
)

// The server's periodic maintenance pass prunes agent signup ledger rows past
// their retention, so they do not outlive it when signups stop.
func TestAppPendingSweep_PrunesAgentSignupLedger(t *testing.T) {
	t.Parallel()
	srv := testServer(t)
	old := time.Now().UTC().Add(-8 * 24 * time.Hour).Format(time.RFC3339)
	recent := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	for _, at := range []string{old, recent} {
		if _, err := srv.store.DB().Exec(`INSERT INTO agent_signup_ledger (signup_net, created_at) VALUES ('192.0.2.0/24', ?)`, at); err != nil {
			t.Fatal(err)
		}
	}
	srv.runAppPendingSweep()
	var remaining []string
	rows, err := srv.store.DB().Query(`SELECT created_at FROM agent_signup_ledger`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var at string
		if err := rows.Scan(&at); err != nil {
			t.Fatal(err)
		}
		remaining = append(remaining, at)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 1 || remaining[0] != recent {
		t.Fatalf("after the sweep the ledger holds %v, want only %s", remaining, recent)
	}
}
