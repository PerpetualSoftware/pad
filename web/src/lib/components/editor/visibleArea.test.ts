// @vitest-environment jsdom
import { describe, it, expect, afterEach, vi } from 'vitest';
import { fixedTop } from './visibleArea';

describe('fixedTop', () => {
	afterEach(() => {
		vi.unstubAllGlobals();
	});

	it('adds the scroll offset when visualViewport offsetTop repeats page scroll on iOS', () => {
		vi.stubGlobal('innerHeight', 452);
		vi.stubGlobal('scrollY', 308);
		vi.stubGlobal('visualViewport', {
			height: 364,
			offsetTop: 308,
			pageTop: 308,
		});

		expect(fixedTop(210)).toBe(518);
	});

	it('returns clientY unchanged when all viewport offsets are zero', () => {
		vi.stubGlobal('scrollY', 0);
		vi.stubGlobal('visualViewport', {
			height: 800,
			offsetTop: 0,
			pageTop: 0,
		});

		expect(fixedTop(210)).toBe(210);
	});

	it('returns clientY unchanged under pinch zoom where pageTop equals scrollY + offsetTop', () => {
		vi.stubGlobal('scrollY', 500);
		vi.stubGlobal('visualViewport', {
			height: 400,
			offsetTop: 120,
			pageTop: 620,
		});

		expect(fixedTop(210)).toBe(210);
	});

	it('returns clientY unchanged when visualViewport is unavailable', () => {
		vi.stubGlobal('visualViewport', undefined);

		expect(fixedTop(210)).toBe(210);
	});
});
