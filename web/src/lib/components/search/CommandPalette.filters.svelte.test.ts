import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { render, fireEvent, cleanup, within } from '@testing-library/svelte';
import { tick } from 'svelte';

// TASK-5099: the query text is the palette's only filter state. The Filter
// panel writes tokens into the input, the summary line renders the parsed
// tokens, and the request carries what the tokens say. Observed at
// api.search, so a token that is shown but not sent (or sent but not shown)
// goes red here.

vi.mock('#lib/api/client.ts', () => ({ api: { search: vi.fn() } }));
vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: {
		current: { slug: 'alpha', name: 'Alpha', owner_username: 'alice' },
		workspaces: [
			{ slug: 'alpha', name: 'Alpha', owner_username: 'alice' },
			{ slug: 'beta', name: 'Beta', owner_username: 'bob' },
			{ slug: 'voi-wallet', name: 'Voi Wallet', owner_username: 'bob' },
			{ slug: 'voi-rewards', name: 'Voi Rewards', owner_username: 'bob' },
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
vi.mock('#lib/stores/ui.svelte.ts', () => ({
	uiStore: { searchOpen: true, isMobile: false, closeSearch: vi.fn() },
}));
vi.mock('#lib/stores/coveredPage.svelte.ts', () => ({ coveredPage: { enter: () => () => {} } }));

import { api } from '#lib/api/client.ts';
import { uiStore } from '#lib/stores/ui.svelte.ts';
import CommandPalette from './CommandPalette.svelte';

const hit = (id: string, ws: string, wsName: string, coll = 'tasks', status = 'open') => ({
	item: {
		id,
		slug: id,
		title: `Title ${id}`,
		collection_slug: coll,
		collection_name: coll === 'bugs' ? 'Bugs' : 'Tasks',
		fields: JSON.stringify({ status }),
		content: '',
		updated_at: '2026-10-01T00:00:00Z',
	},
	matched_in: 'title' as const,
	rank: 1,
	snippet: '',
	workspace: { slug: ws, name: wsName, owner_username: 'u' },
});

const faceted = {
	results: [hit('a1', 'alpha', 'Alpha'), hit('b1', 'beta', 'Beta', 'bugs', 'in_progress')],
	total: 2,
	limit: 20,
	offset: 0,
	facets: {
		workspaces: { alpha: 1, beta: 1 },
		collections: { tasks: 1, bugs: 1 },
		statuses: { open: 1, in_progress: 1 },
	},
};

function calls(): Array<[string, Record<string, unknown>]> {
	return vi.mocked(api.search).mock.calls as unknown as Array<[string, Record<string, unknown>]>;
}

async function typeAndSettle(view: ReturnType<typeof render>, text: string) {
	await fireEvent.input(view.getByRole('combobox'), { target: { value: text } });
	await vi.advanceTimersByTimeAsync(500);
}

async function openPanel(view: ReturnType<typeof render>) {
	await fireEvent.click(view.getByRole('button', { name: /^Filter\b/ }));
	await tick();
	return view.getByRole('dialog', { name: 'Filter results' });
}

describe('CommandPalette filters live in the query text (TASK-5099)', () => {
	beforeEach(() => {
		vi.useFakeTimers();
		vi.mocked(api.search).mockReset();
		vi.mocked(api.search).mockResolvedValue(faceted as never);
		vi.mocked(uiStore.closeSearch).mockReset();
	});
	afterEach(() => {
		cleanup();
		vi.useRealTimers();
	});

	it('a faceted response renders no filter chips and no scope row', async () => {
		const view = render(CommandPalette);
		await typeAndSettle(view, 'deploy');
		expect(view.container.querySelectorAll('.filter-chip')).toHaveLength(0);
		expect(view.queryByRole('group', { name: 'Search scope' })).toBeNull();
		expect(view.queryByRole('button', { name: /All workspaces/ })).toBeNull();
	});

	it('All workspaces is the default: no workspace is sent and the old preference is gone', async () => {
		const view = render(CommandPalette);
		await typeAndSettle(view, 'deploy');
		expect(calls().length).toBeGreaterThan(0);
		expect(calls().at(-1)![1].workspace).toBeUndefined();
		expect(localStorage.getItem('pad-search-all-workspaces')).toBeNull();
	});

	it('the Filter button opens the panel, with its state on the button', async () => {
		const view = render(CommandPalette);
		const btn = view.getByRole('button', { name: /^Filter\b/ });
		expect(btn.getAttribute('aria-haspopup')).toBe('dialog');
		expect(btn.getAttribute('aria-expanded')).toBe('false');
		const panel = await openPanel(view);
		expect(btn.getAttribute('aria-expanded')).toBe('true');
		expect(within(panel).getByRole('radiogroup', { name: 'Workspace' })).toBeTruthy();
		expect(within(panel).getByRole('radiogroup', { name: 'Type' })).toBeTruthy();
		expect(within(panel).getByRole('radiogroup', { name: 'Status' })).toBeTruthy();
	});

	it('Alt+F from the input opens the panel', async () => {
		const view = render(CommandPalette);
		await fireEvent.keyDown(view.getByRole('combobox'), { key: 'ƒ', code: 'KeyF', altKey: true });
		await tick();
		expect(view.getByRole('dialog', { name: 'Filter results' })).toBeTruthy();
	});

	// DESIGN 1.4: opening the panel puts focus on the selected option of the
	// first section (Workspace), by the button and by Alt+F alike.
	it('opening the panel by the button focuses the selected Workspace radio', async () => {
		const view = render(CommandPalette);
		const panel = await openPanel(view);
		await tick();
		const ws = within(panel).getByRole('radiogroup', { name: 'Workspace' });
		const selected = within(ws).getByRole('radio', { checked: true });
		expect(selected.textContent).toMatch(/All workspaces/);
		expect(document.activeElement).toBe(selected);
	});

	it('opening the panel by Alt+F focuses the selected Workspace radio, a picked one included', async () => {
		const view = render(CommandPalette);
		await typeAndSettle(view, 'deploy in:beta');
		await fireEvent.keyDown(view.getByRole('combobox'), { key: 'ƒ', code: 'KeyF', altKey: true });
		await tick();
		await tick();
		const panel = view.getByRole('dialog', { name: 'Filter results' });
		const ws = within(panel).getByRole('radiogroup', { name: 'Workspace' });
		const selected = within(ws).getByRole('radio', { checked: true });
		expect(selected.textContent).toMatch(/Beta/);
		expect(document.activeElement).toBe(selected);
	});

	it('status options read as labels, not raw values ("In-Progress" -> "In progress")', async () => {
		vi.mocked(api.search).mockResolvedValue({
			...faceted,
			results: [hit('a1', 'alpha', 'Alpha', 'tasks', 'In-Progress')],
			facets: { ...faceted.facets, statuses: { 'In-Progress': 1 } },
		} as never);
		const view = render(CommandPalette);
		await typeAndSettle(view, 'deploy');
		const panel = await openPanel(view);
		const status = within(panel).getByRole('radiogroup', { name: 'Status' });
		expect(within(status).getByRole('radio', { name: /^In progress/ })).toBeTruthy();
	});

	it('picking Beta writes in:beta into the input, and the next request carries workspace=beta', async () => {
		const view = render(CommandPalette);
		await typeAndSettle(view, 'deploy');
		const panel = await openPanel(view);
		const before = calls().length;
		await fireEvent.click(within(panel).getByRole('radio', { name: /^Beta/ }));
		await vi.advanceTimersByTimeAsync(500);
		expect((view.getByRole('combobox') as HTMLInputElement).value).toBe('deploy in:beta');
		expect(calls().length).toBeGreaterThan(before);
		const [q, f] = calls().at(-1)!;
		expect(q).toBe('deploy');
		expect(f.workspace).toBe('beta');
	});

	it('the summary line shows the filter, and its remover drops the token and the filter', async () => {
		const view = render(CommandPalette);
		await typeAndSettle(view, 'deploy in:beta status:open');
		expect(calls().at(-1)![1].workspace).toBe('beta');
		expect(calls().at(-1)![1].status).toBe('open');
		expect(view.getByRole('button', { name: 'Filter, 2 active' })).toBeTruthy();
		await fireEvent.click(view.getByRole('button', { name: 'Remove filter: workspace Beta' }));
		await vi.advanceTimersByTimeAsync(500);
		expect((view.getByRole('combobox') as HTMLInputElement).value).toBe('deploy status:open');
		const [q, f] = calls().at(-1)!;
		expect(q).toBe('deploy');
		expect(f.workspace).toBeUndefined();
		expect(f.status).toBe('open');
	});

	it('Clear removes every filter token and keeps the text', async () => {
		const view = render(CommandPalette);
		await typeAndSettle(view, 'deploy in:beta is:bugs status:open');
		await fireEvent.click(view.getByRole('button', { name: 'Clear' }));
		await vi.advanceTimersByTimeAsync(500);
		expect((view.getByRole('combobox') as HTMLInputElement).value).toBe('deploy');
		const f = calls().at(-1)![1];
		expect(f.workspace).toBeUndefined();
		expect(f.collection).toBeUndefined();
		expect(f.status).toBeUndefined();
	});

	it('Esc in the panel closes only the panel and returns focus to the Filter button', async () => {
		const view = render(CommandPalette);
		const panel = await openPanel(view);
		const radio = within(panel).getAllByRole('radio')[0];
		await fireEvent.keyDown(radio, { key: 'Escape' });
		await tick();
		await tick();
		expect(view.queryByRole('dialog', { name: 'Filter results' })).toBeNull();
		expect(uiStore.closeSearch).not.toHaveBeenCalled();
		expect(document.activeElement).toBe(view.getByRole('button', { name: /^Filter\b/ }));
		// A second Esc closes the palette.
		await fireEvent.keyDown(view.getByRole('combobox'), { key: 'Escape' });
		expect(uiStore.closeSearch).toHaveBeenCalled();
	});

	it('an unknown in: sends no workspace, is not searched as text, and shows the warning', async () => {
		const view = render(CommandPalette);
		await typeAndSettle(view, 'deploy in:nope');
		const [q, f] = calls().at(-1)!;
		expect(q).toBe('deploy');
		expect(f.workspace).toBeUndefined();
		const summary = view.getByRole('group', { name: 'Active filters' });
		expect(within(summary).getByText(/in:nope — no such workspace/)).toBeTruthy();
	});

	it('an ambiguous in: names its candidates and sends no workspace', async () => {
		const view = render(CommandPalette);
		await typeAndSettle(view, 'deploy in:voi');
		expect(calls().at(-1)![1].workspace).toBeUndefined();
		const summary = view.getByRole('group', { name: 'Active filters' });
		expect(within(summary).getByText(/in:voi — matches voi-wallet, voi-rewards/)).toBeTruthy();
	});

	it('a repeated token shows the earlier one as replaced and sends the last', async () => {
		const view = render(CommandPalette);
		await typeAndSettle(view, 'deploy status:open status:done');
		expect(calls().at(-1)![1].status).toBe('done');
		const struck = view.container.querySelector('.summary s');
		expect(struck?.textContent).toBe('status:open');
	});

	it('a filter-only query sends nothing and says what to do', async () => {
		const view = render(CommandPalette);
		await typeAndSettle(view, 'in:beta status:open');
		expect(calls()).toHaveLength(0);
		expect(view.container.querySelector('.no-results')?.textContent?.trim()).toBe('Type to search in Beta, status Open');
	});

	it('picking a status writes status: and the list keeps its other values once applied (sticky lists)', async () => {
		const view = render(CommandPalette);
		await typeAndSettle(view, 'deploy');
		// The filtered response counts only the applied status.
		vi.mocked(api.search).mockResolvedValue({ ...faceted, facets: { collections: { tasks: 1 }, statuses: { open: 1 } } } as never);
		let panel = await openPanel(view);
		await fireEvent.click(within(panel).getByRole('radio', { name: /^Open/ }));
		await vi.advanceTimersByTimeAsync(500);
		expect((view.getByRole('combobox') as HTMLInputElement).value).toBe('deploy status:open');
		expect(calls().at(-1)![1].status).toBe('open');
		panel = view.getByRole('dialog', { name: 'Filter results' });
		const status = within(panel).getByRole('radiogroup', { name: 'Status' });
		expect(within(status).getByRole('radio', { name: /^In progress/ })).toBeTruthy();
		expect(within(status).getByRole('radio', { name: /^Open/ }).getAttribute('aria-checked')).toBe('true');
	});

	// Stored statuses keep their own form and the server compares exactly,
	// so the palette sends the stored value, never a normalised one.
	const hyphenated = {
		...faceted,
		results: [hit('a1', 'alpha', 'Alpha'), hit('b1', 'beta', 'Beta', 'bugs', 'in-progress')],
		facets: { ...faceted.facets, statuses: { open: 1, 'in-progress': 1 } },
	};

	it('picking an in-progress facet writes status:in-progress and sends status=in-progress', async () => {
		vi.mocked(api.search).mockResolvedValue(hyphenated as never);
		const view = render(CommandPalette);
		await typeAndSettle(view, 'deploy');
		const panel = await openPanel(view);
		await fireEvent.click(within(panel).getByRole('radio', { name: /^In progress/ }));
		await vi.advanceTimersByTimeAsync(500);
		expect((view.getByRole('combobox') as HTMLInputElement).value).toBe('deploy status:in-progress');
		expect(calls().at(-1)![1].status).toBe('in-progress');
		const status = within(view.getByRole('dialog', { name: 'Filter results' })).getByRole('radiogroup', { name: 'Status' });
		expect(within(status).getByRole('radio', { name: /^In progress/ }).getAttribute('aria-checked')).toBe('true');
	});

	it('typed status:In-Progress sends the known stored in-progress, and the panel shows it selected', async () => {
		vi.mocked(api.search).mockResolvedValue(hyphenated as never);
		const view = render(CommandPalette);
		await typeAndSettle(view, 'deploy');
		await typeAndSettle(view, 'deploy status:In-Progress');
		expect(calls().at(-1)![1].status).toBe('in-progress');
		const summary = view.getByRole('group', { name: 'Active filters' });
		expect(within(summary).getByRole('button', { name: 'Remove filter: status In progress' })).toBeTruthy();
		const panel = await openPanel(view);
		const status = within(panel).getByRole('radiogroup', { name: 'Status' });
		const checked = within(status).getAllByRole('radio').filter((r) => r.getAttribute('aria-checked') === 'true');
		expect(checked).toHaveLength(1);
		expect(checked[0].textContent).toMatch(/In progress/);
	});

	it('a typed status with no facets known is sent as typed', async () => {
		vi.mocked(api.search).mockResolvedValue({ results: [], total: 0, limit: 20, offset: 0 } as never);
		const view = render(CommandPalette);
		await typeAndSettle(view, 'deploy status:open');
		expect(calls().at(-1)![1].status).toBe('open');
	});

	it('the row label names the workspace and type, and drops the workspace once in: is applied', async () => {
		const view = render(CommandPalette);
		await typeAndSettle(view, 'deploy');
		const first = view.getAllByRole('option')[0];
		expect(first.querySelector('.result-where')?.textContent).toBe('Alpha · Tasks');
		await typeAndSettle(view, 'deploy in:alpha');
		const again = view.getAllByRole('option')[0];
		expect(again.querySelector('.result-where')?.textContent).toBe('Tasks');
	});

	it('no results with filters offers to widen', async () => {
		vi.mocked(api.search).mockResolvedValue({ results: [], total: 0, limit: 20, offset: 0 } as never);
		const view = render(CommandPalette);
		await typeAndSettle(view, 'login in:beta status:open');
		expect(view.getByText(/No results for "login" in Beta, status Open/)).toBeTruthy();
		await fireEvent.click(view.getByRole('button', { name: 'Search all workspaces' }));
		await vi.advanceTimersByTimeAsync(500);
		expect((view.getByRole('combobox') as HTMLInputElement).value).toBe('login status:open');
		expect(calls().at(-1)![1].workspace).toBeUndefined();
	});

	it('the live region says the count and the scope', async () => {
		const view = render(CommandPalette);
		await typeAndSettle(view, 'deploy in:beta status:open');
		const live = view.container.querySelector('[aria-live="polite"]');
		expect(live?.textContent).toBe('2 results, filtered to Beta, status Open');
	});
});

// TASK-5111: "Not done" in the Status section toggles the `is:open` token,
// which sends non_terminal. It is a checkbox beside the status radios, not
// one of them: is:open and status: combine by AND.
describe('CommandPalette "Not done" filter (TASK-5111)', () => {
	beforeEach(() => {
		vi.useFakeTimers();
		vi.mocked(api.search).mockReset();
		vi.mocked(api.search).mockResolvedValue(faceted as never);
	});
	afterEach(() => {
		cleanup();
		vi.useRealTimers();
	});

	const input = (view: ReturnType<typeof render>) => view.getByRole('combobox') as HTMLInputElement;

	it('clicking Not done writes is:open and sends nonTerminal; a second click removes both', async () => {
		const view = render(CommandPalette);
		await typeAndSettle(view, 'deploy');
		expect(calls().at(-1)![1].nonTerminal).toBeUndefined();
		let panel = await openPanel(view);
		const box = within(panel).getByRole('checkbox', { name: /^Not done/ });
		expect(box.getAttribute('aria-checked')).toBe('false');
		await fireEvent.click(box);
		await vi.advanceTimersByTimeAsync(500);
		expect(input(view).value).toBe('deploy is:open');
		const [q, f] = calls().at(-1)!;
		expect(q).toBe('deploy');
		expect(f.nonTerminal).toBe(true);
		panel = view.getByRole('dialog', { name: 'Filter results' });
		const again = within(panel).getByRole('checkbox', { name: /^Not done/ });
		expect(again.getAttribute('aria-checked')).toBe('true');
		await fireEvent.click(again);
		await vi.advanceTimersByTimeAsync(500);
		expect(input(view).value).toBe('deploy');
		expect(calls().at(-1)![1].nonTerminal).toBeUndefined();
	});

	// A checked box draws a tick, so it does not read as a third radio style.
	it('checked draws a check mark; unchecked draws none', async () => {
		const view = render(CommandPalette);
		await typeAndSettle(view, 'deploy');
		let panel = await openPanel(view);
		let box = within(panel).getByRole('checkbox', { name: /^Not done/ });
		expect(box.querySelector('.fp-check .fp-tick')).toBeNull();
		await fireEvent.click(box);
		await vi.advanceTimersByTimeAsync(500);
		panel = view.getByRole('dialog', { name: 'Filter results' });
		box = within(panel).getByRole('checkbox', { name: /^Not done/ });
		expect(box.getAttribute('aria-checked')).toBe('true');
		const tick = box.querySelector('.fp-check svg.fp-tick');
		expect(tick).not.toBeNull();
		expect(tick!.getAttribute('aria-hidden')).toBe('true');
	});

	it('Not done and a status combine: picking a status keeps is:open', async () => {
		const view = render(CommandPalette);
		await typeAndSettle(view, 'deploy is:open');
		const panel = await openPanel(view);
		await fireEvent.click(within(panel).getByRole('radio', { name: /^Open/ }));
		await vi.advanceTimersByTimeAsync(500);
		expect(input(view).value).toBe('deploy is:open status:open');
		const f = calls().at(-1)![1];
		expect(f.nonTerminal).toBe(true);
		expect(f.status).toBe('open');
		const status = within(view.getByRole('dialog', { name: 'Filter results' })).getByRole('radiogroup', { name: 'Status' });
		expect(within(status).queryByRole('checkbox')).toBeNull();
	});

	it('the summary shows Not done, counts it, and its remover drops the token', async () => {
		const view = render(CommandPalette);
		await typeAndSettle(view, 'deploy is:open status:open');
		expect(view.getByRole('button', { name: 'Filter, 2 active' })).toBeTruthy();
		const summary = view.getByRole('group', { name: 'Active filters' });
		expect(within(summary).getByText('Not done')).toBeTruthy();
		await fireEvent.click(within(summary).getByRole('button', { name: 'Remove filter: not done' }));
		await vi.advanceTimersByTimeAsync(500);
		expect(input(view).value).toBe('deploy status:open');
		const f = calls().at(-1)![1];
		expect(f.nonTerminal).toBeUndefined();
		expect(f.status).toBe('open');
	});

	it('Clear removes is:open', async () => {
		const view = render(CommandPalette);
		await typeAndSettle(view, 'deploy is:open in:beta');
		await fireEvent.click(view.getByRole('button', { name: 'Clear' }));
		await vi.advanceTimersByTimeAsync(500);
		expect(input(view).value).toBe('deploy');
		expect(calls().at(-1)![1].nonTerminal).toBeUndefined();
	});

	it('the scope phrase names it', async () => {
		vi.mocked(api.search).mockResolvedValue({ results: [], total: 0, limit: 20, offset: 0 } as never);
		const view = render(CommandPalette);
		await typeAndSettle(view, 'login is:open');
		expect(view.getByText(/No results for "login", not done\./)).toBeTruthy();
	});
});
