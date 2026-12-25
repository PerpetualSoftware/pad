import { describe, it, expect, afterEach, vi } from 'vitest';
import { anchorInView, captureListAnchor, applyListAnchor, holdListAnchor, watchRowAnchor, captureRowPlace, rowFinder } from './listScrollHandoff';

// jsdom has no layout, so a fake list lays its rows out from `scrollTop`:
// the scroller's band is [bandTop, bandTop + height) in the viewport and row i
// sits at bandTop + i * rowHeight - scrollTop.
function makeList(opts: { rows: number; rowHeight: number; bandTop: number; height: number; keyOf?: (i: number) => string }) {
	const scroller = document.createElement('div');
	let scrollTop = 0;
	Object.defineProperty(scroller, 'scrollTop', {
		get: () => scrollTop,
		set: (v: number) => {
			scrollTop = Math.max(0, v);
		},
	});
	const rect = (top: number, h: number) => ({ top, bottom: top + h, height: h, left: 0, right: 100, width: 100, x: 0, y: top, toJSON() {} }) as DOMRect;
	scroller.getBoundingClientRect = () => rect(opts.bandTop, opts.height);
	const state = { rowHeight: opts.rowHeight };
	for (let i = 0; i < opts.rows; i++) {
		const row = document.createElement('a');
		row.dataset.itemKey = opts.keyOf ? opts.keyOf(i) : `K-${i}`;
		row.dataset.itemSlug = `slug-${i}`;
		row.getBoundingClientRect = () => rect(opts.bandTop + i * state.rowHeight - scrollTop, state.rowHeight);
		scroller.appendChild(row);
	}
	document.body.appendChild(scroller);
	return { scroller, state };
}

afterEach(() => {
	document.body.innerHTML = '';
	vi.useRealTimers();
});

describe('captureListAnchor', () => {
	it('anchors on the preferred row when it is visible (by key or slug)', () => {
		const { scroller } = makeList({ rows: 50, rowHeight: 100, bandTop: 50, height: 700 });
		scroller.scrollTop = 600; // rows 6.. visible; row 9 at 50 + 900 - 600 = 350
		expect(captureListAnchor(scroller, 'K-9')).toEqual({ key: 'K-9', clientTop: 350 });
		expect(captureListAnchor(scroller, 'slug-9')).toEqual({ key: 'K-9', clientTop: 350 });
	});

	it('falls back to the top visible row when the preferred row is off screen or absent', () => {
		const { scroller } = makeList({ rows: 50, rowHeight: 100, bandTop: 50, height: 700 });
		scroller.scrollTop = 650; // row 6 spans 0..100 in the viewport: its bottom is below the band top
		expect(captureListAnchor(scroller, 'K-40')).toEqual({ key: 'K-6', clientTop: 0 });
		expect(captureListAnchor(scroller, 'nope')).toEqual({ key: 'K-6', clientTop: 0 });
		expect(captureListAnchor(scroller, null)).toEqual({ key: 'K-6', clientTop: 0 });
	});

	it('returns null for a list that is not laid out', () => {
		const { scroller } = makeList({ rows: 5, rowHeight: 100, bandTop: 50, height: 0 });
		expect(captureListAnchor(scroller, 'K-1')).toBeNull();
		const empty = makeList({ rows: 0, rowHeight: 100, bandTop: 50, height: 700 });
		expect(captureListAnchor(empty.scroller, null)).toBeNull();
	});
});

describe('anchorInView', () => {
	it('leaves an anchor alone when its row fits, or is not in the scroller', () => {
		const { scroller } = makeList({ rows: 50, rowHeight: 100, bandTop: 50, height: 700 });
		expect(anchorInView(scroller, { key: 'K-9', clientTop: 350 })).toEqual({ key: 'K-9', clientTop: 350 });
		expect(anchorInView(scroller, { key: 'gone', clientTop: 5000 })).toEqual({ key: 'gone', clientTop: 5000 });
	});

	it('brings the row inside the padding when the scroller became shorter', () => {
		const { scroller } = makeList({ rows: 50, rowHeight: 100, bandTop: 50, height: 300 });
		scroller.style.padding = '44px 0 56px';
		expect(anchorInView(scroller, { key: 'K-9', clientTop: 600 })).toEqual({ key: 'K-9', clientTop: 194 });
		expect(anchorInView(scroller, { key: 'K-9', clientTop: 0 })).toEqual({ key: 'K-9', clientTop: 94 });
	});

	it('shows the top of a row taller than the scroller', () => {
		const { scroller } = makeList({ rows: 50, rowHeight: 400, bandTop: 50, height: 300 });
		expect(anchorInView(scroller, { key: 'K-9', clientTop: 200 })).toEqual({ key: 'K-9', clientTop: 50 });
	});
});

describe('applyListAnchor', () => {
	it('puts the anchor row back at its viewport top in a scroller with different row heights', () => {
		const { scroller } = makeList({ rows: 50, rowHeight: 140, bandTop: 50, height: 700 });
		// Captured in the other layout: K-9 at clientTop 350. Here K-9 is at
		// 50 + 9 * 140 = 1310 with scrollTop 0, so scrollTop must become 960.
		expect(applyListAnchor(scroller, { key: 'K-9', clientTop: 350 })).toBe(960);
		expect(scroller.children[9].getBoundingClientRect().top).toBe(350);
	});

	it('returns null and leaves the scroller alone when the row is not in it', () => {
		const { scroller } = makeList({ rows: 5, rowHeight: 100, bandTop: 50, height: 700 });
		scroller.scrollTop = 30;
		expect(applyListAnchor(scroller, { key: 'gone', clientTop: 10 })).toBeNull();
		expect(scroller.scrollTop).toBe(30);
	});

	it('holdListAnchor reports that nothing was applied (null) for a missing row or scroller', () => {
		const { scroller } = makeList({ rows: 5, rowHeight: 100, bandTop: 50, height: 700 });
		expect(holdListAnchor(() => scroller, { key: 'gone', clientTop: 10 })).toBeNull();
		expect(holdListAnchor(() => null, { key: 'K-1', clientTop: 10 })).toBeNull();
	});
});

describe('holdListAnchor', () => {
	it('re-applies while the layout settles, and stops once something else moves the scroller', () => {
		let raf: FrameRequestCallback[] = [];
		vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => (raf.push(cb), raf.length));
		vi.stubGlobal('cancelAnimationFrame', () => {});
		const flush = () => {
			const q = raf;
			raf = [];
			q.forEach((cb) => cb(0));
		};
		const { scroller, state } = makeList({ rows: 50, rowHeight: 100, bandTop: 50, height: 700 });
		holdListAnchor(() => scroller, { key: 'K-9', clientTop: 350 });
		expect(scroller.scrollTop).toBe(600);
		state.rowHeight = 120; // rows reflow a frame later
		flush();
		expect(scroller.children[9].getBoundingClientRect().top).toBe(350);
		scroller.scrollTop = 5; // the reader scrolls
		state.rowHeight = 150;
		flush();
		expect(scroller.scrollTop).toBe(5);
		vi.unstubAllGlobals();
	});
});

describe('holdListAnchor while the width changes', () => {
	it('turns scroll anchoring off for the hold, and puts it back when canceled', () => {
		const { scroller } = makeList({ rows: 50, rowHeight: 100, bandTop: 50, height: 700 });
		scroller.style.overflowAnchor = 'auto';
		const anchor = { key: 'K-9', clientTop: 350 };
		const release = holdListAnchor(() => scroller, anchor, { resizing: true })!;
		expect(scroller.style.overflowAnchor).toBe('none');
		release();
		expect(scroller.style.overflowAnchor).toBe('auto');
		holdListAnchor(() => scroller, anchor)!();
		expect(scroller.style.overflowAnchor).toBe('auto');
	});

	it('follows rows that keep reflowing, and stops when the reader scrolls', async () => {
		const { scroller, state } = makeList({ rows: 50, rowHeight: 100, bandTop: 50, height: 700 });
		const frame = () => new Promise((r) => requestAnimationFrame(r));
		holdListAnchor(() => scroller, { key: 'K-9', clientTop: 350 }, { resizing: true });
		state.rowHeight = 140;
		await frame();
		await frame();
		expect(scroller.children[9].getBoundingClientRect().top).toBe(350);
		scroller.scrollTop = 20;
		await frame();
		await frame();
		expect(scroller.scrollTop).toBe(20);
		expect(scroller.style.overflowAnchor).not.toBe('none');
	});
});

describe('watchRowAnchor', () => {
	it('keeps the place the row had when the list last stood still', () => {
		vi.useFakeTimers();
		const { scroller, state } = makeList({ rows: 50, rowHeight: 100, bandTop: 50, height: 700 });
		const scrollTo = (y: number) => {
			scroller.scrollTop = y;
			scroller.dispatchEvent(new Event('scroll'));
		};
		const watch = watchRowAnchor(() => scroller, 'slug-9');
		expect(watch.settled()).toBeNull();
		scrollTo(600);
		vi.advanceTimersByTime(150);
		expect(watch.settled()).toEqual({ key: 'K-9', clientTop: 350 });

		// The rows reflow and the browser scrolls: the old place still answers.
		state.rowHeight = 140;
		scrollTo(700);
		vi.advanceTimersByTime(100);
		expect(watch.settled()).toEqual({ key: 'K-9', clientTop: 350 });
		vi.advanceTimersByTime(50);
		expect(watch.settled()).toEqual({ key: 'K-9', clientTop: 610 });

		scrollTo(3000);
		vi.advanceTimersByTime(150);
		expect(watch.settled(), 'scrolled out of sight').toBeNull();

		scrollTo(700);
		watch.stop();
		vi.advanceTimersByTime(150);
		expect(watch.settled(), 'stopped').toBeNull();
	});
});

describe('captureRowPlace', () => {
	it("is relative to the scroller's top edge, and negative for a row cut off by it", () => {
		const { scroller } = makeList({ rows: 50, rowHeight: 100, bandTop: 50, height: 700 });
		scroller.scrollTop = 650;
		expect(captureRowPlace(scroller, null)).toEqual({ key: 'K-6', top: -50 });
		expect(captureRowPlace(scroller, 'K-9')).toEqual({ key: 'K-6', top: -50 });
	});

	it('is the next row when the first is the open item, which can move to another group', () => {
		const { scroller } = makeList({ rows: 50, rowHeight: 100, bandTop: 50, height: 700 });
		scroller.scrollTop = 650;
		expect(captureRowPlace(scroller, 'K-6')).toEqual({ key: 'K-7', top: 50 });
		expect(captureRowPlace(scroller, 'slug-6')).toEqual({ key: 'K-7', top: 50 });
	});

	it('is the open item when no other row shows', () => {
		const { scroller } = makeList({ rows: 50, rowHeight: 1000, bandTop: 50, height: 700 });
		scroller.scrollTop = 6100;
		expect(captureRowPlace(scroller, 'K-6')).toEqual({ key: 'K-6', top: -100 });
	});

	it('is undefined without a scroller or a row', () => {
		expect(captureRowPlace(null, 'K-1')).toBeUndefined();
		expect(captureRowPlace(makeList({ rows: 0, rowHeight: 100, bandTop: 50, height: 700 }).scroller, null)).toBeUndefined();
	});
});

// A row that is not drawn has a placeholder box, and its card, as tall as ever,
// sticks out of it.
describe('a card taller than the box of its row', () => {
	function listWithPlaceholder() {
		const list = makeList({ rows: 50, rowHeight: 100, bandTop: 50, height: 700 });
		list.scroller.scrollTop = 680; // row 6 ends 20 px below the top edge
		const card = list.scroller.children[6] as HTMLElement;
		const { top } = card.getBoundingClientRect();
		const box = document.createElement('div');
		box.className = 'list-row';
		box.getBoundingClientRect = () => ({ top, bottom: top + 60, height: 60 }) as DOMRect;
		card.replaceWith(box);
		box.append(card);
		return list.scroller;
	}

	it('does not show when its box ends above the top edge', () => {
		const scroller = listWithPlaceholder();
		expect(captureRowPlace(scroller, null)).toEqual({ key: 'K-7', top: 20 });
		expect(captureListAnchor(scroller, null)).toEqual({ key: 'K-7', clientTop: 70 });
		expect(captureListAnchor(scroller, 'K-6')).toEqual({ key: 'K-7', clientTop: 70 });
	});
});

describe('rowFinder', () => {
	it('gives the top of the row now, and looks the row up once', () => {
		const { scroller } = makeList({ rows: 50, rowHeight: 100, bandTop: 50, height: 700 });
		const search = vi.spyOn(scroller, 'querySelectorAll');
		const { top } = rowFinder(() => scroller);
		expect(top('K-9')).toBe(900);
		scroller.scrollTop = 1000;
		expect(top('K-9')).toBe(-100);
		expect(search).toHaveBeenCalledTimes(1);
	});

	it('looks again when the element is gone, has another key, or is in another scroller', () => {
		const first = makeList({ rows: 50, rowHeight: 100, bandTop: 50, height: 700 }).scroller;
		const second = makeList({ rows: 50, rowHeight: 80, bandTop: 50, height: 700 }).scroller;
		let scroller: HTMLElement | null = first;
		const { top } = rowFinder(() => scroller);
		expect(top('K-9')).toBe(900);
		const nine = first.children[9] as HTMLElement;
		nine.dataset.itemKey = 'other';
		(first.children[12] as HTMLElement).dataset.itemKey = 'K-9';
		expect(top('K-9')).toBe(1200);
		first.children[12].remove();
		expect(top('K-9')).toBeNull();
		scroller = second;
		expect(top('K-9')).toBe(720);
		scroller = null;
		expect(top('K-9')).toBeNull();
	});

	it('is null for a row with no layout, and finds any key by its exact text', () => {
		const odd = 'a"]\\ b';
		const { scroller, state } = makeList({ rows: 3, rowHeight: 100, bandTop: 50, height: 700, keyOf: (i) => (i === 2 ? odd : `K-${i}`) });
		const { top } = rowFinder(() => scroller);
		expect(top(odd)).toBe(200);
		expect(top('slug-1'), 'a slug is not a key').toBeNull();
		state.rowHeight = 0;
		expect(top(odd)).toBeNull();
	});

	it('has every row down to the one it finds drawn, until it is done', () => {
		const { scroller } = makeList({ rows: 6, rowHeight: 100, bandTop: 50, height: 700 });
		const drawn = () => ([...scroller.children] as HTMLElement[]).map((el) => el.style.getPropertyValue('content-visibility'));
		const finder = rowFinder(() => scroller);
		finder.top('none');
		expect(drawn(), 'no such row: nothing to draw').toEqual(Array(6).fill(''));
		finder.top('K-2');
		expect(drawn()).toEqual(['visible', 'visible', 'visible', '', '', '']);
		finder.done();
		expect(drawn()).toEqual(Array(6).fill(''));
		finder.top('K-1');
		expect(drawn(), 'a later restore draws again').toEqual(['visible', 'visible', '', '', '', '']);
	});

	it('draws the box around a card in list view, which has the placeholder height', () => {
		const { scroller } = makeList({ rows: 1, rowHeight: 100, bandTop: 50, height: 700 });
		const card = scroller.children[0] as HTMLElement;
		const box = document.createElement('div');
		box.className = 'list-row';
		card.replaceWith(box);
		box.append(card);
		rowFinder(() => scroller).top('K-0');
		expect(box.style.getPropertyValue('content-visibility')).toBe('visible');
		expect(card.style.getPropertyValue('content-visibility')).toBe('');
	});
});
