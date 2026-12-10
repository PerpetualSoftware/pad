// Items this browser has viewed, and when it last wrote in each workspace
// (TASK-5099). The search palette orders an item-number lookup by them: an item
// you viewed beats a workspace you touched beats the server's order.
//
// PER BROWSER, NOT PER ACCOUNT. Stored in localStorage under one key per user,
// `pad-recent-items:<userId>`. A phone and a laptop rank differently; a server
// table is a separate, later change.
//
// WHO SEES WHAT. A swap between two users switches to the new user's list and
// keeps the old one for when they come back. A sign-out REMOVES the previous
// user's key, so a shared browser does not keep one person's item titles after
// they leave. With no user id (an open instance with no accounts) the list is
// kept in memory only and nothing is written.
//
// STORAGE FAILURE DEGRADES TO MEMORY. Private mode, a full quota or a corrupt
// value never throws out of this module: the list just stops persisting.
//
// No `$effect` anywhere: state is written only from method calls and the two
// listeners, never from something that also reads it.
import { authStore } from '$lib/stores/auth.svelte';
import { onWorkspaceWrite } from '$lib/api/workspaceWrites';

export const RECENT_ITEMS_PREFIX = 'pad-recent-items:';
export const RECENT_ITEMS_CAP = 50;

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
	/** Epoch milliseconds. */
	viewed_at: number;
}

export type RecentItemInput = Omit<RecentItem, 'viewed_at'> & { viewed_at?: number };

interface Blob {
	items: RecentItem[];
	/** Workspace slug -> epoch ms of the last write this browser made there. */
	writes: Record<string, number>;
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

function parseEntry(raw: unknown): RecentItem | null {
	if (!raw || typeof raw !== 'object') return null;
	const r = raw as Record<string, unknown>;
	if (typeof r.item_id !== 'string' || !r.item_id) return null;
	if (typeof r.viewed_at !== 'number' || !Number.isFinite(r.viewed_at)) return null;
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
		viewed_at: r.viewed_at,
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
		if (slug && typeof at === 'number' && Number.isFinite(at)) writes[slug] = at;
	}
	return { items: items.slice(0, RECENT_ITEMS_CAP), writes };
}

/** The stored blob for `userId`, or null when storage cannot be read. */
function readStored(userId: string): Blob | null {
	try {
		return parseBlob(localStorage.getItem(recentItemsKey(userId)));
	} catch {
		return null;
	}
}

function writeStored(userId: string, blob: Blob): void {
	try {
		localStorage.setItem(recentItemsKey(userId), JSON.stringify(blob));
	} catch {
		// Quota or disabled storage: the in-memory copy stays authoritative.
	}
}

const currentUserId = (): string => authStore.userId ?? '';

class RecentItemsStore {
	#items = $state<RecentItem[]>([]);
	#writes = $state<Record<string, number>>({});
	/**
	 * The user the in-memory list belongs to; null before the first sync.
	 * Reactive: a list read before the first sync reads storage directly,
	 * and must re-run when a record makes the in-memory list the source.
	 */
	#owner = $state<string | null>(null);

	constructor() {
		authStore.onIdentityChange((previousUserId) => {
			if (!currentUserId()) forgetRecentItems(previousUserId);
			this.#sync();
		});
		onWorkspaceWrite((slug) => this.recordWrite(slug));
	}

	/** Point the in-memory list at the signed-in user, loading theirs. */
	#sync(): void {
		const userId = currentUserId();
		if (this.#owner === userId) return;
		this.#owner = userId;
		const blob = userId ? (readStored(userId) ?? emptyBlob()) : emptyBlob();
		this.#items = blob.items;
		this.#writes = blob.writes;
	}

	/**
	 * Read-modify-write. The stored copy is re-read first so two tabs of one
	 * user do not overwrite each other's entries; when it cannot be read the
	 * in-memory copy is the base.
	 */
	#mutate(fn: (blob: Blob) => void): void {
		this.#sync();
		const userId = this.#owner ?? '';
		const base = (userId ? readStored(userId) : null) ?? {
			items: [...this.#items],
			writes: { ...this.#writes },
		};
		fn(base);
		this.#items = base.items;
		this.#writes = base.writes;
		if (userId) writeStored(userId, base);
	}

	/** The blob for the signed-in user, without writing state (safe in a template). */
	#view(): Blob {
		const userId = currentUserId();
		if (this.#owner === userId) return { items: this.#items, writes: this.#writes };
		return (userId ? readStored(userId) : null) ?? emptyBlob();
	}

	/** Recently viewed items, newest first. */
	get items(): RecentItem[] {
		return this.#view().items;
	}

	recordView(input: RecentItemInput): void {
		if (!input.item_id) return;
		const entry: RecentItem = { ...input, viewed_at: input.viewed_at ?? Date.now() };
		this.#mutate((blob) => {
			blob.items = [entry, ...blob.items.filter((e) => e.item_id !== entry.item_id)].slice(
				0,
				RECENT_ITEMS_CAP,
			);
		});
	}

	recordWrite(wsSlug: string, at: number = Date.now()): void {
		if (!wsSlug) return;
		this.#mutate((blob) => {
			blob.writes = { ...blob.writes, [wsSlug]: at };
		});
	}

	/** When this browser last viewed `itemId`, or null. */
	viewedAt(itemId: string): number | null {
		return this.#view().items.find((e) => e.item_id === itemId)?.viewed_at ?? null;
	}

	/** When this browser last wrote in `wsSlug`, or null. */
	writtenAt(wsSlug: string): number | null {
		return this.#view().writes[wsSlug] ?? null;
	}

	/** The newer of the last view of any item in `wsSlug` and the last write there. */
	touchedAt(wsSlug: string): number | null {
		const blob = this.#view();
		let at: number | null = blob.writes[wsSlug] ?? null;
		for (const e of blob.items) {
			if (e.ws !== wsSlug) continue;
			if (at === null || e.viewed_at > at) at = e.viewed_at;
			break; // newest first: the first match is the newest view
		}
		return at;
	}
}

export const recentItems = new RecentItemsStore();
