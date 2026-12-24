import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { render, fireEvent, cleanup } from '@testing-library/svelte';

// TASK-5111: the offline fallback searches every loaded workspace, so
// `is:open` must judge each row by ITS workspace's collections. The live
// collection list holds only the current workspace's; another workspace's
// rows take their schema from the durable per-workspace cache
// (collectionStore.cachedCollections, TASK-2946). Without it a collection
// whose terminal word is `shipped` shows done items, and one where `done` is
// not terminal hides open ones. The same lists rank every offline row:
// done and abandoned items go below open ones (TASK-5118).

const state = vi.hoisted(() => ({
	hits: {} as Record<string, { id: string; score: number }[]>,
	rows: {} as Record<string, Record<string, unknown>>,
	cached: {} as Record<string, unknown[] | null>,
}));

vi.mock('#lib/api/client.ts', async (importOriginal) => {
	const real = await importOriginal<typeof import('#lib/api/client.ts')>();
	return {
		api: { search: vi.fn() },
		PadApiError: real.PadApiError,
		isNetworkUnreachable: real.isNetworkUnreachable,
		networkUnreachableError: real.networkUnreachableError,
	};
});
vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: {
		current: { slug: 'ws', name: 'WS', owner_username: 'u' },
		workspaces: [
			{ slug: 'ws', name: 'WS', owner_username: 'u' },
			{ slug: 'other', name: 'Other', owner_username: 'u' },
		],
	},
}));

function schema(options: string[], terminal: string[]) {
	return JSON.stringify({
		fields: [{ key: 'status', label: 'Status', type: 'select', options, terminal_options: terminal }],
	});
}

vi.mock('#lib/stores/collections.svelte.ts', () => ({
	collectionStore: {
		// The current workspace's list only, as in the app.
		collections: [
			{ id: 'col-tasks', slug: 'tasks', name: 'Tasks', schema: schema(['open', 'done'], ['done']), settings: '{}' },
		],
		collectionsAreFreshFor: (ws: string) => ws === 'ws',
		cachedCollections: vi.fn(async (ws: string) => state.cached[ws] ?? null),
	},
}));
vi.mock('#lib/stores/localIndex.svelte.ts', () => ({
	localIndex: {
		bootstrapStateFor: () => 'ready',
		findByIdOrSlug: (ws: string, id: string) => state.rows[ws]?.[id] ?? null,
	},
}));
vi.mock('#lib/stores/localSearch.svelte.ts', async (importOriginal) => {
	const real = await importOriginal<typeof import('#lib/stores/localSearch.svelte.ts')>();
	return {
		...real,
		localSearch: { ...real.localSearch, search: (ws: string) => state.hits[ws] ?? [], epoch: () => 0 },
	};
});
vi.mock('#lib/stores/ui.svelte.ts', () => ({
	uiStore: { searchOpen: true, isMobile: false, closeSearch: vi.fn() },
}));
vi.mock('#lib/stores/coveredPage.svelte.ts', () => ({ coveredPage: { enter: () => () => {} } }));

import { api, networkUnreachableError } from '#lib/api/client.ts';
import { collectionStore } from '#lib/stores/collections.svelte.ts';
import CommandPalette from './CommandPalette.svelte';

function row(id: string, collection_id: string, status: string) {
	return {
		id,
		slug: id,
		title: `Kestrel ${id}`,
		collection_id,
		collection_slug: collection_id.replace(/^col-/, ''),
		fields: JSON.stringify({ status }),
		updated_at: '2026-10-01T00:00:00Z',
	};
}

async function typeAndSettle(text: string) {
	const view = render(CommandPalette);
	const input = view.getByRole('combobox') as HTMLInputElement;
	await fireEvent.input(input, { target: { value: text } });
	await vi.advanceTimersByTimeAsync(500);
	return view;
}

const shownInOrder = (view: ReturnType<typeof render>) =>
	view
		.getAllByRole('option')
		.map((o) => o.textContent ?? '')
		.filter((t) => t.includes('Kestrel'))
		.map((t) => t.match(/Kestrel ([\w-]+)/)![1]);

const shown = (view: ReturnType<typeof render>) => shownInOrder(view).sort();

describe('CommandPalette is:open offline fallback (TASK-5111)', () => {
	beforeEach(() => {
		vi.useFakeTimers();
		vi.mocked(api.search).mockReset();
		vi.mocked(api.search).mockRejectedValue(networkUnreachableError());
		vi.mocked(collectionStore.cachedCollections).mockClear();
		state.hits = {
			ws: [
				{ id: 'task-open', score: 5 },
				{ id: 'task-done', score: 4 },
			],
			other: [
				{ id: 'launch-planned', score: 3 },
				{ id: 'launch-shipped', score: 2 },
				{ id: 'stage-done', score: 1 },
			],
		};
		state.rows = {
			ws: {
				'task-open': row('task-open', 'col-tasks', 'open'),
				'task-done': row('task-done', 'col-tasks', 'done'),
			},
			other: {
				'launch-planned': row('launch-planned', 'col-launches', 'planned'),
				'launch-shipped': row('launch-shipped', 'col-launches', 'shipped'),
				// `done` is not terminal in this collection: the item is open.
				'stage-done': row('stage-done', 'col-stages', 'done'),
			},
		};
		state.cached = {
			other: [
				{ id: 'col-launches', slug: 'launches', name: 'Launches', schema: schema(['planned', 'shipped'], ['shipped']), settings: '{}' },
				{ id: 'col-stages', slug: 'stages', name: 'Stages', schema: schema(['draft', 'done', 'released'], ['released']), settings: '{}' },
			],
		};
	});
	afterEach(() => {
		cleanup();
		vi.useRealTimers();
	});

	it("judges another loaded workspace's rows by that workspace's cached collections", async () => {
		const view = await typeAndSettle('is:open kestrel');
		expect(view.getByRole('status', { name: 'Offline' }).textContent).toContain('2 loaded workspaces');
		expect(shown(view)).toEqual(['launch-planned', 'stage-done', 'task-open']);
		expect(collectionStore.cachedCollections).toHaveBeenCalledWith('other');
	});

	it("without is:open every row shows, and only the other workspace's cache is read", async () => {
		const view = await typeAndSettle('kestrel');
		expect(shown(view)).toEqual(['launch-planned', 'launch-shipped', 'stage-done', 'task-done', 'task-open']);
		expect(collectionStore.cachedCollections).toHaveBeenCalledWith('other');
		// The live list is fresh for the current workspace.
		expect(collectionStore.cachedCollections).not.toHaveBeenCalledWith('ws');
	});

	it("ranks another workspace's row down by a terminal word only its own collection has", async () => {
		state.hits = {
			other: [
				{ id: 'launch-shipped', score: 5 },
				{ id: 'launch-planned', score: 5 },
			],
		};
		// Newer, so the tie-break alone would put the shipped row first.
		state.rows.other['launch-shipped'].updated_at = '2026-11-01T00:00:00Z';
		const view = await typeAndSettle('kestrel');
		expect(shownInOrder(view)).toEqual(['launch-planned', 'launch-shipped']);
	});

	it("judges a collection slug both workspaces use by each row's own workspace", async () => {
		state.cached.other = [
			{ id: 'col-other-tasks', slug: 'tasks', name: 'Tasks', schema: schema(['draft', 'done', 'released'], ['released']), settings: '{}' },
		];
		state.rows.other = {
			'other-done': { ...row('other-done', 'col-other-tasks', 'done'), collection_slug: 'tasks' },
		};
		state.hits = {
			ws: [
				{ id: 'task-done', score: 10 },
				{ id: 'task-open', score: 8 },
			],
			other: [{ id: 'other-done', score: 10 }],
		};
		const view = await typeAndSettle('kestrel');
		// other-done keeps its 10; task-done drops from 10 to 6, below 8.
		expect(shownInOrder(view)).toEqual(['other-done', 'task-open', 'task-done']);
	});

	it('ranks by the default status words when a workspace has no cached list', async () => {
		state.cached.other = null;
		state.rows.other = {
			'launch-open': row('launch-open', 'col-launches', 'open'),
			'launch-done': { ...row('launch-done', 'col-launches', 'done'), updated_at: '2026-11-01T00:00:00Z' },
		};
		state.hits = {
			other: [
				{ id: 'launch-done', score: 5 },
				{ id: 'launch-open', score: 5 },
			],
		};
		const view = await typeAndSettle('kestrel');
		expect(shownInOrder(view)).toEqual(['launch-open', 'launch-done']);
	});
});
