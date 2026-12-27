// @vitest-environment jsdom
import { describe, it, expect, afterEach, vi } from 'vitest';
import { fixedTop } from './visibleArea';

describe('fixedTop', () => {
	afterEach(() => {
		vi.unstubAllGlobals();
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
