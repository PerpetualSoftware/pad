package store

import (
	"database/sql"
	"fmt"
	"time"
)

// A deleted attachment leaves the live total at once, but its bytes stay on
// disk until the orphan GC's grace has passed. The storage limit alone would
// therefore let upload, delete, upload hold any amount of disk, so a write of
// new files is also refused when live bytes, recently deleted bytes and new
// bytes together pass the limit plus an allowance (TASK-3631). A deleted file
// counts for one grace from its upload, not from its deletion.

// DefaultAttachmentGrace is how long a deleted attachment's bytes stay on disk
// before the orphan GC reclaims them, unless the server configures another
// grace.
const DefaultAttachmentGrace = 30 * 24 * time.Hour

// minRecentDeletesAllowance is the least that recently deleted files may use
// on top of the limit. An unclaimed account does not get it.
const minRecentDeletesAllowance int64 = 500 << 20

// SetAttachmentGrace tells the store the orphan GC's effective grace. Zero or
// negative restores the default. Safe to call while requests are in flight.
func (s *Store) SetAttachmentGrace(grace time.Duration) {
	s.attachmentGrace.Store(int64(max(grace, 0)))
}

// AttachmentGrace is the grace set by SetAttachmentGrace, or the default.
func (s *Store) AttachmentGrace() time.Duration {
	if grace := s.attachmentGrace.Load(); grace > 0 {
		return time.Duration(grace)
	}
	return DefaultAttachmentGrace
}

// newFile is an original (parent_id NULL) about to be inserted.
type newFile struct {
	hash string
	size int64
}

// storagePool is the set of attachments a storage limit covers: one workspace,
// or every workspace the owner owns, soft-deleted ones included.
type storagePool struct {
	scope       string
	workspaceID string
	ownerID     string
}

// where is the pool's condition on an attachments alias, and its argument.
func (p storagePool) where(alias string) (string, any) {
	if p.scope == StorageScopeAccount {
		return alias + `.workspace_id IN (SELECT id FROM workspaces WHERE owner_id = ?)`, p.ownerID
	}
	return alias + `.workspace_id = ?`, p.workspaceID
}

// checkStorageLimitForNewFilesTx is checkStorageLimitTx for a caller that
// writes new files: the live limit first, over every added byte, then the
// bound on recently deleted files. originals are the new originals among the
// added rows; thumbnails count against the live limit only.
func (s *Store) checkStorageLimitForNewFilesTx(tx *sql.Tx, lock storageLimitLock, adding int64, originals []newFile) error {
	info, owner, err := s.checkLiveStorageTx(tx, lock, adding)
	if err != nil {
		return err
	}
	if info.LimitBytes < 0 || owner == nil {
		return nil
	}
	pool := storagePool{scope: info.Scope, workspaceID: lock.workspaceID, ownerID: owner.ID}
	added, err := s.newStorageBytesTx(tx, pool, originals)
	if err != nil || added == 0 {
		return err
	}
	allowance := info.LimitBytes
	if !owner.IsUnclaimed() {
		allowance = max(allowance, minRecentDeletesAllowance)
	}
	// What recently deleted files may use. The live check passed, so this is
	// never negative.
	room := allowance + (info.LimitBytes - info.UsedBytes - added)

	now := time.Now()
	if !s.storageNow.IsZero() {
		now = s.storageNow
	}
	grace := s.AttachmentGrace()
	since := now.Add(-grace).UTC().Format(time.RFC3339)
	query, args := recentDeletesSQL(pool, since)
	var deleted int64
	if err := tx.QueryRow(s.q(`SELECT COALESCE(SUM(size_bytes), 0) FROM (`+query+`) t`), args...).Scan(&deleted); err != nil {
		return fmt.Errorf("recently deleted storage: %w", err)
	}
	if deleted <= room {
		return nil
	}
	deleted, freeAt, err := s.recentDeletesReleaseTx(tx, pool, since, room)
	if err != nil || deleted <= room {
		return err
	}
	res := storageLimitResult(info, owner, adding)
	res.RecentlyDeletedBytes = deleted
	res.AvailableAt = freeAt.Add(grace)
	return &PlanLimitError{Result: res}
}

// newStorageBytesTx is how many bytes files would add to the pool's disk use:
// each content hash once, and none for a hash any row of the pool holds, live
// or deleted.
func (s *Store) newStorageBytesTx(tx *sql.Tx, pool storagePool, files []newFile) (int64, error) {
	sizes := make(map[string]int64, len(files))
	hashes := make([]any, 0, len(files))
	for _, f := range files {
		if _, seen := sizes[f.hash]; !seen {
			hashes = append(hashes, f.hash)
		}
		sizes[f.hash] = f.size
	}
	where, poolArg := pool.where("a")
	const batch = 500 // keeps the IN list well under the parameter limits
	for start := 0; start < len(hashes); start += batch {
		chunk := hashes[start:min(start+batch, len(hashes))]
		held, err := s.heldHashesTx(tx, `SELECT DISTINCT a.content_hash FROM attachments a
			WHERE a.content_hash IN (`+placeholders(len(chunk))+`) AND `+where, append(append([]any{}, chunk...), poolArg))
		if err != nil {
			return 0, err
		}
		for _, hash := range held {
			delete(sizes, hash)
		}
	}
	var total int64
	for _, size := range sizes {
		total += size
	}
	return total, nil
}

func (s *Store) heldHashesTx(tx *sql.Tx, query string, args []any) ([]string, error) {
	rows, err := tx.Query(s.q(query), args...)
	if err != nil {
		return nil, fmt.Errorf("stored content hashes: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			return nil, fmt.Errorf("stored content hashes: %w", err)
		}
		out = append(out, hash)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("stored content hashes: %w", err)
	}
	return out, nil
}

// recentDeletesSQL selects the pool's recently deleted content: one row per
// content hash of a deleted original created after since, with its size and
// newest created_at. A hash that a live row of the pool holds is left out:
// the live total counts it. Deleted thumbnails are left out, as in the
// partial index the read uses (idx_attach_tombstones).
func recentDeletesSQL(pool storagePool, since string) (string, []any) {
	deleted, poolArg := pool.where("d")
	live, _ := pool.where("l")
	return `SELECT d.content_hash AS content_hash, MAX(d.size_bytes) AS size_bytes, MAX(d.created_at) AS newest
		FROM attachments d
		WHERE ` + deleted + ` AND d.deleted_at IS NOT NULL AND d.parent_id IS NULL AND d.created_at > ?
		  AND NOT EXISTS (SELECT 1 FROM attachments l
		                  WHERE l.content_hash = d.content_hash AND l.deleted_at IS NULL AND ` + live + `)
		GROUP BY d.content_hash`, []any{poolArg, since, poolArg}
}

// recentDeletesReleaseTx reads the recently deleted content oldest first and
// returns its total, and the newest created_at of the one whose release brings
// that total to room or under. The total is read again because a delete takes
// no storage lock and can land between two reads on Postgres.
func (s *Store) recentDeletesReleaseTx(tx *sql.Tx, pool storagePool, since string, room int64) (int64, time.Time, error) {
	query, args := recentDeletesSQL(pool, since)
	rows, err := tx.Query(s.q(query+` ORDER BY newest, content_hash`), args...)
	if err != nil {
		return 0, time.Time{}, fmt.Errorf("recently deleted files: %w", err)
	}
	defer rows.Close()
	type file struct {
		size   int64
		newest string
	}
	var files []file
	var total int64
	for rows.Next() {
		var hash string
		var f file
		if err := rows.Scan(&hash, &f.size, &f.newest); err != nil {
			return 0, time.Time{}, fmt.Errorf("recently deleted files: %w", err)
		}
		files = append(files, f)
		total += f.size
	}
	if err := rows.Err(); err != nil {
		return 0, time.Time{}, fmt.Errorf("recently deleted files: %w", err)
	}
	left := total
	for _, f := range files {
		if left -= f.size; left <= room {
			return total, parseTime(f.newest), nil
		}
	}
	return total, time.Time{}, nil
}
