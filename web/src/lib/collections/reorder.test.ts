import { describe, it, expect } from 'vitest';
import type { Item } from '#lib/types/index.ts';
import { reorderedList, disabledDirections, adjacentColumn, laneOrderAfterMove } from './reorder';

// Minimal Item stand-in — reorder only touches `id` and `sort_order`.
function item(id: string, sort_order: number): Item {
	return { id, sort_order } as unknown as Item;
}

// Build a group whose sort_order matches its index (the steady state after
// any prior reorder).
function dense(ids: string[]): Item[] {
	return ids.map((id, i) => item(id, i));
}

describe('reorderedList', () => {
	it('moves an item to the top', () => {
		const g = dense(['a', 'b', 'c', 'd']);
		expect(reorderedList(g, 'c', 'top').map((i) => i.id)).toEqual(['c', 'a', 'b', 'd']);
	});

	it('moves an item to the bottom', () => {
		const g = dense(['a', 'b', 'c', 'd']);
		expect(reorderedList(g, 'b', 'bottom').map((i) => i.id)).toEqual(['a', 'c', 'd', 'b']);
	});

	it('moves up and down by one', () => {
		const g = dense(['a', 'b', 'c', 'd']);
		expect(reorderedList(g, 'c', 'up').map((i) => i.id)).toEqual(['a', 'c', 'b', 'd']);
		expect(reorderedList(g, 'c', 'down').map((i) => i.id)).toEqual(['a', 'b', 'd', 'c']);
	});

	it('returns the same reference on a no-op (already at edge / unknown id)', () => {
		const g = dense(['a', 'b', 'c']);
		expect(reorderedList(g, 'a', 'up')).toBe(g);
		expect(reorderedList(g, 'a', 'top')).toBe(g);
		expect(reorderedList(g, 'c', 'down')).toBe(g);
		expect(reorderedList(g, 'zzz', 'top')).toBe(g);
	});
});

describe('disabledDirections', () => {
	it('disables up/top for the first item', () => {
		const d = disabledDirections(0, 4);
		expect([...d].sort()).toEqual(['top', 'up']);
	});

	it('disables down/bottom for the last item', () => {
		const d = disabledDirections(3, 4);
		expect([...d].sort()).toEqual(['bottom', 'down']);
	});

	it('disables every direction for a lone item', () => {
		const d = disabledDirections(0, 1);
		expect([...d].sort()).toEqual(['bottom', 'down', 'top', 'up']);
	});

	it('disables nothing for a middle item', () => {
		expect(disabledDirections(1, 4).size).toBe(0);
	});
});

describe('adjacentColumn', () => {
	const cols = ['open', 'in_progress', 'done'];

	it('returns both neighbours for a middle column', () => {
		expect(adjacentColumn(cols, 'in_progress', 'left')).toBe('open');
		expect(adjacentColumn(cols, 'in_progress', 'right')).toBe('done');
	});

	it('returns null moving left from the first column', () => {
		expect(adjacentColumn(cols, 'open', 'left')).toBeNull();
		expect(adjacentColumn(cols, 'open', 'right')).toBe('in_progress');
	});

	it('returns null moving right from the last column', () => {
		expect(adjacentColumn(cols, 'done', 'right')).toBeNull();
		expect(adjacentColumn(cols, 'done', 'left')).toBe('in_progress');
	});

	it('returns null for a single-column board in either direction', () => {
		expect(adjacentColumn(['only'], 'only', 'left')).toBeNull();
		expect(adjacentColumn(['only'], 'only', 'right')).toBeNull();
	});

	it('returns null when the current value is not in the order', () => {
		expect(adjacentColumn(cols, 'archived', 'left')).toBeNull();
		expect(adjacentColumn(cols, 'archived', 'right')).toBeNull();
	});
});

describe('laneOrderAfterMove (BUG-3259)', () => {
	const mk = (id: string, sort_order: number) => ({ id, sort_order }) as unknown as Item;
	it('hands over EVERY row in the new order, unchanged ones included', () => {
		const lane = [mk('a', 0), mk('b', 1), mk('c', 2), mk('d', 3)];
		expect(laneOrderAfterMove(lane, 'c', 'up')).toEqual([
			{ slug: 'a', sort_order: 0 },
			{ slug: 'c', sort_order: 1 },
			{ slug: 'b', sort_order: 2 },
			{ slug: 'd', sort_order: 3 }
		]);
	});
	it('is empty for a no-op move', () => {
		const lane = [mk('a', 0), mk('b', 1)];
		expect(laneOrderAfterMove(lane, 'a', 'top')).toEqual([]);
	});
});
