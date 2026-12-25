// Keeps the collection list's reading position across the split pane opening
// and closing (BUG-3165).
//
// The list's scroll container CHANGES with the split: with no pane the page
// scrolls in the layout's `.main-content`; with an item open beside the list,
// `.collection-page.pane-open` clips to the viewport and the list scrolls in its
// own `.list-column`. Nothing carried the position across that switch, so
// opening an item from a scrolled list dropped the list to its top (the clicked
// row off screen) and closing it jumped the list again.
//
// On a phone the item covers the list and the list keeps scrolling in
// `.main-content`, so opening and closing hand nothing over (BUG-5316,
// BUG-5317). Crossing the phone breakpoint with an item open does.
//
// Table view is the exception (BUG-3164): the table's own `.table-scroll` is
// the scroller with or without the pane, so the container does not change. The
// anchor is still worth holding there, since the table narrows and its rows can
// reflow when the pane opens.
//
// A pixel copy is wrong: the column is narrower than the page, so rows reflow
// to a different height. Instead an ANCHOR ROW is kept at the same place on
// screen — the pane item's own row when it is visible (the row the reader just
// clicked, or is closing), otherwise the first row showing at the top of the
// old container.
//
// Rows are found by `data-item-key` (`itemUrlId`, the value `?item=` carries)
// or `data-item-slug`, both stamped by `ItemCard` and `TableView`.

import type { RowPlace } from '#lib/scroll/stored.ts';

export interface ListAnchor {
	/** `data-item-key` of the anchor row. */
	key: string;
	/** The row's top edge in VIEWPORT coordinates when captured. */
	clientTop: number;
}

/** A position on its way from one layout to the other. */
export interface ListHandoff {
	anchor: ListAnchor;
	/** The layout it is for: the list beside the open item, or on its own. */
	split: boolean;
	/** The pane opened or closed, rather than the width changing. */
	navigated: boolean;
}

export interface RowWatch {
	/** Where the row was when the list last stood still; null while it is out of sight. */
	settled: () => ListAnchor | null;
	stop: () => void;
}

function rows(scroller: HTMLElement): HTMLElement[] {
	return Array.from(scroller.querySelectorAll<HTMLElement>('[data-item-key]'));
}

function findRow(scroller: HTMLElement, keyOrSlug: string): HTMLElement | null {
	for (const row of rows(scroller)) {
		if (row.dataset.itemKey === keyOrSlug || row.dataset.itemSlug === keyOrSlug) return row;
	}
	return null;
}

/**
 * The box a row takes up in the list. In list view it is around the card, and it
 * has the placeholder height while the row is not drawn. The card inside it then
 * still measures its full height, so whether a row shows is asked of the box.
 */
const boxOf = (row: HTMLElement): HTMLElement => row.closest<HTMLElement>('.list-row') ?? row;

/** The anchor for one row, or null when none of it is inside the scroller's visible band. */
export function captureRowAnchor(scroller: HTMLElement, keyOrSlug: string): ListAnchor | null {
	const band = scroller.getBoundingClientRect();
	const row = findRow(scroller, keyOrSlug);
	if (!row) return null;
	const r = boxOf(row).getBoundingClientRect();
	if (!(r.height > 0 && r.bottom > band.top && r.top < band.bottom)) return null;
	return { key: row.dataset.itemKey!, clientTop: row.getBoundingClientRect().top };
}

/**
 * The anchor for `scroller` as it is rendered NOW: the `preferred` item's row
 * when any of it is inside the scroller's visible band, else the first row whose
 * bottom is below the band's top. Null when no row is laid out (hidden list,
 * empty list) — the caller then leaves the scroll position alone.
 */
export function captureListAnchor(
	scroller: HTMLElement,
	preferred: string | null,
): ListAnchor | null {
	const band = scroller.getBoundingClientRect();
	if (band.height <= 0) return null;
	const own = preferred ? captureRowAnchor(scroller, preferred) : null;
	if (own) return own;
	for (const row of rows(scroller)) {
		const r = boxOf(row).getBoundingClientRect();
		if (r.height > 0 && r.bottom > band.top + 1) {
			return { key: row.dataset.itemKey!, clientTop: row.getBoundingClientRect().top };
		}
	}
	return null;
}

/**
 * The first row that shows, measured from the scroller's own top edge. Not the
 * open item's row if there is another: the reader can change that item on its
 * own page, and Back would then follow it to its new group.
 */
export function captureRowPlace(scroller: HTMLElement | null, openItem: string | null): RowPlace | undefined {
	const band = scroller?.getBoundingClientRect();
	if (!scroller || !band || band.height <= 0) return undefined;
	let own: RowPlace | undefined;
	for (const row of rows(scroller)) {
		const r = boxOf(row).getBoundingClientRect();
		if (!(r.height > 0 && r.bottom > band.top + 1)) continue;
		if (own && r.top >= band.bottom) break;
		const place = { key: row.dataset.itemKey!, top: row.getBoundingClientRect().top - band.top };
		if (openItem === null || (row.dataset.itemKey !== openItem && row.dataset.itemSlug !== openItem)) return place;
		own ??= place;
	}
	return own;
}

export interface RowFinder {
	/**
	 * How far the row with a key is from the scroller's top edge, or null when it
	 * is not laid out there. For a call on every frame: the row is looked up once
	 * and kept until its element leaves the scroller or gets another key.
	 */
	top: (key: string) => number | null;
	/** Leaves it to the browser again which rows to draw. */
	done: () => void;
}

/**
 * Finds a row to restore a list to, and has the browser draw every row down to
 * it until `done`. A row that has not been drawn has a placeholder height, so
 * the rows above could still grow once the place is reached. And a row cut off
 * by the top edge can, at that height, end above it: WebKit then never draws it,
 * and the rows below stay too high (BUG-5333). The browser keeps the real
 * heights afterwards.
 */
export function rowFinder(getScroller: () => HTMLElement | null): RowFinder {
	let row: HTMLElement | undefined;
	const drawn = new Set<HTMLElement>();
	const find = (scroller: HTMLElement, key: string) => {
		const all = rows(scroller);
		const at = all.findIndex((el) => el.dataset.itemKey === key);
		for (const el of all.slice(0, at + 1)) {
			const box = boxOf(el);
			box.style.setProperty('content-visibility', 'visible');
			drawn.add(box);
		}
		return all[at];
	};
	return {
		top: (key) => {
			const scroller = getScroller();
			if (!scroller) return null;
			if (!row || row.dataset.itemKey !== key || !row.isConnected || !scroller.contains(row)) row = find(scroller, key);
			const box = row?.getBoundingClientRect();
			return box && box.height > 0 ? box.top - scroller.getBoundingClientRect().top : null;
		},
		done: () => {
			for (const box of drawn) box.style.removeProperty('content-visibility');
			drawn.clear();
			row = undefined;
		},
	};
}

/**
 * Remember where one row is. It is read a moment after the last scroll, so a
 * scroll that a width change itself causes comes too late to replace the place
 * the row had before.
 */
export function watchRowAnchor(getScroller: () => HTMLElement | null, keyOrSlug: string): RowWatch {
	let anchor: ListAnchor | null = null;
	let timer: ReturnType<typeof setTimeout>;
	const settle = () => {
		clearTimeout(timer);
		timer = setTimeout(() => {
			const scroller = getScroller();
			anchor = scroller && captureRowAnchor(scroller, keyOrSlug);
		}, 150);
	};
	settle();
	// Captured on the document: the table's scroller can mount later.
	document.addEventListener('scroll', settle, { capture: true, passive: true });
	return {
		settled: () => anchor,
		stop: () => {
			clearTimeout(timer);
			document.removeEventListener('scroll', settle, { capture: true });
		},
	};
}

/**
 * `anchor`, moved as little as needed for its whole row to fit inside
 * `scroller`'s padding (on a phone the bars cover the padding). The top wins
 * when the row is taller than that.
 */
export function anchorInView(scroller: HTMLElement, anchor: ListAnchor): ListAnchor {
	const row = findRow(scroller, anchor.key);
	if (!row) return anchor;
	const band = scroller.getBoundingClientRect();
	const style = getComputedStyle(scroller);
	const top = band.top + (parseFloat(style.paddingTop) || 0);
	const bottom = band.bottom - (parseFloat(style.paddingBottom) || 0);
	const last = bottom - row.getBoundingClientRect().height;
	return { key: anchor.key, clientTop: Math.max(top, Math.min(anchor.clientTop, last)) };
}

/**
 * Scroll `scroller` so the anchor row's top is back at `anchor.clientTop`.
 * Returns the scrollTop it wrote, or null when the row is not in `scroller`.
 */
export function applyListAnchor(scroller: HTMLElement, anchor: ListAnchor): number | null {
	const row = findRow(scroller, anchor.key);
	if (!row) return null;
	const delta = row.getBoundingClientRect().top - anchor.clientTop;
	if (Math.abs(delta) >= 1) scroller.scrollTop += delta;
	return scroller.scrollTop;
}

/**
 * Apply `anchor` now, then keep re-applying for a few frames while the new
 * layout settles (the pane's content and the reflowed rows can still move the
 * row). Stops as soon as anything else moves the scroller — the reader
 * scrolling, or a restore that owns it — or after `budgetMs`. Returns a cancel,
 * or null when nothing was applied (no scroller, or the row is not in it).
 *
 * `resizing` is for a width change: the sidebar slides in or out and reflows the
 * rows for many frames, so the hold lasts longer, and the browser's own scroll
 * anchoring is off meanwhile, or its shifts would read as the reader scrolling.
 * The row is also kept inside the scroller, which may have become much shorter,
 * as when a phone is turned.
 */
export function holdListAnchor(
	getScroller: () => HTMLElement | null,
	anchor: ListAnchor,
	{ resizing = false, budgetMs = resizing ? 1000 : 500 }: { resizing?: boolean; budgetMs?: number } = {},
): (() => void) | null {
	let cancelled = false;
	let frame = 0;
	const start = performance.now();
	const first = getScroller();
	let scroller = first;
	// Measured on every pass: a row that is not drawn yet has no height.
	const apply = (el: HTMLElement) => applyListAnchor(el, resizing ? anchorInView(el, anchor) : anchor);
	let last = first ? apply(first) : null;
	if (last === null) return null;
	const prevAnchoring = first!.style.overflowAnchor;
	if (resizing) first!.style.overflowAnchor = 'none';
	const finish = () => {
		if (resizing) first!.style.overflowAnchor = prevAnchoring;
	};
	const tick = () => {
		frame = 0;
		if (cancelled) return;
		const now = getScroller();
		// Another scroller (the split toggled again) or an outside write: stop.
		if (now !== scroller || !now || now.scrollTop !== last) return finish();
		last = apply(now);
		if (last === null || performance.now() - start > budgetMs) return finish();
		frame = requestAnimationFrame(tick);
	};
	frame = requestAnimationFrame(tick);
	return () => {
		// Once the hold is over, the style is no longer this hold's to restore.
		if (frame) {
			cancelAnimationFrame(frame);
			finish();
		}
		cancelled = true;
		scroller = null;
	};
}
