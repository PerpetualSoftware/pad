// Runs in the jsdom vitest project (filename ends `.svelte.test.ts`).
//
// TASK-2430 — DockedSheet is a GLOBAL Escape + touch-gesture owner: three
// instances stay mounted by `BottomNav`, its Escape listener is on `window`,
// and it is a `role="dialog"` that is NOT registered with any escape stack.
// Before this change it closed on EVERY Escape — including one meant for a
// viewer stacked above it — and its swipe-to-dismiss could start before a
// viewer opened and still dismiss the sheet afterwards.
//
// Every case here comes in a pair: BLOCKED (a viewer lease is frontmost) and
// the EMPTY-STACK REGRESSION (no lease at all → byte-identical old behaviour).
// The regressions are the half that would hide a real bug: a guard that
// declines unconditionally passes every "does not close" assertion.
//
// HOW TO READ THE PAIRS. The BLOCKED tests are what fail if a guard is deleted
// or weakened. The EMPTY-STACK REGRESSIONS are the opposite check — they fail
// if a guard declines UNCONDITIONALLY, which is the way a "deference" change
// silently breaks the app for the 99% of the time no viewer is open. Neither
// half subsumes the other, and an empty-stack test passing with the guard
// removed is by design, not a false green. Every guard in the files under test
// was mutation-verified to kill at least one case here (one documented
// exception, flagged at the guard itself).
import { describe, it, expect, vi, afterEach } from 'vitest';
import { render, cleanup } from '@testing-library/svelte';
import { createRawSnippet, tick, flushSync } from 'svelte';
import DockedSheet from './DockedSheet.svelte';
import {
	acquire,
	noteEscapeConsumedByViewer,
	__resetViewerBackdropForTests,
} from '#lib/a11y/viewerBackdrop.ts';

const bodySnippet = createRawSnippet(() => ({
	render: () => `<div><button type="button">Inside</button></div>`,
}));

function baseProps(overrides: Record<string, unknown> = {}) {
	return { open: true, onclose: vi.fn(), label: 'Menu', children: bodySnippet, ...overrides };
}

function panel(): HTMLElement {
	const el = document.querySelector('.ds-panel');
	if (!el) throw new Error('.ds-panel not found');
	return el as HTMLElement;
}

function grip(): HTMLElement {
	const el = document.querySelector('.ds-grip');
	if (!el) throw new Error('.ds-grip not found');
	return el as HTMLElement;
}

/** A body-portaled viewer root, exactly the shape `acquire` expects. */
function mountViewer(): HTMLElement {
	const root = document.createElement('div');
	root.className = 'attachment-viewer';
	root.setAttribute('role', 'dialog');
	document.body.appendChild(root);
	return root;
}

/** jsdom has no TouchEvent constructor; a plain Event with `touches` suffices. */
function touch(type: string, clientY: number): Event {
	const e = new Event(type, { bubbles: true, cancelable: true });
	Object.defineProperty(e, 'touches', { value: [{ clientX: 0, clientY }] });
	return e;
}

function escape(): KeyboardEvent {
	return new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true });
}

/** An auto-repeat Escape — what a HELD key fires after the first press. */
function escapeRepeat(): KeyboardEvent {
	return new KeyboardEvent('keydown', {
		key: 'Escape',
		bubbles: true,
		cancelable: true,
		repeat: true,
	});
}

afterEach(() => {
	cleanup();
	__resetViewerBackdropForTests();
	vi.restoreAllMocks();
	document.body.innerHTML = '';
});

describe('DockedSheet — Escape ownership (TASK-2430)', () => {
	it('EMPTY-STACK REGRESSION: closes on Escape when no viewer lease exists', async () => {
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ onclose }) });
		await tick();
		flushSync();

		window.dispatchEvent(escape());
		expect(onclose).toHaveBeenCalledTimes(1);
	});

	it('ignores an auto-repeat Escape, so a HELD key cannot cascade past the viewer', async () => {
		// BUG-2441's per-event consumption mark cannot cover a hold: every
		// auto-repeat is a FRESH event object, and by the second one the
		// viewer's lease is already released — so an unguarded handler would
		// close the viewer on the first press and this sheet on the second,
		// from ONE physical press. Found by the final full-diff review
		// (TASK-2448); the two route guards already rejected repeats.
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ onclose }) });
		await tick();
		flushSync();

		window.dispatchEvent(escapeRepeat());
		expect(onclose).not.toHaveBeenCalled();
	});
	it('EMPTY-STACK REGRESSION: a repeat is ignored but the next REAL press still closes', async () => {
		// The other half: the guard must reject repeats WITHOUT deadening the
		// handler. A guard that declined unconditionally would pass the test
		// above and break the sheet entirely.
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ onclose }) });
		await tick();
		flushSync();

		window.dispatchEvent(escapeRepeat());
		expect(onclose).not.toHaveBeenCalled();
		window.dispatchEvent(escape());
		expect(onclose).toHaveBeenCalledTimes(1);
	});
	it('declines Escape while a viewer lease is frontmost', async () => {
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ onclose }) });
		await tick();
		flushSync();

		const lease = acquire(mountViewer());
		window.dispatchEvent(escape());
		expect(onclose).not.toHaveBeenCalled();

		// …and takes Escape back the moment the viewer goes away, which is what
		// proves the guard is lease-driven rather than a blanket refusal.
		lease.release();
		window.dispatchEvent(escape());
		expect(onclose).toHaveBeenCalledTimes(1);
	});

	it('OWNER ARGUMENT: an Escape ORIGINATING inside the viewer is still declined', async () => {
		// The discriminating case for "the argument is the SURFACE ASKING TO ACT,
		// not `event.target`". The blocked test above dispatches on `window`,
		// where the target is outside the viewer too, so it would ALSO pass with
		// the wrong argument. This is the REALISTIC press: the viewer holds
		// focus, so the event's target is a viewer control — and an `e.target`
		// owner would answer "not blocked" and close the sheet underneath.
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ onclose }) });
		await tick();
		flushSync();

		const viewer = mountViewer();
		const btn = document.createElement('button');
		viewer.appendChild(btn);
		acquire(viewer);

		btn.dispatchEvent(escape());
		expect(onclose).not.toHaveBeenCalled();
	});

	it('EMPTY-STACK REGRESSION: still closes on an already-`defaultPrevented` Escape', () => {
		// Unchanged behaviour, asserted so it stays that way. An earlier revision
		// of TASK-2430 added a `defaultPrevented` bail here; it was reverted
		// because it fires with no viewer present, which this task promises not to
		// do. If that check is ever wanted, this test is the one to update — and
		// updating it should be a deliberate act, not a silent side effect.
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ onclose }) });
		flushSync();

		const e = escape();
		e.preventDefault();
		window.dispatchEvent(e);
		expect(onclose).toHaveBeenCalledTimes(1);
	});

	it('declines an Escape a VIEWER already consumed, after the lease is gone', async () => {
		// TASK-2448 / BUG-2441 — the real dispatch, reproduced. The viewer's own
		// escape handler runs earlier in the same event and tears itself down
		// synchronously, so this listener genuinely sees an EMPTY lease stack:
		// the test releases the lease before dispatching, exactly as the browser
		// does. Only the event-scoped mark can save the sheet here.
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ onclose }) });
		await tick();
		flushSync();

		const lease = acquire(mountViewer());
		const e = escape();
		noteEscapeConsumedByViewer(e); // what Lightbox does before `onClose()`
		lease.release(); // what Svelte's synchronous teardown does next
		window.dispatchEvent(e);
		expect(onclose).not.toHaveBeenCalled();

		// The NEXT press is the sheet's — one Escape closes one layer, it does
		// not make the sheet permanently deaf.
		window.dispatchEvent(escape());
		expect(onclose).toHaveBeenCalledTimes(1);
	});

	it('EMPTY-STACK REGRESSION: an unmarked Escape still closes it', async () => {
		// The other half of the pair above: the marker is the ONLY thing that
		// changed, so a press no viewer touched behaves exactly as before —
		// including when a viewer once existed and has since gone.
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ onclose }) });
		await tick();
		flushSync();

		acquire(mountViewer()).release();
		window.dispatchEvent(escape());
		expect(onclose).toHaveBeenCalledTimes(1);
	});

	it('ignores Escape while closed (unchanged)', async () => {
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ open: false, onclose }) });
		await tick();
		flushSync();

		window.dispatchEvent(escape());
		expect(onclose).not.toHaveBeenCalled();
	});
});

describe('DockedSheet — swipe-to-dismiss (TASK-2430)', () => {
	it('EMPTY-STACK REGRESSION: a past-threshold swipe still dismisses', async () => {
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ onclose }) });
		await tick();
		flushSync();

		const g = grip();
		g.dispatchEvent(touch('touchstart', 0));
		g.dispatchEvent(touch('touchmove', 200));
		flushSync();
		expect(panel().style.transform).toBe('translateY(200px)');
		g.dispatchEvent(touch('touchend', 200));
		expect(onclose).toHaveBeenCalledTimes(1);
	});

	it('EMPTY-STACK REGRESSION: a short swipe still snaps back without closing', async () => {
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ onclose }) });
		await tick();
		flushSync();

		const g = grip();
		g.dispatchEvent(touch('touchstart', 0));
		g.dispatchEvent(touch('touchmove', 10));
		g.dispatchEvent(touch('touchend', 10));
		expect(onclose).not.toHaveBeenCalled();
	});

	it('does not START a swipe while a viewer lease is frontmost', async () => {
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ onclose }) });
		await tick();
		flushSync();

		acquire(mountViewer());
		const g = grip();
		g.dispatchEvent(touch('touchstart', 0));
		g.dispatchEvent(touch('touchmove', 200));
		flushSync();
		// Never engaged, so the panel never moved.
		expect(panel().style.transform).toBe('');
		g.dispatchEvent(touch('touchend', 200));
		expect(onclose).not.toHaveBeenCalled();
	});

	it('a swipe STARTED under a viewer does not come alive when the viewer closes', async () => {
		// The move/end gates alone would satisfy the "does not START" test above —
		// they cancel the drag on the next event either way. This is what makes
		// the START gate itself load-bearing: the touch under the viewer never
		// armed the gesture, so nothing resumes once the lease is gone.
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ onclose }) });
		await tick();
		flushSync();

		const lease = acquire(mountViewer());
		const g = grip();
		g.dispatchEvent(touch('touchstart', 0));

		lease.release();
		g.dispatchEvent(touch('touchmove', 200));
		flushSync();
		expect(panel().style.transform).toBe('');
		g.dispatchEvent(touch('touchend', 200));
		expect(onclose).not.toHaveBeenCalled();
	});

	it('STRADDLE: a swipe that began BEFORE the viewer opened is abandoned, not completed', async () => {
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ onclose }) });
		await tick();
		flushSync();

		const g = grip();
		// Gesture starts with no viewer — legitimately engages and drags.
		g.dispatchEvent(touch('touchstart', 0));
		g.dispatchEvent(touch('touchmove', 120));
		flushSync();
		expect(panel().style.transform).toBe('translateY(120px)');

		// …the viewer opens mid-gesture. Touch events keep arriving at the same
		// target, so the START gate alone would let this dismiss the sheet under
		// the viewer.
		acquire(mountViewer());
		g.dispatchEvent(touch('touchmove', 200));
		flushSync();
		expect(panel().style.transform).toBe('');

		g.dispatchEvent(touch('touchend', 200));
		expect(onclose).not.toHaveBeenCalled();
	});

	it('STRADDLE: a viewer that opens between the last move and the release still blocks the dismiss', async () => {
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ onclose }) });
		await tick();
		flushSync();

		const g = grip();
		g.dispatchEvent(touch('touchstart', 0));
		g.dispatchEvent(touch('touchmove', 200));
		flushSync();
		// Past the dismiss threshold and still un-blocked at this point — so the
		// ONLY thing that can stop the close is the gate on the terminal event.
		expect(panel().style.transform).toBe('translateY(200px)');

		acquire(mountViewer());
		g.dispatchEvent(touch('touchend', 200));
		expect(onclose).not.toHaveBeenCalled();
	});
});

function content(): HTMLElement {
	const el = document.querySelector('.ds-content');
	if (!el) throw new Error('.ds-content not found');
	return el as HTMLElement;
}

describe('DockedSheet — pull down in the content (BUG-3386)', () => {
	it('a pull from the TOP of the list closes the sheet, like the grip', async () => {
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ onclose }) });
		await tick();
		flushSync();

		const c = content();
		c.dispatchEvent(touch('touchstart', 100));
		c.dispatchEvent(touch('touchmove', 120)); // past the slop: engages at y=120
		c.dispatchEvent(touch('touchmove', 320));
		flushSync();
		expect(panel().style.transform).toBe('translateY(200px)');
		c.dispatchEvent(touch('touchend', 320));
		expect(onclose).toHaveBeenCalledTimes(1);
	});

	it('a short pull from the top snaps back without closing', async () => {
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ onclose }) });
		await tick();
		flushSync();

		const c = content();
		c.dispatchEvent(touch('touchstart', 100));
		c.dispatchEvent(touch('touchmove', 120));
		c.dispatchEvent(touch('touchmove', 150));
		c.dispatchEvent(touch('touchend', 150));
		flushSync();
		expect(onclose).not.toHaveBeenCalled();
		expect(panel().style.transform).toBe('');
	});

	it('a pull in a list that is SCROLLED is a scroll: the sheet does not move', async () => {
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ onclose }) });
		await tick();
		flushSync();

		const c = content();
		c.scrollTop = 40; // jsdom keeps the value it is given
		c.dispatchEvent(touch('touchstart', 100));
		// Two moves: a pull that engaged at the first would translate at the second.
		c.dispatchEvent(touch('touchmove', 140));
		c.dispatchEvent(touch('touchmove', 400));
		flushSync();
		expect(panel().style.transform).toBe('');
		c.dispatchEvent(touch('touchend', 400));
		expect(onclose).not.toHaveBeenCalled();
	});

	it('a drag that moves UP first is a scroll, even if it then comes back down', async () => {
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ onclose }) });
		await tick();
		flushSync();

		const c = content();
		c.dispatchEvent(touch('touchstart', 300));
		c.dispatchEvent(touch('touchmove', 250));
		c.dispatchEvent(touch('touchmove', 320));
		c.dispatchEvent(touch('touchmove', 500));
		flushSync();
		expect(panel().style.transform).toBe('');
		c.dispatchEvent(touch('touchend', 500));
		expect(onclose).not.toHaveBeenCalled();
	});

	it('does not engage while a viewer lease is frontmost', async () => {
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ onclose }) });
		await tick();
		flushSync();

		acquire(mountViewer());
		const c = content();
		c.dispatchEvent(touch('touchstart', 100));
		c.dispatchEvent(touch('touchmove', 400));
		flushSync();
		expect(panel().style.transform).toBe('');
		c.dispatchEvent(touch('touchend', 400));
		expect(onclose).not.toHaveBeenCalled();
	});
});

// TASK-4315 PR 4: the phone Chat sheet opts into more of the shell. Every
// option is off by default, so the other sheets are untouched.
describe('DockedSheet opt-in options (phone Chat sheet)', () => {
	const content = () => document.querySelector('.ds-content') as HTMLElement;

	it('defaults: capped height, scrolling content, no fit box, content drag armed', async () => {
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ onclose }) });
		await tick();
		flushSync();
		expect(panel().classList.contains('ds-fill')).toBe(false);
		expect(content().classList.contains('ds-own-scroller')).toBe(false);
		expect(panel().style.top).toBe('');
		expect(panel().style.height).toBe('');
		const c = content();
		c.dispatchEvent(touch('touchstart', 100));
		c.dispatchEvent(touch('touchmove', 150));
		c.dispatchEvent(touch('touchmove', 300));
		flushSync();
		expect(panel().style.transform).not.toBe('');
	});

	it('fill: the panel takes the full available height', async () => {
		render(DockedSheet, { props: baseProps({ fill: true }) });
		await tick();
		flushSync();
		expect(panel().classList.contains('ds-fill')).toBe(true);
	});

	it('ownScroller: the content is a plain column and a content drag never moves the sheet', async () => {
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ onclose, ownScroller: true }) });
		await tick();
		flushSync();
		expect(content().classList.contains('ds-own-scroller')).toBe(true);
		const c = content();
		c.dispatchEvent(touch('touchstart', 100));
		c.dispatchEvent(touch('touchmove', 150));
		c.dispatchEvent(touch('touchmove', 400));
		flushSync();
		expect(panel().style.transform).toBe('');
		c.dispatchEvent(touch('touchend', 400));
		expect(onclose).not.toHaveBeenCalled();
	});

	it('ownScroller: the grip still drags the sheet closed', async () => {
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ onclose, ownScroller: true }) });
		await tick();
		flushSync();
		grip().dispatchEvent(touch('touchstart', 100));
		grip().dispatchEvent(touch('touchmove', 300));
		flushSync();
		expect(panel().style.transform).toBe('translateY(200px)');
		grip().dispatchEvent(touch('touchend', 300));
		expect(onclose).toHaveBeenCalledTimes(1);
	});

	// TASK-4523: under ownScroller the body never drags, but a region the body marks
	// `data-sheet-drag` (the phone Chat header) drags exactly like the grip.
	const dragBody = createRawSnippet(() => ({
		render: () =>
			`<div><header data-sheet-drag><h1 class="t">Title</h1><button type="button" class="ctl"><span class="ctl-in">x</span></button></header><p class="plain">Body</p></div>`,
	}));
	const at = (sel: string) => document.querySelector(sel) as HTMLElement;
	function swipe(el: HTMLElement, from: number, to: number) {
		el.dispatchEvent(touch('touchstart', from));
		el.dispatchEvent(touch('touchmove', to));
		flushSync();
	}

	it('ownScroller: a swipe from a data-sheet-drag region past the threshold closes', async () => {
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ onclose, ownScroller: true, children: dragBody }) });
		await tick();
		flushSync();
		swipe(at('.t'), 100, 300);
		expect(panel().style.transform).toBe('translateY(200px)');
		at('.t').dispatchEvent(touch('touchend', 300));
		expect(onclose).toHaveBeenCalledTimes(1);
	});

	it('ownScroller: a short swipe from the drag region snaps back without closing', async () => {
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ onclose, ownScroller: true, children: dragBody }) });
		await tick();
		flushSync();
		swipe(at('.t'), 100, 150);
		expect(panel().style.transform).toBe('translateY(50px)');
		at('.t').dispatchEvent(touch('touchend', 150));
		flushSync();
		expect(onclose).not.toHaveBeenCalled();
		expect(panel().style.transform).toBe('');
	});

	it('ownScroller: a touchcancel mid-drag snaps back without closing', async () => {
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ onclose, ownScroller: true, children: dragBody }) });
		await tick();
		flushSync();
		swipe(at('.t'), 100, 300);
		at('.t').dispatchEvent(touch('touchcancel', 300));
		flushSync();
		expect(onclose).not.toHaveBeenCalled();
		expect(panel().style.transform).toBe('');
	});

	it('ownScroller: a swipe from a control inside the drag region does not drag', async () => {
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ onclose, ownScroller: true, children: dragBody }) });
		await tick();
		flushSync();
		for (const sel of ['.ctl', '.ctl-in']) {
			swipe(at(sel), 100, 400);
			expect(panel().style.transform).toBe('');
			at(sel).dispatchEvent(touch('touchend', 400));
		}
		expect(onclose).not.toHaveBeenCalled();
	});

	it('ownScroller: a swipe from plain body content outside the drag region does not drag', async () => {
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ onclose, ownScroller: true, children: dragBody }) });
		await tick();
		flushSync();
		swipe(at('.plain'), 100, 400);
		expect(panel().style.transform).toBe('');
		at('.plain').dispatchEvent(touch('touchend', 400));
		expect(onclose).not.toHaveBeenCalled();
	});

	it('ownScroller: a drag region does not drag while a viewer lease is frontmost', async () => {
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ onclose, ownScroller: true, children: dragBody }) });
		await tick();
		flushSync();
		acquire(mountViewer());
		swipe(at('.t'), 100, 400);
		expect(panel().style.transform).toBe('');
		at('.t').dispatchEvent(touch('touchend', 400));
		expect(onclose).not.toHaveBeenCalled();
	});

	it('without ownScroller, a data-sheet-drag region is plain content (scrolled list does not drag)', async () => {
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ onclose, children: dragBody }) });
		await tick();
		flushSync();
		content().scrollTop = 40;
		swipe(at('.t'), 100, 400);
		expect(panel().style.transform).toBe('');
		at('.t').dispatchEvent(touch('touchend', 400));
		expect(onclose).not.toHaveBeenCalled();
	});

	it('fit: the panel and backdrop take the box, bottom released', async () => {
		render(DockedSheet, { props: baseProps({ fit: { top: 12, height: 300 } }) });
		await tick();
		flushSync();
		expect(panel().style.top).toBe('12px');
		expect(panel().style.height).toBe('300px');
		expect(panel().style.bottom).toBe('auto');
		const bd = document.querySelector('.ds-backdrop') as HTMLElement;
		expect(bd.style.top).toBe('12px');
		expect(bd.style.height).toBe('300px');
		expect(bd.style.bottom).toBe('auto');
	});

	it('fit null: no inline geometry', async () => {
		render(DockedSheet, { props: baseProps({ fit: null }) });
		await tick();
		flushSync();
		expect(panel().style.top).toBe('');
		expect(panel().style.bottom).toBe('');
	});

	it('escapeBlocked: Escape yields while it returns true, closes when it returns false', async () => {
		const onclose = vi.fn();
		let blocked = true;
		render(DockedSheet, { props: baseProps({ onclose, escapeBlocked: () => blocked }) });
		await tick();
		flushSync();
		window.dispatchEvent(escape());
		expect(onclose).not.toHaveBeenCalled();
		blocked = false;
		window.dispatchEvent(escape());
		expect(onclose).toHaveBeenCalledTimes(1);
	});

	it('without escapeBlocked, Escape closes as before', async () => {
		const onclose = vi.fn();
		render(DockedSheet, { props: baseProps({ onclose }) });
		await tick();
		flushSync();
		window.dispatchEvent(escape());
		expect(onclose).toHaveBeenCalledTimes(1);
	});
});
