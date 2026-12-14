// @vitest-environment jsdom
import { describe, it, expect, afterEach, vi } from 'vitest';
import { placePopup, atCaret } from './caretPopup';

// TASK-2218 (audit C40), from the audit's own measurements.
const viewport = { width: 1440, height: 900 };
const menu = { width: 220, height: 320 };

describe('placePopup', () => {
	it('opens below the caret when it fits', () => {
		const p = placePopup({ left: 300, top: 200, bottom: 220 }, menu, viewport);
		expect(p.top).toBe(224);
		expect(p.bottom).toBeUndefined();
		expect(p.left).toBe(300);
	});

	it('flips above a caret near the bottom (the menu used to open at y=899 in a 900px window)', () => {
		const p = placePopup({ left: 300, top: 875, bottom: 895 }, menu, viewport);
		expect(p.top).toBeUndefined();
		// Anchored by its bottom edge just above the caret's top.
		expect(p.bottom).toBe(900 - (875 - 4));
		expect(p.maxHeight).toBeGreaterThanOrEqual(320);
	});

	it('clamps a popup that would run off the right edge (the picker ran 74px past it)', () => {
		const p = placePopup({ left: 1300, top: 200, bottom: 220 }, { width: 466, height: 200 }, viewport);
		expect(p.left + 466).toBeLessThanOrEqual(1440 - 8);
	});

	it('never places left of the margin', () => {
		const p = placePopup({ left: -40, top: 200, bottom: 220 }, menu, viewport);
		expect(p.left).toBe(8);
	});

	it('stays below, shortened, when there is more room below than above', () => {
		const p = placePopup({ left: 10, top: 100, bottom: 120 }, menu, { width: 400, height: 380 });
		expect(p.top).toBe(124);
		expect(p.maxHeight).toBe(380 - 8 - 124);
	});

	it('opens above a low caret inside a shorter area with bottom counted from layout height', () => {
		const p = placePopup(
			{ left: 100, top: 400, bottom: 420 },
			menu,
			{ width: 390, height: 444, top: 0 },
			839,
		);
		expect(p.top).toBeUndefined();
		expect(p.bottom).toBe(839 - (400 - 4));
		expect(p.maxHeight).toBe(400 - 4 - 8);
	});

	it('caps maxHeight to the room inside the usable area', () => {
		// Opening below in a shorter area.
		const below = placePopup(
			{ left: 20, top: 130, bottom: 150 },
			menu,
			{ width: 390, height: 444, top: 0 },
			839,
		);
		expect(below.top).toBe(154);
		expect(below.bottom).toBeUndefined();
		expect(below.maxHeight).toBe(444 - 8 - 154);

		// Opening above in an area whose top edge is below 0.
		const above = placePopup(
			{ left: 20, top: 200, bottom: 220 },
			menu,
			{ width: 390, height: 300, top: 50 },
			839,
		);
		expect(above.top).toBeUndefined();
		expect(above.bottom).toBe(839 - (200 - 4));
		expect(above.maxHeight).toBe(200 - 4 - (50 + 8));
	});
});

describe('atCaret', () => {
	function makePopupNode(height = 120, width = 200): HTMLDivElement {
		const el = document.body.appendChild(document.createElement('div'));
		Object.defineProperty(el, 'offsetHeight', { configurable: true, value: height });
		Object.defineProperty(el, 'offsetWidth', { configurable: true, value: width });
		return el;
	}

	afterEach(() => {
		document.body.innerHTML = '';
		vi.unstubAllGlobals();
	});

	it('offsets style.top when opening below the caret on iOS with keyboard scroll', () => {
		vi.stubGlobal('innerWidth', 400);
		vi.stubGlobal('innerHeight', 452);
		vi.stubGlobal('scrollY', 308);
		vi.stubGlobal('visualViewport', {
			height: 364,
			offsetTop: 308,
			pageTop: 308,
		});

		const el = makePopupNode(120);
		atCaret(el, { left: 100, top: 186, bottom: 206 });

		expect(el.style.top).toBe('518px');
		expect(el.style.bottom).toBe('');
	});

	it('leaves style.bottom unchanged when opening above a low caret on iOS', () => {
		vi.stubGlobal('innerWidth', 400);
		vi.stubGlobal('innerHeight', 452);
		vi.stubGlobal('scrollY', 308);
		vi.stubGlobal('visualViewport', {
			height: 364,
			offsetTop: 308,
			pageTop: 308,
		});

		const el = makePopupNode(120);
		atCaret(el, { left: 100, top: 340, bottom: 360 });

		expect(el.style.top).toBe('');
		expect(el.style.bottom).toBe(`${452 - (340 - 4)}px`);
	});

	it('sets style.top to caret.bottom + 4 when all viewport offsets are zero', () => {
		vi.stubGlobal('innerWidth', 400);
		vi.stubGlobal('innerHeight', 452);
		vi.stubGlobal('scrollY', 0);
		vi.stubGlobal('visualViewport', {
			height: 364,
			offsetTop: 0,
			pageTop: 0,
		});

		const el = makePopupNode(120);
		atCaret(el, { left: 100, top: 186, bottom: 206 });

		expect(el.style.top).toBe('210px');
		expect(el.style.bottom).toBe('');
	});

	it('opens above the caret and stays above the toolbar limit when a keyboard overlays the page', () => {
		vi.stubGlobal('innerWidth', 390);
		vi.stubGlobal('innerHeight', 839);
		vi.stubGlobal('scrollY', 0);
		vi.stubGlobal('scrollX', 0);
		vi.stubGlobal('visualViewport', {
			width: 390,
			height: 489,
			offsetTop: 0,
			pageTop: 0,
			pageLeft: 0,
		});

		const style = document.body.appendChild(document.createElement('style'));
		style.textContent = '.popup-capped { max-height: 320px; }';
		const el = makePopupNode(320, 220);
		el.className = 'popup-capped';

		atCaret(el, { left: 100, top: 400, bottom: 420, limit: 444 });

		expect(el.style.top).toBe('');
		expect(el.style.bottom).toBe(`${839 - 396}px`);
		const bottomEdge = 839 - parseFloat(el.style.bottom);
		expect(bottomEdge).toBe(396);
		expect(bottomEdge).toBeLessThan(444);
	});

	it('uses caret.limit when it is stricter than visualViewport.height', () => {
		vi.stubGlobal('innerWidth', 390);
		vi.stubGlobal('innerHeight', 839);
		vi.stubGlobal('scrollY', 0);
		vi.stubGlobal('scrollX', 0);
		vi.stubGlobal('visualViewport', {
			width: 390,
			height: 489,
			offsetTop: 0,
			pageTop: 0,
			pageLeft: 0,
		});

		// Without limit, 489 - 8 - 424 = 57px fits a 50px popup below.
		// With limit = 444, only 12px remain below, so it flips above.
		const el = makePopupNode(50, 220);
		atCaret(el, { left: 100, top: 400, bottom: 420, limit: 444 });

		expect(el.style.top).toBe('');
		expect(el.style.bottom).toBe(`${839 - 396}px`);
	});
});
