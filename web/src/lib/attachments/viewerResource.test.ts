import { describe, expect, it } from 'vitest';
import { nextViewerResourceGen, viewerResourceKey } from './viewerResource';

/**
 * The generation half of the viewer's lifecycle rule (TASK-2428).
 *
 * Extracted from `ItemDetail` precisely so these sequences can be stated: a
 * host-level test cannot distinguish a correct generation from one that simply
 * never moves, because all it ever sees is the number it was handed.
 *
 * The sequences below are the ones `ItemDetail` actually produces — the key is
 * `itemMatchesRef ? {ws, item.id} : ''`, which reads empty mid-switch.
 */
describe('viewerResourceKey', () => {
	it('is empty until the loaded item matches the requested ref', () => {
		expect(viewerResourceKey('ws', 'item-a', false)).toBe('');
		expect(viewerResourceKey('ws', undefined, true)).toBe('');
		expect(viewerResourceKey('ws', 'item-a', true)).not.toBe('');
	});

	it('contains no control characters', () => {
		// A NUL separator makes the whole source file binary to grep — caught
		// in review on the first draft of this rule.
		expect(viewerResourceKey('ws', 'item-a', true)).toMatch(/^[\x20-\x7e]+$/);
	});
});

describe('nextViewerResourceGen', () => {
	/** Replays a key sequence, returning the generation after each step. */
	function replay(keys: string[]): number[] {
		let gen = 0;
		let lastKey = '';
		return keys.map((key) => {
			const next = nextViewerResourceGen(key, lastKey, gen);
			if (next !== gen) {
				lastKey = key;
				gen = next;
			}
			return gen;
		});
	}

	it('does NOT advance on a same-item reload', () => {
		// The whole point: a collection schema edit refetches the item already
		// on screen. `loadGeneration` moves; this must not.
		expect(replay(['ws A', 'ws A', 'ws A'])).toEqual([1, 1, 1]);
	});
});
