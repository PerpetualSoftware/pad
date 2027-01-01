import type { AfterNavigate } from '$app/navigation';

// Pathnames of the history entries this document has visited, by history index.
// SvelteKit's navigation events do not say whether a goto replaced its entry, so the
// index is read from the state SvelteKit keeps on each entry. A missing index only
// means Back falls to the parent page.
const visited = new Map<number, string>();

function currentIndex(): number | null {
	const index: unknown = history.state?.['sveltekit:metadata']?.historyIndex;
	return typeof index === 'number' ? index : null;
}

/** Call after every navigation that is not shallow. */
export function recordNavigation(nav: Pick<AfterNavigate, 'type' | 'to'>): void {
	const index = currentIndex();
	if (index === null) {
		visited.clear();
		return;
	}
	// A push drops the forward entries. After a replace or an enter, forgetting them is safe.
	if (nav.type !== 'popstate') {
		for (const key of visited.keys()) if (key > index) visited.delete(key);
	}
	if (nav.to) visited.set(index, nav.to.url.pathname);
}

/**
 * Whether an earlier entry of this document is on another page. Entries on the same
 * path do not count: opening an item over a list only changes the query.
 */
export function hasEarlierPage(pathname: string): boolean {
	const index = currentIndex();
	if (index === null) return false;
	for (const [key, path] of visited) if (key < index && path !== pathname) return true;
	return false;
}

export function __resetInAppHistoryForTests(): void {
	visited.clear();
}
