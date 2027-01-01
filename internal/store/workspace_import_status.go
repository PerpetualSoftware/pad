package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

const (
	// ImportStatusPartial marks a workspace a bundle import left partly built
	// (TASK-896). It is the only status an API answer carries.
	ImportStatusPartial = "partial"

	// importStatusImporting marks a workspace whose bundle import has not
	// ended (BUG-5592). It is internal: reads answer partial rows only. While
	// it stands, created_at is the import's last heartbeat.
	importStatusImporting = "importing"
)

// SetWorkspaceImportPartial records that a workspace was only partly imported,
// with a server-composed note (a fixed category, a fixed detail and a
// correlation id; never request bytes or driver text). Re-marking replaces it.
func (s *Store) SetWorkspaceImportPartial(workspaceID, note string) error {
	if s.dialect.Driver() == DriverPostgres {
		_, err := s.db.Exec(s.q(`
			INSERT INTO workspace_import_status (workspace_id, status, note, created_at)
			VALUES (?, ?, ?, ?)
			ON CONFLICT (workspace_id) DO UPDATE SET status = EXCLUDED.status, note = EXCLUDED.note, created_at = EXCLUDED.created_at`),
			workspaceID, ImportStatusPartial, note, now())
		return err
	}
	_, err := s.db.Exec(`
		INSERT INTO workspace_import_status (workspace_id, status, note, created_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT (workspace_id) DO UPDATE SET status = excluded.status, note = excluded.note, created_at = excluded.created_at`,
		workspaceID, ImportStatusPartial, note, now())
	return err
}

// GetWorkspaceImportStatus answers the workspace's partial-import marker, or
// nil when it has none (the normal case).
func (s *Store) GetWorkspaceImportStatus(workspaceID string) (*models.WorkspaceImportStatus, error) {
	var st models.WorkspaceImportStatus
	err := s.db.QueryRow(s.q(`SELECT status, note FROM workspace_import_status WHERE workspace_id = ? AND status = ?`), workspaceID, ImportStatusPartial).
		Scan(&st.Status, &st.Note)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &st, nil
}

// ListWorkspaceImportStatuses answers the partial-import markers for a set of workspaces,
// keyed by workspace id, in one query.
func (s *Store) ListWorkspaceImportStatuses(workspaceIDs []string) (map[string]models.WorkspaceImportStatus, error) {
	out := map[string]models.WorkspaceImportStatus{}
	if len(workspaceIDs) == 0 {
		return out, nil
	}
	args := make([]any, len(workspaceIDs), len(workspaceIDs)+1)
	ph := make([]byte, 0, len(workspaceIDs)*2)
	for i, id := range workspaceIDs {
		args[i] = id
		if i > 0 {
			ph = append(ph, ',')
		}
		ph = append(ph, '?')
	}
	args = append(args, ImportStatusPartial)
	rows, err := s.db.Query(s.q(`SELECT workspace_id, status, note FROM workspace_import_status WHERE workspace_id IN (`+string(ph)+`) AND status = ?`), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var st models.WorkspaceImportStatus
		if err := rows.Scan(&id, &st.Status, &st.Note); err != nil {
			return nil, err
		}
		out[id] = st
	}
	return out, rows.Err()
}

// ClearWorkspaceImportStatus removes the partial marker (the owner kept the
// workspace). Clearing an absent marker is not an error.
func (s *Store) ClearWorkspaceImportStatus(workspaceID string) error {
	_, err := s.db.Exec(s.q(`DELETE FROM workspace_import_status WHERE workspace_id = ? AND status = ?`), workspaceID, ImportStatusPartial)
	return err
}

// markWorkspaceImportingTx records, in the import's own transaction, that the
// workspace exists but its import has not ended.
func (s *Store) markWorkspaceImportingTx(tx *sql.Tx, workspaceID string) error {
	_, err := tx.Exec(s.q(`INSERT INTO workspace_import_status (workspace_id, status, note, created_at) VALUES (?, ?, '', ?)`),
		workspaceID, importStatusImporting, now())
	return err
}

// TouchWorkspaceImport is a running import's heartbeat. It never creates a row
// and never changes a partial one, so a late beat is harmless.
func (s *Store) TouchWorkspaceImport(ctx context.Context, workspaceID string) error {
	_, err := s.db.ExecContext(ctx, s.q(`UPDATE workspace_import_status SET created_at = ? WHERE workspace_id = ? AND status = ?`),
		now(), workspaceID, importStatusImporting)
	return err
}

// FinishWorkspaceImport removes the importing row of an import that completed.
func (s *Store) FinishWorkspaceImport(workspaceID string) error {
	_, err := s.db.Exec(s.q(`DELETE FROM workspace_import_status WHERE workspace_id = ? AND status = ?`), workspaceID, importStatusImporting)
	return err
}

// ListDeadImports answers the workspaces whose import has not ended and has
// not beaten since cutoff. The comparison is on text: now() writes fixed-width
// UTC, so text order is time order.
func (s *Store) ListDeadImports(cutoff time.Time) ([]string, error) {
	rows, err := s.db.Query(s.q(`SELECT workspace_id FROM workspace_import_status WHERE status = ? AND created_at < ? ORDER BY created_at, workspace_id`),
		importStatusImporting, cutoff.UTC().Format(time.RFC3339))
	if err != nil {
		return nil, fmt.Errorf("list dead imports: %w", err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("list dead imports: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// DeadImportRecovery is what RecoverDeadImport did.
type DeadImportRecovery struct {
	// Claimed is false when the import ended, beat again or was recovered by
	// another server; nothing was written then.
	Claimed bool
	// OwnerID is the workspace's owner_id, "" when it has none.
	OwnerID string
	// Attached is true when this call made OwnerID the owner member.
	Attached bool
	// Reason says why nobody was attached, as fixed text for the log.
	Reason string
}

// RecoverDeadImport marks a dead import partial with note and, when the
// workspace is live and has no members, makes its importer (owner_id) the
// owner. A claimed row commits as partial even when nobody is attached, so it
// is not tried again.
//
// Lock order on Postgres: the status row, then the workspace, then the member
// insert's key-share locks. The purge takes the status row before the
// workspace too, and no other writer of members, workspaces or users touches
// the status row. The users row is only read: account deletion locks it before
// its workspaces, so a share lock on it here could deadlock.
func (s *Store) RecoverDeadImport(workspaceID string, cutoff time.Time, note string) (DeadImportRecovery, error) {
	var out DeadImportRecovery
	tx, err := s.db.Begin()
	if err != nil {
		return out, fmt.Errorf("recover import: %w", err)
	}
	defer tx.Rollback()

	// The claim: of two servers, or a server and a late heartbeat, one wins.
	res, err := tx.Exec(s.q(`UPDATE workspace_import_status SET status = ?, note = ?, created_at = ?
		WHERE workspace_id = ? AND status = ? AND created_at < ?`),
		ImportStatusPartial, note, now(), workspaceID, importStatusImporting, cutoff.UTC().Format(time.RFC3339))
	if err != nil {
		return out, fmt.Errorf("recover import: claim: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return out, fmt.Errorf("recover import: claim: %w", err)
	}
	if n != 1 {
		return out, nil
	}

	ownerID, attached, reason, err := s.attachImporterTx(tx, workspaceID)
	if err != nil {
		return out, fmt.Errorf("recover import: %w", err)
	}
	if err := s.commitWorkspaceMemberTx(tx); err != nil {
		return out, fmt.Errorf("recover import: commit: %w", err)
	}
	return DeadImportRecovery{Claimed: true, OwnerID: ownerID, Attached: attached, Reason: reason}, nil
}

// attachImporterTx makes the importer the owner of a live workspace nobody is
// a member of, or says why it did not.
func (s *Store) attachImporterTx(tx *sql.Tx, workspaceID string) (ownerID string, attached bool, reason string, err error) {
	// Share-locked so the workspace cannot be deleted under the insert below.
	live := `SELECT COALESCE(owner_id, '') FROM workspaces WHERE id = ? AND deleted_at IS NULL`
	if s.dialect.Driver() == DriverPostgres {
		live += ` FOR SHARE`
	}
	switch err := tx.QueryRow(s.q(live), workspaceID).Scan(&ownerID); {
	case errors.Is(err, sql.ErrNoRows):
		return "", false, "the workspace is deleted", nil
	case err != nil:
		return "", false, "", fmt.Errorf("read workspace: %w", err)
	}

	var members int
	if err := tx.QueryRow(s.q(`SELECT COUNT(*) FROM workspace_members WHERE workspace_id = ?`), workspaceID).Scan(&members); err != nil {
		return "", false, "", fmt.Errorf("count members: %w", err)
	}
	if members > 0 {
		return ownerID, false, "the workspace already has members", nil
	}

	var kind, disabledAt string
	switch err := tx.QueryRow(s.q(`SELECT kind, COALESCE(disabled_at, '') FROM users WHERE id = ?`), ownerID).Scan(&kind, &disabledAt); {
	case errors.Is(err, sql.ErrNoRows):
		return ownerID, false, "the importer no longer exists", nil
	case err != nil:
		return "", false, "", fmt.Errorf("read importer: %w", err)
	case kind != models.UserKindHuman:
		return ownerID, false, "the importer is not a person", nil
	case disabledAt != "":
		return ownerID, false, "the importer is disabled", nil
	}

	// existingOK: an import that is still alive elsewhere may be writing the
	// same row.
	added, _, err := s.addWorkspaceMemberTx(tx, workspaceID, ownerID, "owner", mintOptions{}, true)
	if err != nil {
		return "", false, "", err
	}
	if !added {
		return ownerID, false, "the importer is already a member", nil
	}
	return ownerID, true, "", nil
}
