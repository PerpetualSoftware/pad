import { authStore } from '#lib/stores/auth.svelte.ts';
import { localIndex } from '#lib/stores/localIndex.svelte.ts';
import { notifySupportViewSignal } from '#lib/stores/workspacePersistence.ts';
import { SvelteSet } from 'svelte/reactivity';
import { probeRefusal, reconnectDelayMs, type RefusalScope } from './sseReconnect';
import { syncRequiredSpreadDelayMs } from './syncSpread';

// 'polling' (BUG-3320): this tab's workspace has no stream slot on an
// HTTP/1.1 page, so it reconciles on a timer instead of streaming.
export type SSEStatus = 'disconnected' | 'connected' | 'reconnecting' | 'unauthorized' | 'polling';

// ── Stream budget on HTTP/1.1 (BUG-3320) ────────────────────────────────────
// A browser allows 6 connections per host over HTTP/1.1, and every live
// stream holds one for good. Measured on BUG-3320: the user-scoped access
// stream plus one stream per distinct workspace leader filled the 6 at FIVE
// workspaces, and the next tab's first fetch never left the browser (a sixth
// tab could not load its HTML). So on an HTTP/1.1 page a workspace leader also
// needs one of STREAM_SLOTS browser-wide slots (navigator.locks, which is per
// origin and per browser profile, like the connection pool). Without one it
// POLLS: the same /items-changes reconcile a reconnect runs, every
// POLL_EVERY_MS, retrying for a slot each time. 1 access stream + 3 workspace
// streams leaves 2 connections for fetches.
//
// h2 and h3 multiplex every stream over one connection, so they have no such
// limit and take no slot: Cloud behind its proxy keeps a live stream in every
// tab. The one-stream-per-browser shape is IDEA-3498.
export const STREAM_SLOTS = 3;
export const POLL_EVERY_MS = 15_000;

/** True when this page was loaded over HTTP/1.x, where streams share the 6-per-host pool. */
export function streamBudgetApplies(): boolean {
	if (typeof performance === 'undefined' || typeof performance.getEntriesByType !== 'function') return false;
	const nav = performance.getEntriesByType('navigation')[0] as PerformanceNavigationTiming | undefined;
	// '' means the browser did not report it: no evidence of a pool limit, so
	// behave as before rather than poll on a guess.
	return (nav?.nextHopProtocol ?? '').toLowerCase().startsWith('http/1');
}

/**
 * Take a free browser-wide stream slot, or answer null when all are held.
 * The returned function releases it. Never waits: ifAvailable.
 */
async function tryTakeStreamSlot(): Promise<(() => void) | null> {
	for (let i = 0; i < STREAM_SLOTS; i++) {
		const release = await new Promise<(() => void) | null>((resolve) => {
			navigator.locks
				.request(`pad-sse-slot-${i}`, { ifAvailable: true }, (lock) => {
					if (!lock) {
						resolve(null);
						return;
					}
					return new Promise<void>((done) => resolve(() => done()));
				})
				.catch(() => resolve(null));
		});
		if (release) return release;
	}
	return null;
}

export interface ItemEvent {
	type: string;
	// NO `id` FIELD, DELIBERATELY. The server's SSE payload does carry one, and
	// this interface used to declare it as `number` — unread by anything in
	// web/src, which is the only reason it was harmless. Since BUG-2736 an
	// event id encodes the id space's incarnation in its VALUE (a base derived
	// from process start time), so ids are ~1.8e18 and past JavaScript's
	// MAX_SAFE_INTEGER: anything that read this field would have silently got a
	// rounded number. Resuming is EventSource's job — it captures and echoes
	// Last-Event-ID itself, as an opaque string — so the client never needs
	// the id. If you find yourself wanting it, take it as a string.
	workspace_id: string;
	item_id: string;
	title: string;
	collection: string;
	// STABLE collection identity on collection_updated events (BUG-2265). Slugs
	// are mutable/reusable and events replay, so clients MUST match these events
	// by `collection_id`, not `collection` (slug) — the slug is only for the
	// rename-navigation URL.
	collection_id?: string;
	// On a collection_updated RENAME, the collection's new slug (the event is
	// routed by the old slug). Absent for non-rename updates. BUG-2265.
	new_slug?: string;
	// On a collection_updated whose schema migration mutated item field values,
	// a SANITIZED reconcile flag (no per-item data) — the client triggers a
	// /items-changes deltaSync + refetches an open item. BUG-2265.
	items_changed?: boolean;
	actor: string;
	actor_name?: string;
	// True when the stream's authenticated subscriber performed the action; omitted otherwise.
	actor_is_viewer?: boolean;
	source: string;
	timestamp: number;
	// `seq` is the workspace-scoped monotonic mutation cursor of the
	// referenced item (PLAN-1343 / TASK-1358). Server stamps it on
	// item lifecycle events (created / updated / archived / restored)
	// so the local-first read model can apply contiguous deltas in
	// place and detect gaps that need a /items-changes backfill.
	// Optional because non-item events (workspace_updated,
	// comment_*, reaction_*) and legacy publishers omit it; clients
	// fall back to a generic deltaSync when missing.
	seq?: number;
}

type ItemEventCallback = (event: ItemEvent) => void;
type SyncRequiredCallback = () => void;

const ITEM_EVENTS = [
	'item_created',
	'item_updated',
	'item_archived',
	'item_restored',
	'workspace_updated',
	// Collection-row change (settings/schema/name/icon). Carries `collection`
	// (slug) but no `item_id`; ItemDetail / collection pages refresh their
	// independent Collection snapshot on it (BUG-2265 sibling broadcast).
	'collection_updated',
	'comment_created',
	'comment_updated',
	'comment_deleted',
	'reaction_added',
	'reaction_removed'
] as const;

// Cross-tab BroadcastChannel envelope. The leader tab fans events out
// via this channel so peer tabs in the same browser get live updates
// without opening their own EventSource (PLAN-1343 / TASK-1359).
type BCEnvelope =
	| { type: 'item_event'; event: ItemEvent }
	// `spread` marks the SERVER's `sync_required` (BUG-2761): the receiving
	// tab draws its OWN spread delay rather than dispatching at once, so N
	// tabs of one browser spread as well as N browsers. Without it the
	// envelope is an item-change reconcile, which is never spread.
	//
	// A FLAG on the existing type rather than a new type, for mixed bundles
	// after a deploy: a peer on an older bundle ignores the unknown member and
	// dispatches at once — unspread, but not lost. A new type would be
	// ignored outright, and nothing guarantees that tab another sync. The
	// other direction is the same shape: an older leader sends no flag, and a
	// newer peer answers at once.
	| { type: 'sync_required'; spread?: true }
	| { type: 'support_view'; expires_at: string }
	// `scope` comes with `unauthorized` only. Absent (an older leader) reads as
	// `session`, which removes nothing from an ordinary admin's cache.
	| { type: 'status'; status: SSEStatus; scope?: RefusalScope }
	// A newly-joined tab asks the current leader for its live status.
	// BroadcastChannel doesn't replay the leader's earlier `status`
	// message, so without this handshake a follower that opens after
	// the leader already connected would sit on its initial
	// `disconnected` value forever — surfacing as a bogus "Offline"
	// indicator while it's actually receiving live updates (TASK-2027).
	| { type: 'status_request' };

/** The server says what ended. Without that, assume only the session did. */
function unauthorizedScope(e: Event): RefusalScope {
	try {
		return JSON.parse((e as MessageEvent).data)?.scope === 'workspace' ? 'workspace' : 'session';
	} catch {
		return 'session';
	}
}

function supportViewExpiry(e: Event): string {
	try {
		const value = JSON.parse((e as MessageEvent).data)?.expires_at;
		return typeof value === 'string' ? value : '';
	} catch {
		return '';
	}
}

function createSSEService() {
	let status = $state<SSEStatus>('disconnected');
	let lastEventTime = $state<number>(0);
	let needsSync = $state<boolean>(false);
	let eventSource: EventSource | null = null;
	let currentWorkspace: string = '';
	const callbacks = new SvelteSet<ItemEventCallback>();
	const syncRequiredCallbacks = new SvelteSet<SyncRequiredCallback>();

	// Cross-tab BroadcastChannel for fan-out from the leader tab to
	// peer tabs. Every connected tab (leader OR peer) keeps the
	// channel open — the leader publishes events here, peers
	// subscribe. Null on browsers without BroadcastChannel support
	// (very old / non-browser environments — every tab becomes its
	// own leader and opens its own SSE).
	let bc: BroadcastChannel | null = null;

	// Resolves the leader lock when this tab is disconnecting (or
	// switching workspaces). Returning from the lock callback
	// releases the lock; another waiting tab then acquires it and
	// becomes the new leader. Null when this tab is not the leader.
	let releaseLeaderLock: (() => void) | null = null;

	// BUG-3320: the browser-wide stream slot this leader holds (HTTP/1.1
	// only), and the poll that stands in for a stream when it holds none.
	let releaseStreamSlot: (() => void) | null = null;
	let pollTimer: ReturnType<typeof setInterval> | null = null;
	// The leader is asking for a slot (an await inside the lock callback).
	let slotPending = false;
	// Bumped by disconnect(). A lock callback still awaiting its slot when the
	// tab disconnects (and maybe reconnects to the SAME workspace) must not
	// go on to stream: the workspace check alone cannot tell the two
	// connections apart.
	let leaderGeneration = 0;
	// A slot is kept through a reconnect ladder and an offline spell, on
	// purpose: the tab holds no connection meanwhile, and a blip should not
	// reshuffle which workspaces stream. It is released when the tab stops
	// leading (disconnect, a workspace switch, page unload) or loses access.

	function stopPolling() {
		if (pollTimer) {
			clearInterval(pollTimer);
			pollTimer = null;
		}
	}

	function releaseSlot() {
		if (releaseStreamSlot) {
			const release = releaseStreamSlot;
			releaseStreamSlot = null;
			release();
		}
	}

	/**
	 * Leader without a stream slot: reconcile on a timer. Each tick first
	 * tries for a slot (another workspace's tab may have closed), and opens a
	 * stream if it gets one; otherwise it runs the same /items-changes
	 * reconcile a reconnect runs, here and in this workspace's follower tabs.
	 */
	function startPolling(workspaceSlug: string) {
		stopPolling();
		status = 'polling';
		broadcast({ type: 'status', status: 'polling' });
		// The first-connect gap (BUG-2540) is covered at once, as a stream's
		// open would cover it.
		dispatchSyncRequired();
		broadcast({ type: 'sync_required' });
		pollTimer = setInterval(async () => {
			if (currentWorkspace !== workspaceSlug || !isLeader) {
				stopPolling();
				return;
			}
			const release = await tryTakeStreamSlot();
			if (currentWorkspace !== workspaceSlug || !isLeader || pollTimer === null) {
				release?.();
				return;
			}
			if (release) {
				stopPolling();
				releaseStreamSlot = release;
				pendingSyncOnConnect = true;
				openEventSource(workspaceSlug);
				return;
			}
			dispatchSyncRequired();
			broadcast({ type: 'sync_required' });
		}, POLL_EVERY_MS);
	}

	// True iff this tab currently holds the leader Web Lock.
	let isLeader = false;

	// ── Liveness (TASK-2197) ────────────────────────────────────────────────
	// A silently dead TCP connection never fires onerror, and the server's
	// keepalive used to be an SSE comment, which EventSource never surfaces, so
	// "Live" stayed up through a dead stream. The source now opens with
	// heartbeat=1 (a named `heartbeat` event every 30s) and every signal from
	// the CURRENT source stamps lastSignalAt. The watchdog compares that stamp
	// with the clock; it does not count its own ticks, so a background tab whose
	// timer runs late cannot trip it while events are still arriving.
	const HEARTBEAT_STALE_MS = 75_000; // 2.5 × the 30s heartbeat: one may be lost
	const WATCHDOG_EVERY_MS = 15_000;
	const ONLINE_JITTER_MS = 2_000;
	let lastSignalAt = 0;
	let watchdog: ReturnType<typeof setInterval> | null = null;
	// This tab closed its own source because the browser went offline; the
	// `online` handler reopens it.
	let closedForOffline = false;
	let onlineTimer: ReturnType<typeof setTimeout> | null = null;

	function stopWatchdog() {
		if (watchdog) {
			clearInterval(watchdog);
			watchdog = null;
		}
	}

	function cancelOnlineReopen() {
		if (onlineTimer) {
			clearTimeout(onlineTimer);
			onlineTimer = null;
		}
	}

	function dispatchItemEvent(data: ItemEvent) {
		lastEventTime = Date.now();
		for (const cb of callbacks) {
			cb(data);
		}
	}

	function dispatchSyncRequired() {
		needsSync = true;
		void localIndex.recheckSupportView(currentWorkspace);
		// An immediate dispatch SUBSUMES a spread one still pending: every
		// consumer answers by issuing a fresh request, and a request issued
		// now postdates the signal the timer is holding, so it covers it.
		// Firing the timer later would be a second resync for the same gap.
		cancelSpreadSync();
		for (const cb of syncRequiredCallbacks) {
			cb();
		}
	}

	// The pending spread dispatch, if any (BUG-2761). One per tab: a signal
	// arriving while it is pending folds into it rather than drawing again,
	// since one resync after the last signal covers them all.
	let spreadTimer: ReturnType<typeof setTimeout> | null = null;

	function cancelSpreadSync() {
		if (spreadTimer !== null) {
			clearTimeout(spreadTimer);
			spreadTimer = null;
		}
	}

	/**
	 * Answer a server `sync_required` after a random delay instead of at once
	 * — see syncSpread.ts for why and for the window. `needsSync` is set NOW,
	 * so a tab resume inside the window still sees that a sync is owed.
	 *
	 * Only the server's mass-coverage signal comes through here. Item-change
	 * reconciles (`items_bulk_updated`, a collection change that rewrote
	 * items) call dispatchSyncRequired directly and are never delayed.
	 *
	 * A tab RESUME inside the window syncs off `needsSync` and the timer still
	 * fires afterwards: one redundant resync, accepted. Letting
	 * the resume cancel the timer would be wrong, not just cheaper — the graph
	 * views listen to this dispatch and not to syncService, and a resume
	 * notifies only syncService's subscribers, so they would never refetch.
	 */
	function scheduleSpreadSync() {
		needsSync = true;
		if (spreadTimer !== null) return;
		spreadTimer = setTimeout(() => {
			spreadTimer = null;
			dispatchSyncRequired();
		}, syncRequiredSpreadDelayMs());
	}

	function broadcast(env: BCEnvelope) {
		if (!bc) return;
		try {
			bc.postMessage(env);
		} catch {
			/* swallow — closed channel or serialization error */
		}
	}

	function leaderElectionSupported(): boolean {
		return typeof navigator !== 'undefined' && 'locks' in navigator;
	}

	// What the last `unauthorized` was about, for a tab that joins after it.
	let refusalScope: RefusalScope = 'session';

	/**
	 * An ended session says nothing about this workspace, so the saved copy and
	 * the view settings stay for the next sign-in. A support view is the
	 * exception: it may not outlive its stream for any reason.
	 */
	function handleUnauthorized(ws: string, scope: RefusalScope) {
		status = 'unauthorized';
		refusalScope = scope;
		if (authStore.user?.role !== 'admin') return;
		if (scope === 'workspace' || localIndex.inSupportView(ws)) localIndex.markUnreachable(ws, authStore.userId);
	}

	function handleSupportView(ws: string, expiresAt: string) {
		if (authStore.user?.role !== 'admin') return;
		if (localIndex.inSupportView(ws)) return;
		if (typeof expiresAt === 'string' && Number.isFinite(Date.parse(expiresAt))) {
			localIndex.startSupportView(ws, authStore.userId, expiresAt);
		}
		notifySupportViewSignal(ws);
	}

	function openBroadcastChannel(workspaceSlug: string) {
		if (typeof BroadcastChannel === 'undefined') return;
		// BroadcastChannel is only safe when paired with leader
		// election. Without `navigator.locks`, every tab opens its
		// own EventSource AND would receive its peers' broadcasts —
		// firing item callbacks N times across N tabs (TASK-1359).
		// Skip BC entirely in that fallback regime; the
		// per-tab EventSource still delivers the events locally.
		if (!leaderElectionSupported()) return;
		bc = new BroadcastChannel(`pad-sync-${workspaceSlug}`);
		bc.onmessage = (msg: MessageEvent<BCEnvelope>) => {
			// Peer-tab path: route messages from the leader to local
			// callbacks. The leader-side `dispatchItemEvent` /
			// `dispatchSyncRequired` already runs locally before
			// broadcasting, so the leader doesn't re-dispatch its
			// own messages. The browser's own-message-filter on
			// BroadcastChannel makes the cross-tab boundary the only
			// fan-out edge.
			const env = msg.data;
			if (env.type === 'item_event') {
				dispatchItemEvent(env.event);
			} else if (env.type === 'sync_required') {
				if (env.spread === true) scheduleSpreadSync();
				else dispatchSyncRequired();
			} else if (env.type === 'support_view') {
				handleSupportView(workspaceSlug, env.expires_at);
			} else if (env.type === 'status') {
				// Mirror the leader's connection status so peer-tab UI
				// indicators don't show "disconnected" while the
				// leader is happily streaming.
				if (env.status === 'unauthorized') handleUnauthorized(workspaceSlug, env.scope ?? 'session');
				else {
					status = env.status;
					if (status === 'connected') void localIndex.recheckSupportView(workspaceSlug);
				}
			} else if (env.type === 'status_request') {
				// A tab just joined and asked for the current status.
				// Only the leader holds the authoritative EventSource
				// status, so only the leader answers — reply with our
				// live value so the follower initializes correctly
				// instead of sitting on its stale `disconnected`
				// default (TASK-2027).
				if (isLeader) {
					broadcast(status === 'unauthorized'
						? { type: 'status', status, scope: refusalScope }
						: { type: 'status', status });
				}
			}
		};
		// Ask any existing leader for its current status. If we're the
		// first/only tab (no leader yet) nobody answers and our own
		// EventSource's `onopen` will set the status shortly — no harm.
		broadcast({ type: 'status_request' });
	}

	// `pendingSyncOnConnect` defers a `sync_required` dispatch until
	// the new EventSource is actually subscribed server-side
	// (onopen / `connected` event). Without this gate, the promoted/
	// fallback paths fire dispatchSyncRequired BEFORE the SSE
	// connection lands, so any mutation between the resulting
	// /items-changes snapshot and the new stream's first received
	// event can be missed.
	//
	// BUG-2540 widened WHEN it is armed: originally only on leader
	// promotion and the lock-failure fallback, which left the FIRST
	// connect uncovered. A page reads its items and only then
	// subscribes, so a mutation landing in that window reaches nobody
	// — the SSE frame is never received (no subscription yet) and
	// nothing reconciles the gap afterwards. The window is small
	// (~30ms measured) but it is a silent, permanent divergence:
	// the row stays stale until some unrelated event happens to
	// trigger a sync. Arming on every EventSource open closes it,
	// and costs one /items-changes delta per connect.
	//
	// This deliberately does NOT touch cursor-advance semantics —
	// the delta is asked from whatever cursor syncService already
	// holds. IDEA-2535 owns that question separately.
	let pendingSyncOnConnect = false;

	// THE RECONNECT IS OURS, not the browser's (BUG-2733). Measured in
	// Chromium: a refused connection (429 / 503) is never retried, so the tab
	// went dark for good, and an ended stream is retried on a flat 3s, so a
	// restarted server got every tab back on one tick. See sseReconnect.ts
	// for the policy. The timer and attempt count belong to the CURRENT
	// connection and are reset by disconnect().
	let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
	let reconnectAttempt = 0;
	// True from the failure until the replacement source exists: covers the
	// probe in flight as well as the timer. connect() reads it so a layout
	// re-run cannot reopen ahead of the backoff.
	let reconnectPending = false;
	// Bumped by every teardown. A probe answers asynchronously, so an answer
	// that arrives after disconnect() must find a different generation and
	// arm nothing, even when the tab has since reconnected to the SAME
	// workspace and failed again at the same attempt number.
	let reconnectGeneration = 0;

	function clearReconnect() {
		if (reconnectTimer !== null) {
			clearTimeout(reconnectTimer);
			reconnectTimer = null;
		}
		reconnectAttempt = 0;
		reconnectPending = false;
		reconnectGeneration++;
	}

	/**
	 * Take a failed source down and schedule its replacement.
	 *
	 * `refused` is the CLOSED-at-onerror case: the server answered with a
	 * non-200, the only case that can carry a Retry-After, so only then is
	 * the endpoint probed for it. A dropped stream goes straight to the
	 * ladder.
	 *
	 * The replacement is a NEW EventSource, which sends no Last-Event-ID, so
	 * the server cannot replay what was missed. pendingSyncOnConnect is armed
	 * instead: the /items-changes delta on connect (BUG-2540) reconciles the
	 * gap the replay used to cover.
	 */
	function scheduleReconnect(workspaceSlug: string, url: string, refused: boolean) {
		if (reconnectPending) return;
		reconnectPending = true;
		reconnectAttempt++;
		const attempt = reconnectAttempt;
		const generation = reconnectGeneration;
		const arm = (retryAfterMs: number | null) => {
			// disconnect() may have run while the probe was in flight, and the
			// tab may even be back on the same workspace: the generation is
			// the only check that tells those apart.
			if (generation !== reconnectGeneration || currentWorkspace !== workspaceSlug || eventSource !== null) return;
			reconnectTimer = setTimeout(() => {
				reconnectTimer = null;
				if (generation !== reconnectGeneration || currentWorkspace !== workspaceSlug || eventSource !== null) return;
				reconnectPending = false;
				pendingSyncOnConnect = true;
				openEventSource(workspaceSlug);
			}, reconnectDelayMs(attempt, retryAfterMs));
		};
		if (refused) {
			void probeRefusal(url).then((probe) => {
				if (probe.kind === 'retry') {
					arm(probe.retryAfterMs);
					return;
				}
				// Access refused: the same end state the server's own `unauthorized`
				// event produces (see its listener), and for the same reason:
				// retrying a dead credential forever, while saying
				// "reconnecting", is the tight loop that listener exists to
				// stop. Stale answers are dropped like arm()'s.
				if (generation !== reconnectGeneration || currentWorkspace !== workspaceSlug || eventSource !== null) return;
				reconnectPending = false;
				handleUnauthorized(workspaceSlug, probe.scope);
				broadcast({ type: 'status', status: 'unauthorized', scope: probe.scope });
				releaseSlot(); // BUG-3320: no stream will follow, so free the seat
				currentWorkspace = '';
			});
		} else {
			arm(null);
		}
	}

	function openEventSource(workspaceSlug: string) {
		// TASK-2197: never open while the browser says it is offline.
		// A follower promoted to leader during an outage, or a ladder retry that
		// fires mid-outage, would otherwise fail straight back into the backoff
		// ladder and miss the prompt reopen on `online`. Marked closed for
		// offline instead, so `online` opens it (with the catch-up armed).
		if (typeof navigator !== 'undefined' && navigator.onLine === false) {
			closedForOffline = true;
			status = 'reconnecting';
			broadcast({ type: 'status', status: 'reconnecting' });
			return;
		}
		const url = `/api/v1/events?workspace=${encodeURIComponent(workspaceSlug)}&heartbeat=1`;
		const source = new EventSource(url);
		eventSource = source;
		closedForOffline = false;

		// TASK-2197: any frame from THIS source proves it alive.
		const touch = () => {
			if (source === eventSource) lastSignalAt = Date.now();
		};
		lastSignalAt = Date.now();
		stopWatchdog();
		watchdog = setInterval(() => {
			if (source !== eventSource) {
				stopWatchdog();
				return;
			}
			if (Date.now() - lastSignalAt <= HEARTBEAT_STALE_MS) return;
			// Silent for 2.5 heartbeats: the connection is dead even though the
			// browser never said so. Same path as onerror, so the reconnect arms
			// the catch-up delta (BUG-2540) and the badge stops claiming Live.
			stopWatchdog();
			status = 'reconnecting';
			broadcast({ type: 'status', status: 'reconnecting' });
			source.close();
			eventSource = null;
			scheduleReconnect(workspaceSlug, url, false);
		}, WATCHDOG_EVERY_MS);
		source.addEventListener('heartbeat', touch);

		/**
		 * Claim the pending connect-sync, but only on behalf of the
		 * CURRENT connection.
		 *
		 * The identity check is load-bearing. `close()`
		 * does not retract already-queued event tasks, so on a fast
		 * workspace switch source A's `connected`/`onopen` handler can
		 * still run after B has been created. Without `source ===
		 * eventSource` it would clear the shared flag and broadcast on
		 * B's channel — and B's own open, when it arrived, would find
		 * the flag already false and SKIP the sync it actually needed.
		 * The gap this whole fix exists to close would silently reopen,
		 * on exactly the switch path where a fresh read is most likely
		 * to be stale.
		 */
		const claimPendingSync = () => {
			if (source !== eventSource) return;
			if (!pendingSyncOnConnect) return;
			pendingSyncOnConnect = false;
			dispatchSyncRequired();
			broadcast({ type: 'sync_required' });
		};

		// Support access can end while no stream was open, and an ordinary
		// share then lets the new one connect. Ask once per connection.
		let rechecked = false;
		const recheckSupport = () => {
			if (rechecked) return;
			rechecked = true;
			void localIndex.recheckSupportView(workspaceSlug);
		};

		source.onopen = () => {
			if (source !== eventSource) return;
			touch();
			status = 'connected';
			reconnectAttempt = 0;
			broadcast({ type: 'status', status: 'connected' });
			claimPendingSync();
			recheckSupport();
		};

		source.onerror = () => {
			if (source !== eventSource) return;
			stopWatchdog();
			status = 'reconnecting';
			broadcast({ type: 'status', status: 'reconnecting' });
			// NOT left to the browser (BUG-2733): see scheduleReconnect. Read
			// readyState BEFORE close(), which forces it to CLOSED: CLOSED
			// here means the server refused the connection outright.
			const refused = source.readyState === EventSource.CLOSED;
			source.close();
			eventSource = null;
			scheduleReconnect(workspaceSlug, url, refused);
		};

		source.addEventListener('connected', () => {
			if (source !== eventSource) return;
			touch();
			status = 'connected';
			reconnectAttempt = 0;
			broadcast({ type: 'status', status: 'connected' });
			// Mirror onopen — some platforms fire `connected`
			// reliably before `onopen` on reconnect, others vice
			// versa. Whichever fires first claims the pending sync.
			claimPendingSync();
			recheckSupport();
		});

		source.addEventListener('support_view', (e) => {
			if (source !== eventSource) return;
			touch();
			const expiresAt = supportViewExpiry(e);
			handleSupportView(workspaceSlug, expiresAt);
			broadcast({ type: 'support_view', expires_at: expiresAt });
		});

		// Handle sync_required: server's replay buffer couldn't cover the gap.
		source.addEventListener('sync_required', touch);
		source.addEventListener('sync_required', () => {
			// Source-identity guard (BUG-2611, mirroring BUG-2540's
			// onopen/onerror/'connected' guards): close() does not retract
			// already-queued event tasks, so on a fast workspace switch a
			// torn-down source's event can fire after the next workspace's
			// source exists — and would dispatch into (and broadcast onto)
			// the NEW workspace's channel.
			if (source !== eventSource) return;
			// Spread, not dispatched at once (BUG-2761). The broadcast goes
			// out NOW rather than when this tab's own timer fires, so each
			// peer draws an independent delay instead of all of them firing
			// together at the leader's.
			scheduleSpreadSync();
			broadcast({ type: 'sync_required', spread: true });
		});

		// Bulk mutations (TASK-1668) emit ONE `items_bulk_updated` event
		// for the whole batch instead of per-item item_updated/archived
		// events. It carries item_ids + a max seq but no per-item field
		// payload, so rather than apply N in-place deltas we route it
		// through the same incremental backfill the gap path uses — a
		// /items-changes delta reconciles every affected row by seq.
		// Broadcast so peer tabs reconcile too.
		source.addEventListener('items_bulk_updated', touch);
		source.addEventListener('items_bulk_updated', () => {
			if (source !== eventSource) return; // BUG-2611, see sync_required
			dispatchSyncRequired();
			broadcast({ type: 'sync_required' });
		});

		// Handle unauthorized: the server's periodic membership revalidation
		// detected that this session has lost access to the workspace. We
		// must close the EventSource ourselves — otherwise the browser
		// auto-reconnect would tight-loop on a 401 or a stream that
		// immediately closes again, hammering /api/v1/events.
		source.addEventListener('unauthorized', (e) => {
			// BUG-2611 — the sharpest member of this family: a stale queued
			// unauthorized from workspace A's torn-down source would close
			// the CURRENT (workspace B's) EventSource, null it, flip the
			// status indicator, and clear currentWorkspace — B loses live
			// updates over A's auth state, and nothing reconnects until a
			// navigation. Guard first; then close OUR OWN source, which the
			// guard has just proven is the live one.
			if (source !== eventSource) return;
			const scope = unauthorizedScope(e);
			handleUnauthorized(workspaceSlug, scope);
			broadcast({ type: 'status', status: 'unauthorized', scope });
			source.close();
			eventSource = null;
			releaseSlot(); // BUG-3320: no stream will follow, so free the seat
			currentWorkspace = '';
		});

		for (const eventType of ITEM_EVENTS) {
			source.addEventListener(eventType, (e: MessageEvent) => {
				if (source !== eventSource) return; // BUG-2611, see sync_required
				touch();
				const data: ItemEvent = JSON.parse(e.data);
				dispatchItemEvent(data);
				broadcast({ type: 'item_event', event: data });
				// BUG-2265: a collection_updated whose schema migration mutated
				// item field values also needs an item reconcile — its
				// items_changed flag is delivered even to item-grant subscribers,
				// so route it through the same /items-changes sync as bulk item
				// mutations. Peers get the sync_required broadcast too.
				if (data.type === 'collection_updated' && data.items_changed) {
					dispatchSyncRequired();
					broadcast({ type: 'sync_required' });
				}
			});
		}
	}

	/**
	 * Acquire the workspace-scoped leader lock and, if granted, open
	 * the SSE EventSource. Peer tabs queue on the same lock and only
	 * advance when the current leader's tab unloads or closes the
	 * lock — at which point another tab takes over transparently
	 * (navigator.locks releases the lock on page unload).
	 *
	 * Browsers without navigator.locks (very old / non-browser
	 * environments) skip the leader election and every tab opens
	 * its own EventSource — N× traffic but correct.
	 */
	function requestLeader(workspaceSlug: string) {
		if (!leaderElectionSupported()) {
			// No leader election available. Fall back to per-tab SSE.
			// BC was also skipped above, so this is the per-tab N×
			// fallback path — correct, just less efficient.
			//
			// Armed for the same first-connect reason as the lock path
			// below (BUG-2540): this tab read its items before getting
			// here, and nothing else will reconcile the gap.
			pendingSyncOnConnect = true;
			openEventSource(workspaceSlug);
			return;
		}
		// BUG-2540 removed the "first leader vs promoted follower"
		// classification that used to live here (a `navigator.locks.query`
		// probe plus a >100ms grant-delay heuristic, from TASK-1359).
		// It existed for exactly one purpose: to arm
		// `pendingSyncOnConnect` only on promotion. Now that the flag is
		// armed on every connect, nothing branches on it, and keeping the
		// computation would mean paying for a `locks.query()` round-trip on
		// every connect to produce a value no one reads.
		//
		// Note this is strictly MORE coverage, not a trade: every case the
		// heuristic classified as "promoted" still arms, plus the first
		// connect it was never able to classify at all.
		const generation = leaderGeneration;
		navigator.locks
			.request(
				`pad-sse-leader-${workspaceSlug}`,
				{ mode: 'exclusive' },
				async () => {
					// User may have already navigated away by the time
					// we acquire the lock. Bail before opening a stale
					// connection.
					if (currentWorkspace !== workspaceSlug || generation !== leaderGeneration) return;
					isLeader = true;
					// BUG-3320: on HTTP/1.1 a stream needs a slot.
					let streamAllowed = true;
					if (streamBudgetApplies()) {
						slotPending = true;
						const release = await tryTakeStreamSlot();
						slotPending = false;
						if (currentWorkspace !== workspaceSlug || generation !== leaderGeneration) {
							release?.();
							isLeader = false;
							return;
						}
						releaseStreamSlot = release;
						streamAllowed = release !== null;
					}
					if (streamAllowed) {
						// Armed unconditionally — see `pendingSyncOnConnect`.
						// Deliberately not narrowed to "only if this tab has
						// already fetched something": the service has no view
						// of what its consumers read, and guessing would
						// reintroduce exactly the coverage hole this fixes.
						// One delta request per connect is the right price.
						pendingSyncOnConnect = true;
						openEventSource(workspaceSlug);
					} else {
						startPolling(workspaceSlug);
					}
					// Hold the lock until release is signaled (by
					// disconnect() or a workspace switch). The promise
					// returned from this callback is what
					// navigator.locks awaits.
					return new Promise<void>((resolve) => {
						releaseLeaderLock = () => {
							releaseLeaderLock = null;
							isLeader = false;
							stopPolling();
							releaseSlot();
							resolve();
						};
					});
				},
			)
			.catch(() => {
				// Lock request can fail in exotic cases (cross-origin
				// iframe restrictions, etc.). Close BC before falling
				// back to a per-tab EventSource — otherwise peer tabs
				// rejected the same way would each open their own SSE
				// AND keep receiving each other's broadcasts, firing
				// callbacks N times. Trigger
				// sync_required because we may have missed events.
				if (currentWorkspace === workspaceSlug && !eventSource) {
					if (bc) {
						bc.close();
						bc = null;
					}
					// Defer sync_required until the EventSource opens
					// — same race as
					// the promotion path.
					pendingSyncOnConnect = true;
					openEventSource(workspaceSlug);
				}
			});
	}

	function connect(workspaceSlug: string) {
		// Backing off on this workspace: the scheduled reconnect owns the next
		// open (BUG-2733). Without this, a layout re-run found no
		// live source on a leader tab, tore down and reopened at once, ahead
		// of the ladder and of any Retry-After.
		if (currentWorkspace === workspaceSlug && reconnectPending) {
			return;
		}
		// Already connected to the same workspace — no-op.
		if (currentWorkspace === workspaceSlug && (eventSource || bc)) {
			if (eventSource && eventSource.readyState !== EventSource.CLOSED) {
				return;
			}
			if (bc && !eventSource && !isLeader) {
				return; // peer tab, still listening
			}
			// BUG-3320: a leader polling for want of a stream slot, or still
			// asking for one, has no EventSource and is not torn down for it.
			if (isLeader && (pollTimer !== null || slotPending)) {
				return;
			}
		}

		// During backoff the old workspace still owns its retry and
		// support data even if it has no live source or channel.
		if (currentWorkspace || eventSource || bc) {
			disconnect(currentWorkspace !== workspaceSlug);
		}

		currentWorkspace = workspaceSlug;
		// Always open the broadcast channel: leaders use it to fan
		// out, peers use it to receive.
		openBroadcastChannel(workspaceSlug);
		// Race for the leader slot. If we win, openEventSource runs
		// inside the lock callback. If we lose, we wait on the lock
		// while passively receiving via bc. When the leader tab
		// closes, the lock releases and our queued request fires —
		// at which point we open our own EventSource.
		// requestLeader returns synchronously; the lock request it
		// fires resolves later and its .catch() handler covers any
		// failures. (It used to be async to await a lock-state query —
		// removed in BUG-2540 along with the promotion heuristic that
		// was its only consumer.)
		requestLeader(workspaceSlug);
	}

	function disconnect(leaving = true) {
		if (leaving && currentWorkspace) localIndex.leaveSupportView(currentWorkspace);
		// A scheduled reconnect belongs to the connection being torn down.
		clearReconnect();
		stopWatchdog();
		cancelOnlineReopen();
		stopPolling();
		releaseSlot();
		leaderGeneration++;
		closedForOffline = false;
		// Release the leader lock first so a peer tab can take over
		// even on the same browser session (e.g. workspace switch).
		if (releaseLeaderLock) {
			releaseLeaderLock();
		}
		if (eventSource) {
			eventSource.close();
			eventSource = null;
		}
		if (bc) {
			bc.close();
			bc = null;
		}
		currentWorkspace = '';
		isLeader = false;
		status = 'disconnected';
		// A spread sync belongs to the connection that was told. Fired after a
		// switch it would dispatch into the NEXT workspace's consumers — the
		// stale-source defect (BUG-2611) arriving by timer instead of by
		// queued task. The next connection's own first-connect sync (BUG-2540)
		// covers whatever it was holding.
		cancelSpreadSync();
		// Don't carry an unclaimed arm across a teardown.
		//
		// Belt-and-braces, and labelled as such rather than implied to be
		// load-bearing: mutation-testing says the source-identity checks in
		// openEventSource are what actually stop a torn-down connection from
		// claiming a later one's sync — removing THIS line alone changes no
		// observable behaviour, while removing those checks does. It is kept
		// because leaving per-connection state set after the connection is
		// gone is how the stale-source bug arose in the first place, and a
		// future caller that arms conditionally would inherit a flag it never
		// set.
		pendingSyncOnConnect = false;
	}

	/** Force reconnect (e.g., after auth change). */
	function reconnect() {
		const ws = currentWorkspace;
		if (ws) {
			disconnect(false);
			connect(ws);
		}
	}

	function onItemEvent(callback: ItemEventCallback): () => void {
		callbacks.add(callback);
		return () => {
			callbacks.delete(callback);
		};
	}

	/**
	 * Subscribe to sync-required signals. Fires when the server says this
	 * stream missed events it cannot replay (its `sync_required`, sent
	 * mid-stream — this client never resumes from a Last-Event-ID, so the
	 * resume form does not reach it) and the client needs a fresh sync.
	 * Returns an unsubscribe function.
	 *
	 * Also fires for item-change reconciles (`items_bulk_updated`, a
	 * collection change that rewrote items) and on every connect (BUG-2540),
	 * all immediately. The server's `sync_required` itself fires after a
	 * random spread delay of up to SYNC_REQUIRED_SPREAD_MS (BUG-2761).
	 *
	 * Used by syncService to drive `triggerSync()` without sse.svelte
	 * having to import sync.svelte (which would form a circular dep —
	 * sync.svelte already statically imports sseService).
	 */
	function onSyncRequired(callback: SyncRequiredCallback): () => void {
		syncRequiredCallbacks.add(callback);
		return () => {
			syncRequiredCallbacks.delete(callback);
		};
	}

	function clearSyncFlag() {
		needsSync = false;
	}

	// ── Browser network state (TASK-2197) ───────────────────────────────────
	// Mirrors the collab provider: the OS saying the network is gone is
	// believed at once, rather than waiting out the watchdog. Only the tab that
	// owns the stream acts (the leader, or a per-tab fallback); followers hear
	// the status from it.
	function onBrowserOffline() {
		if (!currentWorkspace) return;
		if (eventSource === null && !reconnectPending) return;
		clearReconnect();
		stopWatchdog();
		if (eventSource) {
			eventSource.close();
			eventSource = null;
		}
		closedForOffline = true;
		status = 'reconnecting';
		broadcast({ type: 'status', status: 'reconnecting' });
	}

	function onBrowserOnline() {
		if (!closedForOffline || !currentWorkspace) return;
		cancelOnlineReopen();
		const ws = currentWorkspace;
		// Jittered: when a whole office's Wi-Fi comes back, every
		// tab reopening in the same instant would hit the SSE admission budget.
		onlineTimer = setTimeout(() => {
			onlineTimer = null;
			if (!closedForOffline || currentWorkspace !== ws || eventSource) return;
			pendingSyncOnConnect = true;
			openEventSource(ws);
		}, Math.random() * ONLINE_JITTER_MS);
	}

	if (typeof window !== 'undefined') {
		window.addEventListener('offline', onBrowserOffline);
		window.addEventListener('online', onBrowserOnline);
	}

	return {
		get status() {
			return status;
		},
		get lastEventTime() {
			return lastEventTime;
		},
		get needsSync() {
			return needsSync;
		},
		get isLeader() {
			return isLeader;
		},
		connect,
		disconnect,
		reconnect,
		onItemEvent,
		onSyncRequired,
		clearSyncFlag
	};
}

export const sseService = createSSEService();
