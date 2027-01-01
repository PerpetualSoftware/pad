package collab

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

// Designated-applier protocol (TASK-1257).
//
// The dumb-relay design keeps Y.Doc semantics in the browser. When a
// CLI / API / MCP caller updates an item's content while a co-edit
// session is active, the server can't write items.content directly —
// the connected browser tabs would overwrite it on the next 5s flush
// using their (now stale) Y.Doc state.
//
// The fix is to nominate one connected tab as the "designated
// applier". The server sends it a JSON control message with the new
// markdown; the browser does editor.commands.setContent(markdown),
// which the y-tiptap binding translates into Y.Doc updates that
// propagate via the regular sync path. Once the applier acks, every
// peer is on the new state.
//
// Election: longest-connected wins. Stable choice (the longest
// connection has the most authoritative cumulative Y.Doc state) and
// minimal flicker — newer tabs probably don't have the full history
// yet on a fresh reconnect.
//
// Failure: if the request could not be written to the chosen applier,
// retry with the next-longest-connected client (applierRetryTimeout).
// If it WAS written and no ack arrives within the timeout, the outcome
// is unknown and nothing is re-sent (BUG-3586 for patches, BUG-3748 for
// markdown): the peer may have applied it, and a re-sent body would
// roll back any write that landed in between. If no write reached a
// peer, the caller falls back to a direct items.content write.

const (
	// applierMaxAttempts caps the retry loop. A retry happens only when
	// the request could not be written to the chosen tab (a tab that
	// disconnected mid-flow); a request that was written and timed out
	// is not re-sent (BUG-3748).
	applierMaxAttempts = 2

	// controlMessageType values. The browser (TASK-1263) writes a
	// matching applier_ack on completion; any other type the server
	// might add later goes through the same TextMessage envelope.
	ControlMessageApplierRequest = "applier_request"
	ControlMessageApplierAck     = "applier_ack"

	// ControlMessageApplierApplyStart opens the durable persistence bracket for a
	// designated-applier round-trip (BUG-2276 residual 2). The client sends it
	// IMMEDIATELY before setContent (synchronously, no keystroke can interleave), so
	// the server-captured baseline scopes the bracket to exactly the setContent
	// frame — letting the server tell, from durable op-log state, whether that frame
	// persisted or was dropped by a concurrent version-restore freeze. Carries only
	// request_id. Older clients that never send it fall back to a safe "retry on
	// restore" posture (finalization treats an un-bracketed round-trip as
	// not-persisted). See restore_coord.go.
	ControlMessageApplierApplyStart = "applier_apply_start"

	// ControlMessageApplierRefuse is the applier's answer, INSTEAD of
	// applier_apply_start, to a GUARDED applier_request it will not apply
	// (BUG-3542): its tab holds local edits the server may not have stored yet
	// (unsent, or sent past its last barrier_ack, BUG-3523), and applying the
	// request's setContent would replace them. Carries request_id and reason.
	// Only a server that sends `guarded` ever receives one.
	ControlMessageApplierRefuse = "applier_refuse"

	// ControlMessageOpLogCursor advertises the highest item_yjs_updates.id
	// the receiving peer should now consider applied. Sent by the server:
	//   - immediately after a fresh peer's replay completes (cursor =
	//     highest replayed id, or current MAX if no rows existed),
	//   - after every successful AppendYjsUpdate (cursor = the new id),
	//     so each peer's persisted-state knowledge stays current without
	//     a polling round-trip.
	// Clients persist the value per-tab in sessionStorage and announce
	// it on reconnect via `?since=<id>`. Per TASK-1319.
	ControlMessageOpLogCursor = "op_log_cursor"

	// ControlMessageForceRefresh tells the client to discard its local
	// Y.Doc, recreate an empty one, and rely on the lazy-seed path
	// (TASK-1261) to re-encode items.content into ops. Sent when a
	// reconnecting client's `?since=<id>` is below MIN(item_yjs_updates.id)
	// — the rows it expected to replay have been pruned (op-log GC,
	// schema-rebuild, or PruneAndApply), and replaying from the new
	// MIN would be a corrupt patch on a stale Y.Doc state. The server
	// closes the WebSocket immediately after sending the frame; the
	// client is expected to surface a toast and reconnect with
	// `?since=0`. Per TASK-1319.
	ControlMessageForceRefresh = "force_refresh"

	// ControlMessageSeedGrant makes the receiving connection the room's
	// SEEDER (BUG-3240): the one peer allowed to run the lazy seed
	// (TASK-1261) if its Y.Doc is still empty. The initial op_log_cursor
	// frame carries the grant as `seed: true`; this frame re-issues it to
	// a live peer when the seeder leaves. It is published through the bus,
	// so it reaches that peer AFTER every op the departed seeder sent.
	ControlMessageSeedGrant = "seed_grant"

	// ControlMessageSyncSafetyNet is sent BY a client whose connection
	// never delivered the post-replay op_log_cursor frame within its
	// safety-net window (BUG-3240). It should never happen; the server
	// logs it so a missing marker is visible.
	ControlMessageSyncSafetyNet = "sync_safety_net"

	// ControlMessageBarrier is sent BY a client after a burst of local
	// updates, carrying a counter N that rises with each barrier
	// (BUG-3523). The server handles it in readLoop order, so every sync
	// frame the conn sent before it has been through persistSyncFrames,
	// and answers ControlMessageBarrierAck with the same N and OK: false
	// when an op-log append on this conn failed since the previous
	// barrier. An OK ack tells the client nothing it sent before the
	// barrier can be missing from the op-log, so a reconnect owes no
	// full-state catch-up for it.
	//
	// While the server cannot re-check the conn's access it drops the
	// conn's sync frames and holds the answer (BUG-5364). It holds it too
	// while the conn is read-only and has had frames dropped (BUG-5524).
	// The latest N is answered once neither applies, OK: false if frames
	// were dropped; a conn that stays read-only is never answered.
	ControlMessageBarrier    = "barrier"
	ControlMessageBarrierAck = "barrier_ack"
)

// applierFirstTimeoutVar / applierRetryTimeoutVar are vars (rather
// than consts) so test helpers can shrink them to a few hundred ms.
// Production code reads them via applierFirstTimeout / applierRetryTimeout
// helpers below, which keep the const-style call sites stable.
var (
	// applierFirstTimeoutVar is the first-attempt budget. Generous
	// so a tab that just regained focus has time to apply + ack.
	applierFirstTimeoutVar = 30 * time.Second

	// applierRetryTimeoutVar is shorter — by retry time we already
	// know the room has at least one slow / stale client; don't
	// double-pay the wait.
	applierRetryTimeoutVar = 15 * time.Second
)

func applierFirstTimeout() time.Duration { return applierFirstTimeoutVar }
func applierRetryTimeout() time.Duration { return applierRetryTimeoutVar }

// ControlMessage is the JSON envelope the server and the browser
// exchange over WebSocket TextMessage frames. Y-protocol traffic
// stays on BinaryMessage so the discriminator at the read-loop level
// is the message type itself, not a payload byte.
type ControlMessage struct {
	Type      string `json:"type"`
	RequestID string `json:"request_id,omitempty"`

	// Markdown carries the new item content for a whole-body applier_request.
	// A pointer, so an empty body is sent as "" rather than dropped: the tab
	// ignores a request without it. Nil (omitted) on a patch and on every
	// other frame.
	Markdown *string `json:"markdown,omitempty"`

	// Guarded marks an applier_request the tab must REFUSE (applier_refuse)
	// rather than apply while it holds unconfirmed local edits (BUG-3542). Set
	// for every external content write except one sent with
	// overwrite_pending_edits (tokenless writes are guarded
	// too). Omitted otherwise, so an older tab sees the frame it always saw and
	// applies as before.
	Guarded bool `json:"guarded,omitempty"`

	// Reason accompanies applier_refuse ("unconfirmed_edits"; for a patch,
	// "anchor_missing", "anchor_ambiguous", "unstable_roundtrip",
	// "parse_refused" or "already_applied").
	Reason string `json:"reason,omitempty"`

	// PLAN-3578 step 2. Edits carries a content-anchored patch on an
	// applier_request ([{old, new, line_hint?}]) INSTEAD of Markdown, with
	// its PatchID; only a patch-capable conn is ever sent one. On the
	// applier_ack of a patch, Before and After are the canonical bodies the
	// tab applied it to and produced, so the server can answer with the diff.
	// On a patch's applier_refuse, Edit, Lines and Line locate the refusal.
	// All omitted on every other frame.
	Edits   json.RawMessage `json:"edits,omitempty"`
	PatchID string          `json:"patch_id,omitempty"`
	Before  *string         `json:"before,omitempty"`
	After   *string         `json:"after,omitempty"`
	Edit    *int            `json:"edit,omitempty"`
	Lines   []int           `json:"lines,omitempty"`
	Line    int             `json:"line,omitempty"`

	// ExpiresAtMillis is the Unix-millis timestamp after which the
	// browser MUST drop a queued applier_request without applying.
	// Set by the server on every applier_request to "now +
	// applierFirstTimeout"; closes the late-apply hazard where a
	// backgrounded tab eventually wakes up and overwrites newer
	// edits with stale markdown after the server has already
	// retried with a different applier (or fallen back). Client
	// enforcement lives in TASK-1263. Omitted on applier_ack.
	ExpiresAtMillis int64 `json:"expires_at_millis,omitempty"`

	// OpLogID carries the highest item_yjs_updates.id the receiving
	// peer should treat as applied. Set on op_log_cursor frames
	// (TASK-1319). NO omitempty: a legitimate cursor of 0 (empty
	// op-log session) would otherwise serialize as
	// `{"type":"op_log_cursor"}` and the client's strict-type
	// validation would drop it as 'missing op_log_id', leaving
	// the session unanchored (TASK-1319).
	// applier_request / applier_ack frames don't read this field;
	// the trailing `,"op_log_id":0` they carry is ignored by the
	// client's discriminated dispatch.
	OpLogID int64 `json:"op_log_id"`

	// Seed is set on the INITIAL op_log_cursor frame of the connection
	// the room elects as its seeder (BUG-3240). Omitted otherwise, so an
	// older client sees the frame it always saw.
	Seed bool `json:"seed,omitempty"`

	// N and OK belong to barrier / barrier_ack (BUG-3523). Omitted on
	// every other frame, so those keep the bytes they always had.
	N  int64 `json:"n,omitempty"`
	OK *bool `json:"ok,omitempty"`
}

// pendingApplierAck tracks one in-flight designated-applier round-trip. The applier
// flow waits on resultCh for the DURABLE outcome — true = the applier's setContent
// landed (success), false = it did not (retry). The outcome is delivered exactly
// once, by whichever of the ack path (resolveApplierAck) or a concurrent restore's
// finalization (freezeAndFinalizePending) reaches it first; `delivered` guards the
// double-send. expectedConn lets the server reject acks/brackets from other peers
// (defence in depth). The bracket baselines are captured at request-send and
// refined at apply_start (BUG-2276 residual 2).
// applierOutcome is the DURABLE resolution of an applier round-trip (BUG-2276
// residual 2). It is derived from op-log state, never a timer.
type applierOutcome int

const (
	// applierPersisted — the applier's setContent durably landed (or was a no-op-diff
	// on already-current content). Success; never re-applied.
	applierPersisted applierOutcome = iota
	// applierNotPersisted — the setContent DID NOT land (dropped by a freeze, or its
	// frame is still in flight and will now be dropped). Safe to re-apply after the
	// restore resolves — nothing landed to clobber.
	applierNotPersisted
	// applierAmbiguous — a legacy (non-bracket-capable) round-trip caught by a freeze:
	// its setContent MIGHT have persisted, but without the apply_start bracket the
	// server can't confirm. FAIL-SAFE: the external write is NOT re-applied (that
	// could clobber peer edits) — it is returned as retryable via ErrApplierAmbiguous.
	applierAmbiguous
	// applierRefused — the applier REFUSED a guarded request (applier_refuse,
	// BUG-3542): its tab holds edits the server may not have stored, and it
	// applied nothing. Not retried on another applier: the refusal is about the
	// document's live state, not about this connection.
	applierRefused
	// applierNotDurable — an op-log append failed inside the bracket (BUG-3749).
	// The frame was broadcast, so the tabs hold the content, but the op-log does
	// not, and only the barrier repair (the tab re-sending) can store it. Not
	// success, and not re-applied: a re-apply diffs against a document that
	// already holds the content, sends nothing, and would then read as stored.
	applierNotDurable
)

type pendingApplierAck struct {
	expectedConn *websocket.Conn
	resultCh     chan applierOutcome

	// startPersistedOpID / startFrozenDropSeq are the applier conn's durable
	// high-water + frozen-drop count at the START of the apply bracket. Seeded at
	// request-send (registerPendingAck) and refined at apply_start so the bracket
	// scopes to exactly the setContent frame.
	startPersistedOpID int64
	startFrozenDropSeq int64
	// startAppendFailSeq is the conn's append-failure count at the same
	// baseline (BUG-3749).
	startAppendFailSeq int64
	// applyStarted is set when apply_start was received.
	applyStarted bool
	// delivered guards resultCh against a double send (ack vs finalization race).
	delivered bool

	// patch is the round-trip's patch result, recorded from the applier's ack
	// or refusal before the outcome is delivered (PLAN-3578 step 2). Nil for
	// a markdown round-trip.
	patchAck     *PatchAck
	patchRefusal *PatchRefusedError
}

// PatchAck is what a tab reports after applying a patch: the canonical body
// it applied the edits to, and the one they produced.
type PatchAck struct {
	Before string
	After  string
}

// PatchRefusedError is a patch the applier tab refused (PLAN-3578 step 2):
// this request applied nothing. Reason is the tab's ("anchor_missing",
// "anchor_ambiguous", "unstable_roundtrip", "parse_refused",
// "already_applied"); Edit, Lines and Line locate it. With "already_applied"
// the document does hold the patch: this tab applied it on an earlier send and
// no longer has its before/after bodies.
type PatchRefusedError struct {
	Reason string
	Edit   *int
	Lines  []int
	Line   int
}

func (e *PatchRefusedError) Error() string {
	return "collab: the open editor refused the patch: " + e.Reason
}

// ErrPatchAckMissing: a patch round-trip resolved as applied but the tab sent
// no before/after. A tab that claims patch support always sends both, so this
// is a client defect, reported rather than answered with an empty diff.
var ErrPatchAckMissing = errors.New("collab: the applier acknowledged a patch without its before/after bodies")

// recordPatchAck stores a patch ack's bodies on its pending entry, from the
// expected conn only, before resolveApplierAck delivers the outcome.
func (r *Room) recordPatchAck(ctl ControlMessage, rc *roomConn) {
	if ctl.Before == nil || ctl.After == nil {
		return
	}
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	if p, ok := r.pendingAcks[ctl.RequestID]; ok && p.expectedConn == rc.conn && !p.delivered {
		p.patchAck = &PatchAck{Before: *ctl.Before, After: *ctl.After}
	}
}

// recordPatchRefusal stores a patch refusal's reason on its pending entry.
func (r *Room) recordPatchRefusal(ctl ControlMessage, rc *roomConn) {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	if p, ok := r.pendingAcks[ctl.RequestID]; ok && p.expectedConn == rc.conn && !p.delivered && !p.applyStarted {
		p.patchRefusal = &PatchRefusedError{Reason: ctl.Reason, Edit: ctl.Edit, Lines: ctl.Lines, Line: ctl.Line}
	}
}

// takePatchResult reads a round-trip's recorded patch result.
func (r *Room) takePatchResult(requestID string) (*PatchAck, *PatchRefusedError) {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	if p, ok := r.pendingAcks[requestID]; ok {
		return p.patchAck, p.patchRefusal
	}
	return nil, nil
}

// PatchOutcomeUnknownError: a patch reached an applier connection that never
// confirmed it (BUG-3586: it is not re-sent elsewhere). It IS
// ErrAllAppliersTimedOut for callers that only branch on that; ConnID names
// the connection, the only one that may resolve it (TASK-3585: its tab
// remembers the patches it applied and re-acks one it is sent again, or
// refuses it as "already_applied" once its bodies are gone).
type PatchOutcomeUnknownError struct {
	ConnID string
}

func (e *PatchOutcomeUnknownError) Error() string {
	return ErrAllAppliersTimedOut.Error() + " (patch outcome unknown on connection " + e.ConnID + ")"
}

func (e *PatchOutcomeUnknownError) Unwrap() error { return ErrAllAppliersTimedOut }

// ApplyExternalPatchOn re-sends a patch, with the SAME patch id, to exactly
// the connection that received it before (TASK-3585). No other tab is ever
// elected for it: a tab that never saw it would re-plan the edits, and an
// insert-shaped edit keeps its anchor. With that connection gone it returns
// ErrNoApplierAvailable.
func (m *RoomManager) ApplyExternalPatchOn(itemID, patchID string, edits json.RawMessage, connID string) (*PatchAck, error) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, ErrManagerClosed()
	}
	room := m.rooms[itemID]
	m.mu.Unlock()
	if room == nil {
		return nil, ErrNoApplierAvailable
	}
	return m.applyExternal(room, itemID, applierPayload{edits: edits, patchID: patchID, onlyConn: connID}, false)
}

// applierPayload is what one election sends: markdown, or a patch.
type applierPayload struct {
	markdown string
	edits    json.RawMessage
	patchID  string
	// onlyConn restricts the election to one connection (TASK-3585's retry).
	onlyConn string
	// beforeSend, when set, runs before each send with the reference of the
	// connection about to receive it (BUG-5408). Its error stops the send and
	// is returned as is.
	beforeSend func(connID string) error
}

func (p applierPayload) isPatch() bool { return p.patchID != "" }

// deliver sends the round-trip's durable outcome exactly once. MUST be called with
// r.pendingMu held.
func (p *pendingApplierAck) deliver(o applierOutcome) {
	if p.delivered {
		return
	}
	p.delivered = true
	select {
	case p.resultCh <- o:
	default:
	}
}

// Sentinel errors for ApplyExternalContent. Callers (the items PATCH
// handler) translate these to the appropriate fall-back action.
var (
	// ErrNoActiveRoom — no Room exists for this itemID. The caller
	// should write items.content directly.
	ErrNoActiveRoom = errors.New("collab: no active room for item")

	// ErrNoApplierAvailable — a Room exists but has no live conns
	// to nominate (e.g. mid-grace-TTL window). Caller falls back to
	// direct write.
	ErrNoApplierAvailable = errors.New("collab: no live conn available to apply")

	// ErrAllAppliersTimedOut — an applier_request REACHED a peer and the
	// round-trip was never confirmed. The usual cause is what the name says
	// (every attempt timed out without an ack); since PLAN-2975 it also covers
	// a restore storm that exhausted its re-elections after sending, which is
	// not a timeout but has the identical meaning to a caller: bytes went out
	// and the outcome is unknown.
	//
	// That "bytes went out" is the load-bearing half, and two callers depend on
	// it rather than on the timeout wording. The op-log prune deliberately does
	// NOT fire here (a peer may hold a Y.Doc derived from the log), and the
	// items PATCH handler reports the content outcome as UNKNOWN rather than
	// not-applied, because the peer may have applied the markdown with its ack
	// lost or late. ErrNoApplierAvailable is the sentinel that means nothing
	// reached a peer; keep the two distinct when adding a return path.
	ErrAllAppliersTimedOut = errors.New("collab: all designated appliers timed out")

	// ErrApplierAmbiguous — a legacy (non-bracket-capable) applier round-trip was
	// caught by a concurrent version restore and cannot be confirmed persisted
	// (BUG-2276 residual 2, mixed-deploy window). The caller MUST NOT fall back to
	// a direct write / re-apply (either could clobber); instead it returns a RETRYABLE
	// error to the external-write caller so the write is retried once clients converge.
	ErrApplierAmbiguous = errors.New("collab: applier outcome ambiguous (legacy conn during restore); retry")

	// ErrApplierNotDurable — the applier applied the content and the open tabs
	// hold it, but an op-log append in its apply bracket failed, so it is not
	// stored (BUG-3749). Not re-applied (the document already holds it). The
	// outcome is unknown to the caller: the tab's barrier repair may store it
	// later, or every copy may be lost first.
	ErrApplierNotDurable = errors.New("collab: applier content reached the open tabs but its op-log append failed")

	// ErrApplierRefusedUnconfirmed — the applier refused a guarded request
	// because its tab holds local edits the server may not have stored yet
	// (BUG-3542). Nothing was applied. The caller answers 409 content_not_applied
	// with apply_reason "unconfirmed_edits": wait, re-read, retry.
	ErrApplierRefusedUnconfirmed = errors.New("collab: an open editor has edits the server has not stored yet; content not applied")
)

// ApplyExternalContent routes an external content update through a
// designated applier when an active room exists. Returns nil on
// success; one of the sentinel errors above otherwise so the
// caller can decide whether to fall back to a direct write.
//
// The function blocks until the round-trip resolves OR all attempts time out — the
// PATCH handler stays open during this window and the caller sees the final outcome
// on return.
//
// A concurrent version restore (ForceRefreshRoom) is coordinated via the per-room
// restore gate + durable persistence correlation (BUG-2276 residual 2, see
// restore_coord.go): a NEW round-trip waits out an in-progress restore before
// electing; an IN-FLIGHT round-trip is finalized by the restore's freeze from
// durable op-log state (success iff its setContent frame durably landed). When a
// restore supersedes a round-trip, the election restarts once the restore RESOLVES —
// on rollback against the unfrozen room, on commit against the force-closed room. The
// outer loop caps those restarts.
func (m *RoomManager) ApplyExternalContent(itemID string, markdown string) error {
	return m.ApplyExternalContentGuarded(itemID, markdown, false)
}

// ApplyExternalContentGuarded is ApplyExternalContent with the request marked
// `guarded` (BUG-3542): a tab that holds unconfirmed local edits refuses it
// (ErrApplierRefusedUnconfirmed) instead of replacing them.
func (m *RoomManager) ApplyExternalContentGuarded(itemID string, markdown string, guarded bool) error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return ErrManagerClosed()
	}
	room := m.rooms[itemID]
	m.mu.Unlock()

	if room == nil {
		return ErrNoActiveRoom
	}

	// sentAny is tracked ACROSS restarts, not just within one election, because the
	// sentinel this function ends on is read by callers as a claim about whether the
	// markdown ever reached a peer (PLAN-2975: content_not_applied says so on the
	// wire). electAndApply tracks it per election and a superseded election discards
	// it, so without this the restore-storm return below would answer "no applier was
	// available" — i.e. nothing was sent — after up to applierMaxRestartsAfterRestore
	// elections that may each have put an applier_request on the wire.
	_, err := m.applyExternal(room, itemID, applierPayload{markdown: markdown}, guarded)
	return err
}

// ApplyExternalPatch routes a content-anchored patch (PLAN-3578 step 2)
// through a designated applier, which applies it to its live document as a
// narrowed replace. Only patch-capable conns are elected; with none it
// returns ErrNoApplierAvailable. A refusal comes back as *PatchRefusedError;
// a success carries the tab's before/after bodies. Never guarded: a patch
// merges with the tab's own unsent typing instead of replacing it.
//
// beforeSend, when not nil, is called with the elected connection's reference
// before the patch goes to it, so the caller can record the send first
// (BUG-5408). It runs once per send, and there can be more than one: after a
// failed write, or after a version restore superseded the first. On its error
// nothing is sent and that error is returned.
func (m *RoomManager) ApplyExternalPatch(itemID, patchID string, edits json.RawMessage, beforeSend func(connID string) error) (*PatchAck, error) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, ErrManagerClosed()
	}
	room := m.rooms[itemID]
	m.mu.Unlock()
	if room == nil {
		return nil, ErrNoActiveRoom
	}
	return m.applyExternal(room, itemID, applierPayload{edits: edits, patchID: patchID, beforeSend: beforeSend}, false)
}

// applyExternal is the restart loop shared by the markdown and patch forms.
func (m *RoomManager) applyExternal(room *Room, itemID string, payload applierPayload, guarded bool) (*PatchAck, error) {
	var sentAny bool
	for restart := 0; restart < applierMaxRestartsAfterRestore; restart++ {
		ack, err, superseded, sent := m.electAndApply(room, itemID, payload, guarded)
		sentAny = sentAny || sent
		if !superseded {
			return ack, err
		}
		// A version restore superseded this election and has now resolved
		// (electAndApply already waited it out). Re-elect from scratch: a fresh
		// request_id + tried set against the post-restore room.
	}
	// Restore storm: fall back to a direct write rather than spin. Which sentinel is
	// not cosmetic — ErrNoApplierAvailable asserts nothing reached a peer, and after
	// a storm in which a request DID go out that assertion is false.
	if sentAny {
		return nil, ErrAllAppliersTimedOut
	}
	return nil, ErrNoApplierAvailable
}

// HasElectableApplier reports whether an external content update for itemID would,
// at this instant, route through a designated applier rather than fall back to a
// direct items.content write. It is a HINT for ordering a caller's row write ahead
// of the apply (PLAN-2975 decision 1) — never a lock, a reservation, or a promise.
//
// It mutates nothing: no admission is taken (enterApplierGate / finishAdmission are
// deliberately NOT involved), no pending-ack entry is registered, no election is
// recorded. A concurrent ApplyExternalContent is neither blocked by nor visible to
// it. Lock discipline: m.mu, then restoreMu, then room.mu, each released before the
// next is taken, so restoreMu stays a leaf and the itemLock -> appendMu -> room.mu
// order is untouched.
//
// WHAT IT ANSWERS vs WHAT A CALLER USUALLY WANTS. It answers "is at least one conn
// electable right now". It does not answer "the apply will succeed", and cannot:
// after a true, ApplyExternalContent can still return ErrNoApplierAvailable (the last
// candidate's write fails and it is evicted), ErrAllAppliersTimedOut, or
// ErrApplierAmbiguous. A caller that reorders on a true owes an honest answer for
// each of those (PLAN-2975 decision 2).
//
// THE ERROR DIRECTION IS ASYMMETRIC AND DELIBERATE. A false negative is the defect
// this exists to prevent: it sends a caller back to apply-then-write, which is
// BUG-2840 half A verbatim — content in the live Y.Doc, then a refused row write. A
// false positive costs the caller an honest partial answer instead (PLAN-2975
// decision 2), which is why every judgement call here resolves toward true.
//
// That asymmetry is a statement about THIS function's answer, not a guarantee about
// everything downstream of it. When this comment was written the caller's fallback
// could itself write content past live peers — a three-try give-up that fell through
// to a plain direct write while a live writer held a Y.Doc that would outvote it on
// the next flush — so the sentence above was true of this return value and false of
// the path. PLAN-2975 unit 2 removed that fallback: an unsettled room now answers a
// retryable room_settling refusal, and an apply that fails after the row write
// answers content_not_applied rather than a success the content never reached. The
// distinction is kept because it is still the right way to read this function: a
// false positive costs the CALLER an honest partial answer, and what the caller does
// with that is the caller's contract, not this one's.
//
// That is why an in-progress version restore answers TRUE rather than consulting the
// conns. ForceRefreshRoom freezes every conn for the duration, and pickApplier skips
// frozen conns, so a bare pickApplier check answers false for the whole restore
// window — and on a restore ROLLBACK the conns are unfrozen and an applier is
// elected, making that false the dangerous direction in exactly the window this is
// required to compose with. On the success path the conns stay frozen and are
// force-closed, so the room ends with no applier: a false positive, the tolerable
// direction. Rollback unfreezes before the deferred resolveRestore runs, so there is
// no window with restoreActive false and conns still frozen.
//
// Eligibility is delegated to pickApplier rather than restated, so the hint and the
// elector cannot disagree about the RULE: read-only conns, frozen conns, and
// unanchored conns are excluded here because they are excluded there, and a future
// change to that predicate reaches both. They can still disagree about the ANSWER,
// because the room's state moves between the two calls — this is a point-in-time
// read, not a reservation. Known routes by which a false NO becomes a live applier:
// a fresh writer joins; an unanchored conn finishes replay and flips replayDone; a
// view-only conn is promoted by the collab handler's periodic revalidation
// (SetConnWritable); a restore rolls back and unfreezes (covered by the clause
// above). Passing a nil tried-set asks "is ANY conn electable", which is the
// condition for the applier path being attempted at all.
func (m *RoomManager) HasElectableApplier(itemID string) bool {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return false
	}
	room := m.rooms[itemID]
	m.mu.Unlock()

	if room == nil {
		return false
	}
	if room.restoreInProgress() {
		return true
	}
	return room.pickApplier(nil) != nil
}

// HasElectablePatchApplier is HasElectableApplier for a patch (PLAN-3578
// step 2): is a patch-capable conn electable right now. A point-in-time
// hint, like its sibling; it mutates nothing.
func (m *RoomManager) HasElectablePatchApplier(itemID string) bool {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return false
	}
	room := m.rooms[itemID]
	m.mu.Unlock()
	if room == nil {
		return false
	}
	return room.pickApplierFor(nil, true) != nil
}

// electAndApply runs one designated-applier election (first attempt, plus one
// retry when the first request could not be written)
// against the room, gated on the restore coordinator. It returns
// (err, superseded, sentAny): superseded==true means a version restore interrupted
// the election and has resolved, so ApplyExternalContent should restart; err is
// meaningless in that case. When superseded==false, err is the final outcome (nil on
// success, or a sentinel).
//
// sentAny reports whether an applier_request actually reached a peer during THIS
// election. The caller accumulates it across restarts so the sentinel it finally
// returns does not claim nothing was sent when something was (PLAN-2975).
func (m *RoomManager) electAndApply(room *Room, itemID string, payload applierPayload, guarded bool) (*PatchAck, error, bool, bool) {
	// A FRESH request_id per election: a late ack from a superseded prior election
	// (same conn, re-picked after a rollback) can't be mistaken for this one's.
	requestID := uuid.NewString()
	timeouts := []time.Duration{applierFirstTimeout(), applierRetryTimeout()}

	tried := make(map[*websocket.Conn]struct{})
	// anyWriteSucceeded tracks whether at least one applier_request
	// reached a peer over the wire. The fallback caller decides
	// whether to prune the op-log based on the error sentinel; only
	// "no applier ever received the request" makes pruning safe (no
	// peer holds an in-memory Y.Doc derived from the now-stale
	// op-log). Without this distinction a sequence of write failures
	// followed by no remaining candidates would surface as
	// ErrAllAppliersTimedOut and skip the safe prune.
	var anyWriteSucceeded bool
	for attempt := 0; attempt < applierMaxAttempts; attempt++ {
		// Enter the restore gate FIRST so we wait out any in-progress restore
		// before electing. `waited` means a restore held the room and just
		// resolved — restart the whole election (the room's conn set changed). A
		// !waited return ADMITS us; finishAdmission MUST run before we wait on the
		// outcome so a concurrent beginRestore drains us.
		if room.enterApplierGate() {
			return nil, nil, true, anyWriteSucceeded
		}

		applier := room.pickApplierFor(tried, payload.isPatch())
		if applier != nil && payload.onlyConn != "" && connRef(applier) != payload.onlyConn {
			applier = room.pickConn(tried, payload.onlyConn)
		}
		if applier == nil {
			// No more candidates left.
			room.finishAdmission()
			if !anyWriteSucceeded {
				return nil, ErrNoApplierAvailable, false, anyWriteSucceeded
			}
			return nil, ErrAllAppliersTimedOut, false, anyWriteSucceeded
		}
		tried[applier.conn] = struct{}{}

		resultCh, registerErr := room.registerPendingAck(requestID, applier)
		// End the admission span the instant registration is done (entry now visible
		// to freezeAndFinalizePending), whether it succeeded or not.
		room.finishAdmission()
		if registerErr != nil {
			// Race: room closed between pickApplier and registration.
			return nil, registerErr, false, anyWriteSucceeded
		}

		// BUG-5408: the caller records the send first. Outside the admission
		// span, which must stay mutex-only because a restore waits on it, and
		// before the message is built, so its expiry starts after this write.
		if payload.beforeSend != nil {
			if err := payload.beforeSend(connRef(applier)); err != nil {
				room.cancelPendingAck(requestID)
				return nil, err, false, anyWriteSucceeded
			}
			if len(resultCh) > 0 {
				// A restore finalized this round while the caller was writing.
				// Nothing was sent in it, so whatever the outcome says, sending
				// now would put out a patch that is then elected again.
				room.cancelPendingAck(requestID)
				room.waitRestoreResolved()
				return nil, nil, true, anyWriteSucceeded
			}
		}

		// Send the applier_request as a TextMessage. y-protocol
		// traffic uses BinaryMessage exclusively, so the browser's
		// ws.onmessage handler can branch on event.data type
		// (string vs ArrayBuffer) without an extra prefix byte.
		//
		// ExpiresAt is computed per attempt — the SAME request_id
		// might be sent on a retry (we cancel + re-register so a
		// late ack from the previous attempt isn't accidentally
		// accepted, but the request_id stays stable so log lines
		// thread together).
		msg := ControlMessage{
			Type:            ControlMessageApplierRequest,
			RequestID:       requestID,
			Edits:           payload.edits,
			PatchID:         payload.patchID,
			Guarded:         guarded,
			ExpiresAtMillis: time.Now().Add(timeouts[attempt]).UnixMilli(),
		}
		if !payload.isPatch() {
			msg.Markdown = &payload.markdown
		}
		frame, err := json.Marshal(msg)
		if err != nil {
			room.cancelPendingAck(requestID)
			return nil, fmt.Errorf("marshal applier_request: %w", err), false, anyWriteSucceeded
		}
		// Bounded write (BUG-2276 residual 2, P1a): a dead/slow peer wedged in a
		// deadline-free writeLoop write holds writeMu, which would otherwise block
		// this send indefinitely with a pending-ack entry outstanding. An independent
		// close-timer closes the conn if the write can't complete, forcing the wedged
		// write to error and releasing writeMu — mirroring forceRefreshAll.
		if werr := writeApplierRequest(applier, frame); werr != nil {
			// Conn write failed (slow / dead). Drop the pending
			// ack, evict the broken conn from the room (otherwise
			// it would still count as a "live peer" against
			// PruneAndApply's len(r.conns) > 0 check, blocking the
			// safe op-log prune), force-close the underlying WS
			// so the conn's readLoop wakes up cleanly, and try
			// the next applier.
			room.cancelPendingAck(requestID)
			room.removeConn(applier)
			_ = applier.conn.Close()
			slog.Warn("collab: applier_request write failed; trying next",
				"item_id", itemID,
				"client_id", applier.id,
				"error", werr,
			)
			continue
		}
		anyWriteSucceeded = true

		// Wait for the DURABLE outcome OR timeout.
		select {
		case outcome := <-resultCh:
			patchAck, patchRefusal := room.takePatchResult(requestID)
			room.cancelPendingAck(requestID)
			switch outcome {
			case applierPersisted:
				// The applier's setContent durably landed (no frame in its apply
				// bracket was frozen-dropped). All peers are on the new state.
				if payload.isPatch() && patchAck == nil {
					return nil, ErrPatchAckMissing, false, anyWriteSucceeded
				}
				return patchAck, nil, false, anyWriteSucceeded
			case applierRefused:
				// BUG-3542: the tab holds edits the server may not have; it
				// applied nothing. Not re-elected: another tab applying would
				// replace the same edits in the shared document.
				if payload.isPatch() && patchRefusal != nil {
					// PLAN-3578: the tab refused the patch on its document's
					// content (an anchor, an unstable block); another tab would
					// refuse the same document.
					return nil, patchRefusal, false, anyWriteSucceeded
				}
				return nil, ErrApplierRefusedUnconfirmed, false, anyWriteSucceeded
			case applierNotDurable:
				slog.Warn("collab: applier round-trip not durable (op-log append failed in its bracket)",
					"item_id", itemID,
					"client_id", applier.id,
				)
				if payload.isPatch() {
					// The tab applied the patch; only its storage failed. Same
					// answer as a timed-out patch (BUG-3586): unknown, and a
					// retry goes back to this connection, never to a tab that
					// would re-plan the edits and could apply them twice.
					return nil, &PatchOutcomeUnknownError{ConnID: connRef(applier)}, false, anyWriteSucceeded
				}
				return nil, ErrApplierNotDurable, false, anyWriteSucceeded
			case applierAmbiguous:
				// Legacy conn caught by a restore: setContent MIGHT have landed but we
				// can't confirm. FAIL-SAFE — do NOT re-apply (that could clobber peer
				// edits); return retryable so the external write is retried once
				// clients converge (BUG-2276 residual 2, mixed-deploy window). Wait
				// for the restore to resolve first so the caller's retry isn't a busy
				// spin against a still-frozen room.
				room.waitRestoreResolved()
				slog.Warn("collab: applier round-trip ambiguous (legacy conn during restore); returning retryable",
					"item_id", itemID,
					"client_id", applier.id,
				)
				return nil, ErrApplierAmbiguous, false, anyWriteSucceeded
			default: // applierNotPersisted
				// A version restore froze this apply, so setContent did NOT land. This
				// is a DURABLE determination (see restore_coord.go), not a timing guess
				// — so we never re-apply over a landed edit. Wait for the restore to
				// resolve, then restart the election: re-apply on rollback (unfrozen
				// room), fall back on commit (force-closed room).
				room.waitRestoreResolved() // bounded to the restore-tx duration
				slog.Info("collab: applier round-trip superseded by version restore; will re-elect",
					"item_id", itemID,
					"client_id", applier.id,
				)
				return nil, nil, true, anyWriteSucceeded
			}
		case <-time.After(timeouts[attempt]):
			room.cancelPendingAck(requestID)
			// A request that reached a peer and timed out is NOT re-sent to
			// another tab. The peer may have applied it with its ack late.
			// BUG-3586 (patch): the next tab's document would already hold
			// the change, and an insert-shaped edit (new contains old) keeps
			// its anchor there and would apply twice. BUG-3748 (markdown): a
			// whole body re-applied later is not convergent, it is a
			// rollback. If another write lands between the attempts, the
			// re-sent body replaces it. The outcome is unknown, and that is
			// the honest answer: the caller re-reads and retries with its own
			// concurrency token, which compares against what it last saw.
			// Only a request that never reached a peer (a failed write,
			// above) moves on to the next applier.
			if payload.isPatch() {
				slog.Warn("collab: patch applier_request timed out; not re-sending to another tab",
					"item_id", itemID,
					"client_id", applier.id,
					"patch_id", payload.patchID,
				)
				return nil, &PatchOutcomeUnknownError{ConnID: connRef(applier)}, false, anyWriteSucceeded
			}
			slog.Warn("collab: applier_request timed out; not re-sending to another tab",
				"item_id", itemID,
				"client_id", applier.id,
				"attempt", attempt+1,
			)
			return nil, ErrAllAppliersTimedOut, false, anyWriteSucceeded
		}
	}

	if !anyWriteSucceeded {
		// applierMaxAttempts exhausted without ever putting bytes on
		// the wire. Same recovery profile as no-applier-found.
		return nil, ErrNoApplierAvailable, false, anyWriteSucceeded
	}
	return nil, ErrAllAppliersTimedOut, false, anyWriteSucceeded
}

// applierMaxRestartsAfterRestore caps how many times ApplyExternalContent re-elects
// after being superseded by a restore, so a pathological back-to-back restore storm
// can't spin the election forever.
//
// On exhaustion the sentinel depends on whether any election put an applier_request
// on the wire (PLAN-2975). Nothing sent → ErrNoApplierAvailable, and the caller's
// direct write with an op-log prune is safe graceful degradation. Something sent →
// ErrAllAppliersTimedOut, which suppresses the prune and reports the content outcome
// as unknown: a peer may hold a Y.Doc built from the log, and may have applied the
// markdown. Answering the no-applier sentinel there would assert that nothing reached
// a peer, which is exactly the false claim this distinction exists to prevent.
const applierMaxRestartsAfterRestore = 5

// applierWriteDeadlineVar bounds the applier_request write so a dead/slow peer
// holding writeMu can't wedge the round-trip (BUG-2276 residual 2, P1a). Sized like
// closeFrameDeadline's budget — generous enough that a healthy peer always completes.
// A var so tests can shrink it.
var applierWriteDeadlineVar = 2 * time.Second

func applierWriteDeadline() time.Duration { return applierWriteDeadlineVar }

// writeApplierRequest sends the applier_request with a bounded write. An independent
// timer closes the conn if the write can't complete within applierWriteDeadline —
// gorilla's Close is concurrency-safe with an in-flight WriteMessage, so it forces a
// wedged writeLoop write to error, releasing writeMu and unblocking us. Mirrors the
// per-conn timer pattern in forceRefreshAll (BUG-2264).
func writeApplierRequest(rc *roomConn, payload []byte) error {
	d := applierWriteDeadline()
	deadline := time.Now().Add(d)
	t := time.AfterFunc(d, func() { _ = rc.conn.Close() })
	err := rc.writeMessageWithDeadline(websocket.TextMessage, payload, deadline)
	t.Stop()
	return err
}

// ErrManagerClosed exposes the manager's internal closed-flag error
// to callers via a public sentinel they can wrap. The internal
// errManagerClosed (in manager.go) is unexported so tests can't
// errors.Is against it directly.
func ErrManagerClosed() error { return errManagerClosed }

// pickApplier returns the longest-connected roomConn that hasn't
// already been tried, or nil if there are no candidates left. The
// stable ordering (sort by connectedAt asc) ensures successive
// attempts hit increasingly-younger clients without skipping any.
func (r *Room) pickApplier(tried map[*websocket.Conn]struct{}) *roomConn {
	return r.pickApplierFor(tried, false)
}

// bootID makes a connection reference unique across server restarts:
// connection ids restart at 1 with the process, so a bare id stored before a
// restart could name a different tab after it (TASK-3585).
var bootID = uuid.NewString()

// connRef is a connection's identity for a stored retry: this process's boot
// id and the connection's id.
func connRef(rc *roomConn) string {
	return bootID + ":" + strconv.FormatUint(rc.id, 10)
}

// pickConn is the one electable, patch-capable connection with this id, or
// nil (TASK-3585).
func (r *Room) pickConn(tried map[*websocket.Conn]struct{}, id string) *roomConn {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, rc := range r.conns {
		if connRef(rc) != id {
			continue
		}
		if _, skip := tried[rc.conn]; skip {
			return nil
		}
		if !rc.canWrite.Load() || rc.frozen.Load() || rc.evicted.Load() || !rc.replayDone.Load() || !rc.patchCapable.Load() {
			return nil
		}
		return rc
	}
	return nil
}

// pickApplierFor is pickApplier, restricted to patch-capable conns when the
// request is a patch (PLAN-3578 step 2).
func (r *Room) pickApplierFor(tried map[*websocket.Conn]struct{}, patch bool) *roomConn {
	r.mu.Lock()
	candidates := make([]*roomConn, 0, len(r.conns))
	for _, rc := range r.conns {
		if _, skip := tried[rc.conn]; skip {
			continue
		}
		// Read-only participants (workspace viewers / view-only guests,
		// TASK-265) are never eligible appliers: the applier applies the
		// external markdown by producing Y.Doc sync frames, which the
		// read-only gate drops, so an elected viewer would ack a
		// no-op and make ApplyExternalContent falsely report success —
		// the PATCH handler would then skip its direct-write fallback
		// and the edit would be silently lost. Skip them so election
		// only ever lands on a writer (or returns nil → the caller's
		// direct-write fallback fires).
		//
		// A frozen conn (mid version-restore) is excluded defensively: the enter
		// gate already blocks election while a restore holds the room, but the
		// success/commit path leaves conns frozen until they are force-closed, so a
		// commit-case re-election must skip them → returns nil → the caller's
		// direct-write fallback. (BUG-2276 residual 2.)
		//
		// An UNANCHORED conn (replayDone not yet flipped) is excluded (BUG-2276
		// residual 2): a conn is in the room map BEFORE runConn writes its initial
		// op_log_cursor, and its client buffers Y.Doc updates until it receives that
		// cursor (cursorAnchored). Electing it in that window means setContent produces
		// a BUFFERED frame that is never sent, yet the client still acks — a false
		// success for a never-persisted write. replayDone flips right after the cursor
		// is written under writeMu, and any later applier_request is ordered behind
		// that cursor on the same conn, so an elected (replayDone) conn is guaranteed
		// anchored before it applies.
		// An evicted conn (BUG-2103) holds a Y.Doc the op-log no longer backs.
		if !rc.canWrite.Load() || rc.frozen.Load() || rc.evicted.Load() || !rc.replayDone.Load() {
			continue
		}
		if patch && !rc.patchCapable.Load() {
			continue
		}
		candidates = append(candidates, rc)
	}
	r.mu.Unlock()

	if len(candidates) == 0 {
		return nil
	}
	// Stable ordering. PRIMARY: bracket-capable conns first (BUG-2276 residual 2)
	// — prefer a conn whose applier outcome the freeze can confirm durably, so we
	// avoid the legacy-ambiguous fail-safe whenever any capable conn exists. SECONDARY:
	// longest-connected (most authoritative cumulative Y.Doc); tiebreak on conn id.
	sort.SliceStable(candidates, func(i, j int) bool {
		ci, cj := candidates[i].bracketCapable.Load(), candidates[j].bracketCapable.Load()
		if ci != cj {
			return ci // capable (true) sorts before non-capable (false)
		}
		if !candidates[i].connectedAt.Equal(candidates[j].connectedAt) {
			return candidates[i].connectedAt.Before(candidates[j].connectedAt)
		}
		return candidates[i].id < candidates[j].id
	})
	return candidates[0]
}

// registerPendingAck creates an entry in the room's pending-acks map keyed on
// requestID, expecting acks/brackets from `applier`. It seeds the bracket baselines
// from the applier conn's current durable high-water + frozen-drop count (refined
// later by apply_start). Returns the result channel the caller selects on (true =
// the applier's content durably landed, false = it did not), or an error if the room
// is no longer accepting requests.
func (r *Room) registerPendingAck(requestID string, applier *roomConn) (<-chan applierOutcome, error) {
	r.mu.Lock()
	closing := r.closing
	r.mu.Unlock()
	if closing {
		return nil, errRoomClosing
	}

	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	if _, exists := r.pendingAcks[requestID]; exists {
		// Caller bug — request_ids are UUIDs in production; collision
		// is effectively impossible.
		return nil, fmt.Errorf("collab: duplicate request_id %s", requestID)
	}
	ch := make(chan applierOutcome, 1)
	r.pendingAcks[requestID] = &pendingApplierAck{
		expectedConn:       applier.conn,
		resultCh:           ch,
		startPersistedOpID: applier.lastPersistedOpID.Load(),
		startFrozenDropSeq: applier.frozenDropSeq.Load(),
		startAppendFailSeq: applier.appendFailSeq.Load(),
	}
	return ch, nil
}

// cancelPendingAck removes a request from the pending-acks map. Used
// after a timeout / write failure / result delivery to free the slot.
func (r *Room) cancelPendingAck(requestID string) {
	r.pendingMu.Lock()
	delete(r.pendingAcks, requestID)
	r.pendingMu.Unlock()
}

// startApplierApply opens the durable persistence bracket for requestID: it refines
// the bracket baseline to the applier conn's high-water + frozen-drop count RIGHT
// NOW, at apply_start. Since the client sends apply_start immediately before
// setContent (synchronously), the bracket that follows contains exactly the
// setContent frame — so a subsequent lastPersistedOpID advance / frozenDropSeq
// advance is attributable to the applier, not to concurrent typing. Called by
// readLoop; only the expected conn may open the bracket. (BUG-2276 residual 2.)
func (r *Room) startApplierApply(requestID string, rc *roomConn) {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	pending, ok := r.pendingAcks[requestID]
	if !ok || pending.expectedConn != rc.conn {
		return
	}
	pending.startPersistedOpID = rc.lastPersistedOpID.Load()
	pending.startFrozenDropSeq = rc.frozenDropSeq.Load()
	pending.startAppendFailSeq = rc.appendFailSeq.Load()
	pending.applyStarted = true
}

// resolveApplierAck resolves the round-trip on receipt of the applier_ack (the
// bracket end), from durable state. If no frame was frozen-dropped in the bracket
// (frozenDropSeq unchanged) → applierPersisted (a no-op-diff setContent, dropping
// nothing, also succeeds — the doc already reflects the content). If a frame WAS
// frozen-dropped: for a bracket-capable, apply_start-opened round-trip the bracket
// scopes the drop to the setContent frame → applierNotPersisted (safe re-apply); for
// a legacy/un-bracketed round-trip the drop can't be attributed → applierAmbiguous
// (fail-safe). Delivers once; a concurrent restore finalization may have delivered
// first (idempotent). Only the expected conn may resolve. (BUG-2276 residual 2.)
func (r *Room) resolveApplierAck(requestID string, rc *roomConn) {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	pending, ok := r.pendingAcks[requestID]
	if !ok {
		return // unknown / already-cancelled request_id
	}
	if pending.expectedConn != rc.conn {
		slog.Warn("collab: applier_ack from unexpected conn; ignoring",
			"request_id", requestID,
		)
		return
	}
	dropped := rc.frozenDropSeq.Load() > pending.startFrozenDropSeq
	// BUG-3749: a failed append is not a drop, and it is not a landing either.
	// For a legacy round-trip the failure may belong to concurrent typing
	// rather than the applier's frame; reporting it as not durable is the safe
	// side of that ambiguity, since the store just failed.
	failed := rc.appendFailSeq.Load() > pending.startAppendFailSeq
	switch {
	case !dropped && failed:
		pending.deliver(applierNotDurable)
	case !dropped:
		pending.deliver(applierPersisted)
	case rc.bracketCapable.Load() && pending.applyStarted:
		pending.deliver(applierNotPersisted)
	default:
		pending.deliver(applierAmbiguous)
	}
}

// resolveApplierRefuse resolves a guarded round-trip the applier refused
// (BUG-3542). Only the expected conn may refuse, and only before it opened the
// apply bracket: a refusal after apply_start would contradict a setContent the
// tab already sent, so it is ignored and the bracket resolves as usual.
func (r *Room) resolveApplierRefuse(requestID string, rc *roomConn) {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	pending, ok := r.pendingAcks[requestID]
	if !ok {
		return
	}
	if pending.expectedConn != rc.conn {
		slog.Warn("collab: applier_refuse from unexpected conn; ignoring", "request_id", requestID)
		return
	}
	if pending.applyStarted {
		slog.Warn("collab: applier_refuse after apply_start; ignoring", "request_id", requestID)
		return
	}
	pending.deliver(applierRefused)
}

// freezeAndFinalizePending is the atomic heart of the version-restore ↔ applier
// coordination (BUG-2276 residual 2). Called by ForceRefreshRoom with appendMu held,
// it (1) marks every conn frozen and (2) FINALIZES every in-flight applier
// round-trip from durable op-log state. Because the freeze and the high-water read
// share the appendMu critical section, a frame still in flight is blocked on appendMu
// and will be dropped once the freeze is visible — so a NOT-advanced high-water is a
// durable "did not land", never a race. Outcomes:
//   - apply_start seen AND high-water advanced past the bracket baseline →
//     applierPersisted (landed before the freeze; never re-applied).
//   - apply_start seen (bracket-capable) but not advanced → applierNotPersisted (its
//     frame is in flight and will now be dropped; safe re-apply).
//   - NO apply_start on a bracket-CAPABLE conn → applierNotPersisted (the client sends
//     apply_start before its frame, so an unseen apply_start means the frame hasn't
//     landed either; safe re-apply).
//   - NO apply_start on a LEGACY conn (not bracket-capable) → applierAmbiguous: the
//     legacy client may have persisted setContent before the freeze but the server
//     can't confirm it, so re-applying could clobber. FAIL-SAFE (ErrApplierAmbiguous;
//     retryable). rc==nil (conn gone) is also treated as ambiguous.
//
// Lock order: caller holds appendMu; we take room.mu then release it before
// pendingMu, so no room.mu↔pendingMu nesting. No socket I/O under any lock.
func (r *Room) freezeAndFinalizePending() {
	r.mu.Lock()
	conns := make(map[*websocket.Conn]*roomConn, len(r.conns))
	for c, rc := range r.conns {
		rc.frozen.Store(true)
		conns[c] = rc
	}
	r.mu.Unlock()

	r.pendingMu.Lock()
	for _, pending := range r.pendingAcks {
		rc := conns[pending.expectedConn]
		var outcome applierOutcome
		switch {
		case rc == nil:
			// Applier conn gone; can't confirm — fail safe.
			outcome = applierAmbiguous
		case pending.applyStarted:
			switch {
			case rc.appendFailSeq.Load() > pending.startAppendFailSeq:
				// BUG-3749: a frame in the bracket was broadcast but not
				// stored. Checked first: another frame landing does not make
				// this one durable, and a re-apply after the restore would
				// diff to nothing and read as stored.
				outcome = applierNotDurable
			case rc.lastPersistedOpID.Load() > pending.startPersistedOpID:
				outcome = applierPersisted
			default:
				outcome = applierNotPersisted
			}
		case rc.bracketCapable.Load():
			// Capable conn, apply_start not yet processed → its frame (which follows
			// apply_start on the same conn) hasn't landed → safe re-apply.
			outcome = applierNotPersisted
		default:
			// Legacy conn, no bracket → can't attribute; fail safe.
			outcome = applierAmbiguous
		}
		pending.deliver(outcome)
	}
	r.pendingMu.Unlock()
}

// applierMutexLockOrder is a documentation marker — the mutex order
// for the designated-applier paths is:
//
//	r.mu (room state) > r.pendingMu (ack tracking)
//
// Acquire in that order; release in reverse. registerPendingAck, startApplierApply,
// resolveApplierAck and freezeAndFinalizePending hold ONLY pendingMu (no r.mu
// reentry while pendingMu is held), so no inversion is possible. The closing/conns
// checks that need r.mu run BEFORE the pendingMu acquisition.
var _ = sync.Mutex{}
