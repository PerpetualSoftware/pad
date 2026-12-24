import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { render, fireEvent, cleanup, within } from '@testing-library/svelte';
import { tick } from 'svelte';

// TASK-3604: a predictable search scope. "All workspaces" asks the server,
// which searches every workspace the caller may see, loaded here or not, and
// a list that is cut or partial says so instead of showing its length as a
// total.

const state = vi.hoisted(() => ({ ready: true, localHits: [] as { id: string; score: number }[] }));

vi.mock('#lib/api/client.ts', () => ({ api: { search: vi.fn() } }));
vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: {
		current: { slug: 'ws', owner_username: 'u' },
		// Two workspaces; only the current one is ever loaded here.
		workspaces: [
			{ slug: 'ws', owner_username: 'u' },
			{ slug: 'other', owner_username: 'u' },
		],
	},
}));
vi.mock('#lib/stores/collections.svelte.ts', () => ({ collectionStore: { collections: [] } }));
vi.mock('#lib/stores/localIndex.svelte.ts', () => ({
	localIndex: {
		bootstrapStateFor: (slug: string) => (state.ready && slug === 'ws' ? 'ready' : 'loading'),
		findByIdOrSlug: (_ws: string, id: string) => ({ id, slug: id, title: `Local ${id}`, collection_slug: 'docs', fields: '{}', updated_at: '2026-10-01T00:00:00Z' }),
	},
}));
vi.mock('#lib/stores/localSearch.svelte.ts', async (importOriginal) => {
	const real = await importOriginal<typeof import('#lib/stores/localSearch.svelte.ts')>();
	return { ...real, localSearch: { ...real.localSearch, search: () => state.localHits, epoch: () => 0 } };
});
vi.mock('#lib/stores/ui.svelte.ts', () => ({ uiStore: { searchOpen: true, isMobile: false, closeSearch: vi.fn() } }));
vi.mock('#lib/stores/coveredPage.svelte.ts', () => ({ coveredPage: { enter: () => () => {} } }));

import { api } from '#lib/api/client.ts';
import CommandPalette from './CommandPalette.svelte';

const serverHit = (n: number, ws = 'other') => ({
	item: { id: `srv-${n}`, slug: `s-${n}`, title: `Server ${n}`, collection_slug: 'docs', workspace_slug: ws, fields: '{}', content: '', updated_at: '2026-10-01T00:00:00Z' },
	rank: 1,
	snippet: '',
	workspace: { slug: ws, owner_username: 'u' },
});

async function typeAndSettle(view: ReturnType<typeof render>, text: string) {
	await fireEvent.input(view.getByRole('combobox'), { target: { value: text } });
	await vi.advanceTimersByTimeAsync(500);
}

describe('CommandPalette scope (TASK-3604)', () => {
	beforeEach(() => {
		vi.useFakeTimers();
		vi.mocked(api.search).mockReset();
		state.ready = true;
		state.localHits = [];
	});
	afterEach(() => {
		cleanup();
		vi.useRealTimers();
	});

	// TASK-5099: the scope row is gone; the Workspace list in the Filter panel
	// replaces it, and All workspaces is the default.
	it('the Workspace list in the panel lists every workspace, loaded or not', async () => {
		const view = render(CommandPalette);
		await fireEvent.click(view.getByRole('button', { name: /^Filter\b/ }));
		await tick();
		const list = within(view.getByRole('dialog', { name: 'Filter results' })).getByRole('radiogroup', { name: 'Workspace' });
		const names = within(list).getAllByRole('radio').map((r) => r.textContent?.replace(/\s+/g, ' ').trim());
		expect(names).toEqual(['All workspaces', 'This workspace (ws)', 'other']);
		expect(within(list).getByRole('radio', { name: 'All workspaces' }).getAttribute('aria-checked')).toBe('true');
	});

	it('All workspaces asks the server with no workspace, so an unloaded one is searched', async () => {
		state.localHits = [{ id: 'local-1', score: 1 }];
		vi.mocked(api.search).mockResolvedValue({ results: [serverHit(1)], total: 1, limit: 20, offset: 0 } as never);
		const view = render(CommandPalette);
		await typeAndSettle(view, 'heron');
		expect(api.search).toHaveBeenCalled();
		const filters = vi.mocked(api.search).mock.calls.at(-1)![1] as { workspace?: string };
		expect(filters.workspace).toBeUndefined();
		expect(view.getByText('Server 1')).toBeTruthy();
	});

	it('a capped local list says so, and does not pass the cut length off as a total', async () => {
		state.localHits = Array.from({ length: 20 }, (_, i) => ({ id: `l${i}`, score: 20 - i }));
		const view = render(CommandPalette);
		// TASK-5099: the local path runs only for `in:here`.
		await typeAndSettle(view, 'in:here heron');
		expect(api.search).not.toHaveBeenCalled();
		expect(view.getByText(/Showing the first 20 matches/)).toBeTruthy();
	});

	it('an uncapped local list carries no coverage line', async () => {
		state.localHits = [{ id: 'l1', score: 1 }];
		const view = render(CommandPalette);
		await typeAndSettle(view, 'in:here heron');
		expect(view.queryByText(/Showing/)).toBeNull();
	});

	it('a server page says how much of the total it is', async () => {
		vi.mocked(api.search).mockResolvedValue({ results: [serverHit(1), serverHit(2)], total: 84, limit: 20, offset: 0 } as never);
		const view = render(CommandPalette);
		await typeAndSettle(view, 'heron');
		expect(view.getByText('Showing 2 of 84')).toBeTruthy();
	});
});
