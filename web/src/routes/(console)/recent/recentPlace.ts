import { isRecord, readOffset } from '#lib/scroll/stored.ts';

/** Where the reader was on the Recent page, kept per history entry. */
export interface RecentPlace {
	/** The ids of the listed items, in the order they were shown. */
	ids: string[];
	top: number;
}

/** A stored place, or null when it names no items: that visit starts over. */
export function readRecentPlace(stored: unknown): RecentPlace | null {
	if (!isRecord(stored) || !Array.isArray(stored.ids)) return null;
	const ids = [...new Set(stored.ids.filter((id): id is string => typeof id === 'string' && id !== ''))];
	return ids.length ? { ids, top: readOffset(stored.top) } : null;
}
