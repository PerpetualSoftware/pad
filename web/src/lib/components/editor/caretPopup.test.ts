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
});
