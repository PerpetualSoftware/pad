import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { render, fireEvent, cleanup, within } from '@testing-library/svelte';

// TASK-5099: a bare number or a ref gets its own group, one row per
// workspace, ordered by what is remembered about you (an item you
// viewed, then a workspace you touched, then the server's order). Enter opens
// the group's top row without arming (BUG-910 / BUG-2128); an arrowed row wins.

const recency = vi.hoisted(() => ({
	viewed: {} as Record<string, number>,
	touched: {} as Record<string, number>,
	written: {} as Record<string, number>,
	items: [] as Array<Record<string, unknown>>,
}));

vi.mock('#lib/api/client.ts', () => ({ api: { search: vi.fn() } }));
vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: {
		current: { slug: 'alpha', name: 'Alpha', owner_username: 'alice' },
		workspaces: [
			{ slug: 'alpha', name: 'Alpha', owner_username: 'alice' },
			{ slug: 'beta', name: 'Beta', owner_username: 'bob' },
			{ slug: 'gamma', name: 'Gamma', owner_username: 'carol' },
		],
	},
}));
vi.mock('#lib/stores/collections.svelte.ts', () => ({ collectionStore: { collections: [] } }));
vi.mock('#lib/stores/localIndex.svelte.ts', () => ({
	localIndex: { bootstrapStateFor: () => 'loading', findByIdOrSlug: () => null },
}));
vi.mock('#lib/stores/localSearch.svelte.ts', async (importOriginal) => {
	const real = await importOriginal<typeof import('#lib/stores/localSearch.svelte.ts')>();
	return { ...real, localSearch: { ...real.localSearch, search: () => [], epoch: () => 0 } };
});
vi.mock('#lib/stores/recentItems.svelte.ts', () => {
	const snapshot = () => ({
		items: recency.items,
		viewedAt: (id: string) => recency.viewed[id] ?? null,
		touchedAt: (ws: string) => recency.touched[ws] ?? null,
		writtenAt: (ws: string) => recency.written[ws] ?? null,
	});
	return { EMPTY_RECENTS: snapshot(), recentItems: { snapshot, refresh: async () => false } };
});
vi.mock('#lib/stores/ui.svelte.ts', () => ({
	uiStore: { searchOpen: true, isMobile: false, closeSearch: vi.fn() },
}));
vi.mock('#lib/stores/coveredPage.svelte.ts', () => ({ coveredPage: { enter: () => () => {} } }));

import { api } from '#lib/api/client.ts';
import { goto } from '$app/navigation';
import CommandPalette from './CommandPalette.svelte';

const owners: Record<string, string> = { alpha: 'alice', beta: 'bob', gamma: 'carol' };
const names: Record<string, string> = { alpha: 'Alpha', beta: 'Beta', gamma: 'Gamma' };

function refHit(id: string, ws: string, prefix: string, coll: string, num = 260) {
	return {
		item: {
			id,
			slug: id,
			title: `Item ${id}`,
			collection_slug: coll,
			collection_name: coll,
			collection_prefix: prefix,
			item_number: num,
			fields: '{}',
			content: '',
			updated_at: '2026-10-01T00:00:00Z',
		},
		matched_in: 'ref' as const,
		rank: 1000000,
		snippet: '',
		workspace: { slug: ws, name: names[ws], owner_username: owners[ws] },
	};
}

function textHit(id: string) {
	return { ...refHit(id, 'alpha', 'DOC', 'docs', 12), matched_in: 'title' as const, rank: 3 };
}

// Server order: alpha, beta, gamma (updated_at DESC). Recency says gamma
// (viewed), then beta (touched), then alpha (server order).
const threeWs = [
	refHit('a', 'alpha', 'TASK', 'tasks'),
	refHit('b', 'beta', 'BUG', 'bugs'),
	refHit('c', 'gamma', 'TASK', 'tasks'),
	textHit('t'),
];

async function typeAndSettle(text: string) {
	const view = render(CommandPalette);
	await fireEvent.input(view.getByRole('combobox'), { target: { value: text } });
	await vi.advanceTimersByTimeAsync(500);
	return view;
}

function numberGroupRows(view: ReturnType<typeof render>, name: RegExp) {
	return within(view.getByRole('group', { name })).getAllByRole('option');
}

describe('CommandPalette number group (TASK-5099)', () => {
	beforeEach(() => {
		vi.useFakeTimers();
		vi.mocked(api.search).mockReset();
		vi.mocked(goto).mockReset();
		recency.viewed = { c: Date.now() - 3_600_000 };
		recency.touched = { beta: Date.now() - 86_400_000, gamma: Date.now() - 3_600_000 };
		recency.written = { beta: Date.now() - 86_400_000 };
		recency.items = [];
		vi.mocked(api.search).mockResolvedValue({ results: threeWs, total: 4, limit: 20, offset: 0 } as never);
	});
	afterEach(() => {
		cleanup();
		vi.useRealTimers();
	});

	it('260 across three workspaces renders one group in recency order, workspace first', async () => {
		const view = await typeAndSettle('260');
		const rows = numberGroupRows(view, /Items numbered 260/);
		expect(rows.map((r) => r.querySelector('.num-ws')?.textContent)).toEqual(['Gamma', 'Beta', 'Alpha']);
		expect(rows[0].querySelector('.num-touch')?.textContent).toMatch(/^viewed /);
		expect(rows[1].querySelector('.num-touch')?.textContent).toMatch(/^you edited /);
		expect(rows[2].querySelector('.num-touch')?.textContent).toMatch(/^updated /);
		// The text matches are a separate group after it.
		expect(within(view.getByRole('group', { name: /Text matches/ })).getAllByRole('option')).toHaveLength(1);
		// One listbox; the options index one flat list.
		expect(view.getAllByRole('listbox')).toHaveLength(1);
		expect(view.getAllByRole('option').map((o) => o.id)).toEqual(['cp-opt-0', 'cp-opt-1', 'cp-opt-2', 'cp-opt-3']);
	});

	it('the top row carries a hidden ↵ badge and the input says what Enter opens', async () => {
		const view = await typeAndSettle('260');
		const rows = numberGroupRows(view, /Items numbered 260/);
		const badge = rows[0].querySelector('.enter-badge');
		expect(badge?.getAttribute('aria-hidden')).toBe('true');
		expect(rows[1].querySelector('.enter-badge')).toBeNull();
		const input = view.getByRole('combobox');
		const describedBy = input.getAttribute('aria-describedby');
		expect(describedBy).toBeTruthy();
		expect(document.getElementById(describedBy!)?.textContent).toBe('Enter opens TASK-260 in Gamma');
	});

	it('Enter opens the recency-top row, not the server first', async () => {
		const view = await typeAndSettle('260');
		await fireEvent.keyDown(view.getByRole('combobox'), { key: 'Enter' });
		expect(goto).toHaveBeenCalledTimes(1);
		expect(goto).toHaveBeenCalledWith('/carol/gamma/tasks/TASK-260');
	});

	it('ArrowDown to row 2 then Enter opens row 2', async () => {
		const view = await typeAndSettle('260');
		const input = view.getByRole('combobox');
		await fireEvent.keyDown(input, { key: 'ArrowDown' });
		await fireEvent.keyDown(input, { key: 'ArrowDown' });
		await fireEvent.keyDown(input, { key: 'Enter' });
		expect(goto).toHaveBeenCalledWith('/bob/beta/bugs/BUG-260');
	});

	it('a TASK-260 group holds only TASK rows', async () => {
		const view = await typeAndSettle('TASK-260');
		const rows = numberGroupRows(view, /TASK-260 in 2 workspaces/);
		expect(rows.map((r) => r.querySelector('.result-ref')?.textContent)).toEqual(['TASK-260', 'TASK-260']);
		expect(rows.map((r) => r.querySelector('.num-ws')?.textContent)).toEqual(['Gamma', 'Alpha']);
	});

	it('260 with in:beta is a go-to inside one workspace', async () => {
		vi.mocked(api.search).mockResolvedValue({ results: [refHit('b', 'beta', 'BUG', 'bugs')], total: 1, limit: 20, offset: 0 } as never);
		const view = await typeAndSettle('260 in:beta');
		const [q, f] = vi.mocked(api.search).mock.calls.at(-1)! as unknown as [string, Record<string, unknown>];
		expect(q).toBe('260');
		expect(f.workspace).toBe('beta');
		expect(numberGroupRows(view, /Items numbered 260/)).toHaveLength(1);
		await fireEvent.keyDown(view.getByRole('combobox'), { key: 'Enter' });
		expect(goto).toHaveBeenCalledWith('/bob/beta/bugs/BUG-260');
	});

	it('Enter right after adding in: does not open a stale row from another workspace', async () => {
		const view = await typeAndSettle('260');
		vi.mocked(api.search).mockResolvedValue({ results: [refHit('b', 'beta', 'BUG', 'bugs')], total: 1, limit: 20, offset: 0 } as never);
		const input = view.getByRole('combobox');
		await fireEvent.input(input, { target: { value: '260 in:beta' } });
		// Inside the 200 ms debounce: the rows on screen are still 260's.
		await fireEvent.keyDown(input, { key: 'Enter' });
		await vi.advanceTimersByTimeAsync(500);
		expect(goto).toHaveBeenCalledTimes(1);
		expect(goto).toHaveBeenCalledWith('/bob/beta/bugs/BUG-260');
		const [, f] = vi.mocked(api.search).mock.calls.at(-1)! as unknown as [string, Record<string, unknown>];
		expect(f.workspace).toBe('beta');
	});

	it('Enter right after adding in: does not open an old row that was armed before the edit', async () => {
		// jsdom has none, and arming a row scrolls it into view.
		Element.prototype.scrollIntoView = () => {};
		const view = await typeAndSettle('260');
		vi.mocked(api.search).mockResolvedValue({ results: [refHit('b', 'beta', 'BUG', 'bugs')], total: 1, limit: 20, offset: 0 } as never);
		const input = view.getByRole('combobox');
		await fireEvent.keyDown(input, { key: 'ArrowDown' });
		await fireEvent.input(input, { target: { value: '260 in:beta' } });
		// Inside the 200 ms debounce: the rows on screen are still 260's.
		await fireEvent.keyDown(input, { key: 'Enter' });
		await vi.advanceTimersByTimeAsync(500);
		expect(goto).toHaveBeenCalledTimes(1);
		expect(goto).toHaveBeenCalledWith('/bob/beta/bugs/BUG-260');
	});

	it('the live region says how many workspaces have the item', async () => {
		const view = await typeAndSettle('260');
		expect(view.container.querySelector('[aria-live="polite"]')?.textContent).toBe('Item 260 in 3 workspaces');
	});

	it('an empty query lists recently viewed items, and Enter on one navigates', async () => {
		recency.items = [
			{ ws: 'beta', owner_username: 'bob', ws_name: '', item_id: 'b', ref: 'BUG-260', title: 'Keyboard covers composer', collection_slug: 'bugs', collection_name: 'Bugs', icon: '🐛', viewed_at: Date.now() - 7_200_000 },
			{ ws: 'alpha', owner_username: 'alice', ws_name: '', item_id: 'a', ref: 'TASK-5', title: 'Search redesign', collection_slug: 'tasks', collection_name: 'Tasks', icon: '✅', viewed_at: Date.now() - 86_400_000 },
		];
		const view = render(CommandPalette);
		const group = view.getByRole('listbox', { name: 'Recently viewed' });
		const rows = within(group).getAllByRole('option');
		expect(rows).toHaveLength(2);
		// ws_name is stored empty: the name comes from the workspace store.
		expect(rows[0].querySelector('.result-where')?.textContent).toBe('Beta · Bugs');
		expect(rows[0].textContent).toContain('viewed 2h ago');
		const input = view.getByRole('combobox');
		await fireEvent.keyDown(input, { key: 'ArrowDown' });
		await fireEvent.keyDown(input, { key: 'ArrowDown' });
		await fireEvent.keyDown(input, { key: 'Enter' });
		expect(goto).toHaveBeenCalledWith('/alice/alpha/tasks/TASK-5');
		expect(api.search).not.toHaveBeenCalled();
	});
});
