import { describe, expect, it } from 'vitest';
import { activityVerb } from './activityVerb';

describe('activityVerb', () => {
	it.each([
		['updated', 'Updated'],
		['field_changed', 'Changed'],
		['reordered', 'Reordered'],
		['commented', 'commented']
	])('renders %s as %s', (action, expected) => {
		expect(activityVerb(action)).toBe(expected);
	});
});
