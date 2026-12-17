import { expect, it } from 'vitest';
import { claudeButtonVisible } from './claudeSignIn';

it.each([
	['off', false, false, false],
	['preview', false, true, false],
	['on', true, true, true],
	[undefined, false, false, false],
	['yes', false, false, false]
] as const)('checks Claude button visibility for mode %s', (mode, plain, preview, other) => {
	expect(claudeButtonVisible(mode, new URLSearchParams())).toBe(plain);
	expect(claudeButtonVisible(mode, new URLSearchParams('?preview=claude'))).toBe(preview);
	expect(claudeButtonVisible(mode, new URLSearchParams('?preview=other'))).toBe(other);
});
