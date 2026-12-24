import { describe, expect, it } from 'vitest';
import { readNeedsPlace } from './needsPlace';

describe('readNeedsPlace', () => {
	it('keeps a place as it was stored', () => {
		const place = { sort: 'importance', view: 'hidden', opened: ['work', 'home'], top: 412.5 };
		expect(readNeedsPlace(place)).toEqual(place);
	});

	it('uses the default for each part that does not hold up', () => {
		const none = { sort: 'age', view: 'active', opened: [], top: 0 };
		expect(readNeedsPlace({})).toEqual(none);
		expect(readNeedsPlace({ sort: 'name', view: 3, opened: 'work', top: '400' })).toEqual(none);
		expect(readNeedsPlace({ sort: ['age'], view: null, opened: [1, '', null], top: NaN })).toEqual(none);
		expect(readNeedsPlace({ opened: ['work', 'work', 7], top: -4 })).toEqual({ ...none, opened: ['work'] });
	});

	it.each([null, undefined, 'age', 7, []])('is null for %j', (stored) => expect(readNeedsPlace(stored)).toBeNull());
});
