import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { render, fireEvent, cleanup, within } from '@testing-library/svelte';

// TASK-5110: the recently viewed list is synced with the server, so an answer
// can land while the palette is open. The palette reads one snapshot taken on
// open, and what Enter opens never changes under the user. The stores here are
// the real ones; only the API is a stand-in.

const api = vi.hoisted(() => ({
	search: vi.fn(),
	auth: { session: vi.fn() },
	recentItems: { list: vi.fn(), record: vi.fn(), clear: vi.fn() },
}));
vi.mock('#lib/api/client.ts', () => ({ api, isNetworkUnreachable: () => false }));
vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: {
		current: { slug: 'alpha', name: 'Alpha', owner_username: 'alice' },
		workspaces: [
			{ slug: 'alpha', name: 'Alpha', owner_username: 'alice' },
			{ slug: 'beta', name: 'Beta', owner_username: 'bob' },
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
vi.mock('#lib/stores/coveredPage.svelte.ts', () => ({ coveredPage: { enter: () => () => {} } }));

import { goto } from '$app/navigation';
import { authStore } from '#lib/stores/auth.svelte.ts';
import { recentItems, recentItemsKey } from '#lib/stores/recentItems.svelte.ts';
import { toastStore } from '#lib/stores/toast.svelte.ts';
import { uiStore } from '#lib/stores/ui.svelte.ts';
import CommandPalette from './CommandPalette.svelte';

const OWNERS: Record<string, string> = { alpha: 'alice', beta: 'bob' };

function serverRow(item_id: string, ws: string, num: number, age_ms: number) {
	return {
		item_id,
		ref: `TASK-${num}`,
		title: `Item ${item_id}`,
		collection_slug: 'tasks',
		collection_name: 'Tasks',
		icon: '',
		workspace: { slug: ws, name: ws, owner_username: OWNERS[ws] },
		age_ms,
	};
}

/** Two direct hits for 260, alpha first in the server's order. */
const hits = ['alpha', 'beta'].map((ws) => ({
	item: {
		id: `${ws}-260`,
		slug: `${ws}-260`,
		title: `Item ${ws}-260`,
		collection_slug: 'tasks',
		collection_name: 'Tasks',
		collection_prefix: 'TASK',
		item_number: 260,
		fields: '{}',
		content: '',
		updated_at: '2026-10-01T00:00:00Z',
	},
	matched_in: 'ref',
	rank: 1,
	snippet: '',
	workspace: { slug: ws, name: ws, owner_username: OWNERS[ws] },
}));

let userNo = 0;
async function signIn(id: string) {
	api.auth.session.mockResolvedValue({ authenticated: true, recent_items_sync: true, user: { id } });
	await authStore.load();
	return id;
}

/** Stores a synced list for `userId`, as an earlier visit would have left it. */
function seed(userId: string, items: Array<[string, string, number]>) {
	localStorage.setItem(
		recentItemsKey(userId),
		JSON.stringify({
			items: items.map(([item_id, ws, num], i) => ({
				ws,
				owner_username: OWNERS[ws],
				ws_name: ws,
				item_id,
				ref: `TASK-${num}`,
				title: `Item ${item_id}`,
				collection_slug: 'tasks',
				collection_name: 'Tasks',
				icon: '',
				viewed_at: Date.now() - 60_000 - i,
				synced_at: Date.now() - 60_000,
			})),
			writes: {},
		}),
	);
}

function hold(fn: typeof api.search) {
	let resolve!: (v?: unknown) => void;
	let reject!: (e: unknown) => void;
	fn.mockImplementationOnce(() => new Promise((res, rej) => ((resolve = res), (reject = rej))));
	return { resolve: (v?: unknown) => resolve(v), reject: (e: unknown) => reject(e) };
}

const tick = (ms = 0) => vi.advanceTimersByTimeAsync(ms);

type View = ReturnType<typeof render>;
const viewedTitles = (view: View) => {
	const list = view.queryByRole('listbox', { name: 'Recently viewed' });
	return list ? [...list.querySelectorAll('.result-title')].map((e) => e.textContent) : [];
};
const viewedClear = (view: View) => {
	const header = view.getByText('Recently viewed').closest<HTMLElement>('.recent-header')!;
	return within(header).getByRole('button', { name: 'Clear recently viewed' });
};
const press = (view: View, key: string) => fireEvent.keyDown(view.getByRole('combobox'), { key });
const type = (view: View, value: string) => fireEvent.input(view.getByRole('combobox'), { target: { value } });
const reopen = async () => {
	uiStore.closeSearch();
	await tick();
	uiStore.openSearch();
	await tick();
};

describe('CommandPalette recently viewed (TASK-5110)', () => {
	let user: string;

	beforeEach(async () => {
		vi.useFakeTimers();
		localStorage.clear();
		vi.mocked(goto).mockReset();
		api.search.mockReset().mockResolvedValue({ results: hits, total: 2, limit: 20, offset: 0 });
		api.recentItems.list.mockReset().mockResolvedValue({ items: [] });
		api.recentItems.record.mockReset().mockResolvedValue({ items: [] });
		api.recentItems.clear.mockReset().mockResolvedValue(undefined);
		// A new user for each test: the store drops everything on the change.
		user = await signIn(`user-${++userNo}`);
		seed(user, [['one', 'alpha', 1], ['two', 'beta', 2]]);
		uiStore.openSearch();
	});
	afterEach(() => {
		cleanup();
		uiStore.closeSearch();
		vi.useRealTimers();
	});

	it('records and lists recently viewed items with item history off', async () => {
		api.auth.session.mockResolvedValue({ authenticated: true, item_history_available: true, user: { id: user, item_history: false } });
		await authStore.load();
		recentItems.recordView({ ws: 'alpha', owner_username: 'alice', ws_name: 'Alpha', item_id: 'three',
			ref: 'TASK-3', title: 'Item three', collection_slug: 'tasks', collection_name: 'Tasks', icon: '' });
		expect(viewedTitles(render(CommandPalette))).toEqual(['Item three', 'Item one', 'Item two']);
	});

	it('keeps search text out of storage until admin membership is known', async () => {
		api.auth.session.mockResolvedValue({ authenticated: true, user: { id: user, role: 'admin' } });
		await authStore.load();
		const view = render(CommandPalette);
		await type(view, '260');
		await tick(500);
		await press(view, 'Enter');
		expect(goto).toHaveBeenCalled();
		expect(localStorage.getItem('pad-recent-searches')).toBeNull();
	});

	it('opening shows the stored list at once and asks the server once', async () => {
		const held = hold(api.recentItems.list);
		const view = render(CommandPalette);
		expect(viewedTitles(view)).toEqual(['Item one', 'Item two']);
		await tick();
		expect(api.recentItems.list).toHaveBeenCalledTimes(1);
		held.resolve({ items: [serverRow('other-device', 'beta', 9, 10)] });
		await tick();
		expect(viewedTitles(view)).toEqual(['Item other-device']);
		expect(api.recentItems.list).toHaveBeenCalledTimes(1);
	});

	it('a closed palette asks nothing', async () => {
		uiStore.closeSearch();
		render(CommandPalette);
		await tick(60_000);
		expect(api.recentItems.list).not.toHaveBeenCalled();
	});

	it('an answer while a row is arrowed changes neither the rows nor what Enter opens', async () => {
		const held = hold(api.recentItems.list);
		const view = render(CommandPalette);
		await press(view, 'ArrowDown');
		held.resolve({ items: [serverRow('other-device', 'beta', 9, 10)] });
		await tick();
		expect(viewedTitles(view)).toEqual(['Item one', 'Item two']);
		await press(view, 'Enter');
		expect(goto).toHaveBeenCalledWith('/alice/alpha/tasks/TASK-1');
		// The answer was kept, and shows at the next open.
		uiStore.openSearch();
		await tick();
		expect(viewedTitles(view)).toEqual(['Item other-device']);
	});

	it('an answer while a number is typed changes neither the order nor what Enter opens', async () => {
		const held = hold(api.recentItems.list);
		const view = render(CommandPalette);
		await type(view, '260');
		await tick(500);
		const order = () => [...view.container.querySelectorAll('.num-row .num-ws')].map((e) => e.textContent);
		const ages = () => [...view.container.querySelectorAll('.num-touch')].map((e) => e.textContent);
		const [orderBefore, agesBefore] = [order(), ages()];
		expect(orderBefore).toEqual(['alpha', 'beta']);
		// By this answer, beta's 260 was just viewed on another device.
		held.resolve({ items: [serverRow('beta-260', 'beta', 260, 10)] });
		await tick();
		expect(recentItems.viewedAt('beta-260')).not.toBeNull();
		expect(order()).toEqual(orderBefore);
		expect(ages()).toEqual(agesBefore);
		await press(view, 'Enter');
		expect(goto).toHaveBeenCalledWith('/alice/alpha/tasks/TASK-260');
	});

	it('the fresh lookup on Enter ranks by the snapshot too', async () => {
		const held = hold(api.recentItems.list);
		const view = render(CommandPalette);
		await type(view, '260');
		held.resolve({ items: [serverRow('beta-260', 'beta', 260, 10)] });
		await tick();
		// Still inside the search debounce: Enter looks the number up itself.
		await press(view, 'Enter');
		await tick();
		expect(goto).toHaveBeenCalledWith('/alice/alpha/tasks/TASK-260');
	});

	it('at the next open the synced view ranks the number', async () => {
		api.recentItems.list.mockResolvedValue({ items: [serverRow('beta-260', 'beta', 260, 10)] });
		const view = render(CommandPalette);
		await type(view, '2');
		await tick();
		await reopen();
		await type(view, '260');
		await tick(500);
		await press(view, 'Enter');
		expect(goto).toHaveBeenCalledWith('/bob/beta/tasks/TASK-260');
	});

	it('a view or write recorded while it is open waits for the next open', async () => {
		const view = render(CommandPalette);
		await tick();
		recentItems.recordView({
			ws: 'beta', owner_username: 'bob', ws_name: 'beta', item_id: 'beta-260', ref: 'TASK-260',
			title: 'Item beta-260', collection_slug: 'tasks', collection_name: 'Tasks', icon: '',
		});
		recentItems.recordWrite('beta');
		// The upload that follows answers with the list too, and changes nothing.
		api.recentItems.record.mockResolvedValue({ items: [serverRow('beta-260', 'beta', 260, 10)] });
		await tick(3000);
		expect(api.recentItems.record).toHaveBeenCalledTimes(1);
		expect(viewedTitles(view)).toEqual([]);
		await reopen();
		expect(viewedTitles(view)).toEqual(['Item beta-260']);
	});

	it('an answer for an earlier open does not touch a later one', async () => {
		const held = hold(api.recentItems.list);
		const view = render(CommandPalette);
		await tick();
		uiStore.closeSearch();
		await tick();
		held.resolve({ items: [serverRow('other-device', 'beta', 9, 10)] });
		await tick();
		expect(viewedTitles(view)).toEqual([]);
		uiStore.openSearch();
		await tick();
		expect(viewedTitles(view)).toEqual(['Item other-device']);
	});

	it('each open takes only its own answer', async () => {
		const answers: Array<(v: boolean) => void> = [];
		const refresh = vi.spyOn(recentItems, 'refresh').mockImplementation(() => new Promise((res) => answers.push(res)));
		const view = render(CommandPalette);
		await reopen();
		seed(user, [['newer', 'beta', 9]]);
		answers[0](true);
		await tick();
		expect(viewedTitles(view)).toEqual(['Item one', 'Item two']);
		answers[1](true);
		await tick();
		expect(viewedTitles(view)).toEqual(['Item newer']);
		refresh.mockRestore();
	});

	it("a user change while it is open replaces the old user's rows and disarms the selection", async () => {
		const next = `user-${++userNo}`;
		seed(next, [['theirs', 'beta', 7]]);
		const held = hold(api.recentItems.list);
		const heldNext = hold(api.recentItems.list);
		const view = render(CommandPalette);
		await press(view, 'ArrowDown');
		await signIn(next);
		await tick();
		expect(viewedTitles(view)).toEqual(['Item theirs']);
		held.resolve({ items: [serverRow('late', 'alpha', 8, 10)] });
		await tick();
		expect(viewedTitles(view)).toEqual(['Item theirs']);
		await press(view, 'Enter');
		expect(goto).not.toHaveBeenCalled();
		heldNext.resolve({ items: [] });
		await tick();
	});

	it('a sign-out while it is open empties the list', async () => {
		const view = render(CommandPalette);
		hold(api.recentItems.list);
		await tick();
		seed(user, [['one', 'alpha', 1]]);
		await reopen();
		expect(viewedTitles(view)).toEqual(['Item one']);
		authStore.clear();
		await tick();
		expect(viewedTitles(view)).toEqual([]);
	});

	describe('Clear', () => {
		async function opened() {
			api.recentItems.list.mockResolvedValue({
				items: [serverRow('one', 'alpha', 1, 10), serverRow('two', 'beta', 2, 20)],
			});
			const view = render(CommandPalette);
			await tick();
			return view;
		}

		it('empties the list only after the server agrees', async () => {
			const view = await opened();
			const held = hold(api.recentItems.clear);
			await fireEvent.click(viewedClear(view));
			await tick();
			expect(viewedTitles(view)).toHaveLength(2);
			held.resolve();
			await tick();
			expect(viewedTitles(view)).toEqual([]);
			expect(view.queryByText('Recently viewed')).toBeNull();
			expect(recentItems.items).toEqual([]);
		});

		it('a failure keeps the list and says so', async () => {
			const show = vi.spyOn(toastStore, 'show').mockReturnValue('');
			api.recentItems.clear.mockRejectedValue({ code: 'internal_error' });
			const view = await opened();
			// Stored since the palette opened: a failed clear does not bring it in.
			seed(user, [['newer', 'beta', 9]]);
			await fireEvent.click(viewedClear(view));
			await tick();
			expect(viewedTitles(view)).toEqual(['Item one', 'Item two']);
			expect(show.mock.calls).toEqual([["Couldn't clear recently viewed.", 'error']]);
			show.mockRestore();
		});

		it('an armed recent search stays armed, and an armed viewed row is disarmed', async () => {
			localStorage.setItem('pad-recent-searches', JSON.stringify(['kestrel']));
			const view = await opened();
			for (let i = 0; i < 3; i++) await press(view, 'ArrowDown');
			const active = () => view.getByRole('combobox').getAttribute('aria-activedescendant');
			expect(active()).toBe('cp-recent-0');
			await fireEvent.click(viewedClear(view));
			await tick();
			expect(active()).toBe('cp-recent-0');
			expect(document.getElementById('cp-recent-0')?.getAttribute('aria-selected')).toBe('true');
			await press(view, 'ArrowUp');
			expect(active()).toBe('cp-recent-0');
		});

		it('landing while a row is armed opens nothing on Enter', async () => {
			localStorage.setItem('pad-recent-searches', JSON.stringify(['kestrel']));
			const view = await opened();
			await press(view, 'ArrowDown');
			await fireEvent.click(viewedClear(view));
			await tick();
			await press(view, 'Enter');
			expect(goto).not.toHaveBeenCalled();
			expect((view.getByRole('combobox') as HTMLInputElement).value).toBe('');
		});

		it('landing while a number is typed keeps what Enter opens, and the list is gone', async () => {
			api.recentItems.list.mockResolvedValue({ items: [serverRow('beta-260', 'beta', 260, 10)] });
			const view = render(CommandPalette);
			await tick();
			const held = hold(api.recentItems.clear);
			await fireEvent.click(viewedClear(view));
			await type(view, '260');
			await tick(500);
			held.resolve();
			await tick();
			await press(view, 'Enter');
			expect(goto).toHaveBeenCalledWith('/bob/beta/tasks/TASK-260');
			uiStore.openSearch();
			await tick();
			expect(viewedTitles(view)).toEqual([]);
		});

		it('tells the two Clear buttons apart by name', async () => {
			localStorage.setItem('pad-recent-searches', JSON.stringify(['kestrel']));
			const view = await opened();
			for (const name of ['Clear recently viewed', 'Clear recent searches']) {
				expect(view.getByRole('button', { name }).textContent).toBe('Clear');
			}
		});
	});

	it('a client with no recentItems still opens', async () => {
		const real = api.recentItems;
		api.recentItems = undefined as never;
		try {
			const view = render(CommandPalette);
			await tick();
			expect(viewedTitles(view)).toEqual(['Item one', 'Item two']);
		} finally {
			api.recentItems = real;
		}
	});
});
