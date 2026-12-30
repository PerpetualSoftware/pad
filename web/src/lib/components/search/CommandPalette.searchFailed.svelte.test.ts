import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { render, fireEvent, cleanup, within } from '@testing-library/svelte';

// TASK-3587: a server search that fails is not "No results". The palette
// used to clear its results on a failure, so the empty branch said
// "No results for …" and a network blip read as lost data.

const state = vi.hoisted(() => ({ ready: true, localHits: [] as { id: string; score: number }[] }));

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
	workspaceStore: { current: { slug: 'ws', owner_username: 'u' }, workspaces: [] },
}));
vi.mock('#lib/stores/collections.svelte.ts', () => ({ collectionStore: { collections: [], collectionsAreFreshFor: () => true } }));
vi.mock('#lib/stores/localIndex.svelte.ts', () => ({
	localIndex: {
		bootstrapStateFor: () => (state.ready ? 'ready' : 'loading'),
		findByIdOrSlug: (_ws: string, id: string) =>
			id === 'local-1'
				? { id: 'local-1', slug: 'pelican-plan', title: 'Pelican plan', collection_slug: 'docs', fields: '{}', updated_at: '2026-10-01T00:00:00Z' }
				: id === 'local-wip'
					? { id: 'local-wip', slug: 'pelican-wip', title: 'Pelican wip', collection_slug: 'tasks', fields: '{"status":"in-progress"}', updated_at: '2026-10-02T00:00:00Z' }
					: id === 'local-open'
						? { id: 'local-open', slug: 'pelican-open', title: 'Pelican open', collection_slug: 'tasks', fields: '{"status":"open"}', updated_at: '2026-10-03T00:00:00Z' }
						: null,
	},
}));
vi.mock('#lib/stores/localSearch.svelte.ts', async (importOriginal) => {
	const real = await importOriginal<typeof import('#lib/stores/localSearch.svelte.ts')>();
	return { ...real, localSearch: { ...real.localSearch, search: () => state.localHits, epoch: () => 0 } };
});
vi.mock('#lib/stores/ui.svelte.ts', () => ({
	uiStore: { searchOpen: true, isMobile: false, closeSearch: vi.fn() },
}));
vi.mock('#lib/stores/coveredPage.svelte.ts', () => ({ coveredPage: { enter: () => () => {} } }));

import { goto } from '$app/navigation';
import { api, networkUnreachableError, PadApiError } from '#lib/api/client.ts';
import CommandPalette from './CommandPalette.svelte';

const hit = {
	item: { id: 'srv-1', slug: 'pelican-notes', title: 'Pelican notes', collection_slug: 'docs', workspace_slug: 'ws', fields: '{}', content: '', updated_at: '2026-10-01T00:00:00Z' },
	rank: 1,
	snippet: 'about pelicans',
};

async function typeAndSettle(text: string) {
	const view = render(CommandPalette);
	const input = view.getByRole('combobox') as HTMLInputElement;
	await fireEvent.input(input, { target: { value: text } });
	await vi.advanceTimersByTimeAsync(500);
	return view;
}

describe('CommandPalette: a failed search is not "No results" (TASK-3587)', () => {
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

	it('server search fails: an error with Retry, not "No results"; Retry runs it again', async () => {
		state.ready = false; // cold index: the server is the only source
		vi.mocked(api.search).mockRejectedValueOnce(new Error('network'));
		const view = await typeAndSettle('pelican');
		expect(view.getByRole('alert').textContent).toContain("Search couldn't finish");
		expect(view.queryByText(/No results for/)).toBeNull();

		vi.mocked(api.search).mockResolvedValueOnce({ results: [hit], total: 1, limit: 20, offset: 0 } as never);
		await fireEvent.click(view.getByRole('button', { name: 'Retry' }));
		await vi.advanceTimersByTimeAsync(500);
		expect(vi.mocked(api.search).mock.calls.length).toBe(2);
		expect(view.queryByRole('alert')).toBeNull();
		expect(view.getByText('Pelican notes')).toBeTruthy();
	});

	it('control: a search that answers empty still says "No results"', async () => {
		state.ready = false;
		vi.mocked(api.search).mockResolvedValueOnce({ results: [], total: 0, limit: 20, offset: 0 } as never);
		const view = await typeAndSettle('pelican');
		expect(view.getByText(/No results for "pelican"/)).toBeTruthy();
		expect(view.queryByRole('alert')).toBeNull();
	});

	// TASK-5099: All workspaces is the default, so the local path (and its
	// content supplement) runs only for a query scoped to the current
	// workspace; `in:here` keeps these on the path they were written for.
	it('content search fails beside local results: they stay, and a quiet line says content was not searched', async () => {
		state.localHits = [{ id: 'local-1', score: 1 }];
		vi.mocked(api.search).mockRejectedValueOnce(new Error('network'));
		const view = await typeAndSettle('in:here pelican');
		expect(view.getByText('Pelican plan')).toBeTruthy();
		expect(view.getByText(/Couldn't search item content/)).toBeTruthy();
		expect(view.queryByText(/No results for/)).toBeNull();
	});

	it('content search fails with no local hits: not "No results", and Retry is offered', async () => {
		vi.mocked(api.search).mockRejectedValueOnce(new Error('network'));
		const view = await typeAndSettle('in:here pelican');
		expect(view.getByRole('alert').textContent).toContain("item content couldn't be searched");
		expect(view.queryByText(/^No results for/)).toBeNull();
		expect(view.getByRole('button', { name: 'Retry' })).toBeTruthy();
	});

	it('load more fails: the results shown stay, and a quiet line says more could not load', async () => {
		state.ready = false;
		vi.mocked(api.search).mockResolvedValueOnce({ results: [hit], total: 40, limit: 20, offset: 0 } as never);
		const view = await typeAndSettle('pelican');
		vi.mocked(api.search).mockRejectedValueOnce(new Error('network'));
		await fireEvent.click(view.getByRole('button', { name: /Load more/ }));
		await vi.advanceTimersByTimeAsync(50);
		expect(view.getByText('Pelican notes')).toBeTruthy();
		expect(view.getByText(/Couldn't load more results/)).toBeTruthy();
	});

	// TASK-5099: All workspaces asks the server; when it cannot answer and a
	// workspace's index is loaded, the loaded workspaces are searched locally
	// under an Offline banner, with Retry, instead of an error.
	it('server search fails with a loaded index: local matches under an Offline banner; Retry asks the server again', async () => {
		state.localHits = [{ id: 'local-1', score: 1 }];
		vi.mocked(api.search).mockRejectedValueOnce(networkUnreachableError(true));
		const view = await typeAndSettle('pelican');
		const banner = view.getByRole('status', { name: 'Offline' });
		expect(banner.textContent).toContain('Offline — showing matches from 1 loaded workspace');
		expect(view.getByText('Pelican plan')).toBeTruthy();
		expect(view.queryByText(/Search couldn't finish/)).toBeNull();
		expect(view.queryByText(/No results for/)).toBeNull();

		vi.mocked(api.search).mockResolvedValueOnce({ results: [hit], total: 1, limit: 20, offset: 0 } as never);
		await fireEvent.click(within(banner).getByRole('button', { name: 'Retry' }));
		await vi.advanceTimersByTimeAsync(500);
		expect(vi.mocked(api.search).mock.calls.length).toBe(2);
		expect(view.queryByRole('status', { name: 'Offline' })).toBeNull();
		expect(view.getByText('Pelican notes')).toBeTruthy();
	});

	// Only an unreachable server takes the Offline fallback. A server that
	// answered with an error (a 403 token_workspace_pinned, a 500) keeps the
	// TASK-3587 error state: local rows would hide a real refusal.
	for (const [label, err] of [
		['403 token_workspace_pinned', () => new PadApiError({ code: 'token_workspace_pinned', message: 'pinned' })],
		['500 internal_error', () => new PadApiError({ code: 'internal_error', message: 'boom' })],
	] as const) {
		it(`a ${label} with a loaded index: the error state, no Offline banner, no local rows`, async () => {
			state.localHits = [{ id: 'local-1', score: 1 }];
			vi.mocked(api.search).mockRejectedValueOnce(err());
			const view = await typeAndSettle('pelican');
			expect(view.getByRole('alert').textContent).toContain("Search couldn't finish");
			expect(view.queryByRole('status', { name: 'Offline' })).toBeNull();
			expect(view.queryByText('Pelican plan')).toBeNull();
		});
	}

	// TASK-3599 (retro of #2063): a page that fails after the query moved on
	// belongs to the old query; the new one must not say more could not load.
	it('load more fails after the query changed: the new query shows no stale failure', async () => {
		state.ready = false;
		vi.mocked(api.search).mockResolvedValueOnce({ results: [hit], total: 40, limit: 20, offset: 0 } as never);
		const view = await typeAndSettle('pelican');
		let reject!: (e: Error) => void;
		vi.mocked(api.search).mockImplementationOnce(() => new Promise((_, r) => (reject = r)) as never);
		await fireEvent.click(view.getByRole('button', { name: /Load more/ }));
		vi.mocked(api.search).mockResolvedValueOnce({ results: [hit], total: 40, limit: 20, offset: 0 } as never);
		await fireEvent.input(view.getByRole('combobox'), { target: { value: 'heron' } });
		await vi.advanceTimersByTimeAsync(500);
		reject(new Error('network'));
		await vi.advanceTimersByTimeAsync(50);
		expect(view.queryByText(/Couldn't load more results/)).toBeNull();
	});
});

describe('CommandPalette comment matches', () => {
	beforeEach(() => {
		vi.useFakeTimers();
		vi.mocked(api.search).mockReset();
		state.localHits = [];
	});
	afterEach(() => {
		cleanup();
		vi.useRealTimers();
	});

	for (const ready of [false, true]) {
		const index = ready ? 'ready' : 'cold';
		// TASK-5099: the local path runs only for `in:here` now.
		const q = ready ? 'in:here pelican' : 'pelican';

		it(`shows the comment marker beside the snippet with a ${index} local index`, async () => {
			state.ready = ready;
			vi.mocked(api.search).mockResolvedValueOnce({ results: [{ ...hit, matched_in: 'comment', comment_id: 'comment-one' }], total: 1, limit: 20, offset: 0 } as never);
			const view = await typeAndSettle(q);
			// The marker is in the snippet line of the matched result, after the text.
			const line = view.getByText('about pelicans').closest('.result-snippet') as HTMLElement;
			expect(line).toBeTruthy();
			const marker = within(line).getByTestId('match-marker');
			expect(marker.textContent).toContain('in comment');
			expect(line.textContent).toMatch(/about pelicans.*in comment/);
			expect(view.getAllByTestId('match-marker')).toHaveLength(1);
			// It is part of the option, so a screen reader hears it with the result.
			expect(marker.closest('[role="option"]')?.textContent).toContain('Pelican notes');
		});

		it(`opens a comment match at its comment with a ${index} local index`, async () => {
			state.ready = ready;
			vi.mocked(goto).mockClear();
			vi.mocked(api.search).mockResolvedValueOnce({ results: [{ ...hit, matched_in: 'comment', comment_id: 'comment-one' }], total: 1, limit: 20, offset: 0 } as never);
			const view = await typeAndSettle(q);
			await fireEvent.click(view.getByText('Pelican notes').closest('[role="option"]') as HTMLElement);
			expect(vi.mocked(goto).mock.calls).toEqual([['/u/ws/docs/pelican-notes?comment=comment-one']]);
		});

		for (const [matched_in, entry_id] of [
			['note', 'note-one'],
			['decision', 'decision-one'],
		] as const) {
			it(`shows the ${matched_in} marker beside the snippet with a ${index} local index`, async () => {
				state.ready = ready;
				vi.mocked(api.search).mockResolvedValueOnce({ results: [{ ...hit, matched_in, entry_id }], total: 1, limit: 20, offset: 0 } as never);
				const view = await typeAndSettle(q);
				const line = view.getByText('about pelicans').closest('.result-snippet') as HTMLElement;
				expect(line).toBeTruthy();
				expect(within(line).getByTestId('match-marker').textContent).toContain(`in ${matched_in}`);
				expect(line.textContent).toMatch(new RegExp(`about pelicans.*in ${matched_in}`));
				expect(view.getAllByTestId('match-marker')).toHaveLength(1);
			});
		}

		it(`marks no other match source with a ${index} local index`, async () => {
			state.ready = ready;
			const results = (['title', 'tags', 'ref'] as const).map((matched_in, i) => ({
				...hit,
				item: { ...hit.item, id: `srv-${matched_in}`, slug: `s-${i}`, title: `Hit ${matched_in}` },
				snippet: `snippet for ${matched_in}`,
				matched_in,
			}));
			vi.mocked(api.search).mockResolvedValueOnce({ results, total: 3, limit: 20, offset: 0 } as never);
			const view = await typeAndSettle(q);
			expect(view.getByText('snippet for tags')).toBeTruthy();
			expect(view.queryByTestId('match-marker')).toBeNull();
		});

		it(`shows no marker on a body match with a ${index} local index`, async () => {
			state.ready = ready;
			vi.mocked(api.search).mockResolvedValueOnce({ results: [{ ...hit, matched_in: 'content' }], total: 1, limit: 20, offset: 0 } as never);
			const view = await typeAndSettle(q);
			expect(view.getByText('about pelicans')).toBeTruthy();
			expect(view.queryByTestId('match-marker')).toBeNull();
			expect(view.queryByText(/in comment/)).toBeNull();
		});
	}

	it('a row from the local index sits beside a comment match and carries no marker', async () => {
		state.ready = true;
		state.localHits = [{ id: 'local-1', score: 5 }];
		vi.mocked(api.search).mockResolvedValueOnce({ results: [{ ...hit, matched_in: 'comment', comment_id: 'comment-one' }], total: 1, limit: 20, offset: 0 } as never);
		const view = await typeAndSettle('in:here pelican');
		const local = view.getByText('Pelican plan').closest('[role="option"]') as HTMLElement;
		expect(within(local).queryByTestId('match-marker')).toBeNull();
		const server = view.getByText('Pelican notes').closest('[role="option"]') as HTMLElement;
		expect(within(server).getByTestId('match-marker').textContent).toContain('in comment');
		expect(view.getAllByTestId('match-marker')).toHaveLength(1);
	});
});

describe('CommandPalette local status filter matches the stored value', () => {
	beforeEach(() => {
		vi.useFakeTimers();
		vi.mocked(api.search).mockReset();
		vi.mocked(api.search).mockResolvedValue({ results: [], total: 0, limit: 20, offset: 0 } as never);
		state.ready = true;
		state.localHits = [
			{ id: 'local-wip', score: 2 },
			{ id: 'local-open', score: 1 },
		];
	});
	afterEach(() => {
		cleanup();
		vi.useRealTimers();
	});

	for (const typed of ['in-progress', 'In-Progress']) {
		it(`in:here status:${typed} finds the local in-progress row and not the open one`, async () => {
			const view = await typeAndSettle(`in:here pelican status:${typed}`);
			expect(view.getByText('Pelican wip')).toBeTruthy();
			expect(view.queryByText('Pelican open')).toBeNull();
		});
	}
});
