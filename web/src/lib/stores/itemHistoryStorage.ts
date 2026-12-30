import { canPersistWorkspace } from './workspacePersistence';
import type { RecentItem } from './recentItems.svelte';

const prefix = 'pad-item-history:';
export const historyLimit = 50;
export type HistoryEntry = Pick<RecentItem, 'item_id' | 'ws' | 'owner_username'>;
export type Stack = { entries: HistoryEntry[]; cursor: number };

export function purgeItemHistory(): void {
	try {
		for (let i = sessionStorage.length - 1; i >= 0; i--) {
			const key = sessionStorage.key(i);
			if (key?.startsWith(prefix)) sessionStorage.removeItem(key);
		}
	} catch {
		// Storage is optional.
	}
}

export function readHistory(userId: string): Stack {
	if (userId) {
		try {
			const raw = JSON.parse(sessionStorage.getItem(prefix + userId) ?? 'null');
			if (raw?.v === 1 && Array.isArray(raw.entries) && raw.entries.length <= historyLimit &&
				Number.isInteger(raw.cursor) && raw.cursor >= 0 && raw.cursor < raw.entries.length &&
				raw.entries.every((e: HistoryEntry) => typeof e?.item_id === 'string' && e.item_id &&
					typeof e.ws === 'string' && typeof e.owner_username === 'string')) {
				return { entries: raw.entries, cursor: raw.cursor };
			}
		} catch {
			// Ignore malformed or unavailable storage.
		}
	}
	return { entries: [], cursor: -1 };
}

export function writeHistory(userId: string, stack: Stack): void {
	if (!userId) return;
	try {
		let cursor = -1;
		const entries: HistoryEntry[] = [];
		stack.entries.forEach(({ item_id, ws, owner_username }, index) => {
			if (!canPersistWorkspace(ws)) return;
			entries.push({ item_id, ws, owner_username });
			if (index <= stack.cursor) cursor = entries.length - 1;
		});
		// Without a stored entry at or before the cursor, a forward entry would read as the current one.
		if (cursor < 0) sessionStorage.removeItem(prefix + userId);
		else sessionStorage.setItem(prefix + userId, JSON.stringify({ v: 1, entries, cursor }));
	} catch {
		// Keep the in-memory stack when storage is unavailable.
	}
}

// Addresses an item was renamed away from while this tab showed it (BUG-5576).
// The server keeps no old slugs, so a reload or Back at one answers not found;
// this says which item it was. Under `prefix`, so purgeItemHistory drops it too.
const addressPrefix = `${prefix}address:`;
const addressLimit = 20;
type RetiredAddress = { ws: string; address: string; item_id: string };

function readRetiredAddresses(userId: string): RetiredAddress[] {
	try {
		const raw = JSON.parse(sessionStorage.getItem(addressPrefix + userId) ?? '[]');
		return Array.isArray(raw) ? raw.filter((e) => typeof e?.item_id === 'string' && e.item_id) : [];
	} catch {
		return [];
	}
}

export function retireAddress(userId: string, ws: string, address: string, itemId: string): void {
	if (!canPersistWorkspace(ws)) return;
	const others = readRetiredAddresses(userId).filter((e) => e.ws !== ws || e.address !== address);
	const kept = [{ ws, address, item_id: itemId }, ...others].slice(0, addressLimit);
	try {
		sessionStorage.setItem(addressPrefix + userId, JSON.stringify(kept));
	} catch {
		// Storage is optional.
	}
}

/** The item `address` named before a rename in this tab, if it is known. */
export function itemAtRetiredAddress(userId: string, ws: string, address: string): string | undefined {
	return readRetiredAddresses(userId).find((e) => e.ws === ws && e.address === address)?.item_id;
}
