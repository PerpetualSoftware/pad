package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/textguard"
)

// ExecQueryer is an executor that supports both queries and exec statements
// (*sql.DB and *sql.Tx both implement it).
type ExecQueryer interface {
	Queryer
	Exec(query string, args ...any) (sql.Result, error)
}

// MaxSupportGrantNoteRunes is the maximum allowed rune length of a support
// access grant note after trimming and stripping control characters.
const MaxSupportGrantNoteRunes = 500

// Support access store errors.
var (
	ErrSupportGrantOpen        = errors.New("support access grant already open")
	ErrSupportGrantNotOwner    = errors.New("only a workspace owner can manage support access")
	ErrSupportGrantNotOpen     = errors.New("support access grant is not open")
	ErrSupportGrantNoteInvalid = errors.New("support access note is invalid")
)

// CleanSupportGrantNote validates and normalizes a support grant note:
// rejects NUL bytes, turns each run of control or whitespace characters into
// one space, trims leading and trailing spaces, and rejects notes longer than
// MaxSupportGrantNoteRunes runes.
func CleanSupportGrantNote(raw string) (string, error) {
	if textguard.ContainsNUL(raw) {
		return "", ErrSupportGrantNoteInvalid
	}
	var b strings.Builder
	b.Grow(len(raw))
	inSep := true // suppress leading spaces
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			inSep = true
			continue
		}
		if inSep && b.Len() > 0 {
			b.WriteByte(' ')
		}
		inSep = false
		b.WriteRune(r)
	}
	cleaned := b.String()
	if utf8.RuneCountInString(cleaned) > MaxSupportGrantNoteRunes {
		return "", ErrSupportGrantNoteInvalid
	}
	return cleaned, nil
}

func supportAuditMeta(fields map[string]string) string {
	b, err := json.Marshal(fields)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func formatSupportDuration(d time.Duration) string {
	switch d {
	case time.Hour:
		return "1h"
	case 24 * time.Hour:
		return "24h"
	case 3 * 24 * time.Hour:
		return "3d"
	case 7 * 24 * time.Hour:
		return "7d"
	default:
		return d.String()
	}
}

func (s *Store) writeSupportAuditQ(tx ExecQueryer, act models.Activity) error {
	if s.supportAuditFault != nil {
		if err := s.supportAuditFault(act.Action); err != nil {
			return err
		}
	}
	_, err := s.createActivityQ(tx, act)
	return err
}

// supportHourBucket formats now in UTC truncated to the hour as fixed-width text.
func supportHourBucket(now time.Time) string {
	return now.UTC().Truncate(time.Hour).Format("2006-01-02T15:00:00Z")
}

func parseSupportTime(raw string) time.Time {
	if t, err := time.Parse(decisionTimeFormat, raw); err == nil {
		return t.UTC()
	}
	return parseTime(raw)
}

// SupportViewQ is the single rule deciding whether a caller holds a support
// view on workspaceID at now. It returns nil unless user is non-nil, has
// platform role "admin", is not disabled, is not an app principal, is not
// bearer-authenticated, is NOT a member of workspaceID, and an open unexpired
// support grant exists on the live workspace. Callers must fail closed on any
// returned error.
func (s *Store) SupportViewQ(q Queryer, workspaceID string, user *models.User, isBearer bool, now time.Time) (*models.SupportAccessGrant, error) {
	if user == nil || user.Role != "admin" || user.IsDisabled() || user.IsApp() || isBearer {
		return nil, nil
	}
	member, err := s.GetWorkspaceMemberQ(q, workspaceID, user.ID)
	if err != nil {
		return nil, err
	}
	if member != nil {
		// Membership wins: when the admin is a member, the support grant is ignored.
		return nil, nil
	}
	return s.OpenSupportGrantQ(q, workspaceID, now)
}

// OpenSupportGrantQ returns the open, unexpired support grant for a live
// workspace at now, or nil if none exists. It always compares expires_at with
// now and never relies on the expiry sweep.
func (s *Store) OpenSupportGrantQ(q Queryer, workspaceID string, now time.Time) (*models.SupportAccessGrant, error) {
	nowStr := decisionTime(now)
	var g models.SupportAccessGrant
	var createdAt, expiresAt string
	err := q.QueryRow(s.q(`
		SELECT g.id, g.workspace_id, COALESCE(g.granted_by, ''), COALESCE(gu.name, ''), g.note, g.created_at, g.expires_at
		FROM support_access_grants g
		JOIN workspaces w ON w.id = g.workspace_id AND w.deleted_at IS NULL
		LEFT JOIN users gu ON gu.id = g.granted_by
		WHERE g.workspace_id = ? AND g.ended_at IS NULL AND g.expires_at > ?`),
		workspaceID, nowStr,
	).Scan(&g.ID, &g.WorkspaceID, &g.GrantedBy, &g.GrantedByName, &g.Note, &createdAt, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open support grant: %w", err)
	}
	g.CreatedAt = parseSupportTime(createdAt)
	g.ExpiresAt = parseSupportTime(expiresAt)
	return &g, nil
}

// CreateSupportGrant opens a new support access grant for workspaceID in one
// transaction, writing the companion audit rows in the same transaction.
func (s *Store) CreateSupportGrant(workspaceID, ownerID, note string, duration time.Duration, now time.Time) (*models.SupportAccessGrant, *models.SupportAccessGrant, error) {
	return s.CreateSupportGrantWithAudit(workspaceID, ownerID, note, formatSupportDuration(duration), duration, "", "", now)
}

// CreateSupportGrantWithAudit opens a new support access grant for workspaceID
// in one transaction. It re-verifies inside the transaction that ownerID is an
// owner member of the live workspace, expires any unswept open grant already
// past expires_at (writing its support_access.expired audit row in the same
// transaction), inserts the new grant, and writes its support_access.granted
// audit row in the same transaction. If any audit row cannot be written, the
// transaction rolls back and the grant change does not happen. If an unexpired
// grant is already open — including under concurrent creates — it returns
// ErrSupportGrantOpen.
func (s *Store) CreateSupportGrantWithAudit(workspaceID, ownerID, note, durationLabel string, duration time.Duration, ipAddress, userAgent string, now time.Time) (*models.SupportAccessGrant, *models.SupportAccessGrant, error) {
	cleanedNote, err := CleanSupportGrantNote(note)
	if err != nil {
		return nil, nil, err
	}
	if duration <= 0 {
		return nil, nil, fmt.Errorf("create support grant: duration must be positive")
	}
	if durationLabel == "" {
		durationLabel = formatSupportDuration(duration)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, nil, fmt.Errorf("create support grant: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Re-verify live workspace and owner membership inside the transaction.
	wsQuery := `SELECT id FROM workspaces WHERE id = ? AND deleted_at IS NULL`
	if s.dialect.Driver() == DriverPostgres {
		wsQuery += ` FOR SHARE`
	}
	var liveWSID string
	if err := tx.QueryRow(s.q(wsQuery), workspaceID).Scan(&liveWSID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, ErrSupportGrantNotOwner
		}
		return nil, nil, fmt.Errorf("create support grant: check workspace: %w", err)
	}

	memberQuery := `SELECT role FROM workspace_members WHERE workspace_id = ? AND user_id = ?`
	if s.dialect.Driver() == DriverPostgres {
		memberQuery += ` FOR SHARE`
	}
	var memberRole string
	if err := tx.QueryRow(s.q(memberQuery), workspaceID, ownerID).Scan(&memberRole); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, ErrSupportGrantNotOwner
		}
		return nil, nil, fmt.Errorf("create support grant: check owner: %w", err)
	}
	if memberRole != "owner" {
		return nil, nil, ErrSupportGrantNotOwner
	}

	nowUTC := now.UTC()
	nowStr := decisionTime(nowUTC)

	// Check for an existing open row. Lock it on Postgres so concurrent creates
	// cannot both report expiring the same row.
	openQuery := `
		SELECT id, workspace_id, COALESCE(granted_by, ''), note, created_at, expires_at
		FROM support_access_grants
		WHERE workspace_id = ? AND ended_at IS NULL`
	if s.dialect.Driver() == DriverPostgres {
		openQuery += ` FOR UPDATE`
	}
	var prior models.SupportAccessGrant
	var priorCreated, priorExpires string
	var expiredPrior *models.SupportAccessGrant
	err = tx.QueryRow(s.q(openQuery), workspaceID).Scan(
		&prior.ID, &prior.WorkspaceID, &prior.GrantedBy, &prior.Note, &priorCreated, &priorExpires,
	)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, nil, fmt.Errorf("create support grant: check existing: %w", err)
	}
	if err == nil {
		if priorExpires > nowStr {
			return nil, nil, ErrSupportGrantOpen
		}
		res, uerr := tx.Exec(s.q(`
			UPDATE support_access_grants
			SET ended_at = ?, end_reason = ?
			WHERE id = ? AND ended_at IS NULL`),
			nowStr, models.SupportAccessEndExpired, prior.ID,
		)
		if uerr != nil {
			return nil, nil, fmt.Errorf("create support grant: expire prior: %w", uerr)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			prior.CreatedAt = parseSupportTime(priorCreated)
			prior.ExpiresAt = parseSupportTime(priorExpires)
			ended := nowUTC
			reason := models.SupportAccessEndExpired
			prior.EndedAt = &ended
			prior.EndReason = &reason
			expiredPrior = &prior
			if aerr := s.writeSupportAuditQ(tx, models.Activity{
				WorkspaceID: prior.WorkspaceID,
				Action:      models.ActionSupportAccessExpired,
				Actor:       "system",
				Source:      "system",
				Metadata:    supportAuditMeta(map[string]string{"grant_id": prior.ID}),
			}); aerr != nil {
				return nil, nil, fmt.Errorf("create support grant: audit expired prior: %w", aerr)
			}
		}
	}

	expiresUTC := nowUTC.Add(duration)
	created := &models.SupportAccessGrant{
		ID:          newID(),
		WorkspaceID: workspaceID,
		GrantedBy:   ownerID,
		Note:        cleanedNote,
		CreatedAt:   nowUTC,
		ExpiresAt:   expiresUTC,
	}
	if _, err := tx.Exec(s.q(`
		INSERT INTO support_access_grants (id, workspace_id, granted_by, note, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?)`),
		created.ID, created.WorkspaceID, created.GrantedBy, created.Note,
		decisionTime(created.CreatedAt), decisionTime(created.ExpiresAt),
	); err != nil {
		if isUniqueViolation(err) {
			return nil, nil, ErrSupportGrantOpen
		}
		return nil, nil, fmt.Errorf("create support grant: insert: %w", err)
	}

	if aerr := s.writeSupportAuditQ(tx, models.Activity{
		WorkspaceID: workspaceID,
		Action:      models.ActionSupportAccessGranted,
		Actor:       "user",
		Source:      "web",
		UserID:      ownerID,
		IPAddress:   ipAddress,
		UserAgent:   userAgent,
		Metadata: supportAuditMeta(map[string]string{
			"grant_id":   created.ID,
			"duration":   durationLabel,
			"expires_at": created.ExpiresAt.UTC().Format(time.RFC3339),
		}),
	}); aerr != nil {
		return nil, nil, fmt.Errorf("create support grant: audit granted: %w", aerr)
	}

	var granterName string
	if err := tx.QueryRow(s.q(`SELECT COALESCE(name, '') FROM users WHERE id = ?`), ownerID).Scan(&granterName); err == nil {
		created.GrantedByName = granterName
	}

	if err := tx.Commit(); err != nil {
		if isUniqueViolation(err) {
			return nil, nil, ErrSupportGrantOpen
		}
		return nil, nil, fmt.Errorf("create support grant: commit: %w", err)
	}
	return created, expiredPrior, nil
}

// EndSupportGrant ends the currently open, unexpired support grant for
// workspaceID with end_reason = 'revoked' and writes its audit row in the same
// transaction.
func (s *Store) EndSupportGrant(workspaceID, userID string, now time.Time) (*models.SupportAccessGrant, bool, error) {
	return s.EndSupportGrantWithAudit(workspaceID, userID, "", "", now)
}

// EndSupportGrantWithAudit ends the currently open, unexpired support grant
// for workspaceID with end_reason = 'revoked' and writes the companion
// support_access.revoked audit row in the same transaction. If the audit row
// cannot be written, the grant stays open. It returns the ended grant and true
// if a row was ended, or (nil, false, nil) if none was open.
func (s *Store) EndSupportGrantWithAudit(workspaceID, userID, ipAddress, userAgent string, now time.Time) (*models.SupportAccessGrant, bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, false, fmt.Errorf("end support grant: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	nowUTC := now.UTC()
	nowStr := decisionTime(nowUTC)
	var g models.SupportAccessGrant
	var createdAt, expiresAt, endedAt, endReason string
	err = tx.QueryRow(s.q(`
		UPDATE support_access_grants
		SET ended_at = ?, ended_by = ?, end_reason = ?
		WHERE workspace_id = ? AND ended_at IS NULL AND expires_at > ?
		RETURNING id, workspace_id, COALESCE(granted_by, ''), note, created_at, expires_at, ended_at, COALESCE(ended_by, ''), end_reason`),
		nowStr, nilIfEmpty(userID), models.SupportAccessEndRevoked, workspaceID, nowStr,
	).Scan(&g.ID, &g.WorkspaceID, &g.GrantedBy, &g.Note, &createdAt, &expiresAt, &endedAt, &g.EndedBy, &endReason)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("end support grant: %w", err)
	}

	if aerr := s.writeSupportAuditQ(tx, models.Activity{
		WorkspaceID: workspaceID,
		Action:      models.ActionSupportAccessRevoked,
		Actor:       "user",
		Source:      "web",
		UserID:      userID,
		IPAddress:   ipAddress,
		UserAgent:   userAgent,
		Metadata:    supportAuditMeta(map[string]string{"grant_id": g.ID}),
	}); aerr != nil {
		return nil, false, fmt.Errorf("end support grant: audit revoked: %w", aerr)
	}

	if err := tx.Commit(); err != nil {
		return nil, false, fmt.Errorf("end support grant: commit: %w", err)
	}

	g.CreatedAt = parseSupportTime(createdAt)
	g.ExpiresAt = parseSupportTime(expiresAt)
	e := parseSupportTime(endedAt)
	g.EndedAt = &e
	g.EndReason = &endReason
	return &g, true, nil
}

// ExpireSupportGrants ends all open support grants whose expires_at is at or
// before now and writes their support_access.expired audit rows in the same
// transaction. If any audit write fails, the transaction rolls back and no
// grant is ended. Returning the rows updated by this transaction ensures
// concurrent server instances never report the same row twice.
func (s *Store) ExpireSupportGrants(now time.Time) ([]models.SupportAccessGrant, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, fmt.Errorf("expire support grants: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	nowStr := decisionTime(now)
	rows, err := tx.Query(s.q(`
		UPDATE support_access_grants
		SET ended_at = ?, end_reason = ?
		WHERE ended_at IS NULL AND expires_at <= ?
		RETURNING id, workspace_id, COALESCE(granted_by, ''), note, created_at, expires_at, ended_at, end_reason`),
		nowStr, models.SupportAccessEndExpired, nowStr,
	)
	if err != nil {
		return nil, fmt.Errorf("expire support grants: %w", err)
	}

	var out []models.SupportAccessGrant
	for rows.Next() {
		var g models.SupportAccessGrant
		var createdAt, expiresAt, endedAt, endReason string
		if err := rows.Scan(&g.ID, &g.WorkspaceID, &g.GrantedBy, &g.Note, &createdAt, &expiresAt, &endedAt, &endReason); err != nil {
			rows.Close()
			return nil, fmt.Errorf("expire support grants: scan: %w", err)
		}
		g.CreatedAt = parseSupportTime(createdAt)
		g.ExpiresAt = parseSupportTime(expiresAt)
		e := parseSupportTime(endedAt)
		g.EndedAt = &e
		r := endReason
		g.EndReason = &r
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("expire support grants: rows: %w", err)
	}
	rows.Close()

	for _, g := range out {
		if aerr := s.writeSupportAuditQ(tx, models.Activity{
			WorkspaceID: g.WorkspaceID,
			Action:      models.ActionSupportAccessExpired,
			Actor:       "system",
			Source:      "system",
			Metadata:    supportAuditMeta(map[string]string{"grant_id": g.ID}),
		}); aerr != nil {
			return nil, fmt.Errorf("expire support grants: audit expired: %w", aerr)
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("expire support grants: commit: %w", err)
	}
	return out, nil
}

// RecordSupportUseQ records a deduplicated hourly support-access use for an
// open, unexpired grant. It writes nothing and returns ErrSupportGrantNotOpen
// if the grant is no longer open or its workspace is not live. On duplicate
// (grant_id, admin_id, kind, object_id, hour) it does nothing and returns
// (false, nil).
func (s *Store) RecordSupportUseQ(q ExecQueryer, grantID, adminID, kind, objectID string, now time.Time) (bool, error) {
	nowStr := decisionTime(now)
	checkQuery := `
		SELECT g.id
		FROM support_access_grants g
		JOIN workspaces w ON w.id = g.workspace_id AND w.deleted_at IS NULL
		WHERE g.id = ? AND g.ended_at IS NULL AND g.expires_at > ?`
	if s.dialect.Driver() == DriverPostgres {
		checkQuery += ` FOR SHARE OF g`
	}
	var openID string
	if err := q.QueryRow(s.q(checkQuery), grantID, nowStr).Scan(&openID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, ErrSupportGrantNotOpen
		}
		return false, fmt.Errorf("record support use: check grant: %w", err)
	}

	res, err := q.Exec(s.q(`
		INSERT INTO support_access_uses (id, grant_id, admin_id, kind, object_id, hour, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (grant_id, admin_id, kind, object_id, hour) DO NOTHING`),
		newID(), grantID, adminID, kind, objectID, supportHourBucket(now), nowStr,
	)
	if err != nil {
		return false, fmt.Errorf("record support use: insert: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("record support use: rows affected: %w", err)
	}
	return n > 0, nil
}

// RecordSupportUseWithAudit records a support use and, when a new use row was
// inserted, writes the matching support_access.used activity row in the same
// transaction.
func (s *Store) RecordSupportUseWithAudit(grantID, workspaceID, adminID, kind, objectID, metadata, ipAddress, userAgent string, now time.Time) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, fmt.Errorf("record support use audit: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	written, err := s.RecordSupportUseQ(tx, grantID, adminID, kind, objectID, now)
	if err != nil {
		return false, err
	}
	if written {
		if _, err := s.createActivityQ(tx, models.Activity{
			WorkspaceID: workspaceID,
			Action:      models.ActionSupportAccessUsed,
			Actor:       "user",
			Source:      "web",
			Metadata:    metadata,
			UserID:      adminID,
			IPAddress:   ipAddress,
			UserAgent:   userAgent,
		}); err != nil {
			return false, fmt.Errorf("record support use audit: write activity: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("record support use audit: commit: %w", err)
	}
	return written, nil
}

// ListWorkspaceSupportAccess returns the workspace's currently open unexpired
// grant (or nil), its newest 50 ended/expired grants, and up to 200 newest-first
// uses for each returned grant.
func (s *Store) ListWorkspaceSupportAccess(workspaceID string, now time.Time) (*models.SupportAccessGrant, []models.SupportAccessGrant, map[string][]models.SupportAccessUse, error) {
	open, err := s.OpenSupportGrantQ(s.db, workspaceID, now)
	if err != nil {
		return nil, nil, nil, err
	}

	nowStr := decisionTime(now)
	rows, err := s.db.Query(s.q(`
		SELECT g.id, g.workspace_id, COALESCE(g.granted_by, ''), COALESCE(gu.name, ''),
		       g.note, g.created_at, g.expires_at,
		       COALESCE(g.ended_at, ''), COALESCE(g.ended_by, ''), COALESCE(eu.name, ''), COALESCE(g.end_reason, '')
		FROM support_access_grants g
		LEFT JOIN users gu ON gu.id = g.granted_by
		LEFT JOIN users eu ON eu.id = g.ended_by
		WHERE g.workspace_id = ? AND (g.ended_at IS NOT NULL OR g.expires_at <= ?)
		ORDER BY g.created_at DESC, g.id DESC
		LIMIT 50`),
		workspaceID, nowStr,
	)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("list workspace support access history: %w", err)
	}
	defer rows.Close()

	history := make([]models.SupportAccessGrant, 0)
	for rows.Next() {
		var g models.SupportAccessGrant
		var createdAt, expiresAt, endedAt, endReason string
		if err := rows.Scan(
			&g.ID, &g.WorkspaceID, &g.GrantedBy, &g.GrantedByName,
			&g.Note, &createdAt, &expiresAt,
			&endedAt, &g.EndedBy, &g.EndedByName, &endReason,
		); err != nil {
			return nil, nil, nil, fmt.Errorf("list workspace support access history: scan: %w", err)
		}
		g.CreatedAt = parseSupportTime(createdAt)
		g.ExpiresAt = parseSupportTime(expiresAt)
		if endedAt != "" {
			t := parseSupportTime(endedAt)
			g.EndedAt = &t
			if endReason != "" {
				r := endReason
				g.EndReason = &r
			}
		} else {
			// Unswept expired grant: present as expired at expires_at.
			t := g.ExpiresAt
			g.EndedAt = &t
			r := models.SupportAccessEndExpired
			g.EndReason = &r
		}
		history = append(history, g)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, nil, fmt.Errorf("list workspace support access history: rows: %w", err)
	}

	usesByGrant := make(map[string][]models.SupportAccessUse)
	loadUses := func(grant *models.SupportAccessGrant) error {
		uses, total, uerr := s.listSupportGrantUses(grant.ID, 200)
		if uerr != nil {
			return uerr
		}
		grant.UseCount = total
		usesByGrant[grant.ID] = uses
		return nil
	}
	if open != nil {
		if err := loadUses(open); err != nil {
			return nil, nil, nil, err
		}
	}
	for i := range history {
		if err := loadUses(&history[i]); err != nil {
			return nil, nil, nil, err
		}
	}

	return open, history, usesByGrant, nil
}

func (s *Store) listSupportGrantUses(grantID string, limit int) ([]models.SupportAccessUse, int, error) {
	var total int
	if err := s.db.QueryRow(s.q(`SELECT COUNT(*) FROM support_access_uses WHERE grant_id = ?`), grantID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count support grant uses: %w", err)
	}
	rows, err := s.db.Query(s.q(`
		SELECT u.id, u.grant_id, COALESCE(u.admin_id, ''), COALESCE(au.name, ''),
		       u.kind, u.object_id, u.hour, u.created_at
		FROM support_access_uses u
		LEFT JOIN users au ON au.id = u.admin_id
		WHERE u.grant_id = ?
		ORDER BY u.created_at DESC, u.id DESC
		LIMIT ?`),
		grantID, limit,
	)
	if err != nil {
		return nil, 0, fmt.Errorf("list support grant uses: %w", err)
	}
	defer rows.Close()

	out := make([]models.SupportAccessUse, 0)
	for rows.Next() {
		var u models.SupportAccessUse
		var createdAt string
		if err := rows.Scan(&u.ID, &u.GrantID, &u.AdminID, &u.AdminName, &u.Kind, &u.ObjectID, &u.Hour, &createdAt); err != nil {
			return nil, 0, fmt.Errorf("list support grant uses: scan: %w", err)
		}
		u.CreatedAt = parseSupportTime(createdAt)
		out = append(out, u)
	}
	return out, total, rows.Err()
}

// ListOpenSupportGrants returns every currently open, unexpired support grant
// across live workspaces for the platform admin overview.
func (s *Store) ListOpenSupportGrants(now time.Time) ([]models.AdminOpenSupportGrant, error) {
	nowStr := decisionTime(now)
	rows, err := s.db.Query(s.q(`
		SELECT g.id, g.workspace_id, w.name, w.slug, COALESCE(ou.username, ''),
		       COALESCE(gu.name, ''), g.note, g.created_at, g.expires_at
		FROM support_access_grants g
		JOIN workspaces w ON w.id = g.workspace_id AND w.deleted_at IS NULL
		LEFT JOIN users ou ON ou.id = w.owner_id
		LEFT JOIN users gu ON gu.id = g.granted_by
		WHERE g.ended_at IS NULL AND g.expires_at > ?
		ORDER BY g.created_at DESC, g.id DESC`),
		nowStr,
	)
	if err != nil {
		return nil, fmt.Errorf("list open support grants: %w", err)
	}
	defer rows.Close()

	out := make([]models.AdminOpenSupportGrant, 0)
	for rows.Next() {
		var g models.AdminOpenSupportGrant
		var createdAt, expiresAt string
		if err := rows.Scan(
			&g.ID, &g.WorkspaceID, &g.WorkspaceName, &g.WorkspaceSlug,
			&g.OwnerUsername, &g.GrantedByName, &g.Note, &createdAt, &expiresAt,
		); err != nil {
			return nil, fmt.Errorf("list open support grants: scan: %w", err)
		}
		g.CreatedAt = parseSupportTime(createdAt)
		g.ExpiresAt = parseSupportTime(expiresAt)
		out = append(out, g)
	}
	return out, rows.Err()
}
