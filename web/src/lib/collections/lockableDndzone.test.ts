// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { tick } from 'svelte';
import { lockableDndzone } from './lockableDndzone';

const { childCounts, childElements } = vi.hoisted(() => ({
	childCounts: [] as number[],
	childElements: [] as Element[][]
}));

vi.mock('svelte-dnd-action', () => ({
	dndzone: (node: HTMLElement) => ({
		update: () => {
			childCounts.push(node.children.length);
			childElements.push(Array.from(node.children));
		},
		destroy: vi.fn()
	}),
	DRAGGED_ELEMENT_ID: 'dragged-element'
}));

beforeEach(() => {
	childCounts.length = 0;
	childElements.length = 0;
});

const items = [{ id: 'a' }, { id: 'b' }];

function appendRows(node: HTMLElement) {
	node.append(document.createElement('div'), document.createElement('div'));
}

describe('lockableDndzone', () => {
	it('reapplies options when rows render after options', async () => {
		const node = document.createElement('div');
		const action = lockableDndzone<{ id: string }>(node, { items: [] });

		action.update!({ items });
		appendRows(node);
		await tick();

		expect(childCounts.at(-1)).toBe(2);
		action.destroy!();
	});

	it('updates only once when rows are already present', async () => {
		const node = document.createElement('div');
		appendRows(node);
		const action = lockableDndzone(node, { items });

		action.update!({ items });
		await tick();

		expect(childCounts).toEqual([2]);
		action.destroy!();
	});

	it('does not update after being destroyed before the tick', async () => {
		const node = document.createElement('div');
		const action = lockableDndzone<{ id: string }>(node, { items: [] });

		action.update!({ items });
		expect(childCounts).toEqual([0]);
		action.destroy!();
		appendRows(node);
		await tick();

		expect(childCounts).toEqual([0]);
	});

	it('reapplies options when rows are replaced with the same count', async () => {
		const node = document.createElement('div');
		appendRows(node);
		const action = lockableDndzone(node, { items });

		action.update!({ items: [{ id: 'c' }, { id: 'd' }] });
		const newRows = [document.createElement('div'), document.createElement('div')];
		node.replaceChildren(...newRows);
		await tick();

		expect(childElements.at(-1)?.[0]).toBe(newRows[0]);
		expect(childElements.at(-1)?.[1]).toBe(newRows[1]);
		action.destroy!();
	});
});
