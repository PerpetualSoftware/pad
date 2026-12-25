import { describe, expect, it } from 'vitest';
import { readNeedsPlace } from './needsPlace';

describe('readNeedsPlace', () => {
	it('keeps a place as it was stored', () => {
		const place = { sort: 'importance', view: 'hidden', opened: ['work', 'home'], contexts: [{ row: 'work/T-1', full: ['item', 'c1'] }, { row: 'work/T-2', full: [] }], top: 412.5 };
		expect(readNeedsPlace(place)).toEqual(place);
	});

	it('uses the default for each part that does not hold up', () => {
		const none = { sort: 'age', view: 'active', opened: [], contexts: [], top: 0 };
		expect(readNeedsPlace({})).toEqual(none);
		expect(readNeedsPlace({ sort: 'name', view: 3, opened: 'work', top: '400' })).toEqual(none);
		expect(readNeedsPlace({ sort: ['age'], view: null, opened: [1, '', null], top: NaN })).toEqual(none);
		expect(readNeedsPlace({ opened: ['work', 'work', 7], top: -4 })).toEqual({ ...none, opened: ['work'] });
	});

	it('reads a place stored before contexts were kept', () => {
		expect(readNeedsPlace({ sort: 'importance', view: 'hidden', opened: ['work'], top: 90 })).toEqual({ sort: 'importance', view: 'hidden', opened: ['work'], contexts: [], top: 90 });
	});

	it('leaves out the contexts that do not hold up', () => {
		const contexts = (stored: unknown) => readNeedsPlace({ contexts: stored })!.contexts;
		for (const bad of [null, 'work/T-1', { row: 'work/T-1' }, [null, 'work/T-1', 4, [], {}, { row: '' }, { row: 7, full: [] }]]) expect(contexts(bad)).toEqual([]);
		expect(contexts([{ row: 'work/T-1' }, { row: 'work/T-2', full: 'item' }, { row: 'work/T-3', full: ['item', 3, '', null, 'item', 'c1'] }])).toEqual([
			{ row: 'work/T-1', full: [] }, { row: 'work/T-2', full: [] }, { row: 'work/T-3', full: ['item', 'c1'] }
		]);
	});

	it.each([null, undefined, 'age', 7, []])('is null for %j', (stored) => expect(readNeedsPlace(stored)).toBeNull());
});
