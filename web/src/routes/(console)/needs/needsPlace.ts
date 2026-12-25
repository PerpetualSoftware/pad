import type { NeedsSort, NeedsView } from '#lib/types/index.ts';
import { isRecord, readKeys, readOffset } from '#lib/scroll/stored.ts';

/** A row with its context open. Keys only: no text is stored. */
export interface OpenContext {
	/** The row, as `keyOf` names it. */
	row: string;
	/** The previews shown whole: `item` for its body, or a comment's id. */
	full: string[];
}

/** Where the reader was on the "Needs you" page, kept per history entry. */
export interface NeedsPlace {
	sort: NeedsSort;
	view: NeedsView;
	/** Workspace slugs of the groups that had loaded their own rows. */
	opened: string[];
	contexts: OpenContext[];
	top: number;
}

const SORTS: readonly unknown[] = ['age', 'importance', 'simplicity'] satisfies NeedsSort[];
const VIEWS: readonly unknown[] = ['active', 'hidden'] satisfies NeedsView[];

function readContexts(stored: unknown): OpenContext[] {
	if (!Array.isArray(stored)) return [];
	return stored.flatMap((open) =>
		isRecord(open) && typeof open.row === 'string' && open.row !== '' ? [{ row: open.row, full: readKeys(open.full) }] : []
	);
}

/** A stored place, with the default for each part that does not hold up. */
export function readNeedsPlace(stored: unknown): NeedsPlace | null {
	if (!isRecord(stored)) return null;
	const { sort, view, opened, contexts, top } = stored;
	return {
		sort: SORTS.includes(sort) ? (sort as NeedsSort) : 'age',
		view: VIEWS.includes(view) ? (view as NeedsView) : 'active',
		opened: readKeys(opened),
		contexts: readContexts(contexts),
		top: readOffset(top)
	};
}
