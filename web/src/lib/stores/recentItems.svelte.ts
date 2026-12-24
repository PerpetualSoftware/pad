// Items this user has viewed, and when this browser last wrote in each
// workspace (TASK-5099, TASK-5110). The search palette orders an item-number
// lookup by them: an item you viewed beats a workspace you touched beats the
// server's order.
//
// VIEWS FOLLOW THE ACCOUNT, WRITES DO NOT. The server keeps the 50 newest views
// per user (`/me/recent-items`), so a phone and a laptop show the same list.
// `writes` stays per browser: it is never sent.
//
// localStorage IS THE CACHE AND THE QUEUE, one key per user,
// `pad-recent-items:<userId>`. An entry without `synced_at` is PENDING: the
// server has not answered for it yet. That is also how a list stored before the
// server kept one gets uploaded, once. Storage is shared between tabs, so every
// request reads its pending entries from there and every answer is merged into
// what is there when it lands.
//
// WHEN IT TALKS TO THE SERVER. Two seconds after the last view, when the palette
// opens (`refresh()`), on every arrival at the Recent page, and when the browser comes back online. There is no
// polling. After a failure nothing is sent for 60 s unless the browser comes
// back online; pending entries wait in storage. The background requests fail
// quietly and nothing here throws, except that `clear()` rejects.
//
// WHO SEES WHAT. A swap between two users switches to the new user's list and
// keeps the old one for when they come back. A sign-out REMOVES the previous
// user's key, so a shared browser does not keep one person's item titles after
// they leave. Both cancel the waiting upload, and an answer to a request made as
// the previous user is dropped. Another tab can change the signed-in user without
// this one noticing, so every request names the user whose list this is and the
// server refuses it when the session is someone else's. With no user id (an open
// instance with no accounts) the list is kept in memory only and nothing is
// written or sent.
//
// CLEARING empties the account's list, so it empties on every device. A device
// that was offline can still bring back its own unsent views.
//
// STORAGE FAILURE DEGRADES TO MEMORY. Private mode, a full quota or a corrupt
// value never throws out of this module: the list just stops persisting.
//
// No `$effect` anywhere: state is written only from method calls, listeners,
// the upload timer and answers, never from something that also reads it.
import { api } from '#lib/api/client.ts';
import { authStore } from '#lib/stores/auth.svelte.ts';
import { onWorkspaceWrite } from '#lib/api/workspaceWrites.ts';
import { canPersistWorkspace, isPrivateWorkspace, pendingMembership, workspaceClosed } from './workspacePersistence';
import type { RecentItemRow } from '#lib/types/index.ts';

export const RECENT_ITEMS_PREFIX = 'pad-recent-items:';
export const RECENT_ITEMS_CAP = 50;

/** How long after the last view the pending ones are sent. */
const FLUSH_DELAY_MS = 2_000;
/** Viewing the newest item again this soon after it was synced sends nothing. */
const REVIEW_QUIET_MS = 60_000;
/** The palette does not re-read the list more often than this. */
const REFRESH_EVERY_MS = 30_000;
/** After a failure, nothing is sent for this long. */
const RETRY_WAIT_MS = 60_000;
/** The server read the views and will not take them: sending them again is futile. */
const REFUSED = new Set(['bad_request', 'validation_error']);

export interface RecentItem {
	ws: string;
	owner_username: string;
	ws_name: string;
	item_id: string;
	ref: string;
	title: string;
	collection_slug: string;
	collection_name: string;
	icon: string;
	/** Absent for an item without one, and in older stored data. */
	status?: string;
	/** Epoch milliseconds. */
	viewed_at: number;
	/** When the server last answered for this entry, epoch ms. Absent: pending. */
	synced_at?: number;
}

export type RecentItemInput = Omit<RecentItem, 'viewed_at' | 'synced_at'> & { viewed_at?: number };

interface Blob {
	items: RecentItem[];
	/** Workspace slug -> epoch ms of the last write this browser made there. */
	writes: Record<string, number>;
	/** When this browser last cleared the list, epoch ms. */
	cleared_at?: number;
}

const emptyBlob = (): Blob => ({ items: [], writes: {} });

export function recentItemsKey(userId: string): string {
	return `${RECENT_ITEMS_PREFIX}${userId}`;
}

/** Remove one user's stored list. Never throws. */
export function forgetRecentItems(userId: string): void {
	if (!userId) return;
	try {
		localStorage.removeItem(recentItemsKey(userId));
	} catch {
		// Storage disabled: nothing was written either.
	}
}

const str = (v: unknown): string => (typeof v === 'string' ? v : '');
const isTime = (v: unknown): v is number => typeof v === 'number' && Number.isFinite(v);
/** Whether `at` lies within the last `ms`. A time in the future does not. */
const within = (at: number, ms: number): boolean => {
	const age = Date.now() - at;
	return age >= 0 && age < ms;
};
const isPending = (e: RecentItem): boolean => e.synced_at === undefined;

function parseEntry(raw: unknown): RecentItem | null {
	if (!raw || typeof raw !== 'object') return null;
	const r = raw as Record<string, unknown>;
	if (typeof r.item_id !== 'string' || !r.item_id) return null;
	if (!isTime(r.viewed_at)) return null;
	return {
		ws: str(r.ws),
		owner_username: str(r.owner_username),
		ws_name: str(r.ws_name),
		item_id: r.item_id,
		ref: str(r.ref),
		title: str(r.title),
		collection_slug: str(r.collection_slug),
		collection_name: str(r.collection_name),
		icon: str(r.icon),
		...(str(r.status) ? { status: str(r.status) } : {}),
		viewed_at: r.viewed_at,
		...(isTime(r.synced_at) ? { synced_at: r.synced_at } : {}),
	};
}

/** A stored value, or an empty blob when it is absent, unreadable or malformed. */
function parseBlob(text: string | null): Blob {
	if (!text) return emptyBlob();
	let raw: unknown;
	try {
		raw = JSON.parse(text);
	} catch {
		return emptyBlob();
	}
	if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return emptyBlob();
	const r = raw as Record<string, unknown>;
	if (!Array.isArray(r.items)) return emptyBlob();
	if (!r.writes || typeof r.writes !== 'object' || Array.isArray(r.writes)) return emptyBlob();
	const items: RecentItem[] = [];
	const seen = new Set<string>();
	for (const e of r.items) {
		const entry = parseEntry(e);
		if (!entry || seen.has(entry.item_id)) continue;
		seen.add(entry.item_id);
		items.push(entry);
	}
	items.sort((a, b) => b.viewed_at - a.viewed_at);
	const writes: Record<string, number> = {};
	for (const [slug, at] of Object.entries(r.writes as Record<string, unknown>)) {
		if (slug && isTime(at)) writes[slug] = at;
	}
	return {
		items: items.slice(0, RECENT_ITEMS_CAP),
		writes,
		...(isTime(r.cleared_at) ? { cleared_at: r.cleared_at } : {}),
	};
}

/** The stored blob for `userId`, or null when storage cannot be read. */
function readStored(userId: string): Blob | null {
	try {
		return parseBlob(localStorage.getItem(recentItemsKey(userId)));
	} catch {
		return null;
	}
}

/** False on a full quota or disabled storage: the in-memory copy stays authoritative. */
function writeStored(userId: string, blob: Blob): boolean {
	try {
		localStorage.setItem(recentItemsKey(userId), JSON.stringify(blob));
		return true;
	} catch {
		return false;
	}
}

/**
 * The list after an answer (TASK-5110). `sent` is each posted item id with the
 * `viewed_at` it was posted at.
 *
 * Kept from the local list: an entry the request did not carry as it is now (a
 * view made since, or in another tab), and one another tab synced after this
 * request started. Every other local entry is the server's to keep or drop. For
 * an item on both sides the newer view wins.
 *
 * A row's time counts back from when the request STARTED. The age was measured
 * before the answer travelled, so counting from its arrival would date a view
 * later than it happened, and past a Clear pressed while the answer was slow.
 */
export function mergeRecentItems(
	local: RecentItem[],
	rows: RecentItemRow[],
	{ sent, startedAt, now }: { sent: ReadonlyMap<string, number>; startedAt: number; now: number },
): RecentItem[] {
	const byId = new Map<string, RecentItem>();
	for (const row of rows) {
		if (!row?.workspace || !isTime(row.age_ms)) continue;
		const entry = parseEntry({
			...row,
			ws: row.workspace.slug,
			ws_name: row.workspace.name,
			owner_username: row.workspace.owner_username,
			viewed_at: startedAt - row.age_ms,
			synced_at: now,
		});
		if (entry && !byId.has(entry.item_id)) byId.set(entry.item_id, entry);
	}
	for (const e of local) {
		const keep =
			e.synced_at === undefined
				? sent.get(e.item_id) !== e.viewed_at
				: e.synced_at >= startedAt && e.synced_at <= now;
		if (!keep) continue;
		const row = byId.get(e.item_id);
		if (!row || e.viewed_at > row.viewed_at) byId.set(e.item_id, e);
	}
	return [...byId.values()].sort((a, b) => b.viewed_at - a.viewed_at).slice(0, RECENT_ITEMS_CAP);
}

/**
 * The list at one moment (TASK-5110). The palette reads one for as long as it is
 * open, so an answer that lands meanwhile cannot change what Enter opens.
 */
export interface RecentSnapshot {
	/** Recently viewed items, newest first. */
	readonly items: RecentItem[];
	/** When you last viewed `itemId`, on any device, or null. */
	viewedAt(itemId: string): number | null;
	/** When this browser last wrote in `wsSlug`, or null. */
	writtenAt(wsSlug: string): number | null;
	/** The newer of the last view of any item in `wsSlug` and the last write there. */
	touchedAt(wsSlug: string): number | null;
}

function snapshotOf({ items, writes }: Blob): RecentSnapshot {
	return {
		items,
		viewedAt: (itemId) => items.find((e) => e.item_id === itemId)?.viewed_at ?? null,
		writtenAt: (wsSlug) => writes[wsSlug] ?? null,
		touchedAt: (wsSlug) => {
			const wrote = writes[wsSlug] ?? null;
			// Newest first: the first match is the newest view.
			const viewed = items.find((e) => e.ws === wsSlug)?.viewed_at ?? null;
			return wrote === null || viewed === null ? (wrote ?? viewed) : Math.max(wrote, viewed);
		},
	};
}

export const EMPTY_RECENTS: RecentSnapshot = snapshotOf(emptyBlob());

const currentUserId = (): string => authStore.userId ?? '';
// Single switch for all server-side recent-items sync: returns the signed-in
// user id only when the server explicitly enables recent_items_sync (absent on
// older servers or false on Cloud means local-only).
const syncUserId = (): string => (authStore.session?.recent_items_sync === true ? currentUserId() : '');

class RecentItemsStore {
	// Replaced, never mutated in place, so a snapshot of it stays as it was.
	#blob = $state.raw<Blob>(emptyBlob());
	// Never part of the shared blob, even when a sync or another workspace
	// writes while this view is open.
	#temporary = $state.raw<RecentItem[]>([]);
	/**
	 * The user the in-memory list belongs to; null before the first sync.
	 * Reactive: a list read before the first sync reads storage directly,
	 * and must re-run when a record makes the in-memory list the source.
	 */
	#owner = $state<string | null>(null);
	/** The last write to storage failed, so storage is behind memory. */
	#memoryOnly = false;

	// The sync bookkeeping below is plain: nothing renders from it.
	#timer: ReturnType<typeof setTimeout> | undefined;
	/** Settles when the last queued request has; one runs at a time. */
	#tail: Promise<unknown> = Promise.resolve();
	/** The refresh in progress, shared by callers that ask meanwhile. */
	#refreshing: Promise<boolean> | null = null;
	#refreshedAt = -Infinity;
	#failedAt = -Infinity;

	constructor() {
		authStore.onIdentityChange((previousUserId) => {
			if (!currentUserId()) forgetRecentItems(previousUserId);
			// The wait, the throttle and the running request were the last user's.
			clearTimeout(this.#timer);
			this.#tail = Promise.resolve();
			this.#refreshing = null;
			this.#refreshedAt = this.#failedAt = -Infinity;
			this.#sync();
		});
		onWorkspaceWrite((slug) => this.recordWrite(slug));
		if (typeof window !== 'undefined') {
			window.addEventListener('online', () => {
				this.#failedAt = -Infinity;
				void this.#flush();
			});
		}
	}

	/** Point the in-memory list at the signed-in user, loading theirs. */
	#sync(): void {
		const userId = currentUserId();
		if (this.#owner === userId) return;
		this.#owner = userId;
		this.#temporary = [];
		this.#memoryOnly = false;
		this.#blob = (userId ? readStored(userId) : null) ?? emptyBlob();
	}

	/**
	 * The signed-in user's blob as it is now, without writing state. Storage is
	 * the truth, since another tab may have written it; memory stands in when
	 * storage cannot be read or could not be written.
	 */
	#current(): Blob {
		const userId = currentUserId();
		const stored = userId && !this.#memoryOnly ? readStored(userId) : null;
		return stored ?? (this.#owner === userId ? this.#blob : emptyBlob());
	}

	/**
	 * Read-modify-write. The current blob is re-read first so two tabs of one
	 * user do not overwrite each other's entries.
	 */
	#mutate(fn: (blob: Blob) => Partial<Blob>): void {
		this.#sync();
		const base = this.#current();
		this.#blob = { ...base, ...fn(base) };
		const userId = this.#owner;
		if (userId) this.#memoryOnly = !writeStored(userId, this.#blob);
	}

	/** The blob for the signed-in user, without writing state (safe in a template). */
	#view(): Blob {
		return this.#withTemporary(this.#owner === currentUserId() ? this.#blob : this.#current());
	}

	#withTemporary(blob: Blob): Blob {
		if (!this.#temporary.length || this.#owner !== currentUserId()) return blob;
		const ids = new Set(this.#temporary.map((e) => e.item_id));
		const items = [...this.#temporary, ...blob.items.filter((e) => !ids.has(e.item_id))];
		return { ...blob, items: items.sort((a, b) => b.viewed_at - a.viewed_at).slice(0, RECENT_ITEMS_CAP) };
	}

	/** Recently viewed items, newest first. */
	get items(): RecentItem[] {
		return this.#view().items;
	}

	/** The list as it is now, another tab's entries included. Never changes after. */
	snapshot(): RecentSnapshot {
		return snapshotOf(this.#withTemporary(this.#current()));
	}

	forgetWorkspace(ws: string, ended: boolean): void {
		this.#sync();
		if (ended) this.#temporary = this.#temporary.filter((e) => e.ws !== ws);
		const base = this.#current();
		const items = base.items.filter((e) => e.ws !== ws);
		if (items.length === base.items.length && !(ws in base.writes)) {
			this.#blob = base;
			return;
		}
		const writes = { ...base.writes };
		delete writes[ws];
		this.#mutate(() => ({ items, writes }));
	}

	recordView(input: RecentItemInput): void {
		if (!input.item_id || workspaceClosed(input.ws)) return;
		const entry: RecentItem = { ...input, viewed_at: input.viewed_at ?? Date.now() };
		if (!canPersistWorkspace(input.ws)) {
			this.#sync();
			this.#temporary = [entry, ...this.#temporary.filter((e) => e.item_id !== entry.item_id)].slice(0, RECENT_ITEMS_CAP);
			// A member's first view may have beaten /me. Only promote it
			// if it is still here when that request settles.
			void pendingMembership(input.ws)?.then((allowed) => {
				if (!allowed || !canPersistWorkspace(input.ws) || !this.#temporary.includes(entry)) return;
				this.#temporary = this.#temporary.filter((e) => e !== entry);
				this.recordView(entry);
			});
			return;
		}
		this.#mutate(({ items }) => {
			const newest = items[0];
			if (
				newest?.item_id === entry.item_id &&
				newest.synced_at !== undefined &&
				within(newest.synced_at, REVIEW_QUIET_MS)
			) {
				entry.synced_at = newest.synced_at;
			}
			return {
				items: [entry, ...items.filter((e) => e.item_id !== entry.item_id)].slice(0, RECENT_ITEMS_CAP),
			};
		});
		if (isPending(entry)) this.#scheduleFlush();
	}

	/** The server says this item is gone, or not this user's to see. */
	forgetItem(ws: string, refOrId: string): void {
		const key = refOrId.toLowerCase();
		const other = (e: RecentItem) => e.ws !== ws || (e.item_id !== refOrId && (!e.ref || e.ref.toLowerCase() !== key));
		this.#sync();
		this.#temporary = this.#temporary.filter(other);
		if (!this.#current().items.every(other)) this.#mutate(({ items }) => ({ items: items.filter(other) }));
	}

	recordWrite(wsSlug: string, at: number = Date.now()): void {
		if (!wsSlug || !canPersistWorkspace(wsSlug)) return;
		this.#mutate(({ writes }) => ({ writes: { ...writes, [wsSlug]: at } }));
	}

	viewedAt(itemId: string): number | null {
		return snapshotOf(this.#view()).viewedAt(itemId);
	}

	writtenAt(wsSlug: string): number | null {
		return snapshotOf(this.#view()).writtenAt(wsSlug);
	}

	touchedAt(wsSlug: string): number | null {
		return snapshotOf(this.#view()).touchedAt(wsSlug);
	}

	/**
	 * Read the list from the server, sending the pending views on the way.
	 * Resolves true when an answer was merged, so the list may have changed.
	 * Never rejects.
	 *
	 * `now` is for a page that shows the list: it first takes in what other tabs
	 * have stored, then asks whatever the throttle says, and does not settle for
	 * the answer to a request made before it.
	 */
	refresh(now = false): Promise<boolean> {
		if (now) {
			this.#sync();
			this.#blob = this.#current();
		}
		if (!syncUserId()) return Promise.resolve(false);
		if (this.#refreshing && !now) return this.#refreshing;
		if (!now && within(this.#refreshedAt, REFRESH_EVERY_MS) && !this.#current().items.some(isPending)) {
			return Promise.resolve(false);
		}
		const mine = this.#request(true).finally(() => {
			if (this.#refreshing === mine) this.#refreshing = null;
		});
		return (this.#refreshing = mine);
	}

	/**
	 * Empty the account's list. Nothing changes here until the server agrees;
	 * rejects when it does not. Views made after the call are kept.
	 */
	async clear(): Promise<void> {
		this.#temporary = [];
		const userId = syncUserId();
		if (!userId) {
			clearTimeout(this.#timer);
			this.#mutate(() => ({ items: [] }));
			return;
		}
		const pressedAt = Date.now();
		const sameUser = this.#userFence();
		await this.#enqueue(async () => {
			// Waited through a user change: this would clear someone else's list.
			if (!sameUser()) throw new Error('signed in as someone else');
			await api.recentItems.clear(userId);
			if (!sameUser()) return;
			this.#mutate(({ items }) => ({
				// A view made while the request ran may have been wiped with the
				// rest, so it goes back to pending.
				items: items.filter((e) => e.viewed_at > pressedAt).map((e) => ({ ...e, synced_at: undefined })),
				// Stamped after the answer: another tab's request that started
				// before this may hold the old list.
				cleared_at: Date.now(),
			}));
			this.#settleFlush();
		});
	}

	/** Whether the user signed in now is still the one who was here at the call. */
	#userFence(): () => boolean {
		const userId = currentUserId();
		const sameIdentity = authStore.identityFence();
		// The id as well: a failed session load drops the user without an
		// identity change.
		return () => sameIdentity() && currentUserId() === userId;
	}

	/** Run `op` once every request queued before it has settled. */
	#enqueue<T>(op: () => Promise<T>): Promise<T> {
		const run = this.#tail.then(op);
		this.#tail = run.catch(() => {});
		return run;
	}

	/** Send the pending views, if there are any. */
	#flush(): Promise<boolean> {
		return this.#request(false);
	}

	/** Queue one exchange. Never rejects: nobody waits for a background sync. */
	#request(read: boolean): Promise<boolean> {
		return this.#enqueue(() => this.#exchange(read)).catch(() => false);
	}

	/** (Re)start the wait before the pending views are sent. */
	#scheduleFlush(): void {
		clearTimeout(this.#timer);
		if (!syncUserId()) return;
		const held = within(this.#failedAt, RETRY_WAIT_MS) ? this.#failedAt + RETRY_WAIT_MS - Date.now() : 0;
		this.#timer = setTimeout(() => {
			// A request that failed since moved the wait on.
			if (within(this.#failedAt, RETRY_WAIT_MS)) this.#scheduleFlush();
			else void this.#flush();
		}, Math.max(FLUSH_DELAY_MS, held));
	}

	/** After an answer: wait again if views are still pending, else stop waiting. */
	#settleFlush(): void {
		clearTimeout(this.#timer);
		if (this.#current().items.some(isPending)) this.#scheduleFlush();
	}

	/**
	 * One request: POST the pending views, or GET when there are none and
	 * `read` asks for the list anyway. True when its answer was merged.
	 */
	async #exchange(read: boolean): Promise<boolean> {
		const userId = syncUserId();
		if (!userId || navigator.onLine === false || within(this.#failedAt, RETRY_WAIT_MS)) return false;
		const pending = this.#current().items.filter(isPending);
		if (!pending.length && !read) return false;
		const startedAt = Date.now();
		const sent = new Map(pending.map((e) => [e.item_id, e.viewed_at]));
		const sameUser = this.#userFence();
		let rows: RecentItemRow[];
		try {
			const answer = pending.length
				? await api.recentItems.record(
						pending.map((e) => ({ item_id: e.item_id, age_ms: Math.max(0, startedAt - e.viewed_at) })),
						userId,
					)
				: await api.recentItems.list(userId);
			// A request started before support entry or a refusal can still
			// carry titles that have since been removed from this browser.
			if (!Array.isArray(answer.items)) throw new Error('not a list');
			rows = answer.items.filter((row) => !isPrivateWorkspace(row?.workspace?.slug));
		} catch (err) {
			if (!sameUser()) return false;
			if (pending.length && REFUSED.has((err as { code?: string } | null)?.code ?? '')) {
				const now = Date.now();
				this.#mutate(({ items }) => ({
					items: items.map((e) =>
						isPending(e) && sent.get(e.item_id) === e.viewed_at ? { ...e, synced_at: now } : e,
					),
				}));
			} else {
				this.#failedAt = Date.now();
			}
			return false;
		}
		if (!sameUser()) return false;
		const now = Date.now();
		this.#refreshedAt = now;
		// No stored views changed. In particular, opening the palette in
		// a support view must not create an empty storage key.
		if (authStore.user?.role === 'admin' && !rows.length && !this.#current().items.length) return true;
		this.#mutate((blob) => {
			// The list was cleared while this request ran: the answer may be the
			// old one. A clear time in the future is a clock that moved back.
			const { cleared_at } = blob;
			if (cleared_at !== undefined && cleared_at >= startedAt && cleared_at <= now) return {};
			return { items: mergeRecentItems(blob.items, rows, { sent, startedAt, now }) };
		});
		this.#settleFlush();
		return true;
	}
}

export const recentItems = new RecentItemsStore();
