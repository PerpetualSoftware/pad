import type { NeedsSort, NeedsView } from '#lib/types/index.ts';
import { isRecord, readOffset } from '#lib/scroll/stored.ts';

/** Where the reader was on the "Needs you" page, kept per history entry. */
export interface NeedsPlace {
	sort: NeedsSort;
	view: NeedsView;
	/** Workspace slugs of the groups that had loaded their own rows. */
	opened: string[];
	top: number;
}

const SORTS: readonly unknown[] = ['age', 'importance', 'simplicity'] satisfies NeedsSort[];
const VIEWS: readonly unknown[] = ['active', 'hidden'] satisfies NeedsView[];

/** A stored place, with the default for each part that does not hold up. */
export function readNeedsPlace(stored: unknown): NeedsPlace | null {
	if (!isRecord(stored)) return null;
	const { sort, view, opened, top } = stored;
	return {
		sort: SORTS.includes(sort) ? (sort as NeedsSort) : 'age',
		view: VIEWS.includes(view) ? (view as NeedsView) : 'active',
		opened: Array.isArray(opened) ? [...new Set(opened.filter((slug): slug is string => typeof slug === 'string' && slug !== ''))] : [],
		top: readOffset(top)
	};
}
