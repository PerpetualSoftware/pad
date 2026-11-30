package store

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// Unclaimed accounts (TASK-4930). An agent signs up without a person: it gets
// an account with a placeholder address in models.UnclaimedEmailDomain, one
// workspace and one pinned token, and keeps them until unclaimed_until unless
// a person claims the account first. The account can never hold a session,
// change plan or receive mail; the server's gate admits content writes only.

// ErrAccountUnclaimed refuses something an unclaimed account may not do in
// the store itself: hold a session, or have its plan changed.
var ErrAccountUnclaimed = errors.New("account is unclaimed")

// UnclaimedPlan is the plan value every unclaimed account holds. CheckLimit
// reads it like any other plan (DefaultUnclaimedLimits).
const UnclaimedPlan = "unclaimed"

// agentSignupLedgerRetention must exceed the longest window any caller
// counts (today 24 hours, handlers_agent_signup.go).
const agentSignupLedgerRetention = 7 * 24 * time.Hour

// unclaimedUsernameAlphabet is what the six characters after "agent-" are
// drawn from: lowercase letters and digits, valid in any username.
const unclaimedUsernameAlphabet = "abcdefghijklmnopqrstuvwxyz0123456789"

func randomFrom(alphabet string, n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	out := make([]byte, n)
	for i, b := range buf {
		// 256 is not a multiple of 36, so this is very slightly biased;
		// the value is a display handle, not a secret.
		out[i] = alphabet[int(b)%len(alphabet)]
	}
	return string(out), nil
}

// CreateUnclaimedUser creates an unclaimed account. It is the ONLY door that
// writes an address in the unclaimed domain: agent+<id>@unclaimed.pad.invalid,
// unverified, with an unusable password (password_set false), plan
// "unclaimed", and unclaimed_until = until. The username is "agent-" plus six
// random characters, retried on a collision. agentName becomes the display
// name.
func (s *Store) CreateUnclaimedUser(agentName string, until time.Time) (*models.User, error) {
	randomPwd := make([]byte, 64)
	if _, err := rand.Read(randomPwd); err != nil {
		return nil, fmt.Errorf("create unclaimed user: %w", err)
	}
	hash, err := bcrypt.GenerateFromPassword(randomPwd, bcryptCost)
	if err != nil {
		return nil, fmt.Errorf("create unclaimed user: hash: %w", err)
	}
	id := newID()
	email := "agent+" + id + "@" + models.UnclaimedEmailDomain
	ts := now()
	untilText := until.UTC().Format(time.RFC3339)
	const attempts = 5
	for i := 0; ; i++ {
		suffix, err := randomFrom(unclaimedUsernameAlphabet, 6)
		if err != nil {
			return nil, fmt.Errorf("create unclaimed user: username: %w", err)
		}
		username := "agent-" + suffix
		if existing, err := s.GetUserByUsername(username); err != nil {
			return nil, fmt.Errorf("create unclaimed user: %w", err)
		} else if existing != nil {
			if i+1 == attempts {
				return nil, fmt.Errorf("create unclaimed user: no free username after %d attempts", attempts)
			}
			continue
		}
		// email_verified_at stays NULL; password_set is false.
		_, err = s.db.Exec(s.q(`
			INSERT INTO users (id, email, username, name, password_hash, role, password_set, plan, plan_source, unclaimed_until, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, 'member', ?, ?, ?, ?, ?, ?)
		`), id, email, username, strings.TrimSpace(agentName), string(hash), false, UnclaimedPlan, PlanSourceManual, untilText, ts, ts)
		if err != nil {
			// A username taken between the read and the insert is retried.
			if i+1 < attempts && isUniqueViolation(err) {
				continue
			}
			return nil, fmt.Errorf("create unclaimed user: insert: %w", err)
		}
		return s.GetUser(id)
	}
}

// AgentSignup is an unclaimed account's signup row. The claim token and code
// are held only as hashes; SignupNet is a network prefix, never an address.
type AgentSignup struct {
	UserID         string
	WorkspaceID    string
	AgentName      string
	Template       string
	ClaimTokenHash string
	ClaimCodeHash  string
	SignupNet      string
	UserAgent      string
	CreatedAt      time.Time
	ExpiresAt      time.Time
}

// signupTime is the TEXT form agent_signups' timestamps are stored and
// compared in: fixed-width RFC3339 UTC, so lexical order is time order.
func signupTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// InsertAgentSignup records a signup. The claim secrets are credentials, so
// the insert is refused for an account that is disabled or gone.
func (s *Store) InsertAgentSignup(in AgentSignup) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("insert agent signup: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.requireActiveUserTx(tx, in.UserID); err != nil {
		return fmt.Errorf("insert agent signup: %w", err)
	}
	if _, err := tx.Exec(s.q(`
		INSERT INTO agent_signups (user_id, workspace_id, agent_name, template, claim_token_hash, claim_code_hash, signup_net, user_agent, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
		in.UserID, in.WorkspaceID, in.AgentName, in.Template, in.ClaimTokenHash, in.ClaimCodeHash,
		in.SignupNet, in.UserAgent, signupTime(in.CreatedAt), signupTime(in.ExpiresAt)); err != nil {
		return fmt.Errorf("insert agent signup: %w", err)
	}
	if _, err := tx.Exec(s.q(`INSERT INTO agent_signup_ledger (signup_net, created_at) VALUES (?, ?)`),
		in.SignupNet, signupTime(in.CreatedAt)); err != nil {
		return fmt.Errorf("insert agent signup ledger: %w", err)
	}
	if _, err := tx.Exec(s.q(`DELETE FROM agent_signup_ledger WHERE created_at < ?`),
		signupTime(in.CreatedAt.Add(-agentSignupLedgerRetention))); err != nil {
		return fmt.Errorf("prune agent signup ledger: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("insert agent signup: commit: %w", err)
	}
	return nil
}

// PruneAgentSignupLedger deletes ledger rows older than
// agentSignupLedgerRetention before now. InsertAgentSignup prunes too, but
// only when a signup arrives; the server's periodic maintenance pass calls
// this so the retention holds when signups stop or are switched off.
func (s *Store) PruneAgentSignupLedger(now time.Time) (int64, error) {
	res, err := s.db.Exec(s.q(`DELETE FROM agent_signup_ledger WHERE created_at < ?`),
		signupTime(now.Add(-agentSignupLedgerRetention)))
	if err != nil {
		return 0, fmt.Errorf("prune agent signup ledger: %w", err)
	}
	return res.RowsAffected()
}

// CountAgentSignupsFromNetSince counts signups recorded in the ledger from one
// network prefix created after since. A claim, expiry or account delete does
// not remove them.
func (s *Store) CountAgentSignupsFromNetSince(net string, since time.Time) (int, error) {
	var n int
	if err := s.db.QueryRow(s.q(`SELECT COUNT(*) FROM agent_signup_ledger WHERE signup_net = ? AND created_at > ?`),
		net, signupTime(since)).Scan(&n); err != nil {
		return 0, fmt.Errorf("count agent signups from net: %w", err)
	}
	return n, nil
}

// CountAgentSignupsSince counts signups recorded in the ledger created after
// since. A claim, expiry or account delete does not remove them.
func (s *Store) CountAgentSignupsSince(since time.Time) (int, error) {
	var n int
	if err := s.db.QueryRow(s.q(`SELECT COUNT(*) FROM agent_signup_ledger WHERE created_at > ?`),
		signupTime(since)).Scan(&n); err != nil {
		return 0, fmt.Errorf("count agent signups: %w", err)
	}
	return n, nil
}

// GetAgentSignup returns a user's signup row, or nil when there is none.
func (s *Store) GetAgentSignup(userID string) (*AgentSignup, error) {
	var a AgentSignup
	var created, expires string
	err := s.db.QueryRow(s.q(`SELECT user_id, workspace_id, agent_name, template, claim_token_hash, claim_code_hash,
		signup_net, user_agent, created_at, expires_at FROM agent_signups WHERE user_id = ?`), userID).
		Scan(&a.UserID, &a.WorkspaceID, &a.AgentName, &a.Template, &a.ClaimTokenHash, &a.ClaimCodeHash,
			&a.SignupNet, &a.UserAgent, &created, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get agent signup: %w", err)
	}
	a.CreatedAt = parseTime(created)
	a.ExpiresAt = parseTime(expires)
	return &a, nil
}

// requireClaimedUserTx refuses, with ErrAccountUnclaimed, a user whose
// unclaimed_until is set. Called by every session mint on its own
// transaction, after requireActiveUserTx has read (and on Postgres locked)
// the row.
func (s *Store) requireClaimedUserTx(tx *sql.Tx, userID string) error {
	var until sql.NullString
	if err := tx.QueryRow(s.q(`SELECT unclaimed_until FROM users WHERE id = ?`), userID).Scan(&until); err != nil {
		return fmt.Errorf("read unclaimed state: %w", err)
	}
	if until.Valid && until.String != "" {
		return ErrAccountUnclaimed
	}
	return nil
}

// workspaceOwnerUnclaimedTx reports whether the workspace's owner is an
// unclaimed account, on the caller's transaction.
func (s *Store) workspaceOwnerUnclaimedTx(tx *sql.Tx, workspaceID string) (bool, error) {
	var n int
	if err := tx.QueryRow(s.q(`SELECT COUNT(*) FROM workspaces w JOIN users u ON u.id = w.owner_id
		WHERE w.id = ? AND u.unclaimed_until IS NOT NULL`), workspaceID).Scan(&n); err != nil {
		return false, fmt.Errorf("read workspace owner state: %w", err)
	}
	return n > 0, nil
}
