// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { claudeButtonVisible } from './claudeSignIn';

beforeEach(() => sessionStorage.clear());
afterEach(() => {
	vi.unstubAllGlobals();
});

it.each([
	['off', false, false, false],
	['preview', false, true, false],
	['on', true, true, true],
	[undefined, false, false, false],
	['yes', false, false, false]
] as const)('checks Claude button visibility for mode %s', (mode, plain, preview, other) => {
	expect(claudeButtonVisible(mode, new URLSearchParams())).toBe(plain);
	expect(claudeButtonVisible(mode, new URLSearchParams('?preview=other'))).toBe(other);
	expect(claudeButtonVisible(mode, new URLSearchParams('?preview=claude'))).toBe(preview);
});

it('remembers the Claude preview after navigation drops the query string', () => {
	expect(claudeButtonVisible('preview', new URLSearchParams('?preview=claude'))).toBe(true);
	expect(claudeButtonVisible('preview', new URLSearchParams())).toBe(true);
	expect(sessionStorage.getItem('pad.preview.claude')).toBe('1');
});

it('keeps Claude hidden when off even with a stored opt-in', () => {
	sessionStorage.setItem('pad.preview.claude', '1');
	expect(claudeButtonVisible('off', new URLSearchParams())).toBe(false);
	expect(claudeButtonVisible('off', new URLSearchParams('?preview=claude'))).toBe(false);
});

it('remembers an opt-in made while Claude is off for a later preview', () => {
	expect(claudeButtonVisible('off', new URLSearchParams('?preview=claude'))).toBe(false);
	expect(claudeButtonVisible('preview', new URLSearchParams())).toBe(true);
});

it('does not store an opt-in for another preview', () => {
	claudeButtonVisible('preview', new URLSearchParams('?preview=other'));
	expect(sessionStorage.length).toBe(0);
});

it('uses only the URL when session storage throws', () => {
	const blocked = () => {
		throw new Error('Storage blocked');
	};
	vi.stubGlobal('sessionStorage', { getItem: blocked, setItem: blocked });

	expect(claudeButtonVisible('preview', new URLSearchParams('?preview=claude'))).toBe(true);
	expect(claudeButtonVisible('preview', new URLSearchParams())).toBe(false);
});
