package store

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// CreateAPIToken generates a new API token owned by a user, optionally
// scoped to a workspace. The plaintext token is returned in the response
// and is never stored — only its SHA-256 hash is persisted.
//
// If expiresInDays is 0 on the input, the platform default is used.
// The maxLifetimeDays parameter enforces a ceiling on expiry (0 = no limit).
// CreateAPIToken mints a user-owned token. With WithPlanLimit() the insert runs
// in a transaction that first takes the owner lock and counts the owner's
// tokens (enforceUserLimitTx, BUG-2808), refusing with a *PlanLimitError at the
// limit. Only callers that pass the option are limited; both server token
// doors do, in cloud mode.
// createAPITokenAfterCommitHook, when a test sets it, runs between the mint's
// commit and anything after it (BUG-3405).
var createAPITokenAfterCommitHook func(tokenID string)

// rotateAPITokenAfterCommitHook is the rotation's twin of the mint hook.
var rotateAPITokenAfterCommitHook func(tokenID string)

func (s *Store) CreateAPIToken(userID string, input models.APITokenCreate, defaultExpiryDays, maxLifetimeDays int, opts ...MintOption) (*models.APITokenWithSecret, error) {
	// Generate 32 random bytes → 64 hex chars
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, fmt.Errorf("generate token: %w", err)
	}
	plaintext := "pad_" + hex.EncodeToString(raw)
	prefix := plaintext[:8]

	// SHA-256 hash for storage
	hash := sha256.Sum256([]byte(plaintext))
	tokenHash := hex.EncodeToString(hash[:])

	id := newID()
	ts := now()

	scopes := input.Scopes
	if scopes == "" {
		scopes = `["*"]`
	}

	// workspace_id is optional (empty string → NULL for unscoped tokens)
	var wsID interface{}
	if input.WorkspaceID != "" {
		wsID = input.WorkspaceID
	}

	// Determine expiry
	expiryDays := input.ExpiresIn
	if expiryDays <= 0 {
		expiryDays = defaultExpiryDays
	}
	// Enforce max lifetime if configured
	if maxLifetimeDays > 0 && expiryDays > maxLifetimeDays {
		expiryDays = maxLifetimeDays
	}

	var expiresAt interface{}
	if expiryDays > 0 {
		expiresAt = time.Now().UTC().Add(time.Duration(expiryDays) * 24 * time.Hour).Format(time.RFC3339)
	}
	if at := resolveMintOptions(opts).expiresAt; !at.IsZero() {
		if maxLifetimeDays > 0 {
			if limit := time.Now().UTC().Add(time.Duration(maxLifetimeDays) * 24 * time.Hour); at.After(limit) {
				at = limit
			}
		}
		expiresAt = at.Format(time.RFC3339)
	}

	insert := `
		INSERT INTO api_tokens (id, workspace_id, user_id, name, token_hash, prefix, scopes, expires_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`
	args := []any{id, wsID, userID, input.Name, tokenHash, prefix, scopes, expiresAt, ts}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, fmt.Errorf("insert api token: begin: %w", err)
	}
	defer tx.Rollback()
	// The plan-limit lock first: it is the stronger lock on the same users
	// row, so the active-account read below waits on nothing (see
	// requireActiveUserTx; the other order deadlocks two concurrent mints).
	if resolveMintOptions(opts).planLimit {
		if err := s.enforceUserLimitTx(tx, userID, "api_tokens", 0); err != nil {
			return nil, err
		}
	}
	// No token for a disabled account, decided under its row (BUG-3349): a
	// mint admitted before a disable would otherwise outlive the revoke.
	if userID != "" {
		if err := s.requireActiveUserTx(tx, userID); err != nil {
			return nil, err
		}
	}
	if _, err := tx.Exec(s.q(insert), args...); err != nil {
		return nil, fmt.Errorf("insert api token: %w", err)
	}
	// Read the row back on THIS transaction, before the commit (BUG-3405):
	// a read on the pool after the commit could straddle a deletion (the
	// user's account deletion, a revoke), answer nil, and the dereference
	// below panicked. In-transaction, the row is the one just inserted.
	token, err := s.getAPITokenQ(tx, id)
	if err != nil {
		return nil, err
	}
	if token == nil {
		return nil, fmt.Errorf("insert api token: read back: %w", sql.ErrNoRows)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("insert api token: commit: %w", err)
	}
	if createAPITokenAfterCommitHook != nil {
		createAPITokenAfterCommitHook(id)
	}

	return &models.APITokenWithSecret{
		APIToken: *token,
		Token:    plaintext,
	}, nil
}

// RotateAPIToken generates a new secret for an existing token, preserving
// all metadata (name, scopes, workspace, user, expiry). The old token is
// invalidated and the new plaintext is returned once.
//
// expiryDays controls the new expiry: 0 keeps the original, >0 sets a new one.
// maxLifetimeDays enforces a ceiling on the new expiry (0 = no limit).
func (s *Store) RotateAPIToken(tokenID, userID string, expiryDays, maxLifetimeDays int) (*models.APITokenWithSecret, error) {
	// A rotation mints a secret: never for a bot (TASK-3392).
	if err := s.refuseAppPrincipalQ(s.db, userID); err != nil {
		return nil, err
	}
	// Verify the token exists and belongs to the user
	existing, err := s.getAPIToken(tokenID)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, sql.ErrNoRows
	}
	if existing.UserID != userID {
		return nil, sql.ErrNoRows
	}

	// Generate new secret
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, fmt.Errorf("generate rotated token: %w", err)
	}
	plaintext := "pad_" + hex.EncodeToString(raw)
	prefix := plaintext[:8]

	hash := sha256.Sum256([]byte(plaintext))
	tokenHash := hex.EncodeToString(hash[:])

	// Determine new expiry
	var expiresAt interface{}
	if expiryDays > 0 {
		if maxLifetimeDays > 0 && expiryDays > maxLifetimeDays {
			expiryDays = maxLifetimeDays
		}
		expiresAt = time.Now().UTC().Add(time.Duration(expiryDays) * 24 * time.Hour).Format(time.RFC3339)
	} else if existing.ExpiresAt != nil {
		// Preserve original expiry
		expiresAt = existing.ExpiresAt.Format(time.RFC3339)
	}

	// The update and its read-back share one transaction (BUG-3405, the
	// sibling of the mint's defect): a revoke between an autocommitted UPDATE
	// and a pool read answered nil and the dereference below panicked. The
	// update is scoped to the owner, and a row gone in between is a clean
	// ErrNoRows, the same answer a missing token gets above.
	tx, err := s.db.Begin()
	if err != nil {
		return nil, fmt.Errorf("rotate api token: begin: %w", err)
	}
	defer tx.Rollback()
	res, err := tx.Exec(s.q(`
		UPDATE api_tokens SET token_hash = ?, prefix = ?, expires_at = ?, last_used_at = NULL
		WHERE id = ? AND user_id = ?
	`), tokenHash, prefix, expiresAt, tokenID, userID)
	if err != nil {
		return nil, fmt.Errorf("rotate api token: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return nil, fmt.Errorf("rotate api token: %w", err)
	} else if n == 0 {
		return nil, sql.ErrNoRows
	}
	updated, err := s.getAPITokenQ(tx, tokenID)
	if err != nil {
		return nil, err
	}
	if updated == nil {
		return nil, sql.ErrNoRows
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("rotate api token: commit: %w", err)
	}
	if rotateAPITokenAfterCommitHook != nil {
		rotateAPITokenAfterCommitHook(tokenID)
	}

	return &models.APITokenWithSecret{
		APIToken: *updated,
		Token:    plaintext,
	}, nil
}

// ListAPITokens returns all API tokens for a workspace (without secrets).
func (s *Store) ListAPITokens(workspaceID string) ([]models.APIToken, error) {
	rows, err := s.db.Query(s.q(`
		SELECT id, COALESCE(workspace_id, ''), COALESCE(user_id, ''), name, prefix, scopes, expires_at, last_used_at, created_at
		FROM api_tokens
		WHERE workspace_id = ?
		ORDER BY created_at ASC
	`), workspaceID)
	if err != nil {
		return nil, fmt.Errorf("list api tokens: %w", err)
	}
	defer rows.Close()

	var result []models.APIToken
	for rows.Next() {
		t, err := scanAPIToken(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, *t)
	}
	return result, rows.Err()
}

// ListUserAPITokens returns all API tokens owned by a user (without secrets).
func (s *Store) ListUserAPITokens(userID string) ([]models.APIToken, error) {
	rows, err := s.db.Query(s.q(`
		SELECT id, COALESCE(workspace_id, ''), COALESCE(user_id, ''), name, prefix, scopes, expires_at, last_used_at, created_at
		FROM api_tokens
		WHERE user_id = ?
		ORDER BY created_at ASC
	`), userID)
	if err != nil {
		return nil, fmt.Errorf("list user api tokens: %w", err)
	}
	defer rows.Close()

	var result []models.APIToken
	for rows.Next() {
		t, err := scanAPIToken(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, *t)
	}
	return result, rows.Err()
}

// DeleteAPITokenScoped removes a workspace-scoped API token by ID, verifying it
// belongs to the given workspace. Prevents cross-workspace revocation (TASK-266):
// an owner of one workspace must not be able to revoke another workspace's token
// by ID. Returns sql.ErrNoRows when no token matches both id and workspace.
func (s *Store) DeleteAPITokenScoped(id, workspaceID string) error {
	result, err := s.db.Exec(s.q("DELETE FROM api_tokens WHERE id = ? AND workspace_id = ?"), id, workspaceID)
	if err != nil {
		return fmt.Errorf("delete api token: %w", err)
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// DeleteUserAPIToken removes an API token by ID, verifying it belongs to the user.
func (s *Store) DeleteUserAPIToken(id, userID string) error {
	result, err := s.db.Exec(s.q("DELETE FROM api_tokens WHERE id = ? AND user_id = ?"), id, userID)
	if err != nil {
		return fmt.Errorf("delete user api token: %w", err)
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// DeleteUserAPITokenInWorkspace removes a user's API token by ID only when it
// is pinned to workspaceID (BUG-3982): the revoke a workspace-pinned token may
// do. Returns sql.ErrNoRows when no token matches all three, so a token of the
// user's pinned elsewhere or unpinned reads exactly like a missing one.
func (s *Store) DeleteUserAPITokenInWorkspace(id, userID, workspaceID string) error {
	result, err := s.db.Exec(s.q("DELETE FROM api_tokens WHERE id = ? AND user_id = ? AND workspace_id = ?"), id, userID, workspaceID)
	if err != nil {
		return fmt.Errorf("delete user api token in workspace: %w", err)
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// ValidateToken hashes the provided plaintext token, looks it up in the
// database, checks expiry, and updates last_used_at. Returns nil if the
// token is invalid or expired.
func (s *Store) ValidateToken(token string) (*models.APIToken, error) {
	return s.validateToken(token, true)
}

// ValidateTokenForLiveness answers "is this token still valid" WITHOUT touching
// `last_used_at` (BUG-3007).
//
// Two reasons it is a separate door rather than a flag at the call site:
//
//   - COST. The stream-liveness tick runs per connection per ~60s, so at the
//     default 1000-connection admission limit `ValidateToken` would turn a
//     read-only health check into ~16 sustained writes/second, forever, on a
//     table nothing else writes at that rate.
//   - MEANING. `last_used_at` is what an operator reads to decide whether a
//     token is still in use before revoking it. A background liveness probe is
//     not use, and letting it bump the field would make every idle-but-
//     connected token look active — quietly defeating the audit this column
//     exists for.
func (s *Store) ValidateTokenForLiveness(token string) (*models.APIToken, error) {
	return s.validateToken(token, false)
}

// validateToken is the shared read. `touch` controls the `last_used_at` write
// so the two doors above cannot drift in what they consider valid.
func (s *Store) validateToken(token string, touch bool) (*models.APIToken, error) {
	t, err := s.lookupValidTokenQ(s.db, token)
	if err != nil || t == nil {
		return t, err
	}
	// Update last_used_at
	if touch {
		ts := now()
		_, _ = s.db.Exec(s.q("UPDATE api_tokens SET last_used_at = ? WHERE id = ?"), ts, t.ID)
	}
	return t, nil
}

// lookupValidTokenQ resolves a plaintext pad_ key to the token it
// authenticates as, or nil when it authenticates as nothing: no row with its
// hash, a row owned by an app principal, or an expired row. It writes
// nothing. validateToken and RevokeAPITokenByPlaintext share it, so a key
// that could not sign a request cannot be revoked through its plaintext
// either (TASK-3868).
func (s *Store) lookupValidTokenQ(q Queryer, token string) (*models.APIToken, error) {
	tokenHash := hashAPITokenPlaintext(token)

	var t models.APIToken
	var expiresAt, lastUsedAt, userID *string
	var workspaceID *string
	var createdAt, ownerKind string

	err := q.QueryRow(s.q(`
		SELECT t.id, t.workspace_id, t.user_id, t.name, t.prefix, t.scopes, t.expires_at, t.last_used_at, t.created_at,
		       COALESCE(u.kind, 'human')
		FROM api_tokens t
		LEFT JOIN users u ON u.id = t.user_id
		WHERE t.token_hash = ?
	`), tokenHash).Scan(
		&t.ID, &workspaceID, &userID, &t.Name, &t.Prefix, &t.Scopes,
		&expiresAt, &lastUsedAt, &createdAt, &ownerKind,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("validate token: %w", err)
	}
	// A bot's API token, however it came to exist, resolves to nothing
	// (TASK-3392). An install's own credential is a different door.
	if ownerKind == models.UserKindApp {
		return nil, nil
	}

	if workspaceID != nil {
		t.WorkspaceID = *workspaceID
	}
	if userID != nil {
		t.UserID = *userID
	}
	t.CreatedAt = parseTime(createdAt)
	t.ExpiresAt = parseTimePtr(expiresAt)
	t.LastUsedAt = parseTimePtr(lastUsedAt)

	// Check expiry
	if t.ExpiresAt != nil && t.ExpiresAt.Before(parseTime(now())) {
		return nil, nil
	}
	return &t, nil
}

// hashAPITokenPlaintext is the token_hash a plaintext key is stored under.
func hashAPITokenPlaintext(token string) string {
	hash := sha256.Sum256([]byte(token))
	return hex.EncodeToString(hash[:])
}

// RevokeAPITokenByPlaintext deletes the token a plaintext pad_ key
// authenticates as, and returns it (TASK-3868). It answers nil, nil for a key
// that authenticates as nothing (see lookupValidTokenQ) and for a token
// deleted or rotated between the lookup and the delete: the delete names the
// row by id AND the hash that was looked up, so a concurrent rotation, which
// replaces the hash, leaves the rotated token alone. The match is exact, with
// no case folding, because the hash is of the exact bytes.
func (s *Store) RevokeAPITokenByPlaintext(plaintext string) (*models.APIToken, error) {
	t, err := s.lookupValidTokenQ(s.db, plaintext)
	if err != nil || t == nil {
		return nil, err
	}
	res, err := s.db.Exec(s.q("DELETE FROM api_tokens WHERE id = ? AND token_hash = ?"), t.ID, hashAPITokenPlaintext(plaintext))
	if err != nil {
		return nil, fmt.Errorf("revoke api token by plaintext: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("revoke api token by plaintext: %w", err)
	}
	if n == 0 {
		return nil, nil
	}
	return t, nil
}

// getAPIToken retrieves a single API token by ID.
func (s *Store) getAPIToken(id string) (*models.APIToken, error) {
	return s.getAPITokenQ(s.db, id)
}

// getAPITokenQ is getAPIToken on a caller-supplied executor: the mint and the
// rotation read their row back on their OWN transaction, so the write and the
// read-back cannot straddle a deletion (BUG-3405).
func (s *Store) getAPITokenQ(q Queryer, id string) (*models.APIToken, error) {
	var t models.APIToken
	var expiresAt, lastUsedAt, userID, workspaceID *string
	var createdAt string

	err := q.QueryRow(s.q(`
		SELECT id, workspace_id, user_id, name, prefix, scopes, expires_at, last_used_at, created_at
		FROM api_tokens
		WHERE id = ?
	`), id).Scan(
		&t.ID, &workspaceID, &userID, &t.Name, &t.Prefix, &t.Scopes,
		&expiresAt, &lastUsedAt, &createdAt,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get api token: %w", err)
	}

	if workspaceID != nil {
		t.WorkspaceID = *workspaceID
	}
	if userID != nil {
		t.UserID = *userID
	}
	t.CreatedAt = parseTime(createdAt)
	t.ExpiresAt = parseTimePtr(expiresAt)
	t.LastUsedAt = parseTimePtr(lastUsedAt)
	return &t, nil
}

// scanner is an interface satisfied by both *sql.Row and *sql.Rows.
type scanner interface {
	Scan(dest ...interface{}) error
}

// scanAPIToken scans an API token from a row scanner.
func scanAPIToken(s scanner) (*models.APIToken, error) {
	var t models.APIToken
	var expiresAt, lastUsedAt *string
	var createdAt string

	if err := s.Scan(
		&t.ID, &t.WorkspaceID, &t.UserID, &t.Name, &t.Prefix, &t.Scopes,
		&expiresAt, &lastUsedAt, &createdAt,
	); err != nil {
		return nil, fmt.Errorf("scan api token: %w", err)
	}

	t.CreatedAt = parseTime(createdAt)
	t.ExpiresAt = parseTimePtr(expiresAt)
	t.LastUsedAt = parseTimePtr(lastUsedAt)
	return &t, nil
}

// ErrTokenScopesChanged refuses an edit judged against scopes that another
// edit has since replaced. The caller must reload and judge widening again.
var ErrTokenScopesChanged = errors.New("token scopes changed")

// GetUserAPIToken gives foreign, revoked and unknown ids the same result.
// Expiry is deliberately ignored, as it is for token rotation.
func (s *Store) GetUserAPIToken(id, userID string) (*models.APIToken, error) {
	token, err := scanAPIToken(s.db.QueryRow(s.q(`SELECT id,COALESCE(workspace_id, ''),COALESCE(user_id, ''),name,prefix,scopes,expires_at,last_used_at,created_at FROM api_tokens WHERE id=? AND user_id=?`), id, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return token, err
}

// UpdateUserAPIToken compares scopes in the write so a concurrent edit cannot
// make the widening decision stale. Read-back shares the update transaction.
func (s *Store) UpdateUserAPIToken(id, userID string, name, scopes *string, expectScopes string) (*models.APIToken, error) {
	if err := s.refuseAppPrincipalQ(s.db, userID); err != nil {
		return nil, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, fmt.Errorf("update api token: begin: %w", err)
	}
	defer tx.Rollback()
	result, err := tx.Exec(s.q(`UPDATE api_tokens SET name=COALESCE(?,name),scopes=COALESCE(?,scopes) WHERE id=? AND user_id=? AND scopes=?`), name, scopes, id, userID, expectScopes)
	if err != nil {
		return nil, fmt.Errorf("update api token: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n == 0 {
		var owner string
		err := tx.QueryRow(s.q(`SELECT user_id FROM api_tokens WHERE id=? AND user_id=?`), id, userID).Scan(&owner)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, sql.ErrNoRows
		}
		if err != nil {
			return nil, fmt.Errorf("update api token: check owner: %w", err)
		}
		return nil, ErrTokenScopesChanged
	}
	token, err := s.getAPITokenQ(tx, id)
	if err != nil {
		return nil, err
	}
	if token == nil {
		return nil, sql.ErrNoRows
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("update api token: commit: %w", err)
	}
	return token, nil
}
