// @vitest-environment jsdom
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { createCaretReveal, readableBand, visibleBottom } from './caretReveal';

interface StubScrollerOptions {
	overflowY?: string;
	position?: string;
	clientHeight: number;
	contentHeight: number;
	top?: number;
	inlinePaddingBottom?: string;
	computedBasePaddingBottom?: number;
	initialScrollTop?: number;
}

/**
 * Create a DOM element whose scrollTop clamps against contentHeight + current
 * paddingBottom - clientHeight, modeling real browser scroll bounds in jsdom.
 */
function makeScroller(opts: StubScrollerOptions): HTMLDivElement {
	const el = document.createElement('div');
	if (opts.overflowY) el.style.overflowY = opts.overflowY;
	if (opts.position) el.style.position = opts.position;
	if (opts.inlinePaddingBottom !== undefined) el.style.paddingBottom = opts.inlinePaddingBottom;

	const basePadding = opts.computedBasePaddingBottom ?? 0;
	const currentPadding = () => {
		const inline = parseFloat(el.style.paddingBottom);
		return Number.isFinite(inline) ? inline : basePadding;
	};

	let scrollTop = opts.initialScrollTop ?? 0;
	Object.defineProperties(el, {
		clientHeight: { configurable: true, get: () => opts.clientHeight },
		scrollHeight: {
			configurable: true,
			get: () => Math.max(opts.clientHeight, opts.contentHeight + currentPadding()),
		},
		scrollTop: {
			configurable: true,
			get: () => scrollTop,
			set: (value: number) => {
				const max = Math.max(0, el.scrollHeight - opts.clientHeight);
				scrollTop = Math.max(0, Math.min(value, max));
			},
		},
	});

	const rectTop = opts.top ?? 0;
	el.getBoundingClientRect = () =>
		({
			top: rectTop,
			bottom: rectTop + opts.clientHeight,
			left: 0,
			right: 390,
			width: 390,
			height: opts.clientHeight,
			x: 0,
			y: rectTop,
			toJSON: () => ({}),
		}) as DOMRect;

	return el;
}

describe('visibleBottom', () => {
	afterEach(() => {
		vi.unstubAllGlobals();
	});

	it('returns innerHeight when visualViewport is unavailable', () => {
		vi.stubGlobal('innerHeight', 775);
		vi.stubGlobal('visualViewport', undefined);
		expect(visibleBottom()).toBe(775);
	});

	it('returns the bottom of the visual viewport with an overlaying keyboard', () => {
		vi.stubGlobal('innerHeight', 775);
		vi.stubGlobal('visualViewport', { width: 390, height: 463, offsetTop: 0, pageTop: 0, pageLeft: 0 });
		expect(visibleBottom()).toBe(463);

		vi.stubGlobal('visualViewport', { width: 390, height: 463, offsetTop: 100, pageTop: 100, pageLeft: 0 });
		expect(visibleBottom()).toBe(563);
	});

	it('is right on a scrolled page, whether offsetTop is a true offset or repeats the scroll', () => {
		// By the standard, pageTop is the scroll plus the offset.
		vi.stubGlobal('innerHeight', 775);
		vi.stubGlobal('scrollY', 50);
		vi.stubGlobal('visualViewport', { width: 390, height: 463, offsetTop: 100, pageTop: 150, pageLeft: 0 });
		expect(visibleBottom()).toBe(563);

		// Read on iOS 27 with the keyboard up: offsetTop and pageTop both repeat scrollY.
		vi.stubGlobal('innerHeight', 459);
		vi.stubGlobal('scrollY', 301);
		vi.stubGlobal('visualViewport', { width: 390, height: 364, offsetTop: 301, pageTop: 301, pageLeft: 0 });
		expect(visibleBottom()).toBe(364);
	});

	it('clamps to innerHeight when visualViewport extends past the layout viewport', () => {
		vi.stubGlobal('innerHeight', 775);
		vi.stubGlobal('visualViewport', { width: 390, height: 775, offsetTop: 40, pageTop: 40, pageLeft: 0 });
		expect(visibleBottom()).toBe(775);
	});
});

describe('createCaretReveal', () => {
	let container: HTMLDivElement;

	beforeEach(() => {
		container = document.body.appendChild(document.createElement('div'));
	});

	afterEach(() => {
		container.remove();
	});

	it('does not scroll when the caret is above the limit', () => {
		const scroller = makeScroller({
			overflowY: 'auto',
			clientHeight: 500,
			contentHeight: 1500,
			initialScrollTop: 50,
		});
		const editorDom = document.createElement('div');
		scroller.appendChild(editorDom);
		container.appendChild(scroller);

		const reveal = createCaretReveal();
		reveal.reveal(editorDom, { top: 200, bottom: 220 }, 400);
		expect(scroller.scrollTop).toBe(50);

		// Exactly at the gap boundary: overlap is 0.
		reveal.reveal(editorDom, { top: 372, bottom: 392 }, 400);
		expect(scroller.scrollTop).toBe(50);
	});

	it('scrolls by the exact overlap plus gap', () => {
		const scroller = makeScroller({
			overflowY: 'auto',
			clientHeight: 500,
			contentHeight: 1500,
			initialScrollTop: 50,
		});
		const editorDom = document.createElement('div');
		scroller.appendChild(editorDom);
		container.appendChild(scroller);

		const reveal = createCaretReveal();
		// overlap = 430 + 8 - 400 = 38
		reveal.reveal(editorDom, { top: 410, bottom: 430 }, 400);
		expect(scroller.scrollTop).toBe(88);
		expect(scroller.style.paddingBottom).toBe('');
	});

	it('skips a non-overflowing auto ancestor when an outer ancestor overflows', () => {
		const outer = makeScroller({
			overflowY: 'auto',
			clientHeight: 500,
			contentHeight: 1500,
			initialScrollTop: 20,
		});
		const inner = makeScroller({
			overflowY: 'auto',
			clientHeight: 500,
			contentHeight: 500,
			initialScrollTop: 0,
		});
		const editorDom = document.createElement('div');
		inner.appendChild(editorDom);
		outer.appendChild(inner);
		container.appendChild(outer);

		const reveal = createCaretReveal();
		// overlap = 420 + 8 - 400 = 28
		reveal.reveal(editorDom, { top: 400, bottom: 420 }, 400);
		expect(inner.scrollTop).toBe(0);
		expect(outer.scrollTop).toBe(48);
	});

	it('does not walk past a fixed ancestor', () => {
		const outer = makeScroller({
			overflowY: 'auto',
			clientHeight: 500,
			contentHeight: 1500,
			initialScrollTop: 20,
		});
		const fixedPane = makeScroller({
			overflowY: 'auto',
			position: 'fixed',
			clientHeight: 500,
			contentHeight: 500,
			initialScrollTop: 0,
		});
		const editorDom = document.createElement('div');
		fixedPane.appendChild(editorDom);
		outer.appendChild(fixedPane);
		container.appendChild(outer);

		const reveal = createCaretReveal();
		reveal.reveal(editorDom, { top: 400, bottom: 420 }, 400);
		expect(outer.scrollTop).toBe(20);
		expect(fixedPane.scrollTop).toBe(28);
		expect(fixedPane.style.paddingBottom).toBe('28px');
		reveal.release();
		expect(fixedPane.style.paddingBottom).toBe('');
	});

	it('clamps scroll so the caret top stays inside the scroller', () => {
		const scroller = makeScroller({
			overflowY: 'auto',
			clientHeight: 500,
			contentHeight: 1500,
			top: 60,
			initialScrollTop: 100,
		});
		const editorDom = document.createElement('div');
		scroller.appendChild(editorDom);
		container.appendChild(scroller);

		const reveal = createCaretReveal();
		// overlap = 450 + 8 - 400 = 58, but caret.top - scrollerTop - GAP = 80 - 60 - 8 = 12
		reveal.reveal(editorDom, { top: 80, bottom: 450 }, 400);
		expect(scroller.scrollTop).toBe(112);

		// When caret.top is already at or above scrollerTop + GAP, do nothing.
		reveal.reveal(editorDom, { top: 65, bottom: 450 }, 400);
		expect(scroller.scrollTop).toBe(112);
	});

	it('adds shortfall to padding-bottom and restores the original inline value on release', () => {
		const scroller = makeScroller({
			overflowY: 'auto',
			clientHeight: 500,
			contentHeight: 700,
			inlinePaddingBottom: '12px',
			initialScrollTop: 200,
		});
		const editorDom = document.createElement('div');
		scroller.appendChild(editorDom);
		container.appendChild(scroller);

		const reveal = createCaretReveal();
		// Max scroll is initially 712 - 500 = 212. Requested by = 442 + 8 - 400 = 50.
		// Moves 12 (to 212), shortfall = 38, paddingBottom becomes 12 + 38 = 50px, scrollTop reaches 250.
		reveal.reveal(editorDom, { top: 420, bottom: 442 }, 400);
		expect(scroller.style.paddingBottom).toBe('50px');
		expect(scroller.scrollTop).toBe(250);

		// A second shortfall accumulates on top without losing the original inline value.
		// Requested by = 412 + 8 - 400 = 20. Moves 0, shortfall = 20, paddingBottom = 70px, scrollTop = 270.
		reveal.reveal(editorDom, { top: 390, bottom: 412 }, 400);
		expect(scroller.style.paddingBottom).toBe('70px');
		expect(scroller.scrollTop).toBe(270);

		reveal.release();
		expect(scroller.style.paddingBottom).toBe('12px');

		// Release is idempotent.
		reveal.release();
		expect(scroller.style.paddingBottom).toBe('12px');
	});

	it('adds enough room when the content is shorter than the scroller', () => {
		const scroller = makeScroller({ overflowY: 'auto', clientHeight: 775, contentHeight: 500 });
		const editorDom = document.createElement('div');
		scroller.appendChild(editorDom);
		container.appendChild(scroller);

		const reveal = createCaretReveal();
		// overlap = 500 + 8 - 418 = 90. 275px of padding only fills the box; 365 scrolls it by 90.
		reveal.reveal(editorDom, { top: 480, bottom: 500 }, 418);
		expect(scroller.scrollTop).toBe(90);
		expect(scroller.style.paddingBottom).toBe('365px');
		reveal.release();
		expect(scroller.style.paddingBottom).toBe('');
	});

	it('releases the first scroller when a later reveal uses a different scroller', () => {
		const first = makeScroller({
			overflowY: 'auto',
			clientHeight: 500,
			contentHeight: 500,
			inlinePaddingBottom: '6px',
			initialScrollTop: 0,
		});
		const second = makeScroller({
			overflowY: 'auto',
			clientHeight: 500,
			contentHeight: 1500,
			initialScrollTop: 0,
		});
		const editorA = document.createElement('div');
		const editorB = document.createElement('div');
		first.appendChild(editorA);
		second.appendChild(editorB);
		container.append(first, second);

		const reveal = createCaretReveal();
		reveal.reveal(editorA, { top: 410, bottom: 432 }, 400);
		expect(first.style.paddingBottom).toBe('40px');

		reveal.reveal(editorB, { top: 410, bottom: 432 }, 400);
		expect(first.style.paddingBottom).toBe('6px');
		expect(second.scrollTop).toBe(40);
	});

	it('keeps shared end room until the last holder lets go', () => {
		const scroller = makeScroller({ overflowY: 'auto', clientHeight: 500, contentHeight: 500 });
		const editorA = scroller.appendChild(document.createElement('div'));
		const editorB = scroller.appendChild(document.createElement('div'));
		container.appendChild(scroller);

		const a = createCaretReveal();
		const b = createCaretReveal();
		a.reveal(editorA, { top: 410, bottom: 432 }, 400);
		b.reveal(editorB, { top: 410, bottom: 432 }, 400);
		expect(scroller.style.paddingBottom).toBe('80px');

		a.release();
		expect(scroller.style.paddingBottom).toBe('80px');
		b.release();
		expect(scroller.style.paddingBottom).toBe('');
	});

	it('brings down a target that starts above the given top, and only then', () => {
		const scroller = makeScroller({ overflowY: 'auto', clientHeight: 500, contentHeight: 1500, initialScrollTop: 300 });
		const box = scroller.appendChild(document.createElement('div'));
		container.appendChild(scroller);

		const reveal = createCaretReveal();
		reveal.reveal(box, { top: 20, bottom: 120 }, 400);
		expect(scroller.scrollTop).toBe(300);
		// 48 + 8 - 20 = 36 back.
		reveal.reveal(box, { top: 20, bottom: 120 }, 400, 48);
		expect(scroller.scrollTop).toBe(264);
	});
});

describe('readableBand', () => {
	afterEach(() => {
		vi.unstubAllGlobals();
		document.body.innerHTML = '';
	});

	it('runs from under the sticky header to the keyboard', () => {
		vi.stubGlobal('innerHeight', 800);
		vi.stubGlobal('visualViewport', { width: 390, height: 450, offsetTop: 0, pageTop: 0, pageLeft: 0 });
		const scroller = makeScroller({ overflowY: 'auto', clientHeight: 740, contentHeight: 1500, top: 60 });
		const header = scroller.appendChild(document.createElement('div'));
		header.style.position = 'sticky';
		header.style.top = '0px';
		header.getBoundingClientRect = () => ({ height: 44 }) as DOMRect;
		const box = scroller.appendChild(document.createElement('div')).appendChild(document.createElement('div'));
		document.body.appendChild(scroller);
		expect(readableBand(box)).toEqual({ top: 104, bottom: 450 });
	});

	function commentBox(scrollerTop: number): HTMLElement {
		const scroller = makeScroller({ overflowY: 'auto', clientHeight: 740, contentHeight: 1500, top: scrollerTop });
		document.body.appendChild(scroller);
		return scroller.appendChild(document.createElement('div'));
	}

	function addContextBar(height: number, rectTop = 0): void {
		const bar = document.body.appendChild(document.createElement('header'));
		bar.className = 'context-bar';
		bar.style.position = 'fixed';
		Object.defineProperty(bar, 'offsetHeight', { value: height });
		bar.getBoundingClientRect = () => ({ top: rectTop, bottom: rectTop + height, height }) as DOMRect;
	}

	it('starts under the fixed phone header', () => {
		vi.stubGlobal('innerHeight', 800);
		vi.stubGlobal('scrollY', 0);
		vi.stubGlobal('visualViewport', { width: 390, height: 450, offsetTop: 0, pageTop: 0, pageLeft: 0 });
		const box = commentBox(0);
		expect(readableBand(box)).toEqual({ top: 0, bottom: 450 });
		addContextBar(68);
		expect(readableBand(box)).toEqual({ top: 68, bottom: 450 });
	});

	it('starts under the header on iOS, even before the header has followed the scroll', () => {
		vi.stubGlobal('innerHeight', 452);
		vi.stubGlobal('scrollY', 308);
		vi.stubGlobal('visualViewport', { width: 390, height: 364, offsetTop: 308, pageTop: 308, pageLeft: 0 });
		const box = commentBox(-308);
		expect(readableBand(box)).toEqual({ top: 0, bottom: 364 });
		addContextBar(103, -308);
		expect(readableBand(box)).toEqual({ top: 103, bottom: 364 });
	});

	it('keeps a sticky header that reaches lower than the phone header', () => {
		vi.stubGlobal('innerHeight', 800);
		vi.stubGlobal('visualViewport', { width: 390, height: 450, offsetTop: 0, pageTop: 0, pageLeft: 0 });
		const box = commentBox(60);
		const sticky = document.createElement('div');
		sticky.style.position = 'sticky';
		sticky.style.top = '0px';
		sticky.getBoundingClientRect = () => ({ height: 44 }) as DOMRect;
		box.before(sticky);
		addContextBar(68);
		expect(readableBand(box)).toEqual({ top: 104, bottom: 450 });
	});
});
