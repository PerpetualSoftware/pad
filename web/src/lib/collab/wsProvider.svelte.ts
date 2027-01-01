/**
 * Collab WebSocket provider — y-websocket-style binary protocol bound
 * to Pad's `/api/v1/collab/{itemID}` endpoint (TASK-1259, PLAN-1248).
 *
 * Wire format (mirrors the server-side y-protocol decoder in
 * `internal/collab/room.go`):
 *
 *   ┌────┬─────────────────────────┐
 *   │ 0  │ y-protocols/sync bytes  │   sync step1 / step2 / update
 *   ├────┼─────────────────────────┤
 *   │ 1  │ awareness update bytes  │   y-protocols/awareness
 *   └────┴─────────────────────────┘
 *
 * The first byte is a varUint message-type discriminator. The server
 * persists every sync frame (type 0) into the op-log and rebroadcasts
 * to other peers; awareness frames (type 1) are broadcast only —
 * presence is ephemeral.
 *
 * This module is `.svelte.ts` so the connection state can be exposed
 * as a Svelte 5 rune (`$state`) for UX consumers (TASK-1264 pending-
 * sync indicator). Pure-TS callers can still read `connected` /
 * `synced` as plain boolean fields.
 */

import * as Y from 'yjs';
import * as syncProtocol from 'y-protocols/sync';
import * as awarenessProtocol from 'y-protocols/awareness';
import * as encoding from 'lib0/encoding';
import * as decoding from 'lib0/decoding';
import { SCHEMA_VERSION } from './schemaVersion';

/** First-byte discriminators on the wire. Must match the constants in
 *  `internal/collab/room.go` (yMessageSync / yMessageAwareness). */
const MESSAGE_SYNC = 0;
const MESSAGE_AWARENESS = 1;

/** Reconnect backoff: 1s, 2s, 4s, … capped at 30s, each JITTERED to between
 *  half and all of that step (BUG-1308). Reset on a clean open. Sophisticated
 *  mobile reconnect (visibility, network state) is TASK-1265's concern; this
 *  is the floor behavior.
 *
 *  Why jitter: a server bounce closes every tab's socket in the same instant,
 *  and without it every tab re-dials on the same 1s, 2s, 4s marks. The server
 *  refuses dials over the per-user dial bucket or socket cap with a 429 the
 *  browser WebSocket API cannot read (the handshake just fails), so the only
 *  thing that spreads a refused herd out is the client choosing different
 *  delays. Half-to-full ("equal jitter") rather than zero-to-full keeps a
 *  floor under each step, so a retry never fires immediately. */
const RECONNECT_BASE_MS = 1_000;
const RECONNECT_MAX_MS = 30_000;

/** After this many consecutive failed reconnect attempts, the public
 *  `state` signal flips to `'offline'` so UX (TASK-1264 indicator) can
 *  surface a hard failure rather than a perpetual yellow "reconnecting"
 *  spinner. The provider keeps trying — backoff continues — but the
 *  user-visible state is honest about the situation.
 *
 *  Three attempts ≈ 1s + 2s + 4s of failure before declaring offline. */
const OFFLINE_THRESHOLD = 3;

/** Safety net for a connection whose post-replay `op_log_cursor` frame
 *  never arrives (BUG-3240). That frame is the sync-complete signal: the
 *  relay writes it after every replay frame on the same socket, cursor 0
 *  included. It used to be a 1s GUESS instead, which cost every lone-tab
 *  open a full second, and which a replay slower than a second (a slow
 *  link, a long op-log under load) beat: the lazy seed then ran into an
 *  empty Y.Doc, the late replay added the original seed, and the body was
 *  stored twice. Measured on BUG-3240's trail. Firing is reported to the
 *  server, which logs it; it should never happen. */
const SYNC_SAFETY_NET_MS = 10_000;

/**
 * BUG-3523: how long the tab's local sends must be quiet before it asks the
 * server, with one barrier, whether everything it sent has been stored. A
 * burst gets one barrier, not one per keystroke, unless it outlasts
 * BARRIER_MAX_WAIT_MS.
 */
export const BARRIER_IDLE_MS = 2_000;

/**
 * BUG-5590: the longest a barrier waits after the first local send that no
 * barrier covers yet, so typing that never pauses is checked too.
 */
export const BARRIER_MAX_WAIT_MS = 5_000;

/**
 * BUG-5364: how long a barrier may go unanswered before the edits it covers
 * count as at risk when the page closes. Far past a slow round trip, so an
 * ordinary keystroke never does.
 */
export const BARRIER_OVERDUE_MS = 10_000;

/**
 * Handler invoked when the server delivers an `applier_request`
 * (designated-applier protocol from TASK-1257). Receives the markdown
 * the CLI / MCP / API caller is trying to apply; should call
 * `editor.commands.setContent(markdown)` (which routes through the
 * y-tiptap binding and propagates as Y.Doc ops) and return `true`
 * once the content is applied. Returning `false` (or throwing) means
 * "I can't apply right now" — the provider will NOT ack, so the
 * server falls back to a direct write after its applier timeout.
 *
 * IMPORTANT: handlers that mutate state MUST honour `expiresAtMillis`
 * BEFORE the mutation. The provider checks expiry before invoking
 * the handler and re-checks before sending the ack, but the actual
 * mutation is owned by the caller — only the handler can refuse to
 * apply once the deadline has passed. Returning `false` after a
 * stale check keeps the late-apply hazard closed.
 *
 * The return type is SYNCHRONOUS (`boolean`, not `Promise<boolean>`) BY
 * DESIGN (BUG-2276 residual 2, P2): the provider sends `applier_apply_start`
 * immediately before invoking this handler and `applier_ack` immediately
 * after, forming the server's durable persistence bracket. The handler's
 * setContent MUST emit its Y.Doc frame synchronously inside that bracket so
 * no concurrent keystroke frame can slip in and be misattributed. Allowing a
 * Promise would let a handler `await` between apply_start and setContent,
 * re-opening that hole — so the type forbids it structurally.
 */
export type ApplierRequestHandler = (
	markdown: string,
	requestID: string,
	expiresAtMillis: number,
) => boolean;

/**
 * A content-anchored patch the server asks this tab to apply (PLAN-3578
 * step 2). The handler PLANS first and returns a refusal without touching
 * the editor, or calls `openBracket()` (which sends applier_apply_start)
 * and then applies SYNCHRONOUSLY, returning the canonical before/after.
 * Synchronous for the bracket's reason (see ApplierRequestHandler). `null`
 * means the tab could not apply at all (no live editor): nothing is sent,
 * and the server's timeout owns the outcome.
 */
export type ApplierPatchHandler = (
	edits: { old: string; new: string; line_hint?: number }[],
	requestID: string,
	expiresAtMillis: number,
	openBracket: () => void,
) =>
	| { ok: true; before: string; after: string }
	| { ok: false; reason: string; edit?: number; lines?: number[]; line?: number }
	| null;

/**
 * Callback fired when the server sends a `force_refresh` control
 * frame (TASK-1319). The reconnecting client's `?since=<id>` was
 * below the server's MIN(item_yjs_updates.id) — rows it expected
 * to replay have been pruned (op-log GC, schema rebuild, or
 * PruneAndApply), so reconnecting from local Y.Doc state would
 * produce a corrupt patch. The handler should:
 *
 *   1. Call `provider.destroy()`.
 *   2. Discard the local `Y.Doc` and create a fresh one.
 *   3. Build a new provider against the fresh doc — its lazy-seed
 *      path (TASK-1261) will re-encode `items.content` into ops at
 *      the current schema version.
 *   4. Show the user a toast explaining what happened.
 *
 * Receiving this callback means the provider has already cleared
 * its sessionStorage cursor; do NOT try to keep using the existing
 * provider/doc after it fires.
 */
export type ForceRefreshHandler = () => void;

/**
 * Per-tab op-log cursor protocol (TASK-1319).
 *
 * `sessionStorage` is per-tab and survives page reload (which
 * matches the "the editor reload should pick up where the user
 * left off" UX) but dies with the tab — no cross-tab leakage of
 * a stale cursor that might force-refresh a different tab. Keys
 * are namespaced + scoped to the item id so multi-item editing
 * sessions in the same tab don't collide.
 *
 * `localStorage` was deliberately rejected: shared between tabs of
 * the same item, Tab A advancing the cursor would leave Tab B with
 * a value that doesn't match Tab B's Y.Doc state, and B's next
 * reconnect would land on a stale-cursor force_refresh even though
 * B has been a stable session the whole time.
 */
// Exported so the identity-change clear can find these keys without copying
// the literal (BUG-3005). A second spelling of a storage prefix is a clear that
// silently stops matching.
export const CURSOR_STORAGE_PREFIX = 'pad:collab:cursor:';

function cursorStorageKey(itemID: string): string {
	return `${CURSOR_STORAGE_PREFIX}${itemID}`;
}

function readStoredCursor(itemID: string): number {
	if (typeof sessionStorage === 'undefined') return 0;
	try {
		const raw = sessionStorage.getItem(cursorStorageKey(itemID));
		if (!raw) return 0;
		const n = Number.parseInt(raw, 10);
		return Number.isFinite(n) && n >= 0 ? n : 0;
	} catch {
		// sessionStorage can throw in privacy-mode iframes / quota cases.
		return 0;
	}
}

function writeStoredCursor(itemID: string, id: number): void {
	if (typeof sessionStorage === 'undefined') return;
	try {
		sessionStorage.setItem(cursorStorageKey(itemID), String(id));
	} catch {
		// Quota / privacy mode — best effort.
	}
}

function clearStoredCursor(itemID: string): void {
	if (typeof sessionStorage === 'undefined') return;
	try {
		sessionStorage.removeItem(cursorStorageKey(itemID));
	} catch {
		// Best effort.
	}
}

/**
 * Public connection state surfaced to UX (TASK-1264 pending-sync
 * indicator). Strictly more informative than `connected` + `synced`
 * because it distinguishes the initial handshake from a mid-session
 * reconnect from a hard "we've given up trying" failure:
 *
 *   - `connecting`   — socket attempting initial open OR open but
 *                      handshake not yet done. Show a neutral spinner.
 *   - `synced`       — socket open AND this connection's replay is
 *                      applied (its post-replay op_log_cursor frame, or a
 *                      peer's syncStep2, or the safety net). Show green dot.
 *   - `reconnecting` — socket dropped after a successful session;
 *                      backoff retry in flight. Show yellow.
 *   - `offline`     — multiple consecutive reconnect failures past
 *                     `OFFLINE_THRESHOLD`. Provider keeps trying but
 *                     the UI surfaces a hard-failure colour (red).
 */
export type CollabConnectionState = 'connecting' | 'synced' | 'reconnecting' | 'offline';

export interface CollabProviderOptions {
	/** Content applied from a peer after this provider's initial replay. */
	onRemoteChange?: () => void;
	/**
	 * Override the WebSocket URL. Defaults to a same-origin URL based
	 * on `window.location` — that matches the auth-cookie path the
	 * server expects. Tests / SSR pass an explicit URL.
	 */
	url?: string;
	/**
	 * Override `WebSocket` — used by tests to stub the network layer.
	 */
	WebSocketImpl?: typeof WebSocket;
	/**
	 * Override the random source for reconnect jitter — used by tests to pin
	 * the delay. Returns a value in [0, 1), like Math.random.
	 */
	random?: () => number;
	/**
	 * Designated-applier handler. See `ApplierRequestHandler`.
	 * If unset, applier_request frames are dropped (server falls back
	 * after timeout). Production callers always set this.
	 */
	onApplierRequest?: ApplierRequestHandler;
	/**
	 * Patch handler (PLAN-3578 step 2). When set, the provider announces
	 * `?patch_capable=1`, and the server may send this tab a patch instead
	 * of markdown. See `ApplierPatchHandler`.
	 */
	onApplierPatch?: ApplierPatchHandler;
	/**
	 * Force-refresh handler (TASK-1319). See `ForceRefreshHandler`.
	 * Required for production: without it, a force_refresh frame
	 * silently destroys the socket without telling the page,
	 * leaving the editor on stale state.
	 */
	onForceRefresh?: ForceRefreshHandler;
	/**
	 * Called after an op_log_cursor frame ADVANCES `lastOpLogID` (BUG-3124).
	 * Cursor frames arrive for every persisted op, this tab's own included, so
	 * this fires even when nothing in the document changed (a reconnect replay
	 * of frames it already had, its own trailing sync frames) — exactly the
	 * cases where no editor update fires and so no flush would ever run.
	 */
	onOpLogCursor?: (opLogID: number) => void;
	/**
	 * Called the moment a barrier ack confirms every local edit this tab sent
	 * (BUG-3850): the document is then exactly what the server holds, before
	 * any later keystroke can join it. Errors are caught and logged.
	 */
	onConfirmed?: () => void;
	/**
	 * Called just BEFORE a local update goes out on the socket (BUG-3850):
	 * from here on the server may hold it, so a crash draft kept on an older
	 * base is flagged before the frame leaves. Errors are caught and logged.
	 */
	onLocalSend?: () => void;
	/**
	 * The items.content generation (`item.seq`) this provider's Y.Doc was
	 * SEEDED from (BUG-2264). Announced to the server as `?content_seq=<seq>`
	 * on every (re)connect. If it predates the item's most recent version
	 * RESTORE, the server force_refreshes this connection before its on-open
	 * state push can resurrect the stale pre-restore document. Constant for the
	 * provider's lifetime (the seed doesn't change under it); the force_refresh
	 * recovery refetches a fresh item + rebuilds the provider with the new seq.
	 * Omitted / 0 falls through to legacy behaviour (server can't fence a stale
	 * seed) — no regression.
	 */
	contentSeq?: number;
}

export class CollabProvider {
	readonly itemID: string;
	readonly ydoc: Y.Doc;
	readonly awareness: awarenessProtocol.Awareness;
	readonly url: string;

	/** True while the underlying socket is OPEN. Reactive in Svelte 5. */
	connected = $state(false);

	/**
	 * True after the server has answered our initial syncStep1 with a
	 * syncStep2 (i.e. we have whatever state the server had at connect
	 * time). Persisted across reconnects — once a session has synced
	 * once, dropping back to `false` would force the lazy-seed path
	 * (TASK-1261) to re-run. Kept reactive for the pending-sync UI
	 * indicator (TASK-1264).
	 */
	synced = $state(false);

	/**
	 * True once THIS connection's replay has been applied: its first
	 * `op_log_cursor` frame arrived (BUG-3240), or the safety net fired.
	 * Unlike `synced`, a peer's syncStep2 does not set it, so the lazy seed
	 * never judges the Y.Doc empty while replay rows are still in flight.
	 * Reset on every open.
	 */
	replayComplete = $state(false);

	/**
	 * The server elected this connection the room's seeder (BUG-3240): the
	 * one peer that may run the lazy seed. Set by `seed: true` on the initial
	 * cursor frame, or by a later `seed_grant` when the previous seeder left.
	 * Reset on every open, since the server decides per connection.
	 */
	seedGranted = $state(false);

	/**
	 * The safety net fired: no cursor frame, so no grant can be known.
	 * The lazy seed then falls back to its old awareness election.
	 */
	seedByElection = $state(false);

	/**
	 * Public connection state for UX consumers (TASK-1264). Always
	 * derive UI from this instead of `connected` + `synced`
	 * separately — the four-state machine encodes "we never made it"
	 * vs "we made it then dropped" vs "we've given up", which the
	 * two-bool combination loses.
	 */
	state = $state<CollabConnectionState>('connecting');

	/**
	 * Highest op-log id this provider has been notified of by the
	 * server (TASK-1319). Initialised from sessionStorage so a page
	 * reload picks up where the previous incarnation left off, and
	 * persisted on every op_log_cursor control frame so a subsequent
	 * reconnect can announce `?since=<id>` and either get a delta
	 * replay (efficient) or a force_refresh (the rows it expected
	 * have been pruned).
	 *
	 * Reactive so a future UX consumer can show "X ops applied" or
	 * gate a flush button on `lastOpLogID === serverMaxOpLogID`. Read
	 * by the items-PATCH `?source=collab-snapshot` flush so the
	 * server can advance the GC watermark when this cursor matches
	 * MAX(op-log.id).
	 */
	lastOpLogID = $state(0);

	/**
	 * True after the server has sent ANY op_log_cursor control frame
	 * in this provider's lifetime — including the initial post-
	 * replay cursor of 0 against an empty op-log. The boolean
	 * distinguishes "I've heard from the server about its op-log
	 * state" (safe to send local edits) from "I've heard nothing"
	 * (network drop happened between replay binaries and the
	 * post-replay cursor frame; my Y.Doc may be populated by
	 * server rows but I have no anchor — propagating local edits
	 * derived from this state can corrupt items.content via the
	 * next 5s flush). Gating `handleDocUpdate` on this flag closes
	 * the residual "stale Y.Doc + cursor 0" send path (TASK-1319).
	 *
	 * Reset on `force_refresh` (the provider is destroyed there
	 * anyway) and on construction.
	 */
	private cursorAnchored = false;

	/**
	 * TASK-2199: this tab holds local edits the server has not been sent.
	 *
	 * Set when a LOCAL update cannot go out: the socket is not open (send()
	 * is a no-op then, nothing is queued), or the session is not anchored yet
	 * and the update is buffered. Cleared only when the local state has been
	 * WRITTEN to an open socket: the reconnect's catch-up frame (the whole
	 * doc) or the pre-anchor flush. There is no ack for a sync update, so
	 * "written to an open socket" is the strongest signal the client has; the
	 * server persists a sync update on receipt.
	 *
	 * Reactive: the page reads it to warn before the tab closes, and to tell a
	 * force_refresh that discards local edits from one that discards nothing.
	 */
	unsentLocalEdits = $state(false);

	/**
	 * Buffer of local Yjs updates that fired before
	 * `cursorAnchored` flipped true. Each entry is the raw
	 * `update` Uint8Array from `ydoc.on('update', ...)`. On
	 * anchor we flush them in order so the server gets every
	 * causally-required struct — Yjs ops are incremental and a
	 * silently-dropped keystroke can leave later ops referencing
	 * structs no peer has (TASK-1319).
	 *
	 * Capped because in pathological "anchor never arrives"
	 * scenarios the buffer could grow unbounded; once we cross
	 * the cap we trigger `force_refresh`-equivalent recovery via
	 * the onForceRefresh handler so the user gets a clean
	 * rebuild rather than a stale-then-divergent session.
	 */
	private preAnchorUpdates: Uint8Array[] = [];
	// BUG-3523: whether a LOCAL update went out on the current socket (a live
	// edit, the pre-anchor flush, or the catch-up itself), and whether a socket
	// that has since closed carried one. A frame sent on a socket that then
	// died may never have reached the server, and nothing tells this tab which
	// of its frames the server stored, so such a close OWES the next connection
	// a full-state catch-up. A connection after a socket that sent nothing of
	// ours owes none, unless an edit was made while no socket was open
	// (`unsentLocalEdits`). That is what stops every reconnect from appending
	// the whole document to the op-log.
	private localSentOnSocket = false;
	private catchUpOwed = false;
	// Edits that were owed went out (a reconnect's catch-up, the repair after a
	// barrier_ack ok:false, or typing buffered before the first cursor frame)
	// and no barrier covering the latest local send has been answered OK since
	// (BUG-3556, BUG-5367). Sending clears the flags above, but until that
	// answer the server may not hold those edits.
	private resendUnconfirmed = false;
	// The barrier that clears `localSentOnSocket` (BUG-3523): once the local
	// sends go quiet, or have gone on for BARRIER_MAX_WAIT_MS, one `barrier`
	// control frame goes out; the server answers it
	// after every frame sent before it has been persisted, and an OK ack
	// covering every local send so far means the socket carries nothing of
	// ours the op-log could be missing. A server that never answers (one older
	// than the barrier) leaves the tab owing the catch-up, which is the safe
	// default.
	private localSendSeq = 0;
	private barrierN = 0;
	private barrierPending: { n: number; covers: number } | null = null;
	private barrierTimer: ReturnType<typeof setTimeout> | undefined;
	// When the first local send that no barrier covers yet went out, or null
	// (BUG-5590).
	private uncoveredSince: number | null = null;
	// When the oldest barrier still waiting for an answer went out, or null
	// (BUG-5364): a server that cannot vouch for this tab's writes holds the
	// answer back, and later barriers must not restart the wait.
	private barrierWaitSince: number | null = null;
	private static readonly MAX_PRE_ANCHOR_UPDATES = 1000;

	/**
	 * Tracks whether the server has applied a sync update to our
	 * Y.Doc (replay binary or live peer op). Distinguishes
	 * "Y.Doc has remote-derived state" (suspect on cursor=0
	 * because the server's op-log is now empty — points to a
	 * mid-session prune) from "Y.Doc has only local pre-anchor
	 * edits" (safe — those were typed locally and the buffer
	 * holds them for replay on anchor) (TASK-1319).
	 */
	private remoteSyncApplied = false;
	private firstSyncDone = false;

	private ws: WebSocket | null = null;
	private readonly WebSocketImpl: typeof WebSocket;
	private readonly random: () => number;
	private readonly onApplierRequest?: ApplierRequestHandler;
	private readonly onApplierPatch?: ApplierPatchHandler;
	private readonly onForceRefresh?: ForceRefreshHandler;
	private readonly onOpLogCursor?: (opLogID: number) => void;
	private readonly onConfirmed?: () => void;
	private readonly onLocalSend?: () => void;
	private readonly onRemoteChange?: () => void;
	/**
	 * items.content generation the Y.Doc was seeded from, announced as
	 * `?content_seq=` on every (re)connect (BUG-2264). Constant per provider.
	 */
	private readonly contentSeq: number;
	private destroyed = false;
	private reconnectAttempts = 0;
	private reconnectTimer: ReturnType<typeof setTimeout> | undefined;
	private syncGraceTimer: ReturnType<typeof setTimeout> | undefined;

	private readonly handleDocUpdate: (update: Uint8Array, origin: unknown) => void;
	private readonly handleAwarenessUpdate: (changes: { added: number[]; updated: number[]; removed: number[] }, origin: unknown) => void;
	private readonly handleBeforeUnload: () => void;
	private readonly handleVisibilityChange: () => void;
	private readonly handleOnline: () => void;
	private readonly handleOffline: () => void;

	constructor(itemID: string, ydoc: Y.Doc, options: CollabProviderOptions = {}) {
		this.itemID = itemID;
		this.ydoc = ydoc;
		this.awareness = new awarenessProtocol.Awareness(ydoc);

		this.WebSocketImpl = options.WebSocketImpl ?? globalThis.WebSocket;
		this.random = options.random ?? Math.random;
		this.onApplierRequest = options.onApplierRequest;
		this.onApplierPatch = options.onApplierPatch;
		this.onForceRefresh = options.onForceRefresh;
		this.onOpLogCursor = options.onOpLogCursor;
		this.onConfirmed = options.onConfirmed;
		this.onLocalSend = options.onLocalSend;
		this.onRemoteChange = options.onRemoteChange;
		this.contentSeq = options.contentSeq ?? 0;
		// Restore the per-tab cursor BEFORE the first connect. The
		// `since=<id>` query string is appended in connect() each
		// time so a reconnect after some live edits announces a
		// fresher cursor than the page-load value.
		//
		// **Cursor invariant**: lastOpLogID > 0 IFF Y.Doc has applied
		// server-acked ops. The Y.Doc isn't persisted across page
		// reload — every `new CollabProvider(itemID, new Y.Doc(), ...)`
		// mints an empty Y.Doc. A non-zero stored cursor against a
		// fresh empty Y.Doc would announce `?since=N`, the server
		// would replay only id > N, and the client would be missing
		// rows 1..N from its Y.Doc. Reset the stored cursor to 0 in
		// that case so the server replays from scratch (TASK-1319).
		const storedCursor = readStoredCursor(itemID);
		const ydocStateVector = Y.encodeStateVector(ydoc);
		// An empty Y.Doc's state vector is the single VARINT 0 byte
		// (0x00); anything longer means at least one client id has
		// state.
		const ydocIsEmpty = ydocStateVector.length <= 1;
		if (storedCursor > 0 && ydocIsEmpty) {
			clearStoredCursor(itemID);
			this.lastOpLogID = 0;
		} else {
			this.lastOpLogID = storedCursor;
		}
		// `url` is the BASE URL (no `since=` appended). connect()
		// re-derives the connect URL on every attempt so the
		// `since=<id>` parameter reflects the current cursor. Test
		// callers passing `options.url` get to override with their
		// own URL — the test stub doesn't care about the cursor
		// query string, and re-deriving from a custom URL would be
		// wrong (we'd append `since=` to whatever they provided).
		this.url = options.url ?? defaultCollabBaseUrl(itemID);

		this.handleDocUpdate = (update, origin) => {
			// Every change to the doc, local or applied from the server, moves
			// the version the crash-draft keeper checks before serializing
			// (TASK-3606). Counted before the echo skip below on purpose.
			this.docVersion++;
			// BUG-3850 (decision baa63dc3): remote updates alone, so a
			// crash draft can tell its base predates a collaborator's change.
			if (origin === this) this.remoteDocVersion++;
			// Skip ops that came from us applying a server message —
			// otherwise we'd echo every remote keystroke back to the
			// server (which would persist + rebroadcast it again).
			if (origin === this) {
				if (this.firstSyncDone) {
					try {
						this.onRemoteChange?.();
					} catch (err) {
						console.warn('collab: remote change handler threw', err);
					}
				}
				return;
			}
			// Cursor-anchor gate (TASK-1319). If the
			// server has not yet confirmed our position in its op-log
			// (no op_log_cursor frame received in this session), our
			// Y.Doc may be populated by replay binaries whose
			// trailing cursor frame got lost to a network blip.
			// Sending local edits in that state lets the server
			// append + originator-cursor back, after which the next
			// flush would carry an "anchored" cursor and pass the
			// server's MIN check — overwriting items.content with
			// markdown derived from the stale-Y.Doc base. Buffer
			// edits locally instead; when a cursor arrives (or the
			// provider rebuilds via force_refresh), the next user
			// input fires handleDocUpdate again and we send normally.
			//
			// The trade-off: if a network blip persists indefinitely,
			// local edits sit in the editor but never reach the
			// server. That's acceptable — the user is offline either
			// way; the provider's reconnect loop will eventually
			// either (a) resync and propagate, or (b) trigger
			// force_refresh and the user gets a clean rebuild.
			if (!this.cursorAnchored) {
				// Buffer for replay on anchor.
				// Yjs updates are causal — silently dropping one
				// keystroke makes later ops reference structs no
				// peer can resolve. Saving them ensures the full
				// chain reaches the server once it confirms our
				// position.
				if (this.preAnchorUpdates.length >= CollabProvider.MAX_PRE_ANCHOR_UPDATES) {
					// Pathological case: anchor never arrives. The
					// buffer would grow unbounded. Destroy this
					// provider SYNCHRONOUSLY before invoking the
					// recovery callback so a late op_log_cursor
					// can't anchor and flush the partial buffer
					// (the dropped prefix would reintroduce the
					// causal-missing-update bug) (TASK-1319).
					console.warn(
						'collab: pre-anchor buffer overflow; triggering recovery',
					);
					clearStoredCursor(this.itemID);
					this.lastOpLogID = 0;
					this.preAnchorUpdates = [];
					this.destroy();
					try {
						this.onForceRefresh?.();
					} catch (err) {
						console.warn('collab: onForceRefresh threw on overflow', err);
					}
					return;
				}
				this.preAnchorUpdates.push(update);
				this.unsentLocalEdits = true;
				return;
			}
			const enc = encoding.createEncoder();
			encoding.writeVarUint(enc, MESSAGE_SYNC);
			syncProtocol.writeUpdate(enc, update);
			// TASK-2199: a closed socket drops this frame (send() queues
			// nothing); the reconnect's catch-up frame carries it instead.
			if (!this.socketOpen()) this.unsentLocalEdits = true;
			else this.markLocalSent();
			this.send(encoding.toUint8Array(enc));
		};

		this.handleAwarenessUpdate = (changes, _origin) => {
			// OUR client only (TASK-2206). Peers' entries arrive here too (applied
			// from the server, or reaped locally on timeout or disconnect), and
			// re-sending them made the server see other users' client IDs on
			// this connection, so it could not tell whose presence a closing
			// connection carried. It also doubled awareness traffic.
			const ids = [...changes.added, ...changes.updated, ...changes.removed].filter(
				(id) => id === this.ydoc.clientID
			);
			if (ids.length === 0) return;
			const enc = encoding.createEncoder();
			encoding.writeVarUint(enc, MESSAGE_AWARENESS);
			encoding.writeVarUint8Array(
				enc,
				awarenessProtocol.encodeAwarenessUpdate(this.awareness, ids),
			);
			this.send(encoding.toUint8Array(enc));
		};

		this.handleBeforeUnload = () => {
			// Tell peers we're gone so cursor ghosts disappear promptly
			// instead of waiting for the awareness-state-timeout to
			// reap us.
			awarenessProtocol.removeAwarenessStates(
				this.awareness,
				[this.ydoc.clientID],
				'window unload',
			);
		};

		// Mobile-survival listeners (TASK-1265 / PLAN-1248). Mobile is
		// the known-fragile WS environment: iOS Safari can suspend the
		// JS runtime in the background, the OS may silently drop the
		// connection, and the user expects the editor to "just work"
		// when they swipe back to the tab.
		this.handleVisibilityChange = () => {
			if (typeof document === 'undefined') return;
			if (document.visibilityState !== 'visible') return;
			// Tab returned to foreground. Force a reconnect even if
			// the socket reports OPEN: iOS Safari (and other mobile
			// suspends) can silently kill the WS transport, leaving
			// `readyState === OPEN` until the next send fails.
			// `forceReconnect()` always closes + reconnects from a
			// clean slate. The 30s backoff ceiling would otherwise
			// dominate UX after a long iOS Safari background period.
			this.forceReconnect();
		};
		this.handleOnline = () => {
			// Network came back. Cancel any pending backoff timer
			// and try connecting now instead of waiting for the next
			// scheduled tick. The current `reconnectAttempts` counter
			// is preserved — a failing online-recovery attempt should
			// honour prior failures' backoff, not reset to zero.
			this.forceReconnect();
		};
		this.handleOffline = () => {
			// We lost network connectivity. Surface the offline state
			// immediately so the badge doesn't claim 'synced' while
			// no traffic is moving, and tear down the live socket so
			// no in-flight sync frame can flip `synced/state` back
			// after the offline event lands. closeSocket() removes
			// the message listener (so onMessage can't process a
			// stale syncStep2) AND removes the close listener (so
			// scheduleReconnect won't fire from the natural close);
			// we therefore have to inline our own scheduleReconnect
			// call.
			this.state = 'offline';
			if (this.ws) {
				this.closeSocket(1000, 'network-offline');
				this.runDisconnectCleanup({ demoteState: false });
				// Keep the backoff alive in case the 'online' event
				// never fires (some browsers / edge cases) — the
				// connect() inside scheduleReconnect will keep
				// failing while truly offline and will succeed once
				// the network is back. De-dup any existing timer to
				// avoid leaking parallel backoffs.
				if (this.reconnectTimer !== undefined) {
					clearTimeout(this.reconnectTimer);
					this.reconnectTimer = undefined;
				}
				this.scheduleReconnect();
			} else {
				// No live socket — still kill any stray sync-grace
				// timer so it can't fire and contradict 'offline'.
				clearTimeout(this.syncGraceTimer);
				this.syncGraceTimer = undefined;
			}
		};

		this.ydoc.on('update', this.handleDocUpdate);
		this.awareness.on('update', this.handleAwarenessUpdate);

		if (typeof window !== 'undefined') {
			window.addEventListener('beforeunload', this.handleBeforeUnload);
			window.addEventListener('online', this.handleOnline);
			window.addEventListener('offline', this.handleOffline);
		}
		if (typeof document !== 'undefined') {
			document.addEventListener('visibilitychange', this.handleVisibilityChange);
		}

		this.connect();
	}

	/**
	 * Cancel any pending backoff timer, tear down any existing
	 * socket (including an apparently-OPEN one), and try connecting
	 * fresh. Idempotent. Safe to call when destroyed (no-op).
	 *
	 * The motivating case for "even when OPEN" is iOS Safari (and
	 * similar mobile suspends): the OS can silently kill the WS
	 * transport while leaving JS state intact, so `readyState` may
	 * read OPEN long after the connection is dead. The browser only
	 * notices on the next send → eventual close, by which time the
	 * user has been staring at a stale "Synced" badge for seconds.
	 * On visibility-resume / online events we therefore close
	 * unconditionally and reconnect from a clean slate.
	 *
	 * `closeSocket()` removes the close listener BEFORE calling
	 * `ws.close()`, which means `onClose`'s bookkeeping (clearing
	 * `connected` / `syncGraceTimer`, dropping stale peer awareness)
	 * never runs. We have to do that bookkeeping inline — but
	 * deliberately skip the `scheduleReconnect()` step, because the
	 * explicit `connect()` call below replaces it.
	 */
	private forceReconnect(): void {
		if (this.destroyed) return;

		if (this.reconnectTimer !== undefined) {
			clearTimeout(this.reconnectTimer);
			this.reconnectTimer = undefined;
		}

		if (this.ws) {
			this.closeSocket(1000, 'force-reconnect');
			this.runDisconnectCleanup({ demoteState: true });
		}

		this.connect();
	}

	/**
	 * Cleanup shared by `onClose` and the paths that bypass it via
	 * `closeSocket()` (which removes the close listener before calling
	 * `ws.close()`): `forceReconnect`, `handleOffline`, plus any
	 * future teardown that needs the same end state.
	 *
	 * - Always: clear `connected`, kill the per-open syncGraceTimer,
	 *   drop stale non-self awareness so peer cursors don't linger.
	 * - With `demoteState: true`: also mirror `onClose`'s state demote
	 *   (keep 'offline' sticky; otherwise pre-sync→'connecting',
	 *   post-sync→'reconnecting'). `handleOffline` skips this because
	 *   it has already set state='offline' explicitly.
	 *
	 * Extracted as a helper so a future
	 * teardown path doesn't drift out of sync.
	 */
	private runDisconnectCleanup(opts: { demoteState: boolean }): void {
		// BUG-3523: a socket that carried a local update owes the next one a
		// catch-up, whatever the reason it closed.
		if (this.localSentOnSocket) this.catchUpOwed = true;
		this.localSentOnSocket = false;
		clearTimeout(this.barrierTimer);
		this.barrierTimer = undefined;
		this.uncoveredSince = null;
		this.barrierPending = null;
		this.barrierWaitSince = null;
		this.connected = false;
		clearTimeout(this.syncGraceTimer);
		this.syncGraceTimer = undefined;
		if (opts.demoteState && this.state !== 'offline') {
			this.state = this.synced ? 'reconnecting' : 'connecting';
		}
		const peerIds: number[] = [];
		this.awareness.getStates().forEach((_state, clientID) => {
			if (clientID !== this.ydoc.clientID) peerIds.push(clientID);
		});
		if (peerIds.length > 0) {
			awarenessProtocol.removeAwarenessStates(this.awareness, peerIds, this);
		}
	}

	/** Cleanly close the WS, unbind doc/awareness handlers, and
	 *  prevent further reconnect attempts. Safe to call more than
	 *  once; idempotent. */
	destroy(): void {
		if (this.destroyed) return;
		this.destroyed = true;

		if (this.reconnectTimer !== undefined) {
			clearTimeout(this.reconnectTimer);
			this.reconnectTimer = undefined;
		}
		clearTimeout(this.syncGraceTimer);
		this.syncGraceTimer = undefined;
		clearTimeout(this.barrierTimer);
		this.barrierTimer = undefined;
		this.uncoveredSince = null;

		// Best-effort presence cleanup before tearing the socket down.
		// If we're already disconnected the awareness send is a no-op.
		awarenessProtocol.removeAwarenessStates(
			this.awareness,
			[this.ydoc.clientID],
			'destroy',
		);

		this.ydoc.off('update', this.handleDocUpdate);
		this.awareness.off('update', this.handleAwarenessUpdate);
		this.awareness.destroy();

		if (typeof window !== 'undefined') {
			window.removeEventListener('beforeunload', this.handleBeforeUnload);
			window.removeEventListener('online', this.handleOnline);
			window.removeEventListener('offline', this.handleOffline);
		}
		if (typeof document !== 'undefined') {
			document.removeEventListener('visibilitychange', this.handleVisibilityChange);
		}

		this.closeSocket(1000, 'destroyed');
		this.connected = false;
	}

	private connect(): void {
		if (this.destroyed) return;

		let ws: WebSocket;
		try {
			ws = new this.WebSocketImpl(this.connectUrl());
		} catch (err) {
			// Construction can throw on a malformed URL; reschedule
			// instead of swallowing — same surface the runtime would
			// hit on a failed handshake.
			this.scheduleReconnect();
			console.warn('collab: WebSocket construction failed', err);
			return;
		}

		ws.binaryType = 'arraybuffer';

		ws.addEventListener('open', this.onOpen);
		ws.addEventListener('message', this.onMessage);
		ws.addEventListener('close', this.onClose);
		ws.addEventListener('error', this.onError);

		this.ws = ws;
	}

	private readonly onOpen = (): void => {
		this.connected = true;
		// Public state ONLY moves on real progress: an OPEN socket
		// alone is not progress (a flaky proxy can OPEN→CLOSE-before-
		// sync repeatedly). State stays at whatever the most recent
		// close handler set it to (or 'connecting' on first attempt)
		// until the sync handshake or grace timer below flips it to
		// 'synced'. Specifically:
		//   - 'offline' stays 'offline' (don't flicker to 'connecting'
		//     until the proxy actually delivers a sync).
		//   - 'connecting'/'reconnecting' stay as-is, awaiting sync.
		// 'synced' is unreachable here in practice because onClose
		// always demotes it before scheduling a reconnect, so we
		// don't need an explicit guard.
		// NB: reconnectAttempts is also NOT reset here — same reason.
		// Reset is owned by the actual-sync paths (syncStep2 branch +
		// completeSync).

		this.replayComplete = false;
		this.seedGranted = false;
		this.seedByElection = false;
		// Initial syncStep1: send our current state vector. Server
		// replays the op-log (which contains all prior peer ops) so
		// we end up with a converged Y.Doc. The server itself doesn't
		// reply with a step2 — the dumb-relay design lets the
		// replayed ops + any concurrent peer's responses do the work.
		const enc = encoding.createEncoder();
		encoding.writeVarUint(enc, MESSAGE_SYNC);
		syncProtocol.writeSyncStep1(enc, this.ydoc);
		this.send(encoding.toUint8Array(enc));

		// Push our current Y.Doc state as a single update. This is
		// how local-only edits made while disconnected reach the
		// server: handleDocUpdate's `send()` is a no-op when the
		// socket is closed (no buffering), so without this catch-up
		// frame those ops would never persist or broadcast on
		// reconnect. Yjs CRDT updates are idempotent — when the
		// server already has these ops via op-log replay this is a
		// harmless no-op for peers. For very large docs this is
		// wasteful and TASK-1265's mobile-reconnect work can replace
		// it with a buffered-queue approach; for v1 the simplicity
		// wins.
		//
		// **Skip when the session is unanchored** (cursorAnchored
		// false). A non-empty Y.Doc with no server-acked cursor is
		// a known-stale combination (network blip during the
		// post-replay cursor write left us holding replay-applied
		// state that the server may have since pruned). Sending
		// Y.encodeStateAsUpdate in that case can resurrect ops the
		// server has pruned and corrupt items.content on the next
		// flush. The server's replay (and the lazy-seed path's
		// items.content fallback) repopulates Y.Doc canonically;
		// we don't need to push our state to recover.
		//
		// Anchored at cursor=0 IS valid — that's the legitimate
		// 'server has nothing in op-log yet' case. Local edits
		// made during a brief offline window before reconnect
		// MUST go out via this catch-up path; gating on
		// `lastOpLogID > 0` instead would leave them stranded.
		//
		// **And only when something of ours can be missing** (BUG-3523): an
		// edit made while no socket was open, or a local update sent on a
		// socket that then closed. Sending the whole document on every
		// reconnect appended a full copy to the op-log each time (a laptop
		// wake, a network blip), which the materializer then had to replay.
		if (this.cursorAnchored && (this.unsentLocalEdits || this.catchUpOwed)) {
			this.sendCatchUp();
		}

		// Broadcast our local awareness state (if any) so peers see
		// us right away. With no local state set this is a no-op.
		//
		// Re-set rather than re-sent (TASK-2206): setLocalState advances our
		// clock, and the update handler sends it. When this connection's
		// predecessor dropped, the server told peers we left at our last clock
		// + 1; re-announcing at the SAME clock would be ignored, leaving us
		// invisible to them until the next heartbeat.
		const localState = this.awareness.getLocalState();
		if (localState !== null) {
			this.awareness.setLocalState(localState);
		}

		// Safety net (BUG-3240): the post-replay op_log_cursor frame, not a
		// timer, is what completes the sync (see handleControlMessage). If it
		// never arrives, complete anyway so the doc is not stuck, fall back to
		// the lazy seed's awareness election, and tell the server, which logs
		// it.
		clearTimeout(this.syncGraceTimer);
		const netWs = this.ws;
		this.syncGraceTimer = setTimeout(() => {
			if (this.replayComplete) return;
			console.warn('collab: no post-replay op_log_cursor within the safety net; completing sync without it');
			if (netWs && netWs === this.ws && netWs.readyState === WebSocket.OPEN) {
				try {
					netWs.send(JSON.stringify({ type: 'sync_safety_net' }));
				} catch {
					// Reporting is best effort.
				}
			}
			this.completeSync(true);
		}, SYNC_SAFETY_NET_MS);
	};

	private readonly onMessage = (e: MessageEvent): void => {
		const data = e.data;

		// TextMessage frames carry JSON control envelopes (today:
		// `applier_request` from the designated-applier protocol).
		// Mirrors the server's read-loop branching in
		// `internal/collab/room.go`.
		if (typeof data === 'string') {
			// Pin the source socket so a force-reconnect (TASK-1265)
			// during the awaited applier handler doesn't ack on a
			// different connection — the server keys pending acks by
			// the conn that delivered the request. `e.currentTarget`
			// is the socket the listener was bound to, which is more
			// strictly correct than reading `this.ws` (the latter is
			// also our current socket, but only by current invariant).
			this.handleControlMessage(data, e.currentTarget as WebSocket | null);
			return;
		}

		if (!(data instanceof ArrayBuffer) || data.byteLength === 0) return;

		const decoder = decoding.createDecoder(new Uint8Array(data));
		const messageType = decoding.readVarUint(decoder);

		switch (messageType) {
			case MESSAGE_SYNC: {
				const enc = encoding.createEncoder();
				encoding.writeVarUint(enc, MESSAGE_SYNC);
				const subtype = syncProtocol.readSyncMessage(decoder, enc, this.ydoc, this);
				// Mark that the server applied an UPDATE to our
				// Y.Doc, NOT just a sync handshake. syncStep1 only
				// carries a state vector — it doesn't apply state
				// — so flagging it would false-positive the
				// cursor=0 + non-empty-Y.Doc safety check on a
				// peer's syncStep1 arriving pre-anchor. Only the
				// step2 / update subtypes mutate Y.Doc state.
				if (
					subtype === syncProtocol.messageYjsSyncStep2 ||
					subtype === syncProtocol.messageYjsUpdate
				) {
					this.remoteSyncApplied = true;
				}
				// readSyncMessage writes a reply only when the inbound
				// frame was a syncStep1 (encoder gets a syncStep2
				// payload appended). For step2 / update there's no
				// reply — encoder still has the leading message-type
				// byte (length == 1) and we skip the send.
				if (encoding.length(enc) > 1) {
					// readSyncMessage writes a reply only on
					// inbound syncStep1 (the encoder gets a
					// syncStep2 payload appended). Suppress that
					// reply while the session is unanchored — the
					// reply embeds our current Y.Doc state, and
					// pushing it pre-anchor would let stale
					// Y.Doc state reach the server before the
					// cursor=0 + remoteSyncApplied force_refresh
					// recovery has a chance to fire. The peer
					// will pick up our state via the buffered
					// pre-anchor flush once the cursor anchors,
					// or via the lazy-seed rebuild after
					// force_refresh (TASK-1319).
					if (this.cursorAnchored) {
						this.send(encoding.toUint8Array(enc));
					}
				}
				if (subtype === syncProtocol.messageYjsSyncStep2) {
					this.synced = true;
					if (this.connected) {
						this.state = 'synced';
						// Successful sync — reset the backoff counter
						// so a subsequent disconnect starts fresh.
						this.reconnectAttempts = 0;
					}
				}
				break;
			}
			case MESSAGE_AWARENESS: {
				awarenessProtocol.applyAwarenessUpdate(
					this.awareness,
					decoding.readVarUint8Array(decoder),
					this,
				);
				break;
			}
			default:
				// Unknown / future message type — silently ignore so
				// older clients survive a server that grows new
				// envelope types.
				break;
		}
	};

	/** Mark this connection's replay applied and the doc synced (BUG-3240). */
	private completeSync(bySafetyNet: boolean): void {
		this.firstSyncDone = true;
		clearTimeout(this.syncGraceTimer);
		this.syncGraceTimer = undefined;
		if (bySafetyNet) this.seedByElection = true;
		this.replayComplete = true;
		if (!this.synced) this.synced = true;
		if (this.connected) {
			this.state = 'synced';
			// A successful sync: reset the backoff so a later disconnect
			// starts fresh.
			this.reconnectAttempts = 0;
		}
	}

	private handleControlMessage(raw: string, sourceWs: WebSocket | null): void {
		let msg: {
			type?: string;
			request_id?: string;
			markdown?: string;
			/** PLAN-3578: a patch, sent only to a patch-capable tab, instead of markdown. */
			patch_id?: string;
			edits?: { old: string; new: string; line_hint?: number }[];
			/** BUG-3542: refuse rather than apply while edits are unconfirmed. */
			guarded?: boolean;
			expires_at_millis?: number;
			op_log_id?: number;
			seed?: boolean;
			n?: number;
			ok?: boolean;
		};
		try {
			msg = JSON.parse(raw);
		} catch {
			console.warn('collab: dropping malformed control message');
			return;
		}

		switch (msg.type) {
			case 'barrier_ack': {
				// BUG-3523. Only the current socket's latest barrier counts.
				if (sourceWs !== this.ws) return;
				const pending = this.barrierPending;
				if (!pending || typeof msg.n !== 'number') return;
				// A failure reported for an earlier barrier counts as well
				// (BUG-5364): the server answers a held barrier late, so the
				// answer can cross a newer barrier on the wire, and that one's
				// OK does not repeat the loss.
				const late = msg.n < pending.n && msg.ok === false;
				if (msg.n !== pending.n && !late) return;
				if (!late) this.barrierPending = null;
				if (msg.ok !== true) {
					// Something this tab sent is missing from the op-log: an
					// append failed on this socket, or the server dropped it
					// while it could not re-check this tab's access. Repair it
					// now, while the tab is alive: the catch-up carries the
					// whole document and gets a barrier of its own.
					console.warn(
						`collab: the server reported edits it did not store for item ${this.itemID}; resending the document`,
					);
					this.resendUnconfirmed = true;
					if (!late) this.barrierWaitSince = null;
					this.sendCatchUp();
					return;
				}
				// A local send after this barrier has its own barrier coming.
				if (this.localSendSeq === pending.covers) {
					this.localSentOnSocket = false;
					this.resendUnconfirmed = false;
					this.barrierWaitSince = null;
					if (!this.editsMayBeMissing) {
						try {
							this.onConfirmed?.();
						} catch (err) {
							console.warn('collab: onConfirmed handler threw', err);
						}
					}
				} else if (!this.barrierOverdue) {
					// Answered in time: the later send's barrier has its own
					// wait. An overdue one stays at risk until an answer
					// covers everything sent.
					this.barrierWaitSince = null;
				}
				return;
			}
			case 'op_log_cursor': {
				// TASK-1319: server announces the highest persisted
				// op-log id we should now consider applied. Persist
				// per-tab so a reconnect (or page reload) can
				// announce `?since=<id>` and either get a delta
				// replay or a force_refresh.
				if (typeof msg.op_log_id !== 'number' || !Number.isFinite(msg.op_log_id)) {
					console.warn('collab: op_log_cursor missing op_log_id');
					return;
				}
				if (msg.op_log_id < 0) return;
				// Pre-anchor sanity check: cursor=0 means the
				// server's op-log is currently empty. If this Y.Doc
				// already has state at this moment, those ops came
				// from somewhere — almost certainly replay binaries
				// from a previous connection within this provider's
				// life that didn't reach the post-replay cursor
				// frame, followed by a server-side prune
				// (PruneAndApply, schema rebuild, dormant GC) during
				// our disconnect. Letting this anchor would mark a
				// stale Y.Doc as authoritative; the next send-on-open
				// or flush would resurrect pre-prune state and
				// overwrite canonical items.content.
				//
				// Trigger force-refresh recovery instead (TASK-1319).
				if (!this.cursorAnchored && msg.op_log_id === 0 && this.remoteSyncApplied) {
					// Remote replay binaries reached us before this
					// cursor=0 frame, but the server now reports an
					// empty op-log — a prune happened mid-session.
					// Y.Doc holds pre-prune state. Recover.
					//
					// We GATE on remoteSyncApplied so legitimate
					// local pre-anchor edits (user typed before the
					// initial cursor=0 of an empty op-log arrived)
					// don't trip this branch — those updates live in
					// preAnchorUpdates and will flush on anchor.
					console.warn(
						'collab: cursor=0 received against remote-applied Y.Doc; treating as force_refresh',
					);
					clearStoredCursor(this.itemID);
					this.lastOpLogID = 0;
					this.preAnchorUpdates = [];
					this.destroy();
					try {
						this.onForceRefresh?.();
					} catch (err) {
						console.warn(
							'collab: onForceRefresh threw on stale cursor=0',
							err,
						);
					}
					return;
				}
				// Anchor the session: any cursor frame — including
				// the initial post-replay cursor=0 against an empty
				// op-log — proves the server has finished its
				// replay-time view of the op-log. handleDocUpdate
				// gates on this so local edits can't propagate
				// before the server has weighed in.
				const wasAnchored = this.cursorAnchored;
				this.cursorAnchored = true;
				// Flush buffered pre-anchor updates in order so
				// causal Yjs ops aren't silently dropped — sending
				// only later updates would let the server (and
				// peers) miss intervening structs.
				if (!wasAnchored && this.preAnchorUpdates.length > 0) {
					const buffered = this.preAnchorUpdates;
					this.preAnchorUpdates = [];
					// TASK-2199: every buffered update goes out on this socket.
					if (this.socketOpen()) {
						this.unsentLocalEdits = false;
						// Sent is not stored, as in sendCatchUp (BUG-5367).
						this.resendUnconfirmed = true;
						this.markLocalSent();
					}
					for (const upd of buffered) {
						const enc = encoding.createEncoder();
						encoding.writeVarUint(enc, MESSAGE_SYNC);
						syncProtocol.writeUpdate(enc, upd);
						this.send(encoding.toUint8Array(enc));
					}
				}
				// BUG-3240: the connection's FIRST cursor frame is written after
				// every replay frame on this socket, and frames are handled in
				// order, so the replay is applied: the sync is complete. It also
				// says whether the server elected this connection the seeder.
				if (!this.replayComplete) {
					if (msg.seed === true) this.seedGranted = true;
					this.completeSync(false);
				}
				// Never regress the cursor: the server's INITIAL
				// post-replay cursor frame can in theory follow a
				// MORE-RECENT live op the previous incarnation
				// already wrote out (race window between the
				// async post-replay cursor write and a concurrent
				// AppendYjsUpdate that the bus already broadcast).
				// Taking the max guards against that.
				if (msg.op_log_id <= this.lastOpLogID) return;
				this.lastOpLogID = msg.op_log_id;
				writeStoredCursor(this.itemID, msg.op_log_id);
				// A page callback must not break the frame loop.
				try {
					this.onOpLogCursor?.(msg.op_log_id);
				} catch (err) {
					console.warn('collab: onOpLogCursor handler threw', err);
				}
				return;
			}
			case 'seed_grant': {
				// BUG-3240: the previous seeder left. The server sends this
				// through the room's ordered fan-out, so every op that seeder
				// sent has already been applied here.
				this.seedGranted = true;
				break;
			}
			case 'force_refresh': {
				// TASK-1319: server has decided we can't safely
				// continue (our `?since=<id>` was below MIN). Clear
				// the persisted cursor so a downstream rebuild
				// starts fresh, then notify the page so it can
				// recreate the editor on a clean Y.Doc.
				clearStoredCursor(this.itemID);
				this.lastOpLogID = 0;
				// Destroy this provider SYNCHRONOUSLY before
				// invoking the page-level handler. Without this,
				// the consumer's recovery path is async (e.g.
				// awaits an items.get refetch before swapping
				// providers); meanwhile our own onClose handler
				// schedules a reconnect that races the recovery,
				// re-opens with `?since=0`, and pushes
				// `Y.encodeStateAsUpdate` of the (still-stale)
				// local Y.Doc — recreating exactly the
				// stale-content corruption force_refresh was
				// meant to prevent. destroy() sets
				// `this.destroyed = true` so scheduleReconnect
				// short-circuits, removes window/document
				// listeners, and closes the socket.
				this.destroy();
				if (this.onForceRefresh) {
					try {
						this.onForceRefresh();
					} catch (err) {
						console.warn('collab: onForceRefresh threw', err);
					}
				} else {
					console.warn(
						'collab: received force_refresh but no onForceRefresh handler is installed; editor will be on stale state',
					);
				}
				return;
			}
			case 'applier_request': {
				if (msg.request_id && msg.patch_id && Array.isArray(msg.edits)) {
					this.handleApplierPatch(msg.request_id, msg.patch_id, msg.edits, msg.expires_at_millis ?? 0, sourceWs);
					return;
				}
				if (!msg.request_id || typeof msg.markdown !== 'string') {
					console.warn('collab: applier_request missing required fields');
					return;
				}
				if (!this.onApplierRequest) {
					// No handler installed — server falls back after timeout.
					return;
				}

				// Late-apply guard. The server stamps each applier_request
				// with an expires_at_millis specifically so backgrounded
				// tabs that wake up after the timeout don't overwrite
				// peers' newer edits with stale markdown. Check before
				// invoking the handler AND again before acking — the
				// handler is awaited and could span the deadline.
				const expiresAt = msg.expires_at_millis ?? 0;
				if (expiresAt > 0 && Date.now() > expiresAt) {
					console.warn('collab: dropping expired applier_request', msg.request_id);
					return;
				}

				// Durable persistence bracket (BUG-2276 residual 2). apply_start,
				// the SYNCHRONOUS setContent handler, and applier_ack are emitted
				// back-to-back on the SAME socket with NO await between them, so the
				// setContent Y.Doc frame is the only frame inside the (apply_start →
				// frame → applier_ack) bracket. That lets the server decide, from
				// DURABLE op-log state, whether the applier's edit persisted vs. was
				// dropped by a concurrent version-restore freeze — attribution a bare
				// op-log-advance watermark can't make (concurrent typing). The handler
				// is SYNCHRONOUS by type (P2): a Promise return could `await` between
				// apply_start and setContent and let a keystroke frame slip into the
				// bracket, so the type forbids it structurally.
				//
				// The bracket + ack MUST ride the socket that delivered the request —
				// the server keys pending state by conn, so a post-force-reconnect new
				// socket is silently ignored (server falls back after its timeout). If
				// the source socket is gone we apply NOTHING (no orphan bracket) and let
				// the server's fallback own the write.
				const applierSocketOK =
					!!sourceWs &&
					sourceWs === this.ws &&
					sourceWs.readyState === this.WebSocketImpl.OPEN;
				if (!applierSocketOK) {
					console.warn(
						'collab: applier source socket gone, skipping apply',
						msg.request_id,
					);
					return;
				}

				// BUG-3542: a GUARDED request (every external content write except
				// an explicit overwrite) is refused, not applied, while this tab
				// holds edits the server may not have stored: unsent, owed a
				// catch-up, or sent past the last barrier_ack (editsMayBeMissing,
				// BUG-3523). setContent would replace them. Sent INSTEAD of
				// apply_start, so no bracket opens and nothing is applied. Only a
				// server that sends `guarded` understands the refusal.
				if (msg.guarded === true && this.editsMayBeMissing) {
					sourceWs.send(
						JSON.stringify({
							type: 'applier_refuse',
							request_id: msg.request_id,
							reason: 'unconfirmed_edits',
						}),
					);
					return;
				}

				sourceWs.send(
					JSON.stringify({
						type: 'applier_apply_start',
						request_id: msg.request_id,
					}),
				);

				let applied = false;
				try {
					applied = this.onApplierRequest(msg.markdown, msg.request_id, expiresAt);
				} catch (err) {
					console.warn('collab: applier handler threw, treating as not-applied', err);
					applied = false;
				}

				if (!applied) return;
				if (expiresAt > 0 && Date.now() > expiresAt) {
					// Handler crossed the deadline. The server has likely retried or
					// fallen back; don't ack a late apply.
					console.warn('collab: applier_request acked too late, suppressing', msg.request_id);
					return;
				}

				sourceWs.send(
					JSON.stringify({
						type: 'applier_ack',
						request_id: msg.request_id,
					}),
				);
				return;
			}
			default:
				// Unknown / future control type — silently ignore so
				// older clients survive a server that grows new ones.
				return;
		}
	}

	/**
	 * PLAN-3578 step 2: apply a patch the server sent this tab. The same
	 * discipline as the markdown applier: the reply rides the socket that
	 * delivered the request; an expired request is dropped; and
	 * apply_start, the synchronous apply and applier_ack go out back to back.
	 * A refusal is sent INSTEAD of apply_start, so nothing is bracketed.
	 * Never refused for unsent typing: the patch applies to the document
	 * that holds it.
	 */
	/**
	 * TASK-3585: the patches this provider applied, by patch id, with the
	 * canonical before/after it reported. A patch the server sends AGAIN
	 * (its first ack was late, and the caller retried with its idempotency
	 * key) is re-acked from here and never applied twice: an insert-shaped
	 * edit would keep its anchor. The bodies are bounded, oldest first out;
	 * `appliedPatchIDs` is not.
	 */
	private readonly appliedPatches = new Map<string, { before: string; after: string }>();
	private static readonly APPLIED_PATCHES_MAX = 32;
	/**
	 * The id of every patch this provider applied, never evicted. One whose
	 * bodies are gone is refused with `already_applied`, not applied again.
	 */
	private readonly appliedPatchIDs = new Set<string>();

	private handleApplierPatch(
		requestID: string,
		patchID: string,
		edits: { old: string; new: string; line_hint?: number }[],
		expiresAt: number,
		sourceWs: WebSocket | null,
	): void {
		if (!this.onApplierPatch) return;
		if (expiresAt > 0 && Date.now() > expiresAt) {
			console.warn('collab: dropping expired patch request', requestID);
			return;
		}
		const ws = sourceWs;
		if (!ws || ws !== this.ws || ws.readyState !== this.WebSocketImpl.OPEN) {
			console.warn('collab: patch source socket gone, skipping', requestID);
			return;
		}
		const seen = this.appliedPatches.get(patchID);
		if (seen) {
			// Already applied on this document: an empty bracket (no frame) and
			// the original before/after.
			ws.send(JSON.stringify({ type: 'applier_apply_start', request_id: requestID }));
			ws.send(JSON.stringify({ type: 'applier_ack', request_id: requestID, before: seen.before, after: seen.after }));
			return;
		}
		if (this.appliedPatchIDs.has(patchID)) {
			ws.send(JSON.stringify({ type: 'applier_refuse', request_id: requestID, reason: 'already_applied' }));
			return;
		}
		let bracketOpened = false;
		let result: ReturnType<ApplierPatchHandler> = null;
		try {
			result = this.onApplierPatch(edits, requestID, expiresAt, () => {
				bracketOpened = true;
				ws.send(JSON.stringify({ type: 'applier_apply_start', request_id: requestID }));
			});
		} catch (err) {
			console.warn('collab: patch handler threw, treating as not-applied', err);
			return;
		}
		if (!result) return;
		if (!result.ok) {
			// A refusal after the bracket opened would contradict a frame already
			// sent; the server ignores it, so don't send it.
			if (bracketOpened) return;
			ws.send(
				JSON.stringify({
					type: 'applier_refuse',
					request_id: requestID,
					reason: result.reason,
					...(result.edit !== undefined ? { edit: result.edit } : {}),
					...(result.lines ? { lines: result.lines } : {}),
					...(result.line ? { line: result.line } : {}),
				}),
			);
			return;
		}
		// Remembered BEFORE the expiry check: a late apply still happened, and
		// a retry of it must not be applied again.
		this.appliedPatchIDs.add(patchID);
		this.appliedPatches.set(patchID, { before: result.before, after: result.after });
		if (this.appliedPatches.size > CollabProvider.APPLIED_PATCHES_MAX) {
			this.appliedPatches.delete(this.appliedPatches.keys().next().value!);
		}
		if (expiresAt > 0 && Date.now() > expiresAt) {
			console.warn('collab: patch acked too late, suppressing', requestID);
			return;
		}
		ws.send(JSON.stringify({ type: 'applier_ack', request_id: requestID, before: result.before, after: result.after }));
	}

	private readonly onClose = (): void => {
		// Shared cleanup with forceReconnect / handleOffline:
		// connected=false, syncGraceTimer cleared, peer awareness
		// dropped, and (with demoteState) the state demote that
		// preserves 'offline' across backoff retries while splitting
		// pre-sync→'connecting' from post-sync→'reconnecting'.
		this.runDisconnectCleanup({ demoteState: true });

		if (this.destroyed) return;

		// NB: do NOT reset reconnectAttempts based on `wasConnected`
		// here. Reaching OPEN is not proof of a real working session
		// (a flaky proxy can ESTABLISH then immediately CLOSE before
		// any sync frame lands); only `synced` is. The reset is owned
		// by the syncStep2 branch and the grace timer in onOpen — the
		// actual successful-sync edges of the state machine (TASK-1264).
		this.scheduleReconnect();
	};

	private readonly onError = (): void => {
		// Browsers fire 'close' immediately after 'error' on a failed
		// WS handshake; cleanup happens there. We just suppress the
		// default uncaught-error noise.
	};

	private scheduleReconnect(): void {
		if (this.destroyed) return;
		const step = Math.min(
			RECONNECT_MAX_MS,
			RECONNECT_BASE_MS * 2 ** this.reconnectAttempts,
		);
		// Equal jitter: half the step, plus a random share of the other half.
		const delay = step / 2 + this.random() * (step / 2);
		this.reconnectAttempts++;
		// Public state stays at the close-time variant
		// ('connecting' before any sync, 'reconnecting' after) until
		// we've burned through OFFLINE_THRESHOLD attempts; after that
		// the UX flips to 'offline' so the user knows it's not coming
		// back on its own. Provider keeps trying in the background.
		if (this.reconnectAttempts > OFFLINE_THRESHOLD) {
			this.state = 'offline';
		} else if (this.state !== 'offline') {
			this.state = this.synced ? 'reconnecting' : 'connecting';
		}
		this.reconnectTimer = setTimeout(() => {
			this.reconnectTimer = undefined;
			this.connect();
		}, delay);
	}

	private socketOpen(): boolean {
		return !!this.ws && this.ws.readyState === this.WebSocketImpl.OPEN;
	}

	/**
	 * Send the whole document as one update (TASK-1319 / TASK-2199), so every
	 * local edit is in it. On an open socket it settles what was owed; it is
	 * ours on this socket, so if this socket dies too the next one owes it
	 * again, until a barrier clears it (BUG-3523). Until then those edits also
	 * stay at risk (BUG-5367): sent is not stored.
	 */
	private sendCatchUp(): void {
		const enc = encoding.createEncoder();
		encoding.writeVarUint(enc, MESSAGE_SYNC);
		syncProtocol.writeUpdate(enc, Y.encodeStateAsUpdate(this.ydoc));
		if (this.socketOpen()) {
			this.unsentLocalEdits = false;
			this.catchUpOwed = false;
			this.resendUnconfirmed = true;
			this.markLocalSent();
		}
		this.send(encoding.toUint8Array(enc));
	}

	/**
	 * Whether some of this tab's edits may be missing from the server: made
	 * while no socket was open (`unsentLocalEdits`), or sent on a socket no
	 * barrier confirmed, the current one or one that closed (BUG-3523). A
	 * force_refresh discards the Y.Doc, so the page hands the tab's text back
	 * whenever this is true (BUG-3526); `unsentLocalEdits` alone missed an
	 * edit whose socket died before the server stored it.
	 */
	get editsMayBeMissing(): boolean {
		return this.unsentLocalEdits || this.catchUpOwed || this.localSentOnSocket;
	}

	/**
	 * Bumped by every update to the doc (TASK-3606): a cheap "has anything
	 * changed" signal, so a periodic reader can skip serializing an
	 * unchanged document. Not reactive; only compared by the reader.
	 */
	docVersion = 0;

	/** Bumped only by updates applied from a server message (BUG-3850). Not reactive. */
	remoteDocVersion = 0;

	/**
	 * Moves each time this tab's local updates go out on a socket (BUG-3850, decision a6380212):
	 * the server may hold them before any barrier says
	 * so. Not reactive.
	 */
	get localSentVersion(): number {
		return this.localSendSeq;
	}

	/**
	 * Whether closing or leaving the page now may lose edits (BUG-3556): made
	 * while no socket was open, sent on a socket that closed before the
	 * server confirmed them (`catchUpOwed`), resent and not yet confirmed
	 * (`resendUnconfirmed`), or covered by a barrier the server has not
	 * answered for BARRIER_OVERDUE_MS. An ordinary send still awaiting its
	 * barrier (at most BARRIER_MAX_WAIT_MS) is left out: that is every
	 * keystroke for a moment, and asking then would be noise. Never true
	 * while `editsMayBeMissing` is false.
	 */
	get editsAtRiskOnClose(): boolean {
		return this.unsentLocalEdits || this.catchUpOwed || this.resendUnconfirmed || this.barrierOverdue;
	}

	private get barrierOverdue(): boolean {
		return this.barrierWaitSince !== null && Date.now() - this.barrierWaitSince >= BARRIER_OVERDUE_MS;
	}

	/** A local update is going out on the open socket (BUG-3523). */
	private markLocalSent(): void {
		try {
			this.onLocalSend?.();
		} catch (err) {
			console.warn('collab: onLocalSend handler threw', err);
		}
		this.localSentOnSocket = true;
		this.localSendSeq++;
		const now = Date.now();
		this.uncoveredSince ??= now;
		const left = Math.max(0, this.uncoveredSince + BARRIER_MAX_WAIT_MS - now);
		clearTimeout(this.barrierTimer);
		this.barrierTimer = setTimeout(() => this.sendBarrier(), Math.min(BARRIER_IDLE_MS, left));
	}

	private sendBarrier(): void {
		this.barrierTimer = undefined;
		// Before the return below: a time left behind would make every later
		// send fire at once.
		this.uncoveredSince = null;
		const ws = this.ws;
		if (!this.localSentOnSocket || !ws || ws.readyState !== this.WebSocketImpl.OPEN) return;
		const n = ++this.barrierN;
		this.barrierPending = { n, covers: this.localSendSeq };
		this.barrierWaitSince ??= Date.now();
		try {
			ws.send(JSON.stringify({ type: 'barrier', n }));
		} catch {
			// The socket is going away; its close owes the catch-up.
		}
	}

	private send(data: Uint8Array): void {
		if (this.ws && this.ws.readyState === this.WebSocketImpl.OPEN) {
			// TS 6's lib.dom narrows WebSocket.send to require a buffer
			// view backed by ArrayBuffer (not SharedArrayBuffer). lib0's
			// `toUint8Array` returns the looser `Uint8Array<ArrayBufferLike>`,
			// which is functionally fine at runtime but trips the
			// type checker. Cast through BufferSource — the bytes are
			// always page-local.
			this.ws.send(data as unknown as BufferSource);
		}
	}

	/**
	 * Compute the URL to connect to on this attempt. The base URL
	 * is the (immutable) collab endpoint with `schema_version`
	 * already encoded; we additionally append `since=<id>` whenever
	 * `lastOpLogID > 0` so the server can:
	 *   - replay only the rows past our cursor (efficient resume), OR
	 *   - send `force_refresh` if our cursor is below MIN (rows
	 *     pruned out from under us) and close the conn.
	 *
	 * Skipping the param when `lastOpLogID === 0` matches the
	 * server's "treat as fresh client" branch and keeps test fixtures
	 * that hard-code the base URL working as-is.
	 */
	private connectUrl(): string {
		// `content_seq` (the items.content generation the Y.Doc was seeded from)
		// rides alongside `since` on every (re)connect so the server can
		// force_refresh a connection whose seed predates the last version restore
		// (BUG-2264). Both are omitted when 0, so test fixtures that hard-code the
		// base URL and fresh clients with no cursor/seq keep the bare base URL.
		const params: string[] = [];
		if (this.lastOpLogID > 0) params.push(`since=${this.lastOpLogID}`);
		if (this.contentSeq > 0) params.push(`content_seq=${this.contentSeq}`);
		// Announce durable-applier-bracket capability (BUG-2276 residual 2) only when
		// this tab can actually be a designated applier (an onApplierRequest handler is
		// installed). The server prefers electing bracket-capable conns and can confirm
		// their applier outcome durably against a concurrent version restore; a legacy
		// (non-announcing) conn is fail-safed instead of risking a clobber. Gating on
		// the handler keeps non-applier/read-only tabs on the bare base URL.
		if (this.onApplierRequest) params.push('applier_bracket=1');
		// PLAN-3578 step 2: only a tab that can apply a patch is ever sent one.
		if (this.onApplierPatch) params.push('patch_capable=1');
		if (params.length === 0) return this.url;
		const sep = this.url.includes('?') ? '&' : '?';
		return `${this.url}${sep}${params.join('&')}`;
	}

	private closeSocket(code: number, reason: string): void {
		const ws = this.ws;
		if (!ws) return;
		ws.removeEventListener('open', this.onOpen);
		ws.removeEventListener('message', this.onMessage);
		ws.removeEventListener('close', this.onClose);
		ws.removeEventListener('error', this.onError);
		try {
			if (ws.readyState === this.WebSocketImpl.OPEN || ws.readyState === this.WebSocketImpl.CONNECTING) {
				ws.close(code, reason);
			}
		} catch {
			// Already closed / never opened — nothing to do.
		}
		this.ws = null;
	}
}

function defaultCollabBaseUrl(itemID: string): string {
	if (typeof window === 'undefined' || typeof location === 'undefined') {
		throw new Error('CollabProvider: cannot derive URL outside the browser');
	}
	const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
	// Always announce the client's SCHEMA_VERSION (TASK-1268). The
	// server validates this BEFORE upgrading the WebSocket; a
	// mismatch returns an HTTP 400 so the user sees a real error
	// rather than a silently-degraded session. The server also uses
	// the per-item rebuild path internally if any persisted op-log
	// rows are stamped with an older version.
	//
	// `since=<id>` is NOT in the base URL; it's appended per-attempt
	// by `connectUrl()` so a reconnect after live edits announces the
	// freshest cursor available. Per TASK-1319.
	const params = new URLSearchParams({ schema_version: SCHEMA_VERSION });
	return `${proto}//${location.host}/api/v1/collab/${encodeURIComponent(itemID)}?${params.toString()}`;
}
