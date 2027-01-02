package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// MaxPasskeys is how many passkeys one account may hold.
const MaxPasskeys = 20

// Passkey challenge purposes. A challenge opened for one is refused for the
// others.
const (
	PasskeyPurposeRegister    = "register"
	PasskeyPurposeLogin       = "login"
	PasskeyPurposeStepUp      = "step_up"
	PasskeyPurposeTOTPDisable = "totp_disable"
)

var (
	// ErrPasskeyLimit: the account already holds MaxPasskeys.
	ErrPasskeyLimit = errors.New("passkey limit reached")
	// ErrPasskeyRefused: the account or session changed since the prompt was
	// opened, or the credential is already registered.
	ErrPasskeyRefused = errors.New("passkey refused")
)

// Passkey is one stored credential. CredentialID and PublicKey are base64url.
type Passkey struct {
	ID             string
	UserID         string
	RPID           string
	CredentialID   string
	PublicKey      string
	SignCount      int64
	BackupEligible bool
	BackedUp       bool
	Transports     string // JSON array
	Name           string
	CreatedAt      time.Time
	LastUsedAt     *time.Time
	// Live is false when TOTP is off, or was turned off and on again after
	// the passkey was added. A binary older than passkeys turns TOTP off
	// without deleting them, and they must not come back with it.
	Live bool
}

// PasskeyChallenge is one open passkey prompt. Hash and BindHash are SHA-256
// hex: the challenge, and the sign-in token or session id it was opened under.
type PasskeyChallenge struct {
	Hash            string
	UserID          string
	Purpose         string
	BindHash        string
	SessionData     string
	CredentialEpoch int64
	ExpiresAt       time.Time
}

// CreatePasskeyChallenge stores an open prompt and drops the account's
// expired ones.
func (s *Store) CreatePasskeyChallenge(c PasskeyChallenge) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("create passkey challenge: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	ts := now()
	if _, err := tx.Exec(s.q(`DELETE FROM passkey_challenges WHERE user_id = ? AND expires_at <= ?`), c.UserID, ts); err != nil {
		return fmt.Errorf("create passkey challenge: drop expired: %w", err)
	}
	if _, err := tx.Exec(s.q(`
		INSERT INTO passkey_challenges (challenge_hash, user_id, purpose, bind_hash, session_data, credential_epoch, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`), c.Hash, c.UserID, c.Purpose, c.BindHash, c.SessionData, c.CredentialEpoch, c.ExpiresAt.UTC().Format(time.RFC3339), ts); err != nil {
		return fmt.Errorf("create passkey challenge: insert: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("create passkey challenge: commit: %w", err)
	}
	return nil
}

// ConsumePasskeyChallenge deletes the prompt and returns its library session
// data and the credential epoch it was opened under. The deletion is the
// read, so a challenge answers once. Callers run it before they check the
// signature, so a failed attempt spends the challenge too. ok is false when no
// live challenge matches all four values.
func (s *Store) ConsumePasskeyChallenge(hash, userID, purpose, bindHash string) (sessionData string, epoch int64, ok bool, err error) {
	err = s.db.QueryRow(s.q(`
		DELETE FROM passkey_challenges
		WHERE challenge_hash = ? AND user_id = ? AND purpose = ? AND bind_hash = ? AND expires_at > ?
		RETURNING session_data, credential_epoch
	`), hash, userID, purpose, bindHash, now()).Scan(&sessionData, &epoch)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, false, nil
	}
	if err != nil {
		return "", 0, false, fmt.Errorf("consume passkey challenge: %w", err)
	}
	return sessionData, epoch, true, nil
}

// CleanExpiredPasskeyChallenges removes prompts nobody finished. Run by the
// token reaper.
func (s *Store) CleanExpiredPasskeyChallenges() error {
	_, err := s.db.Exec(s.q(`DELETE FROM passkey_challenges WHERE expires_at <= ?`), now())
	return err
}

// ListPasskeys returns every passkey of the account, oldest first.
func (s *Store) ListPasskeys(userID string) ([]Passkey, error) {
	rows, err := s.db.Query(s.q(`
		SELECT p.id, p.user_id, p.rp_id, p.credential_id, p.public_key, p.sign_count, p.backup_eligible, p.backed_up,
			p.transports, p.name, p.created_at, p.last_used_at,
			CASE WHEN u.totp_enabled = ? AND p.created_at >= COALESCE(u.totp_enabled_at, '') THEN 1 ELSE 0 END
		FROM user_passkeys p JOIN users u ON u.id = p.user_id
		WHERE p.user_id = ?
		ORDER BY p.created_at, p.id
	`), s.dialect.BoolToInt(true), userID)
	if err != nil {
		return nil, fmt.Errorf("list passkeys: %w", err)
	}
	defer rows.Close()
	var out []Passkey
	for rows.Next() {
		var p Passkey
		var eligible, backedUp, live int
		var createdAt string
		var lastUsedAt *string
		if err := rows.Scan(&p.ID, &p.UserID, &p.RPID, &p.CredentialID, &p.PublicKey, &p.SignCount, &eligible, &backedUp,
			&p.Transports, &p.Name, &createdAt, &lastUsedAt, &live); err != nil {
			return nil, fmt.Errorf("list passkeys: scan: %w", err)
		}
		p.BackupEligible, p.BackedUp, p.Live = eligible != 0, backedUp != 0, live != 0
		p.CreatedAt, p.LastUsedAt = parseTime(createdAt), parseTimePtr(lastUsedAt)
		out = append(out, p)
	}
	return out, rows.Err()
}

// UsablePasskeys returns the passkeys that may stand in for a code at rpID now.
func (s *Store) UsablePasskeys(userID, rpID string) ([]Passkey, error) {
	all, err := s.ListPasskeys(userID)
	if err != nil {
		return nil, err
	}
	var out []Passkey
	for _, p := range all {
		if p.Live && p.RPID == rpID {
			out = append(out, p)
		}
	}
	return out, nil
}

// AddPasskey stores a verified new credential for the session sessionID. It
// decides under the account lock, so a password reset, a TOTP disable or an
// account disable that landed while the prompt was open wins: epoch is the
// credential epoch the prompt was opened under. ID and CreatedAt are set here.
func (s *Store) AddPasskey(p Passkey, sessionID string, epoch int64) (*Passkey, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, fmt.Errorf("add passkey: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.lockUserRowTx(tx, p.UserID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrPasskeyRefused
		}
		return nil, fmt.Errorf("add passkey: lock user: %w", err)
	}
	ts := now()
	var allowed, held int
	if err := tx.QueryRow(s.q(`
		SELECT
			(SELECT COUNT(*) FROM users u JOIN sessions x ON x.user_id = u.id
				WHERE u.id = ? AND u.disabled_at IS NULL AND u.totp_enabled = ? AND u.credential_epoch = ?
				AND x.id = ? AND x.expires_at > ?),
			(SELECT COUNT(*) FROM user_passkeys WHERE user_id = ?)
	`), p.UserID, s.dialect.BoolToInt(true), epoch, sessionID, ts, p.UserID).Scan(&allowed, &held); err != nil {
		return nil, fmt.Errorf("add passkey: check account: %w", err)
	}
	if allowed == 0 {
		return nil, ErrPasskeyRefused
	}
	if held >= MaxPasskeys {
		return nil, ErrPasskeyLimit
	}
	p.ID, p.CreatedAt, p.LastUsedAt, p.Live = newID(), parseTime(ts), nil, true
	if _, err := tx.Exec(s.q(`
		INSERT INTO user_passkeys (id, user_id, rp_id, credential_id, public_key, sign_count, backup_eligible, backed_up, transports, name, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`), p.ID, p.UserID, p.RPID, p.CredentialID, p.PublicKey, p.SignCount, intFlag(p.BackupEligible), intFlag(p.BackedUp), p.Transports, p.Name, ts); err != nil {
		if isUniqueViolation(err) {
			return nil, ErrPasskeyRefused
		}
		return nil, fmt.Errorf("add passkey: insert: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("add passkey: commit: %w", err)
	}
	return &p, nil
}

// UsePasskey records a verified use and reports whether it still counts: the
// passkey exists, TOTP is on, and the stored count is the one the signature
// was checked against. Two uses from one stored count therefore cannot both
// win when the count moves. A passkey that always reports 0 gets nothing from
// that comparison: there the single use of the challenge is the only guard
// against a replay.
func (s *Store) UsePasskey(id, userID string, oldCount, newCount int64, backedUp bool) (bool, error) {
	res, err := s.db.Exec(s.q(`
		UPDATE user_passkeys SET sign_count = ?, backed_up = ?, last_used_at = ?
		WHERE id = ? AND user_id = ? AND sign_count = ?
		AND EXISTS (SELECT 1 FROM users WHERE id = ? AND totp_enabled = ?)
	`), newCount, intFlag(backedUp), now(), id, userID, oldCount, userID, s.dialect.BoolToInt(true))
	if err != nil {
		return false, fmt.Errorf("use passkey: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("use passkey: rows affected: %w", err)
	}
	return n == 1, nil
}

// RenamePasskey renames the account's own passkey. found is false for an
// unknown id and for another account's alike.
func (s *Store) RenamePasskey(userID, id, name string) (found bool, err error) {
	return s.passkeyWrite("rename", `UPDATE user_passkeys SET name = ? WHERE id = ? AND user_id = ?`, name, id, userID)
}

// DeletePasskey removes the account's own passkey; found is as on rename.
func (s *Store) DeletePasskey(userID, id string) (found bool, err error) {
	return s.passkeyWrite("delete", `DELETE FROM user_passkeys WHERE id = ? AND user_id = ?`, id, userID)
}

func (s *Store) passkeyWrite(what, query string, args ...any) (bool, error) {
	res, err := s.db.Exec(s.q(query), args...)
	if err != nil {
		return false, fmt.Errorf("%s passkey: %w", what, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("%s passkey: rows affected: %w", what, err)
	}
	return n == 1, nil
}

// DeclinePasskeyOffer stops the offer after sign-in, for the account on every
// device.
func (s *Store) DeclinePasskeyOffer(userID string) error {
	if _, err := s.db.Exec(s.q(`UPDATE users SET passkey_offer_off_at = ? WHERE id = ?`), now(), userID); err != nil {
		return fmt.Errorf("decline passkey offer: %w", err)
	}
	return nil
}

// PasskeyOfferDeclined reports whether the account turned the offer off.
func (s *Store) PasskeyOfferDeclined(userID string) (bool, error) {
	var at sql.NullString
	if err := s.db.QueryRow(s.q(`SELECT passkey_offer_off_at FROM users WHERE id = ?`), userID).Scan(&at); err != nil {
		return false, fmt.Errorf("read passkey offer: %w", err)
	}
	return at.Valid, nil
}

func intFlag(b bool) int {
	if b {
		return 1
	}
	return 0
}
