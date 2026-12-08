import { describe, expect, it } from 'vitest';
import { commentTargetFromUrl } from './commentTarget';

// TASK-5031: the ?comment= target of a Needs You mention link.
const at = (q: string) => commentTargetFromUrl(new URL(`https://pad.test/dave/ws/tasks/fix${q}`));

describe('commentTargetFromUrl', () => {
	it('returns an id-shaped comment param', () => {
		expect(at('?comment=3f2a9c1e-0b7d-4e55-9a3c-1d2e3f4a5b6c')).toBe('3f2a9c1e-0b7d-4e55-9a3c-1d2e3f4a5b6c');
		expect(at('?tab=x&comment=abc')).toBe('abc');
		expect(at('?comment=' + 'a'.repeat(64))).toBe('a'.repeat(64));
	});

	it('returns null when absent, empty, too long or not id-shaped', () => {
		expect(at('')).toBeNull();
		expect(at('?comment=')).toBeNull();
		expect(at('?comment=' + 'a'.repeat(65))).toBeNull();
		for (const bad of ['a%20b', 'a"]', '..%2Fx', 'a_b', '%3Cscript%3E', 'é']) expect(at(`?comment=${bad}`)).toBeNull();
	});
});
