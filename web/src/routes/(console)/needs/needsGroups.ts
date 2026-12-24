import type { NeedsResponse, NeedsRow } from '#lib/types/index.ts';

/** One workspace's part of the "Needs you" page (TASK-4692). */
export interface NeedsGroup {
	slug: string;
	name: string;
	/** Rows the workspace has in the view, shown or not. Never below `rows.length`. */
	count: number;
	rows: NeedsRow[];
	/**
	 * 0 while the rows come from page 1. Once the group has loaded its own, the
	 * number of the request that brought them, so two answers can be told apart
	 * by age.
	 */
	ownRequest: number;
	/** Where the group's own list continues; '' when it holds everything. */
	cursor: string;
}

export function keyOf(row: NeedsRow): string {
	return `${row.workspace.slug}/${row.item.ref}`;
}

/**
 * Page 1 as groups: first appearance in the rows, so the server's sort carries
 * through, then every other workspace with a count, in the server's order.
 */
export function groupPage(rows: NeedsRow[], workspaces: NeedsResponse['workspaces']): NeedsGroup[] {
	const bySlug = new Map<string, NeedsGroup>();
	const groupOf = (slug: string, name: string) => {
		let g = bySlug.get(slug);
		if (!g) bySlug.set(slug, (g = { slug, name, count: 0, rows: [], ownRequest: 0, cursor: '' }));
		return g;
	};
	for (const row of rows) groupOf(row.workspace.slug, row.workspace.name).rows.push(row);
	for (const w of workspaces) groupOf(w.slug, w.name).count = w.count;
	for (const g of bySlug.values()) g.count = Math.max(g.count, g.rows.length);
	return [...bySlug.values()];
}

/**
 * A workspace's own answer as its group. `before` is set when the answer
 * continues a list already shown: its rows go after those, without duplicates.
 */
export function groupFromOwn(
	slug: string,
	name: string,
	res: NeedsResponse,
	rows: NeedsRow[],
	ownRequest: number,
	before: NeedsRow[] = []
): NeedsGroup {
	const have = new Set(before.map(keyOf));
	const all = [...before, ...rows.filter((r) => !have.has(keyOf(r)))];
	const entry = (res.workspaces ?? []).find((w) => w.slug === slug);
	return {
		slug,
		name: entry?.name ?? name,
		count: Math.max(entry?.count ?? 0, all.length),
		rows: all,
		ownRequest,
		cursor: res.next_cursor ?? ''
	};
}

/**
 * `groups` with `next` in place of the group of the same workspace (added when
 * there is none), and how much the total moves by it.
 */
export function replaceGroup(groups: NeedsGroup[], next: NeedsGroup): { groups: NeedsGroup[]; delta: number } {
	const old = groups.find((g) => g.slug === next.slug);
	return {
		groups: old ? groups.map((g) => (g === old ? next : g)) : [...groups, next],
		delta: next.count - (old?.count ?? 0)
	};
}

/**
 * The groups to show: those with anything left, in the order of `order`, a list
 * of workspace slugs. One not in it goes last and is added to it. Slugs are
 * never taken out, so a group that left and comes back finds its old place.
 */
export function arrange(groups: NeedsGroup[], order: string[]): NeedsGroup[] {
	const left = groups.filter((g) => g.count > 0);
	for (const g of left) if (!order.includes(g.slug)) order.push(g.slug);
	return left.sort((a, b) => order.indexOf(a.slug) - order.indexOf(b.slug));
}
