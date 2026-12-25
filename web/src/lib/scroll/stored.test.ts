import { describe, expect, it } from 'vitest';
import { readKeys, readOffsetFrom } from './stored.ts';

describe('readOffsetFrom', () => {
	it('keeps an offset with its start, and one without', () => {
		expect(readOffsetFrom({ y: 1800, start: 134.8 })).toEqual({ y: 1800, start: 134.8 });
		expect(readOffsetFrom({ y: 90, start: 0 })).toEqual({ y: 90, start: 0 });
		expect(readOffsetFrom({ y: 90 })).toEqual({ y: 90 });
	});

	it('reads an older value, the offset alone', () => expect(readOffsetFrom(1800)).toEqual({ y: 1800 }));

	it.each([null, undefined, '1800', NaN, -4, [1800], {}, { y: '1800' }, { y: -1, start: '76' }, { y: Infinity, start: NaN }])('is the top for %j', (stored) =>
		expect(readOffsetFrom(stored)).toEqual({ y: 0 })
	);
});

it('readKeys keeps each string once', () => {
	expect(readKeys(['a', 'b', 'a', '', 3, null])).toEqual(['a', 'b']);
	for (const bad of [null, undefined, 'a', 4, { a: 1 }]) expect(readKeys(bad)).toEqual([]);
});
