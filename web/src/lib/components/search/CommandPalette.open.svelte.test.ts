import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { render, fireEvent, cleanup } from '@testing-library/svelte';

// TASK-5111: every palette path that sends text to /search strips the
// `is:open` token from the text and sends nonTerminal instead, and the local
// index path (which never asks the server) drops terminal rows itself, by the
// server's rule. Observed at api.search and the rendered rows.

const state = vi.hoisted(() => ({
	ready: true,
	hits: [] as { id: string; score: number }[],
	rows: {} as Record<string, unknown>,
}));

vi.mock('#lib/api/client.ts', () => ({
	api: { search: vi.fn(async () => ({ results: [], total: 0, limit: 20, offset: 0 })) },
}));
vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: { current: { slug: 'ws', name: 'WS', owner_username: 'u' }, workspaces: [] },
}));
vi.mock('#lib/stores/collections.svelte.ts', () => ({
	collectionStore: {
		collections: [
			{
				id: 'col-launches',
				slug: 'launches',
				name: 'Launches',
				schema: JSON.stringify({
					fields: [{ key: 'status', label: 'Status', type: 'select', options: ['planned', 'shipped'], terminal_options: ['shipped'] }],
				}),
				settings: '{}',
			},
		],
	},
}));
vi.mock('#lib/stores/localIndex.svelte.ts', () => ({
	localIndex: {
		bootstrapStateFor: () => (state.ready ? 'ready' : 'loading'),
		findByIdOrSlug: (_ws: string, id: string) => state.rows[id] ?? null,
	},
}));
vi.mock('#lib/stores/localSearch.svelte.ts', async (importOriginal) => {
	const real = await importOriginal<typeof import('#lib/stores/localSearch.svelte.ts')>();
	return { ...real, localSearch: { ...real.localSearch, search: () => state.hits, epoch: () => 0 } };
});
vi.mock('#lib/stores/ui.svelte.ts', () => ({
	uiStore: { searchOpen: true, isMobile: false, closeSearch: vi.fn() },
}));
vi.mock('#lib/stores/coveredPage.svelte.ts', () => ({ coveredPage: { enter: () => () => {} } }));

import { api } from '#lib/api/client.ts';
import CommandPalette from './CommandPalette.svelte';

async function typeAndSettle(text: string) {
	const view = render(CommandPalette);
	const input = view.getByRole('combobox') as HTMLInputElement;
	await fireEvent.input(input, { target: { value: text } });
	// Both the main dispatch and the content supplement debounce at 200ms.
	await vi.advanceTimersByTimeAsync(500);
	return view;
}

function calls(): Array<[string, Record<string, unknown>]> {
	return vi.mocked(api.search).mock.calls as unknown as Array<[string, Record<string, unknown>]>;
}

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

describe('CommandPalette is:open (TASK-5111)', () => {
	beforeEach(() => {
		vi.useFakeTimers();
		vi.mocked(api.search).mockClear();
		state.ready = true;
		state.hits = [];
		state.rows = {};
	});
	afterEach(() => {
		cleanup();
		vi.useRealTimers();
	});

	it('body: path: strips the token and sends nonTerminal', async () => {
		await typeAndSettle('is:open body:pelican');
		expect(calls()).toHaveLength(1);
		expect(calls()[0][0]).toBe('pelican');
		expect(calls()[0][1].nonTerminal).toBe(true);
	});

	it('server path: strips the token and sends nonTerminal; without it, none', async () => {
		await typeAndSettle('is:open pelican');
		expect(calls().length).toBeGreaterThan(0);
		for (const [q, f] of calls()) {
			expect(q).toBe('pelican');
			expect(f.nonTerminal).toBe(true);
		}
		cleanup();
		vi.mocked(api.search).mockClear();
		await typeAndSettle('pelican');
		expect(calls().at(-1)![1].nonTerminal).toBeUndefined();
	});

	it('content supplement: strips the token and sends nonTerminal', async () => {
		await typeAndSettle('in:here is:open pelican');
		expect(calls()).toHaveLength(1);
		expect(calls()[0][0]).toBe('pelican');
		expect(calls()[0][1].nonTerminal).toBe(true);
	});

	it('local path: a terminal local hit is dropped by its own collection\'s rule', async () => {
		state.hits = [
			{ id: 'planned', score: 3 },
			{ id: 'shipped', score: 2 },
			{ id: 'stray', score: 1 },
		];
		state.rows = {
			planned: row('planned', 'col-launches', 'planned'),
			shipped: row('shipped', 'col-launches', 'shipped'),
			// An unknown collection falls back to the default terminal words.
			stray: row('stray', 'col-gone', 'done'),
		};
		const shown = (view: ReturnType<typeof render>) =>
			view.getAllByRole('option').map((o) => o.textContent ?? '').filter((t) => t.includes('Kestrel'));

		let view = await typeAndSettle('in:here kestrel');
		expect(shown(view)).toHaveLength(3);
		cleanup();

		view = await typeAndSettle('in:here is:open kestrel');
		const titles = shown(view);
		expect(titles).toHaveLength(1);
		expect(titles[0]).toContain('Kestrel planned');
	});

	it('the token alone sends nothing to the server', async () => {
		await typeAndSettle('is:open');
		expect(calls()).toHaveLength(0);
	});
});
