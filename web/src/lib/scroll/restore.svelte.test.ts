import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { mount, unmount, flushSync } from 'svelte';
import type { Snapshot } from '@sveltejs/kit';
import RestoreHarness from './fixtures/RestoreHarness.svelte';
import {
	acquire,
	__resetViewerBackdropForTests,
	VIEWER_ROOT_CLASS,
} from '#lib/a11y/viewerBackdrop.ts';
import { isModalViewerScrollInput, type ScrollRestoration } from './restore.svelte';

// TASK-2457 — a page scroll-restoration must not be aborted by input the user
// aimed at the frontmost attachment viewer (its own wheel-zoom / arrow-nav),
// nor by any event a modal already handled (`defaultPrevented`). A GENUINE
// non-viewer scroll still aborts, exactly as before.
//
// The restoration installs passive window listeners (wheel / touchmove /
// keydown) during a restore and bails the moment one fires. These tests drive a
// real restore to the point those listeners are live, dispatch an event, and
// observe whether the restore PROCEEDED (its `scrollTo` ran) or ABORTED.

let rafQueue: FrameRequestCallback[] = [];
const mounted: ReturnType<typeof mount>[] = [];
let appRoot: HTMLElement;

function frame(): void {
	const cb = rafQueue.shift();
	if (cb) cb(performance.now());
}

beforeEach(() => {
	rafQueue = [];
	// Drive requestAnimationFrame by hand so the restore loop is deterministic.
	vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => {
		rafQueue.push(cb);
		return rafQueue.length;
	});
	appRoot = document.body.appendChild(document.createElement('div'));
});

afterEach(() => {
	while (mounted.length) unmount(mounted.pop()!);
	// Drain any queued restore frames so their window wheel/touch/key listeners
	// self-remove now that the harness is unmounted (alive === false → the loop
	// calls cleanupListeners). A "proceeded" restore never reaches its completion
	// frame here (the fake target's scrollTop never advances), so without this the
	// listeners would leak across tests — harmless (they mutate dead closures) but
	// untidy.
	while (rafQueue.length) frame();
	document.body.innerHTML = '';
	rafQueue = [];
	__resetViewerBackdropForTests();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

/** A stand-in scroll container; `scrollTo` firing is the "restore proceeded" signal. */
function makeTarget() {
	return {
		scrollTop: 0,
		scrollHeight: 5000,
		scrollTo: vi.fn(),
	} as unknown as HTMLElement;
}

/**
 * Mount the harness, seed a pending restore so the input listeners go live, run
 * `dispatch`, then advance to the first scroll attempt. Returns whether the
 * restore PROCEEDED (its `scrollTo` ran) — i.e. the dispatched input was NOT
 * treated as the user scrolling the page.
 */
function driveRestore(dispatch: () => void): boolean {
	const target = makeTarget();
	let snap: Snapshot<number> | undefined;
	const app = mount(RestoreHarness, {
		target: appRoot,
		props: {
			ready: () => true,
			scrollTarget: () => target,
			expose: (s: Snapshot<number>) => (snap = s),
		},
	});
	mounted.push(app);
	flushSync();

	// Seed a pending restore: the gated effect registers the wheel / touch / key
	// listeners on `window` and schedules the double-RAF scroll loop.
	snap!.restore!(100);
	flushSync();

	dispatch();

	// Double-RAF, then the first `tryScroll`: it bails at the top when the user
	// scrolled, otherwise it calls `scrollTo`.
	frame();
	frame();
	return (target.scrollTo as unknown as ReturnType<typeof vi.fn>).mock.calls.length > 0;
}

/**
 * A body-attached element carrying the viewer class, made the frontmost lease.
 * Attached to `<body>` directly, as the real viewer portals itself, so the
 * backdrop manager's inert bookkeeping has the body child it expects.
 */
function frontmostViewer(): HTMLElement {
	const v = document.body.appendChild(document.createElement('div'));
	v.classList.add(VIEWER_ROOT_CLASS);
	acquire(v);
	return v;
}

function plain(): HTMLElement {
	return appRoot.appendChild(document.createElement('div'));
}

describe('scroll restoration — ignores frontmost-viewer and handled input (TASK-2457)', () => {
	it('SANITY: with no interfering input, a pending restore proceeds to scrollTo', () => {
		// Proves the harness actually reaches the scroll — without this, every
		// "proceeded" assertion below could be a false green.
		expect(driveRestore(() => {})).toBe(true);
	});

	// ── wheel ──
	it('a WHEEL originating in the frontmost viewer does NOT abort the restore', () => {
		expect(
			driveRestore(() => frontmostViewer().dispatchEvent(new WheelEvent('wheel', { bubbles: true })))
		).toBe(true);
	});

	it('CONTROL: a genuine non-viewer WHEEL aborts the restore', () => {
		expect(
			driveRestore(() => plain().dispatchEvent(new WheelEvent('wheel', { bubbles: true })))
		).toBe(false);
	});

	// ── key (the viewer's arrow-nav, shipped 3a) ──
	it('an ARROW key originating in the frontmost viewer does NOT abort the restore', () => {
		expect(
			driveRestore(() =>
				frontmostViewer().dispatchEvent(
					new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true })
				)
			)
		).toBe(true);
	});

	it('a defaultPrevented ARROW key (handled by a modal) does NOT abort, even from outside a viewer', () => {
		// The `defaultPrevented` branch, independent of origin — the viewer
		// preventDefaults its arrows, so the next modal inherits the fix.
		expect(
			driveRestore(() => {
				const e = new KeyboardEvent('keydown', {
					key: 'ArrowLeft',
					bubbles: true,
					cancelable: true,
				});
				e.preventDefault();
				plain().dispatchEvent(e);
			})
		).toBe(true);
	});

	it('CONTROL: a genuine non-viewer scroll key aborts the restore', () => {
		expect(
			driveRestore(() =>
				plain().dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true }))
			)
		).toBe(false);
	});

	// ── touch (the viewer owns touch via POINTER handlers since 3d, but a touchmove is
	//    still NOT defaultPrevented — only the origin check catches it) ──
	it('a TOUCHMOVE originating in the frontmost viewer does NOT abort the restore', () => {
		expect(
			driveRestore(() => frontmostViewer().dispatchEvent(new Event('touchmove', { bubbles: true })))
		).toBe(true);
	});

	it('CONTROL: a genuine non-viewer TOUCHMOVE aborts the restore', () => {
		expect(
			driveRestore(() => plain().dispatchEvent(new Event('touchmove', { bubbles: true })))
		).toBe(false);
	});
});

describe('isModalViewerScrollInput (TASK-2457)', () => {
	it('true for a defaultPrevented event, whatever its target', () => {
		const e = new WheelEvent('wheel', { cancelable: true });
		e.preventDefault();
		expect(isModalViewerScrollInput(e)).toBe(true);
	});

	it('true for an event originating inside the FRONTMOST viewer', () => {
		const v = frontmostViewer();
		const child = v.appendChild(document.createElement('button'));
		expect(isModalViewerScrollInput({ defaultPrevented: false, target: child } as unknown as Event)).toBe(
			true
		);
	});

	it('false for an event inside a viewer that is NOT frontmost', () => {
		const back = frontmostViewer(); // acquired first
		frontmostViewer(); // a second viewer is now frontmost
		expect(
			isModalViewerScrollInput({ defaultPrevented: false, target: back } as unknown as Event)
		).toBe(false);
	});

	it('false for an event outside any viewer', () => {
		expect(
			isModalViewerScrollInput({ defaultPrevented: false, target: plain() } as unknown as Event)
		).toBe(false);
	});

	it('false for a non-Element target', () => {
		expect(
			isModalViewerScrollInput({ defaultPrevented: false, target: window } as unknown as Event)
		).toBe(false);
	});
});

// BUG-3165 — the collection page positions its list itself across a pane
// open/close and arms `skipNextRestore` so the entry's saved pixel offset (taken
// in the other layout) does not undo that.
describe('skipNextRestore (BUG-3165)', () => {
	function mountHarness() {
		const target = makeTarget();
		let snap: Snapshot<number> | undefined;
		let restoration: ScrollRestoration | undefined;
		const app = mount(RestoreHarness, {
			target: appRoot,
			props: {
				ready: () => true,
				scrollTarget: () => target,
				expose: (s: Snapshot<number>) => (snap = s),
				exposeRestoration: (r: ScrollRestoration) => (restoration = r),
			},
		});
		mounted.push(app);
		flushSync();
		const scrolled = () => (target.scrollTo as unknown as ReturnType<typeof vi.fn>).mock.calls.length > 0;
		const restore = (y: number) => {
			snap!.restore!(y);
			flushSync();
			frame();
			frame();
		};
		return { restoration: restoration!, restore, scrolled };
	}

	it('drops exactly the next restore, then restores normally', () => {
		const h = mountHarness();
		h.restoration.skipNextRestore();
		h.restore(100);
		expect(h.scrolled(), 'the armed restore was applied').toBe(false);
		h.restore(100);
		expect(h.scrolled(), 'the skip was not one-shot').toBe(true);
	});

	it('a released skip drops nothing', () => {
		const h = mountHarness();
		const release = h.restoration.skipNextRestore();
		release();
		h.restore(100);
		expect(h.scrolled()).toBe(true);
	});

	it('CONTROL: with no skip armed, the restore is applied', () => {
		const h = mountHarness();
		h.restore(100);
		expect(h.scrolled()).toBe(true);
	});
});

// BUG-5321 — something above the content (the connect banner over a list) can
// come after the restore. An offset saved with its start follows the content.
describe('an offset with its start (BUG-5321)', () => {
	/** A scroller that goes where it is told, with `start` px above its content. */
	function scroller(start: number) {
		const el = { scrollTop: 0, scrollHeight: 5000 } as unknown as HTMLElement;
		el.scrollTo = ((to: ScrollToOptions) => (el.scrollTop = to.top!)) as typeof el.scrollTo;
		let restoration: ScrollRestoration | undefined;
		const place = { start };
		const app = mount(RestoreHarness, {
			target: appRoot,
			props: { ready: () => true, scrollTarget: () => el, contentStart: () => place.start, expose: () => {}, exposeRestoration: (r: ScrollRestoration) => (restoration = r) },
		});
		mounted.push(app);
		flushSync();
		const run = (frames: number) => {
			for (let i = 0; i < frames; i++) frame();
		};
		return { el, place, run, restore: (y: number, from?: number) => { restoration!.snapshot.restore(y, from); flushSync(); run(30); } };
	}

	it('shows the same content while the banner is missing, and once it is there', () => {
		const s = scroller(76);
		s.restore(1800, 135);
		expect(s.el.scrollTop).toBe(1741);
		s.place.start = 135; // no scroll anchoring, as in WebKit
		s.run(3);
		expect(s.el.scrollTop).toBe(1800);
	});

	it('does not add to what the browser has already moved', () => {
		const s = scroller(76);
		s.restore(1800, 135);
		s.place.start = 135;
		s.el.scrollTop = 1800;
		s.run(30);
		expect(s.el.scrollTop).toBe(1800);
	});

	it.each([
		['has scrolled', (s: ReturnType<typeof scroller>) => { s.el.scrollTop = 900; s.run(1); }, 900],
		['turns the wheel', () => window.dispatchEvent(new WheelEvent('wheel')), 1741]
	])('is over once the reader %s', (_what, act, top) => {
		const s = scroller(76);
		s.restore(1800, 135);
		act(s);
		s.place.start = 135;
		s.run(30);
		expect(s.el.scrollTop).toBe(top);
		expect(rafQueue, 'nothing keeps running').toHaveLength(0);
	});

	it('stops watching after a while', () => {
		const s = scroller(76);
		s.restore(1800, 76);
		const later = performance.now() + 11_000;
		vi.spyOn(performance, 'now').mockReturnValue(later);
		s.run(2);
		expect(rafQueue).toHaveLength(0);
	});

	it('CONTROL: an offset alone is applied as it is, and the restore ends', () => {
		const s = scroller(76);
		s.restore(1800);
		expect(s.el.scrollTop).toBe(1800);
		expect(rafQueue).toHaveLength(0);
	});
});

// BUG-5333 — rows get their height when they are first drawn, so an offset saved
// over drawn rows shows other rows after the page is rendered again. An offset
// saved with a row goes to that row.
describe('an offset with its row (BUG-5333)', () => {
	/** A scroller with one row, `at` px down its content; null while it is not rendered. */
	function list(at: number | null, max = Infinity) {
		const el = { scrollTop: 0, scrollHeight: 5000 } as unknown as HTMLElement;
		el.scrollTo = ((to: ScrollToOptions) => (el.scrollTop = Math.min(max, to.top!))) as typeof el.scrollTo;
		let restoration: ScrollRestoration | undefined;
		const place = { at, start: 0 };
		const done = vi.fn();
		const app = mount(RestoreHarness, {
			target: appRoot,
			props: {
				ready: () => true,
				scrollTarget: () => el,
				contentStart: () => place.start,
				rowDone: done,
				rowTop: (key: string) => (key === 'T-5' && place.at !== null ? place.at - el.scrollTop : null),
				expose: () => {},
				exposeRestoration: (r: ScrollRestoration) => (restoration = r),
			},
		});
		mounted.push(app);
		flushSync();
		const run = (frames: number) => {
			for (let i = 0; i < frames; i++) frame();
		};
		const restore = (y: number, start?: number, row?: { key: string; top: number }, frames = 30) => {
			restoration!.snapshot.restore(y, start, row);
			flushSync();
			run(frames);
		};
		return { el, place, done, run, restore, skip: () => restoration!.skipNextRestore() };
	}
	const row = (top = 200) => ({ key: 'T-5', top });

	it('goes to the row, not to the offset', () => {
		const s = list(900);
		s.restore(1800, 0, row());
		expect(s.el.scrollTop).toBe(700);
	});

	it('goes to a row that started above the top edge', () => {
		const s = list(900);
		s.restore(1800, 0, row(-30));
		expect(s.el.scrollTop).toBe(930);
	});

	it('stops at the top when the row is too near it', () => {
		const s = list(50);
		s.restore(1800, 0, row());
		expect(s.el.scrollTop).toBe(0);
	});

	it('uses the offset and its start when the row is not there', () => {
		const s = list(null);
		s.place.start = 76;
		s.restore(1800, 135, row());
		expect(s.el.scrollTop).toBe(1741);
	});

	it('goes to the row once it is rendered', () => {
		const s = list(null);
		s.restore(1800, 0, row(), 5);
		expect(s.el.scrollTop).toBe(1800);
		s.place.at = 900;
		s.run(1);
		expect(s.el.scrollTop).toBe(700);
	});

	it('follows a row that moves while it restores', () => {
		const s = list(900);
		s.restore(1800, 0, row(), 5);
		for (const at of [1000, 1400, 1350]) {
			s.place.at = at;
			s.run(1);
			expect(s.el.scrollTop).toBe(at - 200);
		}
	});

	it('puts the list back after a late shift of its start, with no start saved either', () => {
		const s = list(900);
		s.restore(1800, undefined, row());
		s.place.start = 59; // no scroll anchoring, as in WebKit
		s.place.at = 959;
		s.run(3);
		expect(s.el.scrollTop).toBe(759);
	});

	it('does not follow a row that moves on its own once the place is reached', () => {
		const s = list(900);
		s.restore(1800, 0, row());
		s.place.at = 4000; // the reader changed its status, say
		s.run(30);
		expect(s.el.scrollTop).toBe(700);
	});

	it('keeps the place when the start goes away and comes back around a skipped restore (BUG-5334)', () => {
		const s = list(900);
		s.place.start = 52;
		s.restore(1800, 52, row());
		s.place.start = 0;
		s.place.at = 848;
		s.run(3);
		expect(s.el.scrollTop).toBe(648);
		s.skip();
		s.restore(1500, 52, row(), 3);
		s.place.start = 52;
		s.place.at = 900;
		s.run(30);
		expect(s.el.scrollTop).toBe(700);
	});

	it('a skip still drops a restore that has not reached its place', () => {
		const s = list(900);
		s.restore(1800, 0, row(), 1);
		s.skip();
		s.run(30);
		expect(s.el.scrollTop).toBe(0);
		expect(rafQueue).toHaveLength(0);
	});

	it('does not add to what the browser has already moved', () => {
		const s = list(900);
		s.restore(1800, 0, row());
		s.place.start = 59;
		s.place.at = 959;
		s.el.scrollTop = 759;
		s.run(30);
		expect(s.el.scrollTop).toBe(759);
	});

	it.each([
		['has scrolled', (s: ReturnType<typeof list>) => { s.el.scrollTop = 300; s.run(1); }, 300],
		['turns the wheel', () => window.dispatchEvent(new WheelEvent('wheel')), 700]
	])('is over once the reader %s', (_what, act, top) => {
		const s = list(900);
		s.restore(1800, 0, row());
		expect(rafQueue, 'premise: it is watching').toHaveLength(1);
		act(s);
		s.place.start = 59;
		s.place.at = 959;
		s.run(30);
		expect(s.el.scrollTop).toBe(top);
		expect(rafQueue, 'nothing keeps running').toHaveLength(0);
	});

	it('leaves the list alone when the row goes away later', () => {
		const s = list(900);
		s.restore(1800, 0, row());
		s.place.at = null;
		s.run(30);
		expect(s.el.scrollTop).toBe(700);
	});

	it('ends when the row needs more room than the list has', () => {
		const s = list(4900, 4200);
		s.restore(1800, 0, row());
		expect(s.el.scrollTop).toBe(4200);
		const later = performance.now() + 2_100;
		vi.spyOn(performance, 'now').mockReturnValue(later);
		s.run(2);
		expect(rafQueue).toHaveLength(0);
	});

	it('goes on past its time limit on a device that draws few frames', () => {
		const s = list(900);
		s.restore(1800, 0, row(), 3);
		const later = performance.now() + 2_100;
		vi.spyOn(performance, 'now').mockReturnValue(later);
		s.place.at = 943;
		s.run(3);
		s.place.at = 990;
		s.run(3);
		expect(s.el.scrollTop).toBe(790);
	});

	it('says once that it is done with the row, when the place is reached', () => {
		const s = list(900);
		s.restore(1800, 0, row(), 5);
		expect(s.done).not.toHaveBeenCalled();
		s.run(25);
		expect(s.done).toHaveBeenCalledTimes(1);
		s.place.start = 59;
		s.run(30);
		window.dispatchEvent(new WheelEvent('wheel'));
		s.run(2);
		expect(rafQueue, 'premise: it is over').toHaveLength(0);
		expect(s.done).toHaveBeenCalledTimes(1);
	});

	it('says that it is done with the row when the reader stops it', () => {
		const s = list(900);
		s.restore(1800, 0, row(), 5);
		window.dispatchEvent(new WheelEvent('wheel'));
		s.run(1);
		expect(s.done).toHaveBeenCalledTimes(1);
	});

	it('a later restore with the same offset replaces the row', () => {
		const s = list(900);
		s.restore(1800, 0, row());
		s.restore(1800, 0, row(100), 60);
		expect(s.el.scrollTop).toBe(800);
		expect(rafQueue, 'one restore is left').toHaveLength(1);
	});

	it('an offset of 0 is the top, whatever the row', () => {
		const s = list(900);
		s.restore(0, 0, row());
		expect(s.el.scrollTop).toBe(0);
		expect(rafQueue).toHaveLength(0);
	});
});

// BUG-5333 — SvelteKit writes its record when the page is hidden or unloaded. A
// page that ends without either leaves only the copy in localStorage.
describe('the copy in localStorage (BUG-5333)', () => {
	const KEY = 'pad-last-scroll-ws-/me/ws/tasks';
	const PLACE = { start: 135, row: { key: 'T-5', top: 200 } };

	afterEach(() => localStorage.clear());

	/** A page over `KEY`. Its row T-5 is 900 px down the content, or not rendered. */
	async function open({ stored, place, rendered = true }: { stored?: string; place?: () => typeof PLACE; rendered?: boolean } = {}) {
		if (stored !== undefined) localStorage.setItem(KEY, stored);
		const el = { scrollTop: 0, scrollHeight: 5000 } as unknown as HTMLElement;
		el.scrollTo = ((to: ScrollToOptions) => (el.scrollTop = to.top!)) as typeof el.scrollTo;
		let restoration: ScrollRestoration | undefined;
		const done = vi.fn();
		const app = mount(RestoreHarness, {
			target: appRoot,
			props: {
				ready: () => true,
				scrollTarget: () => el,
				contentStart: () => 76,
				rowTop: (key: string) => (key === 'T-5' && rendered ? 900 - el.scrollTop : null),
				rowDone: done,
				persistKey: () => KEY,
				place,
				expose: () => {},
				exposeRestoration: (r: ScrollRestoration) => (restoration = r),
			},
		});
		mounted.push(app);
		flushSync();
		const run = (frames: number) => {
			for (let i = 0; i < frames; i++) frame();
		};
		await Promise.resolve(); // the copy is read a microtask later
		flushSync();
		return { el, done, run, restoration: restoration! };
	}
	const json = (value: unknown) => JSON.stringify(value);

	it('holds the row and the start, the same as the record the page keeps', async () => {
		const place = vi.fn(() => PLACE);
		const s = await open({ place });
		s.el.scrollTop = 1800;
		expect(s.restoration.snapshot.capture()).toBe(1800);
		expect(JSON.parse(localStorage.getItem(KEY)!)).toEqual({ y: 1800, ...PLACE });
		place.mockClear();
		expect(s.restoration.capture()).toEqual({ y: 1800, ...PLACE });
		expect(place, 'the rows are measured once').toHaveBeenCalledTimes(1);
	});

	it('is the plain number for a page without a place', async () => {
		const s = await open();
		s.el.scrollTop = 1800;
		s.restoration.snapshot.capture();
		expect(localStorage.getItem(KEY)).toBe('1800');
	});

	it('is removed at the top, whatever the place', async () => {
		const s = await open({ place: () => PLACE });
		localStorage.setItem(KEY, '1800');
		s.restoration.snapshot.capture();
		expect(localStorage.getItem(KEY)).toBeNull();
	});

	it('goes to the row, not to the offset, and is then done with the row', async () => {
		const s = await open({ stored: json({ y: 1800, ...PLACE }) });
		s.run(5);
		expect(s.el.scrollTop).toBe(700);
		expect(s.done).not.toHaveBeenCalled();
		s.run(25);
		expect(s.el.scrollTop).toBe(700);
		expect(s.done).toHaveBeenCalledTimes(1);
	});

	it('is done with the row when the reader stops it', async () => {
		const s = await open({ stored: json({ y: 1800, ...PLACE }) });
		s.run(5);
		window.dispatchEvent(new WheelEvent('wheel'));
		s.run(1);
		expect(s.done).toHaveBeenCalledTimes(1);
		expect(rafQueue).toHaveLength(0);
	});

	it('uses the offset and its start when the row is gone', async () => {
		const s = await open({ stored: json({ y: 1800, ...PLACE }), rendered: false });
		s.run(30);
		expect(s.el.scrollTop).toBe(1741);
	});

	it('still restores an older copy, the offset alone', async () => {
		const s = await open({ stored: '1800', place: () => PLACE });
		s.run(30);
		expect(s.el.scrollTop).toBe(1800);
	});

	it.each(['{"y":1800,', 'nonsense', 'null', '[1800]', '{}', '0', '-4', '1e999', json({ y: 0, ...PLACE }), json({ y: -4, ...PLACE }), json({ y: '1800', ...PLACE }), `{"y":1e999,"start":1}`])(
		'restores nothing from %s',
		async (stored) => {
			const s = await open({ stored, place: () => PLACE });
			expect(rafQueue).toHaveLength(0);
			expect(s.el.scrollTop).toBe(0);
		}
	);

	it('gives way to the record SvelteKit kept', async () => {
		const s = await open({ stored: json({ y: 1800, ...PLACE }) });
		s.restoration.snapshot.restore(300);
		flushSync();
		s.run(60);
		expect(s.el.scrollTop).toBe(300);
	});
});
