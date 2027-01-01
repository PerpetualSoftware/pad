package server

// IDEA-1494 — Refuse to mark an item terminal while it still has
// non-terminal children. The guard fires server-side so it covers
// every interface (CLI, MCP, web UI) that hits handleUpdateItem.
//
// Trigger conditions (all must hold):
//  1. The PATCH supplies a fields update.
//  2. The new value for the parent collection's resolved done-field
//     key is in TerminalValuesForDoneField.
//  3. The CURRENT value is NOT already terminal. (no-op terminal →
//     terminal and terminal-to-terminal transitions bypass the guard —
//     only entering the terminal set is gated.) On a collection move
//     the current value is judged by the SOURCE collection's done field
//     and terminal set, because that is where it was written.
//  4. The parent item has at least one non-deleted child whose own
//     collection schema reports the child as non-terminal.
//
// The caller can override the guard with `--force` (CLI) / `force: true`
// (MCP body field). The override still records the status change.
//
// ── Visibility ─────────────────────────────────────
// The invariant itself is a DATA-INTEGRITY gate, not a visibility
// gate: we evaluate it against ALL children (so a caller with reduced
// visibility can't close a parent that has children they don't see).
// The 409 response payload, however, is sanitized — only children the
// caller is allowed to see appear in `details.open_children`. When
// hidden children contributed to the rejection (in part or in full)
// the payload carries a separate `hidden_blocker_count` so MCP-driven
// agents can distinguish:
//
//   - len(open_children)==0 + hidden_blocker_count==0 → would not have
//     rejected (no path here, but the shape is unambiguous);
//   - len(open_children)==N + hidden_blocker_count==0 → caller can see
//     every blocker;
//   - len(open_children)==N + hidden_blocker_count==M → caller sees N
//     blockers + M additional that they can't access; recovery requires
//     either coordination with someone who can or `--force` if their
//     role permits.
//
// ── Atomicity ──────────────────────────────────────
// The guard query runs INSIDE the same store transaction as the
// UPDATE, so a concurrent child insert / child status flip can't slip
// between the read and the write. See Store.UpdateItemWithPreCheck +
// Store.AcquireParentChildrenLocks for the locking shape.
//
// ── Response (HTTP 409 Conflict) ──────────────────────────────────────
//
//	{
//	  "error": {
//	    "code": "open_children",
//	    "message": "cannot mark TASK-5 completed: ...",
//	    "details": {
//	      "open_children": [
//	        {"ref":"TASK-7","title":"...","status":"open","collection_slug":"tasks"},
//	        ...
//	      ],
//	      "hidden_blocker_count": 0,
//	      "done_field": "status",
//	      "attempted_value": "completed"
//	    }
//	  }
//	}
//
// `details.open_children` is the canonical machine-readable list — the
// CLI renders the human message FROM the same list (plus the hidden
// count) so the two paths agree by construction.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/PerpetualSoftware/pad/internal/models"
	"github.com/PerpetualSoftware/pad/internal/store"
)

// errOpenChildrenGuard is the sentinel the precheck returns to the
// store layer when the guard fires. The handler unwraps it via
// errors.As to lift the structured details back out for the 409
// response. Using a typed sentinel (rather than a generic error)
// keeps the store/handler boundary clean — the store just sees "the
// precheck rejected" and rolls back the tx.
type openChildrenGuardError struct {
	details *openChildrenDetails
}

func (e *openChildrenGuardError) Error() string {
	return fmt.Sprintf("open-children guard: %d visible + %d hidden blocker(s)",
		len(e.details.OpenChildren), e.details.HiddenBlockerCount)
}

// itemRefOrSlug formats an item's issue ref (e.g. "TASK-5") when its
// collection prefix + item number are populated, falling back to its
// slug. Avoids pulling internal/cli into the server package for one
// helper.
func itemRefOrSlug(it models.Item) string {
	if it.CollectionPrefix != "" && it.ItemNumber != nil {
		return fmt.Sprintf("%s-%d", it.CollectionPrefix, *it.ItemNumber)
	}
	return it.Slug
}

// openChildEntry is the per-child payload returned in the structured
// error. Mirrors what `pad item list --parent X --status non-terminal`
// would surface so MCP-driven agents can self-recover (e.g. ship the
// children, then retry).
type openChildEntry struct {
	Ref            string `json:"ref"`
	Title          string `json:"title"`
	Status         string `json:"status"`
	CollectionSlug string `json:"collection_slug"`
}

// openChildrenDetails is the structured details payload returned in
// the 409 error body. `OpenChildren` is filtered for caller visibility;
// `HiddenBlockerCount` reports the number of additional blockers that
// would also need to clear (or be force-overridden) but that the
// caller can't see.
type openChildrenDetails struct {
	OpenChildren       []openChildEntry       `json:"open_children"`
	HiddenBlockerCount int                    `json:"hidden_blocker_count"`
	DoneField          string                 `json:"done_field"`
	AttemptedValue     string                 `json:"attempted_value"`
	ScheduleActive     *scheduleActiveDetails `json:"schedule_active,omitempty"`
}

// openChildrenGuardContext bundles the read-only inputs the precheck
// closure needs from the handler. Kept as a struct so the closure
// signature stays narrow.
type openChildrenGuardContext struct {
	r               *http.Request
	workspaceID     string
	itemID          string
	parentSchema    models.CollectionSchema
	parentSettings  models.CollectionSettings
	newFieldMap     map[string]any
	currentFieldsJS string
	// current is the schema and settings currentFieldsJS belongs to, when
	// they are not the parent ones: a move sets its source collection here.
	// nil = parentSchema and parentSettings.
	current *doneContext
	// visibility filters, all pre-computed once by the handler.
	visibleCollectionIDs []string // nil = unrestricted
	guestFullCollIDs     []string
	guestGrantedItemIDs  []string
}

// runOpenChildrenGuard executes the guard logic inside the
// store-layer transaction. Returns:
//
//   - (nil, nil) when the guard doesn't apply (no transition, no
//     children, or all children terminal) — the update should proceed.
//   - (details, nil) when the guard fires — the caller wraps these in
//     openChildrenGuardError so the store rolls back. `details` is
//     already sanitized for visibility.
//   - (nil, err) on infrastructure errors (DB read failed, etc.).
func (s *Server) runOpenChildrenGuard(tx *sql.Tx, ctx openChildrenGuardContext) (*openChildrenDetails, error) {
	doneKey, terminalValues := models.TerminalValuesForDoneField(ctx.parentSchema, ctx.parentSettings)

	// Trigger condition #1: the patch must set the resolved done-field
	// key to a terminal value.
	rawNew, ok := ctx.newFieldMap[doneKey]
	if !ok {
		return nil, nil
	}
	newStr, ok := rawNew.(string)
	if !ok || newStr == "" {
		return nil, nil
	}
	if !valueInSet(newStr, terminalValues) {
		return nil, nil
	}
	// Trigger condition #3: the current value must NOT already be
	// terminal. terminal → terminal and no-op terminal transitions
	// bypass. A moved item's current value belongs to the collection it is
	// leaving, whose done field and terminal values can both differ.
	currentKey, currentTerminals := doneKey, terminalValues
	if ctx.current != nil {
		currentKey, currentTerminals = models.TerminalValuesForDoneField(ctx.current.schema, ctx.current.settings)
	}
	currentVal := extractFieldString(ctx.currentFieldsJS, currentKey)
	if currentVal != "" && valueInSet(currentVal, currentTerminals) {
		return nil, nil
	}

	children, err := s.store.GetChildItemsTx(tx, ctx.itemID)
	if err != nil {
		return nil, fmt.Errorf("load children for open-children guard: %w", err)
	}
	if len(children) == 0 {
		return nil, nil
	}

	// Per-child done evaluation against the child's OWN collection.
	// Cache schema+settings per child collection. The collection rows
	// don't need to be read from the same tx — schemas don't mutate
	// in the kind of races this guard cares about.
	ctxCache := make(map[string]doneContext)
	// Initialize as empty (not nil) so the
	// hidden-only rejection path serializes `open_children: []`
	// rather than `null`. The contract documents this field as an
	// array; clients (CLI renderer, MCP agents) `range` over it
	// even when hidden_blocker_count > 0.
	open := []openChildEntry{}
	hidden := 0
	for i := range children {
		child := &children[i]
		dc, cached := ctxCache[child.CollectionID]
		if !cached {
			// Include soft-deleted collections so a
			// child still attached to a soft-deleted collection is
			// evaluated against its own done-field schema, not the
			// default-status fallback (which would false-block when
			// the collection's done-field is e.g. `resolution` with
			// custom terminal_options). Mirrors the inclusion rule
			// childrenDoneFiltersForParent uses (items.go ≈2165).
			// Through the guard's OWN transaction (BUG-2778): this runs
			// inside the item-update tx, and a pool read from here needs a
			// second connection while that tx holds the first.
			if coll, cerr := s.store.GetCollectionAnyStateTx(tx, child.CollectionID); cerr == nil && coll != nil {
				_ = models.UnmarshalItemFieldSchema([]byte(coll.Schema), &dc.schema)
				if coll.Settings != "" {
					_ = json.Unmarshal([]byte(coll.Settings), &dc.settings)
				}
			}
			ctxCache[child.CollectionID] = dc
		}
		// A child of a REFERENCE collection (PLAN-3535) never blocks: a doc
		// under a plan is not part of its work, whatever its status.
		if !models.CollectionTracksWork(dc.settings) {
			continue
		}
		// INVARIANT check uses ALL children. A restricted caller still
		// gets blocked by a non-terminal child they can't see — the
		// guard's purpose is data integrity, not visibility filtering.
		if isItemDone(child.Fields, child.CollectionID, map[string]doneContext{child.CollectionID: dc}) {
			continue
		}

		// Sanitize the response payload: surface only children this
		// caller has permission to see. Hidden blockers are counted
		// separately so the agent knows blocking state exists without
		// learning ref/title/status of items they can't access.
		if !s.openChildrenGuardChildVisible(ctx, child) {
			hidden++
			continue
		}
		childDoneKey, _ := models.TerminalValuesForDoneField(dc.schema, dc.settings)
		open = append(open, openChildEntry{
			Ref:            itemRefOrSlug(*child),
			Title:          child.Title,
			Status:         extractFieldString(child.Fields, childDoneKey),
			CollectionSlug: child.CollectionSlug,
		})
	}
	if len(open) == 0 && hidden == 0 {
		return nil, nil
	}
	return &openChildrenDetails{
		OpenChildren:       open,
		HiddenBlockerCount: hidden,
		DoneField:          doneKey,
		AttemptedValue:     newStr,
	}, nil
}

// openChildrenGuardChildVisible mirrors the visibility check used by
// the per-parent progress endpoint (handlers_items.go around
// `progVisIDs` / `isCollectionVisible` / `isItemVisibleToGuest`).
// Returns true when the caller is unrestricted or when the child
// passes both the collection-level and item-level guest filters.
func (s *Server) openChildrenGuardChildVisible(gctx openChildrenGuardContext, child *models.Item) bool {
	// Unrestricted (admin / owner / no grant filtering in play): nil
	// visibleCollectionIDs means "see everything." Matches the
	// progress handler's convention.
	if gctx.visibleCollectionIDs == nil {
		return true
	}
	if !isCollectionVisible(child.CollectionID, gctx.visibleCollectionIDs) {
		return false
	}
	return s.isItemVisibleToGuest(gctx.r, gctx.workspaceID, child, gctx.guestFullCollIDs, gctx.guestGrantedItemIDs)
}

// writeOpenChildrenError emits the 409 response with both a human
// message AND the structured details payload. `parentRef` is the
// already-formatted parent ref (e.g. "PLAN-12"); the message names the
// parent + child count and points at --force. The phrasing splits on
// whether any blockers are hidden so the human-readable line carries
// the same signal `hidden_blocker_count` does for machines.
func writeOpenChildrenError(w http.ResponseWriter, parentRef string, details *openChildrenDetails) {
	visible := len(details.OpenChildren)
	hidden := details.HiddenBlockerCount
	var msg string
	switch {
	case visible > 0 && hidden > 0:
		msg = fmt.Sprintf("cannot mark %s %s: %d open child(ren) still in a non-terminal state, plus %d additional you don't have access to. Pass --force to override.",
			parentRef, details.AttemptedValue, visible, hidden)
	case visible > 0:
		noun := "child"
		if visible != 1 {
			noun = "children"
		}
		msg = fmt.Sprintf("cannot mark %s %s: %d open %s still in a non-terminal state. Pass --force to override.",
			parentRef, details.AttemptedValue, visible, noun)
	default:
		// hidden > 0 only — the caller can't see any blocking children.
		noun := "child"
		if hidden != 1 {
			noun = "children"
		}
		msg = fmt.Sprintf("cannot mark %s %s: blocked by %d open %s you don't have access to. Pass --force to override (if your role permits).",
			parentRef, details.AttemptedValue, hidden, noun)
	}

	writeJSON(w, http.StatusConflict, map[string]any{
		"error": map[string]any{
			"code":    "open_children",
			"message": msg,
			"details": details,
		},
	})
}

// writeUpdateConflictError emits the pad-structured-error/v1 conflict
// envelope (HTTP 409, code "update_conflict") when an optimistic-concurrency
// update loses the race (TASK-2022). `ref` is the already-formatted item ref
// (e.g. "TASK-5"). The details carry both timestamps so a client can decide
// whether to re-read + retry or surface the collision to the user.
func writeUpdateConflictError(w http.ResponseWriter, ref string, conflict *store.UpdateConflictError) {
	// BUG-3037: when the SEQ token is the one that conflicted, the envelope
	// carries the seq pair INSTEAD of the timestamp pair. Echoing
	// `expected_updated_at: ""` next to a seq conflict would tell the caller
	// they sent a token they did not, and a client retrying on
	// `actual_updated_at` would re-send the weak token that cannot see the race
	// it just lost.
	if conflict.ExpectedSeq != nil {
		writeUpdateConflictSeqEnvelope(w, ref, conflict)
		return
	}
	writeUpdateConflictEnvelope(w, ref, conflict.ExpectedUpdatedAt, conflict.ActualUpdatedAt)
}

// writeUpdateConflictSeqEnvelope is the seq-token form of the same
// pad-structured-error/v1 `update_conflict` envelope (BUG-3037). Same status,
// same code, same message — only the two details keys differ, so a client that
// branches on `code` needs no change and one that reads the details learns
// which token to retry with.
//
// PLAN-3555: a refused CONTENT write gets a message that leads to re-read and
// merge, not to a blind resend (the resend would undo the change the caller
// missed), plus additive details: content_write, changed_at and
// changed_by_kind.
func writeUpdateConflictSeqEnvelope(w http.ResponseWriter, ref string, conflict *store.UpdateConflictError) {
	expectedSeq, actualSeq := *conflict.ExpectedSeq, conflict.ActualSeq
	details := map[string]any{
		"ref":           ref,
		"expected_seq":  expectedSeq,
		"conflict_type": "seq",
	}
	// actual_seq is what the caller retries WITH, so it is omitted rather than
	// guessed when the store could not report it.
	if actualSeq != nil {
		details["actual_seq"] = *actualSeq
	}
	message := fmt.Sprintf("%s was modified by another writer since you last read it; re-read and retry.", ref)
	if conflict.ContentWrite {
		details["content_write"] = true
		if !conflict.ActualUpdatedAt.IsZero() {
			details["changed_at"] = conflict.ActualUpdatedAt.UTC().Format(time.RFC3339)
		}
		if conflict.LastModifiedBy != "" {
			details["changed_by_kind"] = conflict.LastModifiedBy
		}
		message = contentConflictMessage(ref, expectedSeq, actualSeq)
	}
	writeJSON(w, http.StatusConflict, map[string]any{
		"error": map[string]any{
			"code":    "update_conflict",
			"message": message,
			"details": details,
		},
	})
}

// writeContentWriteUnguardedError emits the pad-structured-error/v1 envelope for
// an agent's content write that carried neither a version token nor replace
// (TASK-5221). 428: the request must be made conditional. The message has to be
// enough on its own, because a client that does not know the code shows only
// the text. It does not offer actual_seq to resend with: a token nobody read
// the body at guards nothing. The ChatGPT catalog gets its own text (TASK-5281):
// its update_item takes no replace, and there is no CLI there.
func writeContentWriteUnguardedError(w http.ResponseWriter, ref string, actualSeq int64, chatGPT bool) {
	msg := fmt.Sprintf("%s: this body write was refused and nothing was written, because it did not say which version of the item it was based on. "+
		"Read the item, apply your edit to the CURRENT body, and send that with expected_seq (CLI: --expected-seq) set to the seq you just read. "+
		"To overwrite the body on purpose, send replace true (CLI: --replace) instead.", ref)
	if chatGPT {
		msg = fmt.Sprintf("%s: this content change was refused and nothing was written, because it did not say which version of the item it was based on. "+
			"Read the item with get_item, apply your edit to the CURRENT content, and call update_item with expected_seq set to the seq you just read.", ref)
	}
	writeJSON(w, http.StatusPreconditionRequired, map[string]any{
		"error": map[string]any{
			"code":    "content_write_unguarded",
			"message": msg,
			"details": map[string]any{
				"ref":           ref,
				"content_write": true,
				"actual_seq":    actualSeq,
			},
		},
	})
}

// writeUpdateConflictEnvelope is the shared writer for the
// pad-structured-error/v1 update_conflict envelope. Both the item path
// (writeUpdateConflictError) and the collection path
// (writeCollectionUpdateConflictError, BUG-2265) emit the IDENTICAL wire shape
// through this helper so clients branch on one `code` + `details` contract
// regardless of which resource conflicted.
func writeUpdateConflictEnvelope(w http.ResponseWriter, ref, expectedUpdatedAt string, actualUpdatedAt time.Time) {
	writeJSON(w, http.StatusConflict, map[string]any{
		"error": map[string]any{
			"code": "update_conflict",
			"message": fmt.Sprintf(
				"%s was modified by another writer since you last read it; re-read and retry.",
				ref),
			"details": map[string]any{
				"ref": ref,
				// expected_updated_at is echoed verbatim (the exact string the
				// caller sent). actual_updated_at MUST use full RFC3339Nano
				// precision so a client can round-trip it back as the token on
				// retry: collection tokens are now sub-second (BUG-2265), and
				// truncating to whole seconds (time.RFC3339) would hand back a
				// token that never matches, 409-looping forever. Item tokens are
				// second-precision (zero nanoseconds), so RFC3339Nano emits no
				// fractional part for them — byte-identical to the old output,
				// and the item path parses/compares via time.Equal regardless.
				"expected_updated_at": expectedUpdatedAt,
				"actual_updated_at":   actualUpdatedAt.UTC().Format(time.RFC3339Nano),
			},
		},
	})
}

// contentNotAppliedRetryAfterSeconds is the Retry-After hint on a room_settling
// refusal. One second: the wait that preceded it already covered the measured
// anchoring window with an order of magnitude to spare, so a room still unsettled
// after it is waiting on something slower than replay — a slow network, a wedged
// conn, a store under load — and a sub-second retry would just re-refuse.
const contentNotAppliedRetryAfterSeconds = 1

// writeContentNotAppliedError emits the pad-structured-error/v1 envelope for the
// outcome the write-first-apply-second ordering creates (PLAN-2975 decision 2): the
// row write COMMITTED and the content did not reach the collaborative document.
//
// It is a 409 rather than a 200-with-a-warning, and that is the deliberate shape rather
// than a stylistic choice. The two failure modes are not symmetric: a client that
// ignores an advisory on a 200 believes the content landed and loses the information
// silently, while a client that meets a non-2xx retries — the fields it re-sends hit
// optimistic concurrency and converge, and the content it re-sends applies. The
// property being bought is that a response after which the content is not in the
// document is never readable as success.
//
// `landedFields` names what the row write did store, so the caller can tell that the
// non-content half of its PATCH is done and must not be re-sent blind.
// `actualUpdatedAt` is the post-write value: a content-only retry that echoes it back
// as expected_updated_at will not trip the OCC check on a timestamp this very request
// moved. `reason` carries the underlying apply failure so an operator can tell a
// timed-out applier from an evicted one.
//
// `contentOutcome` is the part a first draft of this got WRONG, and the reason it is
// a parameter rather than a constant false. An apply that
// TIMED OUT is not the same as one that never happened: ApplyExternalContent only
// returns ErrAllAppliersTimedOut after an applier_request has actually gone out on
// the wire, and the elected peer may have applied the markdown and persisted its ops
// while the ack was lost or merely late. Answering `content_landed: false` there
// states as fact something the server cannot know — the same overclaim the design
// avoids by leaving applier_ambiguous alone. So the envelope reports what the server
// can actually distinguish, and the discriminator already exists upstream:
// ErrNoActiveRoom / ErrNoApplierAvailable mean nothing ever reached a peer
// (anyWriteSucceeded == false), while ErrAllAppliersTimedOut means something did.
func writeContentNotAppliedError(w http.ResponseWriter, ref string, landedFields []string, actualUpdatedAt time.Time, contentOutcome, reason string) {
	if landedFields == nil {
		landedFields = []string{}
	}
	msg := fmt.Sprintf(
		"%s was updated, but its content could not be applied to the live collaborative document; retry the content on its own.",
		ref)
	details := map[string]any{
		"ref":           ref,
		"landed_fields": landedFields,
		// Full RFC3339Nano for the same reason writeUpdateConflictEnvelope uses it:
		// this value is meant to be round-tripped back as the caller's
		// expected_updated_at token.
		"actual_updated_at": actualUpdatedAt.UTC().Format(time.RFC3339Nano),
		"apply_reason":      reason,
		"content_outcome":   contentOutcome,
	}
	switch contentOutcome {
	case contentOutcomeNotApplied:
		details["content_landed"] = false
		if reason == applyReasonUnconfirmedEdits {
			// BUG-3542: an open editor refused, holding edits the server may not
			// have stored. Waiting lets them arrive; the re-read then shows them
			// (content_state), and a resend meets the ordinary pending-edits
			// ladder, so this advice converges.
			msg = fmt.Sprintf(
				"%s: an open editor has edits the server has not stored yet, so the content was not applied (other fields were). Wait a few seconds, re-read the item, and send the content again.",
				ref)
		}
	default: // contentOutcomeUnknown
		// content_landed is DELIBERATELY ABSENT rather than false: the request went
		// out and may have been applied, and a caller that reads
		// content_landed:false may take an action premised on the content being
		// gone. A blind resend does NOT converge either (BUG-3748): if another
		// write landed after this one applied, resending the same body rolls it
		// back. So the advice is re-read, then resend with that read's seq.
		msg = fmt.Sprintf(
			"%s was updated, but the outcome of applying its content to the live collaborative document is unknown. Re-read the item: if the content is not what you sent, send it again with expected_seq from that read, so a write that landed since is not overwritten.",
			ref)
	}
	writeJSON(w, http.StatusConflict, map[string]any{
		"error": map[string]any{
			"code":    "content_not_applied",
			"message": msg,
			"details": details,
		},
	})
}

// writeContentPendingFlushError answers the BUG-3133 refusal: a content write
// carrying a version token while the item's op-log holds unflushed
// collaborative edits. 409, but NOT update_conflict — re-reading returns the
// same row and the same seq, so a read-and-retry loop would spin. The message
// says what clears it: an open tab flushes within seconds; with no tab, opening
// the item, the override, or the server's own op-log recovery once the item's
// room has closed (TASK-2198 U4), which can fail or be turned off, so the
// message does not promise it.
//
// BUG-3244: when the item holds rows a schema rebuild set aside, the refusal
// covers every content write and the message must NOT offer opening the item,
// because no tab can restore those edits. Same code, so one client branch
// still handles both; details gain set_aside_rows.
func writeContentPendingFlushError(w http.ResponseWriter, ref string, e *store.ContentPendingFlushError, chatGPT bool) {
	var msg string
	switch {
	case chatGPT && e.SetAsideRows > 0:
		// TASK-3321 U1b: a chat user can do nothing with set-aside rows or
		// overwrite_pending_edits; tell them where to go.
		msg = fmt.Sprintf("%s has older unsaved edits that need attention in Pad before it can be changed here. Open it at app.getpad.dev.", ref)
	case chatGPT:
		// Recovery's two-minute dormancy (TASK-2198 U4) makes "a couple of
		// minutes" true once the tab closes; an open tab saves within seconds.
		msg = fmt.Sprintf("%s is being edited in Pad right now; its changes will save within a couple of minutes. Try again shortly.", ref)
	case e.SetAsideRows > 0:
		msg = fmt.Sprintf(
			"%s has edits from an earlier editor version that are not in its body, and opening the item will not restore them. "+
				"Read them with `pad item set-aside %s` if they matter, then resend with overwrite_pending_edits to replace the body and discard them.",
			ref, ref)
	default:
		msg = fmt.Sprintf(
			"%s has unflushed collaborative edits that are not in the body you read; its version token does not cover them. "+
				"Wait for the open editor to save them and re-read, or open the item in a browser if none is open, "+
				"or resend with overwrite_pending_edits to replace them.",
			ref)
	}
	writePendingFlushConflict(w, ref, msg, e)
}

// writeRestorePendingFlushError answers the BUG-3031 refusal: a version restore
// while the item's op-log holds unflushed collaborative edits. Same code and
// details as the BUG-3133 refusal, so one client branch handles both; the
// message differs because a restore carries no version token. It names the loss
// plainly: the undo point a restore leaves is built from the saved body, so
// those edits would be in no version afterwards. Set-aside rows (BUG-3244)
// branch the remedy for the same reason as above.
func writeRestorePendingFlushError(w http.ResponseWriter, ref string, e *store.ContentPendingFlushError) {
	var msg string
	if e.SetAsideRows > 0 {
		msg = fmt.Sprintf(
			"%s has edits from an earlier editor version that are not in its saved body, and opening the item will not restore them. "+
				"Restoring now would discard them, and no version would keep them. "+
				"Read them with `pad item set-aside %s` if they matter, then resend with overwrite_pending_edits to discard them.",
			ref, ref)
	} else {
		msg = fmt.Sprintf(
			"%s has unsaved edits from another editor session that are not in its saved body. "+
				"Restoring now would discard them, and no version would keep them. "+
				"Open the item in a browser to save them first, or resend with overwrite_pending_edits to discard them.",
			ref)
	}
	writePendingFlushConflict(w, ref, msg, e)
}

func writePendingFlushConflict(w http.ResponseWriter, ref, msg string, e *store.ContentPendingFlushError) {
	details := map[string]any{
		"ref":          ref,
		"pending_rows": e.PendingRows,
	}
	if e.SetAsideRows > 0 {
		details["set_aside_rows"] = e.SetAsideRows
	}
	writeJSON(w, http.StatusConflict, map[string]any{
		"error": map[string]any{
			"code":    "content_pending_flush",
			"message": msg,
			"details": details,
		},
	})
}

// contentOutcome values for writeContentNotAppliedError's details.
const (
	// contentOutcomeNotApplied — no applier_request ever reached a peer, or the
	// applier REFUSED a guarded request and applied nothing (BUG-3542), so the
	// content demonstrably did not land.
	contentOutcomeNotApplied = "not_applied"
	// contentOutcomeUnknown — a request went out and was not acked in time. The
	// peer may have applied it.
	contentOutcomeUnknown = "unknown"
	// contentOutcomeAppliedPendingFlush — the apply SUCCEEDED and the content went
	// to the collaborative document rather than to items.content: the applier
	// path's row write runs with Content nil, and the row is written only if and
	// when some later ?source=collab-snapshot write lands. In practice that is the
	// tab that applied the content, but the row does not care which caller sends
	// it, and nothing here guarantees one is ever sent — BUG-3000 carries the open
	// half — so nothing built on this value may state a duration.
	//
	// IT IS A STATEMENT ABOUT THIS WRITE, NOT A LIVE READING OF THE ROW. It says
	// this request did not put the content in items.content. It deliberately does
	// NOT claim the row is stale at the moment the response is read: a concurrent
	// flush can land between the apply and the response being built, or at any
	// point afterwards, and the server neither takes a lock across that window nor
	// re-reads to find out. Answering the row's current state would need a
	// synchronisation this path does not have and does not want — and the caller's
	// action is the same either way, which is to re-read rather than re-send.
	//
	// It is the only one of the three that rides on a 200 rather than on an error,
	// because it is the only one where nothing went wrong. It exists so the third
	// state has a NAME in the same vocabulary as the other two: applied to the
	// document, not applied, or in the document and not yet in the row (BUG-2995).
	contentOutcomeAppliedPendingFlush = models.ContentOutcomeAppliedPendingFlush

	// applyReasonUnconfirmedEdits is content_not_applied's details.apply_reason
	// when an open editor refused a guarded apply (BUG-3542). A stable token,
	// unlike the free-text reasons the other arms carry.
	applyReasonUnconfirmedEdits = "unconfirmed_edits"
)

// writeRoomSettlingError emits the pad-structured-error/v1 envelope for a room that
// is neither settled enough to elect an applier nor empty enough to write directly
// (PLAN-2975 decision 2, standoff clause).
//
// That state is real and is not a race the server can resolve by trying harder:
// PruneAndApply blocks on any conn with canWrite, while election additionally
// requires the conn to be unfrozen and past its replay. A room whose only writer has
// joined but not finished replaying satisfies the first and fails the second, so the
// direct path refuses and the applier path has nobody to elect. Only the conn
// anchoring resolves it, which this request does not control.
//
// The predecessor behaviour was to give up after three attempts and write
// items.content directly past that live peer — a write the peer's next flush
// overwrites. A refusal the caller can retry is strictly better than a write that is
// silently lost, which is why this refusal replaces it on the applier route. NOTHING
// has been written when this fires: PruneAndApply returns before it calls applyFn.
func writeRoomSettlingError(w http.ResponseWriter, ref string) {
	w.Header().Set("Retry-After", strconv.Itoa(contentNotAppliedRetryAfterSeconds))
	writeJSON(w, http.StatusConflict, map[string]any{
		"error": map[string]any{
			"code": "room_settling",
			"message": fmt.Sprintf(
				"%s has a collaborator connecting right now; nothing was changed. Retry in a moment.",
				ref),
			"details": map[string]any{
				"ref":                 ref,
				"retry_after_seconds": contentNotAppliedRetryAfterSeconds,
			},
		},
	})
}

// asUpdateConflictError reports whether err is (or wraps) a
// store.UpdateConflictError and returns it. Handlers use it to branch the
// generic upstream-error path into the structured 409 above.
func asUpdateConflictError(err error) (*store.UpdateConflictError, bool) {
	var conflict *store.UpdateConflictError
	if errors.As(err, &conflict) {
		return conflict, true
	}
	return nil, false
}

// asOpenChildrenGuardError unwraps a store-layer error that may carry
// an openChildrenGuardError sentinel. Returns the sanitized details
// and true when the error is the guard rejecting the precheck; nil +
// false for any other error (the handler returns those via the
// generic upstream-error path).
func asOpenChildrenGuardError(err error) (*openChildrenDetails, bool) {
	var sentinel *openChildrenGuardError
	if errors.As(err, &sentinel) {
		return sentinel.details, true
	}
	return nil, false
}

// valueInSet does a case-insensitive membership check.
func valueInSet(v string, set []string) bool {
	low := strings.ToLower(strings.TrimSpace(v))
	for _, s := range set {
		if strings.ToLower(s) == low {
			return true
		}
	}
	return false
}

// extractFieldString reads a top-level scalar string from a JSON-encoded
// fields map. Returns "" when the JSON is empty, malformed, the key is
// missing, or the value isn't a string.
func extractFieldString(fieldsJSON, key string) string {
	if fieldsJSON == "" || fieldsJSON == "{}" {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(fieldsJSON), &m); err != nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

// contentConflictMessage is the update_conflict message for a refused body
// write (PLAN-3555). It names both seqs, says why resending is wrong, and
// gives the merge loop.
func contentConflictMessage(ref string, expectedSeq int64, actualSeq *int64) string {
	if actualSeq == nil {
		return fmt.Sprintf("%s changed since you read it (seq %d). Do not resend your body: it would undo that change. "+
			"Re-read the item, apply your change to the CURRENT body, and send that with the seq you just read.", ref, expectedSeq)
	}
	return fmt.Sprintf("%s changed since you read it (seq %d → %d). Do not resend your body: it would undo that change. "+
		"Re-read the item, apply your change to the CURRENT body, and send that with expected_seq %d.", ref, expectedSeq, *actualSeq, *actualSeq)
}
