package server

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/PerpetualSoftware/pad/internal/collab"
	"github.com/PerpetualSoftware/pad/internal/events"
	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

// errRestoreItemGone signals that the item was concurrently deleted during a
// restore's transaction (the tx committed nothing). Used to distinguish a
// benign 404 from a genuine 500 out of ForceRefreshRoom's commit callback.
var errRestoreItemGone = errors.New("restore: item not found")

// handleListItemVersions returns all versions for an item with diffs resolved.
func (s *Server) handleListItemVersions(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	itemSlug := chi.URLParam(r, "itemSlug")
	item, err := s.store.ResolveItemIncludeDeleted(workspaceID, itemSlug)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if item == nil {
		writeError(w, http.StatusNotFound, "not_found", "Item not found")
		return
	}
	if !s.requireItemVisible(w, r, workspaceID, item) {
		return
	}

	// `limit` bounds the newest-first window. Absent means UNBOUNDED, matching
	// the item-list endpoints (see maxItemListQueryLimit): the server does not
	// truncate a request nobody asked to have truncated, and the agent-facing
	// defaults live in the CLI and the MCP catalog where a token budget is
	// actually known. An explicit oversized value is clamped.
	limit := parseItemVersionsLimit(r.URL.Query().Get("limit"))

	// `summary` skips diff resolution entirely. Every consumer of this
	// endpoint except `--full` throws the content away immediately — the CLI
	// projects to metadata, and so does the MCP history dispatcher — so
	// resolving it means walking the whole reverse-patch chain to build bodies
	// that are discarded milliseconds later (BUG-2608). The rows themselves
	// still carry patch text, so the projection below strips it rather than
	// shipping patches as though they were content.
	if r.URL.Query().Get("summary") == "true" {
		versions, err := s.store.ListItemVersionsPage(item.ID, limit)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		s.hydrateVersionsAppAttribution(versions) // SPEC-6 U9c
		writeJSON(w, http.StatusOK, itemVersionMetadata(versions))
		return
	}

	// One snapshot for the body and the chain, not item.Content (BUG-3814).
	_, versions, err := s.store.ListItemVersionsResolvedSnapshot(r.Context(), item.ID, limit)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if versions == nil {
		versions = []models.Version{}
	}
	s.hydrateVersionsAppAttribution(versions) // SPEC-6 U9c

	writeJSON(w, http.StatusOK, versions)
}

// maxItemVersionsQueryLimit clamps an explicit oversized `?limit=` on the
// version-history endpoint. Mirrors maxItemListQueryLimit's role: a ceiling on
// what a caller may ASK for, not a default applied to callers who ask for
// nothing.
//
// It is deliberately NOT the same number as the MCP catalog's max (300). The
// two caps answer different questions at different layers: this one is a
// server-resource ceiling, while the catalog's is an agent token budget, which
// is only knowable there. Item lists have the same split (1000 here, 300 in
// the catalog). Lower than the list ceiling because resolving a version can
// cost a patch application per row, not just a row read.
const maxItemVersionsQueryLimit = 500

// parseItemVersionsLimit turns the raw `?limit=` value into a row bound.
// Returns 0 — unbounded — for absent, unparseable, zero and negative input,
// so only a well-formed positive value bounds anything, and clamps anything
// above the ceiling.
//
// Split out of the handler so the clamp is directly testable. Asserting it
// through the endpoint would mean seeding 500+ versions per run to prove the
// ceiling binds; asserting it by re-implementing the arithmetic in a test
// would prove only that the test can multiply.
func parseItemVersionsLimit(raw string) int {
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		// A value too large for an int is an OVERSIZED ask, not a malformed
		// one, and Atoi still hands back the saturated bound alongside
		// ErrRange. Treating it as unparseable would return 0 — unbounded —
		// so `?limit=9223372036854775808` would defeat the very ceiling this
		// function exists to impose. Range-negative falls
		// through to the unbounded branch below, matching a plain negative.
		if errors.Is(err, strconv.ErrRange) && n > 0 {
			return maxItemVersionsQueryLimit
		}
		return 0
	}
	if n <= 0 {
		return 0
	}
	if n > maxItemVersionsQueryLimit {
		return maxItemVersionsQueryLimit
	}
	return n
}

// itemVersionMetadata strips content from raw version rows for summary mode.
//
// Both fields are cleared together on purpose. An empty Content with IsDiff
// still true would describe a version whose body is a reverse patch waiting to
// be applied — telling a consumer to resolve something that is not there. The
// pair only means anything together, so summary mode returns neither.
func itemVersionMetadata(versions []models.Version) []models.Version {
	out := make([]models.Version, 0, len(versions))
	for _, v := range versions {
		v.Content = ""
		v.IsDiff = false
		out = append(out, v)
	}
	return out
}

// handleGetItemVersion returns a single version with its diff resolved to full
// content. The paginated timeline serves raw reverse-patch text (it can't resolve
// a partial window), so the timeline card calls this to reconstruct real content
// when a diff version is expanded — see BUG-1612.
func (s *Server) handleGetItemVersion(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	itemSlug := chi.URLParam(r, "itemSlug")
	versionID := chi.URLParam(r, "versionID")
	item, err := s.store.ResolveItemIncludeDeleted(workspaceID, itemSlug)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if item == nil {
		writeError(w, http.StatusNotFound, "not_found", "Item not found")
		return
	}
	if !s.requireItemVisible(w, r, workspaceID, item) {
		return
	}

	version, err := s.store.GetItemVersionResolvedSnapshot(r.Context(), item.ID, versionID)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if version == nil {
		writeError(w, http.StatusNotFound, "not_found", "Version not found")
		return
	}
	one := []models.Version{*version}
	s.hydrateVersionsAppAttribution(one) // SPEC-6 U9c
	version.ViaApp, version.ViaAppName = one[0].ViaApp, one[0].ViaAppName

	writeJSON(w, http.StatusOK, version)
}

// handleGetItemVersionDiff answers the change one version row records: the
// bodies before and after its write (PLAN-2348 U2). Same access as reading the
// version itself.
func (s *Server) handleGetItemVersionDiff(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}
	item, err := s.store.ResolveItemIncludeDeleted(workspaceID, chi.URLParam(r, "itemSlug"))
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if item == nil {
		writeError(w, http.StatusNotFound, "not_found", "Item not found")
		return
	}
	if !s.requireItemVisible(w, r, workspaceID, item) {
		return
	}
	d, err := s.store.GetItemVersionDiffSnapshot(r.Context(), item.ID, chi.URLParam(r, "versionID"))
	if errors.Is(err, store.ErrVersionChainBroken) {
		writeVersionUnreconstructable(w)
		return
	}
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if d == nil {
		writeError(w, http.StatusNotFound, "not_found", "Version not found")
		return
	}
	one := []models.Version{d.Version}
	s.hydrateVersionsAppAttribution(one) // SPEC-6 U9c
	d.Version = one[0]
	writeJSON(w, http.StatusOK, d)
}

// handleRestoreItemVersion restores an item's content from a specific version.
func (s *Server) handleRestoreItemVersion(w http.ResponseWriter, r *http.Request) {
	workspaceID, ok := s.getWorkspaceID(w, r)
	if !ok {
		return
	}

	itemSlug := chi.URLParam(r, "itemSlug")
	versionID := chi.URLParam(r, "versionID")

	item, err := s.store.ResolveItem(workspaceID, itemSlug)
	if err != nil {
		writeInternalError(w, err)
		return
	}
	if item == nil {
		s.writeItemResolveError(w, r, workspaceID, itemSlug)
		return
	}
	if !s.requireItemVisible(w, r, workspaceID, item) {
		return
	}
	// Check edit permission (grant-aware for guests)
	if !s.requireEditPermission(w, r, workspaceID, item.ID, item.CollectionID) {
		return
	}

	// The body is optional: a bare POST is the restore it has always been.
	// overwrite_pending_edits lifts the BUG-3031 refusal below.
	var body struct {
		OverwritePendingEdits bool `json:"overwrite_pending_edits"`
	}
	if r.ContentLength != 0 {
		if err := decodeJSON(r, &body); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "Invalid JSON body")
			return
		}
	}

	// Get all resolved versions to find the target, resolved from the body
	// read in the same snapshot as the chain, not item.Content (BUG-3814).
	_, versions, err := s.store.ListItemVersionsResolvedSnapshot(r.Context(), item.ID, 0)
	if err != nil {
		writeInternalError(w, err)
		return
	}

	var targetVersion *models.Version
	for _, v := range versions {
		if v.ID == versionID {
			targetVersion = &v
			break
		}
	}
	if targetVersion == nil {
		writeError(w, http.StatusNotFound, "not_found", "Version not found")
		return
	}
	// A version whose body the history walk could not rebuild carries a
	// "[patch error: ...]" placeholder in Content. Restoring it would write
	// that text as the item's body (BUG-3815).
	if targetVersion.Unreconstructable {
		writeVersionUnreconstructable(w)
		return
	}

	// Restore = prune + reseed (BUG-2264). A restore makes the old version's
	// content canonical and DISCARDS whatever peers are currently co-editing —
	// that is exactly restore semantics, so every peer must converge on the
	// restored content. Since BUG-3031 it does so only with the caller's
	// consent when any of those edits are not in items.content yet (see the
	// precheck below): unflushed edits would be in no version afterwards, so a
	// silent discard could not be undone. When collab is configured, ForceRefreshRoom drives this
	// under the per-item lock: it freezes inbound persistence, runs the commit
	// (which writes items.content=restored + the "Restored from…" undo-point
	// version + prunes the ENTIRE op-log in ONE store transaction), publishes the
	// stale-flush boundary, then — if a live room exists — forces every connected
	// peer to discard its in-memory Y.Doc and rebuild from items.content. The
	// content write, the version, and the op-log wipe are atomic: a failed commit rolls back all three, so there is no
	// divergent "restored content + stale op-log" or "wiped op-log + unchanged
	// content" state on any failure path. The pruned op-log means a reconnecting or cold
	// client lazy-seeds from the restored content; the boundary rejects any
	// in-flight pre-restore snapshot. This replaces the earlier
	// applier/epoch/watermark routing: prune+reseed needs none of it.
	// Stamp the writer from the request rather than hardcoding user/web: a
	// restore driven by an agent used to record itself as a human web edit
	// (BUG-2542). Source falls back to "web" for cookie-authenticated callers,
	// which is what actorFromRequest already returns for them.
	restoreActor, restoreSource := actorFromRequest(r)
	content := targetVersion.Content
	summary := "Restored from version " + targetVersion.CreatedAt.Format("Jan 2, 2006 3:04 PM")
	var demote startDemote
	input := models.ItemUpdate{
		FieldsFinalize: s.startDemoteFinalize(r, false, &demote),
		Content:        &content,
		ChangeSummary:  summary,
		LastModifiedBy: restoreActor,
		Source:         restoreSource,
		ActorUserID:    currentUserID(r), // PLAN-2348 U2
		// A restore must always leave an undo point + a version bracketing the
		// content it moves items.content back to, even on a repeat restore within
		// the version-throttle window (VersionThrottleInterval = 1h).
		// NOTE(BUG-2270): ForceVersion can mint same-second versions; the
		// item_versions ordering tie-breaker is tracked there.
		ForceVersion: true,
		// Stamp the DURABLE restore boundary (items.last_restore_seq) in the same
		// tx, so the Join stale-seed fence survives a server restart (BUG-2264).
		MarkRestoreBoundary: true,
	}

	var updated *models.Item
	// BUG-3230 U2: the unflushed rows an overwrite restore deleted.
	var prunedPendingEdits int
	if s.collab != nil {
		// Atomic capture + write + version + op-log prune in one tx: the precheck
		// hook reads the pre-prune MAX(op-log) AND wipes the op-log inside
		// UpdateItem's own transaction, so the restore boundary is captured
		// atomically (no out-of-tx fail-open) and a failed commit rolls back all of
		// it. ForceRefreshRoom then publishes the boundary (maxID+1) + content
		// generation (seq) and reseeds under the per-item lock.
		//
		// Postgres-only commit-outcome reconciliation (BUG-2276 residual 1): on
		// Postgres a commit that DURABLY lands but whose ack is lost at the
		// connection boundary surfaces to ForceRefreshRoom as an error; supply a
		// reconcile callback that re-reads to distinguish that from a genuine
		// rollback. On SQLite a commit error is unambiguous, so we pass nil and keep
		// the verbatim rollback-on-error path. `content` is the exact restored
		// version content.
		//
		// baselineSeq is the pre-restore item.seq the reconcile compares
		// last_restore_seq against. It is captured INSIDE the commit's precheck —
		// i.e. UNDER ForceRefreshRoom's per-item lock + the workspace seq lock,
		// immediately before the mutation — NOT from the pre-lock `item.Seq` read at
		// the top of the handler. A restore that completed while this request waited
		// for the per-item lock would otherwise leave its advanced last_restore_seq
		// visible against a stale baseline and make reconcile falsely classify a
		// genuine rollback of THIS attempt as landed (BUG-2276).
		var (
			baselineSeq      int64
			baselineCaptured bool
			reconcile        func() (collab.RestoreReconcileResult, error)
			// pendingRefusal is set when the precheck refused for unflushed
			// edits (BUG-3031). Nothing was written, so it cannot have landed.
			pendingRefusal *store.ContentPendingFlushError
		)
		if s.store.D().Driver() == store.DriverPostgres {
			reconcile = func() (collab.RestoreReconcileResult, error) {
				// A refusal is a rollback by construction, not a lost ack. Without
				// this short-circuit an ambiguous re-read would take
				// ForceRefreshRoom's UNCERTAIN arm and plain-close every peer
				// over a restore that never wrote anything.
				if pendingRefusal != nil {
					return collab.RestoreReconcileResult{Landed: false}, nil
				}
				res, fresh, rerr := s.reconcileRestoreCommit(item.ID, content, baselineSeq, baselineCaptured)
				if rerr == nil && res.Landed {
					// Reconciled LANDED despite the lost ack: surface the freshly-read
					// restored item so the handler returns it AND emits the item SSE
					// event, instead of the false 404 it would hit with updated==nil
					// (the commit's UpdateItemWithPreCheck returned (nil, ackErr) on this
					// path). BUG-2276.
					updated = fresh
				}
				return res, rerr
			}
		}
		werr := s.collab.ForceRefreshRoom(item.ID, func() (int64, int64, error) {
			var maxID int64
			u, uerr := s.store.UpdateItemWithPreCheck(item.ID, input,
				func(tx *sql.Tx, existing *models.Item) error {
					// BUG-3031: the prune below deletes content-bearing op-log rows
					// that no tab has flushed, and the undo point is minted from
					// items.content, which does not hold them — so after a restore
					// nothing anywhere does. Refuse unless the caller says it means
					// to discard them. The web initiator drains its own editor
					// first (BUG-2271), which advances the watermark, so this fires
					// only for edits it could not drain. Checked FIRST, before the
					// baseline capture, so the Postgres reconcile above never sees
					// a captured baseline for a restore that wrote nothing. Frozen
					// conns cannot append, so the count cannot move under us.
					//
					// BUG-3230 U2: counted on the overwrite path too, because that
					// is the restore that DELETES them, and the response names how
					// many (warnings.pruned_pending_edits), as a content update's
					// does. Counted here, under the same lock, so it is exact.
					//
					// BUG-3244: rows a schema rebuild set aside are edits in no
					// body either, so they refuse the restore the same way, and
					// the override discards them with the op-log and counts them
					// into the same warning.
					n, perr := s.store.CountPendingContentRowsTx(tx, item.ID)
					if perr != nil {
						return perr
					}
					sa, serr := s.store.CountYjsSetAsideTx(tx, item.ID)
					if serr != nil {
						return serr
					}
					if (n > 0 || sa > 0) && !body.OverwritePendingEdits {
						pendingRefusal = &store.ContentPendingFlushError{ItemID: item.ID, PendingRows: n, SetAsideRows: sa}
						return pendingRefusal
					}
					if sa > 0 {
						if _, derr := s.store.DeleteYjsSetAsideTx(tx, item.ID); derr != nil {
							return derr
						}
					}
					prunedPendingEdits = n + sa
					// Capture the pre-restore seq under the per-item + workspace seq
					// lock, before any mutation (BUG-2276 — see the baselineSeq note
					// above). `existing` is the row as read at the top of the update tx.
					baselineSeq = existing.Seq
					baselineCaptured = true
					m, _, merr := s.store.MaxOpLogIDTx(tx, item.ID)
					if merr != nil {
						return merr
					}
					maxID = m
					// Stamp the DURABLE op-log-id boundary (= pre-prune MAX+1) in
					// this same tx, so the collab-snapshot flush gate survives a
					// restart (residual #1's restore-boundary facet).
					if serr := s.store.StampRestoreBoundaryOpIDTx(tx, item.ID, m+1); serr != nil {
						return serr
					}
					return s.store.PruneItemOpLogTx(tx, item.ID)
				})
			if uerr != nil {
				return 0, 0, uerr
			}
			if u == nil {
				// Item vanished (concurrently deleted) — the tx committed nothing.
				// Fail so ForceRefreshRoom un-freezes without publishing a boundary
				// or reseeding; the handler surfaces it below.
				return 0, 0, errRestoreItemGone
			}
			if s.restoreAckFault != nil {
				if fe := s.restoreAckFault(); fe != nil {
					// TEST SEAM (BUG-2276 residual 1): the tx above committed DURABLY,
					// but return an error exactly as UpdateItemWithPreCheck would on a
					// lost ack — and do NOT set `updated`, so reconcile must recover the
					// restored item from the durable state.
					return 0, 0, fe
				}
			}
			updated = u
			// (pre-prune MAX for the stale-flush boundary, restored seq for the
			// content generation Join uses to force_refresh stale-seeded peers).
			return maxID, u.Seq, nil
		}, reconcile)
		if werr != nil {
			if pendingRefusal != nil {
				writeRestorePendingFlushError(w, itemRefOrSlug(*item), pendingRefusal)
				return
			}
			if errors.Is(werr, errRestoreItemGone) {
				writeError(w, http.StatusNotFound, "not_found", "Item not found")
				return
			}
			writeInternalError(w, werr)
			return
		}
	} else {
		// No collab configured (self-host build without the room manager): plain
		// direct write — no op-log, no live peers.
		u, uerr := s.store.UpdateItem(item.ID, input)
		if uerr != nil {
			writeInternalError(w, uerr)
			return
		}
		updated = u
	}
	if updated == nil {
		writeError(w, http.StatusNotFound, "not_found", "Item not found")
		return
	}

	// Emit event. Carry the post-update `seq` so SSE consumers
	// (PLAN-1343 / TASK-1358 — localIndex.classifySSEEvent) can
	// detect contiguity vs. gap rather than blindly falling back
	// to a generic /items-changes refetch.
	if s.events != nil {
		s.publishActivityEvent(events.Event{
			// Derived, not a literal. A raw string here is a
			// second source of SSE vocabulary — the exact drift the taxonomy's
			// mapping exists to end, and the harder kind to find because it
			// does not even reference the events package.
			Type:        sseItemUpdated,
			WorkspaceID: workspaceID,
			Collection:  item.CollectionSlug,
			ItemID:      item.ID,
			Title:       item.Title,
			Seq:         updated.Seq,
		})
	}

	// BUG-3230 U2: additive and omitempty, like a content update's. On the
	// Postgres lost-ack path the reconcile re-reads the row, and the count the
	// precheck captured still applies: it was taken inside the transaction that
	// landed.
	if prunedPendingEdits > 0 && updated.Warnings == nil {
		updated.Warnings = &models.ItemWriteWarnings{PrunedPendingEdits: prunedPendingEdits}
	}
	if demote.demoted {
		if updated.Warnings == nil {
			updated.Warnings = &models.ItemWriteWarnings{}
		}
		updated.Warnings.StartDemoted = true
		s.logActivityWithMeta(workspaceID, updated.ID, "updated", r, `{"changes":"start: run → offer"}`)
	}
	s.hydrateItemAppAttribution(updated) // SPEC-6 U9c

	writeJSON(w, http.StatusOK, updated)
}

// reconcileRestoreCommit re-reads an item after a version-restore commit reported
// an error, to determine whether the restore's transaction DURABLY landed anyway
// (a Postgres commit whose ack was lost at the connection boundary — BUG-2276
// residual 1). It is supplied to ForceRefreshRoom ONLY on Postgres; SQLite passes
// nil, keeping the unambiguous rollback-on-error behavior.
//
// A restore's defining durable effects, all written in ONE tx, are: items.content
// = the target version's content, items.last_restore_seq = the restore's new
// item.seq (strictly greater than the pre-restore seq), and
// items.restore_boundary_op_id = pre-prune MAX(op-log.id)+1. We read all three and
// require the two INDEPENDENT signals to AGREE:
//
//   - contentMatches: fresh items.content == the exact restored version content
//     (a restore sets content to an EXACT prior version).
//   - seqAdvanced:    items.last_restore_seq > baselineSeq (the pre-restore seq
//     captured UNDER the per-item lock, immediately before the tx). last_restore_seq
//     is written ONLY by restores, which are serialised under the collab per-item
//     lock, so during this reconcile it holds either the pre-restore value (rolled
//     back) or this restore's new seq (landed) — never a concurrent writer's. Gated
//     on baselineCaptured: if the tx failed before the precheck ran (nothing
//     mutated), the baseline is unknown, so seqAdvanced is forced false.
//
// Outcomes:
//   - Both true  → LANDED (recover Boundary = restore_boundary_op_id and Seq =
//     last_restore_seq so ForceRefreshRoom's success path publishes the same fences
//     it would have on a clean commit, and return the freshly-read item so the
//     caller can respond with it + emit the SSE event).
//   - Both false → DEFINITELY rolled back (un-freeze, the genuine-rollback path);
//     returns a nil item.
//   - Disagree, read error, or NOT-FOUND → ambiguous; return an error so
//     ForceRefreshRoom keeps the room frozen and plain-closes it (the safe degraded
//     mode). A not-found re-read is UNCERTAIN, NOT rolled-back: the restore may have
//     durably landed and a concurrent archive then soft-deleted the item — treating
//     that as rolled-back would un-freeze stale peers onto the archived item and let
//     them poison its op-log for a later unarchive (BUG-2276). Also covers the
//     rare restore-to-identical-content tx that ALSO ack-lost (contentMatches
//     coincidentally true while seqAdvanced is false): staying frozen is safe.
func (s *Server) reconcileRestoreCommit(itemID, targetContent string, baselineSeq int64, baselineCaptured bool) (collab.RestoreReconcileResult, *models.Item, error) {
	fresh, err := s.store.GetItem(itemID)
	if err != nil {
		return collab.RestoreReconcileResult{}, nil, fmt.Errorf("reconcile restore: read item: %w", err)
	}
	if fresh == nil {
		// NOT-FOUND is UNCERTAIN, not rolled-back (BUG-2276): a durable restore
		// could have landed and a concurrent archive then soft-deleted the item.
		// Return an error → ForceRefreshRoom stays frozen + plain-closes, so no stale
		// peer resumes onto the archived item's op-log.
		return collab.RestoreReconcileResult{}, nil, fmt.Errorf("reconcile restore: item %s not found on re-read (archived mid-restore?)", itemID)
	}
	lastRestoreSeq, lrOK, err := s.store.ItemLastRestoreSeq(itemID)
	if err != nil {
		return collab.RestoreReconcileResult{}, nil, fmt.Errorf("reconcile restore: read last_restore_seq: %w", err)
	}
	boundaryOpID, bOK, err := s.store.ItemRestoreBoundaryOpID(itemID)
	if err != nil {
		return collab.RestoreReconcileResult{}, nil, fmt.Errorf("reconcile restore: read restore_boundary_op_id: %w", err)
	}

	contentMatches := fresh.Content == targetContent
	seqAdvanced := baselineCaptured && lrOK && lastRestoreSeq > baselineSeq
	switch {
	case contentMatches && seqAdvanced && bOK:
		return collab.RestoreReconcileResult{Landed: true, Boundary: boundaryOpID, Seq: lastRestoreSeq}, fresh, nil
	case !contentMatches && !seqAdvanced:
		return collab.RestoreReconcileResult{Landed: false}, nil, nil
	default:
		return collab.RestoreReconcileResult{}, nil, fmt.Errorf(
			"reconcile restore: ambiguous outcome (contentMatches=%v seqAdvanced=%v boundaryStamped=%v baselineCaptured=%v)",
			contentMatches, seqAdvanced, bOK, baselineCaptured)
	}
}

// writeVersionUnreconstructable refuses a restore or diff of a version whose
// body the reverse-patch history could not rebuild (BUG-3815). A conflict
// with the stored history, not a server fault: retrying gives the same answer.
func writeVersionUnreconstructable(w http.ResponseWriter) {
	writeError(w, http.StatusConflict, "version_unreconstructable",
		"This version's content could not be rebuilt from the item's history, so it cannot be restored or compared.")
}
