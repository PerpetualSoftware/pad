import { goto } from '$app/navigation';
import { page } from '$app/state';
import { untrack } from 'svelte';
import { SvelteMap } from 'svelte/reactivity';
import { authStore } from './auth.svelte';
import { recentItems, type RecentItem } from './recentItems.svelte';
import { historyLimit, purgeItemHistory, readHistory, writeHistory, type HistoryEntry, type Stack } from './itemHistoryStorage';
import { pendingMembership, workspaceClosed } from './workspacePersistence';

type Target = RecentItem & { index: number };
const empty = (): Stack => ({ entries: [], cursor: -1 });
let stack = $state.raw<Stack | null>(null);
let pane: { token: symbol; at: number } | null = null;
const visible = new SvelteMap<symbol, string>();

authStore.onIdentityChange((previous) => {
	if (!authStore.userId) purgeItemHistory();
	else if (previous) writeHistory(previous, empty());
	stack = null;
	pane = null;
	visible.clear();
});
authStore.onItemHistoryDisabled?.(clear);

function current(): Stack {
	return stack ?? readHistory(authStore.userId);
}

function save(next: Stack) {
	stack = next;
	persist(next);
}

// An admin's entries are stored only while membership of their workspace is confirmed, and it is
// asked again on page load and when support access changes. A write while that answer is pending
// would leave the workspace's entries out of storage, so wait for it, then write the stack if it
// is still the current one.
function persist(next: Stack) {
	const userId = authStore.userId;
	const waits = [...new Set(next.entries.map(e => e.ws))].map(pendingMembership).filter(wait => wait);
	if (!waits.length) {
		writeHistory(userId, next);
		return;
	}
	void Promise.all(waits).then(() => {
		if (stack === next && authStore.userId === userId) persist(next);
	});
}

function clear() {
	untrack(() => {
		pane = null;
		visible.clear();
		save(empty());
	});
}

function viewed(token: symbol, entry: HistoryEntry, embedded = false) {
	untrack(() => {
		if (!authStore.itemHistoryEnabled) {
			clear();
			return;
		}
		const { item_id, ws, owner_username } = entry;
		if (!item_id || workspaceClosed(ws)) return;
		visible.set(token, item_id);
		const { entries, cursor } = current();
		// A reload or the arrival of a history navigation keeps the forward branch.
		if (entries[cursor]?.item_id === item_id) return;
		const now = Date.now();
		const replace = embedded && pane?.token === token && now - pane.at < 1500;
		pane = embedded ? { token, at: now } : null;
		const next = entries.slice(0, replace ? cursor : cursor + 1);
		next.push({ item_id, ws, owner_username });
		if (next.length > historyLimit) next.shift();
		save({ entries: next, cursor: next.length - 1 });
	});
}

function targets(direction: -1 | 1): Target[] {
	if (!authStore.itemHistoryEnabled) return [];
	const { entries, cursor } = current();
	if (cursor < 0) return [];
	const rows = new Map(recentItems.items.map(row => [row.item_id, row]));
	const includeCursor = direction === -1 && visible.size === 0;
	const seen = new Set(includeCursor ? [] : [entries[cursor].item_id]);
	const result: Target[] = [];
	for (let index = includeCursor ? cursor : cursor + direction; entries[index]; index += direction) {
		const { item_id, ws, owner_username } = entries[index];
		const row = rows.get(item_id);
		if (!row || seen.has(item_id) || row.ws !== ws || row.owner_username !== owner_username ||
			!owner_username || !ws || !row.collection_slug) continue;
		seen.add(item_id);
		result.push({ ...row, index });
		if (direction === 1) break;
	}
	return result;
}

export function recentItemPath(row: RecentItem) {
	return `/${row.owner_username}/${row.ws}/${row.collection_slug}/${row.ref || row.item_id}`;
}

async function go(target: Target) {
	const before = current();
	if (!authStore.itemHistoryEnabled || before.entries[target.index]?.item_id !== target.item_id) return;
	const next = { entries: before.entries, cursor: target.index };
	const start = page.url.href;
	pane = null;
	save(next);
	try {
		await goto(recentItemPath(target));
		// A canceled SvelteKit navigation can resolve without changing the URL.
		if (page.url.href !== start) return;
	} catch {
		// A failed navigation leaves the original item on screen.
	}
	if (stack === next) save(before);
}

export const itemHistory = {
	viewed, clear, go,
	release(token: symbol) {
		visible.delete(token);
		if (pane?.token === token) pane = null;
	},
	get backList() { return targets(-1); },
	get back() { return targets(-1)[0] ?? null; },
	get forward() { return targets(1)[0] ?? null; },

	workspaceRecents(ws: string, owner: string, limit: number): RecentItem[] {
		const shown = new Set(visible.values());
		return recentItems.snapshot().items.filter(row =>
			row.ws === ws && row.owner_username === owner && owner && row.collection_slug && !shown.has(row.item_id)
		).slice(0, limit);
	}
};
