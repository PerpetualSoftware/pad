package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ExpiredAgentSignup is one account the sweep disabled. Deleted is false
// when the disable committed but the account deletion failed: the account is
// still disabled and its credentials revoked, so the caller kicks its live
// connections either way, and the next sweep retries the deletion.
type ExpiredAgentSignup struct {
	UserID, WorkspaceID   string
	IssuedGrantWorkspaces []string
	Deleted               bool
}

// ExpireAgentSignups deletes up to limit expired unclaimed accounts.
// A claim and an expiry each conditionally delete the agent_signups row under
// the same advisory lock (Postgres) or the single writer (SQLite), so exactly
// one wins. Expiry checks unclaimed_until under that lock before deleting.
func (s *Store) ExpireAgentSignups(now time.Time, limit int) ([]ExpiredAgentSignup, error) {
	rows, err := s.db.Query(s.q(`SELECT id FROM users WHERE unclaimed_until IS NOT NULL AND unclaimed_until <= ? ORDER BY unclaimed_until, id LIMIT ?`), signupTime(now), limit)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}

	var expired []ExpiredAgentSignup
	var failures []error
	for _, id := range ids {
		result, err := s.expireOneAgentSignup(id, now)
		if err != nil {
			failures = append(failures, fmt.Errorf("expire agent signup %s: %w", id, err))
		}
		if result != nil {
			expired = append(expired, *result)
		}
	}
	return expired, errors.Join(failures...)
}

func (s *Store) expireOneAgentSignup(id string, now time.Time) (*ExpiredAgentSignup, error) {
	var result *ExpiredAgentSignup
	// Each retry is one short transaction with no effects outside it before commit.
	err := s.retryOnDeadlock("agent_signup_expire", func() error {
		result = nil
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		pg := s.dialect.Driver() == DriverPostgres
		if pg {
			if _, err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtext('pad:account-deletion'))`); err != nil {
				return err
			}
		}
		q := `SELECT CASE WHEN disabled_at IS NULL THEN 0 ELSE 1 END, COALESCE(unclaimed_until,'') FROM users WHERE id=?`
		if pg {
			q += ` FOR NO KEY UPDATE`
		}
		var disabled int
		var unclaimed string
		err = tx.QueryRow(s.q(q), id).Scan(&disabled, &unclaimed)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if unclaimed == "" || unclaimed > signupTime(now) {
			return nil
		}

		var workspaceID string
		err = tx.QueryRow(s.q(`SELECT workspace_id FROM agent_signups WHERE user_id=?`), id).Scan(&workspaceID)
		if errors.Is(err, sql.ErrNoRows) {
			err = tx.QueryRow(s.q(`SELECT id FROM workspaces WHERE owner_id=? AND deleted_at IS NULL ORDER BY id LIMIT 1`), id).Scan(&workspaceID)
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if _, err := tx.Exec(s.q(`DELETE FROM agent_signups WHERE user_id=?`), id); err != nil {
			return err
		}
		if disabled == 0 {
			if err := s.disableUserAndRevokeAccessTx(tx, id); err != nil {
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		result = &ExpiredAgentSignup{UserID: id, WorkspaceID: workspaceID}
		return nil
	})
	if err != nil || result == nil {
		return nil, err
	}
	// On failure the disabled user retains its deadline for the next sweep,
	// and the result still goes back so the caller kicks its connections.
	result.IssuedGrantWorkspaces, err = s.DeleteAccountAtomicReport(id)
	if err != nil {
		return result, err
	}
	result.Deleted = true
	return result, nil
}
