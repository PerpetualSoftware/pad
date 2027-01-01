package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
)

// AppendYjsUpdate persists a single Yjs binary update for an item and
// returns the new monotonic id. Callers (the WebSocket relay and the
// designated-applier path) treat the returned id as the cursor every
// reconnecting peer compares against to resume from a known point.
//
// schemaVersion is stamped per row. A mismatch on reconnect triggers
// TASK-1268's rebuild flow.
//
// Empty inputs (zero-length update_data, blank itemID, blank
// schemaVersion) are validated up front rather than relying on the
// server-side NOT NULL — a Yjs update of zero bytes is a no-op (its
// presence in the op-log would be misleading) and a blank itemID would
// cascade-detach if the item were ever deleted.
//
// CONTRACT: callers MUST serialize AppendYjsUpdate per item_id.
// Concurrent appends to the same item across multiple goroutines /
// transactions can produce cursor gaps under Postgres because BIGSERIAL
// ids are allocation-ordered, not commit-order: a slower transaction
// can hold a smaller id while a faster one commits a larger id first.
// A reader that advances its cursor past the visible larger id would
// later miss the smaller id when it eventually commits. The dumb-relay
// room manager (TASK-1255) is the sole writer per item by design, so
// the contract is upheld at the application layer; this method does
// NOT take an advisory lock or otherwise serialize internally so it
// stays cheap when the caller already holds the per-room mutex. If a
// future multi-replica deployment lands (deferred IDEA), this contract
// must be re-enforced via Redis-side leadership or per-item locks.
func (s *Store) AppendYjsUpdate(itemID string, data []byte, schemaVersion string) (int64, error) {
	if itemID == "" {
		return 0, errors.New("AppendYjsUpdate: itemID is required")
	}
	if len(data) == 0 {
		return 0, errors.New("AppendYjsUpdate: data must be non-empty")
	}
	if schemaVersion == "" {
		return 0, errors.New("AppendYjsUpdate: schemaVersion is required")
	}

	now := time.Now().UTC().Format(time.RFC3339)

	// BUG-3124: classify at append (yjs_content_bearing.go). A frame that
	// provably cannot change the document is still persisted — replay and GC
	// see every row — but content_state stops counting it. The identical-row
	// check is one indexed read per frame; it is skipped for envelope
	// non-content frames, which need no lookup.
	hash := yjsFrameHash(data)
	bearing := !yjsFrameIsEnvelopeNonContent(data)
	if bearing {
		dup, err := s.yjsIdenticalEarlierRowQ(s.db, itemID, data, hash, 0)
		if err != nil {
			return 0, fmt.Errorf("append yjs update (identical-row check): %w", err)
		}
		bearing = !dup
	}
	if bearing && yjsFrameIsSyncStep2(data) {
		bearing = false // BUG-3523: an answer repeats content other rows carry
	}
	return s.insertYjsFrame(itemID, data, schemaVersion, now, hash, bearing)
}

// SyncFrameAppend is what AppendSyncFrame did with one relay frame.
type SyncFrameAppend struct {
	// ID is the op-log id to acknowledge the frame with. For a persisted frame
	// it is the new row's id. For a skipped duplicate it is the item's current
	// MAX(id): the op-log already holds identical bytes at or below it, so
	// telling the sender "applied through here" is true (BUG-3135).
	ID int64
	// Persisted is false when the frame was a byte-identical duplicate of an
	// earlier row of the same item and was not stored.
	Persisted bool
}

// AppendSyncFrame is the relay's append (BUG-3135). It behaves like
// AppendYjsUpdate except that a frame BYTE-IDENTICAL to an earlier row of the
// same item is not stored. A reconnecting tab re-pushes its whole document
// unchanged, and those copies were 92 MB of the live op-log.
//
// Skipping is replay-safe because op-log GC removes an item's rows all or
// nothing (PruneItemOpLogIfDormantBefore, PruneItemOpLogTx): while the op-log
// exists, the earlier twin exists and precedes anything that could follow.
// Yjs updates are idempotent, so the twin already carries everything the copy
// would. The byte compare decides; the hash only narrows the lookup, so a hash
// collision can only ever cause a store, never a skip.
//
// Only an EXACT duplicate is skipped. A step2/update subtype twin (BUG-3136)
// has the same effect but different bytes, and is stored and marked
// non-content-bearing as before. Envelope non-content frames (SyncStep1,
// empty updates) are not looked up and are always stored, as before.
//
// Same per-item serialisation CONTRACT as AppendYjsUpdate: the MAX(id) read
// and the insert are only meaningful under the caller's per-item lock.
func (s *Store) AppendSyncFrame(itemID string, data []byte, schemaVersion string) (SyncFrameAppend, error) {
	return s.appendSyncFrameQ(s.db, itemID, data, schemaVersion)
}

// yjsExecQueryer is what one frame's append runs on: the pool, or the
// transaction AppendSyncFrames holds.
type yjsExecQueryer interface {
	Queryer
	Exec(query string, args ...any) (sql.Result, error)
}

// AppendSyncFrames is AppendSyncFrame for a run of frames from one
// connection, in ONE transaction (BUG-3253). The relay used to commit one
// row per keystroke, so a typed burst drained its socket at the speed of one
// store commit per character, and an item reopened meanwhile replayed a
// body missing the burst's end (measured: the last frame persisted up to
// 14.6s after typing ended, under 8 writers). Each frame gets exactly
// AppendSyncFrame's treatment, in order: the duplicate and twin checks run
// inside the transaction, so they see the batch's own earlier rows. The
// result is one SyncFrameAppend per frame, in order. All or nothing: on an
// error nothing is stored, and the caller treats every frame as unpersisted.
func (s *Store) AppendSyncFrames(itemID string, frames [][]byte, schemaVersion string) ([]SyncFrameAppend, error) {
	if len(frames) == 1 {
		one, err := s.AppendSyncFrame(itemID, frames[0], schemaVersion)
		if err != nil {
			return nil, err
		}
		return []SyncFrameAppend{one}, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, fmt.Errorf("append sync frames (begin): %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	out := make([]SyncFrameAppend, 0, len(frames))
	for _, data := range frames {
		one, err := s.appendSyncFrameQ(tx, itemID, data, schemaVersion)
		if err != nil {
			return nil, err
		}
		out = append(out, one)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("append sync frames (commit): %w", err)
	}
	return out, nil
}

func (s *Store) appendSyncFrameQ(q yjsExecQueryer, itemID string, data []byte, schemaVersion string) (SyncFrameAppend, error) {
	if itemID == "" {
		return SyncFrameAppend{}, errors.New("AppendSyncFrame: itemID is required")
	}
	if len(data) == 0 {
		return SyncFrameAppend{}, errors.New("AppendSyncFrame: data must be non-empty")
	}
	if schemaVersion == "" {
		return SyncFrameAppend{}, errors.New("AppendSyncFrame: schemaVersion is required")
	}
	now := time.Now().UTC().Format(time.RFC3339)
	hash := yjsFrameHash(data)
	bearing := !yjsFrameIsEnvelopeNonContent(data)
	if bearing {
		// ONE statement answers both "is there an exact twin" and "what is
		// MAX(id)", so no delete can land between them. Every
		// op-log delete path removes ALL of an item's rows, so a delete after
		// this statement would have removed an inserted copy too: under any
		// interleaving the skip is exactly as durable as the insert it replaces.
		// (Those paths are also fenced from a live readLoop — appendMu, the
		// restore freeze, GC skipping items with a room — but this does not
		// rely on that.)
		var maxID int64
		var exact bool
		if err := q.QueryRow(s.q(`
			SELECT COALESCE(MAX(id), 0),
			       EXISTS (SELECT 1 FROM item_yjs_updates
			               WHERE item_id = ? AND content_hash = ? AND update_data = ?)
			FROM item_yjs_updates WHERE item_id = ?`), itemID, hash, data, itemID).Scan(&maxID, &exact); err != nil {
			return SyncFrameAppend{}, fmt.Errorf("append sync frame (duplicate check): %w", err)
		}
		if exact {
			return SyncFrameAppend{ID: maxID, Persisted: false}, nil
		}
		// Not an exact duplicate; the subtype twin is the other half of
		// yjsIdenticalEarlierRowQ, asked directly so the exact lookup above is
		// not repeated on every keystroke frame.
		if twinBytes, ok := yjsSyncSubtypeTwin(data); ok {
			twin, err := s.yjsExactEarlierRowQ(q, itemID, twinBytes, yjsFrameHash(twinBytes), 0)
			if err != nil {
				return SyncFrameAppend{}, fmt.Errorf("append sync frame (twin check): %w", err)
			}
			bearing = !twin
		}
	}
	if bearing && yjsFrameIsSyncStep2(data) {
		// BUG-3523: stored, and replayed to joining tabs, but not counted:
		// an answer repeats content other rows carry (yjsFrameIsSyncStep2).
		bearing = false
	}
	id, err := s.insertYjsFrameQ(q, itemID, data, schemaVersion, now, hash, bearing)
	if err != nil {
		return SyncFrameAppend{}, err
	}
	return SyncFrameAppend{ID: id, Persisted: true}, nil
}

// insertYjsFrame writes one classified op-log row and returns its id.
func (s *Store) insertYjsFrame(itemID string, data []byte, schemaVersion, now, hash string, bearing bool) (int64, error) {
	return s.insertYjsFrameQ(s.db, itemID, data, schemaVersion, now, hash, bearing)
}

func (s *Store) insertYjsFrameQ(q yjsExecQueryer, itemID string, data []byte, schemaVersion, now, hash string, bearing bool) (int64, error) {
	bearingArg := s.dialect.BoolToInt(bearing)

	// Postgres needs RETURNING; SQLite gives us the new rowid via
	// LastInsertId. Same insert payload either way.
	if s.dialect.Driver() == DriverPostgres {
		query := s.dialect.Rebind(`
			INSERT INTO item_yjs_updates (item_id, update_data, schema_version, created_at, content_hash, content_bearing)
			VALUES (?, ?, ?, ?, ?, ?)
			RETURNING id
		`)
		var id int64
		if err := q.QueryRow(query, itemID, data, schemaVersion, now, hash, bearingArg).Scan(&id); err != nil {
			return 0, fmt.Errorf("append yjs update (postgres): %w", err)
		}
		return id, nil
	}

	res, err := q.Exec(
		`INSERT INTO item_yjs_updates (item_id, update_data, schema_version, created_at, content_hash, content_bearing)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		itemID, data, schemaVersion, now, hash, bearingArg,
	)
	if err != nil {
		return 0, fmt.Errorf("append yjs update (sqlite): %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("append yjs update (last insert id): %w", err)
	}
	return id, nil
}

// LoadYjsUpdatesSince returns the Yjs op-log rows for an item with id
// strictly greater than sinceID, ordered by id ascending.
//
// A sinceID of 0 returns every row. The WebSocket relay uses this on a
// fresh room to rebuild the in-memory Y.Doc, and on reconnect to ship
// any updates that arrived while the client was offline.
func (s *Store) LoadYjsUpdatesSince(itemID string, sinceID int64) ([]models.YjsUpdate, error) {
	if itemID == "" {
		return nil, errors.New("LoadYjsUpdatesSince: itemID is required")
	}

	query := s.dialect.Rebind(`
		SELECT id, item_id, update_data, schema_version, created_at
		FROM item_yjs_updates
		WHERE item_id = ? AND id > ?
		ORDER BY id ASC
	`)

	rows, err := s.db.Query(query, itemID, sinceID)
	if err != nil {
		return nil, fmt.Errorf("load yjs updates: %w", err)
	}
	defer rows.Close()

	var updates []models.YjsUpdate
	for rows.Next() {
		var (
			u         models.YjsUpdate
			createdAt string
		)
		if err := rows.Scan(&u.ID, &u.ItemID, &u.UpdateData, &u.SchemaVersion, &createdAt); err != nil {
			return nil, fmt.Errorf("scan yjs update: %w", err)
		}
		// Tolerate either RFC3339 or a cleaner subset; we only ever
		// write RFC3339 in AppendYjsUpdate, but SQLite's CURRENT_TIMESTAMP
		// idiom uses "2006-01-02 15:04:05" — accepting both keeps any
		// future test fixture or operator-written row from blowing up
		// the load path.
		if t, err := time.Parse(time.RFC3339, createdAt); err == nil {
			u.CreatedAt = t
		} else if t, err := time.Parse("2006-01-02 15:04:05", createdAt); err == nil {
			u.CreatedAt = t.UTC()
		}
		updates = append(updates, u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate yjs updates: %w", err)
	}
	return updates, nil
}

// LatestYjsUpdateSchemaVersion returns the `schema_version` AND `id`
// of the most recently appended op-log row for an item. The boolean
// is false when no rows exist yet (a fresh item, or one whose op-log
// was just pruned).
//
// Used by the schema-mismatch rebuild flow (TASK-1268, PLAN-1248):
// if the latest persisted version differs from the server's current
// SCHEMA_VERSION, the room manager empties the op-log before
// replaying so the new-schema client doesn't replay old-schema ops
// that may be incompatible, setting the unflushed content-bearing
// rows aside first (SetAsideAndClearOpLog, BUG-3244). The id is
// returned too; the rebuild no longer needs it, since the set-aside
// query reads the watermark itself.
//
// We pick "most recent" rather than "any row" so a server that
// wrote some old-version rows then was rolled back, then forward
// again, still detects the mismatch from the row(s) that matter
// most.
func (s *Store) LatestYjsUpdateSchemaVersion(itemID string) (string, int64, bool, error) {
	if itemID == "" {
		return "", 0, false, errors.New("LatestYjsUpdateSchemaVersion: itemID is required")
	}
	query := s.dialect.Rebind(`
		SELECT schema_version, id
		FROM item_yjs_updates
		WHERE item_id = ?
		ORDER BY id DESC
		LIMIT 1
	`)
	var version string
	var rowID int64
	if err := s.db.QueryRow(query, itemID).Scan(&version, &rowID); err != nil {
		// sql.ErrNoRows is the well-known "no rows" path; surface it
		// as ok=false rather than an error so callers don't have to
		// import database/sql just for this check.
		if errors.Is(err, sql.ErrNoRows) {
			return "", 0, false, nil
		}
		return "", 0, false, fmt.Errorf("latest yjs schema version: %w", err)
	}
	return version, rowID, true, nil
}

// MinOpLogID returns MIN(id) of the persisted op-log rows for an
// item. ok is false when no rows exist (a freshly-pruned or never-
// touched item). Used by the resume-cursor protocol (TASK-1319): a
// reconnecting client announces its last known op-log id via
// `?since=`; if that id is below MIN, rows it expected to replay
// have been pruned and the server signals a force-refresh instead
// of a degraded delta replay.
func (s *Store) MinOpLogID(itemID string) (int64, bool, error) {
	if itemID == "" {
		return 0, false, errors.New("MinOpLogID: itemID is required")
	}
	query := s.dialect.Rebind(`
		SELECT MIN(id) FROM item_yjs_updates WHERE item_id = ?
	`)
	var v sql.NullInt64
	if err := s.db.QueryRow(query, itemID).Scan(&v); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("min op-log id: %w", err)
	}
	if !v.Valid {
		return 0, false, nil
	}
	return v.Int64, true, nil
}

// MaxOpLogID returns MAX(id) of the persisted op-log rows for an
// item. ok is false when no rows exist. Used by the watermark-
// advancement check on collab-snapshot flush (TASK-1319): the
// server advances `items.content_flushed_op_log_id` only when the
// caller's claimed cursor matches MAX, proving the flushed markdown
// captures every persisted op.
func (s *Store) MaxOpLogID(itemID string) (int64, bool, error) {
	if itemID == "" {
		return 0, false, errors.New("MaxOpLogID: itemID is required")
	}
	query := s.dialect.Rebind(`
		SELECT MAX(id) FROM item_yjs_updates WHERE item_id = ?
	`)
	var v sql.NullInt64
	if err := s.db.QueryRow(query, itemID).Scan(&v); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("max op-log id: %w", err)
	}
	if !v.Valid {
		return 0, false, nil
	}
	return v.Int64, true, nil
}

// ItemLastRestoreSeq returns items.last_restore_seq — the item.seq stamped by
// the most recent version RESTORE (BUG-2264), or (0, false) when the item has
// never been restored (NULL column) or is missing. This is the DURABLE restore
// boundary the collab Join fence reads to force_refresh a client whose
// ?content_seq seed predates the last restore; unlike the in-memory
// lastRestoreSeqs fast-path, it survives a server restart.
func (s *Store) ItemLastRestoreSeq(itemID string) (int64, bool, error) {
	return s.itemLastRestoreSeq(s.db, itemID)
}

// ItemLastRestoreSeqTx is ItemLastRestoreSeq inside the caller's transaction,
// so a write can compare the boundary under its own locks.
func (s *Store) ItemLastRestoreSeqTx(tx *sql.Tx, itemID string) (int64, bool, error) {
	return s.itemLastRestoreSeq(tx, itemID)
}

func (s *Store) itemLastRestoreSeq(q Queryer, itemID string) (int64, bool, error) {
	if itemID == "" {
		return 0, false, errors.New("ItemLastRestoreSeq: itemID is required")
	}
	query := s.dialect.Rebind(`SELECT last_restore_seq FROM items WHERE id = ?`)
	var v sql.NullInt64
	if err := q.QueryRow(query, itemID).Scan(&v); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("item last restore seq: %w", err)
	}
	if !v.Valid {
		return 0, false, nil
	}
	return v.Int64, true, nil
}

// ItemSeq returns the item's current seq. A missing item is an error.
func (s *Store) ItemSeq(itemID string) (int64, error) {
	var seq int64
	if err := s.db.QueryRow(s.q(`SELECT seq FROM items WHERE id = ?`), itemID).Scan(&seq); err != nil {
		return 0, fmt.Errorf("item seq: %w", err)
	}
	return seq, nil
}

// StampRestoreBoundaryOpIDTx sets items.restore_boundary_op_id INSIDE the
// caller's transaction (BUG-2264) — the DURABLE counterpart of the in-memory
// RoomManager.RestoreBoundary. Version-restore stamps it with pre-prune
// MAX(op-log.id)+1 in the SAME tx as the op-log wipe + content write, so the
// collab-snapshot flush gate can reject a stale pre-restore flush even after a
// server restart (when the in-memory boundary is gone). op-log ids are monotonic
// across prunes, so the stored value never falsely rejects a genuine
// post-restore flush.
func (s *Store) StampRestoreBoundaryOpIDTx(tx *sql.Tx, itemID string, boundary int64) error {
	if tx == nil {
		return errors.New("StampRestoreBoundaryOpIDTx: tx is required")
	}
	if itemID == "" {
		return errors.New("StampRestoreBoundaryOpIDTx: itemID is required")
	}
	query := s.dialect.Rebind(`UPDATE items SET restore_boundary_op_id = ? WHERE id = ?`)
	if _, err := tx.Exec(query, boundary, itemID); err != nil {
		return fmt.Errorf("stamp restore boundary op id: %w", err)
	}
	return nil
}

// SetItemRestoreBoundaryOpID is the non-transactional setter for
// items.restore_boundary_op_id. Production stamps the boundary atomically inside
// the restore tx via StampRestoreBoundaryOpIDTx; this standalone form exists for
// callers/tests that set it outside a restore tx (e.g. simulating the
// post-restart state — durable column present, in-memory boundary absent).
func (s *Store) SetItemRestoreBoundaryOpID(itemID string, boundary int64) error {
	if itemID == "" {
		return errors.New("SetItemRestoreBoundaryOpID: itemID is required")
	}
	query := s.dialect.Rebind(`UPDATE items SET restore_boundary_op_id = ? WHERE id = ?`)
	if _, err := s.db.Exec(query, boundary, itemID); err != nil {
		return fmt.Errorf("set restore boundary op id: %w", err)
	}
	return nil
}

// ItemRestoreBoundaryOpID returns items.restore_boundary_op_id — the DURABLE
// op-log-id restore boundary (BUG-2264), or (0, false) when the item has never
// been restored (NULL) or is missing. The collab-snapshot flush gate reads it
// when the in-memory RoomManager.RestoreBoundary misses (after a restart), so a
// surviving pre-restore tab's stale flush is still fenced.
func (s *Store) ItemRestoreBoundaryOpID(itemID string) (int64, bool, error) {
	if itemID == "" {
		return 0, false, errors.New("ItemRestoreBoundaryOpID: itemID is required")
	}
	query := s.dialect.Rebind(`SELECT restore_boundary_op_id FROM items WHERE id = ?`)
	var v sql.NullInt64
	if err := s.db.QueryRow(query, itemID).Scan(&v); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("item restore boundary op id: %w", err)
	}
	if !v.Valid {
		return 0, false, nil
	}
	return v.Int64, true, nil
}

// GetItemContentFlushedOpLogID returns the value of
// items.content_flushed_op_log_id for an item — the highest op-log
// id known to be reflected in items.content, or (0, false) if the
// item has never been flushed (NULL column value or item missing).
//
// The schema-mismatch rebuild used to read it to warn that its prune
// was about to drop unflushed edits (TASK-1309). Since BUG-3244
// the rebuild sets those rows aside instead, in SQL that reads the
// watermark itself, so no production path calls this today.
func (s *Store) GetItemContentFlushedOpLogID(itemID string) (int64, bool, error) {
	if itemID == "" {
		return 0, false, errors.New("GetItemContentFlushedOpLogID: itemID is required")
	}
	query := s.dialect.Rebind(`
		SELECT content_flushed_op_log_id FROM items WHERE id = ?
	`)
	var (
		v   sql.NullInt64
		err = s.db.QueryRow(query, itemID).Scan(&v)
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("get content flushed op log id: %w", err)
	}
	if !v.Valid {
		return 0, false, nil
	}
	return v.Int64, true, nil
}

// ListDormantOpLogItemsBefore returns the distinct item_ids whose
// ENTIRE op-log is older than the given cutoff AND whose
// items.content_flushed_op_log_id covers every persisted op-log
// row's id. Both conditions are required for the periodic prune
// sweeper (TASK-1309) to safely delete the op-log:
//
//  1. **Dormancy** (`MAX(op-log.created_at) < cutoff`): no recent
//     edits, so any new connect should pick up the canonical state
//     from items.content via lazy-seed (TASK-1261) rather than
//     replaying the live op stream.
//
//  2. **Flush coverage** (`MAX(op-log.id) <=
//     items.content_flushed_op_log_id`): items.content actually
//     contains every edit the op-log persisted. The id is a
//     monotonic AUTOINCREMENT/BIGSERIAL — strict id comparison
//     avoids the false-positive that wall-clock timestamp
//     comparison admits at second granularity
//     (TASK-1309).
//
// Without the flush-coverage check, a browser/process death between
// an op-log append and the next 5s collab-snapshot flush would
// leave unflushed edits stuck in the op-log; the GC would delete
// them on the dormancy threshold and the next cold connect would
// lazy-seed stale markdown.
//
// Items with NULL content_flushed_op_log_id are excluded (never-
// flushed, can't safely prune). Items with non-NULL but stale id
// (older than MAX op-log id) are also excluded.
//
// IMPORTANT: returns "all rows are dormant AND flushed" candidates
// only. Yjs op streams are causally linked, so prefix-pruning
// corrupts replay. Whole-log prune of dormant+flushed items is the
// safe operation — future cold connects then lazy-seed from
// items.content, producing a fresh, self-consistent Y.Doc.
//
// Returns an empty slice when no item qualifies (no error). Caller
// iterates the list, takes per-item locks, and calls
// PruneItemOpLogIfDormantBefore — which atomically re-checks
// dormancy. The id watermark is monotonically non-decreasing so
// the JOIN-time check trivially holds under the lock.
func (s *Store) ListDormantOpLogItemsBefore(before time.Time) ([]string, error) {
	cutoff := before.UTC().Format(time.RFC3339)
	query := s.dialect.Rebind(`
		SELECT u.item_id
		FROM item_yjs_updates u
		JOIN items i ON u.item_id = i.id
		WHERE i.content_flushed_op_log_id IS NOT NULL
		GROUP BY u.item_id, i.content_flushed_op_log_id
		HAVING MAX(u.created_at) < ?
		   AND MAX(u.id) <= i.content_flushed_op_log_id
	`)
	rows, err := s.db.Query(query, cutoff)
	if err != nil {
		return nil, fmt.Errorf("list dormant op-log items: %w", err)
	}
	defer rows.Close()

	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan item id: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate item ids: %w", err)
	}
	return ids, nil
}

// PruneItemOpLogIfDormantBefore atomically deletes every op-log row
// for itemID IFF no row exists with created_at >= cutoff. Returns
// the count deleted (0 if the item turned out to be non-dormant).
//
// This is the safe replacement for "list-then-prune" in the GC
// sweeper. Without the conditional NOT EXISTS check, a row appended
// by a live readLoop between the candidate-list query and the
// per-item DELETE would be deleted along with the older rows,
// corrupting the active session's op stream. The conditional DELETE
// is atomic at the SQL layer: either every row of the item gets
// deleted (no recent row at evaluation time) or none do.
//
// See TASK-1309.
func (s *Store) PruneItemOpLogIfDormantBefore(itemID string, before time.Time) (int64, error) {
	if itemID == "" {
		return 0, errors.New("PruneItemOpLogIfDormantBefore: itemID is required")
	}
	cutoff := before.UTC().Format(time.RFC3339)
	query := s.dialect.Rebind(`
		DELETE FROM item_yjs_updates
		WHERE item_id = ?
		  AND NOT EXISTS (
		    SELECT 1 FROM item_yjs_updates
		    WHERE item_id = ? AND created_at >= ?
		  )
	`)
	tx, err := s.db.Begin()
	if err != nil {
		return 0, fmt.Errorf("prune dormant op-log (begin): %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.Exec(query, itemID, itemID, cutoff)
	if err != nil {
		return 0, fmt.Errorf("prune dormant op-log: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("prune dormant op-log (rows affected): %w", err)
	}
	if n > 0 {
		// A compaction snapshot, if there was one, went with the rows (TASK-3531).
		if err := s.clearOpLogCompactionQ(tx, itemID); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("prune dormant op-log (commit): %w", err)
	}
	return n, nil
}

// PruneYjsUpdatesBefore deletes op-log rows for an item with created_at
// strictly before the given cutoff and returns the row count removed.
//
// **Not safe as a generic GC primitive** — Yjs op streams are
// causally linked, so deleting older rows while keeping newer ones
// corrupts replay (the suffix's references to pruned-prefix structs
// can't be resolved). This method is retained ONLY for callers that
// guarantee the suffix doesn't depend on the prefix:
//
//   - The schema-mismatch rebuild path (TASK-1268) used to call it
//     with a far-future cutoff to wipe the entire op-log on a version
//     change. Since BUG-3244 it calls SetAsideAndClearOpLog, which
//     keeps the unflushed rows; tests still wipe op-logs with this.
//   - PruneAndApply's direct-write fallback (TASK-1257) — the
//     caller guarantees no live readLoop is appending while the
//     prune+items.content-write runs.
//
// New callers SHOULD use ListDormantOpLogItemsBefore +
// PruneItemOpLogIfDormantBefore, which enforce the dormant-only
// invariant + flush-watermark check at the SQL layer.
//
// See TASK-1309. This comment was previously stale,
// describing future GC use that turned out to be unsafe.
func (s *Store) PruneYjsUpdatesBefore(itemID string, before time.Time) (int64, error) {
	if itemID == "" {
		return 0, errors.New("PruneYjsUpdatesBefore: itemID is required")
	}
	cutoff := before.UTC().Format(time.RFC3339)
	query := s.dialect.Rebind(`DELETE FROM item_yjs_updates WHERE item_id = ? AND created_at < ?`)
	res, err := s.db.Exec(query, itemID, cutoff)
	if err != nil {
		return 0, fmt.Errorf("prune yjs updates: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("prune yjs updates (rows affected): %w", err)
	}
	return n, nil
}

// MaxOpLogIDTx is the in-transaction variant of MaxOpLogID. Version-restore
// (BUG-2264) reads the pre-prune MAX inside the SAME tx as the op-log wipe +
// content write, so the restore boundary (MAX+1) is captured atomically: a read
// error rolls the whole restore back (clean failure) instead of the previous
// out-of-tx fail-open, where a MAX read error silently published boundary 1 and
// let a stale snapshot carrying any real pre-prune cursor slip through.
func (s *Store) MaxOpLogIDTx(tx *sql.Tx, itemID string) (int64, bool, error) {
	if tx == nil {
		return 0, false, errors.New("MaxOpLogIDTx: tx is required")
	}
	if itemID == "" {
		return 0, false, errors.New("MaxOpLogIDTx: itemID is required")
	}
	query := s.dialect.Rebind(`SELECT MAX(id) FROM item_yjs_updates WHERE item_id = ?`)
	var v sql.NullInt64
	if err := tx.QueryRow(query, itemID).Scan(&v); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("max op-log id (tx): %w", err)
	}
	if !v.Valid {
		return 0, false, nil
	}
	return v.Int64, true, nil
}

// PruneItemOpLogTx deletes an item's ENTIRE op-log inside the caller's
// transaction. Used by version-restore (BUG-2264): the restore's canonical
// items.content write, its "Restored from…" version row, AND the op-log wipe
// must be one atomic unit — a commit-then-prune (or prune-then-commit) split
// leaves a divergent state on any failure (restored content + a stale op-log,
// or a wiped op-log + unchanged content that a cold connect then lazy-seeds
// wrong). Running the DELETE in UpdateItem's own tx (via its precheck hook)
// means a failed update rolls the prune back too, so the three move together
// or not at all.
//
// Wipes every row (no cutoff): a restore makes the old version canonical and
// discards all in-flight collaborative state, so nothing in the op-log should
// survive to be replayed. Safe as a full wipe for the same reason the
// schema-rebuild path is (yjs_updates.go's prefix-prune caveat is about
// deleting a PREFIX while keeping a dependent suffix — deleting everything has
// no dangling causal references).
func (s *Store) PruneItemOpLogTx(tx *sql.Tx, itemID string) error {
	if tx == nil {
		return errors.New("PruneItemOpLogTx: tx is required")
	}
	if itemID == "" {
		return errors.New("PruneItemOpLogTx: itemID is required")
	}
	query := s.dialect.Rebind(`DELETE FROM item_yjs_updates WHERE item_id = ?`)
	if _, err := tx.Exec(query, itemID); err != nil {
		return fmt.Errorf("prune item op-log in tx: %w", err)
	}
	// The snapshot went with the rows (TASK-3531).
	return s.clearOpLogCompactionQ(tx, itemID)
}
