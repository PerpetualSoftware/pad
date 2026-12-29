package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// BUG-5529: the deletion compares the Stripe customer under the users-row
// lock, so a link that commits while the deletion waits for that lock is seen.
func TestDeleteAccountForCustomer_SeesALinkCommittedWhileItWaits(t *testing.T) {
	t.Parallel()
	s := testStore(t)
	if s.dialect.Driver() != DriverPostgres {
		t.Skip("Postgres only: SQLite's single writer serializes the link and the deletion")
	}
	u := createTestUser(t, s, "late-link@test.com", "Late Link", "password123")

	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(s.q(`UPDATE users SET stripe_customer_id = ? WHERE id = ?`), "cus_late", u.ID); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := s.DeleteAccountForCustomerCtx(context.Background(), u.ID, "")
		done <- err
	}()
	waitForLockWait(t, s, "FROM users WHERE id = $1 FOR NO KEY UPDATE", done)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	select {
	case err = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the deletion never returned after the link committed")
	}
	var changed *StripeCustomerChangedError
	if !errors.As(err, &changed) || changed.CustomerID != "cus_late" {
		t.Fatalf("err = %v, want StripeCustomerChangedError naming cus_late", err)
	}
	if IsDBRetryable(err) {
		t.Errorf("IsDBRetryable(%v) = true, want false", err)
	}
	got, err := s.GetUser(u.ID)
	if err != nil || got == nil {
		t.Fatalf("user after the refused deletion = %v, %v; want it still there", got, err)
	}
}
