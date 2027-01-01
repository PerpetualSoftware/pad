package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/PerpetualSoftware/pad/internal/collections"
	"github.com/PerpetualSoftware/pad/internal/diff"
	"github.com/PerpetualSoftware/pad/internal/kernelevents"
	"github.com/PerpetualSoftware/pad/internal/models"
)

// childLinkTypes lists the link types that establish a parent→child relationship
// for progress tracking. Both 'parent' and 'implements' links count as children.
var childLinkTypes = []string{"parent", "implements"}

// childLinkTypeSQL returns a SQL IN clause fragment like "'parent','implements'"
// for filtering item_links by child relationship types.
func childLinkTypeSQL() string {
	quoted := make([]string, len(childLinkTypes))
	for i, t := range childLinkTypes {
		quoted[i] = "'" + t + "'"
	}
	return strings.Join(quoted, ",")
}

// ItemSearchResult holds FTS search results for items.
type ItemSearchResult struct {
	Item    models.Item `json:"item"`
	Snippet string      `json:"snippet"`
	Rank    float64     `json:"rank"`
}

// validateAssignmentScope checks that the assigned user and agent role belong to the
// same workspace as the item. This prevents cross-workspace assignment leaks.
func (s *Store) validateAssignmentScope(workspaceID string, assignedUserID, agentRoleID *string) error {
	return s.validateAssignmentScopeQ(s.db, workspaceID, assignedUserID, agentRoleID)
}

// validateAssignmentScopeQ is validateAssignmentScope parameterized over the
// query surface so the same two checks can run inside a caller's transaction
// (createItemTx) instead of on an independent connection. Behaviour and error
// strings are identical to the *sql.DB form; only the connection the two
// existence probes run on differs.
//
// It deliberately re-issues the membership / agent-role probes as COUNT
// queries rather than calling IsWorkspaceMember / GetAgentRole, which are
// hard-wired to s.db. The predicates mirror those methods exactly, including
// GetAgentRole's `id = ? OR slug = ?` acceptance.
func (s *Store) validateAssignmentScopeQ(q rowQueryer, workspaceID string, assignedUserID, agentRoleID *string) error {
	if assignedUserID != nil && *assignedUserID != "" {
		var count int
		if err := q.QueryRow(
			s.q("SELECT COUNT(*) FROM workspace_members WHERE workspace_id = ? AND user_id = ?"),
			workspaceID, *assignedUserID,
		).Scan(&count); err != nil {
			return fmt.Errorf("validate assigned user: %w", fmt.Errorf("check workspace membership: %w", err))
		}
		if count == 0 {
			return fmt.Errorf("assigned user is not a member of this workspace")
		}
	}
	if agentRoleID != nil && *agentRoleID != "" {
		var count int
		if err := q.QueryRow(
			s.q("SELECT COUNT(*) FROM agent_roles WHERE workspace_id = ? AND (id = ? OR slug = ?)"),
			workspaceID, *agentRoleID, *agentRoleID,
		).Scan(&count); err != nil {
			return fmt.Errorf("validate agent role: %w", fmt.Errorf("get agent role: %w", err))
		}
		if count == 0 {
			return fmt.Errorf("agent role does not belong to this workspace")
		}
	}
	return nil
}

// maxItemNumberRetries is the number of times CreateItem will retry when a
// concurrent insert claims the same workspace-global item_number.
const maxItemNumberRetries = 10

// nextWorkspaceSeqSubquery is the SQL fragment used to atomically compute
// the next workspace-scoped `seq` value inside an INSERT / UPDATE.
// Every items mutation (create / update / soft-delete / restore) stamps
// the new row's seq with `MAX(seq) + 1 WHERE workspace_id = ?`, which is
// the cursor mechanic for the local-first read model's delta sync
// (PLAN-1343 / DOC-1342 decision #1).
//
// Callers must append exactly one `workspaceID` arg for this fragment.
// SQLite is single-writer so the read-modify-write is naturally
// serialized; Postgres callers must additionally hold the workspace
// advisory lock acquired via acquireWorkspaceSeqLock so concurrent
// writes can't both read the same MAX(seq) and produce duplicates.
const nextWorkspaceSeqSubquery = "(SELECT COALESCE(MAX(seq), 0) + 1 FROM items WHERE workspace_id = ?)"

// nextItemNumberSubquery computes the next item_number of a workspace: one past
// the higher of its largest number, archived items included, and its
// item_number_floor, the last number an imported workspace had given out.
//
// Callers must append exactly two `workspaceID` args for this fragment, and
// hold the workspace advisory lock on PostgreSQL. UNION ALL rather than a
// two-value MAX, which SQLite and PostgreSQL spell differently.
const nextItemNumberSubquery = "(SELECT MAX(n) + 1 FROM (SELECT COALESCE(MAX(item_number), 0) AS n FROM items WHERE workspace_id = ? UNION ALL SELECT item_number_floor FROM workspaces WHERE id = ?) AS used)"

// unparentedItemPredicate is the canonical structural definition used by
// list filtering and local-first metadata. Archived/hidden targets still
// count because the relationship itself is what parents the source item;
// consequently the subquery intentionally does not join items.
const unparentedItemPredicate = "i.parent_id IS NULL AND NOT EXISTS (SELECT 1 FROM item_links unp WHERE unp.source_id = i.id AND unp.link_type IN ('parent', 'implements'))"

// nextTransitionSeqSubquery assigns a monotonic, insertion-ordered seq to each
// status_transitions row (global MAX+1 — cross-row dupes across items/workspaces
// are harmless since the ordering is only used WITHIN a single item's history).
// It's the precise tiebreak for "latest transition <= T" when created_at
// (second precision) ties (PLAN-1628 / TASK-1643). The inserts that use it run
// inside the workspace seq lock, so per-item assignment is serialized.
const nextTransitionSeqSubquery = "(SELECT COALESCE(MAX(seq), 0) + 1 FROM status_transitions)"

// acquireWorkspaceSeqLock takes a Postgres advisory transaction lock
// keyed on the workspace ID so concurrent seq-bumping mutations
// serialize. The lock auto-releases on COMMIT / ROLLBACK. On SQLite
// the single-writer rule already serializes writes, so this is a
// no-op there. Mirrors the existing advisory-lock pattern in
// tryCreateItem (which uses the same key for item_number assignment).
func (s *Store) acquireWorkspaceSeqLock(tx *sql.Tx, workspaceID string) error {
	if s.dialect.Driver() != DriverPostgres {
		return nil
	}
	if _, err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext($1))", workspaceID); err != nil {
		return fmt.Errorf("acquire workspace seq lock: %w", err)
	}
	return nil
}

// acquireWorkspaceParentLinkLock takes a Postgres advisory transaction lock
// that serializes ALL parent-edge-ADDING transactions within a workspace
// (BUG-2074). It is the outer guard that closes the N-hop parent-cycle gap the
// per-endpoint cycle walk cannot: BUG-2073's per-item sorted lock batch only
// covers the two endpoints of the edge being written, so a cycle closed via an
// edge on an item that NEITHER endpoint locks (e.g. an existing A->B and C->D
// cross-linked concurrently by SetParentLink(B,C) + SetParentLink(D,A), whose
// lock sets {B,C} and {D,A} are disjoint) still slips through — both cycle
// walks run on stale snapshots and both inserts commit, forming A->B->C->D->A.
//
// With this lock held by every edge-adder, no two parent-edge insertions can
// run concurrently in a workspace, so checkParentCycleQ always walks a
// consistent, non-racing ancestor snapshot and catches arbitrary N-hop cycles.
// Parent-link writes are rare, so serializing them per-workspace is an
// acceptable trade-off. Only edge-ADDING paths take this lock (the paths that
// call setParentLinkTx with a non-empty parentID); edge REMOVALS (clear /
// detach) and plain field updates can't create a cycle, so they don't request
// it — keeping the common UpdateItem path un-serialized.
//
// DISTINCT namespace from acquireWorkspaceSeqLock (bare hashtext(workspaceID))
// and from AcquireParentChildrenLocks (per-item 'pad:parent-children:<id>') so
// the three lock classes never alias on the same key.
//
// LOCK ORDERING (deadlock-freedom): callers acquire this OUTERMOST — before the
// workspace seq lock and before the per-item parent-children batch. The global
// order across every transaction is therefore:
//
//	parent-link-cycle lock  ->  workspace seq lock  ->  parent-children batch
//
// No transaction takes any of these in the reverse relative order, and only
// edge-adding transactions take the cycle lock at all (a plain UpdateItem, a
// CreateItem without a LinkParentID and clear-parent never request it), so the
// classic AB/BA deadlock shape can't form.
//
// On SQLite the global BEGIN IMMEDIATE write lock already serializes every
// writer, so this is a no-op there (the N-hop race can't manifest on SQLite).
func (s *Store) acquireWorkspaceParentLinkLock(tx *sql.Tx, workspaceID string) error {
	if s.dialect.Driver() != DriverPostgres {
		return nil
	}
	if _, err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext('pad:parent-link-cycle:' || $1))", workspaceID); err != nil {
		return fmt.Errorf("acquire workspace parent-link lock: %w", err)
	}
	return nil
}

// ErrInvalidItemTitle is the sentinel behind InvalidItemTitleError, so callers
// can errors.Is it without depending on the concrete type.
//
// The store enforces the item-title rule rather than trusting its callers for
// the reason BUG-2833 exists: the rule WAS caller-side only, it lived in
// handleCreateItem alone, and handleUpdateItem — the sibling handler on the
// same field — simply did not have it. A rule that has to be repeated at each
// door is a rule that will be missing from one of them.
var ErrInvalidItemTitle = errors.New("store: invalid item title")

// InvalidItemTitleError carries the human-readable reason a title was refused,
// so the HTTP layer can return it without re-deriving the rule or splicing an
// internal error's text into a response.
type InvalidItemTitleError struct{ Reason string }

func (e *InvalidItemTitleError) Error() string {
	return ErrInvalidItemTitle.Error() + ": " + e.Reason
}

func (e *InvalidItemTitleError) Unwrap() error { return ErrInvalidItemTitle }

// CreateItem accepts WithPlanLimit(): the workspace's items_per_workspace cap
// is then counted inside the insert's transaction, under the workspace lock
// every item insert takes, and a reached cap refuses with *PlanLimitError
// (BUG-2808). Callers that pass no options are unlimited, as before.
func (s *Store) CreateItem(workspaceID, collectionID string, input models.ItemCreate, opts ...MintOption) (*models.Item, error) {
	// Title normalization + validation (BUG-2833 / BUG-2831). Before the retry
	// loop: it depends only on the input, so re-running it per attempt would
	// re-derive the same verdict, and normalizing here means every attempt
	// slugifies the SAME string.
	//
	// No grandfathering clause here, unlike UpdateItem — a create has no prior
	// title to be grandfathered against. Every item this path mints satisfies
	// the bound.
	input.Title = models.NormalizeItemTitle(input.Title)
	if msg := models.ValidateItemTitle(input.Title); msg != "" {
		return nil, &InvalidItemTitleError{Reason: msg}
	}

	// Retry loop: if a concurrent insert claims the same item_number — or the
	// same slug — we roll back and re-derive both on the next attempt.
	//
	// Re-deriving matters. Before TASK-2362 the slug was allocated ONCE,
	// outside the transaction, and every retry re-submitted that same stale
	// value: two concurrent creates of the same title had the loser burn all
	// ten attempts on a slug the winner had already committed and then fail
	// with a unique-constraint error. tryCreateItem now allocates inside the
	// transaction, under the workspace lock, so each attempt sees the losing
	// scan's outcome and picks the next free suffix.
	var lastErr error
	for attempt := 0; attempt < maxItemNumberRetries; attempt++ {
		item, err := s.tryCreateItem(workspaceID, collectionID, input, opts...)
		if err == nil {
			return item, nil
		}
		lastErr = err
		// Only retry on unique-constraint violations (item_number / slug).
		// Everything else — including assignment-scope rejections — is
		// returned as-is.
		if !isUniqueViolation(err) {
			return nil, err
		}
	}
	return nil, fmt.Errorf("insert item after %d retries: %w", maxItemNumberRetries, lastErr)
}

// tryCreateItem attempts a single transactional insert of an item with the
// next available workspace-global item_number and a freshly-allocated unique
// slug. The item_number is computed atomically via a subquery in the INSERT to
// avoid races between concurrent inserts reading the same MAX(item_number).
//
// It is a thin BEGIN/COMMIT wrapper around createItemTx, which is also what
// the cross-workspace copy path calls with its own transaction — so the two
// creation paths share one implementation and cannot drift.
//
// Two deliberate behaviour changes from the pre-TASK-2362 shape, neither
// observable to any current caller (nothing in internal/server or cmd/pad
// string-matches these):
//
//   - Each retry attempt now derives a fresh item id and timestamp, because
//     both are generated inside createItemTx. Previously one id/timestamp was
//     minted before the loop and re-submitted. The discarded id was never
//     returned to anyone, and a retried attempt arguably SHOULD carry the
//     time it actually succeeded.
//   - The item is read back inside the transaction rather than after COMMIT.
//     A read-back miss now rolls the create back with an error instead of
//     returning (nil, nil) over a committed row — the old shape handed callers
//     a nil item and a nil error for an item that existed.
func (s *Store) tryCreateItem(workspaceID, collectionID string, input models.ItemCreate, opts ...MintOption) (*models.Item, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, fmt.Errorf("insert item: %w", err)
	}
	defer tx.Rollback()

	item, err := s.createItemTx(tx, workspaceID, collectionID, input, opts...)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("insert item: %w", err)
	}
	return item, nil
}

// topSortOrder is the sort_order of a new item landing above min. The reorder
// API accepts the INTEGER floor -2147483648, and min - 1 would overflow
// Postgres; at the floor the value stays min, a tie created_at breaks.
func topSortOrder(min int) int {
	if v := int64(min) - 1; v >= math.MinInt32 {
		return int(v)
	}
	return math.MinInt32
}

// bottomSortOrder is the sort_order of a new row landing below max, clamped
// at the 32-bit signed integer ceiling so max + 1 cannot overflow Postgres.
func bottomSortOrder(max int) int {
	if v := int64(max) + 1; v <= math.MaxInt32 {
		return int(v)
	}
	return math.MaxInt32
}

// collectionSettingsForSortOrderSQL reads the settings a parentless create
// consults for its placement.
const collectionSettingsForSortOrderSQL = `SELECT settings FROM collections WHERE id = ?`

// parentlessEdgeSQL is the query for the edge a new parentless item lands
// next to: the MAX sort_order of the collection's parentless live items when
// it lands at the bottom, else the MIN. It builds SQL only; it runs nothing.
func parentlessEdgeSQL(bottom bool) string {
	agg := "MIN"
	if bottom {
		agg = "MAX"
	}
	return `SELECT COALESCE(` + agg + `(i.sort_order), 0) FROM items i
		WHERE i.collection_id = ? AND i.deleted_at IS NULL AND ` + unparentedItemPredicate
}

// parentlessSortOrderFrom turns the edge read by parentlessEdgeSQL into the
// new item's sort_order.
func parentlessSortOrderFrom(bottom bool, edge int) int {
	if bottom {
		return bottomSortOrder(edge)
	}
	return topSortOrder(edge)
}

// newParentlessSortOrderTx computes the initial sort_order for a newly created
// parentless item according to the collection's settings.new_items preference.
// FencedTx.newParentlessSortOrder is its twin on the app fence's transaction.
func (s *Store) newParentlessSortOrderTx(tx *sql.Tx, collectionID string) (int, error) {
	var settings sql.NullString
	if err := tx.QueryRow(s.q(collectionSettingsForSortOrderSQL), collectionID).Scan(&settings); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("read collection settings for sort_order: %w", err)
	}
	bottom := models.CollectionNewItemsJSON(settings.String) == models.NewItemsBottom
	var edge int
	if err := tx.QueryRow(s.q(parentlessEdgeSQL(bottom)), collectionID).Scan(&edge); err != nil {
		return 0, fmt.Errorf("read parentless sort_order edge: %w", err)
	}
	return parentlessSortOrderFrom(bottom, edge), nil
}

// insertItemTx is the write half of item creation: the items INSERT
// (item_number, workspace seq, content-flush watermarks), the initial
// item_versions row, wiki-link indexing + broken-title resolution, and the
// create-time status_transitions row. It neither begins nor commits — the
// caller owns the transaction boundary.
//
// Every side effect of an API-PATH creation lives in this one place. Its only
// caller is createItemTxWithID, which both CreateItem (through createItemTx)
// and the cross-workspace copy path (PLAN-2357 / DR-9a) go through, so those
// two paths cannot drift.
//
// The "API-PATH" qualifier is load-bearing and was missing until TASK-2658.
// This comment used to read "every creation side effect", full stop, and it is
// not true: ImportWorkspace (export.go) writes items with its own INSERT INTO
// items and never reaches here. Two units in a row have now been misled by
// reading a scoped invariant as a global one — TASK-2657 shipped a P1 on the
// same mistake in this file family. If you are adding a creation side effect,
// grep `INSERT INTO items` and confirm which of the TWO write paths you need,
// rather than trusting that this is the only one.
func (s *Store) insertItemTx(tx *sql.Tx, id, workspaceID, collectionID, slug, ts, fields, tags, createdBy, source string, input models.ItemCreate) error {
	var err error

	// PostgreSQL: take an advisory lock keyed on the workspace to serialize
	// item_number assignment. This eliminates the race between concurrent
	// transactions reading the same MAX(item_number). The lock is released
	// automatically when the transaction commits or rolls back.
	// SQLite: single-writer by design, no advisory locks needed.
	if s.dialect.Driver() == DriverPostgres {
		// Use a hash of the workspace ID as the advisory lock key.
		_, err = tx.Exec("SELECT pg_advisory_xact_lock(hashtext($1))", workspaceID)
		if err != nil {
			return fmt.Errorf("advisory lock: %w", err)
		}
	}

	// Compute and insert the next item_number atomically within the lock.
	// content_flushed_at + content_flushed_op_log_id are the op-log GC
	// watermarks (TASK-1309). The id column is authoritative — sweeper
	// uses strict id comparison to avoid second-granularity timestamp
	// false positives. Both set iff content is non-empty:
	//   - timestamp = creation time (informational)
	//   - id = 0 (vacuously safe — there are no op-log rows yet, so
	//     "covers all rows up to id 0" never gates anything until the
	//     first op-log row arrives, at which point this item is
	//     non-dormant by virtue of having a recent row)
	// Empty content → both NULL; sweeper treats NULL as "never flushed"
	// and skips pruning.
	var contentFlushedAt interface{}
	var contentFlushedOpLogID interface{}
	if input.Content != "" {
		contentFlushedAt = ts
		contentFlushedOpLogID = int64(0)
	}
	// Stamp any pad-attachment: references BEFORE the INSERT (see the
	// ORDERING note on stampAttachmentRefsTx): the stamp's row locks
	// make a concurrent GC claim block until this tx commits.
	if err := stampAttachmentRefsTx(tx, s, workspaceID, input.Content, fields); err != nil {
		return err
	}

	// The workspace advisory lock acquired above for item_number
	// assignment ALSO serializes the seq subquery below — both read
	// MAX(...) per workspace and would otherwise race in Postgres. It covers
	// the sort_order read too (BUG-4005): a PARENTLESS new item is created at
	// the MIN(sort_order) - 1 of the collection's parentless live items, so it
	// lands on top of a lane, or at MAX(sort_order) + 1 when the collection's
	// settings.new_items is "bottom"; two concurrent creates must not read the
	// same MIN or MAX. A child (LinkParentID, or a ParentID column value) is created at 0
	// and appends under its parent by created_at ASC then item_number ASC (the
	// workspace sequence, so same-second siblings keep creation order), the
	// order ship and decompose rely on (BUG-3527, BUG-4005).
	sortOrder := 0
	if input.LinkParentID == "" && !input.Append && (input.ParentID == nil || *input.ParentID == "") {
		sortOrder, err = s.newParentlessSortOrderTx(tx, collectionID)
		if err != nil {
			return err
		}
	}
	roleSortOrder := 0
	if input.AgentRoleID != nil && *input.AgentRoleID != "" {
		roleSortOrder, err = s.nextRoleLaneArrivalSortOrderTx(tx, workspaceID, *input.AgentRoleID)
		if err != nil {
			return fmt.Errorf("compute role_sort_order: %w", err)
		}
	}
	_, err = tx.Exec(s.q(`
		INSERT INTO items (id, workspace_id, collection_id, title, slug, content, fields, tags,
		                   pinned, sort_order, parent_id, assigned_user_id, agent_role_id, role_sort_order,
		                   created_by, last_modified_by, source, item_number, created_at, updated_at,
		                   content_flushed_at, content_flushed_op_log_id, seq,
		                   created_by_user_id, last_modified_by_user_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?,
		        `+nextItemNumberSubquery+`,
		        ?, ?, ?, ?, `+nextWorkspaceSeqSubquery+`, ?, ?)
	`), id, workspaceID, collectionID, input.Title, slug, input.Content, fields, tags,
		s.dialect.BoolToInt(input.Pinned), sortOrder, input.ParentID, nullIfEmptyID(input.AssignedUserID), nullIfEmptyID(input.AgentRoleID), roleSortOrder,
		createdBy, createdBy, source, workspaceID, workspaceID, ts, ts, contentFlushedAt, contentFlushedOpLogID, workspaceID,
		// BUG-3372: the canonical user columns record WHICH account wrote the
		// row; created_by/last_modified_by only say user or agent. Empty for
		// system writers (templates, imports), which name no account.
		versionUserID(input.ActorUserID), versionUserID(input.ActorUserID))
	if err != nil {
		return err
	}

	// Create initial version if there's content
	if input.Content != "" {
		vid := newID()
		// version_seq is a per-item monotonic tie-breaker (BUG-2270).
		// COALESCE(MAX,0)+1 in the same tx; version creation is serialized
		// per item under the item lock, so MAX+1 is race-safe.
		// PLAN-2348 U2: a create row holds the body AS CREATED, so its
		// recorded change is empty → body.
		added, removed := diff.LineCounts("", input.Content)
		_, err = tx.Exec(s.q(`
			INSERT INTO item_versions (id, item_id, content, change_summary, created_by, source, is_diff, created_at, version_seq,
			                           user_id, lines_added, lines_removed, is_create, body_sha256)
			VALUES (?, ?, ?, '', ?, ?, ?, ?, (SELECT COALESCE(MAX(version_seq), 0) + 1 FROM item_versions WHERE item_id = ?),
			        ?, ?, ?, ?, ?)
		`), vid, id, input.Content, createdBy, source, s.dialect.BoolToInt(false), ts, id,
			versionUserID(input.ActorUserID), added, removed, s.dialect.BoolToInt(true), versionBodySHA256(input.Content))
		if err != nil {
			return fmt.Errorf("create initial version: %w", err)
		}
	}

	// The built-in this item is made from (TASK-3462), in the create's own
	// transaction so an item never lands without the origin its door meant
	// to record. A copy reaches this function too, and never sets one.
	if input.BuiltinOrigin != nil {
		if err := s.insertBuiltinOriginTx(tx, id, *input.BuiltinOrigin, ts); err != nil {
			return err
		}
	}

	// Index [[...]] wiki-links from the new content. Lives inside the
	// same tx as the items INSERT so partial state never lands and a
	// content rollback also rolls back the index rows. Empty content
	// is fine — replaceWikiLinks short-circuits after deleting any
	// prior rows (there are none on initial create). PLAN-1593 /
	// TASK-1594.
	if err := s.replaceWikiLinks(tx, id, workspaceID, input.Content); err != nil {
		return fmt.Errorf("index wiki links: %w", err)
	}

	// Index this item's `relation` field values, in the same transaction and
	// for the same reason as the line above: partial state never lands, and a
	// rolled-back write rolls back its index rows. This site covers create AND
	// the cross-workspace copy, which reaches it through createItemTxWithID.
	// PLAN-2857 U5 / TASK-2997.
	if _, err := s.replaceRelationLinks(tx, id, workspaceID, collectionID, fields); err != nil {
		return fmt.Errorf("index relation links: %w", err)
	}

	// Phase 2a (TASK-1595): flip any pre-existing broken `[[Title]]`
	// rows that have been waiting for an item with this title to
	// arrive. Cheap when no broken rows match (the common case).
	// Without this, sources that mention the new item by title would
	// stay broken until either their content is rewritten or the
	// next migration-driven backfill — both rare.
	collSlug, err := s.getCollectionSlugTx(tx, collectionID)
	if err != nil {
		return fmt.Errorf("lookup collection slug: %w", err)
	}
	if err := s.resolveBrokenTitleLinks(tx, id, workspaceID, collSlug, input.Title); err != nil {
		return fmt.Errorf("resolve broken titles: %w", err)
	}

	// Seed the create-time "entered initial status" transition so an item
	// created directly in a terminal done-field value (e.g. a retroactively
	// logged "done" task, or an import) still counts as a completion in
	// reports (PLAN-1628 / TASK-1637). Resolve the collection's done field
	// in-tx; skip when it's unset at creation. The deterministic id keeps
	// this idempotent with the backfill's create-seed for the same item.
	var schemaJSON, settingsJSON string
	if err := tx.QueryRow(s.q(`SELECT schema, settings FROM collections WHERE id = ?`), collectionID).Scan(&schemaJSON, &settingsJSON); err == nil {
		doneKey := doneFieldKeyFromSchemaJSON(schemaJSON, settingsJSON)
		if initial := extractFieldValue(fields, doneKey); initial != "" {
			if _, err = tx.Exec(s.q(`
				INSERT INTO status_transitions (id, item_id, workspace_id, collection_id, field_key, from_status, to_status, created_at, seq)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, `+nextTransitionSeqSubquery+`)
			`), "create_"+id, id, workspaceID, collectionID, doneKey, "", initial, ts); err != nil {
				return fmt.Errorf("record create-time status transition: %w", err)
			}
		}
	}

	return nil
}

// nullIfEmptyID maps a nil-or-empty ID pointer to SQL NULL. Nullable FK
// columns (assigned_user_id, agent_role_id) need this at bind time: a JSON
// client that blanks the field sends "", which validateAssignmentScope
// deliberately skips, and binding "" verbatim fails the FK instead of
// clearing the column (BUG-2566).
func nullIfEmptyID(p *string) any {
	if p == nil || *p == "" {
		return nil
	}
	return *p
}

// createItemTx is the tx-taking form of item creation (PLAN-2357 / DR-9a) and
// the single implementation behind BOTH CreateItem and the cross-workspace
// copy path. It performs the ENTIRE create pipeline — defaults,
// assignment-scope validation, workspace-scoped unique slug allocation,
// item_number, workspace seq, content-flush watermarks, the initial
// item_versions row, wiki-link indexing plus broken-title resolution in the
// destination workspace, and the create-time status_transitions row — inside a
// transaction the caller owns.
//
// It exists because CreateItem opens and commits its own transaction, so the
// cross-workspace copy path (which must create in B, remap attachments, write
// provenance and optionally archive the source atomically) cannot call it. A
// raw `INSERT INTO items` in its place would silently break version history,
// wiki-links, reporting, delta sync and slug uniqueness — none of which fail
// loudly. Making CreateItem go through this same function rather than a
// parallel copy is what keeps the two from drifting.
//
// CONTENT MUST ALREADY BE FINAL. Wiki-link indexing and the initial version
// row are written from input.Content as given, so a caller doing attachment-ref
// rewriting (DR-11) must rewrite BEFORE calling — otherwise the indexed body
// and the first version both carry the source workspace's attachment UUIDs.
//
// TRUST BOUNDARY — this helper TRUSTS its caller, matching the pre-extraction
// tryCreateItem:
//   - collectionID is NOT checked to belong to workspaceID, nor to be live.
//     DR-9 puts that on the caller, which re-reads and row-locks the
//     destination collection (FOR UPDATE on Postgres) inside the same tx; a
//     check here would be a second, weaker read of an already-pinned row.
//   - input.ParentID is NOT checked to belong to workspaceID, and no parent
//     cycle walk runs. Callers that set it must validate it; the copy path
//     scrubs it to nil (DR-17 — the copy is unparented).
//   - input.LinkParentID is NOT checked to belong to workspaceID either; the
//     caller resolves and authorizes it. A caller that already holds a
//     workspace seq lock must leave it empty: linking takes the parent-link
//     lock, which comes first in the lock order.
//
// What it does NOT trust: input.AssignedUserID and input.AgentRoleID are
// validated against workspaceID, exactly as CreateItem does.
//
// NO RETRY ON UNIQUE VIOLATION. CreateItem wraps this in a retry loop by
// re-running the whole transaction; a caller-owned transaction can't do that,
// because a failed statement poisons it (Postgres) and an internal retry would
// need a savepoint the caller can't see. Retrying is near-redundant anyway:
// the workspace advisory lock (Postgres) / BEGIN IMMEDIATE (SQLite) serializes
// item_number and slug allocation per workspace for the transaction's whole
// lifetime. A caller-owned transaction that wants the retry must re-run its
// own transaction.
//
// Returns the created item read back inside the tx, so the caller can consume
// its committed slug / item_number / seq (DR-14 fanout) without a second
// round-trip after COMMIT.
//
// opts carries WithPlanLimit from CreateItem (BUG-2808); the tests pass none.
// The copy path does not come through here: it calls createItemTxWithID with
// no options and checks its own limit with CheckLimitTx.
func (s *Store) createItemTx(tx *sql.Tx, workspaceID, collectionID string, input models.ItemCreate, opts ...MintOption) (*models.Item, error) {
	return s.createItemTxWithID(tx, newID(), workspaceID, collectionID, input, resolveMintOptions(opts))
}

// createItemTxWithID is createItemTx with the destination item's id supplied
// by the caller instead of minted inside.
//
// Its callers are createItemTx, which mints the id, and
// CopyItemAcrossWorkspaces (PLAN-2357 / DR-9 / DR-11), the one caller that
// supplies it. The copy has to hand the attachment planner the destination
// item id BEFORE the item row exists, because every cloned attachment row must
// carry item_id from the outset — never transiently NULL, since a NULL-item_id
// row is a permanent un-reclaimable orphan (see AttachmentCopyRequest.DryRun's
// doc). Minting the id in the orchestration and passing it down is the only
// way to satisfy both that ordering and DR-9a's "the version row and the
// wiki-link index are built from the POST-rewrite content".
//
// createItemTx also delegates here, with a minted id and its options.
//
// An empty id is filled in, so a caller that has no opinion behaves exactly
// like createItemTx called with no options. The id is NOT validated for
// uniqueness here — the items primary key does that, and a collision (a
// caller re-using an id) surfaces as a unique violation that rolls the
// caller's transaction back.
func (s *Store) createItemTxWithID(tx *sql.Tx, id, workspaceID, collectionID string, input models.ItemCreate, mint mintOptions) (*models.Item, error) {
	// Validate assignment scope before writing — parity with CreateItem, but
	// read through the tx so it sees the caller's uncommitted membership /
	// role writes and is serialized with them.
	//
	// On SQLite this (and the slug scan below) now runs under the db-wide
	// BEGIN IMMEDIATE write lock, where pre-extraction CreateItem ran it on
	// the pool before opening its transaction. Both probes are single indexed
	// COUNT lookups and only run when an assignee / agent role is actually
	// set, and the widening is the same tradeoff store.go's DSN comment
	// already accepts for UpdateItem's in-lock slug-collision check.
	if err := s.validateAssignmentScopeQ(tx, workspaceID, input.AssignedUserID, input.AgentRoleID); err != nil {
		return nil, err
	}

	if id == "" {
		id = newID()
	}
	ts := now()

	fields := input.Fields
	if fields == "" {
		fields = "{}"
	}
	tags := input.Tags
	if tags == "" {
		tags = "[]"
	}
	createdBy := input.CreatedBy
	if createdBy == "" {
		createdBy = "user"
	}
	source := input.Source
	if source == "" {
		source = "web"
	}

	// The parent link below adds a parent edge, so its lock comes first: the
	// order is parent-link -> seq -> parent-children (see
	// acquireWorkspaceParentLinkLock). Nothing above takes a lock.
	if input.LinkParentID != "" {
		if err := s.acquireWorkspaceParentLinkLock(tx, workspaceID); err != nil {
			return nil, err
		}
	}

	// Take the workspace advisory lock BEFORE allocating the slug (Postgres;
	// no-op on SQLite, where BEGIN IMMEDIATE already holds the write lock from
	// the transaction's first statement). The slug scan is a read-modify-write
	// on the workspace's slug space, so it must run under the same lock that
	// serializes the workspace's creators — otherwise two concurrent creates of
	// the same title both scan "foo" as free and one fails the unique
	// constraint. Same lock key insertItemTx takes below; advisory xact locks
	// are re-entrant within a transaction, so taking it twice — or a third time
	// from an outer orchestrator holding both workspaces' locks — is harmless.
	if err := s.acquireWorkspaceSeqLock(tx, workspaceID); err != nil {
		return nil, err
	}

	// BUG-3407: the caller validated these fields before this lock. If the
	// schema it validated against has moved since, every key (all are set on
	// a create) is re-checked against the schema as it stands under the lock.
	// With no claim the blob is not even decoded: the store's contract for
	// such callers (and its own guards, which run later) is unchanged.
	if input.ValidatedSchema != nil {
		set, err := decodeFieldsBlob(fields)
		if err != nil {
			return nil, fmt.Errorf("decode fields: %w", err)
		}
		if err := s.revalidateIfSchemaMovedTx(tx, collectionID, input.ValidatedSchema, set); err != nil {
			return nil, err
		}
	}

	// BUG-3812: the unique_scope check, under the same lock, so a concurrent
	// create of the same value is either committed and seen or not yet inserted.
	if err := s.checkUniqueTx(tx, collectionID, "", input.UniqueCheck); err != nil {
		return nil, err
	}

	// The plan limit is decided here, under the lock every item insert in this
	// workspace takes, so a concurrent create's row is either committed and
	// counted or not yet inserted (BUG-2808). The cross-workspace copy counts under
	// the same lock with CheckLimitTx and passes no option.
	if mint.planLimit {
		if err := s.enforceWorkspaceLimitTx(tx, workspaceID, "items_per_workspace"); err != nil {
			return nil, err
		}
	}

	baseSlug := slugify(input.Title)
	if baseSlug == "" {
		baseSlug = "untitled"
	}
	slug, err := s.uniqueSlugQ(tx, "items", "workspace_id", workspaceID, baseSlug)
	if err != nil {
		return nil, fmt.Errorf("unique slug: %w", err)
	}

	if err := s.insertItemTx(tx, id, workspaceID, collectionID, slug, ts, fields, tags, createdBy, source, input); err != nil {
		return nil, fmt.Errorf("insert item: %w", err)
	}

	// BUG-5588: the parent link commits with the item, and with whatever
	// AfterWriteTx records. Before the read-back, because the link advances
	// the item's seq: the one item.created event and the hooks below see the
	// final row, and no item.updated follows. The item was inserted by this
	// transaction, so no one else can have moved its parent and
	// errParentSetChanged cannot occur.
	if input.LinkParentID != "" {
		if _, err := s.setParentLinkTx(tx, workspaceID, id, input.LinkParentID, createdBy, input.ActorUserID); err != nil {
			return nil, err
		}
	}

	item, err := s.getItemTx(tx, id)
	if err != nil {
		return nil, err
	}
	if item == nil {
		return nil, fmt.Errorf("created item %s not readable in transaction", id)
	}

	// The choke point (SPEC-3 / TASK-2658): the item.created event is written
	// to the outbox on THIS transaction, so it commits with the row it
	// describes or not at all. Placed after the in-transaction read-back
	// because the event must carry what the database actually holds, not what
	// the caller asked for.
	//
	// A failure here fails the create. That is not incidental — an outbox
	// write that degrades to best-effort would look durable while
	// reintroducing exactly the lost-event window the outbox exists to close.
	if err := s.emitItemEventTx(tx, kernelevents.ItemCreated, item, nil, ""); err != nil {
		return nil, err
	}
	// Same transaction, same reason: the owed evaluation commits with the
	// item or not at all (TASK-3117). No-op when no provider is configured.
	if err := s.enqueueDecisionJobsTx(tx, item.WorkspaceID, item.ID, item.CollectionID); err != nil {
		return nil, err
	}
	// TASK-3937: an item created with an assignee tells them, here rather
	// than in tryCreateItem so a cross-workspace copy is covered too.
	if input.AssignedUserID != nil {
		if err := s.enqueueAssignedNotificationTx(tx, item, *input.AssignedUserID, input.ActorUserID, item.CreatedBy == "agent"); err != nil {
			return nil, err
		}
	}
	// TASK-3585: the caller's last word inside this transaction.
	if input.AfterWriteTx != nil {
		if err := input.AfterWriteTx(tx, item); err != nil {
			return nil, err
		}
	}
	return item, nil
}

// getCollectionSlugTx reads collections.slug for a collection_id
// inside the supplied tx. Tiny helper used by the wiki-link cascade
// hooks that need the slug to build collection-qualified link keys.
func (s *Store) getCollectionSlugTx(tx *sql.Tx, collectionID string) (string, error) {
	var slug string
	if err := tx.QueryRow(s.q(`SELECT slug FROM collections WHERE id = ?`), collectionID).Scan(&slug); err != nil {
		return "", err
	}
	return slug, nil
}

// IsUniqueViolation is the exported form of isUniqueViolation, for HTTP
// handlers that have to turn a store error into a 409 without re-implementing
// the heuristic.
//
// Exported in TASK-2365 rather than duplicated at the call site: the
// cross-workspace copy endpoint needs exactly this test, and a second copy of
// the same two magic strings is a place for the two to drift.
// It is a string match rather than a SQLSTATE/driver-type check because
// internal/store is driver-agnostic and both drivers sit behind database/sql;
// the strings are stable parts of each engine's user-facing error text.
func IsUniqueViolation(err error) bool { return isUniqueViolation(err) }

// isUniqueViolation checks whether an error is a unique constraint violation.
// Works for both SQLite (UNIQUE constraint failed) and PostgreSQL (duplicate key).
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") ||
		strings.Contains(msg, "duplicate key value violates unique constraint")
}

// isForeignKeyViolation is isUniqueViolation's twin for a foreign-key refusal
// (SQLite: FOREIGN KEY constraint failed; PostgreSQL: violates foreign key constraint).
func isForeignKeyViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "FOREIGN KEY constraint failed") ||
		strings.Contains(msg, "violates foreign key constraint")
}

func (s *Store) GetItem(id string) (*models.Item, error) {
	return s.GetItemQ(s.db, id)
}

// GetItemQ is GetItem parameterized over its executor, so the same read can
// run against the pool or on an in-flight transaction's connection (see
// Queryer). getItemTx and the cross-workspace copy's authorization callback
// are the transaction-side callers.
func (s *Store) GetItemQ(q Queryer, id string) (*models.Item, error) {
	item, err := s.getItemScanQ(q, id, false)
	if err != nil {
		return nil, fmt.Errorf("get item: %w", err)
	}
	return item, nil
}

// getItemTx is the in-transaction variant of GetItem. Used by
// UpdateItemWithPreCheck to re-read the parent under the workspace +
// parent-children locks so the invariant precheck classifies the
// transition against a snapshot that's stable for the rest of the tx
// Soft-deleted items are excluded, matching
// GetItem's contract.
func (s *Store) getItemTx(tx *sql.Tx, id string) (*models.Item, error) {
	item, err := s.getItemScanQ(tx, id, false)
	if err != nil {
		return nil, fmt.Errorf("get item (tx): %w", err)
	}
	return item, nil
}

// contentStateSQL is the SELECT-list expression behind models.Item.ContentState
// (BUG-3000): it reports that items.content is BEHIND the item's live
// collaborative document.
//
// EXISTS, not MAX. The op-log's (item_id, id) index (migration 050) makes this a
// seek that stops at the FIRST qualifying row, where the sweeper's
// ListDormantOpLogItemsBefore has to aggregate MAX(u.id) across the whole per-item
// range. Same index, different cost class — which is why the sweeper's shape is the
// wrong precedent to copy here even though it is the obvious one. That distinction
// is what makes this affordable on a LIST, where an aggregate would not be.
//
// COALESCE(..., 0) treats a NULL watermark — never flushed — as "everything in the
// op-log is unflushed", which is what it means: ids are positive.
//
// It requires the items table aliased as `i`, which every query using it already
// does. It is spliced ONLY where a real content column is selected; see
// models.Item.ContentState for why a query selecting an empty-string literal for
// content must not carry it.
//
// RECEIPT (BUG-3000). ListItems over 200 items, SQLite, best-of-5 per shape,
// measured WITH the predicate and again with it replaced by an empty-string literal
// — the counterfactual, because a one-armed timing cannot attribute cost:
//
//	op-log rows   with        without
//	0             2.44ms      3.58ms
//	2,000         4.00ms      2.86ms
//	20,000        3.81ms      3.27ms
//
// The arms are INDISTINGUISHABLE: they overlap, and at 0 rows the arm without the
// predicate was the slower one. Run-to-run variance (~1.5ms) exceeds any systematic
// difference, so the honest statement is that the cost is BELOW THE NOISE FLOOR at
// this scale — not that it is zero.
//
// What the measurement does NOT cover, and where it would be worth redoing: SQLite
// rather than Postgres; per-item op-logs far beyond 100 rows (the EXISTS stops at
// the first qualifying row, so depth should not matter, but that is the argument
// rather than the measurement); a store under concurrent load; and lists far larger
// than 200 items.
//
// Error direction is benign either way: the predicate is read-only and its only
// consequence is an extra index seek per row.
//
// ONLY CONTENT-BEARING ROWS COUNT (BUG-3124). SyncStep1 frames, empty updates and
// byte-identical re-sends are persisted but marked content_bearing = 0 at append
// (yjs_content_bearing.go), because they cannot change the document and used to
// keep an item "pending" forever after its tab closed. This changes the cost
// argument above: the EXISTS still stops at the first qualifying row, but it now
// steps over non-content rows above the watermark to find one, so its worst case
// is an item whose unflushed tail is long and entirely non-content. The receipt
// above predates the filter and was not re-measured.
var contentStateSQL = contentStateSQLFor("i")

// contentStateSQLFor is contentStateSQL for a query that aliases the items table
// as something other than `i` — the backlink queries call it `s`, since the row
// they describe is the SOURCE item of a link (BUG-3033).
//
// A function rather than a second copy: two hand-maintained spellings of this
// predicate would be two chances to drift, and a predicate that disagreed with
// itself between doors is the shape of the defect this whole family is about.
func contentStateSQLFor(alias string) string {
	// Set-aside rows first (BUG-3244): when an item has both, the edits no tab
	// can recover are the claim a reader must not miss, and set-aside rows do
	// not depend on the watermark, so a tab stamping it cannot clear them.
	return `CASE WHEN ` + setAsideExistsSQLFor(alias) +
		` THEN 'superseded_set_aside' WHEN ` + pendingFlushExistsSQLFor(alias) +
		` THEN 'applied_pending_flush' ELSE '' END`
}

// pendingFlushExistsSQLFor is the BUG-3000 half of contentStateSQLFor on its
// own: unflushed content-bearing op-log rows. A door that must ask about the
// op-log alone uses it, because contentStateSQLFor reports set-aside first and
// so cannot say whether an item holding both ALSO has op-log rows pending.
func pendingFlushExistsSQLFor(alias string) string {
	return `EXISTS (
			SELECT 1 FROM item_yjs_updates u
			WHERE u.item_id = ` + alias + `.id
			  AND u.id > COALESCE(` + alias + `.content_flushed_op_log_id, 0)
			  AND u.content_bearing = TRUE
		)`
}

// setAsideExistsSQLFor is the BUG-3244 half: rows a schema rebuild set aside.
func setAsideExistsSQLFor(alias string) string {
	return `EXISTS (
			SELECT 1 FROM item_yjs_updates_set_aside sa
			WHERE sa.item_id = ` + alias + `.id
		)`
}

// getItemScanQ is the one item-row scan behind GetItem, getItemTx and
// GetItemIncludeDeleted — identical SELECT and hydration, differing only in
// executor and in whether soft-deleted rows are visible. (nil, nil) on no row.
// itemSnapshotSelect is the full joined item read, WITHOUT its WHERE clause.
// getItemScanQ appends `WHERE i.id = ?`; outboxMemberSnapshotsTx appends an
// `IN (...)` list. One definition, so a batched snapshot can never differ in
// shape from a single one (BUG-2718): the outbox's slice-diff comparison
// depends on every item snapshot being the same projection. Scan it with
// scanItemSnapshot, which reads exactly these columns in this order.
var itemSnapshotSelect = `
		SELECT i.id, i.workspace_id, i.collection_id, i.title, i.slug, i.content, ` + contentStateSQL + `, i.fields, i.tags,
		       i.pinned, i.sort_order, i.parent_id, i.assigned_user_id, i.agent_role_id, i.role_sort_order,
		       i.created_by, i.last_modified_by, i.source,
		       i.item_number, i.seq, i.created_at, i.updated_at, i.deleted_at,
		       c.slug, c.name, c.icon, c.prefix,
		       COALESCE(au.name, ''), COALESCE(au.email, ''),
		       COALESCE(ar.name, ''), COALESCE(ar.slug, ''), COALESCE(ar.icon, '')
		FROM items i
		JOIN collections c ON c.id = i.collection_id
		LEFT JOIN users au ON au.id = i.assigned_user_id
		LEFT JOIN agent_roles ar ON ar.id = i.agent_role_id`

// scanItemSnapshot scans one itemSnapshotSelect row and hydrates it exactly as
// a single-item read does. sql.ErrNoRows is returned unwrapped.
func scanItemSnapshot(row interface{ Scan(dest ...any) error }) (*models.Item, error) {
	var item models.Item
	var createdAt, updatedAt string
	var deletedAt *string
	var pinned bool
	if err := row.Scan(
		&item.ID, &item.WorkspaceID, &item.CollectionID, &item.Title, &item.Slug,
		&item.Content, &item.ContentState, &item.Fields, &item.Tags,
		&pinned, &item.SortOrder, &item.ParentID, &item.AssignedUserID, &item.AgentRoleID, &item.RoleSortOrder,
		&item.CreatedBy, &item.LastModifiedBy, &item.Source,
		&item.ItemNumber, &item.Seq, &createdAt, &updatedAt, &deletedAt,
		&item.CollectionSlug, &item.CollectionName, &item.CollectionIcon, &item.CollectionPrefix,
		&item.AssignedUserName, &item.AssignedUserEmail,
		&item.AgentRoleName, &item.AgentRoleSlug, &item.AgentRoleIcon,
	); err != nil {
		return nil, err
	}
	item.Pinned = pinned
	item.CreatedAt = parseTime(createdAt)
	item.UpdatedAt = parseTime(updatedAt)
	item.DeletedAt = parseTimePtr(deletedAt)
	hydrateItemComputedMetadata(&item)
	return &item, nil
}

func (s *Store) getItemScanQ(q Queryer, id string, includeDeleted bool) (*models.Item, error) {
	query := itemSnapshotSelect + `
		WHERE i.id = ?`
	if !includeDeleted {
		query += ` AND i.deleted_at IS NULL`
	}
	item, err := scanItemSnapshot(q.QueryRow(s.q(query), id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return item, nil
}

func (s *Store) GetItemBySlug(workspaceID, slug string) (*models.Item, error) {
	var id string
	err := s.db.QueryRow(s.q(`
		SELECT id FROM items
		WHERE workspace_id = ? AND slug = ? AND deleted_at IS NULL
	`), workspaceID, slug).Scan(&id)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get item by slug: %w", err)
	}
	return s.GetItem(id)
}

// GetItemByRef looks up a live item by PREFIX-NUMBER. A prefix miss resolves
// through an immutable ref alias or a durable move-log entry naming a former
// collection whose current prefix matches, including deleted collections.
func (s *Store) GetItemByRef(workspaceID, prefix string, number int) (*models.Item, error) {
	id, err := s.itemRefIDQ(s.db, workspaceID, prefix, number, linkScope{}, false, true)
	if err != nil || id == "" {
		return nil, err
	}
	return s.GetItem(id)
}

// ResolveItem tries UUID, then PREFIX-NUMBER ref, then an ordinary slug.
// A current ref wins over a colliding slug, including lowercase typed refs.
// Ref-shaped identifiers containing any uppercase rune may use ref history;
// their misses are terminal so canonical refs cannot reach another item by slug.
// With no uppercase rune, try only the exact current ref, then the exact,
// case-sensitive slug. Never use ref history or a number fallback (BUG-4119).
func (s *Store) ResolveItem(workspaceID, identifier string) (*models.Item, error) {
	// Try UUID lookup first (8-4-4-4-12 hex format)
	if isUUID(identifier) {
		item, err := s.GetItem(identifier)
		if err != nil {
			return nil, err
		}
		if item != nil && item.WorkspaceID == workspaceID {
			return item, nil
		}
	}
	if prefix, number, ok := parseItemRef(identifier); ok {
		if itemIdentifierHasUpper(identifier) {
			return s.GetItemByRef(workspaceID, prefix, number)
		}
		id, err := s.itemRefIDQ(s.db, workspaceID, prefix, number, linkScope{}, false, false)
		if err != nil {
			return nil, err
		}
		if id != "" {
			return s.GetItem(id)
		}
	}
	// Fall back to slug lookup
	return s.GetItemBySlug(workspaceID, identifier)
}

// isUUID checks if a string looks like a UUID (8-4-4-4-12 hex).
func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
		} else if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// ResolveItemIncludeDeleted is like ResolveItem but includes soft-deleted items.
func (s *Store) ResolveItemIncludeDeleted(workspaceID, slugOrRef string) (*models.Item, error) {
	// UUID lookup first, mirroring ResolveItem — but include-deleted so a
	// bulk restore (TASK-1674) can resolve archived rows by id.
	if isUUID(slugOrRef) {
		item, err := s.GetItemIncludeDeleted(slugOrRef)
		if err != nil {
			return nil, err
		}
		if item != nil && item.WorkspaceID == workspaceID {
			return item, nil
		}
	}
	if prefix, number, ok := parseItemRef(slugOrRef); ok {
		// Include-deleted resolution has always used current refs only, even
		// for uppercase input. HTTP show can separately try live move history.
		id, err := s.itemRefIDQ(s.db, workspaceID, prefix, number, linkScope{}, true, false)
		if err != nil {
			return nil, err
		}
		if id != "" {
			return s.GetItemIncludeDeleted(id)
		}
		if itemIdentifierHasUpper(slugOrRef) {
			return nil, nil
		}
	}

	return s.GetItemBySlugIncludeDeleted(workspaceID, slugOrRef)
}

// itemIdentifierHasUpper inspects the original spelling before ref parsing
// uppercases it. A mixed-case identifier follows the canonical-ref policy.
func itemIdentifierHasUpper(identifier string) bool {
	for _, r := range identifier {
		if unicode.IsUpper(r) {
			return true
		}
	}
	return false
}

// ParseItemRef parses "PREFIX-123" into ("PREFIX", 123, true).
// Returns false if the string is not a valid item ref.
// Case-insensitive: "task-5", "Task-5", and "TASK-5" all parse to ("TASK", 5, true).
func ParseItemRef(s string) (string, int, bool) {
	return parseItemRef(s)
}

// parseItemRef parses "PREFIX-123" into ("PREFIX", 123, true).
// Returns false if the string is not a valid item ref.
// Case-insensitive: "task-5", "Task-5", and "TASK-5" all parse to ("TASK", 5, true).
func parseItemRef(s string) (string, int, bool) {
	s = strings.ToUpper(s)
	idx := strings.LastIndex(s, "-")
	if idx <= 0 || idx == len(s)-1 {
		return "", 0, false
	}
	prefix := s[:idx]
	// ONE definition of a valid prefix, shared with every door that can put
	// one on a collection (BUG-2943). This used to require A-Z and nothing
	// else, while the generator admitted any first byte — so a collection
	// named "TEMP Rook A 2870" got the prefix "TRA2" and every item in it
	// printed an issue ID this parser then refused, falling through to a slug
	// lookup that cannot match one. Widening here rather than rewriting those
	// prefixes is what makes the fix migration-free: an existing "AB1"
	// resolves the moment this ships, and nobody's stored identifier changes.
	if !collections.IsValidPrefix(prefix) {
		return "", 0, false
	}
	numStr := s[idx+1:]
	num := 0
	for _, c := range numStr {
		if c < '0' || c > '9' {
			return "", 0, false
		}
		num = num*10 + int(c-'0')
		// OVERFLOW IS A WRONG ANSWER, NOT A BIG ONE (TASK-2878). This
		// accumulates into a machine int with no bound, so
		// "TASK-18446744073709551617" wraps to 1 and resolves to TASK-1 — a
		// caller-supplied ref canonicalising to a DIFFERENT item, which is
		// exactly the corruption relation referent validation exists to stop.
		// The cap is far above any real item number and below the wrap point,
		// so a value past it is rejected rather than silently reinterpreted.
		if num > maxItemNumber {
			return "", 0, false
		}
	}
	if num == 0 {
		return "", 0, false
	}
	return prefix, num, true
}

// maxItemNumber bounds the numeric half of an issue ref. Item numbers are
// per-workspace sequence values; a workspace reaching two billion items has
// problems this constant is not the place to solve.
const maxItemNumber = 1 << 31

// parseItemNumber parses a bare numeric string (e.g. "843") into a positive
// item number. Returns false for empty strings, non-digit input, zero, or
// values exceeding a sane upper bound (999999 — items_workspace_number is
// workspace-global so this comfortably fits any real workspace).
//
// Used by Search() to support "type a number, get the item" — a workspace
// has at most one item with any given item_number (unique index on
// (workspace_id, item_number)) so this resolves to a single direct hit.
// See BUG-910.
func parseItemNumber(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	num := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, false
		}
		num = num*10 + int(c-'0')
		if num > 999999 {
			return 0, false
		}
	}
	if num == 0 {
		return 0, false
	}
	return num, true
}

// GetItemIncludeDeleted finds an item by id including soft-deleted
// items. Used by code paths that need to act on records the user
// already owns even though the parent item has been moved to trash —
// the most common case is the Settings → Storage attachment list,
// where attachments survive a soft-deleted parent (so the user can
// see what's still consuming quota and decide whether to delete the
// blob). The visibility check still keys off the (still-set)
// collection_id, so soft-deleting an item doesn't escalate access.
func (s *Store) GetItemIncludeDeleted(id string) (*models.Item, error) {
	return s.GetItemIncludeDeletedQ(s.db, id)
}

// GetItemIncludeDeletedQ is GetItemIncludeDeleted parameterized over its
// executor (see Queryer).
func (s *Store) GetItemIncludeDeletedQ(q Queryer, id string) (*models.Item, error) {
	item, err := s.getItemScanQ(q, id, true)
	if err != nil {
		return nil, fmt.Errorf("get item (include deleted): %w", err)
	}
	return item, nil
}

// GetItemsByIDsIncludeDeleted fetches items (soft-deleted included) for the
// given IDs in ONE `WHERE id IN (...)` query, keyed by item ID. It replaces
// the per-row GetItemIncludeDeleted N+1 the dashboard's recent-activity
// enrichment used to run once per activity row (BUG-2002). The rich-text body
// is omitted — the only consumers read title/slug/ref/collection + the
// visibility inputs, never the markdown body. IDs with no matching row are
// simply absent from the map.
func (s *Store) GetItemsByIDsIncludeDeleted(ids []string) (map[string]*models.Item, error) {
	result := make(map[string]*models.Item, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	rows, err := s.db.Query(s.q(fmt.Sprintf(`
		-- BUG-3000: NO contentStateSQL here. This query selects '' for content
		-- (dashboard batching needs the metadata, not the body), and a staleness marker
		-- on an empty body would be a false signal about content this query never
		-- returns. The marker is spliced only where a real content column is.
		SELECT i.id, i.workspace_id, i.collection_id, i.title, i.slug, '', i.fields, i.tags,
		       i.pinned, i.sort_order, i.parent_id, i.assigned_user_id, i.agent_role_id, i.role_sort_order,
		       i.created_by, i.last_modified_by, i.source,
		       i.item_number, i.seq, i.created_at, i.updated_at, i.deleted_at,
		       c.slug, c.name, c.icon, c.prefix,
		       COALESCE(au.name, ''), COALESCE(au.email, ''),
		       COALESCE(ar.name, ''), COALESCE(ar.slug, ''), COALESCE(ar.icon, '')
		FROM items i
		JOIN collections c ON c.id = i.collection_id
		LEFT JOIN users au ON au.id = i.assigned_user_id
		LEFT JOIN agent_roles ar ON ar.id = i.agent_role_id
		WHERE i.id IN (%s)
	`, strings.Join(placeholders, ","))), args...)
	if err != nil {
		return nil, fmt.Errorf("get items by ids (include deleted): %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var item models.Item
		var createdAt, updatedAt string
		var deletedAt *string
		var pinned bool
		if err := rows.Scan(
			&item.ID, &item.WorkspaceID, &item.CollectionID, &item.Title, &item.Slug,
			&item.Content, &item.Fields, &item.Tags,
			&pinned, &item.SortOrder, &item.ParentID, &item.AssignedUserID, &item.AgentRoleID, &item.RoleSortOrder,
			&item.CreatedBy, &item.LastModifiedBy, &item.Source,
			&item.ItemNumber, &item.Seq, &createdAt, &updatedAt, &deletedAt,
			&item.CollectionSlug, &item.CollectionName, &item.CollectionIcon, &item.CollectionPrefix,
			&item.AssignedUserName, &item.AssignedUserEmail,
			&item.AgentRoleName, &item.AgentRoleSlug, &item.AgentRoleIcon,
		); err != nil {
			return nil, err
		}
		item.Pinned = pinned
		item.CreatedAt = parseTime(createdAt)
		item.UpdatedAt = parseTime(updatedAt)
		item.DeletedAt = parseTimePtr(deletedAt)
		hydrateItemComputedMetadata(&item)
		itemCopy := item
		result[item.ID] = &itemCopy
	}
	return result, rows.Err()
}

// GetItemBySlugIncludeDeleted finds an item by slug including soft-deleted items.
// Used for restore operations where the item is archived.
func (s *Store) GetItemBySlugIncludeDeleted(workspaceID, slug string) (*models.Item, error) {
	var item models.Item
	var createdAt, updatedAt string
	var deletedAt *string
	var pinned bool

	err := s.db.QueryRow(s.q(`
		SELECT i.id, i.workspace_id, i.collection_id, i.title, i.slug, i.content, `+contentStateSQL+`, i.fields, i.tags,
		       i.pinned, i.sort_order, i.parent_id, i.assigned_user_id, i.agent_role_id, i.role_sort_order,
		       i.created_by, i.last_modified_by, i.source,
		       i.item_number, i.seq, i.created_at, i.updated_at, i.deleted_at,
		       c.slug, c.name, c.icon, c.prefix,
		       COALESCE(au.name, ''), COALESCE(au.email, ''),
		       COALESCE(ar.name, ''), COALESCE(ar.slug, ''), COALESCE(ar.icon, '')
		FROM items i
		JOIN collections c ON c.id = i.collection_id
		LEFT JOIN users au ON au.id = i.assigned_user_id
		LEFT JOIN agent_roles ar ON ar.id = i.agent_role_id
		WHERE i.workspace_id = ? AND i.slug = ?
	`), workspaceID, slug).Scan(
		&item.ID, &item.WorkspaceID, &item.CollectionID, &item.Title, &item.Slug,
		&item.Content, &item.ContentState, &item.Fields, &item.Tags,
		&pinned, &item.SortOrder, &item.ParentID, &item.AssignedUserID, &item.AgentRoleID, &item.RoleSortOrder,
		&item.CreatedBy, &item.LastModifiedBy, &item.Source,
		&item.ItemNumber, &item.Seq, &createdAt, &updatedAt, &deletedAt,
		&item.CollectionSlug, &item.CollectionName, &item.CollectionIcon, &item.CollectionPrefix,
		&item.AssignedUserName, &item.AssignedUserEmail,
		&item.AgentRoleName, &item.AgentRoleSlug, &item.AgentRoleIcon,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get item by slug (include deleted): %w", err)
	}

	item.Pinned = pinned
	item.CreatedAt = parseTime(createdAt)
	item.UpdatedAt = parseTime(updatedAt)
	item.DeletedAt = parseTimePtr(deletedAt)
	hydrateItemComputedMetadata(&item)
	return &item, nil
}

func (s *Store) ListItems(workspaceID string, params models.ItemListParams) ([]models.Item, error) {
	return s.listItemsQ(s.db, workspaceID, params)
}

// ListItemsQ is ListItems on a caller-supplied executor, so it can read inside
// a snapshot transaction (BUG-3659). Only the plain listing: search, field
// filters and the non-terminal filter read through helpers that use the pool,
// so a call asking for them is refused rather than half on the executor. The
// same goes for `completed` in the day filters or order on a non-pool executor.
func (s *Store) ListItemsQ(q Queryer, workspaceID string, params models.ItemListParams) ([]models.Item, error) {
	if strings.TrimSpace(params.Search) != "" || len(params.Fields) > 0 || params.NonTerminal {
		return nil, fmt.Errorf("ListItemsQ: search, field filters and NonTerminal are not supported on an executor")
	}
	if q != Queryer(s.db) && namesCompleted(params) {
		return nil, fmt.Errorf("ListItemsQ: completed filters need the live pool, not a snapshot executor")
	}
	// A sort on a field ranks select values from the collection schemas, read
	// through the pool (BUG-4400): on a snapshot executor that would pair the
	// snapshot's items with live schemas, so it is refused like `completed`.
	if q != Queryer(s.db) && len(sortFieldKeys(params.Sort)) > 0 {
		return nil, fmt.Errorf("ListItemsQ: a sort on a field needs the live pool, not a snapshot executor")
	}
	return s.listItemsQ(q, workspaceID, params)
}

// namesCompleted reports whether the day filters or order read `completed`,
// whose expression is built from the collection schema through the pool.
func namesCompleted(params models.ItemListParams) bool {
	if params.OrderByDay == "completed" {
		return true
	}
	for _, fr := range params.FieldRanges {
		if fr.Key == "completed" {
			return true
		}
	}
	for _, sp := range params.FieldSpans {
		if sp.StartKey == "completed" || sp.EndKey == "completed" {
			return true
		}
	}
	return false
}

func (s *Store) listItemsQ(q Queryer, workspaceID string, params models.ItemListParams) ([]models.Item, error) {
	// Non-nil empty CollectionIDs means "no visible collections" — return
	// empty results immediately, unless ItemIDs are also provided (item-level
	// grants may still allow access to specific items even without full
	// collection access).
	if params.CollectionIDs != nil && len(params.CollectionIDs) == 0 && len(params.ItemIDs) == 0 {
		return nil, nil
	}

	// When search is specified, use FTS. Whitespace-only input is treated as
	// "no search filter" (would otherwise sanitize to empty and crash SQLite
	// FTS5 with "syntax error near \"\"" — see BUG-818).
	if strings.TrimSpace(params.Search) != "" {
		return s.listItemsFTS(workspaceID, params)
	}

	// NoContent swaps the rich-text body column for an empty literal so
	// count/summary scans (e.g. the dashboard builder) don't load every
	// item's full markdown. scanItems still scans the same column count;
	// item.Content just comes back empty (BUG-2002).
	contentCol := "i.content"
	// The marker tracks the CONTENT column, not the row (BUG-3000). When this
	// query is asked to omit the body, it must not claim the omitted body is
	// stale — so the two are set together and can never disagree.
	stateCol := contentStateSQL
	if params.NoContent {
		contentCol = "''"
		stateCol = "''"
	}
	query := `
		SELECT i.id, i.workspace_id, i.collection_id, i.title, i.slug, ` + contentCol + `, ` + stateCol + `, i.fields, i.tags,
		       i.pinned, i.sort_order, i.parent_id, i.assigned_user_id, i.agent_role_id, i.role_sort_order,
		       i.created_by, i.last_modified_by, i.source,
		       i.item_number, i.seq, i.created_at, i.updated_at,
		       c.slug, c.name, c.icon, c.prefix,
		       COALESCE(au.name, ''), COALESCE(au.email, ''),
		       COALESCE(ar.name, ''), COALESCE(ar.slug, ''), COALESCE(ar.icon, ''), i.deleted_at
		FROM items i
		JOIN collections c ON c.id = i.collection_id
		LEFT JOIN users au ON au.id = i.assigned_user_id
		LEFT JOIN agent_roles ar ON ar.id = i.agent_role_id
		WHERE i.workspace_id = ?
	`
	args := []interface{}{workspaceID}

	if !params.IncludeArchived {
		query += " AND i.deleted_at IS NULL"
	}
	// A soft-deleted collection leaves its items live (BUG-3425): every
	// reader leaves them out unless it opts in.
	if !params.IncludeDeletedCollections {
		query += " AND c.deleted_at IS NULL"
	}

	if params.CollectionSlug != "" {
		query += " AND c.slug = ?"
		args = append(args, params.CollectionSlug)
	}
	// Scope, not permission: ANDed on its own, never part of the
	// CollectionIDs/ItemIDs pair below (BUG-2631).
	if params.ScopeCollectionID != "" {
		query += " AND i.collection_id = ?"
		args = append(args, params.ScopeCollectionID)
	}

	if len(params.CollectionIDs) > 0 && len(params.ItemIDs) > 0 {
		// Guest with both collection-level and item-level grants:
		// item must be in a fully-granted collection OR be a specifically granted item
		collPlaceholders := make([]string, len(params.CollectionIDs))
		for i, id := range params.CollectionIDs {
			collPlaceholders[i] = "?"
			args = append(args, id)
		}
		itemPlaceholders := make([]string, len(params.ItemIDs))
		for i, id := range params.ItemIDs {
			itemPlaceholders[i] = "?"
			args = append(args, id)
		}
		query += " AND (i.collection_id IN (" + strings.Join(collPlaceholders, ",") + ") OR i.id IN (" + strings.Join(itemPlaceholders, ",") + "))"
	} else if len(params.CollectionIDs) > 0 {
		placeholders := make([]string, len(params.CollectionIDs))
		for i, id := range params.CollectionIDs {
			placeholders[i] = "?"
			args = append(args, id)
		}
		query += " AND i.collection_id IN (" + strings.Join(placeholders, ",") + ")"
	} else if len(params.ItemIDs) > 0 {
		// Guest with only item-level grants (no collection-level grants)
		placeholders := make([]string, len(params.ItemIDs))
		for i, id := range params.ItemIDs {
			placeholders[i] = "?"
			args = append(args, id)
		}
		query += " AND i.id IN (" + strings.Join(placeholders, ",") + ")"
	}

	if params.Tag != "" {
		tagExpr, tagArg := s.dialect.JSONArrayContains("i.tags", params.Tag)
		query += " AND " + tagExpr
		args = append(args, tagArg)
	}

	if params.ParentID != "" {
		query += " AND i.parent_id = ?"
		args = append(args, params.ParentID)
	}

	if params.Unparented {
		query += " AND " + unparentedItemPredicate
	}

	if params.AssignedUserID != "" {
		query += " AND i.assigned_user_id = ?"
		args = append(args, params.AssignedUserID)
	}

	if params.AgentRoleID != "" {
		query += " AND (i.agent_role_id = ? OR ar.slug = ?)"
		args = append(args, params.AgentRoleID, params.AgentRoleID)
	}

	// Parent link filter via item_links. Joins items so we ignore links pointing
	// to a soft-deleted parent — slug/ref filtering already rejects deleted
	// parents upstream, but raw-UUID input bypasses that path. See BUG-734.
	if params.ParentLinkID != "" {
		query += " AND EXISTS (SELECT 1 FROM item_links il JOIN items p ON p.id = il.target_id AND p.deleted_at IS NULL AND p.workspace_id = il.workspace_id AND il.workspace_id = i.workspace_id JOIN collections pc ON pc.id = p.collection_id AND pc.deleted_at IS NULL WHERE il.source_id = i.id AND il.link_type = 'parent' AND il.target_id = ?)"
		args = append(args, params.ParentLinkID)
	}

	completed, err := s.resolveCompletedDay(workspaceID, params)
	if err != nil {
		return nil, err
	}
	query, args = s.appendFieldFilters(workspaceID, params, completed, query, args)

	// Non-terminal filter (BUG-2001): keep only items whose resolved done
	// field is NOT one of their collection's terminal options. Evaluated
	// per-collection so custom status vocabularies work.
	if params.NonTerminal {
		clause, ntArgs := s.nonTerminalFilter(workspaceID, "i")
		query += " AND " + clause
		args = append(args, ntArgs...)
	}

	// Sorting
	orderSQL, orderArgs, err := s.itemOrder(workspaceID, params, completed)
	if err != nil {
		return nil, err
	}
	query += orderSQL
	args = append(args, orderArgs...)

	// Pagination
	if params.Limit > 0 {
		query, args = s.limitClause(query, args, params.Limit)
		if params.Offset > 0 {
			query += " OFFSET ?"
			args = append(args, params.Offset)
		}
	}

	rows, err := q.Query(s.q(query), args...)
	if err != nil {
		return nil, fmt.Errorf("list items: %w", err)
	}
	defer rows.Close()

	return scanItems(rows)
}

// ListWorkspaceTags returns the distinct tags used across a workspace's items
// with the number of (non-archived) items carrying each, ordered by count
// desc then tag asc.
//
// collectionIDs / itemIDs are the same permission filters ListItems takes and
// carry identical semantics: nil collectionIDs means no restriction (admins /
// owners); a non-nil empty collectionIDs with no itemIDs means "no visible
// collections" and returns an empty result. When both are non-empty (a guest
// with collection- and item-level grants) the filters are OR'd, matching
// ListItems exactly so tag counts can never leak items the caller can't see.
func (s *Store) ListWorkspaceTags(workspaceID string, collectionIDs, itemIDs []string) ([]models.TagCount, error) {
	if collectionIDs != nil && len(collectionIDs) == 0 && len(itemIDs) == 0 {
		return []models.TagCount{}, nil
	}

	fromExpr, valueExpr := s.dialect.JSONArrayElements("i.tags", "je")
	// Grouped as TEXT (TASK-3539): SQLite's json_each keeps a number's type,
	// so tags [1] and ["1"] were two groups that both scan to the string "1",
	// and the web's tag lists are keyed by it. Postgres's elements are text
	// already, so the cast changes nothing there.
	valueExpr = "CAST(" + valueExpr + " AS TEXT)"
	// COUNT(DISTINCT i.id), not COUNT(*): the contract is "items carrying the
	// tag". The unnest produces one row per array element, so an item with
	// duplicate tags (e.g. ["ux","ux"] — the write path doesn't enforce
	// per-item uniqueness) would otherwise be counted twice.
	query := `
		SELECT ` + valueExpr + ` AS tag, COUNT(DISTINCT i.id) AS cnt
		FROM items i, ` + fromExpr + `
		WHERE i.workspace_id = ? AND i.deleted_at IS NULL
		  AND EXISTS (SELECT 1 FROM collections c WHERE c.id = i.collection_id AND c.deleted_at IS NULL)`
	args := []interface{}{workspaceID}

	if len(collectionIDs) > 0 && len(itemIDs) > 0 {
		collPlaceholders := make([]string, len(collectionIDs))
		for i, id := range collectionIDs {
			collPlaceholders[i] = "?"
			args = append(args, id)
		}
		itemPlaceholders := make([]string, len(itemIDs))
		for i, id := range itemIDs {
			itemPlaceholders[i] = "?"
			args = append(args, id)
		}
		query += " AND (i.collection_id IN (" + strings.Join(collPlaceholders, ",") + ") OR i.id IN (" + strings.Join(itemPlaceholders, ",") + "))"
	} else if len(collectionIDs) > 0 {
		placeholders := make([]string, len(collectionIDs))
		for i, id := range collectionIDs {
			placeholders[i] = "?"
			args = append(args, id)
		}
		query += " AND i.collection_id IN (" + strings.Join(placeholders, ",") + ")"
	} else if len(itemIDs) > 0 {
		placeholders := make([]string, len(itemIDs))
		for i, id := range itemIDs {
			placeholders[i] = "?"
			args = append(args, id)
		}
		query += " AND i.id IN (" + strings.Join(placeholders, ",") + ")"
	}

	query += " GROUP BY " + valueExpr + " ORDER BY cnt DESC, tag ASC"

	rows, err := s.db.Query(s.q(query), args...)
	if err != nil {
		return nil, fmt.Errorf("list workspace tags: %w", err)
	}
	defer rows.Close()

	tags := []models.TagCount{}
	for rows.Next() {
		var tc models.TagCount
		if err := rows.Scan(&tc.Tag, &tc.Count); err != nil {
			return nil, fmt.Errorf("scan tag count: %w", err)
		}
		tags = append(tags, tc)
	}
	return tags, rows.Err()
}

// ItemIndexParams is the trimmed parameter set for ListItemsIndex.
// It deliberately omits sort/search/pagination/field-filter knobs that the
// "skinny projection" endpoint doesn't expose — the local-first read model
// fetches the entire workspace once and does its own client-side filtering.
type ItemIndexParams struct {
	// CollectionSlug optionally restricts to a single collection by slug.
	CollectionSlug string
	// ScopeCollectionID restricts to one collection by ID, ANDed
	// unconditionally; a scope, not a permission filter. See
	// models.ItemListParams.ScopeCollectionID (BUG-2631).
	ScopeCollectionID string
	// CollectionIDs is the permission filter for visible collections.
	// nil = unfiltered. A non-nil empty slice means "no visible collections"
	// and (combined with empty ItemIDs) returns an empty result immediately,
	// matching ListItems semantics.
	CollectionIDs []string
	// ItemIDs additionally allows specific items through (item-level grants
	// for guests / restricted members).
	ItemIDs []string
	// IncludeArchived returns soft-deleted items when true.
	IncludeArchived bool
	// IncludeUnparentedMetadata projects the structural is_unparented bit.
	// Server handlers set this only for unrestricted callers.
	IncludeUnparentedMetadata bool
}

// ListItemsIndex returns the skinny-projection of items in a workspace —
// every column EXCEPT i.content. Used by the local-first read model
// (PLAN-1343) so the client can hydrate an in-memory + IndexedDB index
// without paying the rich-text body cost.
//
// Deterministic sort: updated_at DESC, id ASC (stable tiebreaker so cursors
// over equal-timestamp items are reproducible).
func (s *Store) ListItemsIndex(workspaceID string, params ItemIndexParams) ([]models.Item, error) {
	// Mirror ListItems: a non-nil empty CollectionIDs without item-level grants
	// means "no visible collections" — return empty immediately.
	if params.CollectionIDs != nil && len(params.CollectionIDs) == 0 && len(params.ItemIDs) == 0 {
		return nil, nil
	}

	// `i.deleted_at` is in the projection so the local-first client
	// (PLAN-1343 / TASK-1355) can distinguish archived rows hydrated
	// with `IncludeArchived=true` from live rows. When the flag is
	// false, the WHERE clause filters them out anyway; when it's
	// true, the field is populated for the soft-deleted subset and
	// nil for live rows. Mirrors the projection of
	// ListItemsChangesSince which has always carried this column.
	unparentedCol := "NULL"
	if params.IncludeUnparentedMetadata {
		unparentedCol = "(" + unparentedItemPredicate + ")"
	}
	query := `
		SELECT i.id, i.workspace_id, i.collection_id, i.title, i.slug, i.fields, i.tags,
		       i.pinned, i.sort_order, i.parent_id, i.assigned_user_id, i.agent_role_id, i.role_sort_order,
		       i.created_by, i.last_modified_by, i.source,
		       i.item_number, i.seq, i.created_at, i.updated_at, i.deleted_at,
		       c.slug, c.name, c.icon, c.prefix,
		       COALESCE(au.name, ''), COALESCE(au.email, ''),
		       COALESCE(ar.name, ''), COALESCE(ar.slug, ''), COALESCE(ar.icon, ''), ` + unparentedCol + `
		FROM items i
		JOIN collections c ON c.id = i.collection_id
		LEFT JOIN users au ON au.id = i.assigned_user_id
		LEFT JOIN agent_roles ar ON ar.id = i.agent_role_id
		WHERE i.workspace_id = ?
	`
	args := []interface{}{workspaceID}

	if !params.IncludeArchived {
		query += " AND i.deleted_at IS NULL"
	}
	// A soft-deleted collection's rows leave the index; the access epoch
	// moves when that set changes so warm clients evict them (BUG-3428).
	query += " AND c.deleted_at IS NULL"

	if params.CollectionSlug != "" {
		query += " AND c.slug = ?"
		args = append(args, params.CollectionSlug)
	}
	// Scope, not permission: ANDed on its own, never part of the
	// CollectionIDs/ItemIDs pair below (BUG-2631).
	if params.ScopeCollectionID != "" {
		query += " AND i.collection_id = ?"
		args = append(args, params.ScopeCollectionID)
	}

	if len(params.CollectionIDs) > 0 && len(params.ItemIDs) > 0 {
		collPlaceholders := make([]string, len(params.CollectionIDs))
		for i, id := range params.CollectionIDs {
			collPlaceholders[i] = "?"
			args = append(args, id)
		}
		itemPlaceholders := make([]string, len(params.ItemIDs))
		for i, id := range params.ItemIDs {
			itemPlaceholders[i] = "?"
			args = append(args, id)
		}
		query += " AND (i.collection_id IN (" + strings.Join(collPlaceholders, ",") + ") OR i.id IN (" + strings.Join(itemPlaceholders, ",") + "))"
	} else if len(params.CollectionIDs) > 0 {
		placeholders := make([]string, len(params.CollectionIDs))
		for i, id := range params.CollectionIDs {
			placeholders[i] = "?"
			args = append(args, id)
		}
		query += " AND i.collection_id IN (" + strings.Join(placeholders, ",") + ")"
	} else if len(params.ItemIDs) > 0 {
		placeholders := make([]string, len(params.ItemIDs))
		for i, id := range params.ItemIDs {
			placeholders[i] = "?"
			args = append(args, id)
		}
		query += " AND i.id IN (" + strings.Join(placeholders, ",") + ")"
	}

	// Deterministic sort: most-recently-updated first, with id as a stable
	// secondary key so equal-timestamp rows have a reproducible order.
	query += " ORDER BY i.updated_at DESC, i.id ASC"

	rows, err := s.db.Query(s.q(query), args...)
	if err != nil {
		return nil, fmt.Errorf("list items index: %w", err)
	}
	defer rows.Close()

	return scanItemsIndex(rows)
}

// ItemChangesParams is the parameter set for ListItemsChangesSince.
// Mirrors the visibility-filter half of ItemIndexParams (CollectionIDs
// / ItemIDs) plus the cursor-specific knobs Since / Limit.
type ItemChangesParams struct {
	// CollectionIDs is the permission filter for visible collections.
	// nil = unfiltered. A non-nil empty slice (with empty ItemIDs)
	// short-circuits to an empty result, matching ListItemsIndex
	// semantics.
	CollectionIDs []string
	// ItemIDs is the item-level grant set (guests / restricted
	// members can see specific items even outside their collection
	// scope).
	ItemIDs []string
	// Since is the exclusive seq lower bound (returns rows where
	// `seq > since`).
	Since int64
	// Limit caps the returned slice. <=0 means use the default cap
	// (DefaultItemChangesLimit); values above MaxItemChangesLimit
	// are clamped.
	Limit int
	// IncludeUnparentedMetadata mirrors ItemIndexParams. Restricted callers
	// leave it false so the optional bit is omitted from every delta row.
	IncludeUnparentedMetadata bool
}

// DefaultItemChangesLimit is the default cap on /items-changes
// responses. 5,000 is enough to drain a typical workspace in one
// round-trip; clients that need more re-page via the cursor.
const DefaultItemChangesLimit = 5000

// MaxItemChangesLimit clamps any caller-supplied limit so a runaway
// `?limit=999999` poll can't materialize the entire workspace
// (think: months-offline tab).
const MaxItemChangesLimit = 50000

// ListItemsChangesSince returns the skinny-projection of items that
// have mutated (create / update / soft-delete / restore) since the
// given seq cursor, in ascending seq order. Soft-deleted rows ARE
// included so delta-sync clients can drop tombstoned items from
// their local index — the scan populates models.Item.DeletedAt for
// every row so the caller can distinguish upserts from deletes.
//
// Auth: same shape as ListItemsIndex — CollectionIDs / ItemIDs gate
// visibility. A delta from `since=0` over a fully-permitted scope
// matches the /items-index payload modulo ordering (changes is seq
// ASC, index is updated_at DESC).
//
// Returns at most Limit rows (default DefaultItemChangesLimit,
// capped at MaxItemChangesLimit). When truncated, the caller's
// next poll should pass the returned cursor's MAX(seq) as `since`
// to resume.
func (s *Store) ListItemsChangesSince(workspaceID string, params ItemChangesParams) ([]models.Item, error) {
	if params.CollectionIDs != nil && len(params.CollectionIDs) == 0 && len(params.ItemIDs) == 0 {
		return nil, nil
	}

	limit := params.Limit
	if limit <= 0 {
		limit = DefaultItemChangesLimit
	}
	if limit > MaxItemChangesLimit {
		limit = MaxItemChangesLimit
	}

	// Same column list as scanItemsIndex plus deleted_at so the caller
	// can distinguish upserts from tombstones. There is no
	// `i.deleted_at IS NULL` filter here — that's the whole point of
	// the delta: soft-deleted rows propagate so clients can remove
	// them from their local index.
	unparentedCol := "NULL"
	if params.IncludeUnparentedMetadata {
		unparentedCol = "(" + unparentedItemPredicate + ")"
	}
	query := `
		SELECT i.id, i.workspace_id, i.collection_id, i.title, i.slug, i.fields, i.tags,
		       i.pinned, i.sort_order, i.parent_id, i.assigned_user_id, i.agent_role_id, i.role_sort_order,
		       i.created_by, i.last_modified_by, i.source,
		       i.item_number, i.seq, i.created_at, i.updated_at, i.deleted_at,
		       c.slug, c.name, c.icon, c.prefix,
		       COALESCE(au.name, ''), COALESCE(au.email, ''),
		       COALESCE(ar.name, ''), COALESCE(ar.slug, ''), COALESCE(ar.icon, ''), ` + unparentedCol + `
		FROM items i
		JOIN collections c ON c.id = i.collection_id
		LEFT JOIN users au ON au.id = i.assigned_user_id
		LEFT JOIN agent_roles ar ON ar.id = i.agent_role_id
		WHERE i.workspace_id = ? AND i.seq > ? AND c.deleted_at IS NULL
	`
	args := []interface{}{workspaceID, params.Since}

	if len(params.CollectionIDs) > 0 && len(params.ItemIDs) > 0 {
		collPlaceholders := make([]string, len(params.CollectionIDs))
		for i, id := range params.CollectionIDs {
			collPlaceholders[i] = "?"
			args = append(args, id)
		}
		itemPlaceholders := make([]string, len(params.ItemIDs))
		for i, id := range params.ItemIDs {
			itemPlaceholders[i] = "?"
			args = append(args, id)
		}
		query += " AND (i.collection_id IN (" + strings.Join(collPlaceholders, ",") + ") OR i.id IN (" + strings.Join(itemPlaceholders, ",") + "))"
	} else if len(params.CollectionIDs) > 0 {
		placeholders := make([]string, len(params.CollectionIDs))
		for i, id := range params.CollectionIDs {
			placeholders[i] = "?"
			args = append(args, id)
		}
		query += " AND i.collection_id IN (" + strings.Join(placeholders, ",") + ")"
	} else if len(params.ItemIDs) > 0 {
		placeholders := make([]string, len(params.ItemIDs))
		for i, id := range params.ItemIDs {
			placeholders[i] = "?"
			args = append(args, id)
		}
		query += " AND i.id IN (" + strings.Join(placeholders, ",") + ")"
	}

	// Ascending seq is the canonical delta order: the next poll passes
	// the response's MAX(seq) as `since` and resumes with no gap or
	// overlap. The supporting index is (workspace_id, seq DESC)
	// (TASK-1352 migration) — the engine can still use it for ASC
	// scans, just walked in reverse.
	query += " ORDER BY i.seq ASC LIMIT ?"
	args = append(args, limit)

	rows, err := s.db.Query(s.q(query), args...)
	if err != nil {
		return nil, fmt.Errorf("list items changes: %w", err)
	}
	defer rows.Close()

	return scanItemsChanges(rows)
}

// scanItemsChanges scans rows from ListItemsChangesSince (skinny
// projection + deleted_at so callers can distinguish tombstones).
func scanItemsChanges(rows *sql.Rows) ([]models.Item, error) {
	var items []models.Item
	for rows.Next() {
		var item models.Item
		var createdAt, updatedAt string
		var deletedAt *string
		var isUnparented sql.NullBool
		var pinned bool
		if err := rows.Scan(
			&item.ID, &item.WorkspaceID, &item.CollectionID, &item.Title, &item.Slug,
			&item.Fields, &item.Tags,
			&pinned, &item.SortOrder, &item.ParentID, &item.AssignedUserID, &item.AgentRoleID, &item.RoleSortOrder,
			&item.CreatedBy, &item.LastModifiedBy, &item.Source,
			&item.ItemNumber, &item.Seq, &createdAt, &updatedAt, &deletedAt,
			&item.CollectionSlug, &item.CollectionName, &item.CollectionIcon, &item.CollectionPrefix,
			&item.AssignedUserName, &item.AssignedUserEmail,
			&item.AgentRoleName, &item.AgentRoleSlug, &item.AgentRoleIcon, &isUnparented,
		); err != nil {
			return nil, err
		}
		item.Pinned = pinned
		item.CreatedAt = parseTime(createdAt)
		item.UpdatedAt = parseTime(updatedAt)
		item.DeletedAt = parseTimePtr(deletedAt)
		if isUnparented.Valid {
			v := isUnparented.Bool
			item.IsUnparented = &v
		}
		hydrateItemComputedMetadata(&item)
		items = append(items, item)
	}
	return items, rows.Err()
}

// MovedOutRow is a minimal "this item left your view" signal returned
// by ListMovedOutSince — id + seq only, no title/fields/target so a
// caller learns an item disappeared from a collection they can see
// without leaking any data from the (invisible) destination.
type MovedOutRow struct {
	ID  string
	Seq int64
}

// ListMovedOutSince finds items that the main /items-changes delta drops
// because they moved OUT of the caller's visible scope: their CURRENT
// collection is one the caller can't see (so the seq>since row is
// filtered out), yet item_collection_moves records that they left a
// collection the caller CAN see at a seq in this delta window. The
// caller has read access to that source collection, so signalling "id X
// left your view" is within their scope — and the returned row carries
// only id+seq, never any destination data (BUG-1675).
//
// Keyed on the MOVE's seq (item_collection_moves.seq), which is written
// in the SAME transaction as the move and never changes on later edits —
// so the tombstone fires once, pages deterministically, and can't be
// raced or lost by the best-effort activity log. The
// per-move rows also handle multi-hop moves: only a move whose
// from-collection is visible qualifies, and MIN(seq) picks the earliest
// such visibility loss so the cursor can't skip it.
//
// collLevelVisibleIDs is the set of collections the caller browses at the
// collection level (same set used to filter the main delta).
// grantedItemIDs are excluded: an item the caller holds a direct grant on
// stays visible across a move (the grant transcends collection), so the
// main delta still delivers it and it must NOT be tombstoned.
//
// Returns nil for unrestricted callers (empty visible scope) — full
// members never lose visibility on a move, so this path is moot for them.
func (s *Store) ListMovedOutSince(
	workspaceID string,
	since int64,
	limit int,
	collLevelVisibleIDs []string,
	grantedItemIDs []string,
) ([]MovedOutRow, error) {
	if len(collLevelVisibleIDs) == 0 {
		return nil, nil
	}
	if limit <= 0 {
		limit = DefaultItemChangesLimit
	}
	if limit > MaxItemChangesLimit {
		limit = MaxItemChangesLimit
	}

	// Earliest in-window move OUT of a visible source collection, per
	// item that is currently NOT visible to the caller. Fully SQL +
	// indexed — no JSON parsing, no Go-side filtering.
	query := `
		SELECT m.item_id, MIN(m.seq) AS move_seq
		FROM item_collection_moves m
		JOIN items i ON i.id = m.item_id
		WHERE m.workspace_id = ? AND m.seq > ?
	`
	args := []interface{}{workspaceID, since}

	vis := make([]string, len(collLevelVisibleIDs))
	for i, id := range collLevelVisibleIDs {
		vis[i] = "?"
		args = append(args, id)
	}
	// Left a collection the caller CAN see...
	query += " AND m.from_collection_id IN (" + strings.Join(vis, ",") + ")"
	// ...and now lives in one they CAN'T.
	vis2 := make([]string, len(collLevelVisibleIDs))
	for i, id := range collLevelVisibleIDs {
		vis2[i] = "?"
		args = append(args, id)
	}
	query += " AND i.collection_id NOT IN (" + strings.Join(vis2, ",") + ")"

	if len(grantedItemIDs) > 0 {
		gph := make([]string, len(grantedItemIDs))
		for i, id := range grantedItemIDs {
			gph[i] = "?"
			args = append(args, id)
		}
		query += " AND i.id NOT IN (" + strings.Join(gph, ",") + ")"
	}

	query += " GROUP BY m.item_id ORDER BY move_seq ASC LIMIT ?"
	args = append(args, limit)

	rows, err := s.db.Query(s.q(query), args...)
	if err != nil {
		return nil, fmt.Errorf("list moved-out: %w", err)
	}
	defer rows.Close()

	var out []MovedOutRow
	for rows.Next() {
		var r MovedOutRow
		if err := rows.Scan(&r.ID, &r.Seq); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// MaxItemSeq returns the largest items.seq across the workspace, or 0
// if the workspace has no items. This is the cursor floor for the
// local-first read model (PLAN-1343 / TASK-1353): /items-index hands
// it back when its filtered result set is empty so the client can
// poll /items-changes?since=<cursor> against the workspace's true
// current position instead of restarting from 0.
//
// Soft-deleted items DO contribute to MAX(seq) — the seq column
// bumps on tombstone writes (DeleteItem) so a client's cursor must
// move past those events for the next /items-changes scan to skip
// them. Filtering by `deleted_at IS NULL` here would silently regress
// the cursor whenever the most recent mutation was a delete.
func (s *Store) MaxItemSeq(workspaceID string) (int64, error) {
	var seq int64
	err := s.db.QueryRow(s.q(`SELECT COALESCE(MAX(seq), 0) FROM items WHERE workspace_id = ?`), workspaceID).Scan(&seq)
	if err != nil {
		return 0, fmt.Errorf("max item seq: %w", err)
	}
	return seq, nil
}

// ItemCheckboxProgress is the per-item count of markdown checkboxes
// (`- [ ]` / `- [x]`) extracted from item content. Used by the
// collection page to render checklist progress badges without
// shipping the rich-text body over the wire (PLAN-1343 Phase 1 /
// TASK-1349).
type ItemCheckboxProgress struct {
	ItemID string `json:"item_id"`
	Total  int    `json:"total"`
	Done   int    `json:"done"`
}

// checkboxCountSQL is the SQL fragment used to count `- [ ]` and
// `- [x]` markers inside item content. Implemented identically on
// SQLite and PostgreSQL via the LENGTH/REPLACE arithmetic trick —
// both dialects support LENGTH and REPLACE on TEXT, and integer
// division is identical.
//
// The `i.deleted_at` clause is appended dynamically in
// CollectionCheckboxProgress so callers can request progress for
// archived rows (matches /items-index's include_archived semantics).
const checkboxCountSQL = `
	SELECT i.id,
	       (LENGTH(i.content) - LENGTH(REPLACE(i.content, '- [ ]', ''))) / 5
	         + (LENGTH(i.content) - LENGTH(REPLACE(i.content, '- [x]', ''))) / 5 AS total,
	       (LENGTH(i.content) - LENGTH(REPLACE(i.content, '- [x]', ''))) / 5 AS done
	FROM items i
	WHERE i.workspace_id = ?
	  AND i.collection_id = ?
	  AND i.content LIKE '%- [%]%'
`

// CollectionCheckboxProgress returns the per-item checkbox totals for
// every item in a collection whose content has at least one
// `- [ ]` / `- [x]` marker. The query computes counts server-side via
// LENGTH/REPLACE arithmetic so the wire payload stays small (three
// ints per non-zero item) — much cheaper than shipping every item's
// rich-text body just so the client can grep for checkboxes.
//
// includeArchived controls whether soft-deleted items contribute
// rows. The default (false) matches the pre-existing client-side
// parse for the un-toggled view. With the page's Archived toggle
// on, the collection page renders archived items too — passing
// true preserves their progress badges (PR #491).
//
// Items with no markers, or with non-positive totals after subtracting
// done from open, are filtered out. Result order is unspecified.
func (s *Store) CollectionCheckboxProgress(workspaceID, collectionID string, includeArchived bool) ([]ItemCheckboxProgress, error) {
	query := checkboxCountSQL
	if !includeArchived {
		query += " AND i.deleted_at IS NULL"
	}
	rows, err := s.db.Query(s.q(query), workspaceID, collectionID)
	if err != nil {
		return nil, fmt.Errorf("collection checkbox progress: %w", err)
	}
	defer rows.Close()

	var result []ItemCheckboxProgress
	for rows.Next() {
		var p ItemCheckboxProgress
		if err := rows.Scan(&p.ItemID, &p.Total, &p.Done); err != nil {
			return nil, err
		}
		// Skip rows with no checkboxes — the LIKE filter is a fast
		// preliminary check, but item bodies can contain the substring
		// inside a code block or other context that doesn't end up as
		// a markdown checkbox; the per-row Total accounts for that.
		if p.Total <= 0 {
			continue
		}
		result = append(result, p)
	}
	return result, rows.Err()
}

// scanItemsIndex scans rows from ListItemsIndex (skinny projection — no
// i.content column).
func scanItemsIndex(rows *sql.Rows) ([]models.Item, error) {
	var items []models.Item
	for rows.Next() {
		var item models.Item
		var createdAt, updatedAt string
		var deletedAt *string
		var isUnparented sql.NullBool
		var pinned bool
		if err := rows.Scan(
			&item.ID, &item.WorkspaceID, &item.CollectionID, &item.Title, &item.Slug,
			&item.Fields, &item.Tags,
			&pinned, &item.SortOrder, &item.ParentID, &item.AssignedUserID, &item.AgentRoleID, &item.RoleSortOrder,
			&item.CreatedBy, &item.LastModifiedBy, &item.Source,
			&item.ItemNumber, &item.Seq, &createdAt, &updatedAt, &deletedAt,
			&item.CollectionSlug, &item.CollectionName, &item.CollectionIcon, &item.CollectionPrefix,
			&item.AssignedUserName, &item.AssignedUserEmail,
			&item.AgentRoleName, &item.AgentRoleSlug, &item.AgentRoleIcon, &isUnparented,
		); err != nil {
			return nil, err
		}
		item.Pinned = pinned
		item.CreatedAt = parseTime(createdAt)
		item.UpdatedAt = parseTime(updatedAt)
		if deletedAt != nil {
			t := parseTime(*deletedAt)
			item.DeletedAt = &t
		}
		if isUnparented.Valid {
			v := isUnparented.Bool
			item.IsUnparented = &v
		}
		hydrateItemComputedMetadata(&item)
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) listItemsFTS(workspaceID string, params models.ItemListParams) ([]models.Item, error) {
	var query string
	var args []interface{}
	var ftsRank string
	var rankArgs []interface{}
	// As in ListItems: archived (soft-deleted) items only on request
	// (BUG-3686; the clause used to be hard-coded, so include_archived was
	// ignored whenever the list carried a search term).
	archivedClause := " AND i.deleted_at IS NULL"
	if params.IncludeArchived {
		archivedClause = ""
	}

	// As in ListItems: NoContent swaps the body and its marker for empty
	// literals together, so a row never claims a stale body it does not carry.
	contentCol, stateCol := "i.content", contentStateSQL
	if params.NoContent {
		contentCol, stateCol = "''", "''"
	}

	if s.dialect.Driver() == DriverPostgres {
		// PostgreSQL: search_vector lives on the items table (aliased as "i").
		ftsMatch, matchArgs := s.dialect.FTSMatch("i", "search_vector", params.Search)
		ftsRank, rankArgs = s.dialect.FTSRank("i", "search_vector", params.Search)

		query = fmt.Sprintf(`
			SELECT i.id, i.workspace_id, i.collection_id, i.title, i.slug, `+contentCol+`, `+stateCol+`, i.fields, i.tags,
			       i.pinned, i.sort_order, i.parent_id, i.assigned_user_id, i.agent_role_id, i.role_sort_order,
			       i.created_by, i.last_modified_by, i.source,
			       i.item_number, i.seq, i.created_at, i.updated_at,
			       c.slug, c.name, c.icon, c.prefix,
			       COALESCE(au.name, ''), COALESCE(au.email, ''),
			       COALESCE(ar.name, ''), COALESCE(ar.slug, ''), COALESCE(ar.icon, ''), i.deleted_at
			FROM items i
			JOIN collections c ON c.id = i.collection_id
			LEFT JOIN users au ON au.id = i.assigned_user_id
			LEFT JOIN agent_roles ar ON ar.id = i.agent_role_id
			WHERE i.workspace_id = ?%s
			AND %s
		`, archivedClause, ftsMatch)
		args = append([]interface{}{workspaceID}, matchArgs...)
	} else {
		// SQLite: uses FTS5 virtual table "items_fts".
		ftsMatch, matchArgs := s.dialect.FTSMatch("items_fts", "search_vector", params.Search)
		ftsRank, rankArgs = s.dialect.FTSRank("items_fts", "search_vector", params.Search)

		query = fmt.Sprintf(`
			SELECT i.id, i.workspace_id, i.collection_id, i.title, i.slug, `+contentCol+`, `+stateCol+`, i.fields, i.tags,
			       i.pinned, i.sort_order, i.parent_id, i.assigned_user_id, i.agent_role_id, i.role_sort_order,
			       i.created_by, i.last_modified_by, i.source,
			       i.item_number, i.seq, i.created_at, i.updated_at,
			       c.slug, c.name, c.icon, c.prefix,
			       COALESCE(au.name, ''), COALESCE(au.email, ''),
			       COALESCE(ar.name, ''), COALESCE(ar.slug, ''), COALESCE(ar.icon, ''), i.deleted_at
			FROM items i
			JOIN items_fts fts ON i.rowid = fts.rowid
			JOIN collections c ON c.id = i.collection_id
			LEFT JOIN users au ON au.id = i.assigned_user_id
			LEFT JOIN agent_roles ar ON ar.id = i.agent_role_id
			WHERE i.workspace_id = ?%s
			AND %s
		`, archivedClause, ftsMatch)
		// Wrap each whitespace-delimited token in double quotes so FTS5 treats
		// hyphens (and other special chars like AND/OR/NOT/(/)) as literals
		// rather than boolean operators. Without this, `?search=TASK-5` raises
		// "no such column: 5" — see BUG-818. Postgres handles raw input via
		// the OR-combined plainto_tsquery in the dialect (BUG-842).
		args = append([]interface{}{workspaceID}, matchArgs...)
	}
	// As in ListItems (BUG-3425).
	if !params.IncludeDeletedCollections {
		query += " AND c.deleted_at IS NULL"
	}

	if params.CollectionSlug != "" {
		query += " AND c.slug = ?"
		args = append(args, params.CollectionSlug)
	}
	// Scope, not permission: ANDed on its own, never part of the
	// CollectionIDs/ItemIDs pair below (BUG-2631).
	if params.ScopeCollectionID != "" {
		query += " AND i.collection_id = ?"
		args = append(args, params.ScopeCollectionID)
	}

	// Parent link filter — mirrors the non-FTS path so combining
	// `parent=<UUID>&search=<q>` doesn't silently drop the parent constraint
	// (and, by extension, the soft-deleted-parent rejection from BUG-734).
	if params.ParentLinkID != "" {
		query += " AND EXISTS (SELECT 1 FROM item_links il JOIN items p ON p.id = il.target_id AND p.deleted_at IS NULL AND p.workspace_id = il.workspace_id AND il.workspace_id = i.workspace_id JOIN collections pc ON pc.id = p.collection_id AND pc.deleted_at IS NULL WHERE il.source_id = i.id AND il.link_type = 'parent' AND il.target_id = ?)"
		args = append(args, params.ParentLinkID)
	}

	if len(params.CollectionIDs) > 0 && len(params.ItemIDs) > 0 {
		collPlaceholders := make([]string, len(params.CollectionIDs))
		for i, id := range params.CollectionIDs {
			collPlaceholders[i] = "?"
			args = append(args, id)
		}
		itemPlaceholders := make([]string, len(params.ItemIDs))
		for i, id := range params.ItemIDs {
			itemPlaceholders[i] = "?"
			args = append(args, id)
		}
		query += " AND (i.collection_id IN (" + strings.Join(collPlaceholders, ",") + ") OR i.id IN (" + strings.Join(itemPlaceholders, ",") + "))"
	} else if len(params.CollectionIDs) > 0 {
		placeholders := make([]string, len(params.CollectionIDs))
		for i, id := range params.CollectionIDs {
			placeholders[i] = "?"
			args = append(args, id)
		}
		query += " AND i.collection_id IN (" + strings.Join(placeholders, ",") + ")"
	} else if len(params.ItemIDs) > 0 {
		placeholders := make([]string, len(params.ItemIDs))
		for i, id := range params.ItemIDs {
			placeholders[i] = "?"
			args = append(args, id)
		}
		query += " AND i.id IN (" + strings.Join(placeholders, ",") + ")"
	}

	// Filter parity with the non-FTS path. Without these, `?search=...` combined
	// with any of these filter params silently drops the filter and over-returns
	// items. See BUG-812.

	if params.Tag != "" {
		tagExpr, tagArg := s.dialect.JSONArrayContains("i.tags", params.Tag)
		query += " AND " + tagExpr
		args = append(args, tagArg)
	}

	if params.ParentID != "" {
		query += " AND i.parent_id = ?"
		args = append(args, params.ParentID)
	}

	if params.Unparented {
		query += " AND " + unparentedItemPredicate
	}

	if params.AssignedUserID != "" {
		query += " AND i.assigned_user_id = ?"
		args = append(args, params.AssignedUserID)
	}

	if params.AgentRoleID != "" {
		query += " AND (i.agent_role_id = ? OR ar.slug = ?)"
		args = append(args, params.AgentRoleID, params.AgentRoleID)
	}

	completed, err := s.resolveCompletedDay(workspaceID, params)
	if err != nil {
		return nil, err
	}
	query, args = s.appendFieldFilters(workspaceID, params, completed, query, args)

	// Non-terminal filter (BUG-2001) — parity with the non-FTS path so a
	// `search + non_terminal` combination hides terminal items per each
	// collection's own terminal_options.
	if params.NonTerminal {
		clause, ntArgs := s.nonTerminalFilter(workspaceID, "i")
		query += " AND " + clause
		args = append(args, ntArgs...)
	}

	// An explicit sort is the list's own (BUG-3686: it used to be ignored
	// here); relevance is only the default. buildItemSort ends on i.id, so
	// paging stays stable either way.
	// SQLite bm25(): more negative = more relevant → ASC (default).
	// PostgreSQL ts_rank(): higher = more relevant → DESC.
	if strings.TrimSpace(params.Sort) != "" || params.OrderByDay != "" {
		orderSQL, orderArgs, err := s.itemOrder(workspaceID, params, completed)
		if err != nil {
			return nil, err
		}
		query += orderSQL
		args = append(args, orderArgs...)
	} else if s.dialect.Driver() == DriverPostgres {
		query += " ORDER BY " + ftsRank + " DESC, i.id"
		args = append(args, rankArgs...)
	} else {
		query += " ORDER BY " + ftsRank + ", i.id"
	}

	if params.Limit > 0 {
		query += " LIMIT ?"
		args = append(args, params.Limit)
		// Paged like ListItems (BUG-3704); the offset used to be dropped here.
		if params.Offset > 0 {
			query += " OFFSET ?"
			args = append(args, params.Offset)
		}
	}

	rows, err := s.db.Query(s.q(query), args...)
	if err != nil {
		return nil, fmt.Errorf("search items: %w", err)
	}
	defer rows.Close()

	return scanItems(rows)
}

func (s *Store) UpdateItem(id string, input models.ItemUpdate, opts ...MutationOption) (*models.Item, error) {
	return s.UpdateItemWithPreCheck(id, input, nil, opts...)
}

// UpdateConflictError is returned by UpdateItem when the caller supplied
// ItemUpdate.ExpectedUpdatedAt and it no longer matches the item's current
// updated_at — another writer changed the row first (TASK-2022,
// optimistic concurrency). The check runs under the same write lock as the
// mutation, so a matching timestamp is a genuine guarantee that nothing
// slipped in between. The handler maps this to a pad-structured-error/v1
// conflict envelope (HTTP 409, code "update_conflict").
// SnapshotBehindContentError refuses a browser snapshot whose op-log cursor
// is below the cursor the stored body already covers (BUG-3744). Nothing was
// written: a newer body, built from more ops, is what the item holds.
type SnapshotBehindContentError struct {
	Cursor  int64
	Covered int64
}

func (e *SnapshotBehindContentError) Error() string {
	return fmt.Sprintf("snapshot at op-log cursor %d is behind the stored content (cursor %d)", e.Cursor, e.Covered)
}

// SnapshotAheadOfOpLogError refuses a snapshot whose op-log cursor exceeds
// MAX(item_yjs_updates.id) for the item. Nothing was written.
type SnapshotAheadOfOpLogError struct {
	Cursor int64
	Max    int64
}

func (e *SnapshotAheadOfOpLogError) Error() string {
	return fmt.Sprintf("snapshot at op-log cursor %d is ahead of op-log max %d", e.Cursor, e.Max)
}

type UpdateConflictError struct {
	ItemID            string
	ExpectedUpdatedAt string
	ActualUpdatedAt   time.Time

	// ExpectedSeq / ActualSeq are set INSTEAD of the updated_at pair when the
	// caller's token was `expected_seq` (BUG-3037). Both nil means the
	// updated_at token is what conflicted. The handler picks the details keys
	// off whichever pair is populated, so the wire envelope never claims a
	// caller sent a token they did not.
	ExpectedSeq *int64
	ActualSeq   *int64

	// ContentWrite is set when the refused update carried a body (PLAN-3555),
	// and LastModifiedBy is the kind of writer (user/agent) whose change the
	// caller missed. The conflict answer uses them to say "do not resend your
	// body", which would undo that change, instead of a bare "retry".
	ContentWrite   bool
	LastModifiedBy string
}

func (e *UpdateConflictError) Error() string {
	if e.ExpectedSeq != nil {
		actual := int64(-1)
		if e.ActualSeq != nil {
			actual = *e.ActualSeq
		}
		return fmt.Sprintf(
			"item %s was modified by another writer (expected seq %d, actual %d)",
			e.ItemID, *e.ExpectedSeq, actual,
		)
	}
	return fmt.Sprintf(
		"item %s was modified by another writer (expected updated_at %s, actual %s)",
		e.ItemID, e.ExpectedUpdatedAt, e.ActualUpdatedAt.UTC().Format(time.RFC3339),
	)
}

// mergeFieldsPatch applies a shallow JSON-merge-patch (RFC 7396 semantics,
// one level deep) of `patch` onto the item's current fields JSON (IDEA-1480
// / TASK-2022). A key mapped to nil (JSON null) DELETES that key; any other
// value sets it; every key absent from the patch is preserved verbatim.
// Returns the re-marshaled fields JSON.
//
// Pad fields are flat scalars (select/text/date/number/checkbox), so a
// shallow merge is the entire contract — we deliberately do NOT recurse
// into nested objects the way full RFC 7396 would, because no Pad field is
// itself an object whose sub-keys need independent patching.
func mergeFieldsPatch(currentJSON string, patch map[string]interface{}) (string, error) {
	m := map[string]interface{}{}
	if currentJSON != "" && currentJSON != "{}" {
		if err := models.DecodeJSONKeepingNumbers([]byte(currentJSON), &m); err != nil {
			return "", fmt.Errorf("parse current fields for merge: %w", err)
		}
	}
	for k, v := range patch {
		if v == nil {
			delete(m, k)
			continue
		}
		m[k] = v
	}
	out, err := json.Marshal(m)
	if err != nil {
		return "", fmt.Errorf("marshal merged fields: %w", err)
	}
	return string(out), nil
}

// ParentLinkUpdate describes an optional parent-link mutation to apply
// ATOMICALLY inside UpdateItem's transaction (BUG-2013). The handler used
// to run SetParentLink/ClearParentLink as a separate write AFTER the field
// update committed, so a failing link write left the item half-updated and
// returned a 500. Folding the mutation into the same tx makes the pair
// all-or-nothing.
//
//   - Provided=false  → no parent-link change (the common case).
//   - Provided=true, ParentID!="" → set the parent to ParentID.
//   - Provided=true, ParentID=="" → clear the parent link.
//
// appendFieldFilters adds the field filters of an item list, shared by
// ListItems and listItemsFTS so the two cannot drift. Field keys can come from
// query parameters, so isValidFieldKey gates SQL composition for both kinds.
//
// Fields match EXACTLY (BUG-3167). They used to be split on commas into an OR,
// for every caller, so a value containing a comma could never be matched as
// itself and the in-process callers that pass stored or schema values got an
// OR they never asked for. The OR is now its own member, FieldsAnyOf, and the
// query-string parse is the one place that turns `?key=a,b` into it.
func (s *Store) appendFieldFilters(workspaceID string, params models.ItemListParams, completed *completedDayCache, query string, args []any) (string, []any) {
	blankRelationFilterKeys := s.scalarRelationFilterKeys(workspaceID, params)
	for key, value := range params.Fields {
		if !isValidFieldKey(key) {
			continue
		}
		jsonExpr := s.dialect.JSONExtractText("i.fields", key)
		if value == "" && blankRelationFilterKeys[key] {
			// BUG-3028: "no target" on a scalar relation has three stored
			// spellings until every row is normalised — absent, "" and
			// whitespace — and `owner=` asks for all of them, not for the one
			// that happens to be spelled "".
			query += " AND (" + jsonExpr + " IS NULL OR TRIM(" + jsonExpr + ") = '')"
		} else {
			// BUG-3221: compared by JSON type, so a stored number or boolean
			// answers the same on both dialects.
			cond, condArgs := s.dialect.JSONFieldEquals("i.fields", key, value)
			query += " AND " + cond
			args = append(args, condArgs...)
		}
	}
	for key, values := range params.FieldsAnyOf {
		if !isValidFieldKey(key) || len(values) == 0 {
			continue
		}
		conds := make([]string, len(values))
		for i, v := range values {
			cond, condArgs := s.dialect.JSONFieldEquals("i.fields", key, v)
			conds[i] = cond
			args = append(args, condArgs...)
		}
		query += " AND (" + strings.Join(conds, " OR ") + ")"
	}
	if key := params.FieldKeyPresent; key != "" && isValidFieldKey(key) {
		query += " AND " + s.dialect.JSONExtractText("i.fields", key) + " IS NOT NULL"
	}
	if win := params.FieldDateWindow; win != nil {
		cond, condArgs := s.fieldDateWindowSQL(*win)
		query += " AND " + cond
		args = append(args, condArgs...)
	}
	if len(params.FieldRanges) > 0 || len(params.FieldSpans) > 0 {
		for _, fr := range params.FieldRanges {
			expr, exprArgs, ok := s.fieldDayExpr(fr.Key, completed)
			if !ok {
				query += " AND 1 = 0" // no key to match is no match, not no filter
				continue
			}
			query += " AND " + expr + " BETWEEN ? AND ?"
			args = append(append(args, exprArgs...), fr.From, fr.To)
		}
		for _, sp := range params.FieldSpans {
			start, startArgs, ok := s.fieldDayExpr(sp.StartKey, completed)
			if !ok {
				query += " AND 1 = 0"
				continue
			}
			end, endArgs, endOK := s.fieldDayExpr(sp.EndKey, completed)
			if !endOK && sp.EndKey != "" {
				query += " AND 1 = 0" // a bad end key voids the span, not just its overlap
				continue
			}
			query += " AND (" + start + " BETWEEN ? AND ?"
			args = append(append(args, startArgs...), sp.From, sp.To)
			if endOK {
				// A span: it starts by the window's last day and ends on or after
				// its first. A missing end value compares as NULL, so no span.
				query += " OR (" + start + " <= ? AND " + end + " >= ?)"
				args = append(append(append(args, startArgs...), sp.To), endArgs...)
				args = append(args, sp.From)
			}
			query += ")"
		}
	}
	return query, args
}

// completedDayCache holds the resolved `completed` expressions of one list
// query: the day (for the range filters) and the instant (for the date order).
// Each is "" when no collection can complete an item. It is built before the
// query text, so a failed collection read is an error, not an empty calendar.
type completedDayCache struct {
	day, instant         string
	dayArgs, instantArgs []any
}

// resolveCompletedDay builds the cache when the query names `completed`.
func (s *Store) resolveCompletedDay(workspaceID string, params models.ItemListParams) (*completedDayCache, error) {
	c := &completedDayCache{}
	var err error
	needs := func(key string) bool { return key == "completed" }
	day := needs(params.OrderByDay)
	for _, fr := range params.FieldRanges {
		day = day || needs(fr.Key)
	}
	for _, sp := range params.FieldSpans {
		day = day || needs(sp.StartKey) || needs(sp.EndKey)
	}
	if day {
		if c.day, c.dayArgs, err = s.completedExpr(workspaceID, params.ScopeCollectionID, false); err != nil {
			return nil, err
		}
	}
	if needs(params.OrderByDay) {
		if c.instant, c.instantArgs, err = s.completedExpr(workspaceID, params.ScopeCollectionID, true); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// itemOrder is the ORDER BY of an item list. With OrderByDay set it is the
// date order the calendar pages by: the same value the day filters read (the
// instant itself for `created` and `completed`, so a viewer-zone day is never
// split across the order, and the stored value's text for a date field), then
// the id. The calendar's within-day sort is the same total order. Without it, the list's own sort.
func (s *Store) itemOrder(workspaceID string, params models.ItemListParams, completed *completedDayCache) (string, []any, error) {
	key := params.OrderByDay
	if key == "" {
		ranks, err := s.selectSortRanks(workspaceID, params)
		if err != nil {
			return "", nil, err
		}
		order, args := buildItemSortRanked(params.Sort, s.dialect, ranks)
		return order, args, nil
	}
	switch key {
	case "created":
		return " ORDER BY i.created_at, i.id", nil, nil
	case "completed":
		if completed.instant == "" {
			return " ORDER BY i.id", nil, nil // the filter matches nothing
		}
		return " ORDER BY " + completed.instant + ", i.id", completed.instantArgs, nil
	}
	if !isValidFieldKey(key) {
		return " ORDER BY i.id", nil, nil
	}
	// The value's own text, then the id, byte-wise: the order the calendar
	// sorts a day in, so a read that stops early keeps the earliest of a day.
	// The first ten characters are the day, so this is day order too.
	text, id := s.dialect.JSONExtractText("i.fields", key), "i.id"
	if s.dialect.Driver() == DriverPostgres {
		text, id = "("+text+`) COLLATE "C"`, `i.id COLLATE "C"`
	}
	return " ORDER BY " + text + ", " + id, nil, nil
}

// fieldDayExpr is the SQL expression for the day (YYYY-MM-DD text) of an item's
// date under key, with its arguments, and false when key can match nothing.
// A date field is the first ten characters of its stored value, which is the day
// in the value's own offset on both date shapes and both dialects. `created` is
// the UTC day of created_at. `completed` is the UTC day of the item's latest
// recorded move into a finished status, and only while the item is in a
// positive terminal status (terminal minus abandoned, as the reports resolve
// it): an abandoned, reopened or never-transitioned item has none. See
// completedExpr for which moves count.
func (s *Store) fieldDayExpr(key string, completed *completedDayCache) (string, []any, bool) {
	switch key {
	case "created":
		return "substr(i.created_at, 1, 10)", nil, true
	case "completed":
		return completed.day, completed.dayArgs, completed.day != ""
	}
	if !isValidFieldKey(key) {
		return "", nil, false
	}
	return "substr(" + s.dialect.JSONExtractText("i.fields", key) + ", 1, 10)", nil, true
}

// completedExpr builds the `completed` expression over the workspace's
// collections (just scope, when set): the day of the item's latest recorded
// move into a finished status, or the whole instant when instant is set, while
// the item is in a positive terminal status. It is "" when no collection can
// complete an item. A failed collection read is an error: a filter that cannot
// be built must not read as an empty result.
//
// Moving an item to another collection and renaming an option write no
// transition, so a row is judged by the collection it was written under. It
// counts when it is on the done field of the item's current collection, unless
// its value is a current option of its own collection's done field that is not a
// completed one. A renamed option carries its earlier rows along only while it
// keeps its meaning (historyRenames), and renames made before that rule carried
// none, so a value that is no longer an option still counts, as does a
// collection that no longer exists.
func (s *Store) completedExpr(workspaceID, scope string, instant bool) (string, []any, error) {
	colls, err := s.ListCollectionsMinimal(workspaceID)
	if err != nil {
		return "", nil, fmt.Errorf("completed expression: %w", err)
	}
	var cur, done, unfinished []string
	var curArgs, doneArgs, unfinishedArgs []any
	for _, c := range colls {
		rc := reportCollectionFor(c)
		// Every collection, not only scope: a row may come from any of them.
		if open := unfinishedOptions(rc); len(open) > 0 {
			unfinished = append(unfinished, "(st.collection_id = ? AND st.field_key = ? AND "+s.dialect.LowerText("st.to_status")+" IN ("+placeholders(len(open))+"))")
			unfinishedArgs = append(unfinishedArgs, rc.id, rc.doneKey)
			for _, v := range open {
				unfinishedArgs = append(unfinishedArgs, v)
			}
		}
		if scope != "" && c.ID != scope {
			continue
		}
		// The done key comes from a schema, not a request, and is still held to
		// the key rule before it reaches the SQL text.
		if len(rc.positiveTerminals) == 0 || !isValidFieldKey(rc.doneKey) {
			continue
		}
		done = append(done, "(i.collection_id = ? AND st.field_key = ?)")
		doneArgs = append(doneArgs, rc.id, rc.doneKey)
		ph := make([]string, len(rc.positiveTerminals))
		curArgs = append(curArgs, rc.id)
		for i, v := range rc.positiveTerminals {
			ph[i] = "?"
			curArgs = append(curArgs, strings.ToLower(v))
		}
		cur = append(cur, "(i.collection_id = ? AND "+s.dialect.LowerText(s.dialect.JSONExtractText("i.fields", rc.doneKey))+" IN ("+strings.Join(ph, ",")+"))")
	}
	if len(cur) == 0 {
		return "", nil, nil
	}
	counts := "(" + strings.Join(done, " OR ") + ") AND st.to_status <> ''"
	if len(unfinished) > 0 {
		counts += " AND NOT (" + strings.Join(unfinished, " OR ") + ")"
	}
	latest := "substr(MAX(st.created_at), 1, 10)"
	if instant {
		latest = "MAX(st.created_at)"
	}
	expr := "(CASE WHEN (" + strings.Join(cur, " OR ") + ") THEN (SELECT " + latest + " FROM status_transitions st WHERE st.item_id = i.id AND " + counts + ") END)"
	return expr, append(append(curArgs, doneArgs...), unfinishedArgs...), nil
}

// unfinishedOptions is the lowercased options of the collection's done field
// that are not completed values: the open ones and the abandoned ones.
func unfinishedOptions(rc reportCollection) []string {
	completed := make(map[string]bool, len(rc.positiveTerminals))
	for _, v := range rc.positiveTerminals {
		completed[strings.ToLower(v)] = true
	}
	var out []string
	for _, v := range rc.doneOptions {
		if v = strings.ToLower(v); !completed[v] {
			out = append(out, v)
		}
	}
	return out
}

// CompletedInstants returns, for each of itemIDs inside collectionID that is
// currently in a positive terminal status, the instant (RFC3339 UTC) of its
// latest recorded move into a finished status: the `completed` date of the
// calendar. The date survives a move to another collection and a renamed option
// (see completedExpr). An item with no such move, a reopened one and an
// abandoned one have no entry. itemIDs must already be within the caller's
// scope; this narrows, it never widens.
func (s *Store) CompletedInstants(workspaceID, collectionID string, itemIDs []string) (map[string]string, error) {
	out := map[string]string{}
	if len(itemIDs) == 0 {
		return out, nil
	}
	expr, exprArgs, err := s.completedExpr(workspaceID, collectionID, true)
	if err != nil {
		return nil, err
	}
	if expr == "" {
		return out, nil
	}
	args := append([]any{}, exprArgs...)
	args = append(args, workspaceID, collectionID)
	for _, id := range itemIDs {
		args = append(args, id)
	}
	rows, err := s.db.Query(s.q("SELECT i.id, "+expr+" FROM items i WHERE i.workspace_id = ? AND i.collection_id = ? AND i.id IN ("+placeholders(len(itemIDs))+")"), args...)
	if err != nil {
		return nil, fmt.Errorf("completed instants: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var at sql.NullString
		if err := rows.Scan(&id, &at); err != nil {
			return nil, fmt.Errorf("scan completed instant: %w", err)
		}
		if at.Valid && at.String != "" {
			out[id] = at.String
		}
	}
	return out, rows.Err()
}

// StoredFieldKeys reports which of keys some item within scope stores in its
// fields (BUG-3480: a list filter on a key no schema declares is honoured,
// with a warning, only when items actually carry it). Only scope's
// collection scope, permission pair and include_archived are used, and each
// key is asked through ListItems, so the permission clauses are the list's own.
//
// It stops at the first key no item stores (BUG-3703): the caller refuses the
// list on that key, so asking about the rest would be a scan of the scope each,
// for nothing. Pass keys in the order the caller checks them.
func (s *Store) StoredFieldKeys(workspaceID string, scope models.ItemListParams, keys []string) (map[string]bool, error) {
	out := make(map[string]bool, len(keys))
	for _, key := range keys {
		if !isValidFieldKey(key) {
			continue
		}
		if testHookStoredFieldKeyProbe != nil {
			testHookStoredFieldKeyProbe(key)
		}
		found, err := s.ListItems(workspaceID, models.ItemListParams{
			ScopeCollectionID: scope.ScopeCollectionID,
			CollectionIDs:     scope.CollectionIDs,
			ItemIDs:           scope.ItemIDs,
			IncludeArchived:   scope.IncludeArchived,
			FieldKeyPresent:   key,
			NoContent:         true,
			Limit:             1,
		})
		if err != nil {
			return nil, err
		}
		if len(found) == 0 {
			return out, nil
		}
		out[key] = true
	}
	return out, nil
}

// testHookStoredFieldKeyProbe, when set, sees each key StoredFieldKeys scans
// for (BUG-3703 tests count them).
var testHookStoredFieldKeyProbe func(key string)

// scalarRelationFilterKeys returns the scalar `relation` keys of the collection
// a list is scoped to, for the BUG-3028 empty-value filter. Nil when the list
// is not scoped to one collection (a key can be a relation in one collection
// and text in another, so the broadened predicate is only sound with a schema
// in hand), when no empty filter value is present, or on a lookup error — in
// every such case the filter keeps its exact-match meaning.
func (s *Store) scalarRelationFilterKeys(workspaceID string, params models.ItemListParams) map[string]bool {
	if params.CollectionSlug == "" && params.ScopeCollectionID == "" {
		return nil
	}
	hasEmpty := false
	for _, v := range params.Fields {
		if v == "" {
			hasEmpty = true
			break
		}
	}
	if !hasEmpty {
		return nil
	}
	// The scope ID wins when both are set: it is the identity the caller
	// checked (BUG-2631).
	var coll *models.Collection
	var err error
	if params.ScopeCollectionID != "" {
		coll, err = s.GetCollection(params.ScopeCollectionID)
		if coll != nil && coll.WorkspaceID != workspaceID {
			coll = nil
		}
	} else {
		coll, err = s.GetCollectionBySlug(workspaceID, params.CollectionSlug)
	}
	if err != nil || coll == nil {
		return nil
	}
	var schema models.CollectionSchema
	if err := models.UnmarshalItemFieldSchema([]byte(coll.Schema), &schema); err != nil {
		return nil
	}
	keys := map[string]bool{}
	for _, def := range schema.Fields {
		if def.Type == "relation" {
			keys[def.Key] = true
		}
	}
	return keys
}

// dropBlankStringKeys deletes, from a fields JSON object, each of keys whose
// value is a string that trims to "" (BUG-3028: the non-canonical spellings of
// an empty relation). Other values, and other keys, are left alone.
func dropBlankStringKeys(fieldsJSON string, keys []string) (string, error) {
	m := map[string]interface{}{}
	if fieldsJSON != "" && fieldsJSON != "{}" {
		if err := models.DecodeJSONKeepingNumbers([]byte(fieldsJSON), &m); err != nil {
			return "", fmt.Errorf("parse merged fields: %w", err)
		}
	}
	changed := false
	for _, k := range keys {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) == "" {
			delete(m, k)
			changed = true
		}
	}
	if !changed {
		return fieldsJSON, nil
	}
	out, err := json.Marshal(m)
	if err != nil {
		return "", fmt.Errorf("marshal normalized fields: %w", err)
	}
	return string(out), nil
}

type ParentLinkUpdate struct {
	Provided    bool
	ParentID    string
	WorkspaceID string
	CreatedBy   string
	// UserID is the account writing the link (BUG-3372); "" for none.
	UserID string
}

// UpdateItemWithPreCheck is UpdateItem with an optional pre-mutation
// hook that runs inside the same transaction (and, on Postgres, holds
// the same workspace advisory lock) as the update itself. Callers can
// use the hook to enforce cross-row invariants whose decision must be
// atomic with the write — e.g. the open-children guard (IDEA-1494)
// needs the children-list query and the parent's status flip to share
// a tx so a concurrent child insert / child status change can't slip
// between them.
//
// The hook receives the transaction and the freshly-read existing
// item. Returning a non-nil error rolls the tx back and surfaces the
// error verbatim — callers can return a sentinel and `errors.Is` it
// in the handler.
//
// Pass a nil precheck for the standard, unchecked update path.
func (s *Store) UpdateItemWithPreCheck(
	id string,
	input models.ItemUpdate,
	precheck func(tx *sql.Tx, existing *models.Item) error,
	opts ...MutationOption,
) (*models.Item, error) {
	return s.UpdateItemWithParentLink(id, input, precheck, nil, opts...)
}

// UpdateItemWithParentLink is UpdateItemWithPreCheck plus an OPTIONAL
// parent-link mutation applied inside the same transaction (BUG-2013).
// When parentLink is non-nil and Provided, the SetParentLink/ClearParentLink
// write runs after the field update but BEFORE commit — so if the link write
// fails (cycle, DB error), the field update rolls back too. No more
// 500-with-half-the-patch-applied.
//
// Pass a nil parentLink for the standard update path (equivalent to
// UpdateItemWithPreCheck).
//
// BUG-2073: wrapped in retryOnParentSetChanged so that if a concurrent
// reparent moves the item's parent set during lock acquisition, the whole
// transaction rolls back and retries from a fresh read (the retry folds the
// moved parent into the initial sorted lock batch, avoiding an out-of-order
// grab). The body commits nothing before the locks are held, so a retry can't
// leave partial state.
func (s *Store) UpdateItemWithParentLink(
	id string,
	input models.ItemUpdate,
	precheck func(tx *sql.Tx, existing *models.Item) error,
	parentLink *ParentLinkUpdate,
	opts ...MutationOption,
) (*models.Item, error) {
	opt := newMutationOptions(opts)
	return retryOnParentSetChanged(func() (*models.Item, error) {
		return s.updateItemWithParentLinkOnce(id, input, precheck, parentLink, opt)
	})
}

func (s *Store) updateItemWithParentLinkOnce(
	id string,
	input models.ItemUpdate,
	precheck func(tx *sql.Tx, existing *models.Item) error,
	parentLink *ParentLinkUpdate,
	opt mutationOptions,
) (*models.Item, error) {
	existing, err := s.GetItem(id)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, nil
	}

	// Test seam (BUG-2776): the pre-lock read above is stale by exactly this
	// window, which is why the pre-image handed to the caller comes from the
	// in-tx re-read below and not from here. Nil in production.
	if s.afterItemPreLockRead != nil {
		s.afterItemPreLockRead(id)
	}

	// Validate assignment scope before writing
	if err := s.validateAssignmentScope(existing.WorkspaceID, input.AssignedUserID, input.AgentRoleID); err != nil {
		return nil, err
	}

	// mutSignal accumulates the race-free status/assignment delta this call
	// produces (TASK-2533 / models.ItemMutationSignal). Populated below,
	// right alongside the status_transitions write and the final in-tx
	// re-read, then attached to the returned item only if something
	// actually changed.
	var mutSignal models.ItemMutationSignal

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	// BUG-2074: when this update ADDS a parent edge (parentLink sets a
	// non-empty ParentID), take the workspace-scoped parent-link cycle lock
	// FIRST — before the seq lock and the parent-children batch — so the
	// cycle walk in setParentLinkTx (applied later in this tx) runs against a
	// consistent, non-racing ancestor snapshot and catches N-hop cycles that
	// the per-endpoint lock set can't cover. Acquired only for edge-ADDING
	// updates so plain field updates / status flips / clear-parent stay off
	// this serialization point. Outermost acquisition keeps the global order
	// cycle -> seq -> parent-children (see acquireWorkspaceParentLinkLock).
	if parentLink != nil && parentLink.Provided && parentLink.ParentID != "" {
		if err := s.acquireWorkspaceParentLinkLock(tx, existing.WorkspaceID); err != nil {
			return nil, err
		}
	}

	// Serialize concurrent seq assignments per workspace on Postgres
	// (no-op on SQLite). Held until COMMIT / ROLLBACK.
	if err := s.acquireWorkspaceSeqLock(tx, existing.WorkspaceID); err != nil {
		return nil, err
	}

	// IDEA-1494: also acquire the parent-children advisory
	// lock for THIS item (as a potential parent) AND for its own
	// parent (when it is itself a child). That gives the open-children
	// guard a tight serialization:
	//
	//   - A parent's UpdateItem precheck holds `pad:parent-children:<parent_id>`
	//     while reading the children list and writing the parent.
	//   - A child's UpdateItem holds the same key for its parent
	//     while it writes itself.
	//
	// Result: a child status-flip that would invalidate the parent's
	// guard cannot interleave between the parent's children-read and
	// the parent's status-write. SQLite gets this for free from
	// BEGIN IMMEDIATE; Postgres needs the explicit advisory lock.
	//
	// Lock ordering: workspace lock → THIS item's parent lock → THIS
	// item's own children lock. Both lock keys are namespaced under
	// `pad:parent-children:` so they only contend on the parent ID;
	// acquiring two distinct keys in a fixed order can't deadlock.
	//
	// BUG-2013: when this update also re-parents the item, fold the NEW
	// parent's key into this same sorted acquisition so setParentLinkTx's
	// later (idempotent) re-lock never introduces an out-of-order grab.
	var extraLockKeys []string
	if parentLink != nil && parentLink.Provided && parentLink.ParentID != "" {
		extraLockKeys = append(extraLockKeys, parentLink.ParentID)
	}
	if err := s.acquireParentChildrenLocksForUpdate(tx, id, extraLockKeys...); err != nil {
		return nil, err
	}

	// IDEA-1494: run the caller's invariant check (if any)
	// AFTER the locks are held but BEFORE any mutation. Closing the
	// guard-vs-write TOCTOU window relies on this ordering — the
	// precheck's view of `items` / `item_links` is the same one the
	// UPDATE below will write against because every concurrent
	// UpdateItem on this parent (or on any of its children) blocks
	// on the same advisory key.
	//
	// Re-read the item INSIDE the tx (after locks)
	// and pass that fresh snapshot to the precheck. The pre-tx
	// `existing` above was loaded without holding the workspace seq
	// lock or the parent-children lock — a concurrent writer could
	// have flipped the parent's done-field between that read and
	// here, which would mis-classify the transition (false-fire or
	// false-skip). The post-lock re-read sees what the UPDATE will
	// write against.
	// TASK-2022 / IDEA-1494: the optimistic-concurrency guard, the
	// open-children precheck, and the field-level merge all need the item's
	// state as seen UNDER the write lock — the pre-tx `existing` was read
	// before the locks, so a concurrent writer could have superseded it.
	//
	// TASK-2533: this used to be conditional
	// (precheck != nil || ExpectedUpdatedAt != "" || FieldsPatch != nil),
	// which left `existing` as the STALE pre-tx snapshot for any update
	// that touched none of those three — including a plain assignment
	// change. The status-transition capture below defended against this
	// itself with its OWN separate re-read (conditional on precheck ==
	// nil), but the LastMutation assignment-delta capture (further down)
	// used `existing.AssignedUserID` directly with no such guard: a
	// concurrent OTHER transaction's assignment change landing between
	// this transaction's pre-tx read and its lock acquisition could get
	// misattributed to THIS transaction (spurious/duplicate
	// AssignmentChanged for an update that never touched assignment at
	// all), or the reverse (a real change this transaction DID make
	// compared against the wrong prior value). Re-reading UNCONDITIONALLY
	// here — once, right after the locks are held and before any SET-
	// clause building or the UPDATE itself — closes that for every
	// existing.* comparison in this function at once, not just the ones
	// that happen to remember to guard themselves. The extra SELECT is
	// one row, under locks this function already holds; correctness here
	// is worth more than skipping it in the common case.
	{
		fresh, ferr := s.getItemTx(tx, id)
		if ferr != nil {
			return nil, fmt.Errorf("re-read item under lock: %w", ferr)
		}
		if fresh == nil {
			// Item was deleted between the pre-tx read and the post-lock
			// re-read. Treat as not-found and let the handler surface a 404.
			return nil, nil
		}
		existing = fresh
	}

	// BUG-2776: keep this locked pre-write view for the CALLER. Everything
	// below already uses `existing` for its own deltas; the handler that
	// builds the activity's human-readable change list used to have no way
	// to reach it and diffed its own pre-permission-check read instead,
	// which attributed a concurrent writer's change to this request's
	// author. It now consumes this field — see the change-list block in
	// handlers_items.go::handleUpdateItem.
	//
	// A COPY, not the pointer — and honestly, a DEFENSIVE one: nothing below
	// mutates `existing` today, so a mutation replacing this copy with the
	// pointer survives the whole suite, and no test can be written that kills
	// it without first introducing the mutation it guards against. It stays
	// because the cost is one struct copy per update and the failure it
	// prevents is silent (a later edit that normalises `existing` in place
	// would corrupt a caller's pre-image with no signal), but it is guarded
	// by argument rather than by a test and that is worth stating. It is also
	// SHALLOW: a future in-place mutation through a POINTER member of
	// `existing` (AssignedUserID, AgentRoleID, ParentID, ItemNumber) would
	// still reach the caller's pre-image. Everything the change list reads —
	// Fields, Tags, Title, and the joined display names — is a string, and a
	// string cannot be mutated in place, so today's consumers are covered.
	preUpdate := *existing

	// Title normalization + validation (BUG-2833 / BUG-2831). Placed HERE,
	// immediately after the post-lock re-read, because everything downstream
	// compares or derives from `*input.Title`: the version-force check, the
	// `title = ?` SET, the slug derived by slugify, and the rename cascade.
	// Normalizing later would leave those reading the raw value and the row
	// holding the normalized one — the exact create/update divergence this
	// unit exists to remove, re-created inside one function.
	//
	// This is the AUTHORITATIVE check; handleUpdateItem runs the same one
	// pre-lock to produce a fast, friendly 400. Same split as documents, for
	// the same reason: the handler compares against an item it read BEFORE the
	// lock, so a concurrent rename can turn an echoed legacy title into a
	// genuine one between the two reads. The decision belongs where the write
	// happens.
	//
	// GRANDFATHERED, deliberately: a title identical to the stored one is not
	// a rename, so it is not a write-time door and is not validated. That is
	// what keeps the bound non-retroactive (carried over
	// from MaxDocumentTitleRunes) — an item whose stored title predates the
	// bound stays editable in every other respect, and a client that echoes
	// the whole item back does not start failing on it.
	//
	// The guarantee this buys, stated at the width it actually holds:
	// NO CALLER-SUPPLIED TITLE can be stored unvalidated. An item may
	// still be written with a legacy-invalid title, but only the one it already
	// has. It is NOT true that no row anywhere gets a fresh invalid title —
	// ImportWorkspace coerces one in (to "Untitled" or a truncation) and
	// cross-workspace copy carries the source row's title into a new row
	// verbatim. Both are deliberate legacy-data exceptions, documented at their
	// own call sites; neither takes a title from the caller. An earlier version
	// of this comment said "no door can mint a NEW untitled or over-long item",
	// which reads as a global invariant and is false of the copy path.
	if input.Title != nil {
		normalized := models.NormalizeItemTitle(*input.Title)
		// The exemption tests BOTH forms against the stored title.
		// Comparing only the normalized one narrows the rule to less
		// than it claims: a legacy row whose stored title carries edge
		// whitespace is echoed back VERBATIM by a client that read it, and the
		// normalized echo then differs from what is stored — so the row's own
		// title reads as a rename and, if it also predates the bound, is
		// refused. "Identical to the stored one" has to mean what it says.
		//
		// A GRANDFATHERED WRITE WRITES THE STORED BYTES, NOT THE NORMALIZED
		// ONES (a hole the earlier fix above opened).
		// Skipping validation while still assigning `normalized` meant a
		// legacy row stored as "   " was echoed back, skipped validation on the
		// raw match, and then had "" written to it — minting exactly the empty
		// title the validation rule forbids, through the clause meant to protect
		// legacy rows. An over-bound title with edge whitespace went the same
		// way, into a DIFFERENT over-bound title.
		//
		// So the two outcomes are now exclusive: grandfathered means the write
		// is a genuine no-op (the row keeps the bytes it has), and anything
		// else is validated before it is normalized in.
		if normalized == existing.Title || *input.Title == existing.Title {
			// NIL, not "the same bytes". Writing the stored
			// title back leaves input.Title non-nil, and everything downstream
			// keys on that pointer rather than on whether the value changed:
			// the SET clause below regenerates the SLUG from slugify(title),
			// unconditionally. For a row whose slug does NOT derive from its
			// current title — an imported row carrying a bundle slug, or one
			// this unit's own import truncation renamed — an echo that changes
			// nothing would silently move the item's URL, and the activity
			// change-list would not show it because the TITLE is unchanged.
			//
			// Treating it as not-provided is the honest encoding of "this write
			// does not touch the title", and it also skips the forced version
			// and the rename cascade, both of which key on the same pointer.
			input.Title = nil
		} else {
			if msg := models.ValidateItemTitle(normalized); msg != "" {
				return nil, &InvalidItemTitleError{Reason: msg}
			}
			input.Title = &normalized
		}
	}

	// Optimistic-concurrency guard runs FIRST — before the open-children
	// precheck — so a caller who lost the race gets the promised
	// update_conflict envelope, not a semantic (e.g. open_children)
	// rejection for a transition attempted against a row that is no longer
	// the one they read. Parsed as RFC3339 and compared with
	// time.Equal so a round-tripped `updated_at` matches regardless of
	// zone/format.
	//
	// BUG-3037: `expected_seq` is the STRONG token and is checked FIRST, so a
	// caller who sends both gets the verdict of the one that can actually tell
	// two same-second writes apart. `updated_at` has one-second resolution, so
	// it says "no conflict" for a race it cannot see; seq is bumped on every
	// mutation of the row, under the same workspace lock this transaction
	// holds, and cannot.
	//
	// Both are compared against `existing`, which is the POST-LOCK in-tx
	// re-read installed above — not the pre-tx snapshot — so the check and the
	// write are serialized with respect to every other writer.
	if input.ExpectedSeq != nil {
		if existing.Seq != *input.ExpectedSeq {
			actual := existing.Seq
			return nil, &UpdateConflictError{
				ItemID:            id,
				ExpectedUpdatedAt: input.ExpectedUpdatedAt,
				ActualUpdatedAt:   existing.UpdatedAt,
				ExpectedSeq:       input.ExpectedSeq,
				ActualSeq:         &actual,
				ContentWrite:      input.Content != nil,
				LastModifiedBy:    existing.LastModifiedBy,
			}
		}
	}
	// SEQ DECIDES when it is present, so the timestamp check below is SKIPPED
	// rather than also run. Running both was an AND, which
	// contradicts the documented contract and can only produce a conflict the
	// caller cannot act on: a seq that still matches means NO write has landed
	// since the caller read the row, so a differing `updated_at` is not a
	// concurrent write — it is a caller mixing tokens from two reads, or a
	// client migrating from one token to the other and sending both. The strong
	// token subsumes the weak one; enforcing the weak one on top adds no
	// protection and takes away that migration path.
	if input.ExpectedSeq == nil && input.ExpectedUpdatedAt != "" {
		expected, perr := time.Parse(time.RFC3339, input.ExpectedUpdatedAt)
		if perr != nil {
			return nil, fmt.Errorf("invalid expected_updated_at %q: %w", input.ExpectedUpdatedAt, perr)
		}
		if !existing.UpdatedAt.Equal(expected) {
			return nil, &UpdateConflictError{
				ItemID:            id,
				ExpectedUpdatedAt: input.ExpectedUpdatedAt,
				ActualUpdatedAt:   existing.UpdatedAt,
				ContentWrite:      input.Content != nil,
				LastModifiedBy:    existing.LastModifiedBy,
			}
		}
	}

	// PLAN-3578: a content-anchored patch computes the new body from the row
	// as it stands INSIDE this transaction, after the lock, so its anchors are
	// matched against the body it replaces and not against an earlier read.
	// Its refusal (an anchor that no longer matches) aborts the write.
	if input.ContentTransform != nil {
		body, terr := input.ContentTransform(existing)
		if terr != nil {
			return nil, terr
		}
		input.Content = &body
	}

	// IDEA-1494: run the caller's invariant check (open-children
	// guard) against the same in-tx snapshot the UPDATE will write. Closing
	// the guard-vs-write TOCTOU window relies on this ordering — every
	// concurrent UpdateItem on this parent (or its children) blocks on the
	// same advisory key, so the precheck's view of `items` / `item_links`
	// is the one the UPDATE below mutates.
	if precheck != nil {
		if err := precheck(tx, existing); err != nil {
			return nil, err
		}
	}
	// BUG-3812: the unique_scope check, under the lock above, which every
	// writer of this workspace's items takes.
	if err := s.checkUniqueTx(tx, existing.CollectionID, existing.ID, input.UniqueCheck); err != nil {
		return nil, err
	}

	// Field-level merge (IDEA-1480): fold the caller's field patch onto the
	// locked row's current fields and hand the result to the rest of the
	// function as if it were a full `fields` replace. Because the base is the
	// in-tx snapshot, two concurrent single-field patches serialize behind
	// the workspace/parent locks and can't clobber each other. The handler
	// guarantees Fields and FieldsPatch are never both set.
	if input.FieldsPatch != nil {
		merged, mErr := mergeFieldsPatch(existing.Fields, input.FieldsPatch)
		if mErr != nil {
			return nil, mErr
		}
		if len(input.BlankRelationKeys) > 0 {
			merged, mErr = dropBlankStringKeys(merged, input.BlankRelationKeys)
			if mErr != nil {
				return nil, mErr
			}
		}
		input.Fields = &merged
	}

	// BUG-3056: a structured-entry append, onto the locked row (or onto the
	// patch just merged over it). The Append* helpers' unreadable guard runs
	// here too, so a stored value they cannot decode is refused rather than
	// overwritten, exactly as it was when the client ran them.
	if input.ImplementationNoteToAppend != nil || input.DecisionToAppend != nil {
		base := existing.Fields
		if input.Fields != nil {
			base = *input.Fields
		}
		var aErr error
		if input.ImplementationNoteToAppend != nil {
			if base, aErr = models.AppendImplementationNote(base, *input.ImplementationNoteToAppend); aErr != nil {
				return nil, aErr
			}
		}
		if input.DecisionToAppend != nil {
			if base, aErr = models.AppendDecisionLogEntry(base, *input.DecisionToAppend); aErr != nil {
				return nil, aErr
			}
		}
		input.Fields = &base
	}

	// TASK-2257: keep a convention's reserved metadata copy in step with the
	// ordinary keys this write changed. After the BUG-3163 carry guard (the
	// precheck above), on the merged blob, under the same lock.
	if input.Fields != nil {
		mirrored, mErr := mirrorConventionMetadata(existing.Fields, *input.Fields)
		if mErr != nil {
			return nil, mErr
		}
		input.Fields = &mirrored
	}

	// BUG-3407: if the schema the caller validated against has moved since,
	// re-check the keys this write SETS against the schema under the seq lock
	// held above. A patch sets its own keys; a full `fields` write sets the
	// keys whose value differs from the locked row. Carried values are never
	// re-judged.
	if input.ValidatedSchema == nil {
		// No claim: nothing to compare, and the blob is not decoded.
	} else if input.FieldsPatch != nil {
		if err := s.revalidateIfSchemaMovedTx(tx, existing.CollectionID, input.ValidatedSchema, input.FieldsPatch); err != nil {
			return nil, err
		}
	} else if input.Fields != nil {
		set, err := changedFieldKeys(existing.Fields, *input.Fields)
		if err != nil {
			return nil, fmt.Errorf("compare fields: %w", err)
		}
		if err := s.revalidateIfSchemaMovedTx(tx, existing.CollectionID, input.ValidatedSchema, set); err != nil {
			return nil, err
		}
	}

	if input.FieldsFinalize != nil {
		base := existing.Fields
		if input.Fields != nil {
			base = *input.Fields
		}
		body := input.Content
		if body == nil {
			body = input.ExternalContent
		}
		finalized, err := input.FieldsFinalize(tx, existing, base, body)
		if err != nil {
			return nil, err
		}
		if finalized != base {
			input.Fields = &finalized
		}
	}

	ts := now()

	// Create version if content is changing. The new body is Content, or on
	// the applier path ExternalContent, which goes to the live document
	// rather than the row (BUG-3327): either way the body before the edit
	// is what a version must keep.
	bodyEditedWithoutVersion := false
	createdVersionID := ""
	newBody := input.Content
	if newBody == nil {
		newBody = input.ExternalContent
	}
	if newBody != nil && *newBody != existing.Content {
		createdBy := input.LastModifiedBy
		if createdBy == "" {
			createdBy = "user"
		}
		// VersionSource takes precedence so the per-version-row
		// attribution can differ from the (persisted) item source.
		// See ItemUpdate.VersionSource doc comment + TASK-1267.
		source := input.VersionSource
		if source == "" {
			source = input.Source
		}
		if source == "" {
			source = "web"
		}
		// TASK-2198 U4: an op-log recovery is the system's write, not a
		// guessed author's (op-log rows carry no user id).
		if input.Recovered {
			createdBy = models.VersionCreatedBySystem
			source = models.VersionSourceRecovery
		}

		// ForceVersion (e.g. a version restore) and a title change both bypass
		// the per-(actor, source) throttle so a bracketing snapshot is always
		// written when content changes — otherwise a throttled write would move
		// items.content forward with no version anchoring the reverse-patch chain.
		// ForceVersion can mint same-second versions; item_versions ordering
		// uses version_seq (a per-item monotonic counter, BUG-2270) to break
		// second-precision created_at ties, so rapid forced versions resolve
		// in deterministic insertion order. See migration 076/054.
		forceVersion := input.ForceVersion || (input.Title != nil && *input.Title != existing.Title)
		shouldVersion := forceVersion
		if !shouldVersion {
			// Human writes carry no install; app writes never reach this
			// path (they cannot edit content in v1).
			shouldVersion, err = s.shouldCreateItemVersion(tx, id, createdBy, source, "")
			if err != nil {
				return nil, fmt.Errorf("check version throttle: %w", err)
			}
			// BUG-3327: an applier-path edit already stored this exact body as
			// a full-body version, and the tab's flush that follows would store
			// it a second time. That second row would then carry the agent's
			// change in History under the tab user's name, leaving the agent's
			// own row as an empty change. So a FLUSH (collab-snapshot) skips a
			// version whose body the newest version already holds verbatim.
			// Only a flush: any other writer's edit owes its own row even when
			// an earlier throttled edit brought the body back to a versioned
			// one, or that writer's change would read as the
			// earlier writer's.
			if shouldVersion && source == "collab-snapshot" {
				dup, derr := s.newestVersionIsUnflushedApplierRow(tx, id, existing.Content)
				if derr != nil {
					return nil, fmt.Errorf("check duplicate version: %w", derr)
				}
				shouldVersion = !dup
			}
		}

		if shouldVersion {
			vid := newID()
			createdVersionID = vid
			versionContent := existing.Content
			isDiff := false
			// ok is false for a body that is not valid UTF-8, which go-diff
			// cannot patch (BUG-3839): the full body is stored instead.
			patch, patchOK := diff.ReversePatch(existing.Content, *newBody)
			// A reverse patch is resolved backwards from the ROW's body, which
			// on the applier path (ExternalContent, BUG-3327) is still the old
			// body until the tab's flush lands: a patch would resolve against
			// the wrong base in that window. The full body resolves the same
			// whatever the row holds.
			if input.Content != nil && patchOK && diff.IsDiffSmaller(patch, existing.Content) {
				versionContent = patch
				isDiff = true
			}

			// version_seq is a per-item monotonic tie-breaker (BUG-2270):
			// same-second versions (a restore plus rapid edits) tie on
			// created_at, so COALESCE(MAX,0)+1 gives a deterministic order.
			// Race-safe because version creation is serialized per item
			// under the item lock (this runs in the update's own tx).
			// PLAN-2348 U2: an update row holds the body BEFORE its edit, so
			// its recorded change is that body → the one replacing it.
			added, removed := diff.LineCounts(existing.Content, *newBody)
			_, err = tx.Exec(s.q(`
				INSERT INTO item_versions (id, item_id, content, change_summary, created_by, source, is_diff, created_at, version_seq,
				                           user_id, lines_added, lines_removed, is_create, body_sha256)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, (SELECT COALESCE(MAX(version_seq), 0) + 1 FROM item_versions WHERE item_id = ?),
				        ?, ?, ?, ?, ?)
			`), vid, id, versionContent, input.ChangeSummary, createdBy, source, s.dialect.BoolToInt(isDiff), ts, id,
				versionUserID(input.ActorUserID), added, removed, s.dialect.BoolToInt(false), versionBodySHA256(existing.Content))
			if err != nil {
				return nil, fmt.Errorf("create version: %w", err)
			}
		} else {
			bodyEditedWithoutVersion = true
			// The row's body moves on without a version of its own, so a
			// reverse patch in the newest version, made against the body
			// being replaced, would be resolved against one it was never made
			// from (BUG-3745). Only Content moves the row; ExternalContent
			// leaves it, and the patch with it, as they are.
			if input.Content != nil {
				if err := s.rebaseNewestVersionPatch(tx, id, existing.Content, *input.Content); err != nil {
					return nil, fmt.Errorf("rebase newest version: %w", err)
				}
			}
		}
	}

	// PLAN-3578 step 3: a patch's edits, in the same transaction as its
	// version row, so an undo can find them; with the version's id when one
	// was written.
	if input.PatchRecord != nil {
		var vid interface{}
		if createdVersionID != "" {
			vid = createdVersionID
		}
		if _, err := tx.Exec(s.q(`
			INSERT INTO item_patches (id, item_id, workspace_id, edits, version_id, created_at)
			VALUES (?, ?, ?, ?, ?, ?)
		`), input.PatchRecord.ID, id, existing.WorkspaceID, input.PatchRecord.Edits, vid, ts); err != nil {
			return nil, fmt.Errorf("record patch: %w", err)
		}
	}

	// Build update query. Every mutation bumps seq to MAX(seq)+1 per
	// workspace; the local-first read model uses that as a cursor (see
	// nextWorkspaceSeqSubquery / PLAN-1343).
	sets := []string{"updated_at = ?", "seq = " + nextWorkspaceSeqSubquery}
	args := []interface{}{ts, existing.WorkspaceID}

	if input.Title != nil {
		sets = append(sets, "title = ?")
		args = append(args, *input.Title)
		baseSlug := slugify(*input.Title)
		if baseSlug == "" {
			baseSlug = "untitled"
		}
		newSlug, err := s.uniqueSlugExcluding(tx, "items", "workspace_id", existing.WorkspaceID, baseSlug, id)
		if err != nil {
			return nil, fmt.Errorf("unique slug: %w", err)
		}
		sets = append(sets, "slug = ?")
		args = append(args, newSlug)
	}
	if input.Content != nil {
		// BUG-3744: a browser snapshot (or recovery) is refused when its
		// cursor is below the cursor the stored body already covers: a
		// delayed flush from a tab that had seen fewer ops would otherwise
		// overwrite a body built from more, and the GC watermark, which
		// stays where it was, would then sit above content that no longer
		// reflects it. Read in this transaction, after the post-lock re-read
		// above, so it is ordered against every other content writer.
		//
		// A snapshot with NO cursor cannot show what it covers, so once the
		// stored body has recorded one it is refused too: its edits travelled
		// as ops and are in the op-log, so nothing durable is lost. Since
		// BUG-3558 the HTTP handler refuses a cursorless snapshot, so the
		// before-any-cursor-is-recorded (covered == 0) arm serves internal
		// callers only. Cursor -1 in the error marks the missing one.
		// A cursor above MAX(item_yjs_updates.id) (or above 0 on an empty
		// op-log) is refused with SnapshotAheadOfOpLogError for every caller.
		snapshotLike := input.VersionSource == "collab-snapshot" || input.Recovered
		if snapshotLike {
			var covered int64
			if err := tx.QueryRow(s.q(`SELECT content_op_cursor FROM items WHERE id = ?`), id).Scan(&covered); err != nil {
				return nil, fmt.Errorf("read content cursor: %w", err)
			}
			switch {
			case input.OpLogCursor == nil && covered > 0:
				return nil, &SnapshotBehindContentError{Cursor: -1, Covered: covered}
			case input.OpLogCursor != nil && *input.OpLogCursor < covered:
				return nil, &SnapshotBehindContentError{Cursor: *input.OpLogCursor, Covered: covered}
			}
			if input.OpLogCursor != nil {
				var maxID int64
				if err := tx.QueryRow(s.q(`SELECT COALESCE(MAX(id), 0) FROM item_yjs_updates WHERE item_id = ?`), id).Scan(&maxID); err != nil {
					return nil, fmt.Errorf("read max op-log id: %w", err)
				}
				if *input.OpLogCursor > maxID {
					return nil, &SnapshotAheadOfOpLogError{Cursor: *input.OpLogCursor, Max: maxID}
				}
			}
		}
		sets = append(sets, "content = ?")
		args = append(args, *input.Content)
		// Bump the human-readable timestamp on every content
		// update — this is informational and never gates GC.
		sets = append(sets, "content_flushed_at = ?")
		args = append(args, ts)

		// Op-log GC watermark policy (TASK-1309):
		// only advance content_flushed_op_log_id from server-driven
		// full-content writes (CLI / MCP / applier-direct-write /
		// version-restore / PruneAndApply). Browser collab-snapshot
		// PATCHes are NOT eligible because they can't prove their
		// markdown captures every peer op:
		//
		//   Tab A's Y.Doc is at op N. Peer B's op N+1 commits to
		//   the op-log. Tab A's 5s flush PATCHes stale markdown
		//   derived from its op-N view. If we advanced the watermark
		//   to MAX(op-log.id) = N+1 here, the sweeper would later
		//   prune op N+1 — the only durable copy of peer B's edit.
		//
		// VersionSource == "collab-snapshot" is the marker the
		// HTTP handler sets for browser flushes (TASK-1267). All
		// other content writes either rebuild content from full
		// op-log state (PruneAndApply) or replace it wholesale
		// (CLI / version restore) — those CAN safely stamp the
		// watermark to MAX(op-log.id) at write time.
		//
		// **Cursor-gated browser flush** (TASK-1319). Browser
		// flushes carry an OpLogCursor recording the highest
		// op-log id their Y.Doc has applied. When that cursor
		// equals the current MAX(item_yjs_updates.id), the
		// flusher has demonstrably captured every persisted op
		// and we advance the watermark to that id. When the
		// cursor is below MAX, peer ops outside the flusher's
		// view exist; the watermark stays put so the GC sweeper
		// cannot delete them. When the cursor is missing (older
		// clients, malformed bodies) we behave as before — no
		// advancement.
		//
		// An op-log RECOVERY (input.Recovered, TASK-2198 U4) takes the
		// cursor-gated arm too: its markdown was rebuilt from the rows up to
		// its cursor and no further, so stamping MAX would claim a row that
		// committed after the job was built.
		if !snapshotLike {
			sets = append(sets, "content_flushed_op_log_id = (SELECT COALESCE(MAX(id), 0) FROM item_yjs_updates WHERE item_id = ?)")
			args = append(args, id)
			// BUG-3744: a full server-driven write covers every row there is.
			sets = append(sets, "content_op_cursor = (SELECT COALESCE(MAX(id), 0) FROM item_yjs_updates WHERE item_id = ?)")
			args = append(args, id)
		} else if input.OpLogCursor != nil {
			// BUG-3744: the body now covers exactly this cursor (checked above
			// to be at or above what it covered before).
			sets = append(sets, "content_op_cursor = ?")
			args = append(args, *input.OpLogCursor)
			// Conditional advance: the SQL UPDATE stamps the
			// caller's cursor IFF that cursor still matches the
			// current MAX(op-log.id) at COMMIT time. A peer op
			// that lands between the client computing its
			// cursor and this UPDATE running causes MAX to be
			// strictly greater than the cursor, the predicate
			// fails, and the watermark expression evaluates to
			// the existing column value (a no-op). Never
			// regresses, never over-advances.
			sets = append(sets,
				"content_flushed_op_log_id = CASE "+
					"WHEN ? = (SELECT COALESCE(MAX(id), 0) FROM item_yjs_updates WHERE item_id = ?) "+
					"THEN ? "+
					"ELSE content_flushed_op_log_id "+
					"END")
			args = append(args, *input.OpLogCursor, id, *input.OpLogCursor)
		}
	}
	if input.Fields != nil {
		// IDEA-1486: normalize the empty-string sentinel to a valid JSON
		// object before writing. After the NOT NULL DEFAULT '{}'
		// hardening, Postgres rejects "" at JSONB type-validation and
		// SQLite would silently store invalid JSON. Same boundary
		// normalization as CreateItem (items.go:103-110) and the
		// IDEA-1484 precedent at collections.go:248. Shape validation
		// (object vs. array vs. primitive) is handled at the handler
		// boundary by ItemUpdate.UnmarshalJSON (BUG-1144).
		fields := *input.Fields
		if fields == "" {
			fields = "{}"
		}
		sets = append(sets, "fields = ?")
		args = append(args, fields)
	}
	if input.Tags != nil {
		// IDEA-1486: same empty-string coercion as fields above, but
		// tags is array-shaped so the default is "[]". Mirrors
		// CreateItem at items.go:107-110.
		tags := *input.Tags
		if tags == "" {
			tags = "[]"
		}
		sets = append(sets, "tags = ?")
		args = append(args, tags)
	}
	if input.Pinned != nil {
		sets = append(sets, "pinned = ?")
		args = append(args, s.dialect.BoolToInt(*input.Pinned))
	}
	if input.SortOrder != nil {
		sets = append(sets, "sort_order = ?")
		args = append(args, *input.SortOrder)
	}
	if input.ParentID != nil {
		sets = append(sets, "parent_id = ?")
		args = append(args, *input.ParentID)
	}
	// An explicit empty string clears the assignment, same as
	// ClearAssignedUser / ClearAgentRole: it's what a JSON client sends
	// when a user blanks the field, validateAssignmentScope already
	// treats "" as "nothing to validate", and binding it verbatim would
	// hit the FK instead of writing NULL (BUG-2566).
	if input.AssignedUserID != nil && *input.AssignedUserID != "" {
		sets = append(sets, "assigned_user_id = ?")
		args = append(args, *input.AssignedUserID)
	} else if input.ClearAssignedUser || (input.AssignedUserID != nil && *input.AssignedUserID == "") {
		sets = append(sets, "assigned_user_id = NULL")
	}
	if input.AgentRoleID != nil && *input.AgentRoleID != "" {
		newRoleID := *input.AgentRoleID
		sets = append(sets, "agent_role_id = ?")
		args = append(args, newRoleID)
		prevRoleID := ""
		if existing.AgentRoleID != nil {
			prevRoleID = *existing.AgentRoleID
		}
		if newRoleID != prevRoleID {
			roleSortOrder, err := s.nextRoleLaneArrivalSortOrderTx(tx, existing.WorkspaceID, newRoleID)
			if err != nil {
				return nil, fmt.Errorf("compute role_sort_order: %w", err)
			}
			sets = append(sets, "role_sort_order = ?")
			args = append(args, roleSortOrder)
		}
	} else if input.ClearAgentRole || (input.AgentRoleID != nil && *input.AgentRoleID == "") {
		sets = append(sets, "agent_role_id = NULL")
	}
	if input.LastModifiedBy != "" {
		sets = append(sets, "last_modified_by = ?")
		args = append(args, input.LastModifiedBy)
	}
	// BUG-3372: which account made this change. Only a write that names one
	// moves it; a system writer (recovery, a migration) leaves the last
	// human's id in place rather than erasing it.
	if input.ActorUserID != "" {
		sets = append(sets, "last_modified_by_user_id = ?")
		args = append(args, input.ActorUserID)
	}
	if input.Source != "" {
		sets = append(sets, "source = ?")
		args = append(args, input.Source)
	}

	// Capture the pre-update status BEFORE the UPDATE runs, so the
	// transition log below records an accurate from_status. `existing` is
	// now UNCONDITIONALLY the locked, in-tx snapshot (see the re-read
	// above, widened by TASK-2533 to cover every
	// existing.* comparison in this function, not just this one) — no
	// separate defensive re-read needed here anymore. Reading here,
	// before the UPDATE, is essential: a re-read after the UPDATE would
	// see the new status and the hop would vanish.
	var statusBefore, doneKey string
	if input.Fields != nil {
		doneKey = s.doneFieldKeyQ(tx, existing.CollectionID)
		statusBefore = extractFieldValue(existing.Fields, doneKey)
	}

	// Stamp pad-attachment: references carried by the new content /
	// fields BEFORE the UPDATE (see the ORDERING note on
	// stampAttachmentRefsTx — the stamp's row locks make a concurrent
	// GC claim wait out this tx). Covers every funnel into this core:
	// item PATCH, the collab-snapshot flush, version restore, and bulk
	// updates. input.Fields is already the RESOLVED blob here (a
	// fields_patch was merged into it above).
	{
		var refTexts []string
		if input.Content != nil {
			refTexts = append(refTexts, *input.Content)
		}
		if input.Fields != nil {
			refTexts = append(refTexts, *input.Fields)
		}
		if len(refTexts) > 0 {
			if err := stampAttachmentRefsTx(tx, s, existing.WorkspaceID, refTexts...); err != nil {
				return nil, err
			}
		}
	}

	args = append(args, id)
	query := fmt.Sprintf("UPDATE items SET %s WHERE id = ?", strings.Join(sets, ", "))
	_, err = tx.Exec(s.q(query), args...)
	if err != nil {
		return nil, fmt.Errorf("update item: %w", err)
	}

	// Durable restore boundary (BUG-2264): stamp last_restore_seq with the seq
	// this UPDATE just assigned. A second statement (not a SET on the UPDATE
	// above) because seq is computed there via nextWorkspaceSeqSubquery, so
	// `last_restore_seq = seq` in the same statement would read the OLD seq; a
	// follow-up UPDATE in the SAME tx reads the freshly-committed-to-row value.
	// Atomic with the content write + op-log prune (all in this one tx), so the
	// boundary can never be torn from the restore it fences.
	if input.MarkRestoreBoundary {
		if _, err = tx.Exec(s.q("UPDATE items SET last_restore_seq = seq WHERE id = ?"), id); err != nil {
			return nil, fmt.Errorf("stamp restore boundary: %w", err)
		}
	}

	// Record a structured status transition when the fields blob was part
	// of this update AND the `status` value actually changed. Written in
	// the same tx as the item UPDATE so the transition log can never
	// diverge from the item's persisted status, and — unlike the activity
	// feed — NOT debounced, so every hop (open → in-progress → done) is its
	// own row. This is the canonical timestamp source for the Reports
	// completed-throughput and cycle-time series (PLAN-1628 / TASK-1637).
	if input.Fields != nil {
		newStatus := extractFieldValue(*input.Fields, doneKey)
		// Record any change in the done-field value, INCLUDING a clear
		// (X → ""). input.Fields is the full merged blob (CLI/handler merge
		// before write), so newStatus == "" genuinely means the field was
		// cleared, not omitted — recording it keeps the as-of-T reconstruction
		// accurate (an item cleared back to no-status reads as open).
		if newStatus != statusBefore {
			if _, err = tx.Exec(s.q(`
				INSERT INTO status_transitions (id, item_id, workspace_id, collection_id, field_key, from_status, to_status, created_at, seq)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, `+nextTransitionSeqSubquery+`)
			`), newID(), id, existing.WorkspaceID, existing.CollectionID, doneKey, statusBefore, newStatus, ts); err != nil {
				return nil, fmt.Errorf("record status transition: %w", err)
			}
			if err := s.openGatesForBlockerTx(tx, existing.WorkspaceID, id); err != nil {
				return nil, err
			}
			mutSignal.StatusChanged = true
			mutSignal.StatusFieldKey = doneKey
			mutSignal.FromStatus = statusBefore
			mutSignal.ToStatus = newStatus
		}
	}

	// Title rename — cascade to title-form backlinks. Fires whether
	// content changed or not. ORDER MATTERS: cascade runs BEFORE
	// replaceWikiLinks(self) so the pre-existing wl rows pointing
	// at self via target_item_id=renamedItemID are still present
	// when cascade does its SELECT. Previously
	// the order (re-index self → cascade) silently
	// breaking the self-ref cascade on title+content combined
	// updates: re-indexing self first would delete the self-row
	// that cascade needs to find. Function early-returns when
	// oldTitle == newTitle so title-shaped-but-unchanged updates
	// pay nothing. PLAN-1593 / TASK-1595.
	if input.Title != nil && *input.Title != existing.Title {
		// excludeSelf=true when the caller also supplied new content
		// — they're authoritatively rewriting the renamed item's own
		// body and the cascade should respect that. Self-refs in
		// title-only renames still get cascade-rewritten so stale
		// `[[Old Title]]` literals in unmodified content don't go
		// broken. Mirrors documents.go::updateLinksInTx's pattern.
		excludeSelf := input.Content != nil
		if err := s.cascadeTitleRename(tx, id, existing.WorkspaceID, existing.Title, *input.Title, excludeSelf); err != nil {
			return nil, fmt.Errorf("cascade title rename: %w", err)
		}
	}

	// Re-index [[...]] wiki-links if the content was part of this
	// update (regardless of whether the new content equals the old —
	// the caller already paid the UPDATE cost so the delete-then-insert
	// is cheap and keeps the index consistent if a previous reparse
	// left stale rows). When `input.Content == nil` the content
	// wasn't touched, so the existing rows remain valid and we skip
	// work. PLAN-1593 / TASK-1594.
	//
	// Read items.content fresh from the DB instead of using
	// *input.Content directly: cascadeTitleRename above may have
	// rewritten the renamed item's own content if it contained
	// self-references (`[[oldTitle]]` → `[[newTitle]]`), and we
	// want the index to reflect that post-cascade state. Without
	// the fresh read, this re-index would overwrite the cascade-
	// rewritten rows back to whatever the user submitted, undoing
	// the cascade's effect.
	if input.Content != nil {
		currentContent := *input.Content
		if input.Title != nil && *input.Title != existing.Title {
			if err := tx.QueryRow(s.q(`SELECT content FROM items WHERE id = ?`), id).Scan(&currentContent); err != nil {
				return nil, fmt.Errorf("re-read self content after cascade: %w", err)
			}
		}
		if err := s.replaceWikiLinks(tx, id, existing.WorkspaceID, currentContent); err != nil {
			return nil, fmt.Errorf("index wiki links: %w", err)
		}
	}

	// Re-index `relation` values when the blob was written (PLAN-2857 U5).
	//
	// Read the blob BACK from the row rather than indexing *input.Fields. An
	// update's field write is a server-side field-level MERGE (IDEA-1480), so
	// what was submitted is not what was stored — indexing the submission
	// would drop the edges of every key the caller did not mention. Reading
	// the row makes the index match stored truth by construction, which is the
	// only version of this that stays true as the merge rules change.
	if input.Fields != nil {
		var storedFields string
		if err := tx.QueryRow(s.q(`SELECT fields FROM items WHERE id = ?`), id).Scan(&storedFields); err != nil {
			return nil, fmt.Errorf("re-read fields for relation index: %w", err)
		}
		if _, err := s.replaceRelationLinks(tx, id, existing.WorkspaceID, existing.CollectionID, storedFields); err != nil {
			return nil, fmt.Errorf("index relation links: %w", err)
		}
	}

	// TASK-3462: a built-in update records the version it gave the item in
	// the same transaction as the write, so the two cannot disagree.
	if input.BuiltinSeed != nil {
		if err := s.setBuiltinSeedTx(tx, id, *input.BuiltinSeed); err != nil {
			return nil, err
		}
	}

	// BUG-2013: apply the parent-link mutation INSIDE this tx, after the
	// field write. A failure here (cycle detected, DB error) rolls the
	// whole transaction back, so the caller can never observe the field
	// update committed while the parent link write failed. The new
	// parent's advisory lock was already folded into the acquisition
	// above, so setParentLinkTx's re-lock is a no-op.
	// PROVIDED IS NOT CHANGED. Clearing an already-unparented
	// item deletes zero rows; forcing item.updated for it would describe a
	// mutation that did not happen. The set branch always writes — it is a
	// DELETE-then-INSERT that bumps the row either way.
	var hierarchyChanged bool
	if parentLink != nil && parentLink.Provided {
		if parentLink.ParentID != "" {
			if _, err := s.setParentLinkTx(tx, parentLink.WorkspaceID, id, parentLink.ParentID, parentLink.CreatedBy, parentLink.UserID); err != nil {
				return nil, err
			}
			hierarchyChanged = true
		} else {
			removed, err := s.clearParentLinkTx(tx, id, existing.WorkspaceID)
			if err != nil {
				return nil, err
			}
			hierarchyChanged = removed
		}
	}

	// Read the updated row WITHIN the tx, BEFORE commit (BUG-2264). A
	// post-commit re-read (s.GetItem) can fail AFTER a successful commit —
	// making a committed update look failed to the caller (version-restore
	// treats that as "roll back the room" and diverges) — and can observe a
	// concurrent writer's later seq. getItemTx sees exactly this tx's own write
	// (identical SQL to GetItem); a read failure here rolls the tx back cleanly,
	// so a nil error is an unambiguous "this update committed, with this seq".
	updated, err := s.getItemTx(tx, id)
	if err != nil {
		return nil, err
	}
	if updated == nil {
		return nil, nil
	}

	// Assignment delta, read from the same in-tx before/after snapshots
	// used for the status delta above — `existing` is now UNCONDITIONALLY
	// this transaction's locked, in-tx pre-write view (TASK-2533),
	// `updated` is this transaction's own committed
	// write. Comparing the two committed values (rather than re-deriving
	// "after" from input.AssignedUserID / ClearAssignedUser) sidesteps
	// having to duplicate that tri-state set/clear/untouched logic here.
	beforeAssignee, afterAssignee := "", ""
	if existing.AssignedUserID != nil {
		beforeAssignee = *existing.AssignedUserID
	}
	if updated.AssignedUserID != nil {
		afterAssignee = *updated.AssignedUserID
	}
	if beforeAssignee != afterAssignee {
		mutSignal.AssignmentChanged = true
		mutSignal.FromAssignedUserID = beforeAssignee
		mutSignal.ToAssignedUserID = afterAssignee
	}
	if mutSignal.StatusChanged || mutSignal.AssignmentChanged {
		sig := mutSignal
		updated.LastMutation = &sig
	}
	// Unconditional, unlike LastMutation above: a caller diffing against the
	// pre-image needs it on EVERY successful update, and "nil means nothing
	// changed" would be indistinguishable from "nil because this path forgot
	// to set it" at exactly the call site that must not guess (BUG-2776).
	updated.PreUpdate = &preUpdate
	updated.BodyEditedWithoutVersion = bodyEditedWithoutVersion
	updated.CreatedVersionID = createdVersionID

	// The choke point (SPEC-3 / TASK-2658). Emitted here — after the in-tx
	// read-back and after the status/assignment deltas are computed, before
	// COMMIT — because this is the first point where BOTH facts the event
	// needs are known: what the row now holds, and what changed to get there.
	// The prior status comes from the same in-tx before/after comparison that
	// wrote the status_transitions row, so the event and the transition log
	// cannot disagree about what happened.
	if err := s.emitItemUpdateEventsTx(tx, existing, updated, mutSignal.StatusChanged, mutSignal.FromStatus, doneKey, opt.batchID, hierarchyChanged); err != nil {
		return nil, err
	}
	// TASK-3937: tell a new assignee, on this transaction. Self-assignment
	// notifies nobody; an empty actor (a system writer) is not the assignee.
	if mutSignal.AssignmentChanged {
		if err := s.enqueueAssignedNotificationTx(tx, updated, mutSignal.ToAssignedUserID, input.ActorUserID, updated.LastModifiedBy == "agent"); err != nil {
			return nil, err
		}
		// TASK-4351: a commitment's journal records who held it. Same
		// transaction, so the journal and the assignee cannot disagree.
		journalID, err := s.journalAssigneeChangeTx(tx, updated.ID, mutSignal.FromAssignedUserID, mutSignal.ToAssignedUserID)
		if err != nil {
			return nil, err
		}
		if err := s.enqueueUnassignedNotificationTx(tx, updated, mutSignal.FromAssignedUserID, journalID, input.ActorUserID, updated.LastModifiedBy == "agent"); err != nil {
			return nil, err
		}
	}
	// Enqueued on EVERY update, including ones that change nothing a
	// question can see: whether the state changed is the runner's state-hash
	// check, not a guess made here (TASK-3117). No-op with no provider.
	if err := s.enqueueDecisionJobsTx(tx, updated.WorkspaceID, updated.ID, updated.CollectionID); err != nil {
		return nil, err
	}
	// TASK-3585: the caller's last word inside this transaction (the
	// idempotency key's answer, guarded by its claim token). Its error rolls
	// the whole write back.
	if input.AfterWriteTx != nil {
		if err := input.AfterWriteTx(tx, updated); err != nil {
			return nil, err
		}
	}

	// Routed through the seam so a test can reproduce the ONE commit outcome
	// this path must survive and cannot otherwise be shown: a transaction that
	// durably landed whose acknowledgement was lost, which surfaces here as an
	// ordinary error (BUG-2994). Nil in production, where this is tx.Commit().
	commit := tx.Commit
	if s.commitItemUpdate != nil {
		commit = func() error { return s.commitItemUpdate(tx) }
	}
	if err := commit(); err != nil {
		return nil, err
	}
	if mutSignal.AssignmentChanged {
		// The recipient of a floating schedule on this item changed (TASK-4102).
		s.resetFloatingForItem(id)
	}

	return updated, nil
}

// DeleteItem soft-deletes the item by stamping deleted_at and bumping
// the workspace-scoped seq so delta-sync clients see the tombstone.
// The seq bump uses the same MAX(seq)+1 subquery the other mutations
// rely on; the advisory lock keeps concurrent Postgres writes from
// racing on it.
func (s *Store) DeleteItem(id string, opts ...MutationOption) error {
	opt := newMutationOptions(opts)
	// Look up the workspace before the write so we can key the
	// advisory lock and the seq subquery. The lookup tolerates
	// already-deleted items (we still need to short-circuit cleanly
	// in that case) by reading the include-deleted variant.
	existing, err := s.GetItemIncludeDeleted(id)
	if err != nil {
		return err
	}
	if existing == nil {
		return sql.ErrNoRows
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err := s.acquireWorkspaceSeqLock(tx, existing.WorkspaceID); err != nil {
		return err
	}

	// SPEC-3 §Bindings requires item.deleted to carry the FINAL PRE-ARCHIVE
	// state — that snapshot is the only thing keeping a deleted item
	// addressable to binding predicates, since they never consult the live
	// store. Read it here: in-tx, under the seq lock already held, and before
	// the UPDATE while the row is still live (getItemTx filters archived rows,
	// so after the write it would return nil).
	//
	// In-tx rather than reusing the pre-tx `existing` read above: that read
	// happened before the lock, so a concurrent update landing in between
	// would make the event describe a state that was never the final one.
	preArchive, err := s.getItemTx(tx, id)
	if err != nil {
		return fmt.Errorf("read pre-archive snapshot: %w", err)
	}

	ts := now()
	result, err := tx.Exec(s.q(`
		UPDATE items SET deleted_at = ?, updated_at = ?, seq = `+nextWorkspaceSeqSubquery+`
		WHERE id = ? AND deleted_at IS NULL
	`), ts, ts, existing.WorkspaceID, id)
	if err != nil {
		return fmt.Errorf("delete item: %w", err)
	}
	rows, _ := result.RowsAffected()
	if rows == 0 {
		return sql.ErrNoRows
	}

	// A re-delete of an already-archived item must announce nothing: the
	// mutation did not happen, and an event for it would be a lie the outbox
	// exists not to tell.
	//
	// In the CURRENT code order, the zero-row return above is what produces
	// that: the UPDATE carries `deleted_at IS NULL`, so a second delete
	// matches nothing and this line is never reached.
	//
	// The `preArchive != nil` check is therefore NOT a second re-delete guard:
	// it is unreachable for that case today. What it IS: the guard that keeps
	// this correct if the order or the predicate ever changes — moving this
	// emit above the zero-row return leaves the re-delete test green, because
	// getItemTx filters archived rows and `preArchive` is already nil by then.
	//
	// It also covers the ordinary case where the pre-archive read found no
	// live row at all, which must not emit an event for an item that was not
	// there to archive.
	if preArchive != nil {
		if err := s.emitItemEventTx(tx, kernelevents.ItemDeleted, preArchive, nil, opt.batchID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RestoreItem un-archives a soft-deleted item and bumps the
// workspace-scoped seq so delta-sync clients re-materialize the row.
// Same lock + subquery shape as DeleteItem.
func (s *Store) RestoreItem(id string, opts ...MutationOption) (*models.Item, error) {
	opt := newMutationOptions(opts)
	// BUG-2073: retry if the item's parent set moves during lock acquisition.
	return retryOnParentSetChanged(func() (*models.Item, error) {
		return s.restoreItemOnce(id, opt)
	})
}

func (s *Store) restoreItemOnce(id string, opt mutationOptions) (*models.Item, error) {
	existing, err := s.GetItemIncludeDeleted(id)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, sql.ErrNoRows
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	if err := s.acquireWorkspaceSeqLock(tx, existing.WorkspaceID); err != nil {
		return nil, err
	}

	// BUG-3101: a restore raises items_per_workspace's live count, so it is
	// decided here, under the seq lock every item insert and restore takes. The
	// row being restored is not counted yet, so the count is taken as it
	// stands. Only a row that is still archived is checked: restoring a live
	// item is not-found below, and must not turn into a plan refusal.
	if opt.planLimit {
		var archived bool
		if err := tx.QueryRow(s.q(`SELECT deleted_at IS NOT NULL FROM items WHERE id = ?`), id).Scan(&archived); err != nil {
			if err == sql.ErrNoRows {
				return nil, sql.ErrNoRows
			}
			return nil, fmt.Errorf("restore item: read archived state: %w", err)
		}
		if archived {
			if err := s.enforceWorkspaceLimitTx(tx, existing.WorkspaceID, "items_per_workspace"); err != nil {
				return nil, err
			}
		}
	}

	// Restoring an item resurrects it
	// as a (potentially non-terminal) child of EVERY parent it's
	// linked to (one item can have both a `parent` and an
	// `implements` link). Lock ALL of those parents' children-keys
	// via the canonical sorted-multi-lock helper so concurrent
	// UpdateItemWithPreCheck callers on any of them see this
	// resurrection in their post-lock snapshots.
	//
	// Pre-fix this called AcquireParentChildrenLock for a single
	// LIMIT 1 row — a multi-parent child would have left another
	// parent's precheck racing the resurrection.
	//
	// BUG-2073: route through the shared acquireParentChildrenLocksForUpdate
	// helper (rather than an inline read-then-lock) so RestoreItem also holds
	// the restored item's OWN (id) lock and re-reads the parent set under it —
	// closing the read-then-lock window this path shared with UpdateItem.
	if err := s.acquireParentChildrenLocksForUpdate(tx, id); err != nil {
		return nil, err
	}

	// BUG-5410: another item may have taken a unique_scope value while this one
	// was archived.
	if err := s.checkUniqueOnRestoreTx(tx, id); err != nil {
		return nil, err
	}

	// BUG-2629: re-assert the item's attachment references at the moment it
	// becomes live again. While archived, the live AttachmentReferenced scan
	// can't see this item's refs, so the orphan GC may have let their
	// last_referenced_at go stale; a claim racing this restore keys on that
	// stamp (not the live scan). Stamp BEFORE the deleted_at clear, in this
	// tx, per stampAttachmentRefsTx's ORDERING note: the stamp's row-lock
	// makes a concurrent claim block until commit and then re-evaluate
	// against the fresh stamp — refusing. (Prevention only: a blob already
	// reclaimed is gone, and the stamp matches zero rows — see BUG-2629.)
	if err := stampAttachmentRefsTx(tx, s, existing.WorkspaceID, existing.Content, existing.Fields); err != nil {
		return nil, err
	}

	ts := now()
	result, err := tx.Exec(s.q(`
		UPDATE items SET deleted_at = NULL, updated_at = ?, seq = `+nextWorkspaceSeqSubquery+`
		WHERE id = ? AND deleted_at IS NOT NULL
	`), ts, existing.WorkspaceID, id)
	if err != nil {
		return nil, fmt.Errorf("restore item: %w", err)
	}
	rows, _ := result.RowsAffected()
	if rows == 0 {
		return nil, sql.ErrNoRows
	}

	// Re-derive the relation index for the item coming back (PLAN-2857 U5).
	//
	// Restore writes no `fields`, which is why this site does not appear in
	// the list of field-writing hooks — and it is a hole exactly because the
	// index depends on the item being LIVE as well as on (blob, schema).
	// ReindexCollectionRelationLinks deliberately skips soft-deleted items, so
	// a schema change that happens WHILE an item is deleted never reaches it:
	// the item comes back carrying whatever rows it had before, against a
	// schema that has moved. Both directions bite — a field that became a
	// relation leaves the restored item missing edges, one that stopped being
	// a relation leaves it with edges it should not have.
	if _, err := s.replaceRelationLinks(tx, id, existing.WorkspaceID, existing.CollectionID, existing.Fields); err != nil {
		return nil, fmt.Errorf("index relation links on restore: %w", err)
	}

	// item.restored carries the POST-restore snapshot (SPEC-3 v1.1). Read
	// after the UPDATE, in-tx: the row is live again at this point, so
	// getItemTx sees it, and the snapshot reflects the state a consumer will
	// find if it goes looking. Restore was silent before v1.1 — an item could
	// reappear with no observable event, which broke every consumer's model of
	// what exists.
	restored, err := s.getItemTx(tx, id)
	if err != nil {
		return nil, fmt.Errorf("read post-restore snapshot: %w", err)
	}
	if restored != nil {
		if err := s.emitItemEventTx(tx, kernelevents.ItemRestored, restored, nil, opt.batchID); err != nil {
			return nil, err
		}
		// Restore is a door: a job owed when the item was
		// deleted was dropped as gone, so without this the item returns with
		// stale answers and nothing scheduled. If nothing changed while it was
		// away, the runner finds its old answers current and makes no call.
		if err := s.enqueueDecisionJobsTx(tx, restored.WorkspaceID, restored.ID, restored.CollectionID); err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if s.afterItemRestoreOrMoveCommit != nil {
		s.afterItemRestoreOrMoveCommit(id)
	}
	// Return the in-tx snapshot, not a post-commit re-read (BUG-2717, the
	// update path's BUG-2264 reasoning): a re-read can fail AFTER the commit
	// succeeded, making a committed restore look failed, and can observe a
	// concurrent writer's later seq. getItemTx ran GetItem's SQL inside this
	// tx, so the shape is identical and the row is exactly this restore's.
	// emitItemEventTx scrubbed a CLONE for the payload, so this is unscrubbed.
	return restored, nil
}

func (s *Store) SearchItems(workspaceID, query string) ([]ItemSearchResult, error) {
	// Whitespace-only queries collapse to empty after FTS5 sanitization and
	// would error on `MATCH ''`. Treat them as no-result rather than failing.
	// See BUG-818.
	if strings.TrimSpace(query) == "" {
		return []ItemSearchResult{}, nil
	}

	var sqlQuery string
	var args []interface{}

	if s.dialect.Driver() == DriverPostgres {
		// PostgreSQL: search_vector lives on the items table (aliased as "i").
		ftsSnippet, snippetArgs := s.dialect.FTSSnippet("i", 1, "i.content", query)
		ftsMatch, matchArgs := s.dialect.FTSMatch("i", "search_vector", query)
		ftsRank, rankArgs := s.dialect.FTSRank("i", "search_vector", query)

		sqlQuery = fmt.Sprintf(`
			SELECT i.id, i.workspace_id, i.collection_id, i.title, i.slug, i.content, `+contentStateSQL+`, i.fields, i.tags,
			       i.pinned, i.sort_order, i.parent_id, i.assigned_user_id, i.agent_role_id, i.role_sort_order,
			       i.created_by, i.last_modified_by, i.source,
			       i.item_number, i.seq, i.created_at, i.updated_at,
			       c.slug, c.name, c.icon, c.prefix,
			       COALESCE(au.name, ''), COALESCE(au.email, ''),
			       COALESCE(ar.name, ''), COALESCE(ar.slug, ''), COALESCE(ar.icon, ''),
			       %s as snippet,
			       %s as rank_score
			FROM items i
			JOIN collections c ON c.id = i.collection_id
			LEFT JOIN users au ON au.id = i.assigned_user_id
			LEFT JOIN agent_roles ar ON ar.id = i.agent_role_id
			WHERE %s
			AND i.deleted_at IS NULL
		`, ftsSnippet, ftsRank, ftsMatch)
		args = append(append(snippetArgs, rankArgs...), matchArgs...)
	} else {
		// SQLite: uses FTS5 virtual table "items_fts".
		ftsSnippet, snippetArgs := s.dialect.FTSSnippet("items_fts", 1, "i.content", query)
		ftsMatch, matchArgs := s.dialect.FTSMatch("items_fts", "search_vector", query)
		ftsRank, rankArgs := s.dialect.FTSRank("items_fts", "search_vector", query)

		sqlQuery = fmt.Sprintf(`
			SELECT i.id, i.workspace_id, i.collection_id, i.title, i.slug, i.content, `+contentStateSQL+`, i.fields, i.tags,
			       i.pinned, i.sort_order, i.parent_id, i.assigned_user_id, i.agent_role_id, i.role_sort_order,
			       i.created_by, i.last_modified_by, i.source,
			       i.item_number, i.seq, i.created_at, i.updated_at,
			       c.slug, c.name, c.icon, c.prefix,
			       COALESCE(au.name, ''), COALESCE(au.email, ''),
			       COALESCE(ar.name, ''), COALESCE(ar.slug, ''), COALESCE(ar.icon, ''),
			       %s as snippet,
			       %s as rank_score
			FROM items_fts fts
			JOIN items i ON i.rowid = fts.rowid
			JOIN collections c ON c.id = i.collection_id
			LEFT JOIN users au ON au.id = i.assigned_user_id
			LEFT JOIN agent_roles ar ON ar.id = i.agent_role_id
			WHERE %s
			AND i.deleted_at IS NULL
		`, ftsSnippet, ftsRank, ftsMatch)
		// Sanitize the user query so FTS5 special characters (hyphens, boolean
		// operators) are treated as literals — see BUG-818.
		args = append(append(snippetArgs, rankArgs...), matchArgs...)
	}

	if workspaceID != "" {
		sqlQuery += " AND i.workspace_id = ?"
		args = append(args, workspaceID)
	}

	if s.dialect.Driver() == DriverPostgres {
		sqlQuery += " ORDER BY rank_score DESC LIMIT 50"
	} else {
		sqlQuery += " ORDER BY rank_score LIMIT 50"
	}

	rows, err := s.db.Query(s.q(sqlQuery), args...)
	if err != nil {
		return nil, fmt.Errorf("search items: %w", err)
	}
	defer rows.Close()

	var results []ItemSearchResult
	for rows.Next() {
		var r ItemSearchResult
		var createdAt, updatedAt string
		var pinned bool
		if err := rows.Scan(
			&r.Item.ID, &r.Item.WorkspaceID, &r.Item.CollectionID, &r.Item.Title, &r.Item.Slug,
			&r.Item.Content, &r.Item.ContentState, &r.Item.Fields, &r.Item.Tags,
			&pinned, &r.Item.SortOrder, &r.Item.ParentID, &r.Item.AssignedUserID, &r.Item.AgentRoleID, &r.Item.RoleSortOrder,
			&r.Item.CreatedBy, &r.Item.LastModifiedBy,
			&r.Item.Source, &r.Item.ItemNumber, &r.Item.Seq, &createdAt, &updatedAt,
			&r.Item.CollectionSlug, &r.Item.CollectionName, &r.Item.CollectionIcon, &r.Item.CollectionPrefix,
			&r.Item.AssignedUserName, &r.Item.AssignedUserEmail,
			&r.Item.AgentRoleName, &r.Item.AgentRoleSlug, &r.Item.AgentRoleIcon,
			&r.Snippet, &r.Rank,
		); err != nil {
			return nil, err
		}
		r.Item.Pinned = pinned
		r.Item.CreatedAt = parseTime(createdAt)
		r.Item.UpdatedAt = parseTime(updatedAt)
		r.Item.ComputeRef()
		r.Item.Content = "" // Don't include full content in search results
		results = append(results, r)
	}
	return results, rows.Err()
}

// --- Item Links ---

func (s *Store) CreateItemLink(workspaceID string, input models.ItemLinkCreate, sourceID string) (*models.ItemLink, error) {
	id := newID()
	ts := now()

	linkType, err := models.NormalizeItemLinkType(input.LinkType)
	if err != nil {
		return nil, err
	}
	if sourceID == input.TargetID {
		return nil, fmt.Errorf("cannot link an item to itself")
	}
	createdBy := input.CreatedBy
	if createdBy == "" {
		createdBy = "user"
	}

	// BUG-2074: a `parent` link is the same graph edge SetParentLink writes and
	// the only link_type checkParentCycleQ's ancestor walk follows. Route it
	// through SetParentLink so it gets the FULL guarded parent-edge protocol:
	//   - single-parent DELETE-then-INSERT (so a child can't accumulate two
	//     `parent` rows — the append-only insert below would, and the cycle
	//     walk only follows ONE arbitrary parent per source, so a second row
	//     would let an N-hop cycle hide on the un-walked branch);
	//   - the workspace-scoped cycle lock + checkParentCycleQ under lock;
	//   - the errParentSetChanged retry wrapper.
	// The plain append-only INSERT below is only safe for NON-parent link types
	// (blocks / supersedes / implements / related / …), none of which the cycle
	// walk follows.
	if linkType == models.ItemLinkTypeParent {
		return s.SetParentLinkAs(workspaceID, sourceID, input.TargetID, createdBy, input.UserID)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	// Structural relationships change the source item's local-first
	// is_unparented metadata. Take the seq lock before the per-item child
	// locks (the repository-wide lock order) so the link insert and source
	// seq bump commit atomically without duplicate Postgres cursors.
	if linkType == models.ItemLinkTypeImplements {
		if err := s.acquireWorkspaceSeqLock(tx, workspaceID); err != nil {
			return nil, err
		}
	}

	// When this link puts `sourceID` into the
	// children-set of `target` (i.e. linkType ∈ childLinkTypes), lock
	// the target's parent-children key so a concurrent
	// UpdateItemWithPreCheck on the target can't read 0 open children
	// while we're about to attach a non-terminal one. Non-child link
	// types (blocks, supersedes, …) don't affect the children-set so
	// we skip the lock — keeps the common case lock-free.
	//
	// BUG-2073: ALSO lock the SOURCE item's key. Attaching sourceID as a
	// child of target adds a parent to sourceID, so sourceID's own lock must
	// be held for the "the child lock freezes an item's parent set" invariant
	// that acquireParentChildrenLocksForUpdate / setParentLinkTx rely on to
	// hold — otherwise a concurrent UpdateItem(sourceID) could miss this new
	// parent on its post-lock re-read. Both keys go through the sorted helper,
	// so the two-key grab stays deadlock-free.
	//
	// (The `parent` link_type never reaches here — it is routed through
	// SetParentLink above for the full guarded parent-edge protocol; BUG-2074.
	// The remaining child-link type that lands here is 'implements', which the
	// cycle walk does not follow, so no cycle guard is needed.)
	if isChildLinkType(linkType) {
		if err := s.AcquireParentChildrenLocks(tx, sourceID, input.TargetID); err != nil {
			return nil, err
		}
	}

	if _, err := tx.Exec(s.q(`
		INSERT INTO item_links (id, workspace_id, source_id, target_id, link_type, created_by, created_at, user_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`), id, workspaceID, sourceID, input.TargetID, linkType, createdBy, ts, versionUserID(input.UserID)); err != nil {
		return nil, fmt.Errorf("create item link: %w", err)
	}
	if linkType == models.ItemLinkTypeImplements {
		if err := s.bumpStructuralLinkSourceTx(tx, workspaceID, sourceID); err != nil {
			return nil, err
		}
	}

	// Read back INSIDE the transaction, before the commit (TASK-3406, the
	// BUG-3405 shape): a deletion landing after the commit (an account
	// deletion, a revoke, a cascade) cannot turn a successful write into
	// a nil result.
	out, err := s.getItemLinkQ(tx, id)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit create item link: %w", err)
	}
	afterCommitReadback("item_link", id)
	return out, nil
}

// getItemLink is the unfiltered post-insert readback used by CreateItemLink to
// hydrate the freshly-inserted row with collection/source/target metadata. It
// intentionally does NOT filter on items.deleted_at IS NULL: the only caller
// is the immediate readback after INSERT, and a delete race against either
// endpoint would otherwise cause the just-successful insert to return nil
// (PR #259). User-facing surfaces all read links via
// GetItemLinks (plural) or GetParentForItem, both of which DO filter.
func (s *Store) getItemLinkQ(q Queryer, id string) (*models.ItemLink, error) {
	var link models.ItemLink
	var createdAt string

	var sourcePrefix, targetPrefix string
	var sourceItemNumber, targetItemNumber sql.NullInt64
	var sourceStatus, targetStatus sql.NullString

	srcStatus := s.dialect.JSONFieldText("s.fields", "status")
	tgtStatus := s.dialect.JSONFieldText("t.fields", "status")
	err := q.QueryRow(s.q(fmt.Sprintf(`
		SELECT l.id, l.workspace_id, l.source_id, l.target_id, l.link_type, l.created_by, l.created_at,
		       s.title, t.title, s.slug, t.slug, sc.slug, tc.slug, sc.prefix, tc.prefix,
		       s.item_number, t.item_number,
		       %s, %s
		FROM item_links l
		JOIN items s ON s.id = l.source_id
		JOIN items t ON t.id = l.target_id
		JOIN collections sc ON sc.id = s.collection_id
		JOIN collections tc ON tc.id = t.collection_id
		WHERE l.id = ?
	`, srcStatus, tgtStatus)), id).Scan(
		&link.ID, &link.WorkspaceID, &link.SourceID, &link.TargetID,
		&link.LinkType, &link.CreatedBy, &createdAt,
		&link.SourceTitle, &link.TargetTitle,
		&link.SourceSlug, &link.TargetSlug,
		&link.SourceCollectionSlug, &link.TargetCollectionSlug,
		&sourcePrefix, &targetPrefix,
		&sourceItemNumber, &targetItemNumber,
		&sourceStatus, &targetStatus,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get item link: %w", err)
	}
	link.CreatedAt = parseTime(createdAt)
	if sourceItemNumber.Valid && sourcePrefix != "" {
		link.SourceRef = fmt.Sprintf("%s-%d", sourcePrefix, sourceItemNumber.Int64)
	}
	if targetItemNumber.Valid && targetPrefix != "" {
		link.TargetRef = fmt.Sprintf("%s-%d", targetPrefix, targetItemNumber.Int64)
	}
	if sourceStatus.Valid {
		link.SourceStatus = sourceStatus.String
	}
	if targetStatus.Valid {
		link.TargetStatus = targetStatus.String
	}
	return &link, nil
}

// GetItemLinks returns links where the given item is either source or target.
// Links pointing to or from soft-deleted items, or items in a soft-deleted
// collection (BUG-3434), are filtered out so callers (e.g.
// `pad item related`, the lineage panel, the dashboard enrichment pass) don't
// surface dangling endpoints. The link rows themselves are preserved on disk —
// restoring a soft-deleted item resurrects its relationships automatically. See
// BUG-734.
func (s *Store) GetItemLinks(itemID string) ([]models.ItemLink, error) {
	srcStatusExpr := s.dialect.JSONFieldText("s.fields", "status")
	tgtStatusExpr := s.dialect.JSONFieldText("t.fields", "status")
	rows, err := s.db.Query(s.q(fmt.Sprintf(`
		SELECT l.id, l.workspace_id, l.source_id, l.target_id, l.link_type, l.created_by, l.created_at,
		       s.title, t.title, s.slug, t.slug, sc.slug, tc.slug, sc.prefix, tc.prefix,
		       s.item_number, t.item_number,
		       %s, %s
		FROM item_links l
		JOIN items s ON s.id = l.source_id AND s.deleted_at IS NULL AND s.workspace_id = l.workspace_id
		JOIN items t ON t.id = l.target_id AND t.deleted_at IS NULL AND t.workspace_id = l.workspace_id
		JOIN collections sc ON sc.id = s.collection_id AND sc.deleted_at IS NULL
		JOIN collections tc ON tc.id = t.collection_id AND tc.deleted_at IS NULL
		WHERE l.source_id = ? OR l.target_id = ?
		ORDER BY l.created_at DESC
	`, srcStatusExpr, tgtStatusExpr)), itemID, itemID)
	if err != nil {
		return nil, fmt.Errorf("get item links: %w", err)
	}
	defer rows.Close()

	var links []models.ItemLink
	for rows.Next() {
		var link models.ItemLink
		var createdAt string
		var sourcePrefix, targetPrefix string
		var sourceItemNumber, targetItemNumber sql.NullInt64
		var sourceStatus, targetStatus sql.NullString
		if err := rows.Scan(
			&link.ID, &link.WorkspaceID, &link.SourceID, &link.TargetID,
			&link.LinkType, &link.CreatedBy, &createdAt,
			&link.SourceTitle, &link.TargetTitle,
			&link.SourceSlug, &link.TargetSlug,
			&link.SourceCollectionSlug, &link.TargetCollectionSlug,
			&sourcePrefix, &targetPrefix,
			&sourceItemNumber, &targetItemNumber,
			&sourceStatus, &targetStatus,
		); err != nil {
			return nil, err
		}
		link.CreatedAt = parseTime(createdAt)
		if sourceItemNumber.Valid && sourcePrefix != "" {
			link.SourceRef = fmt.Sprintf("%s-%d", sourcePrefix, sourceItemNumber.Int64)
		}
		if targetItemNumber.Valid && targetPrefix != "" {
			link.TargetRef = fmt.Sprintf("%s-%d", targetPrefix, targetItemNumber.Int64)
		}
		if sourceStatus.Valid {
			link.SourceStatus = sourceStatus.String
		}
		if targetStatus.Valid {
			link.TargetStatus = targetStatus.String
		}
		links = append(links, link)
	}
	return links, rows.Err()
}

// GetItemLinkByID returns a single item link by its ID, or nil if not found.
func (s *Store) GetItemLinkByID(id string) (*models.ItemLink, error) {
	var link models.ItemLink
	var createdAt string
	err := s.db.QueryRow(s.q(`
		SELECT id, workspace_id, source_id, target_id, link_type, created_by, created_at
		FROM item_links WHERE id = ?
	`), id).Scan(&link.ID, &link.WorkspaceID, &link.SourceID, &link.TargetID,
		&link.LinkType, &link.CreatedBy, &createdAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get item link by id: %w", err)
	}
	link.CreatedAt = parseTime(createdAt)
	return &link, nil
}

func (s *Store) DeleteItemLink(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	// Peek the link's type + target before deleting
	// so we can lock the target's parent-children key when this link
	// participates in the children-set. Without this, a concurrent
	// UpdateItemWithPreCheck on the target could read the child as
	// still attached, decide the parent has no open children, and
	// commit a terminal status while we orphan a non-terminal child.
	//
	// We DON'T lock for non-child link types (blocks, supersedes, …)
	// — they don't affect the children-set, so contention there is
	// unnecessary.
	//
	// BUG-2073: lock the SOURCE key too (not just the target) for child link
	// types — detaching sourceID from target removes a parent from sourceID,
	// so sourceID's own lock must be held for the "child lock freezes the
	// parent set" invariant the update paths rely on. Both keys go through the
	// sorted helper, so the grab stays deadlock-free.
	var linkType, sourceID, targetID, workspaceID string
	err = tx.QueryRow(s.q("SELECT link_type, source_id, target_id, workspace_id FROM item_links WHERE id = ?"), id).Scan(&linkType, &sourceID, &targetID, &workspaceID)
	if err == sql.ErrNoRows {
		return sql.ErrNoRows
	}
	if err != nil {
		return fmt.Errorf("peek item link for delete: %w", err)
	}
	if linkType == models.ItemLinkTypeParent || linkType == models.ItemLinkTypeImplements {
		if err := s.acquireWorkspaceSeqLock(tx, workspaceID); err != nil {
			return err
		}
	}
	if isChildLinkType(linkType) {
		if err := s.AcquireParentChildrenLocks(tx, sourceID, targetID); err != nil {
			return err
		}
	}

	result, err := tx.Exec(s.q("DELETE FROM item_links WHERE id = ?"), id)
	if err != nil {
		return fmt.Errorf("delete item link: %w", err)
	}
	rows, _ := result.RowsAffected()
	if rows == 0 {
		return sql.ErrNoRows
	}
	if linkType == models.ItemLinkTypeParent || linkType == models.ItemLinkTypeImplements {
		if err := s.bumpStructuralLinkSourceTx(tx, workspaceID, sourceID); err != nil {
			return err
		}
	}

	// item.updated for a PARENT detach, on this transaction.
	//
	// Same criterion as SetParentLink and the update path (SPEC-3 v1.6): the
	// parent edge writes the source item's own row. Without this, DELETE
	// /links/{id} on a parent link was the one detach route that stayed
	// silent, so a consumer's model kept a parent the user had removed while
	// every attach route was observable.
	//
	// IMPLEMENTS IS DELIBERATELY NOT INCLUDED HERE, and the asymmetry is
	// flagged rather than resolved: it bumps the same row two lines above (so
	// the mechanical criterion would include it) but it is a
	// relationship-graph link (so v1.5's silence would exclude it). The
	// contract does not currently decide that case, and inventing an answer
	// inside a delivery refactor is how a public wire acquires an event nobody
	// decided on. Tracked separately. The same note is on
	// handlers_item_links.go, which is where a reader is likely to hit it
	// first.
	if linkType == models.ItemLinkTypeParent {
		child, err := s.getItemTx(tx, sourceID)
		if err != nil {
			return err
		}
		if child != nil {
			if err := s.emitItemEventTx(tx, kernelevents.ItemUpdated, child, nil, ""); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// --- Phase Links ---

// SetParentLink sets the parent for an item. Since an item can belong to at most
// one parent, this deletes any existing parent link for the item first.
// Includes cycle detection to prevent A→B→A or deeper ancestor loops.
//
// Acquires `pad:parent-children:<id>` for BOTH the
// old parent (if any) AND the new parent in sorted order. That makes
// a concurrent UpdateItemWithPreCheck on either parent block on the
// same key, closing the link-mutation TOCTOU gap — without this, the
// guard could read 0 open children while this method was about to
// attach a non-terminal child.
func (s *Store) SetParentLink(workspaceID, itemID, parentID, createdBy string) (*models.ItemLink, error) {
	return s.SetParentLinkAs(workspaceID, itemID, parentID, createdBy, "")
}

// SetParentLinkAs is SetParentLink recording the account that wrote the link
// in item_links.user_id (BUG-3372). Request paths use it; "" names no
// account, which is what SetParentLink passes.
func (s *Store) SetParentLinkAs(workspaceID, itemID, parentID, createdBy, userID string) (*models.ItemLink, error) {
	// BUG-2073: retry if the item's parent moved during lock acquisition
	// (setParentLinkTx re-reads under the child lock and signals a rollback).
	return retryOnParentSetChanged(func() (*models.ItemLink, error) {
		return s.setParentLinkOnce(workspaceID, itemID, parentID, createdBy, userID)
	})
}

func (s *Store) setParentLinkOnce(workspaceID, itemID, parentID, createdBy, userID string) (*models.ItemLink, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	// BUG-2074: serialize all parent-edge additions in this workspace so the
	// cycle walk below runs against a consistent snapshot and can't miss an
	// N-hop cycle closed by a concurrent add on items neither endpoint locks.
	// Acquired OUTERMOST (before setParentLinkTx's parent-children batch) to
	// keep the global lock order cycle -> seq -> parent-children.
	if err := s.acquireWorkspaceParentLinkLock(tx, workspaceID); err != nil {
		return nil, err
	}
	if err := s.acquireWorkspaceSeqLock(tx, workspaceID); err != nil {
		return nil, err
	}

	id, err := s.setParentLinkTx(tx, workspaceID, itemID, parentID, createdBy, userID)
	if err != nil {
		return nil, err
	}

	// item.updated for the CHILD, on this transaction (TASK-2714;
	// SPEC-3 v1.6 clarification).
	//
	// A parent link writes the item's OWN row — it advances seq — and that is
	// the criterion the contract uses to divide two decisions that look
	// adjacent: a mutation touching the item's row emits item.updated, while a
	// relationship-graph link (blocks / blocked-by), which writes only the
	// links table, stays silent under v1.5.
	//
	// WHAT THE PAYLOAD DOES AND DOES NOT CARRY, stated because an earlier
	// version of this comment claimed more than the code delivers:
	// the snapshot is the ITEM ROW, and the parent EDGE is not on
	// it. items.parent_id is legacy and untouched here, and IsUnparented is
	// populated only by the local-first index queries. So this event reports
	// that the row changed — a fresh seq and updated_at — not the linkage
	// itself. That is not a shortfall against the behaviour it restores: the
	// hand-called webhook this replaced dispatched the handler's post-link
	// re-read, which is the SAME scan and carried the same fields. A consumer
	// wanting the edge reads the item, exactly as before.
	//
	// The item was committed before this link, so without an event here the
	// last thing on the wire would be a row with a stale seq, and nothing would
	// correct it. An item created WITH a parent does not come through here: its
	// link is written in the create's transaction (createItemTxWithID).
	//
	// The snapshot MUST come from getItemTx: a pool read takes a different
	// connection, cannot see this uncommitted write, and would emit the
	// pre-link seq under a post-link event.
	//
	// EMITTED HERE RATHER THAN IN setParentLinkTx, which is the shared core.
	// UpdateItemWithParentLink reuses that core inside the item-update
	// transaction and already emits its own item events from the field diff,
	// and createItemTxWithID emits item.created after linking; putting the emit
	// in the shared function would double-emit on those paths.
	child, err := s.getItemTx(tx, itemID)
	if err != nil {
		return nil, err
	}
	if child != nil {
		if err := s.emitItemEventTx(tx, kernelevents.ItemUpdated, child, nil, ""); err != nil {
			return nil, err
		}
	}

	// Read back INSIDE the transaction, before the commit (TASK-3406, the
	// BUG-3405 shape): a deletion landing after the commit (an account
	// deletion, a revoke, a cascade) cannot turn a successful write into
	// a nil result.
	// Return the full link with enriched fields. Use the unfiltered readback
	// helper so that a delete race against either endpoint between commit and
	// readback doesn't cause the successful insert to surface as nil.
	out, err := s.getItemLinkQ(tx, id)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit parent link: %w", err)
	}
	afterCommitReadback("item_link", id)
	return out, nil
}

// setParentLinkTx performs the lock acquisition, cycle check, and the
// DELETE-then-INSERT of the parent link entirely within the caller's
// transaction, returning the new link's id. It is the shared core of the
// public SetParentLink (which opens its own tx), UpdateItemWithParentLink
// (which reuses the item-update tx so the field write and the link write
// commit or roll back together — closing the partial-commit window from
// BUG-2013) AND createItemTxWithID (which reuses the create's tx for the same
// reason, BUG-5588).
//
// Lock acquisition routes through AcquireParentChildrenLocks, so re-acquiring
// keys the enclosing tx already holds (as UpdateItemWithParentLink does after
// pre-locking the new parent) is an idempotent no-op rather than a deadlock.
func (s *Store) setParentLinkTx(tx *sql.Tx, workspaceID, itemID, parentID, createdBy, userID string) (string, error) {
	// Find the existing parent (if any) so we can fold it into the initial
	// lock batch. The DELETE below targets link_type='parent' specifically,
	// which matches what the guard's children query treats as the parent
	// edge (childLinkTypes includes 'parent'); other child-link types
	// like 'implements' aren't displaced by this method so we don't
	// need their old parent here. This read is best-effort (pre-lock); it is
	// re-verified under the child lock below.
	oldParentID, err := s.readParentLinkTarget(tx, itemID)
	if err != nil {
		return "", err
	}

	// BUG-2073 race 1 (cycle): acquire the CHILD's own (itemID) lock in
	// addition to the old + new parent keys, all in ONE sorted batch. Before
	// this fix SetParentLink locked only the old+new parents, so concurrent
	// SetParentLink(A,B) and SetParentLink(B,A) locked disjoint keys ({B} vs
	// {A}), both cycle walks passed on stale snapshots, and both inserts
	// committed — forming an A↔B cycle. With itemID folded in, the two calls
	// both contend on {A,B}, serialize, and the loser's cycle walk (run under
	// the lock, below) observes the committed edge and rejects. Sorted
	// acquisition keeps the multi-key grab deadlock-free.
	if err := s.AcquireParentChildrenLocks(tx, itemID, oldParentID, parentID); err != nil {
		return "", err
	}

	// BUG-2073 race 2 (stale old parent): oldParentID was read BEFORE the
	// locks were held. A concurrent reparent of THIS child can commit in the
	// window before we acquired the child's lock, moving the real old parent.
	// Now that we hold the child (itemID) lock the parent edge is frozen, so
	// re-read it and verify. If it moved to a parent we did NOT lock, we can't
	// safely acquire that key now: it may sort before a key we already hold,
	// which would violate AcquireParentChildrenLocks' canonical sorted order
	// and could deadlock. Instead we signal errParentSetChanged so the
	// tx-owning caller rolls back (releasing every lock) and retries from a
	// fresh read — on the retry the moved parent is folded into the INITIAL
	// sorted batch, keeping acquisition deadlock-free. This mismatch can only
	// happen on the public SetParentLink path; UpdateItemWithParentLink holds
	// the child lock from its own acquisition, so its re-read always matches.
	reOldParentID, err := s.readParentLinkTarget(tx, itemID)
	if err != nil {
		return "", err
	}
	if reOldParentID != oldParentID {
		return "", errParentSetChanged
	}

	// Cycle detection: walk the ancestor chain from parentID to ensure itemID
	// is not an ancestor. Run this AFTER the parent-children locks are held
	// (PR #868): checking before the lock lets two concurrent reparents
	// each pass on a stale ancestry snapshot, block on the lock, then both insert
	// — closing the loop (A→B→C→A). Under the lock the walk reads via the tx, so
	// it sees the edge the just-unblocked peer committed and catches the cycle.
	// BUG-2074: cycles closed via an edge on an item NEITHER endpoint locks
	// (e.g. concurrent SetParentLink(B,C) + SetParentLink(D,A) completing
	// A→B→C→D→A, whose per-endpoint lock sets {B,C} and {D,A} are disjoint)
	// used to slip past this per-endpoint walk. The tx-owning callers now hold
	// the workspace-scoped parent-link cycle lock (acquireWorkspaceParentLinkLock,
	// taken outermost in setParentLinkOnce / updateItemWithParentLinkOnce /
	// createItemTxWithID), which
	// serializes ALL parent-edge additions in the workspace — so this walk runs
	// against a snapshot no concurrent add can mutate, catching arbitrary N-hop
	// cycles.
	if err := s.checkParentCycleQ(tx, itemID, parentID); err != nil {
		return "", err
	}

	// Delete existing parent link for this item (if any). Targeting by
	// source_id detaches the child from whatever parent it ACTUALLY has —
	// whose lock we now hold via the re-read above.
	if _, err := tx.Exec(s.q(`DELETE FROM item_links WHERE source_id = ? AND link_type = 'parent'`), itemID); err != nil {
		return "", fmt.Errorf("delete existing parent link: %w", err)
	}

	// Insert new parent link
	id := newID()
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := tx.Exec(s.q(`
		INSERT INTO item_links (id, workspace_id, source_id, target_id, link_type, created_by, created_at, user_id)
		VALUES (?, ?, ?, ?, 'parent', ?, ?, ?)
	`), id, workspaceID, itemID, parentID, createdBy, now, versionUserID(userID)); err != nil {
		return "", fmt.Errorf("insert parent link: %w", err)
	}
	if err := s.bumpStructuralLinkSourceTx(tx, workspaceID, itemID); err != nil {
		return "", err
	}

	return id, nil
}

// rowQueryer is the minimal surface checkParentCycleQ needs from either
// *sql.DB or *sql.Tx, so the cycle walk can run either unlocked (public
// SetParentLink) or inside an in-flight transaction (UpdateItem's atomic
// parent-link path, which must read item_links under the same tx/locks
// it writes with).
type rowQueryer interface {
	QueryRow(query string, args ...any) *sql.Row
}

// readParentLinkTarget returns the target_id of an item's `parent` link, or
// "" when it has none. Parameterized over rowQueryer so it can read either
// unlocked or inside an in-flight transaction — the parent-link paths call it
// twice (once best-effort before locking, once under the child lock to catch a
// reparent that landed during the lock-acquisition window; BUG-2073).
func (s *Store) readParentLinkTarget(q rowQueryer, itemID string) (string, error) {
	var target sql.NullString
	if err := q.QueryRow(s.q(`
		SELECT target_id FROM item_links
		WHERE source_id = ? AND link_type = 'parent'
		LIMIT 1
	`), itemID).Scan(&target); err != nil && err != sql.ErrNoRows {
		return "", fmt.Errorf("lookup existing parent: %w", err)
	}
	return target.String, nil
}

// checkParentCycleQ walks the ancestor chain from parentID and returns an
// error if itemID is found (which would create a cycle). Parameterized over
// the queryer so the walk can execute inside a transaction: reading via the
// same tx that holds the parent-children locks keeps the cycle decision
// consistent with the DELETE/INSERT that follows it.
func (s *Store) checkParentCycleQ(q rowQueryer, itemID, parentID string) error {
	visited := map[string]bool{itemID: true}
	current := parentID
	for {
		if visited[current] {
			return fmt.Errorf("cannot set parent: would create a cycle")
		}
		visited[current] = true

		// Look up the parent of current
		var targetID sql.NullString
		err := q.QueryRow(s.q(`
			SELECT target_id FROM item_links
			WHERE source_id = ? AND link_type = 'parent'
		`), current).Scan(&targetID)
		if err != nil || !targetID.Valid {
			break // no parent — no cycle
		}
		current = targetID.String
	}
	return nil
}

// ClearParentLink removes the parent link for an item.
//
// Runs in a tx and acquires `pad:parent-children:<old>`
// before the DELETE so a concurrent UpdateItemWithPreCheck on the old
// parent blocks until this commit. Detaching a child is materially
// similar to attaching one — the parent's children-set changes either
// way and the guard must see a consistent view.
func (s *Store) ClearParentLink(itemID string) error {
	// BUG-2073: retry if the item's parent moved during lock acquisition.
	_, err := retryOnParentSetChanged(func() (struct{}, error) {
		return struct{}{}, s.clearParentLinkOnce(itemID)
	})
	return err
}

func (s *Store) clearParentLinkOnce(itemID string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()
	workspaceID, err := s.itemWorkspaceIDTx(tx, itemID)
	if err != nil {
		return err
	}
	if err := s.acquireWorkspaceSeqLock(tx, workspaceID); err != nil {
		return err
	}

	removed, err := s.clearParentLinkTx(tx, itemID, workspaceID)
	if err != nil {
		return err
	}
	// Same criterion as SetParentLink (SPEC-3 v1.6): a parent DETACH writes
	// the item's own row, so it emits. Removing this half would leave the
	// attach observable and the detach silent — a consumer's model would keep
	// a parent the user removed.
	if removed {
		child, err := s.getItemTx(tx, itemID)
		if err != nil {
			return err
		}
		if child != nil {
			if err := s.emitItemEventTx(tx, kernelevents.ItemUpdated, child, nil, ""); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// clearParentLinkTx removes the item's parent link within the caller's
// transaction. Shared by the public ClearParentLink (own tx) and
// UpdateItemWithParentLink (item-update tx), so a cleared parent commits
// atomically with the field write it accompanied (BUG-2013).
// Returns whether a link was actually REMOVED. Callers need the distinction:
// clearing an already-unparented item deletes zero rows and changes nothing, so
// forcing an item.updated for it would put an event on the wire describing a
// mutation that did not happen.
func (s *Store) clearParentLinkTx(tx *sql.Tx, itemID, workspaceID string) (bool, error) {
	// Best-effort pre-lock read of the current parent, re-verified under lock.
	oldParentID, err := s.readParentLinkTarget(tx, itemID)
	if err != nil {
		return false, fmt.Errorf("lookup parent for clear: %w", err)
	}

	// BUG-2073: fold the CHILD's own (itemID) lock into the batch alongside
	// the old parent, in ONE sorted acquisition. The child lock serializes
	// concurrent parent mutations of this item (SetParentLink/ClearParentLink/
	// UpdateItemWithParentLink all take it), so a detach can't race a reparent.
	if err := s.AcquireParentChildrenLocks(tx, itemID, oldParentID); err != nil {
		return false, err
	}

	// Re-read the parent under the child lock (BUG-2073 race 2): a concurrent
	// reparent may have committed in the window before we held itemID's lock.
	// Now the parent edge is frozen; if it moved to a parent we did NOT lock,
	// signal errParentSetChanged so the tx-owning caller rolls back and retries
	// from a fresh read (see setParentLinkTx for the rationale — acquiring the
	// moved key here would risk an out-of-order grab).
	reOldParentID, err := s.readParentLinkTarget(tx, itemID)
	if err != nil {
		return false, fmt.Errorf("lookup parent for clear: %w", err)
	}
	if reOldParentID != oldParentID {
		return false, errParentSetChanged
	}

	result, err := tx.Exec(s.q(`DELETE FROM item_links WHERE source_id = ? AND link_type = 'parent'`), itemID)
	if err != nil {
		return false, fmt.Errorf("clear parent link: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("clear parent link rows affected: %w", err)
	}
	if rows > 0 {
		if err := s.bumpStructuralLinkSourceTx(tx, workspaceID, itemID); err != nil {
			return false, err
		}
	}
	return rows > 0, nil
}

// bumpStructuralLinkSourceTx advances the source row whenever a parent or
// implements edge changes. Callers must already hold the workspace seq lock
// on Postgres. Keeping the bump in the link transaction makes index/delta
// metadata and the committed relationship indivisible.
func (s *Store) bumpStructuralLinkSourceTx(tx *sql.Tx, workspaceID, sourceID string) error {
	result, err := tx.Exec(s.q(`
		UPDATE items
		SET updated_at = ?, seq = `+nextWorkspaceSeqSubquery+`
		WHERE id = ? AND workspace_id = ?
	`), now(), workspaceID, sourceID, workspaceID)
	if err != nil {
		return fmt.Errorf("bump structural link source seq: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("bump structural link source seq rows affected: %w", err)
	}
	if rows == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *Store) itemWorkspaceIDTx(tx *sql.Tx, itemID string) (string, error) {
	var workspaceID string
	if err := tx.QueryRow(s.q(`SELECT workspace_id FROM items WHERE id = ?`), itemID).Scan(&workspaceID); err != nil {
		return "", fmt.Errorf("lookup item workspace: %w", err)
	}
	return workspaceID, nil
}

// GetParentForItem returns the parent link for an item, or nil if it has no parent.
// A parent link pointing to a soft-deleted item, or to an item in a
// soft-deleted collection (BUG-3434), is treated as no parent — the
// breadcrumb / lineage UI shouldn't show a deleted ancestor. See BUG-734.
func (s *Store) GetParentForItem(itemID string) (*models.ItemLink, error) {
	sStatusExpr := s.dialect.JSONFieldText("s.fields", "status")
	tStatusExpr := s.dialect.JSONFieldText("t.fields", "status")
	rows, err := s.db.Query(s.q(fmt.Sprintf(`
		SELECT l.id, l.workspace_id, l.source_id, l.target_id, l.link_type, l.created_by, l.created_at,
		       s.title, t.title, s.slug, t.slug, sc.slug, tc.slug, sc.prefix, tc.prefix,
		       s.item_number, t.item_number,
		       %s, %s
		FROM item_links l
		JOIN items s ON s.id = l.source_id AND s.deleted_at IS NULL AND s.workspace_id = l.workspace_id
		JOIN items t ON t.id = l.target_id AND t.deleted_at IS NULL AND t.workspace_id = l.workspace_id
		JOIN collections sc ON sc.id = s.collection_id AND sc.deleted_at IS NULL
		JOIN collections tc ON tc.id = t.collection_id AND tc.deleted_at IS NULL
		WHERE l.source_id = ? AND l.link_type IN (%s)
	`, sStatusExpr, tStatusExpr, childLinkTypeSQL())), itemID)
	if err != nil {
		return nil, fmt.Errorf("get parent for item: %w", err)
	}
	defer rows.Close()

	if !rows.Next() {
		return nil, nil
	}

	var link models.ItemLink
	var createdAt string
	var sourcePrefix, targetPrefix string
	var sourceItemNumber, targetItemNumber sql.NullInt64
	var sourceStatus, targetStatus sql.NullString
	if err := rows.Scan(
		&link.ID, &link.WorkspaceID, &link.SourceID, &link.TargetID,
		&link.LinkType, &link.CreatedBy, &createdAt,
		&link.SourceTitle, &link.TargetTitle,
		&link.SourceSlug, &link.TargetSlug,
		&link.SourceCollectionSlug, &link.TargetCollectionSlug,
		&sourcePrefix, &targetPrefix,
		&sourceItemNumber, &targetItemNumber,
		&sourceStatus, &targetStatus,
	); err != nil {
		return nil, fmt.Errorf("scan parent link: %w", err)
	}
	link.CreatedAt = parseTime(createdAt)
	if sourceItemNumber.Valid && sourcePrefix != "" {
		link.SourceRef = fmt.Sprintf("%s-%d", sourcePrefix, sourceItemNumber.Int64)
	}
	if targetItemNumber.Valid && targetPrefix != "" {
		link.TargetRef = fmt.Sprintf("%s-%d", targetPrefix, targetItemNumber.Int64)
	}
	if sourceStatus.Valid {
		link.SourceStatus = sourceStatus.String
	}
	if targetStatus.Valid {
		link.TargetStatus = targetStatus.String
	}
	return &link, nil
}

// GetParentMap returns a map of item ID -> parent item ID for all parent links
// in a workspace. Used where the whole workspace is needed (the dashboard);
// callers with a known set of items use GetParentMapForItems.
//
// Links whose source or target item is soft-deleted are excluded so that
// dashboard orphan-detection (handlers_dashboard.go) and similar enrichment
// passes don't treat a task whose parent has been archived as still parented.
// See BUG-734.
func (s *Store) GetParentMap(workspaceID string) (map[string]string, error) {
	m := make(map[string]string)
	if err := s.addParentLinks(m, workspaceID, ""); err != nil {
		return nil, err
	}
	return m, nil
}

// GetParentMapForItems is GetParentMap limited to the given child items, so
// enriching a page does not read every parent link in the workspace. Items
// with no live parent are absent from the map.
func (s *Store) GetParentMapForItems(workspaceID string, itemIDs []string) (map[string]string, error) {
	m := make(map[string]string, len(itemIDs))
	// Chunked to stay under the bind-parameter limit on an unpaginated list.
	const chunk = 400
	for start := 0; start < len(itemIDs); start += chunk {
		part := itemIDs[start:min(start+chunk, len(itemIDs))]
		placeholders := make([]string, len(part))
		args := make([]any, len(part))
		for i, id := range part {
			placeholders[i] = "?"
			args[i] = id
		}
		cond := " AND il.source_id IN (" + strings.Join(placeholders, ",") + ")"
		if err := s.addParentLinks(m, workspaceID, cond, args...); err != nil {
			return nil, err
		}
	}
	return m, nil
}

// addParentLinks adds the workspace's live child -> parent links to m. It is
// the one copy of the query behind GetParentMap and GetParentMapForItems;
// extraCond, with its args, is appended to the WHERE clause.
//
// CROSS JOIN is an ordinary inner join that SQLite never reorders. Without it,
// and without table statistics, a list of source IDs makes SQLite walk every
// item in the workspace and probe each one against the whole list.
func (s *Store) addParentLinks(m map[string]string, workspaceID, extraCond string, extraArgs ...any) error {
	args := append([]any{workspaceID}, extraArgs...)
	rows, err := s.db.Query(s.q(fmt.Sprintf(`
		SELECT il.source_id, il.target_id FROM item_links il
		CROSS JOIN items s
		CROSS JOIN items t
		CROSS JOIN collections sc
		CROSS JOIN collections tc
		WHERE il.workspace_id = ? AND il.link_type IN (%s)
		  AND s.id = il.source_id AND s.deleted_at IS NULL AND s.workspace_id = il.workspace_id
		  AND t.id = il.target_id AND t.deleted_at IS NULL AND t.workspace_id = il.workspace_id
		  AND sc.id = s.collection_id AND sc.deleted_at IS NULL
		  AND tc.id = t.collection_id AND tc.deleted_at IS NULL%s
	`, childLinkTypeSQL(), extraCond)), args...)
	if err != nil {
		return fmt.Errorf("get parent map: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var sourceID, targetID string
		if err := rows.Scan(&sourceID, &targetID); err != nil {
			return err
		}
		m[sourceID] = targetID
	}
	return rows.Err()
}

// LineageRef is a skinny projection of a parent item — only the fields
// parent-link enrichment decorates onto children (title, ref, slug, and the
// collection info needed for the visibility filter). Fetched in one batch
// query instead of a full-row GetItem per parent. See BUG-2003.
type LineageRef struct {
	ID             string
	Title          string
	Ref            string
	Slug           string
	CollectionID   string
	CollectionSlug string
}

// GetItemLineageByIDs fetches skinny parent-lineage projections for the given
// item IDs in a single `WHERE id IN (...)` query. Soft-deleted items are
// excluded. IDs with no matching (or soft-deleted) row are simply absent from
// the returned map — parent enrichment is best-effort decoration, so a missing
// parent must not fail the caller.
//
// This replaces the per-parent GetItem N+1 in enrichItemsWithParent (BUG-2003):
// callers scope the ID slice to only the parents of the returned items, then
// hydrate all of them in one round-trip.
func (s *Store) GetItemLineageByIDs(ids []string) (map[string]LineageRef, error) {
	result := make(map[string]LineageRef, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	rows, err := s.db.Query(s.q(fmt.Sprintf(`
		SELECT i.id, i.title, i.slug, i.item_number, i.collection_id, c.slug, c.prefix
		FROM items i
		JOIN collections c ON c.id = i.collection_id AND c.deleted_at IS NULL
		WHERE i.id IN (%s) AND i.deleted_at IS NULL
	`, strings.Join(placeholders, ","))), args...)
	if err != nil {
		return nil, fmt.Errorf("get item lineage by ids: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var ref LineageRef
		var itemNumber *int
		var prefix string
		if err := rows.Scan(&ref.ID, &ref.Title, &ref.Slug, &itemNumber, &ref.CollectionID, &ref.CollectionSlug, &prefix); err != nil {
			return nil, err
		}
		if prefix != "" && itemNumber != nil {
			ref.Ref = fmt.Sprintf("%s-%d", prefix, *itemNumber)
		}
		result[ref.ID] = ref
	}
	return result, rows.Err()
}

// --- Child Item Progress ---

// GetItemProgress counts total and done child items linked to a parent via item_links.
// "Done" means the child item's done field (resolved from its collection's
// board_group_by, defaulting to status) matches one of that field's terminal
// options. Children from any collection count toward progress, and each
// child is evaluated against its own collection's done rules.
//
// An ABANDONED child (a terminal value that closes without delivering, e.g.
// cancelled) is left out of BOTH counts (BUG-3195): it is not
// part of the work any more. Counting it as done read 100% with nothing
// delivered. So total can be 0 while children exist, and callers render 0/0
// as no progress. A child in a REFERENCE collection (PLAN-3535) is left out
// the same way: a doc under a plan is not part of its work.
func (s *Store) GetItemProgress(parentItemID string) (total int, done int, err error) {
	filters := s.childrenDoneFiltersForParent(parentItemID)
	doneExpr, doneArgs := s.buildChildrenDoneExpr(filters, "i")
	abandonedExpr, abandonedArgs := s.buildChildrenUncountedExpr(filters, "i")
	args := append(append(append(append([]any{}, abandonedArgs...), doneArgs...), abandonedArgs...), parentItemID)
	err = s.db.QueryRow(s.q(fmt.Sprintf(`
		SELECT COUNT(CASE WHEN NOT %s THEN 1 END),
		       COUNT(CASE WHEN %s AND NOT %s THEN 1 END)
		FROM items i
		JOIN collections c ON c.id = i.collection_id AND c.deleted_at IS NULL
		JOIN item_links il ON il.source_id = i.id AND il.link_type IN (%s) AND il.target_id = ? AND il.workspace_id = i.workspace_id
		JOIN items par ON par.id = il.target_id AND par.workspace_id = il.workspace_id
		WHERE i.deleted_at IS NULL
	`, abandonedExpr, doneExpr, abandonedExpr, childLinkTypeSQL())), args...).Scan(&total, &done)
	if err != nil {
		return 0, 0, fmt.Errorf("get item progress: %w", err)
	}
	return total, done, nil
}

// collectionDoneFilter describes how to evaluate "done" for a single child
// collection: which JSON key to read, and which values count as terminal.
type collectionDoneFilter struct {
	collectionID string
	doneKey      string
	values       []string
	// writableTerminals are terminal values the resolved field can hold.
	writableTerminals []string
	// abandoned is the subset of values that closes without delivering
	// (models.AbandonedValuesForDoneField). Progress and close options use it.
	abandoned []string
	// reference is true when the collection holds reference material, not
	// work (PLAN-3535, models.CollectionTracksWorkJSON). Only progress reads
	// it: its items leave both counts, as an abandoned item does.
	reference bool
}

// childrenDoneFiltersForParent returns a filter per distinct child-item
// collection under the given parent. Each filter carries the child
// collection's resolved done field (honoring board_group_by) and terminal
// values so the caller can build a per-collection OR clause that evaluates
// each child against its own done rules.
//
// Soft-deleted collections are intentionally INCLUDED: progress-counting
// callers count items regardless of their collection's deleted_at, so
// excluding the collection here would leave those items without a
// matching per-collection clause and cause them to always evaluate as
// non-terminal. The collection row still carries valid schema + settings
// until a hard delete cascades, so the done rules remain applicable.
func (s *Store) childrenDoneFiltersForParent(parentItemID string) []collectionDoneFilter {
	rows, err := s.db.Query(s.q(fmt.Sprintf(`
		SELECT DISTINCT c.id, c.schema, c.settings
		FROM items i
		JOIN collections c ON c.id = i.collection_id
		JOIN item_links il ON il.source_id = i.id AND il.link_type IN (%s) AND il.target_id = ? AND il.workspace_id = i.workspace_id
		JOIN items par ON par.id = il.target_id AND par.workspace_id = il.workspace_id
		WHERE i.deleted_at IS NULL
	`, childLinkTypeSQL())), parentItemID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	return scanCollectionDoneFilters(rows)
}

// doneFiltersForWorkspace returns a done-filter per collection in the
// workspace. Used by cross-collection queries (e.g. agent-role
// breakdowns) that need to evaluate "is done?" for every item regardless
// of which collection it belongs to.
//
// Includes soft-deleted collections, so that a caller counting items
// without a collection deleted_at filter still finds a per-collection
// clause for every item (an item with none would always register as
// non-terminal). GetRoleBreakdown now excludes those items itself
// (BUG-3425); keeping them here is harmless for it.
func (s *Store) doneFiltersForWorkspace(workspaceID string) []collectionDoneFilter {
	rows, err := s.db.Query(
		s.q(`SELECT id, schema, settings FROM collections WHERE workspace_id = ?`),
		workspaceID,
	)
	if err != nil {
		return nil
	}
	defer rows.Close()
	return scanCollectionDoneFilters(rows)
}

// childrenDoneFiltersForCollection is the batch version: it gathers one
// filter per distinct child-item collection across all parent→child links
// for parents in a given (workspace, collectionSlug).
//
// Includes soft-deleted child collections for the same reason as
// childrenDoneFiltersForParent — callers count items regardless of their
// collection's deleted_at, and we want items from soft-deleted
// collections to still be evaluated against their own done rules.
//
// includeArchived mirrors the same flag in GetAllItemProgress: when true,
// the parent-row join does NOT filter out archived parents. This matters
// because if a child collection's only parent links point to archived
// parents, the collection would be absent from the filter map under the
// live-only predicate — causing those children to fall back to default
// done semantics and producing wrong done counts in the main query.
func (s *Store) childrenDoneFiltersForCollection(workspaceID, collectionSlug string, includeArchived bool) []collectionDoneFilter {
	parentDeletedFilter := "AND p.deleted_at IS NULL"
	if includeArchived {
		parentDeletedFilter = ""
	}
	rows, err := s.db.Query(s.q(fmt.Sprintf(`
		SELECT DISTINCT c.id, c.schema, c.settings
		FROM items t
		JOIN collections c ON c.id = t.collection_id
		JOIN item_links il ON il.source_id = t.id AND il.link_type IN (%s)
		JOIN items p ON p.id = il.target_id AND p.workspace_id = il.workspace_id AND t.workspace_id = il.workspace_id %s
		JOIN collections pc ON pc.id = p.collection_id AND pc.slug = ?
		WHERE p.workspace_id = ?
		  AND t.deleted_at IS NULL
	`, childLinkTypeSQL(), parentDeletedFilter)), collectionSlug, workspaceID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	return scanCollectionDoneFilters(rows)
}

// scanCollectionDoneFilters consumes rows yielding (id, schema, settings)
// and resolves each into a collectionDoneFilter.
//
// When a collection's schema fails to parse we still emit a filter — one
// that falls back to the `status` field and the global default terminal
// list. Silently skipping the collection would leave its items without a
// matching per-collection clause in buildChildrenDoneExpr, so they'd
// always register as non-terminal in progress / role / starred queries
// (a malformed schema on one collection would skew counts on every
// parent-progress computation).
func scanCollectionDoneFilters(rows *sql.Rows) []collectionDoneFilter {
	var filters []collectionDoneFilter
	for rows.Next() {
		var id, schemaJSON, settingsJSON string
		if err := rows.Scan(&id, &schemaJSON, &settingsJSON); err != nil {
			continue
		}
		filters = append(filters, resolveCollectionDoneFilter(id, schemaJSON, settingsJSON))
	}
	return filters
}

// resolveCollectionDoneFilter is shared by collection reads and transactional
// schedule resolution, including the fallback for undecodable collection JSON.
func resolveCollectionDoneFilter(id, schemaJSON, settingsJSON string) collectionDoneFilter {
	var schema models.CollectionSchema
	if err := models.UnmarshalItemFieldSchema([]byte(schemaJSON), &schema); err != nil {
		return collectionDoneFilter{
			collectionID: id, doneKey: "status", values: models.DefaultTerminalStatuses,
			writableTerminals: models.DefaultTerminalStatuses,
			abandoned:         models.DefaultAbandonedStatuses(),
			reference:         !models.CollectionTracksWorkJSON(settingsJSON),
		}
	}
	var settings models.CollectionSettings
	if settingsJSON != "" {
		_ = json.Unmarshal([]byte(settingsJSON), &settings)
	}
	key, values := models.TerminalValuesForDoneField(schema, settings)
	_, abandoned := models.AbandonedValuesForDoneField(schema, settings)
	filter := collectionDoneFilter{collectionID: id, doneKey: key, values: values, abandoned: abandoned, reference: !models.CollectionTracksWork(settings)}
	for _, field := range schema.Fields {
		if field.Key != key {
			continue
		}
		switch field.Type {
		case "text", "url":
			filter.writableTerminals = values
		case "select":
			if len(field.Options) == 0 {
				filter.writableTerminals = values
				break
			}
		options:
			for _, option := range field.Options {
				for _, seen := range filter.writableTerminals {
					if strings.EqualFold(option, seen) {
						continue options // a repeated option is offered once
					}
				}
				for _, value := range values {
					if strings.EqualFold(option, value) {
						filter.writableTerminals = append(filter.writableTerminals, option)
						break
					}
				}
			}
		default:
			// Other types cannot store a terminal string as compared by LOWER(fields.<key>).
		}
		break
	}
	return filter
}

// closeOptions preserves the field's option order and excludes abandoning closes.
func (f collectionDoneFilter) closeOptions() []string {
	options := []string{}
	for _, value := range f.writableTerminals {
		abandoned := false
		for _, negative := range f.abandoned {
			if strings.EqualFold(value, negative) {
				abandoned = true
				break
			}
		}
		if !abandoned {
			options = append(options, value)
		}
	}
	return options
}

// buildChildrenDoneExpr compiles a set of per-collection done filters into
// a single SQL boolean expression plus ordered args. `itemAlias` is the
// item-table alias in the outer query (e.g. "i" for GetItemProgress, "t"
// for GetAllItemProgress).
//
// Expression shape:
//
//	((<alias>.collection_id = ? AND <lower>(COALESCE(<field_A>, '')) IN (?,?)) OR
//	 (<alias>.collection_id = ? AND <lower>(COALESCE(<field_B>, '')) IN (?,?)))
//
// <lower> is Dialect.LowerText: LOWER on Postgres, the Unicode-folding
// pad_lower on SQLite, to match the Go-lowered option args.
//
// The `<field_X>` JSON extract uses scalar text extraction; this works
// because DoneFieldKey in the models package only resolves done fields to
// `select` typed columns (see that function's doc). multi_select-backed
// done fields would store their values as a JSON array and scalar IN
// matching would silently miss them — hence the upstream restriction.
//
// If no filters were constructed (no child collections discovered, or all
// of their schemas failed to parse), falls back to checking <alias>.status
// against the global default terminal list — mirroring the legacy behavior
// so dashboards for untyped collections keep working.
func (s *Store) buildChildrenDoneExpr(filters []collectionDoneFilter, itemAlias string) (string, []any) {
	if len(filters) == 0 {
		statusExpr := s.dialect.JSONFieldText(itemAlias+".fields", "status")
		placeholders, args := models.DefaultTerminalStatusPlaceholders()
		return fmt.Sprintf("%s IN (%s)", s.dialect.LowerText(fmt.Sprintf("COALESCE(%s, '')", statusExpr)), placeholders), args
	}
	clauses := make([]string, 0, len(filters))
	args := make([]any, 0, len(filters)*4)
	for _, f := range filters {
		fieldExpr := s.dialect.JSONFieldText(itemAlias+".fields", f.doneKey)
		placeholders := make([]string, len(f.values))
		args = append(args, f.collectionID)
		for i, v := range f.values {
			placeholders[i] = "?"
			args = append(args, strings.ToLower(v))
		}
		clauses = append(clauses, fmt.Sprintf(
			"(%s.collection_id = ? AND %s IN (%s))",
			itemAlias, s.dialect.LowerText(fmt.Sprintf("COALESCE(%s, '')", fieldExpr)), strings.Join(placeholders, ","),
		))
	}
	return "(" + strings.Join(clauses, " OR ") + ")", args
}

// buildSearchStatusExprs compiles per-collection done filters into separate
// abandoned and terminal SQL boolean expressions plus ordered args for search
// ranking. An empty clause set yields "1=0".
func (s *Store) buildSearchStatusExprs(filters []collectionDoneFilter, alias string) (abandoned string, abandonedArgs []interface{}, terminal string, terminalArgs []interface{}) {
	var abandonedClauses []string
	var terminalClauses []string
	for _, f := range filters {
		fieldExpr := s.dialect.JSONFieldText(alias+".fields", f.doneKey)
		if len(f.abandoned) > 0 {
			ph := make([]string, len(f.abandoned))
			abandonedArgs = append(abandonedArgs, f.collectionID)
			for i, v := range f.abandoned {
				ph[i] = "?"
				abandonedArgs = append(abandonedArgs, strings.ToLower(v))
			}
			abandonedClauses = append(abandonedClauses, fmt.Sprintf(
				"(%s.collection_id = ? AND %s IN (%s))",
				alias, s.dialect.LowerText(fmt.Sprintf("COALESCE(%s, '')", fieldExpr)), strings.Join(ph, ","),
			))
		}
		if len(f.values) > 0 {
			ph := make([]string, len(f.values))
			terminalArgs = append(terminalArgs, f.collectionID)
			for i, v := range f.values {
				ph[i] = "?"
				terminalArgs = append(terminalArgs, strings.ToLower(v))
			}
			terminalClauses = append(terminalClauses, fmt.Sprintf(
				"(%s.collection_id = ? AND %s IN (%s))",
				alias, s.dialect.LowerText(fmt.Sprintf("COALESCE(%s, '')", fieldExpr)), strings.Join(ph, ","),
			))
		}
	}
	if len(abandonedClauses) == 0 {
		abandoned = "1=0"
	} else {
		abandoned = "(" + strings.Join(abandonedClauses, " OR ") + ")"
	}
	if len(terminalClauses) == 0 {
		terminal = "1=0"
	} else {
		terminal = "(" + strings.Join(terminalClauses, " OR ") + ")"
	}
	return abandoned, abandonedArgs, terminal, terminalArgs
}

// buildChildrenUncountedExpr is TRUE for a child that progress leaves out of
// BOTH counts: one whose done-field value closes it without delivering
// (abandoned, BUG-3195), or any item of a reference collection (PLAN-3535),
// whatever its status. A collection with neither contributes no clause, and
// with none at all the expression is constant FALSE, so it never yields NULL
// and NOT of it is safe inside COUNT(CASE ...).
func (s *Store) buildChildrenUncountedExpr(filters []collectionDoneFilter, itemAlias string) (string, []any) {
	if len(filters) == 0 {
		statusExpr := s.dialect.JSONFieldText(itemAlias+".fields", "status")
		values := models.DefaultAbandonedStatuses()
		if len(values) == 0 {
			return "(1=0)", nil
		}
		placeholders := make([]string, len(values))
		args := make([]any, len(values))
		for i, v := range values {
			placeholders[i] = "?"
			args[i] = strings.ToLower(v)
		}
		return fmt.Sprintf("(%s IN (%s))", s.dialect.LowerText(fmt.Sprintf("COALESCE(%s, '')", statusExpr)), strings.Join(placeholders, ",")), args
	}
	var clauses []string
	var args []any
	for _, f := range filters {
		if f.reference {
			clauses = append(clauses, fmt.Sprintf("(%s.collection_id = ?)", itemAlias))
			args = append(args, f.collectionID)
			continue
		}
		if len(f.abandoned) == 0 {
			continue
		}
		fieldExpr := s.dialect.JSONFieldText(itemAlias+".fields", f.doneKey)
		placeholders := make([]string, len(f.abandoned))
		args = append(args, f.collectionID)
		for i, v := range f.abandoned {
			placeholders[i] = "?"
			args = append(args, strings.ToLower(v))
		}
		clauses = append(clauses, fmt.Sprintf(
			"(%s.collection_id = ? AND %s IN (%s))",
			itemAlias, s.dialect.LowerText(fmt.Sprintf("COALESCE(%s, '')", fieldExpr)), strings.Join(placeholders, ","),
		))
	}
	if len(clauses) == 0 {
		return "(1=0)", nil
	}
	return "(" + strings.Join(clauses, " OR ") + ")", args
}

// buildReferenceExpr is TRUE for an item of a REFERENCE collection
// (PLAN-3535): constant FALSE when no filter is one, so NOT of it is safe.
// Open-work counts (role breakdown, admin items_open) AND NOT it in.
func buildReferenceExpr(filters []collectionDoneFilter, itemAlias string) (string, []any) {
	var ids []any
	for _, f := range filters {
		if f.reference {
			ids = append(ids, f.collectionID)
		}
	}
	if len(ids) == 0 {
		return "(1=0)", nil
	}
	return fmt.Sprintf("(%s.collection_id IN (%s))", itemAlias, strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")), ids
}

// nonTerminalFilter builds a WHERE fragment (plus ordered args) that keeps
// only items whose resolved done-field value is NOT one of their
// collection's terminal options. It reuses the per-collection done filters
// of parent-progress (doneFiltersForWorkspace): workspaceDoneExpr yields an
// expression that is TRUE when an item is terminal, so negating it selects
// the non-terminal set.
//
// Each collection is evaluated against its OWN terminal_options (with the
// global DefaultTerminalStatuses fallback for schemas that declare none),
// so collections with custom status vocabularies are handled correctly
// rather than against a hardcoded global allowlist (BUG-2001). This is the
// server-side default that both the CLI (`pad item list` with no --status/
// --all) and the MCP `pad_item.action=list` inherit.
//
// itemAlias is the item-table alias in the outer query (e.g. "i").
func (s *Store) nonTerminalFilter(workspaceID, itemAlias string) (string, []any) {
	doneExpr, args := s.workspaceDoneExpr(s.doneFiltersForWorkspace(workspaceID), itemAlias)
	return "NOT " + doneExpr, args
}

// workspaceDoneExpr is buildChildrenDoneExpr for a whole workspace's filters,
// with the same answer for every item. It reads each done field once and looks
// "<collection id>|<value>" up in one list, where the other form repeats the
// field expression per collection: on SQLite, compiling that statement cost
// more than running it (TASK-5319). A collection id holds no "|".
func (s *Store) workspaceDoneExpr(filters []collectionDoneFilter, itemAlias string) (string, []any) {
	if len(filters) == 0 {
		return s.buildChildrenDoneExpr(filters, itemAlias)
	}
	return doneLookup(filters, itemAlias, strings.ToLower, func(key string) string {
		return s.dialect.LowerText("COALESCE(" + s.dialect.JSONFieldText(itemAlias+".fields", key) + ", '')")
	})
}

// closedByIndexExpr is TRUE only for items workspaceDoneExpr calls done too:
// those whose status is stored in a terminal value's own spelling. ANDing its
// negation to an open filter changes no answer; it lets SQLite skip those items
// from idx_items_agenda alone, without reading their rows. Postgres reads the
// row for any expression, so there it is FALSE and costs nothing.
//
// The index holds a value without its JSON type: true reads as 1, 2.0 as 2.0
// and a list as its JSON text, none of which workspaceDoneExpr reads that way.
// So a terminal value a number, list or object could be written as is left out,
// and items holding one are judged by workspaceDoneExpr alone.
func (s *Store) closedByIndexExpr(filters []collectionDoneFilter, itemAlias string) (string, []any) {
	if s.dialect.Driver() == DriverPostgres {
		return "(1=0)", nil
	}
	var status []collectionDoneFilter
	for _, f := range filters {
		if f.doneKey != "status" {
			continue
		}
		var words []string
		for _, v := range f.values {
			if v == "" || !strings.ContainsRune("-0123456789[{", rune(v[0])) {
				words = append(words, v)
			}
		}
		f.values = words
		status = append(status, f)
	}
	return doneLookup(status, itemAlias, func(v string) string { return v }, func(key string) string {
		return "COALESCE(" + s.dialect.JSONExtractText(itemAlias+".fields", key) + ", '')"
	})
}

// doneLookup ORs one "collection|value" lookup per done key, never NULL.
func doneLookup(filters []collectionDoneFilter, itemAlias string, spell, value func(string) string) (string, []any) {
	var keys []string
	byKey := map[string][]any{}
	for _, f := range filters {
		if _, ok := byKey[f.doneKey]; !ok && len(f.values) > 0 {
			keys = append(keys, f.doneKey)
		}
		for _, v := range f.values {
			byKey[f.doneKey] = append(byKey[f.doneKey], f.collectionID+"|"+spell(v))
		}
	}
	if len(keys) == 0 {
		return "(1=0)", nil
	}
	var clauses []string
	var args []any
	for _, key := range keys {
		clauses = append(clauses, itemAlias+".collection_id || '|' || "+value(key)+" IN ("+placeholders(len(byKey[key]))+")")
		args = append(args, byKey[key]...)
	}
	return "(" + strings.Join(clauses, " OR ") + ")", args
}

// limitClause appends LIMIT n. SQLite compiles a statement whose LIMIT is a
// parameter twice (once more when the value is bound), so there n is written
// out. Postgres keeps the parameter, or its statement cache would hold a copy
// per limit.
func (s *Store) limitClause(query string, args []any, n int) (string, []any) {
	if s.dialect.Driver() == DriverPostgres {
		return query + " LIMIT ?", append(args, n)
	}
	return query + " LIMIT " + strconv.Itoa(n), args
}

// fieldDateWindowSQL is the FieldDateWindow condition on i.fields. A date field
// is `YYYY-MM-DD` or RFC3339; the first ten characters are the day in the
// value's own offset on both shapes and both dialects. The IS NOT NULL half is
// implied by the other and is there to match the partial Postgres index.
func (s *Store) fieldDateWindowSQL(win models.FieldDateWindow) (string, []any) {
	var present, conds []string
	var args []any
	for _, key := range win.Keys {
		if isValidFieldKey(key) {
			text := s.dialect.JSONExtractText("i.fields", key)
			present = append(present, text+" IS NOT NULL")
			conds = append(conds, "substr("+text+", 1, 10) BETWEEN ? AND ?")
			args = append(args, win.From, win.To)
		}
	}
	if len(conds) == 0 {
		return "1 = 0", nil // no key to match is no match, not no filter
	}
	return "(" + strings.Join(present, " OR ") + ") AND (" + strings.Join(conds, " OR ") + ")", args
}

// HasItemDatedIn reports whether a live item of the workspace has a date in the
// window. It ignores scope and status, so false means ListItems with the same
// window is empty for every caller, and true means nothing: never show it.
func (s *Store) HasItemDatedIn(workspaceID string, win models.FieldDateWindow) (bool, error) {
	cond, args := s.fieldDateWindowSQL(win)
	var one int
	err := s.db.QueryRow(s.q(`SELECT 1 FROM items i WHERE i.workspace_id = ? AND i.deleted_at IS NULL AND `+cond+` LIMIT 1`), append([]any{workspaceID}, args...)...).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("probe dated items: %w", err)
	}
	return true, nil
}

// ItemProgress holds child item completion counts for a single parent item.
type ItemProgress struct {
	ItemID string `json:"item_id"`
	Total  int    `json:"total"`
	Done   int    `json:"done"`
}

// GetAllItemProgress returns child item completion counts for every item in
// the given collection within a workspace.
//
// includeArchived controls whether soft-deleted parent items contribute rows.
// When false (the default for /plans-progress) only live parents are returned.
// When true (used by /child-progress with include_archived=true) archived
// parents also appear — matching the archived-toggle semantics on the
// collection page (mirrors CollectionCheckboxProgress's includeArchived param).
//
// Abandoned and reference children are left out of both counts, as in
// GetItemProgress (BUG-3195, PLAN-3535).
func (s *Store) GetAllItemProgress(workspaceID, collectionSlug string, includeArchived bool) ([]ItemProgress, error) {
	filters := s.childrenDoneFiltersForCollection(workspaceID, collectionSlug, includeArchived)
	doneExpr, doneArgs := s.buildChildrenDoneExpr(filters, "t")
	abandonedExpr, abandonedArgs := s.buildChildrenUncountedExpr(filters, "t")
	args := append(append(append(append([]any{}, abandonedArgs...), doneArgs...), abandonedArgs...), workspaceID, collectionSlug)
	parentDeletedFilter := "AND p.deleted_at IS NULL"
	if includeArchived {
		parentDeletedFilter = ""
	}
	rows, err := s.db.Query(s.q(fmt.Sprintf(`
		SELECT p.id,
		       COUNT(CASE WHEN t.id IS NOT NULL AND NOT %s THEN 1 END),
		       COUNT(CASE WHEN t.id IS NOT NULL AND %s AND NOT %s THEN 1 END)
		FROM items p
		JOIN collections pc ON pc.id = p.collection_id
		LEFT JOIN item_links il ON il.link_type IN (%s) AND il.target_id = p.id AND il.workspace_id = p.workspace_id
		LEFT JOIN items t ON t.id = il.source_id
		                  AND t.workspace_id = il.workspace_id
		                  AND t.deleted_at IS NULL
		                  AND EXISTS (SELECT 1 FROM collections tc WHERE tc.id = t.collection_id AND tc.deleted_at IS NULL)
		WHERE p.workspace_id = ?
		  AND pc.slug = ?
		  %s
		GROUP BY p.id
	`, abandonedExpr, doneExpr, abandonedExpr, childLinkTypeSQL(), parentDeletedFilter)), args...)
	if err != nil {
		return nil, fmt.Errorf("get all item progress: %w", err)
	}
	defer rows.Close()

	var result []ItemProgress
	for rows.Next() {
		var ip ItemProgress
		if err := rows.Scan(&ip.ItemID, &ip.Total, &ip.Done); err != nil {
			return nil, fmt.Errorf("scan item progress: %w", err)
		}
		result = append(result, ip)
	}
	if result == nil {
		result = []ItemProgress{}
	}
	return result, rows.Err()
}

// GetChildItems returns all non-deleted child items linked to the given parent
// via item_links. Returns children from any collection.
//
// A child in a soft-deleted collection is left out (BUG-3428), as every other
// item read leaves it out.
func (s *Store) GetChildItems(parentItemID string) ([]models.Item, error) {
	return s.getChildItems(s.db, parentItemID, false)
}

// GetChildItemsTx is the in-transaction variant of GetChildItems. The
// underlying query is the same as GetChildItems; using a *sql.Tx ties
// the read to the caller's transaction so it sees the same snapshot
// the subsequent UPDATE will write against (IDEA-1494 R2).
//
// Atomicity vs. concurrent child mutations is provided by the caller's
// transaction-scoped locking:
//
//   - SQLite: db-wide BEGIN IMMEDIATE write lock (set globally via
//     `_txlock=immediate`) serializes all writers, so any concurrent
//     child insert / child update blocks until this tx commits or
//     rolls back. No additional locking is needed.
//   - Postgres: the caller is expected to hold a parent-keyed advisory
//     lock (see AcquireParentChildrenLocks below) so concurrent
//     mutations on the same parent's children are serialized against
//     this read.
//
// FOR UPDATE is intentionally NOT used — the underlying SELECT carries
// DISTINCT (necessary because item_links can carry both `parent` and
// the legacy `plan` link_type for the same edge), and Postgres rejects
// `SELECT DISTINCT … FOR UPDATE`. The advisory-lock pattern sidesteps
// that constraint while still giving us a serialized snapshot.
func (s *Store) GetChildItemsTx(tx *sql.Tx, parentItemID string) ([]models.Item, error) {
	// The open-children guard is this function's caller. A child in a
	// soft-deleted collection does not block closing its parent (BUG-3428): it
	// is gone from the children list and from progress.
	if tx == nil {
		return s.getChildItems(s.db, parentItemID, false)
	}
	return s.getChildItems(tx, parentItemID, false)
}

// acquireParentChildrenLocksForUpdate is the in-tx helper UpdateItem
// uses to serialize itself against the open-children guard
// (IDEA-1494 R2 / R4). It acquires the parent-children advisory lock
// for:
//
//  1. EVERY parent the item is currently a child of (via item_links
//     of type ∈ childLinkTypes — `parent` AND `implements`).
//     childLinkTypes is the inclusion rule GetChildItems walks, so
//     this set is exactly the parents whose guard precheck could see
//     this item as a child.
//  2. THIS item itself, as a parent — so any concurrent precheck
//     running against this item's own children list waits.
//
// Pre-fix this helper used `LIMIT 1` and only
// locked one parent. A child of TWO parents (one via `parent`, one
// via `implements`) would let a status flip race against the
// un-locked parent's precheck. The query now returns ALL distinct
// parent target_ids and we lock every one.
//
// All keys (parents + self) are funnelled through
// AcquireParentChildrenLocks so they're acquired in a single,
// canonical sorted order — the deadlock-avoidance contract.
// No call site outside this helper takes pad:parent-children:* locks
// in any other order.
//
// extraKeys lets a caller fold additional parent IDs into the SAME sorted
// batch — UpdateItemWithParentLink passes the NEW parent when an atomic
// parent-link change accompanies the field write. Acquiring the new parent
// in this initial sorted acquisition (rather than later, inside
// setParentLinkTx) preserves the canonical lock ordering and keeps the
// combined update deadlock-free.
//
// BUG-2073: the parent set is read BEFORE the locks are held, so a concurrent
// reparent of this item can commit before we acquire the item's own (itemID)
// key and add a parent we didn't lock. Once itemID is held the parent set is
// frozen, so we re-read it; if a new parent appeared, we signal
// errParentSetChanged (rather than acquiring it out of the canonical sorted
// order) so the tx-owning caller rolls back and retries — on the retry the new
// parent is included in the INITIAL sorted batch, keeping acquisition
// deadlock-free. Every tx-owning caller wraps its body in
// retryOnParentSetChanged.
func (s *Store) acquireParentChildrenLocksForUpdate(tx *sql.Tx, itemID string, extraKeys ...string) error {
	if s.dialect.Driver() != DriverPostgres {
		return nil
	}
	parentIDs, err := s.listParentChildLockKeys(tx, itemID)
	if err != nil {
		return err
	}
	keys := append(parentIDs, itemID)
	keys = append(keys, extraKeys...)
	if err := s.AcquireParentChildrenLocks(tx, keys...); err != nil {
		return err
	}

	// Re-read the parent set under the now-held itemID lock. Any parent that
	// appeared during the acquisition window is not covered by the locks we
	// took, so bail out for a retry rather than close the open-children guard
	// serialization gap with an out-of-order grab.
	reParentIDs, err := s.listParentChildLockKeys(tx, itemID)
	if err != nil {
		return err
	}
	if newKeys := keysNotIn(keys, reParentIDs); len(newKeys) > 0 {
		return errParentSetChanged
	}
	return nil
}

// errParentSetChanged is the retry sentinel for BUG-2073: a parent-children
// lock acquisition re-read the item's parent set under its own lock and found
// it had moved during the acquisition window. Acquiring the newly-appeared key
// in-place could violate AcquireParentChildrenLocks' canonical sorted order, so
// the tx-owning caller instead rolls back (releasing every advisory lock) and
// retries from a fresh read via retryOnParentSetChanged. Because the item's own
// lock is always in the batch, the parent set is frozen once acquired, so a
// retry converges in one extra attempt in the overwhelmingly common case.
var errParentSetChanged = errors.New("parent-children lock set changed during acquisition; retry")

// maxParentLockRetries bounds retryOnParentSetChanged so a pathological stream
// of concurrent reparents of the same item can't spin forever. Reaching the
// cap surfaces the sentinel as a real error rather than corrupting state.
const maxParentLockRetries = 8

// retryOnParentSetChanged runs fn, retrying (up to maxParentLockRetries) while
// it returns errParentSetChanged. fn MUST open and own its own transaction and
// roll it back on any error (the standard `defer tx.Rollback()` pattern), so
// each attempt starts from a clean slate with all advisory locks released.
func retryOnParentSetChanged[T any](fn func() (T, error)) (T, error) {
	var zero T
	for attempt := 0; attempt < maxParentLockRetries; attempt++ {
		v, err := fn()
		if errors.Is(err, errParentSetChanged) {
			continue
		}
		return v, err
	}
	return zero, fmt.Errorf("parent-children lock set kept changing after %d attempts: %w", maxParentLockRetries, errParentSetChanged)
}

// keysNotIn returns the entries of want that are not already present in have.
// Used to detect parent lock keys that appeared on a post-lock re-read
// (BUG-2073).
func keysNotIn(have, want []string) []string {
	if len(want) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(have))
	for _, k := range have {
		seen[k] = struct{}{}
	}
	var out []string
	for _, k := range want {
		if k == "" {
			continue
		}
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{} // dedupe within want too
		out = append(out, k)
	}
	return out
}

// listParentChildLockKeys returns every target_id this item is the
// `source_id` of under a childLinkTypes link — i.e. every parent
// whose children-set includes this item. Used wherever we need to
// lock all of an item's parents at once (UpdateItem, RestoreItem,
// link-mutation paths).
//
// IMPORTANT: this MUST stay in lockstep with childLinkTypes (the
// inclusion rule GetChildItems uses). If a new link type joins the
// children-set, both the query here and the read query must add it
// together so lock coverage matches read coverage.
func (s *Store) listParentChildLockKeys(tx *sql.Tx, itemID string) ([]string, error) {
	rows, err := tx.Query(s.q(fmt.Sprintf(`
		SELECT DISTINCT target_id FROM item_links
		WHERE source_id = ? AND link_type IN (%s)
	`, childLinkTypeSQL())), itemID)
	if err != nil {
		return nil, fmt.Errorf("list parent lock keys: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan parent lock key: %w", err)
		}
		if id == "" || id == itemID {
			continue
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// AcquireParentChildrenLocks is the CANONICAL helper for taking
// `pad:parent-children:<id>` advisory locks. Every call site that
// needs to serialize against the open-children guard MUST go through
// this function — UpdateItemWithPreCheck precheck, MoveItemWithPreCheck
// precheck, RestoreItem, SetParentLink, ClearParentLink,
// CreateItemLink (child-link types), DeleteItemLink (child-link
// types). Ad-hoc single-key acquisition outside this helper is
// FORBIDDEN — two call sites taking distinct keys in different
// orders WILL deadlock under contention (the classic AB/BA shape).
//
// The contract this helper enforces:
//
//  1. Deduplicate. Repeated IDs in the input collapse to one lock.
//  2. Drop empties. "" / nil entries don't get locked.
//  3. Acquire in canonical sorted order (string-sort by ID).
//     Two concurrent callers that share any subset of IDs always
//     grab the overlap in the same order → no deadlock.
//
// SQLite is a no-op because the global BEGIN IMMEDIATE write lock
// (set via _txlock=immediate in store.go) already serializes every
// writer; advisory locks would add no protection there.
//
// Reasons: the link-mutations bypass and the
// lock-order asymmetry. If you find yourself writing
// `pg_advisory_xact_lock(... 'pad:parent-children:' ...)` anywhere
// outside this helper, route it through here instead.
func (s *Store) AcquireParentChildrenLocks(tx *sql.Tx, parentItemIDs ...string) error {
	if s.dialect.Driver() != DriverPostgres {
		return nil
	}
	seen := make(map[string]struct{}, len(parentItemIDs))
	keys := make([]string, 0, len(parentItemIDs))
	for _, id := range parentItemIDs {
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		keys = append(keys, id)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if _, err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext('pad:parent-children:' || $1))", k); err != nil {
			return fmt.Errorf("acquire parent-children lock %q: %w", k, err)
		}
	}
	return nil
}

// isChildLinkType reports whether the given link type is one the
// open-children guard counts toward the children-set (i.e. matches
// the inclusion rule baked into `childLinkTypes` and used by
// GetChildItems via `childLinkTypeSQL()`). Single source of truth so
// link-writer lock acquisition can't drift from the read query's set.
func isChildLinkType(linkType string) bool {
	for _, t := range childLinkTypes {
		if t == linkType {
			return true
		}
	}
	return false
}

// childQueryer is the small surface the children-list query needs from
// either *sql.DB or *sql.Tx. Lets getChildItems serve both the unlocked
// and tx-bound paths from one implementation.
type childQueryer interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

func (s *Store) getChildItems(q childQueryer, parentItemID string, includeDeletedCollections bool) ([]models.Item, error) {
	collFilter := " AND c.deleted_at IS NULL"
	if includeDeletedCollections {
		collFilter = ""
	}
	rows, err := q.Query(s.q(fmt.Sprintf(`
		SELECT DISTINCT i.id, i.workspace_id, i.collection_id, i.title, i.slug, i.content, `+contentStateSQL+`, i.fields, i.tags,
		       i.pinned, i.sort_order, i.parent_id, i.assigned_user_id, i.agent_role_id, i.role_sort_order,
		       i.created_by, i.last_modified_by, i.source,
		       i.item_number, i.seq, i.created_at, i.updated_at,
		       c.slug, c.name, c.icon, c.prefix,
		       COALESCE(au.name, ''), COALESCE(au.email, ''),
		       COALESCE(ar.name, ''), COALESCE(ar.slug, ''), COALESCE(ar.icon, ''), i.deleted_at
		FROM items i
		JOIN collections c ON c.id = i.collection_id
		JOIN item_links il ON il.source_id = i.id AND il.link_type IN (%s) AND il.target_id = ? AND il.workspace_id = i.workspace_id
		JOIN items par ON par.id = il.target_id AND par.workspace_id = il.workspace_id
		LEFT JOIN users au ON au.id = i.assigned_user_id
		LEFT JOIN agent_roles ar ON ar.id = i.agent_role_id
		WHERE i.deleted_at IS NULL%s
		ORDER BY i.sort_order ASC, i.created_at ASC, i.item_number ASC, i.id ASC
	`, childLinkTypeSQL(), collFilter)), parentItemID)
	if err != nil {
		return nil, fmt.Errorf("get child items: %w", err)
	}
	defer rows.Close()

	return scanItems(rows)
}

// ChildListParams selects one page of ListChildItems (BUG-3789).
type ChildListParams struct {
	// Limit and Offset window the children in their list order. Limit <= 0
	// returns every child: in-process callers (progress, guards) need them
	// whole, and only the HTTP door bounds the list.
	Limit, Offset int
	// CollectionIDs nil means every collection; non-nil restricts to those
	// (empty: none). With FullCollectionIDs or GrantedItemIDs non-nil, a child
	// must also be a granted item or sit in a full-grant collection, as
	// isItemVisibleToGuest decides it.
	CollectionIDs     []string
	FullCollectionIDs []string
	GrantedItemIDs    []string
	// NoContent leaves the body out of the read, as in ItemListParams.
	NoContent bool
}

// ListChildItems is GetChildItems with the caller's visibility applied in the
// query and an optional window over it (BUG-3789). Visibility is in the
// query, not after it, so a window and its has-more probe count only rows the
// caller may see. item_number breaks a sort_order and created_at tie, so
// same-second siblings keep their creation order (BUG-4005). It is unique per
// workspace but nullable, so id ends the order and offset pages neither repeat
// nor skip.
func (s *Store) ListChildItems(parentItemID string, p ChildListParams) ([]models.Item, error) {
	if p.CollectionIDs != nil && len(p.CollectionIDs) == 0 {
		return nil, nil
	}
	// As in ListItems: the body and its marker are left out together, so a row
	// never claims a stale body it does not carry.
	contentCol, stateCol := "i.content", contentStateSQL
	if p.NoContent {
		contentCol, stateCol = "''", "''"
	}
	query := `
		SELECT DISTINCT i.id, i.workspace_id, i.collection_id, i.title, i.slug, ` + contentCol + `, ` + stateCol + `, i.fields, i.tags,
		       i.pinned, i.sort_order, i.parent_id, i.assigned_user_id, i.agent_role_id, i.role_sort_order,
		       i.created_by, i.last_modified_by, i.source,
		       i.item_number, i.seq, i.created_at, i.updated_at,
		       c.slug, c.name, c.icon, c.prefix,
		       COALESCE(au.name, ''), COALESCE(au.email, ''),
		       COALESCE(ar.name, ''), COALESCE(ar.slug, ''), COALESCE(ar.icon, ''), i.deleted_at
		FROM items i
		JOIN collections c ON c.id = i.collection_id
		JOIN item_links il ON il.source_id = i.id AND il.link_type IN (` + childLinkTypeSQL() + `) AND il.target_id = ? AND il.workspace_id = i.workspace_id
		JOIN items par ON par.id = il.target_id AND par.workspace_id = il.workspace_id
		LEFT JOIN users au ON au.id = i.assigned_user_id
		LEFT JOIN agent_roles ar ON ar.id = i.agent_role_id
		WHERE i.deleted_at IS NULL AND c.deleted_at IS NULL`
	args := []interface{}{parentItemID}
	if p.CollectionIDs != nil {
		query += " AND i.collection_id IN (" + placeholders(len(p.CollectionIDs)) + ")"
		for _, id := range p.CollectionIDs {
			args = append(args, id)
		}
		if p.FullCollectionIDs != nil || p.GrantedItemIDs != nil {
			var alts []string
			if len(p.FullCollectionIDs) > 0 {
				alts = append(alts, "i.collection_id IN ("+placeholders(len(p.FullCollectionIDs))+")")
				for _, id := range p.FullCollectionIDs {
					args = append(args, id)
				}
			}
			if len(p.GrantedItemIDs) > 0 {
				alts = append(alts, "i.id IN ("+placeholders(len(p.GrantedItemIDs))+")")
				for _, id := range p.GrantedItemIDs {
					args = append(args, id)
				}
			}
			if len(alts) == 0 {
				return nil, nil
			}
			query += " AND (" + strings.Join(alts, " OR ") + ")"
		}
	}
	query += " ORDER BY i.sort_order ASC, i.created_at ASC, i.item_number ASC, i.id ASC"
	if p.Limit > 0 {
		query += " LIMIT ? OFFSET ?"
		args = append(args, p.Limit, max(p.Offset, 0))
	}
	rows, err := s.db.Query(s.q(query), args...)
	if err != nil {
		return nil, fmt.Errorf("list child items: %w", err)
	}
	defer rows.Close()
	return scanItems(rows)
}

// GetChildItemsForParents returns the live child items for each of the given
// parent item IDs, grouped by parent ID, in ONE query — collapsing the
// per-parent GetChildItems N+1 the dashboard used to run once per active plan
// (BUG-2002). The rich-text body (content) is omitted from the projection:
// every dashboard consumer of plan children reads only structured fields
// (status/priority) + identity, never the markdown body, so we skip the heavy
// column.
//
// Ordering within each parent's slice matches GetChildItems (sort_order ASC,
// created_at ASC, item_number ASC, id ASC). A child linked to more than one requested parent appears
// under each. Parents with no live children are simply absent from the map.
func (s *Store) GetChildItemsForParents(parentIDs []string) (map[string][]models.Item, error) {
	result := make(map[string][]models.Item, len(parentIDs))
	if len(parentIDs) == 0 {
		return result, nil
	}
	placeholders := make([]string, len(parentIDs))
	args := make([]any, len(parentIDs))
	for i, id := range parentIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	rows, err := s.db.Query(s.q(fmt.Sprintf(`
		-- BUG-3000: NO contentStateSQL here. This query selects an empty-string
		-- literal for content (child batching needs the metadata, not the body), and
		-- a staleness marker on an empty body would be a false signal about content
		-- this query never returns.
		-- The links are read first, on their own: without table statistics
		-- Postgres otherwise tests every pair of items against the parent list.
		WITH links AS MATERIALIZED (
			SELECT source_id, target_id, workspace_id FROM item_links
			WHERE link_type IN (%s) AND target_id IN (%s)
		)
		SELECT DISTINCT il.target_id,
		       i.id, i.workspace_id, i.collection_id, i.title, i.slug, '', i.fields, i.tags,
		       i.pinned, i.sort_order, i.parent_id, i.assigned_user_id, i.agent_role_id, i.role_sort_order,
		       i.created_by, i.last_modified_by, i.source,
		       i.item_number, i.seq, i.created_at, i.updated_at,
		       c.slug, c.name, c.icon, c.prefix,
		       COALESCE(au.name, ''), COALESCE(au.email, ''),
		       COALESCE(ar.name, ''), COALESCE(ar.slug, ''), COALESCE(ar.icon, ''), i.deleted_at
		FROM items i
		JOIN collections c ON c.id = i.collection_id
		JOIN links il ON il.source_id = i.id AND il.workspace_id = i.workspace_id
		JOIN items par ON par.id = il.target_id AND par.workspace_id = il.workspace_id
		LEFT JOIN users au ON au.id = i.assigned_user_id
		LEFT JOIN agent_roles ar ON ar.id = i.agent_role_id
		WHERE i.deleted_at IS NULL AND c.deleted_at IS NULL
		ORDER BY i.sort_order ASC, i.created_at ASC, i.item_number ASC, i.id ASC
	`, childLinkTypeSQL(), strings.Join(placeholders, ","))), args...)
	if err != nil {
		return nil, fmt.Errorf("get child items for parents: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var parentID string
		var item models.Item
		var createdAt, updatedAt string
		var deletedAt *string
		var pinned bool
		if err := rows.Scan(
			&parentID,
			&item.ID, &item.WorkspaceID, &item.CollectionID, &item.Title, &item.Slug,
			&item.Content, &item.Fields, &item.Tags,
			&pinned, &item.SortOrder, &item.ParentID, &item.AssignedUserID, &item.AgentRoleID, &item.RoleSortOrder,
			&item.CreatedBy, &item.LastModifiedBy, &item.Source,
			&item.ItemNumber, &item.Seq, &createdAt, &updatedAt,
			&item.CollectionSlug, &item.CollectionName, &item.CollectionIcon, &item.CollectionPrefix,
			&item.AssignedUserName, &item.AssignedUserEmail,
			&item.AgentRoleName, &item.AgentRoleSlug, &item.AgentRoleIcon,
			&deletedAt,
		); err != nil {
			return nil, err
		}
		item.Pinned = pinned
		item.CreatedAt = parseTime(createdAt)
		item.UpdatedAt = parseTime(updatedAt)
		item.DeletedAt = parseTimePtr(deletedAt)
		hydrateItemComputedMetadata(&item)
		result[parentID] = append(result[parentID], item)
	}
	return result, rows.Err()
}

// BlocksEdge is a skinny projection of a `blocks` link plus the blocker
// (source) essentials the dashboard needs to decide whether a blocked item
// should be flagged: the blocker's visibility input (collection ID), its
// done-state input (fields), and its title/status for the reason string.
// Fetched for a whole workspace in one query instead of the per-item
// GetItemLinks + per-link GetItem N+1 the dashboard used to run (BUG-2002).
type BlocksEdge struct {
	TargetID           string // the blocked item (the `blocks` link's target)
	SourceID           string // the blocker (the `blocks` link's source)
	SourceTitle        string
	SourceCollectionID string
	SourceFields       string
	SourceSchema       string
	SourceSettings     string
	// TargetCollectionID and TargetFields are the blocked item's visibility
	// and done-state inputs: the needs scorers walk blocks forward and count
	// only targets the viewer may see and that are still open (TASK-3959).
	TargetCollectionID string
	TargetFields       string
}

// GetBlocksEdges returns every `blocks` link in the workspace whose source and
// target items are both live (non-deleted), newest link first. The
// created_at DESC ordering matches GetItemLinks so callers replicating the
// dashboard's "first active blocker wins" selection pick the same blocker the
// per-item path did. Replaces the dashboard's per-non-done-item
// GetItemLinks + per-link GetItem N+1 (BUG-2002).
func (s *Store) GetBlocksEdges(workspaceID string) ([]BlocksEdge, error) {
	return s.GetBlocksEdgesQ(s.db, workspaceID)
}

// GetBlocksEdgesQ is GetBlocksEdges parameterized over its executor (see Queryer).
func (s *Store) GetBlocksEdgesQ(q Queryer, workspaceID string) ([]BlocksEdge, error) {
	rows, err := q.Query(s.q(`
		SELECT l.target_id, l.source_id, s.title, s.collection_id, s.fields, sc.schema, sc.settings, t.collection_id, t.fields
		FROM item_links l
		JOIN items s ON s.id = l.source_id AND s.deleted_at IS NULL AND s.workspace_id = l.workspace_id
		JOIN items t ON t.id = l.target_id AND t.deleted_at IS NULL AND t.workspace_id = l.workspace_id
		JOIN collections sc ON sc.id = s.collection_id AND sc.deleted_at IS NULL
		JOIN collections tc ON tc.id = t.collection_id AND tc.deleted_at IS NULL
		WHERE l.workspace_id = ? AND l.link_type = 'blocks'
		ORDER BY l.created_at DESC
	`), workspaceID)
	if err != nil {
		return nil, fmt.Errorf("get blocks edges: %w", err)
	}
	defer rows.Close()

	var edges []BlocksEdge
	for rows.Next() {
		var e BlocksEdge
		if err := rows.Scan(&e.TargetID, &e.SourceID, &e.SourceTitle, &e.SourceCollectionID, &e.SourceFields, &e.SourceSchema, &e.SourceSettings, &e.TargetCollectionID, &e.TargetFields); err != nil {
			return nil, err
		}
		edges = append(edges, e)
	}
	return edges, rows.Err()
}

// GetItemCollectionID returns the collection_id for a single item (including
// soft-deleted items), used by best-effort notification publishers that only
// hold an item ID and collection slug.
func (s *Store) GetItemCollectionID(workspaceID, itemID string) (string, error) {
	return s.GetItemCollectionIDContext(context.Background(), workspaceID, itemID)
}

// GetItemCollectionIDContext is GetItemCollectionID bound to ctx.
func (s *Store) GetItemCollectionIDContext(ctx context.Context, workspaceID, itemID string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var collID string
	err := s.db.QueryRowContext(ctx, s.q(`
		SELECT collection_id FROM items WHERE id = ? AND workspace_id = ?
	`), itemID, workspaceID).Scan(&collID)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return collID, nil
}

// PopulateHasChildren sets HasChildren=true on items that have at least one
// child linked via parent link_type. Operates in-place on the slice.
func (s *Store) PopulateHasChildren(items []models.Item) {
	if len(items) == 0 {
		return
	}

	// Build ID list and index
	ids := make([]string, len(items))
	idx := make(map[string]int, len(items))
	for i, item := range items {
		ids[i] = item.ID
		idx[item.ID] = i
	}

	// Batch query: which of these IDs are targets of a parent link?
	// EXISTS stays in the select list: there Postgres cannot flatten it into
	// the outer join, whose order is poor when the tables have no statistics.
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	query := fmt.Sprintf(`
		SELECT par.id, EXISTS (
			SELECT 1 FROM item_links il
			JOIN items child ON child.id = il.source_id AND child.deleted_at IS NULL AND child.workspace_id = il.workspace_id
			JOIN collections cc ON cc.id = child.collection_id AND cc.deleted_at IS NULL
			WHERE il.target_id = par.id AND il.workspace_id = par.workspace_id AND il.link_type IN (%s)
		)
		FROM items par WHERE par.id IN (%s)
	`, childLinkTypeSQL(), strings.Join(placeholders, ","))

	rows, err := s.db.Query(s.q(query), args...)
	if err != nil {
		return // best-effort; don't fail the whole request
	}
	defer rows.Close()

	for rows.Next() {
		var id string
		var has bool
		if err := rows.Scan(&id, &has); err != nil {
			continue
		}
		if i, ok := idx[id]; ok && has {
			items[i].HasChildren = true
		}
	}
}

// MoveItem moves an item to a different collection within the same workspace.
// It updates the collection_id and fields JSON. The item_number is preserved
// because numbering is workspace-global — the number stays the same, only the
// collection prefix changes (e.g. IDEA-42 → BUG-42).
//
// The move also bumps the workspace-scoped seq so delta-sync clients
// see the collection change (PLAN-1343 / TASK-1352). Without it a
// client polling /items-changes?since=cursor would render the item
// under its old collection until a full refresh.
func (s *Store) MoveItem(itemID, targetCollectionID, newFieldsJSON string) (*models.Item, error) {
	return s.MoveItemWithPreCheck(itemID, targetCollectionID, newFieldsJSON, nil)
}

// MoveItemWithPreCheck is MoveItem with the same precheck escape hatch
// UpdateItemWithPreCheck offers. A `pad item move
// ... --field status=done` writes a terminal done-field value through
// MoveItem, bypassing the open-children guard wired into the regular
// UpdateItem path. This variant runs the caller's invariant check
// inside the move's transaction, after acquiring the workspace seq
// lock + the parent-children lock for this item's own parent (it CAN
// itself be a parent — children stay attached across collection
// changes — so we lock for itself too, matching
// acquireParentChildrenLocksForUpdate's shape).
//
// The precheck receives a fresh in-tx snapshot of the item, same as
// UpdateItemWithPreCheck (the pre-tx `existing` is replaced).
func (s *Store) MoveItemWithPreCheck(
	itemID, targetCollectionID, newFieldsJSON string,
	precheck func(tx *sql.Tx, existing *models.Item) error,
	opts ...MutationOption,
) (*models.Item, error) {
	opt := newMutationOptions(opts)
	// BUG-2073: retry if the item's parent set moves during lock acquisition.
	return retryOnParentSetChanged(func() (*models.Item, error) {
		return s.moveItemWithPreCheckOnce(itemID, targetCollectionID, newFieldsJSON, precheck, opt)
	})
}

func (s *Store) moveItemWithPreCheckOnce(
	itemID, targetCollectionID, newFieldsJSON string,
	precheck func(tx *sql.Tx, existing *models.Item) error,
	opt mutationOptions,
) (*models.Item, error) {
	existing, err := s.GetItem(itemID)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, sql.ErrNoRows
	}
	if s.beforeMoveLock != nil {
		s.beforeMoveLock(itemID)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	if err := s.acquireWorkspaceSeqLock(tx, existing.WorkspaceID); err != nil {
		return nil, err
	}

	// BUG-3407: the caller migrated and validated these fields against the
	// destination schema before this lock. If that schema has moved since,
	// the whole blob is re-checked against it as it stands under the lock:
	// every key of a moved item is set in the destination (MigrateFields keeps
	// only values that migrate into a target field).
	if opt.validatedSchema != nil {
		set, err := decodeFieldsBlob(newFieldsJSON)
		if err != nil {
			return nil, fmt.Errorf("decode moved fields: %w", err)
		}
		if err := s.revalidateIfSchemaMovedTx(tx, targetCollectionID, opt.validatedSchema, set); err != nil {
			return nil, err
		}
	}

	if err := s.acquireParentChildrenLocksForUpdate(tx, itemID); err != nil {
		return nil, err
	}

	if precheck != nil {
		freshExisting, ferr := s.getItemTx(tx, itemID)
		if ferr != nil {
			return nil, fmt.Errorf("re-read item under lock: %w", ferr)
		}
		if freshExisting == nil {
			return nil, sql.ErrNoRows
		}
		if err := precheck(tx, freshExisting); err != nil {
			return nil, err
		}
		existing = freshExisting
	}

	// Capture the pre-move status under lock before the UPDATE, mirroring the
	// UpdateItemWithPreCheck path: `existing` is the fresh in-tx snapshot when
	// a precheck ran, otherwise re-read so a concurrent write doesn't make
	// from_status stale. The done field resolves against the TARGET collection
	// (where the item now lives and which reports group by); for a move that
	// also crosses to a collection with a different done field, the old value
	// read through that key may be empty, which correctly reads as "entered".
	moveDoneKey := s.doneFieldKeyQ(tx, targetCollectionID)
	oldFields := existing.Fields

	// preMove is the item as it stands UNDER THE LOCK, immediately before the
	// UPDATE. It is what the event decisions below compare against, and it is
	// deliberately not `existing`: `existing` is only refreshed in-tx on the
	// precheck path, so on the no-precheck path it is the PRE-LOCK pool read
	// and every field on it — CollectionID included — may already be stale.
	//
	// That matters twice over for TASK-2658. A stale CollectionID makes the
	// item.moved decision wrong outright. And itemUpdatedSliceChanged
	// documents a precondition that BOTH snapshots come from getItemTx,
	// because a pool read and an in-tx read can render join-populated fields
	// differently and the diff would report those differences as changes —
	// comparing `existing` against the post-move snapshot violated exactly
	// that precondition.
	preMove := existing
	if precheck == nil {
		// Read it once, and treat a failure as a failure. The previous shape
		// tolerated a read error by silently keeping the pre-lock value, which
		// only ever degraded from_status; now it would also silently decide
		// which events to emit, so a degraded read is no longer an acceptable
		// outcome. Under a held lock on a row we just resolved live, an error
		// or a missing row means something is genuinely wrong.
		fresh, ferr := s.getItemTx(tx, itemID)
		if ferr != nil {
			return nil, fmt.Errorf("re-read item under lock: %w", ferr)
		}
		if fresh == nil {
			return nil, sql.ErrNoRows
		}
		oldFields = fresh.Fields
		preMove = fresh
	}

	// A move's field OVERRIDES can inject a brand-new pad-attachment:
	// reference into the rewritten fields blob — this write bypasses the
	// UpdateItem core, so stamp here too, BEFORE the UPDATE (BUG-2415; see
	// the ORDERING note on stampAttachmentRefsTx).
	if err := stampAttachmentRefsTx(tx, s, existing.WorkspaceID, newFieldsJSON); err != nil {
		return nil, err
	}

	moveTS := time.Now().UTC().Format(time.RFC3339)
	_, err = tx.Exec(s.q(`
		UPDATE items
		SET collection_id = ?, fields = ?, updated_at = ?, seq = `+nextWorkspaceSeqSubquery+`
		WHERE id = ? AND deleted_at IS NULL`),
		targetCollectionID, newFieldsJSON, moveTS, existing.WorkspaceID, itemID)
	if err != nil {
		return nil, fmt.Errorf("move item: %w", err)
	}

	if err := s.openGatesForBlockerTx(tx, existing.WorkspaceID, itemID); err != nil {
		return nil, err
	}
	// Re-index against the DESTINATION collection (PLAN-2857 U5). A move is
	// the one write where the blob and the SCHEMA change together: the
	// identical value indexes differently on the other side, because which
	// keys are relations is a property of the collection, not of the item. A
	// hook that passed the item's old collection here would leave every moved
	// item indexed under the shape it just left.
	if _, err := s.replaceRelationLinks(tx, itemID, existing.WorkspaceID, targetCollectionID, newFieldsJSON); err != nil {
		return nil, fmt.Errorf("index relation links on move: %w", err)
	}

	// A move can carry a status-changing field override (e.g.
	// `pad item move ... --field status=done`), which rewrites `fields`
	// outside the UpdateItemWithPreCheck path. Record the transition here
	// too so status_transitions stays the canonical source for reports
	// (PLAN-1628 / TASK-1637). collection_id reflects the TARGET collection
	// the item now lives in. Same tx, not debounced.
	oldStatus := extractFieldValue(oldFields, moveDoneKey)
	newStatus := extractFieldValue(newFieldsJSON, moveDoneKey)
	// Record any done-field change, including a clear (X → "") — see the
	// UpdateItemWithPreCheck hook for the rationale.
	if newStatus != oldStatus {
		if _, err = tx.Exec(s.q(`
			INSERT INTO status_transitions (id, item_id, workspace_id, collection_id, field_key, from_status, to_status, created_at, seq)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, `+nextTransitionSeqSubquery+`)
		`), newID(), itemID, existing.WorkspaceID, targetCollectionID, moveDoneKey, oldStatus, newStatus, moveTS); err != nil {
			return nil, fmt.Errorf("record status transition on move: %w", err)
		}
	}

	// Durable cross-collection move record (BUG-1675), written in the
	// SAME tx as the move so /items-changes' moved-out tombstone can't
	// depend on the best-effort post-commit activity row. Skip same-
	// collection no-ops (move callers reject those upstream, but guard
	// anyway). The seq is the value the UPDATE just assigned — read it
	// back under the still-held lock so the tombstone seq matches what
	// /items-changes sees for the item.
	// preMove, not existing (BUG-3665): on the no-precheck path (a forced
	// move, or a direct MoveItem call) existing is the PRE-LOCK read, so a
	// move another writer landed in between recorded the wrong origin. A
	// client that cached the item in the collection it actually left, and
	// cannot see the stale one, then never got the moved-out tombstone.
	if targetCollectionID != preMove.CollectionID {
		// Read the source prefix on tx while the workspace lock serializes
		// moves with prefix changes. preMove supplies the locked item number.
		var sourcePrefix string
		if err := tx.QueryRow(s.q(`SELECT prefix FROM collections WHERE id = ? AND workspace_id = ?`), preMove.CollectionID, preMove.WorkspaceID).Scan(&sourcePrefix); err != nil {
			return nil, fmt.Errorf("read pre-move prefix: %w", err)
		}
		if preMove.ItemNumber != nil {
			if err := s.insertItemRefAliasTx(tx, preMove.WorkspaceID, sourcePrefix, *preMove.ItemNumber, itemID, "move"); err != nil {
				return nil, err
			}
		}
		var moveSeq int64
		if err = tx.QueryRow(s.q(`SELECT seq FROM items WHERE id = ?`), itemID).Scan(&moveSeq); err != nil {
			return nil, fmt.Errorf("read post-move seq: %w", err)
		}
		if _, err = tx.Exec(s.q(`
			INSERT INTO item_collection_moves (id, workspace_id, item_id, from_collection_id, to_collection_id, seq, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)
		`), newID(), existing.WorkspaceID, itemID, preMove.CollectionID, targetCollectionID, moveSeq, moveTS); err != nil {
			return nil, fmt.Errorf("record collection move: %w", err)
		}
	}

	// The choke point for the move path, applying the same disjoint-delta rule
	// as the update path (SPEC-3 v1.3). A move is not automatically ONE event:
	// item.moved owns the location slice, item.status_changed owns the status
	// field — which this path can change, since it accepts a new fields blob —
	// and item.updated owns whatever else moved. Emitting only item.moved
	// would silently drop a status transition that a binding is watching for,
	// which is precisely the gap the rule exists to close.
	moved, err := s.getItemTx(tx, itemID)
	if err != nil {
		return nil, fmt.Errorf("read post-move snapshot: %w", err)
	}
	if moved != nil {
		if targetCollectionID != preMove.CollectionID {
			if err := s.emitItemEventTx(tx, kernelevents.ItemMoved, moved, nil, opt.batchID); err != nil {
				return nil, err
			}
		}
		if newStatus != oldStatus {
			if err := s.emitItemEventTx(tx, kernelevents.ItemStatusChanged, moved, &oldStatus, opt.batchID); err != nil {
				return nil, err
			}
		}
		// itemUpdatedSliceChanged already excludes collection_id and the
		// derived collection_*/ref keys, so a pure relocation does not leak
		// into item.updated's slice.
		otherChanged, cerr := itemUpdatedSliceChanged(preMove, moved, moveDoneKey)
		if cerr != nil {
			return nil, cerr
		}
		if otherChanged {
			if err := s.emitItemEventTx(tx, kernelevents.ItemUpdated, moved, nil, opt.batchID); err != nil {
				return nil, err
			}
		}
		// A move changes the collection, which is both hashed decision state
		// and what selects the question sets, so it is an enqueue door
		// (TASK-3117 decision 3). Keyed on the TARGET collection's sets.
		if err := s.enqueueDecisionJobsTx(tx, moved.WorkspaceID, moved.ID, moved.CollectionID); err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if s.afterItemRestoreOrMoveCommit != nil {
		s.afterItemRestoreOrMoveCommit(itemID)
	}

	// The in-tx snapshot, not a post-commit re-read (BUG-2717, the update
	// path's BUG-2264 reasoning): a re-read can fail after a successful
	// commit, and can observe a concurrent writer's later seq instead of the
	// row this move produced. Identical SQL, so the shape is unchanged; the
	// outbox scrubbed a clone, so this one is unscrubbed.
	result := moved
	if result == nil {
		return nil, nil
	}
	// Same race-free-delta rationale as updateItemWithParentLinkOnce
	// (TASK-2533): oldStatus/newStatus were captured under the write lock
	// above, so this is safe to attach post-commit.
	if newStatus != oldStatus {
		result.LastMutation = &models.ItemMutationSignal{
			StatusChanged:  true,
			StatusFieldKey: moveDoneKey,
			FromStatus:     oldStatus,
			ToStatus:       newStatus,
		}
	}
	return result, nil
}

// --- Helpers ---

// validSortField matches safe field names (alphanumeric + underscore, starting with a letter).
var validSortField = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]*$`)

// buildItemSort always ends on i.id (BUG-3704): rows that tie on every sort
// key otherwise come back in an unspecified order, and an offset page could
// then repeat one row and skip another.
func buildItemSort(sort string, dialect Dialect) string {
	order, _ := buildItemSortRanked(sort, dialect, nil)
	return order
}

// buildItemSortRanked is buildItemSort with the select-field ranks of
// selectSortRanks (BUG-4400): a field named in ranks sorts by its rank
// expression, then by the raw value (so values outside every option order
// among themselves as before). Its args bind the rank expression's
// placeholders, in order.
func buildItemSortRanked(sort string, dialect Dialect, ranks map[string]selectSortRank) (string, []any) {
	var args []any
	if sort == "" {
		return " ORDER BY i.pinned DESC, i.updated_at DESC, i.id", nil
	}

	var parts []string
	for _, seg := range strings.Split(sort, ",") {
		seg = strings.TrimSpace(seg)
		tokens := strings.SplitN(seg, ":", 2)
		col := tokens[0]
		dir := "ASC"
		if len(tokens) == 2 && strings.ToUpper(tokens[1]) == "DESC" {
			dir = "DESC"
		}

		switch col {
		case "title":
			parts = append(parts, fmt.Sprintf("i.title %s", dir))
		case "created_at":
			parts = append(parts, fmt.Sprintf("i.created_at %s", dir))
		case "updated_at":
			parts = append(parts, fmt.Sprintf("i.updated_at %s", dir))
		case "sort_order":
			parts = append(parts, fmt.Sprintf("i.sort_order %s", dir))
		case "_num":
			// The item number: the manual order's same-second tie-break
			// (BUG-4005), as the web comparator's item_number. created_at has
			// one-second resolution and ids are random, so without it rows
			// tied on sort_order and created_at order differently on a shared
			// page and on the board. Underscore-prefixed like `_id`, so no
			// field key can collide.
			parts = append(parts, fmt.Sprintf("i.item_number %s", dir))
		case "_id":
			// The item's id: the last tie-break of the manual order (BUG-3530),
			// as the web comparator's a.id.localeCompare(b.id). Spelled `_id`
			// because a field may be keyed `id`, and validSortField (a leading
			// letter) means no field can be keyed `_id`.
			parts = append(parts, fmt.Sprintf("i.id %s", dir))
		default:
			// For field-based sorting, use dialect JSON extract — validate the field name
			// to prevent SQL injection via crafted sort parameters.
			if !validSortField.MatchString(col) {
				continue // skip invalid field names
			}
			// BUG-3221/BUG-3218: numbers numerically, then strings, booleans,
			// other shapes, and NULLs last, on both dialects.
			if r, ok := ranks[col]; ok {
				expr, a := r.orderBy(dialect, col, dir)
				parts = append(parts, expr)
				args = append(args, a...)
				continue
			}
			parts = append(parts, dialect.JSONFieldOrder("i.fields", col, dir))
		}
	}

	if len(parts) == 0 {
		return " ORDER BY i.pinned DESC, i.updated_at DESC, i.id", nil
	}
	hasID := false
	for _, p := range parts {
		if strings.HasPrefix(p, "i.id ") {
			hasID = true
		}
	}
	if !hasID {
		parts = append(parts, "i.id")
	}
	return " ORDER BY " + strings.Join(parts, ", "), args
}

// shouldCreateItemVersion mirrors ShouldCreateVersion but queries
// item_versions. It takes the executor for the same reason its document twin
// does (BUG-2778): its only caller runs inside a transaction holding the
// workspace seq and parent-children locks, and a read sent to the POOL from
// there needs a second connection while the first is held.
//
// This one was MISSED by the first sweep and found in review: the sweep
// followed uniqueSlugExcluding's call sites and the document version check,
// and the pool test's item leg was a TITLE-only update, which never reaches
// this branch. A test that exercises one arm of an optional path is not
// evidence about the other arm.
// newestVersionIsUnflushedApplierRow reports whether the item's newest
// version is the row an applier-path edit wrote (BUG-3327) for exactly
// body, still waiting for the tab's flush to land the new body in the row.
// Such a row is recognised positively, not by its content alone:
// it is a full-body, non-create row, and it is NEWER than the
// item's content_flushed_at. Every direct content write bumps
// content_flushed_at in the same write as its version, so only an
// applier-path version (whose row write leaves content alone) can postdate
// it. A throttled revert to an earlier versioned body moves
// content_flushed_at past that version, so it does not match (but see the
// same-second residual below).
func (s *Store) newestVersionIsUnflushedApplierRow(q rowQueryer, itemID, body string) (bool, error) {
	var content, createdAt string
	var flushedAt sql.NullString
	var isDiff, isCreate bool
	err := q.QueryRow(s.q(`
		SELECT v.content, v.is_diff, v.is_create, v.created_at, i.content_flushed_at
		FROM item_versions v
		JOIN items i ON i.id = v.item_id
		WHERE v.item_id = ?
		ORDER BY v.created_at DESC, v.version_seq DESC
		LIMIT 1
	`), itemID).Scan(&content, &isDiff, &isCreate, &createdAt, &flushedAt)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if isDiff || isCreate || content != body {
		return false, nil
	}
	// No timestamp is no evidence: migration 052 leaves
	// content_flushed_at NULL on items with op-log rows, and treating that as
	// "unflushed" would let an ordinary flush lose its version. Without it the
	// skip does not apply, and the cost is a duplicate row, never a lost one.
	if !flushedAt.Valid || flushedAt.String == "" {
		return false, nil
	}
	// Not-before rather than after: both are stored at one-second
	// resolution, and an applier edit routinely lands in the same second as
	// the last direct write. The residual is a versioned A->B and a throttled
	// revert B->A inside ONE second, then a flush: that flush's version is
	// skipped and its change reads under A->B's row.
	return !parseTime(createdAt).Before(parseTime(flushedAt.String)), nil
}

// rebaseNewestVersionPatch keeps the newest version exact when an
// unversioned write replaces the row's body (BUG-3745). Versions are reverse
// patches resolved backwards from the row, and diff.ApplyPatch does not check
// that a patch's base matches: a patch made against oldBody, resolved against
// newBody, can apply and carry newBody's later text into the old version. So
// the version's own body is materialized from oldBody, the base its patch was
// made against, and stored again against newBody: as a patch when that is
// smaller, otherwise in full. Either way its line counts are recomputed. A
// patch that does not apply to oldBody was already broken before this write
// (data written before this fix can be), and is left as it is: refusing the
// write instead would block every edit to that item over history that is
// already damaged.
func (s *Store) rebaseNewestVersionPatch(tx *sql.Tx, itemID, oldBody, newBody string) error {
	var vid, content, bodyHash string
	var isDiff bool
	err := tx.QueryRow(s.q(`
		SELECT id, content, is_diff, COALESCE(body_sha256, '') FROM item_versions
		WHERE item_id = ?
		ORDER BY created_at DESC, version_seq DESC
		LIMIT 1
	`), itemID).Scan(&vid, &content, &isDiff, &bodyHash)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	// The version's recorded change is its body to the one that replaced it
	// (PLAN-2348 U2), which is now newBody: the unversioned edits joined it.
	// A full-body version needs only its counts brought up to date.
	if !isDiff {
		added, removed := diff.LineCounts(content, newBody)
		_, err = tx.Exec(s.q(`UPDATE item_versions SET lines_added = ?, lines_removed = ? WHERE id = ?`), added, removed, vid)
		return err
	}
	body, err := diff.ApplyPatch(oldBody, content)
	if err != nil {
		return nil
	}
	// A patch can apply fuzzily to a base it was not made from (BUG-3820).
	// When the row records its body's hash and this is not that body, the
	// row was already broken: leave it, as for a patch that does not apply.
	// The hash itself never changes here, since the row's body does not.
	if bodyHash != "" && versionBodySHA256(body) != bodyHash {
		return nil
	}
	stored, storedDiff := body, false
	if patch, ok := diff.ReversePatch(body, newBody); ok && diff.IsDiffSmaller(patch, body) {
		stored, storedDiff = patch, true
	}
	added, removed := diff.LineCounts(body, newBody)
	_, err = tx.Exec(s.q(`UPDATE item_versions SET content = ?, is_diff = ?, lines_added = ?, lines_removed = ? WHERE id = ?`),
		stored, s.dialect.BoolToInt(storedDiff), added, removed, vid)
	return err
}

func (s *Store) shouldCreateItemVersion(q rowQueryer, itemID, actor, source, viaApp string) (bool, error) {
	var createdBy, src, createdAt, rowViaApp string
	var imported int
	err := q.QueryRow(s.q(`
		SELECT created_by, source, created_at, imported, COALESCE(via_app, '')
		FROM item_versions
		WHERE item_id = ?
		ORDER BY created_at DESC, version_seq DESC
		LIMIT 1
	`), itemID).Scan(&createdBy, &src, &createdAt, &imported, &rowViaApp)
	if err == sql.ErrNoRows {
		return true, nil // No versions yet
	}
	if err != nil {
		return false, err
	}

	// An imported row is someone else's history (BUG-3379): a local edit
	// always starts its own version rather than landing inside it, where it
	// would read as part of the imported, unverified change.
	if imported == 1 {
		return true, nil
	}

	// Actor, source or app install changed — always snapshot. via_app is
	// part of the writer identity (SPEC-6, TASK-3390): an app's write and a
	// human's, or two installs', never land in one version.
	if createdBy != actor || src != source || rowViaApp != viaApp {
		return true, nil
	}

	// Throttle
	lastTime := parseTime(createdAt)
	return time.Since(lastTime) >= VersionThrottleInterval, nil
}

// ListItemVersionsResolved returns versions with full content (diffs resolved).
// Requires the current item content to reconstruct diff-based versions.
//
// currentContent must be the body the version rows were written against. A
// body read separately from the rows is not (BUG-3814): request handlers use
// ListItemVersionsResolvedSnapshot, which reads both in one snapshot.
//
// Unbounded: every version is read and every reverse patch applied. Callers
// that only need the newest N should use ListItemVersionsResolvedPage, which
// bounds BOTH the read and the patch walk (BUG-2608). This form remains
// correct — and required — where an arbitrary version must be located, since
// the chain can only be walked from current content backwards.
func (s *Store) ListItemVersionsResolved(itemID, currentContent string) ([]models.Version, error) {
	return s.ListItemVersionsResolvedPage(itemID, currentContent, 0)
}

// ListItemVersionsResolvedPage is ListItemVersionsResolved bounded to the
// newest `limit` versions (limit <= 0 means unbounded).
//
// The bound is cheap ONLY because it takes the newest N. Versions are stored
// as REVERSE patches, so reconstructing any version means starting from the
// item's current content and walking backwards through everything newer — a
// window at the newest end is exactly the prefix of that walk, while an older
// window would still require walking everything above it. That asymmetry is
// why this offers a limit and not an offset (BUG-2608).
func (s *Store) ListItemVersionsResolvedPage(itemID, currentContent string, limit int) ([]models.Version, error) {
	versions, err := s.ListItemVersionsPage(itemID, limit)
	if err != nil {
		return nil, err
	}
	resolveItemVersionChain(currentContent, versions)
	return versions, nil
}

// resolveItemVersionChain resolves versions (newest first) in place, walking
// from currentContent and applying reverse patches.
//
// diff.ApplyPatch matches fuzzily, so a patch applied to the wrong base can
// return a wrong body with no error (BUG-3820). Every resolved body is
// therefore checked against the row's body_sha256 where it has one, and a
// mismatch is treated as a failed apply. A failed or mismatched row leaves
// the walk at the newer body (BUG-3655): right when the row was a stray
// patch, wrong when it was a real link. The walk cannot tell which, so until
// a full-body or verified row re-anchors it, every older diff row without a
// hash is served as "unverified" and refused for restore and diff.
func resolveItemVersionChain(currentContent string, versions []models.Version) {
	content := currentContent
	broken := false
	fail := func(v *models.Version, reason string, err error) {
		v.Content = fmt.Sprintf(patchErrorPrefix+"%v]", err)
		v.IsDiff = false
		v.Unreconstructable = true
		v.UnreconstructableReason = reason
		broken = true
	}
	for i := range versions {
		v := &versions[i]
		if !v.IsDiff {
			if v.BodySHA256 != "" && versionBodySHA256(v.Content) != v.BodySHA256 {
				fail(v, "hash_mismatch", errVersionBodyMismatch)
				continue
			}
			content = v.Content
			broken = false
			continue
		}
		resolved, applyErr := diff.ApplyPatch(content, v.Content)
		if applyErr != nil {
			fail(v, "patch_failed", applyErr)
			continue
		}
		switch {
		case v.BodySHA256 != "":
			if versionBodySHA256(resolved) != v.BodySHA256 {
				fail(v, "hash_mismatch", errVersionBodyMismatch)
				continue
			}
			broken = false
		case broken:
			v.Unreconstructable = true
			v.UnreconstructableReason = "unverified"
		}
		v.Content = resolved
		v.IsDiff = false
		content = resolved
	}
}

// errVersionBodyMismatch is the placeholder's cause when a version's resolved
// body does not hash to its body_sha256 (BUG-3820).
var errVersionBodyMismatch = errors.New("resolved body does not match the version's recorded hash")

// versionBodySHA256 is the body_sha256 of a version standing for body
// (BUG-3820): hex sha256 of its UTF-8 bytes.
func versionBodySHA256(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

// ListItemVersionsResolvedSnapshot reads the item's body and its newest
// `limit` versions (limit <= 0: all) in one read snapshot, and resolves the
// versions from that body (BUG-3814). It returns the body it resolved from.
//
// Resolving from a body read separately is wrong whenever a content write
// lands between the two reads: the write adds a version, or rebases the
// newest one (BUG-3745), against the NEW body, while the walk starts from the
// OLD one, and diff.ApplyPatch does not check a patch's base. A handler that
// read the item for its permission checks must therefore not pass that
// item's Content to ListItemVersionsResolved; it calls this.
//
// The body is read whether or not the item is soft-deleted, since the read
// doors resolve deleted items' history too. An item whose row is gone by the
// time the snapshot is taken has no versions to show: the result is empty,
// and the caller answers as for a missing version.
func (s *Store) ListItemVersionsResolvedSnapshot(ctx context.Context, itemID string, limit int) (string, []models.Version, error) {
	tx, err := s.beginReadSnapshot(ctx)
	if err != nil {
		return "", nil, fmt.Errorf("begin version snapshot: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var current string
	err = tx.QueryRow(s.q(`SELECT content FROM items WHERE id = ?`), itemID).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	versions, err := s.listItemVersionsPageQ(tx, itemID, limit)
	if err != nil {
		return "", nil, err
	}
	resolveItemVersionChain(current, versions)
	return current, versions, nil
}

// GetItemVersionResolvedSnapshot is GetItemVersionResolved over one read
// snapshot (BUG-3814). Returns nil if not found.
func (s *Store) GetItemVersionResolvedSnapshot(ctx context.Context, itemID, versionID string) (*models.Version, error) {
	_, versions, err := s.ListItemVersionsResolvedSnapshot(ctx, itemID, 0)
	if err != nil {
		return nil, err
	}
	for i := range versions {
		if versions[i].ID == versionID {
			return &versions[i], nil
		}
	}
	return nil, nil
}

// GetItemVersionDiffSnapshot is GetItemVersionDiff over one read snapshot
// (BUG-3814): the newest version's After is the body the walk started from.
func (s *Store) GetItemVersionDiffSnapshot(ctx context.Context, itemID, versionID string) (*models.ItemVersionDiff, error) {
	current, versions, err := s.ListItemVersionsResolvedSnapshot(ctx, itemID, 0)
	if err != nil {
		return nil, err
	}
	return itemVersionDiffFrom(versions, versionID, current)
}

// GetItemVersionResolved returns a single version with its diff resolved to
// full content. Reverse-patch versions can only be reconstructed by walking the
// chain from current content newest→oldest, so this resolves the whole chain and
// returns the requested row. Used by the timeline's lazy "resolve on expand" path
// (BUG-1612) — the paginated timeline serves raw patch text, so the card fetches
// real content only when a diff version is expanded. Returns nil if not found.
func (s *Store) GetItemVersionResolved(itemID, versionID, currentContent string) (*models.Version, error) {
	versions, err := s.ListItemVersionsResolved(itemID, currentContent)
	if err != nil {
		return nil, err
	}
	for i := range versions {
		if versions[i].ID == versionID {
			return &versions[i], nil
		}
	}
	return nil, nil
}

// GetItemVersionDiff returns the change a version row records (PLAN-2348 U2),
// or nil if the item has no such version. A create row holds the body AS
// CREATED, so its change is "" → that body. An update row holds the body
// BEFORE its edit, so its change is that body → the body that replaced it:
// the next newer row's body, or the item's current content for the newest.
// Both come from ONE walk of the reverse-patch chain, which is what makes the
// pair cheap to serve (the client would otherwise need two walks).
//
// A throttled edit writes no row, so its change is folded into the pair of the
// row before it. The throttle is per (actor, source), so what is folded is
// that same writer's burst, which is the event a History card shows. A
// different writer's edit always has a row of its own.
//
// A body the chain walk could not reconstruct is refused, never served as one
// side of a diff (ErrVersionChainBroken).
func (s *Store) GetItemVersionDiff(itemID, versionID, currentContent string) (*models.ItemVersionDiff, error) {
	versions, err := s.ListItemVersionsResolved(itemID, currentContent)
	if err != nil {
		return nil, err
	}
	return itemVersionDiffFrom(versions, versionID, currentContent)
}

// itemVersionDiffFrom is GetItemVersionDiff over versions already resolved
// from currentContent.
func itemVersionDiffFrom(versions []models.Version, versionID, currentContent string) (*models.ItemVersionDiff, error) {
	for i := range versions {
		if versions[i].ID != versionID {
			continue
		}
		v := versions[i]
		if v.Unreconstructable || (i > 0 && versions[i-1].Unreconstructable) {
			return nil, ErrVersionChainBroken
		}
		if v.IsCreate {
			return &models.ItemVersionDiff{Version: v, Before: "", After: v.Content}, nil
		}
		after := currentContent
		if i > 0 {
			after = versions[i-1].Content
		}
		return &models.ItemVersionDiff{Version: v, Before: v.Content, After: after}, nil
	}
	return nil, nil
}

// ListItemVersionsBeforeTime returns versions for an item created before the given time,
// ordered newest-first, limited to `limit` results. Used for cursor-based timeline pagination.
//
// When beforeID is empty (first page / no cursor), the secondary id tie-breaker
// is omitted. See ListCommentsBeforeTime for the rationale (BUG-1086).
func (s *Store) ListItemVersionsBeforeTime(itemID string, before time.Time, beforeID string, limit int) ([]models.Version, error) {
	return s.listItemVersionsBeforeTime(itemVersionCols, itemID, before, beforeID, limit)
}

// ListItemVersionSummariesBeforeTime is ListItemVersionsBeforeTime without the
// bodies: Content is never read from the database, and Content and IsDiff come
// back zero, as in the version list's summary mode.
func (s *Store) ListItemVersionSummariesBeforeTime(itemID string, before time.Time, beforeID string, limit int) ([]models.Version, error) {
	versions, err := s.listItemVersionsBeforeTime(itemVersionSummaryCols, itemID, before, beforeID, limit)
	for i := range versions {
		// "Is a patch" means nothing without the patch.
		versions[i].IsDiff = false
	}
	return versions, err
}

func (s *Store) listItemVersionsBeforeTime(selectCols, itemID string, before time.Time, beforeID string, limit int) ([]models.Version, error) {
	// Stored timestamps are UTC text compared lexically, so the cursor must be UTC too.
	ts := before.UTC().Format(time.RFC3339)
	// Deliberately keeps `id DESC` (NOT version_seq DESC). This is a keyset-
	// paginated query and the cursor below filters on id (`created_at = ? AND
	// id < ?`); the ORDER-BY key MUST match the cursor key or a same-second
	// row at a page boundary can be skipped forever. This path also feeds the
	// UUID-keyed MERGED timeline (handlers_timeline.go re-sorts merged events
	// by id and derives the next before_id from them) and does NOT reconstruct
	// diffs, so version_seq ordering would neither be honored nor needed here.
	// BUG-2270's same-second determinism lives in the diff-RECONSTRUCTION
	// paths instead (ListItemVersions / ListItemVersionsResolved /
	// shouldCreateItemVersion), which are ordered by version_seq DESC.
	const orderLimit = `ORDER BY v.created_at DESC, v.id DESC LIMIT ?`

	var rows *sql.Rows
	var err error
	if beforeID == "" {
		rows, err = s.db.Query(s.q(`
			SELECT `+selectCols+`
			FROM `+itemVersionFrom+`
			WHERE v.item_id = ? AND v.created_at < ?
			`+orderLimit), itemID, ts, limit)
	} else {
		rows, err = s.db.Query(s.q(`
			SELECT `+selectCols+`
			FROM `+itemVersionFrom+`
			WHERE v.item_id = ? AND (v.created_at < ? OR (v.created_at = ? AND v.id < ?))
			`+orderLimit), itemID, ts, ts, beforeID, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanItemVersions(rows)
}

// itemVersionCols / itemVersionFrom are every item version read's columns and
// FROM clause: the row, plus the writer's name joined from users as activities
// do (PLAN-2348 U2). Every column is qualified, because users also has
// created_at and id.
const itemVersionCols = `v.id, v.item_id, v.content, ` + itemVersionMetaCols

// itemVersionSummaryCols is itemVersionCols with an empty string where the body
// goes, so both scan the same way.
const itemVersionSummaryCols = `v.id, v.item_id, '', ` + itemVersionMetaCols

const itemVersionMetaCols = `v.change_summary, v.created_by, v.source, v.is_diff, v.created_at,
	COALESCE(v.user_id, ''), COALESCE(u.name, ''), v.lines_added, v.lines_removed, v.is_create, v.imported,
	COALESCE(v.body_sha256, '')`

const itemVersionFrom = `item_versions v LEFT JOIN users u ON u.id = v.user_id`

func scanItemVersions(rows *sql.Rows) ([]models.Version, error) {
	var versions []models.Version
	for rows.Next() {
		var v models.Version
		var createdAt string
		var isDiff, isCreate bool
		var added, removed sql.NullInt64
		var imported int
		if err := rows.Scan(&v.ID, &v.DocumentID, &v.Content, &v.ChangeSummary, &v.CreatedBy, &v.Source, &isDiff, &createdAt,
			&v.UserID, &v.ActorName, &added, &removed, &isCreate, &imported, &v.BodySHA256); err != nil {
			return nil, err
		}
		v.IsDiff = isDiff
		v.IsCreate = isCreate
		v.Imported = imported == 1
		v.LinesAdded = nullIntPtr(added)
		v.LinesRemoved = nullIntPtr(removed)
		v.CreatedAt = parseTime(createdAt)
		versions = append(versions, v)
	}
	return versions, rows.Err()
}

// ListItemVersions returns all versions for an item.
func (s *Store) ListItemVersions(itemID string) ([]models.Version, error) {
	return s.ListItemVersionsPage(itemID, 0)
}

// ListItemVersionsPage returns an item's versions newest-first, bounded to
// `limit` rows (limit <= 0 means unbounded). Raw rows — reverse-patch versions
// still carry patch text, not content; see ListItemVersionsResolvedPage.
func (s *Store) ListItemVersionsPage(itemID string, limit int) ([]models.Version, error) {
	return s.listItemVersionsPageQ(s.db, itemID, limit)
}

func (s *Store) listItemVersionsPageQ(q Queryer, itemID string, limit int) ([]models.Version, error) {
	if s.beforeItemVersionsRead != nil {
		s.beforeItemVersionsRead(itemID)
	}
	query := `
		SELECT ` + itemVersionCols + `
		FROM ` + itemVersionFrom + `
		WHERE v.item_id = ?
		ORDER BY v.created_at DESC, v.version_seq DESC
	`
	args := []interface{}{itemID}
	if limit > 0 {
		query += " LIMIT ?"
		args = append(args, limit)
	}
	rows, err := q.Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanItemVersions(rows)
}

func scanItems(rows *sql.Rows) ([]models.Item, error) {
	var items []models.Item
	for rows.Next() {
		var item models.Item
		var createdAt, updatedAt string
		var deletedAt *string
		var pinned bool
		if err := rows.Scan(
			&item.ID, &item.WorkspaceID, &item.CollectionID, &item.Title, &item.Slug,
			&item.Content, &item.ContentState, &item.Fields, &item.Tags,
			&pinned, &item.SortOrder, &item.ParentID, &item.AssignedUserID, &item.AgentRoleID, &item.RoleSortOrder,
			&item.CreatedBy, &item.LastModifiedBy, &item.Source,
			&item.ItemNumber, &item.Seq, &createdAt, &updatedAt,
			&item.CollectionSlug, &item.CollectionName, &item.CollectionIcon, &item.CollectionPrefix,
			&item.AssignedUserName, &item.AssignedUserEmail,
			&item.AgentRoleName, &item.AgentRoleSlug, &item.AgentRoleIcon,
			&deletedAt,
		); err != nil {
			return nil, err
		}
		item.Pinned = pinned
		item.CreatedAt = parseTime(createdAt)
		item.UpdatedAt = parseTime(updatedAt)
		item.DeletedAt = parseTimePtr(deletedAt)
		hydrateItemComputedMetadata(&item)
		items = append(items, item)
	}
	return items, rows.Err()
}

// MaxChangesLimit bounds one /changes page (BUG-3791), the same ceiling the
// item lists take (BUG-3704).
const MaxChangesLimit = 1000

// ChangesPosition is a row's place in the /changes order: the workspace write
// seq, tie-broken by id.
type ChangesPosition struct {
	Seq int64
	ID  string
}

// ItemsModifiedSinceParams selects one page of ItemsModifiedSince.
type ItemsModifiedSinceParams struct {
	Since time.Time
	// After resumes past a row already returned; nil starts at the beginning.
	After *ChangesPosition
	// Limit is the row count to return, so a caller probing for more asks for
	// one past its page. Zero or anything above MaxChangesLimit+1 is taken as
	// MaxChangesLimit+1.
	Limit int
	// CollectionIDs nil means every collection; non-nil restricts to those
	// (empty: none). With GrantedItemIDs set, a row is a granted item, or sits
	// in a collection that is in both CollectionIDs and FullCollectionIDs, as
	// guestResourceFilterIncludeDeletedItems reports them. A granted item is
	// not tested against CollectionIDs (BUG-3796): the visible list drops its
	// collection once the item is archived, and the grant list has already
	// excluded deleted collections and applied any app ceiling.
	CollectionIDs     []string
	FullCollectionIDs []string
	GrantedItemIDs    []string
}

// ItemsModifiedSince returns one page of the items in a workspace that were
// updated at or after the given timestamp. Used for incremental sync on tab
// resume. Rows whose deleted_at is set are the items deleted (archived) since
// the timestamp.
//
// Pages are ordered by (seq, id), not by updated_at (BUG-3791). Every write
// that moves updated_at also moves seq, under the workspace seq lock on
// Postgres and the single writer on SQLite, so a write committing while a
// caller pages gets a seq past every committed row and lands in a later page:
// a cursor on that order cannot skip it. updated_at gives no such guarantee:
// it is whole seconds, so rows tie, and nothing orders it against commits.
//
// The updated list includes both active AND recently archived items (those with
// deleted_at at/after since). This lets the frontend update archived views
// correctly — an item that was just archived needs its full data to appear in
// archived views, not just its ID in the deleted list.
//
// The cursor comparison is INCLUSIVE of its own second, deliberately (BUG-2539).
// items.updated_at / items.deleted_at are written at RFC3339 whole-second
// precision (store.now()), while the caller's cursor is a unix-MILLISECOND value
// — normally the previous response's server_time. Formatting that cursor for
// comparison truncates it DOWN to the second, so with a strict `>` every change
// that landed in the cursor's own second compares equal and is dropped. It is
// dropped PERMANENTLY, because the caller then advances its cursor past that
// second and no later query reaches back for it: a bulk archive ~450ms after a
// page seeded its cursor left the item rendering as live indefinitely.
//
// `>=` against the truncated second makes the endpoint AT-LEAST-ONCE at the
// second boundary: rows written inside the cursor's second come back again, and
// come back on every sync whose cursor stays inside that second, so a burst of
// rapid syncs can repeat them more than once. That is the cheap direction to be
// wrong in, because the payload is server STATE rather than a delta to apply on
// top of what the caller has — every in-tree consumer overwrites its row from
// it, so a repeat is a no-op rather than a double-apply. A future consumer that
// treats these rows as increments would not be safe here. Sub-second storage would be
// the other fix, but items timestamps are second-precision throughout and
// mixing formats in one column breaks the lexicographic ordering these string
// comparisons rely on ("…20.451Z" sorts BEFORE "…20Z"), so precision is a
// migration, not a one-line change.
func (s *Store) ItemsModifiedSince(workspaceID string, p ItemsModifiedSinceParams) ([]models.Item, error) {
	// An empty visible list is still a page for a caller holding grants: a
	// guest whose only grant is an archived item has no visible collection.
	if p.CollectionIDs != nil && len(p.CollectionIDs) == 0 && len(p.GrantedItemIDs) == 0 {
		return nil, nil
	}
	limit := p.Limit
	if limit <= 0 || limit > MaxChangesLimit+1 {
		limit = MaxChangesLimit + 1
	}
	sinceStr := p.Since.UTC().Truncate(time.Second).Format(time.RFC3339)

	// Active items modified since the timestamp, PLUS items archived since it
	// (so archived views can update). Each row's deleted_at is scanned, so the
	// caller derives the deleted list from the same page.
	query := `
		SELECT i.id, i.workspace_id, i.collection_id, i.title, i.slug, i.content, ` + contentStateSQL + `, i.fields, i.tags,
		       i.pinned, i.sort_order, i.parent_id, i.assigned_user_id, i.agent_role_id, i.role_sort_order,
		       i.created_by, i.last_modified_by, i.source,
		       i.item_number, i.seq, i.created_at, i.updated_at,
		       c.slug, c.name, c.icon, c.prefix,
		       COALESCE(au.name, ''), COALESCE(au.email, ''),
		       COALESCE(ar.name, ''), COALESCE(ar.slug, ''), COALESCE(ar.icon, ''), i.deleted_at
		FROM items i
		JOIN collections c ON c.id = i.collection_id
		LEFT JOIN users au ON au.id = i.assigned_user_id
		LEFT JOIN agent_roles ar ON ar.id = i.agent_role_id
		WHERE i.workspace_id = ?
		  AND i.updated_at >= ?
		  AND (i.deleted_at IS NULL OR i.deleted_at >= ?)
	`
	args := []interface{}{workspaceID, sinceStr, sinceStr}

	// Visibility is applied HERE, not after the rows come back (BUG-3791): a
	// window over hidden rows would let the has-more probe and the cursor count
	// them, and the cursor would carry a hidden row's position.
	if p.CollectionIDs != nil && len(p.GrantedItemIDs) == 0 {
		query += " AND i.collection_id IN (" + placeholders(len(p.CollectionIDs)) + ")"
		for _, id := range p.CollectionIDs {
			args = append(args, id)
		}
	} else if p.CollectionIDs != nil {
		query += " AND (i.id IN (" + placeholders(len(p.GrantedItemIDs)) + ")"
		for _, id := range p.GrantedItemIDs {
			args = append(args, id)
		}
		if len(p.CollectionIDs) > 0 && len(p.FullCollectionIDs) > 0 {
			query += " OR (i.collection_id IN (" + placeholders(len(p.CollectionIDs)) + ")"
			for _, id := range p.CollectionIDs {
				args = append(args, id)
			}
			query += " AND i.collection_id IN (" + placeholders(len(p.FullCollectionIDs)) + "))"
			for _, id := range p.FullCollectionIDs {
				args = append(args, id)
			}
		}
		query += ")"
	}

	if p.After != nil {
		query += " AND (i.seq > ? OR (i.seq = ? AND i.id > ?))"
		args = append(args, p.After.Seq, p.After.Seq, p.After.ID)
	}
	query += " ORDER BY i.seq ASC, i.id ASC LIMIT ?"
	args = append(args, limit)

	rows, err := s.db.Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanItems(rows)
}

// ItemCollectionRef is a minimal item reference with collection ID, used for
// filtering deleted items by collection visibility.
type ItemCollectionRef struct {
	ID           string
	CollectionID string
}

// GetItemCollectionRefs returns minimal item info (ID + CollectionID) for the
// given item IDs, scoped to the workspace. State-agnostic: the query has no
// deleted_at filter, so it resolves live and soft-deleted items alike. Used
// wherever a caller needs an item_id → collection_id mapping without paying
// for a full item fetch (e.g. bulk visibility filtering).
func (s *Store) GetItemCollectionRefs(workspaceID string, itemIDs []string) ([]ItemCollectionRef, error) {
	if len(itemIDs) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(itemIDs))
	args := []interface{}{workspaceID}
	for i, id := range itemIDs {
		placeholders[i] = "?"
		args = append(args, id)
	}
	rows, err := s.db.Query(s.q(fmt.Sprintf(`
		SELECT id, collection_id FROM items
		WHERE workspace_id = ? AND id IN (%s)
	`, strings.Join(placeholders, ","))), args...)
	if err != nil {
		return nil, fmt.Errorf("get item collection refs: %w", err)
	}
	defer rows.Close()
	var results []ItemCollectionRef
	for rows.Next() {
		var r ItemCollectionRef
		if err := rows.Scan(&r.ID, &r.CollectionID); err != nil {
			return nil, fmt.Errorf("scan item collection ref: %w", err)
		}
		results = append(results, r)
	}
	return results, rows.Err()
}

// WorkspaceHasAgentActivity reports whether any non-deleted item VISIBLE
// to the caller was created via an agent surface — direct CLI invocation
// or the Remote MCP transport. Used by the dashboard to auto-hide the
// "connect an agent" banner once a workspace's agent loop is wired up.
//
// "Agent activity" is the union of two source values:
//
//   - source='cli': set by both the direct `pad` CLI and the
//     HTTPHandlerDispatcher used by the Remote MCP transport, which
//     deliberately mirrors CLI attribution (see dispatch_http_test.go).
//     Today, this single value covers both surfaces.
//   - source='mcp': reserved for future code paths that may want to
//     distinguish MCP attribution from CLI. Included here defensively so
//     the query keeps working if attribution is later split.
//
// Visibility filtering matches the dashboard's existing model (see
// handleGetDashboard): an item counts when its collection is in
// collectionIDs OR its id is in itemIDs (union — guest item-level grants
// can expose items in otherwise-hidden collections). Pass nil for both to
// run unfiltered (full-visibility caller). A non-nil empty
// collectionIDs slice with no itemIDs means "no visible collections" and
// returns false without hitting the DB — symmetric with ListItems.
//
// Backed by EXISTS so it short-circuits on the first match.
func (s *Store) WorkspaceHasAgentActivity(workspaceID string, collectionIDs, itemIDs []string) (bool, error) {
	// Symmetric early-exit with ListItems: caller signaled no visibility.
	if collectionIDs != nil && len(collectionIDs) == 0 && len(itemIDs) == 0 {
		return false, nil
	}

	query := `
		SELECT EXISTS(
			SELECT 1 FROM items
			WHERE workspace_id = ? AND source IN ('cli', 'mcp') AND deleted_at IS NULL
	`
	args := []interface{}{workspaceID}

	if len(collectionIDs) > 0 && len(itemIDs) > 0 {
		collPlaceholders := make([]string, len(collectionIDs))
		for i, id := range collectionIDs {
			collPlaceholders[i] = "?"
			args = append(args, id)
		}
		itemPlaceholders := make([]string, len(itemIDs))
		for i, id := range itemIDs {
			itemPlaceholders[i] = "?"
			args = append(args, id)
		}
		query += " AND (collection_id IN (" + strings.Join(collPlaceholders, ",") + ") OR id IN (" + strings.Join(itemPlaceholders, ",") + "))"
	} else if len(collectionIDs) > 0 {
		placeholders := make([]string, len(collectionIDs))
		for i, id := range collectionIDs {
			placeholders[i] = "?"
			args = append(args, id)
		}
		query += " AND collection_id IN (" + strings.Join(placeholders, ",") + ")"
	} else if len(itemIDs) > 0 {
		placeholders := make([]string, len(itemIDs))
		for i, id := range itemIDs {
			placeholders[i] = "?"
			args = append(args, id)
		}
		query += " AND id IN (" + strings.Join(placeholders, ",") + ")"
	}

	query += ")"

	var has bool
	if err := s.db.QueryRow(s.q(query), args...).Scan(&has); err != nil {
		return false, fmt.Errorf("workspace has agent activity: %w", err)
	}
	if has {
		return true, nil
	}

	// An agent-created COLLECTION counts too (BUG-3447): during onboarding an
	// agent makes collections minutes before its first item. Visibility is
	// the collection's own: a caller sees it only through collectionIDs (nil
	// means unfiltered). A caller with item grants alone (a guest) sees no
	// collection, so it is not asked.
	if collectionIDs != nil && len(collectionIDs) == 0 {
		return false, nil
	}
	cq := `SELECT EXISTS(SELECT 1 FROM collections WHERE workspace_id = ? AND source IN ('cli', 'mcp') AND deleted_at IS NULL`
	cargs := []interface{}{workspaceID}
	if len(collectionIDs) > 0 {
		placeholders := make([]string, len(collectionIDs))
		for i, id := range collectionIDs {
			placeholders[i] = "?"
			cargs = append(cargs, id)
		}
		cq += " AND id IN (" + strings.Join(placeholders, ",") + ")"
	}
	cq += ")"
	if err := s.db.QueryRow(s.q(cq), cargs...).Scan(&has); err != nil {
		return false, fmt.Errorf("workspace has agent activity: collections: %w", err)
	}
	return has, nil
}

// WorkspaceHasUserCreatedItems reports whether ANY non-deleted item
// in the workspace was created by something other than template
// seeding. Used by the agent bootstrap to compute the
// `needs_onboarding` flag — true when zero user-created items exist,
// false the moment the user (or an agent on their behalf) creates
// the first real item. PLAN-1496 / TASK-1504.
//
// "User-created" is the inverse of "template seed": items written
// during workspace init via SeedCollectionsFromTemplate carry
// source="template" + created_by="system". Everything else — CLI,
// web UI, MCP, future surfaces — is treated as user activity. The
// query filters on `source != 'template'` rather than enumerating
// the user-side values so new surfaces (mcp, api, etc.) are
// included automatically without code changes here.
//
// Visibility filtering is intentionally omitted: needs_onboarding
// is a workspace-level state signal, not a per-user view. Two
// callers reading bootstrap concurrently should see the same answer
// regardless of their individual collection-access grants — the
// flag describes whether the WORKSPACE has been activated, not
// whether the calling user has done so. Server already gates the
// bootstrap endpoint on workspace membership, so unauthorized
// callers never reach this code path.
//
// Backed by EXISTS so it short-circuits on the first match.
func (s *Store) WorkspaceHasUserCreatedItems(workspaceID string) (bool, error) {
	const query = `
		SELECT EXISTS(
			SELECT 1 FROM items
			WHERE workspace_id = ?
			  AND deleted_at IS NULL
			  AND (source IS NULL OR source != 'template')
		)
	`
	var has bool
	if err := s.db.QueryRow(s.q(query), workspaceID).Scan(&has); err != nil {
		return false, fmt.Errorf("workspace has user-created items: %w", err)
	}
	return has, nil
}

func hydrateItemComputedMetadata(item *models.Item) {
	if item == nil {
		return
	}
	item.ComputeRef()
	item.CodeContext = models.ExtractItemCodeContext(item.Fields)
	item.Convention = models.ExtractItemConventionMetadata(item.Fields)
	item.ImplementationNotes = models.ExtractItemImplementationNotes(item.Fields)
	item.DecisionLog = models.ExtractItemDecisionLog(item.Fields)
}

// versionUserID is the user_id stored on a version row: NULL rather than ”
// for a writer with no user (PLAN-2348 U2).
func versionUserID(id string) any {
	if id == "" {
		return nil
	}
	return id
}

// nullIntPtr turns a nullable integer column into *int: nil for NULL, which
// the version line counts use for "unknown" (PLAN-2348 U2).
func nullIntPtr(n sql.NullInt64) *int {
	if !n.Valid {
		return nil
	}
	v := int(n.Int64)
	return &v
}

// patchErrorPrefix starts the placeholder a version read serves in place of a
// body its reverse patch could not reconstruct.
const patchErrorPrefix = "[patch error: "

func isPatchError(content string) bool { return strings.HasPrefix(content, patchErrorPrefix) }

// ErrVersionChainBroken refuses a version diff whose body could not be
// reconstructed from the reverse-patch chain (PLAN-2348 U2): a placeholder
// served as one side of a diff would present an invented change.
var ErrVersionChainBroken = errors.New("version chain: a body could not be reconstructed")
