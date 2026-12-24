import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render, screen } from '@testing-library/svelte';
import { flushSync, tick } from 'svelte';
import { navigating } from '../../../test/mocks/app-state-reactive.svelte.ts';
import { history } from '../../../test/mocks/app-navigation-history.svelte.ts';

/** TASK-5323: the items viewed last, across workspaces, on a page of its own. */
const h = vi.hoisted(() => ({
	list: vi.fn(),
	record: vi.fn(),
	user: { id: 'user-a' },
	session: { recent_items_sync: true },
	epoch: 0,
	listeners: new Set<(prev: string) => void>(),
	signal: null as null | { set(key: string, value: unknown): unknown; get(key: string): unknown; clear(): void },
	workspaces: [] as { slug: string; name: string }[],
	loaded: new Set<string>(),
	reconcile: vi.fn()
}));

vi.mock('$app/state', () => import('../../../test/mocks/app-state-reactive.svelte.ts'));
vi.mock('$app/navigation', () => import('../../../test/mocks/app-navigation-history.svelte.ts'));
vi.mock('#lib/api/client.ts', () => ({ api: { recentItems: { list: h.list, record: h.record } } }));
vi.mock('#lib/stores/auth.svelte.ts', async () => {
	const { SvelteMap } = await import('svelte/reactivity');
	const signal = (h.signal = new SvelteMap<string, unknown>());
	return {
		authStore: {
			get user() { signal.get('auth'); return h.user; },
			get userId() { signal.get('auth'); return h.user.id; },
			get session() { return h.session; },
			identityFence: () => { const at = h.epoch; return () => at === h.epoch; },
			onIdentityChange: (fn: (prev: string) => void) => { h.listeners.add(fn); return () => {}; }
		}
	};
});
vi.mock('#lib/stores/workspace.svelte.ts', () => ({ workspaceStore: { get workspaces() { return h.workspaces; } } }));
// The live rows of a loaded workspace, by "<workspace>/<item id>".
vi.mock('#lib/stores/localIndex.svelte.ts', () => ({
	localIndex: {
		bootstrapStateFor: (ws: string) => (h.loaded.has(ws) ? 'ready' : 'cold'),
		reconcile: h.reconcile,
		findByIdOrSlug: (ws: string, key: string) =>
			h.signal!.get(`${ws}/${key}`) ?? h.signal!.get(`${ws}/${h.signal!.get(`slug:${ws}/${key}`)}`) ?? null
	}
}));

import Page from './+page.svelte';
import { recentItems } from '#lib/stores/recentItems.svelte.ts';
import { recentVisit } from '#lib/stores/recentVisit.svelte.ts';
import { reportWorkspaceWrite } from '#lib/api/workspaceWrites.ts';

const KEY = 'pad-recent-items:user-a';
const NOW = Date.now();
/** An entry as this browser stores it, viewed `min` minutes ago. */
const entry = (n: number, min = n, extra = {}) => ({
	ws: 'work', owner_username: 'dave', ws_name: 'Work', item_id: `id-${n}`, ref: `TASK-${n}`, title: `Title ${n}`,
	collection_slug: 'tasks', collection_name: 'Tasks', icon: '', viewed_at: NOW - min * 60_000, synced_at: NOW - 3_600_000, ...extra
});
/** The same item as the server lists it. */
const row = (n: number, min = n, extra = {}) => ({
	item_id: `id-${n}`, ref: `TASK-${n}`, title: `Title ${n}`, collection_slug: 'tasks', collection_name: 'Tasks', icon: '',
	workspace: { slug: 'work', name: 'Work', owner_username: 'dave' }, age_ms: min * 60_000, ...extra
});
const store = (items: unknown[], key = KEY) => localStorage.setItem(key, JSON.stringify({ items, writes: {} }));

const settle = async () => {
	for (let i = 0; i < 4; i++) {
		await new Promise((r) => setTimeout(r, 0));
		await tick();
	}
	flushSync();
};
const links = () => screen.queryAllByRole('link');
const refs = () => links().map((a) => a.querySelector('.ref')?.textContent);
const go = (path: string, params = {}) => recentVisit.tap(new URL(`http://localhost${path}`), params);

function hold() {
	let answer!: (rows: unknown[]) => void;
	let fail!: () => void;
	h.list.mockImplementationOnce(() => new Promise((res, rej) => {
		answer = (items) => res({ items });
		fail = () => rej(new Error('offline'));
	}));
	return { answer: async (rows: unknown[]) => { answer(rows); await settle(); }, fail: async () => { fail(); await settle(); } };
}

async function open() {
	history.arriveIdle(null);
	render(Page);
	await settle();
}
async function leave() {
	const values = history.leave();
	cleanup();
	await settle();
	return values;
}
/** Back, in SvelteKit's order: the page's effects run, then the restore, then `navigating` clears. */
async function back(values: Record<string, unknown>) {
	history.pop();
	render(Page);
	await settle();
	expect(links(), 'nothing is shown before the restore').toEqual([]);
	history.popped(values);
	await settle();
}
function signIn(id: string) {
	const prev = h.user.id;
	h.user = { id };
	h.epoch++;
	h.listeners.forEach((fn) => fn(prev));
	h.signal!.set('auth', h.epoch);
}

beforeEach(() => {
	localStorage.clear();
	h.signal!.clear();
	h.loaded.clear();
	h.workspaces = [];
	h.session = { recent_items_sync: true };
	h.list.mockReset().mockResolvedValue({ items: [] });
	h.record.mockReset().mockResolvedValue({ items: [] });
	h.reconcile.mockReset().mockResolvedValue(true);
	// Drops what the last test left in the store.
	signIn('');
	signIn('user-a');
	recentVisit.take();
	navigating.type = null;
	vi.spyOn(window, 'scrollTo').mockImplementation(() => {});
});
afterEach(() => {
	cleanup();
	vi.restoreAllMocks();
});

describe('the list', () => {
	it('shows every workspace newest first, each row one link with its number, workspace and status', async () => {
		store([entry(2, 5, { status: 'open' }), entry(1, 1, { ws: 'home', ws_name: 'Home base', status: 'in-progress' })]);
		hold();
		await open();
		expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent('Recent');
		expect(document.title).toBe('Recent · Pad');
		expect(links().map((a) => a.getAttribute('href'))).toEqual(['/dave/home/tasks/TASK-1', '/dave/work/tasks/TASK-2']);
		expect(links()[0].querySelector('.title')).toHaveTextContent('Title 1');
		expect([...links()[0].querySelectorAll('.meta > *')].map((el) => el.textContent!.trim())).toEqual(['TASK-1', 'Home base', 'in-progress']);
	});

	it('leaves out a status and a number that are not there, and rows with no path', async () => {
		store([entry(1, 1, { ref: '' }), entry(2, 2, { owner_username: '' }), entry(3, 3, { ws: '' }), entry(4, 4, { collection_slug: '' })]);
		hold();
		await open();
		expect(links().map((a) => a.getAttribute('href'))).toEqual(['/dave/work/tasks/id-1']);
		expect([...links()[0].querySelectorAll('.meta > *')].map((el) => el.textContent)).toEqual(['Work']);
		expect(document.querySelector('.chip')).toBeNull();
	});

	it('names the workspace of a view this browser recorded, or shows its slug', async () => {
		h.workspaces = [{ slug: 'work', name: 'Work things' }];
		store([entry(1, 1, { ws_name: '' }), entry(2, 2, { ws_name: '', ws: 'gone' })]);
		hold();
		await open();
		expect(links().map((a) => a.querySelector('.meta')!.textContent)).toEqual([expect.stringContaining('Work things'), expect.stringContaining('gone')]);
	});
});

describe('the refresh on arrival', () => {
	it('shows the stored list, then the refreshed one, applied once', async () => {
		store([entry(1), entry(2)]);
		const answer = hold();
		await open();
		expect(refs()).toEqual(['TASK-1', 'TASK-2']);
		await answer.answer([row(3, 1), row(2, 2, { title: 'Renamed', status: 'done' })]);
		expect(refs()).toEqual(['TASK-3', 'TASK-2']);
		expect(links()[1]).toHaveTextContent('Renamed');
		expect(links()[1]).toHaveTextContent('done');
		// A later answer, to a background upload, moves nothing.
		recentItems.recordView({ ...entry(2), ws_name: '' });
		await settle();
		expect(refs()).toEqual(['TASK-3', 'TASK-2']);
	});

	it('asks once per arrival, inside the throttle too', async () => {
		await recentItems.refresh();
		expect(h.list).toHaveBeenCalledTimes(1);
		await open();
		expect(h.list).toHaveBeenCalledTimes(2);
		const values = await leave();
		await back(values);
		expect(h.list).toHaveBeenCalledTimes(3);
	});

	it('says Loading while nothing is stored, then the empty text', async () => {
		const answer = hold();
		await open();
		expect(document.body).toHaveTextContent('Loading…');
		expect(document.body).not.toHaveTextContent('will show up here');
		await answer.answer([]);
		expect(document.body).not.toHaveTextContent('Loading…');
		expect(document.body).toHaveTextContent('Items you open will show up here, from every workspace.');
	});

	it('keeps the stored list and shows no error when the refresh fails', async () => {
		store([entry(1)]);
		const answer = hold();
		await open();
		await answer.fail();
		expect(refs()).toEqual(['TASK-1']);
		expect(screen.queryByRole('alert')).toBeNull();
		expect(document.body).not.toHaveTextContent('Loading…');
	});

	it('shows the stored list, and asks for nothing, with sync off', async () => {
		h.session = { recent_items_sync: false };
		store([entry(1)]);
		await open();
		expect(refs()).toEqual(['TASK-1']);
		expect(h.list).not.toHaveBeenCalled();
		cleanup();
		localStorage.clear();
		signIn('');
		signIn('user-a');
		await open();
		expect(document.body).toHaveTextContent('Items you open will show up here');
	});

	it('shows what another tab has stored since, with sync off', async () => {
		h.session = { recent_items_sync: false };
		store([entry(1)]);
		// This tab holds its own copy by now.
		recentItems.recordWrite('work');
		expect(recentItems.items).toHaveLength(1);
		store([entry(2, 0), entry(1)]);
		await open();
		expect(refs()).toEqual(['TASK-2', 'TASK-1']);
	});
});

describe('the open item', () => {
	// Another device viewed TASK-9 later than the item that is open here.
	const items = () => [entry(9, 1), entry(1, 2), entry(3, 3)];
	it.each([
		['its own page, by number', '/dave/work/tasks/TASK-1', { workspace: 'work', slug: 'TASK-1' }],
		['its own page, by number in lower case', '/dave/work/tasks/task-1', { workspace: 'work', slug: 'task-1' }],
		['its own page, by slug', '/dave/work/tasks/title-1', { workspace: 'work', slug: 'title-1' }],
		['a board', '/dave/work/tasks?view=board&item=TASK-1', { workspace: 'work' }]
	])('is left out when it is open on %s, before and after the refresh', async (_where, path, params) => {
		h.signal!.set('slug:work/title-1', 'id-1');
		h.signal!.set('work/id-1', { id: 'id-1', slug: 'title-1', title: 'Title 1', fields: '{}' });
		store(items());
		const answer = hold();
		go(path, params);
		await open();
		expect(refs()).toEqual(['TASK-9', 'TASK-3']);
		await answer.answer([row(9, 1), row(1, 2), row(3, 3)]);
		expect(refs()).toEqual(['TASK-9', 'TASK-3']);
	});

	it('leaves out nothing from another workspace, and nothing without an open item', async () => {
		h.list.mockResolvedValue({ items: [row(9, 1), row(1, 2), row(3, 3)] });
		store(items());
		go('/dave/other/tasks/TASK-1', { workspace: 'other', slug: 'TASK-1' });
		await open();
		expect(refs()).toHaveLength(3);
		cleanup();
		go('/dave/work/tasks', { workspace: 'work' });
		await open();
		expect(refs()).toHaveLength(3);
	});

	it('is back in the list when Recent is tapped again on the page', async () => {
		h.list.mockResolvedValue({ items: [row(9, 1), row(1, 2), row(3, 3)] });
		store(items());
		go('/dave/work/tasks/TASK-1', { workspace: 'work', slug: 'TASK-1' });
		await open();
		expect(refs()).toEqual(['TASK-9', 'TASK-3']);
		vi.mocked(window.scrollTo).mockClear();
		go('/recent');
		await settle();
		expect(refs()).toEqual(['TASK-9', 'TASK-1', 'TASK-3']);
		expect(window.scrollTo).toHaveBeenCalledWith(expect.objectContaining({ top: 0 }));
		expect(h.list).toHaveBeenCalledTimes(2);
	});
});

describe('Back', () => {
	async function leaveFrom() {
		h.list.mockResolvedValue({ items: [row(1), row(2), row(3), row(4)] });
		go('/dave/work/tasks/TASK-3', { workspace: 'work', slug: 'TASK-3' });
		await open();
		expect(refs()).toEqual(['TASK-1', 'TASK-2', 'TASK-4']);
		const values = await leave();
		return values;
	}

	it('keeps the order it was left with and the item left out, whatever was viewed since', async () => {
		const values = await leaveFrom();
		expect(JSON.stringify(values)).not.toContain('Title');
		recentItems.recordView(entry(2, 0));
		const answer = hold();
		h.record.mockImplementationOnce(() => h.list());
		await back(values);
		expect(refs()).toEqual(['TASK-1', 'TASK-2', 'TASK-4']);
		// The late answer changes and removes rows, and moves none.
		await answer.answer([row(2, 0, { title: 'Renamed' }), row(8, 0), row(4), row(3), row(5)]);
		expect(refs()).toEqual(['TASK-2', 'TASK-4']);
		expect(links()[0]).toHaveTextContent('Renamed');
	});

	it('restores the offset', async () => {
		const main = document.body.appendChild(document.createElement('div'));
		main.className = 'main-content';
		// jsdom has no layout; an element scrolls to whatever it is told.
		main.scrollTo = ((to: ScrollToOptions) => { main.scrollTop = to.top!; }) as typeof main.scrollTo;
		h.list.mockResolvedValue({ items: [row(1), row(2)] });
		await open();
		main.scrollTop = 420;
		const values = await leave();
		main.scrollTop = 0;
		await back(values);
		await vi.waitFor(() => expect(main.scrollTop).toBe(420));
		main.remove();
	});

	it('to a page left before its list had landed loads as a new visit', async () => {
		hold();
		await open();
		const values = await leave();
		h.list.mockResolvedValue({ items: [row(1)] });
		signIn('');
		signIn('user-a');
		await back(values);
		expect(refs()).toEqual(['TASK-1']);
	});

	it.each([
		['another user', { user: 'user-b', place: { ids: ['id-4'], top: 9 } }],
		['an older shape', { user: 'user-a', place: 'id-4' }],
		['ids that repeat', { user: 'user-a', place: { ids: ['id-1', 'id-1', 7, 'id-2', 'id-4', 'id-3'], top: -1 } }]
	])('survives a value from %s', async (_name, value) => {
		h.list.mockResolvedValue({ items: [row(1), row(2), row(3), row(4)] });
		store([entry(1), entry(2), entry(3), entry(4)]);
		await back({ 'recent-place': value });
		expect(refs()).toEqual(_name === 'ids that repeat' ? ['TASK-1', 'TASK-2', 'TASK-4', 'TASK-3'] : ['TASK-1', 'TASK-2', 'TASK-3', 'TASK-4']);
	});
});

describe('live values', () => {
	it.each([true, false])('shows the title and status the loaded workspace holds, with sync %s', async (sync) => {
		h.session = { recent_items_sync: sync };
		h.list.mockResolvedValue({ items: [row(1, 1, { status: 'open' }), row(2, 2, { status: 'open' })] });
		store([entry(1, 1, { status: 'open' }), entry(2, 2, { status: 'open' })]);
		h.loaded.add('work');
		h.signal!.set('work/id-1', { id: 'id-1', title: 'New title', fields: '{"status":"open"}' });
		await open();
		expect(h.reconcile.mock.calls).toEqual([['work']]);
		// The change arrives with the read this page asked for.
		h.signal!.set('work/id-1', { id: 'id-1', title: 'New title', fields: '{"status":"done"}' });
		flushSync();
		expect(links()[0]).toHaveTextContent('New title');
		expect(links()[0].querySelector('.chip')).toHaveTextContent('done');
		expect(links()[1].querySelector('.chip')).toHaveTextContent('open');
	});

	it('asks a loaded workspace again when a save made before Back lands', async () => {
		h.loaded.add('work');
		await open();
		h.reconcile.mockClear();
		reportWorkspaceWrite('/workspaces/other/items/x', 'PATCH');
		expect(h.reconcile).not.toHaveBeenCalled();
		reportWorkspaceWrite('/workspaces/work/items/id-1', 'PATCH');
		expect(h.reconcile.mock.calls).toEqual([['work']]);
	});

	it('leaves out an item the loaded workspace holds as archived', async () => {
		h.session = { recent_items_sync: false };
		store([entry(1), entry(2)]);
		h.signal!.set('work/id-1', { id: 'id-1', title: 'Title 1', fields: '{}', deleted_at: '2026-01-01T00:00:00Z' });
		await open();
		expect(refs()).toEqual(['TASK-2']);
	});

	it('drops a row the store forgets while the list is on screen', async () => {
		h.session = { recent_items_sync: false };
		store([entry(1), entry(2)]);
		await open();
		recentItems.forgetItem('work', 'TASK-1');
		flushSync();
		expect(refs()).toEqual(['TASK-2']);
	});
});

it('an account switch replaces the list', async () => {
	h.list.mockResolvedValue({ items: [row(1)] });
	store([entry(1)]);
	await open();
	const answer = hold();
	store([entry(7)], 'pad-recent-items:user-b');
	signIn('user-b');
	await settle();
	expect(refs()).toEqual(['TASK-7']);
	await answer.answer([row(8), row(7, 9)]);
	expect(refs()).toEqual(['TASK-8', 'TASK-7']);
});
