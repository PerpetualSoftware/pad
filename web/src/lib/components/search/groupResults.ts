import type { Collection, Item, SearchResult } from '#lib/types/index.ts';
import type { parseGoToTarget } from '#lib/stores/localSearch.svelte.ts';
import { relativeTime } from '#lib/utils/markdown.ts';
import {
	DEFAULT_ABANDONED_STATUSES,
	DEFAULT_TERMINAL_STATUSES,
	doneFieldKey,
	doneFieldTerminalOptions,
	getAbandonedOptions,
	getFieldValue,
} from '#lib/types/index.ts';

/**
 * A row the palette lists. A server result says where it matched; a row built
 * from the local index does not (that index covers titles, refs, tags and
 * field values and reports only a score), so it carries no `matched_in`
 * rather than a guessed one.
 */
export type PaletteResult = Omit<SearchResult, 'matched_in'> & {
	matched_in?: SearchResult['matched_in'];
};

/**
 * Label for a result row's workspace pill (TASK-4805).
 * Returns null when `r.workspace` is absent; otherwise, when `allMode` is true
 * or the result belongs to a different workspace than `currentSlug`, returns
 * the workspace name with slug fallback; else null.
 */
export function workspaceLabel(
	r: { workspace?: { slug: string; name?: string } },
	currentSlug: string | undefined,
	allMode: boolean,
): string | null {
	if (!r.workspace) return null;
	if (allMode || r.workspace.slug !== currentSlug) {
		return r.workspace.name || r.workspace.slug;
	}
	return null;
}

/**
 * Label for a collection (a Type in the palette's Filter panel): the
 * `collection_name` of the first result whose `collection_slug === slug`, else
 * the slug. Avoids reading collection
 * names from the current workspace's store when searching across workspaces.
 */
export function collectionChipLabel(
	slug: string,
	results: { item: { collection_slug?: string; collection_name?: string } }[],
): string {
	const match = results.find((r) => r.item.collection_slug === slug && r.item.collection_name);
	return match?.item.collection_name || slug;
}

/**
 * Relevance multiplier for local (in-RAM) search results (TASK-4805):
 * 0.35 when the item's done-field value is one of its collection's abandoned
 * options, 0.6 when it is one of the terminal options, else 1. `collections`
 * is the list of the item's own workspace; the collection is matched by slug.
 * An unknown collection reads `status` against the default words, so a done
 * row still ranks below an open one when its workspace has no list (TASK-5118).
 */
export function localStatusFactor(
	item: Pick<Item, 'collection_slug' | 'fields'>,
	collections: Collection[],
): number {
	const coll = collections.find((c) => c.slug === item.collection_slug);
	const key = coll ? doneFieldKey(coll) : 'status';
	const abandoned = coll ? getAbandonedOptions(coll) : DEFAULT_ABANDONED_STATUSES;
	const terminal = coll ? doneFieldTerminalOptions(coll) : DEFAULT_TERMINAL_STATUSES;
	const raw = getFieldValue(item as Item, key);
	if (typeof raw !== 'string') return 1;
	const val = raw.trim().toLowerCase();
	if (!val) return 1;
	if (abandoned.some((v) => v.trim().toLowerCase() === val)) {
		return 0.35;
	}
	if (terminal.some((v) => v.trim().toLowerCase() === val)) {
		return 0.6;
	}
	return 1;
}

/**
 * Whether a local (in-RAM) row is in its collection's terminal state: the
 * client mirror of the server's non_terminal rule (TASK-5111), for the
 * paths that never ask the server (`in:here` with a ready index, and the
 * offline fallback). The collection is matched by id, so a row from another
 * workspace never takes this workspace's schema. As on the server: the done
 * field's value, lower-cased and not trimmed, against its terminal values;
 * an unknown collection reads `status` against the defaults; no value, or
 * a non-string one, is not terminal.
 */
export function localIsTerminal(
	item: Pick<Item, 'collection_id' | 'fields'>,
	collections: Collection[],
): boolean {
	const coll = collections.find((c) => c.id === item.collection_id);
	const key = coll ? doneFieldKey(coll) : 'status';
	const terminal = coll ? doneFieldTerminalOptions(coll) : DEFAULT_TERMINAL_STATUSES;
	const raw = getFieldValue(item as Item, key);
	if (typeof raw !== 'string') return false;
	const val = raw.toLowerCase();
	return terminal.some((v) => v.toLowerCase() === val);
}

/**
 * Sort local (in-RAM) search results by relevance (rank desc, then updated_at
 * desc, then id asc) or by recency (updated_at desc, then id asc).
 */
export function sortLocalResults<T extends { rank: number; item: { id: string; updated_at?: string } }>(
	rows: T[],
	sortMode: 'relevance' | 'updated_at',
): T[] {
	return [...rows].sort((a, b) => {
		if (sortMode === 'relevance' && b.rank !== a.rank) {
			return b.rank - a.rank;
		}
		const aU = a.item.updated_at ?? '';
		const bU = b.item.updated_at ?? '';
		if (aU !== bU) return aU < bU ? 1 : -1;
		return a.item.id < b.item.id ? -1 : a.item.id > b.item.id ? 1 : 0;
	});
}

/**
 * Where the selection belongs after a page of results is appended
 * (TASK-2234): the selection follows the item, by id.
 */
export function reselectAfterAppend(
	before: PaletteResult[],
	after: PaletteResult[],
	idx: number,
): number {
	const selected = idx >= 0 ? before[idx] : undefined;
	if (!selected) return idx < 0 ? -1 : idx;
	return after.findIndex((r) => r.item.id === selected.item.id);
}

/**
 * What the palette's live region says (TASK-2234): the count of what a
 * search found, once every search it started has answered.
 */
export function resultAnnouncement(
	query: string,
	loading: boolean,
	contentLoading: boolean,
	count: number,
): string {
	if (!query.trim() || loading || contentLoading) return '';
	return `${count} result${count === 1 ? '' : 's'}`;
}

/**
 * The source label shown beside a result's snippet: "in comment", "in note"
 * or "in decision" when the snippet was cut from a comment, an implementation
 * note or a decision-log entry (TASK-4491), the wording the CLI uses. Every
 * other source reads as the item's own text and gets no label.
 */
export function matchMarker(result: Pick<PaletteResult, 'matched_in'>): string {
	switch (result.matched_in) {
		case 'comment':
		case 'note':
		case 'decision':
			return `in ${result.matched_in}`;
		default:
			return '';
	}
}

/**
 * What is remembered about you (TASK-5099), as the number group reads it: your
 * views on any device, and your writes in this browser. A snapshot of
 * `recentItems` satisfies it; tests pass a plain object.
 */
export interface Recency {
	/** When you last viewed this item, epoch ms, or null. */
	viewedAt(itemId: string): number | null;
	/** The newer of your last view of any item there and this browser's last write there. */
	touchedAt(wsSlug: string): number | null;
	/** This browser's last write there, when known; tells "you edited" from "you were here". */
	writtenAt?(wsSlug: string): number | null;
}

/**
 * The palette's number group (TASK-5099): the direct hits for a bare number or
 * a ref, one per workspace (per prefix for a ref). Ordered by an item you
 * viewed (newest first), then a workspace you touched (newest first), then the
 * server's order (`updated_at DESC`); ties keep the server's order. A query
 * that is not a number or a ref gives no group.
 */
export function numberGroup(
	results: PaletteResult[],
	target: ReturnType<typeof parseGoToTarget>,
	recency: Recency,
): PaletteResult[] {
	if (!target) return [];
	const prefix = target.ref ? target.ref.slice(0, target.ref.lastIndexOf('-')).toUpperCase() : null;
	const rows = results.filter((r) => {
		if (r.matched_in !== 'ref') return false;
		if (r.item.item_number !== undefined && r.item.item_number !== target.num) return false;
		if (prefix !== null && (r.item.collection_prefix ?? '').toUpperCase() !== prefix) return false;
		return true;
	});
	const keyed = rows.map((r, index) => {
		const viewed = recency.viewedAt(r.item.id);
		if (viewed !== null) return { r, index, tier: 0, at: viewed };
		const touched = r.workspace ? recency.touchedAt(r.workspace.slug) : null;
		if (touched !== null) return { r, index, tier: 1, at: touched };
		return { r, index, tier: 2, at: 0 };
	});
	keyed.sort((a, b) => a.tier - b.tier || b.at - a.at || a.index - b.index);
	return keyed.map((k) => k.r);
}

export interface TouchLabel {
	/**
	 * viewed: you viewed this item. edited: you last wrote in its workspace.
	 * visited: you last viewed another item in its workspace. updated: nothing
	 * of yours; the item's own last update (anyone's).
	 */
	kind: 'viewed' | 'edited' | 'visited' | 'updated';
	/** Epoch ms. */
	at: number;
	text: string;
}

/**
 * Which signal ordered a number-group row, and its age, for the row's right
 * edge: "viewed 2h ago", "you edited 3d ago", "you were here 5h ago",
 * "updated 5d ago". Null when the row carries no time at all.
 */
export function touchLabel(result: PaletteResult, recency: Recency, now: number | Date = Date.now()): TouchLabel | null {
	const viewed = recency.viewedAt(result.item.id);
	if (viewed !== null) return { kind: 'viewed', at: viewed, text: `viewed ${relativeTime(viewed, now)}` };
	const slug = result.workspace?.slug;
	const touched = slug ? recency.touchedAt(slug) : null;
	if (slug && touched !== null) {
		const wrote = recency.writtenAt?.(slug) ?? null;
		return wrote === touched
			? { kind: 'edited', at: touched, text: `you edited ${relativeTime(touched, now)}` }
			: { kind: 'visited', at: touched, text: `you were here ${relativeTime(touched, now)}` };
	}
	const updated = result.item.updated_at ? Date.parse(result.item.updated_at) : NaN;
	if (!Number.isFinite(updated)) return null;
	return { kind: 'updated', at: updated, text: `updated ${relativeTime(updated, now)}` };
}
