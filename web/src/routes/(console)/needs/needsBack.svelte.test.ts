import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, tick, unmount } from 'svelte';
import { navigating } from '../../../test/mocks/app-state-reactive.svelte.ts';
import { history } from '../../../test/mocks/app-navigation-history.svelte.ts';

/** TASK-5315: Back to "Needs you" loads once, for the sort, view and groups it was left with. */
const list = vi.hoisted(() => vi.fn());
const user = vi.hoisted(() => ({ id: 'user-a' }));
const hint = vi.hoisted(() => ({ fn: null as null | (() => void) }));

vi.mock('$app/state', () => import('../../../test/mocks/app-state-reactive.svelte.ts'));
vi.mock('$app/navigation', () => import('../../../test/mocks/app-navigation-history.svelte.ts'));
vi.mock('#lib/components/home/HomePaneHost.svelte', () => import('#lib/components/home/__fixtures__/HomePaneHostStub.svelte'));
vi.mock('#lib/api/client.ts', () => ({ api: { needs: { list } }, isUpdateConflictError: () => false }));
vi.mock('#lib/stores/auth.svelte.ts', () => ({ authStore: { get user() { return { id: user.id }; }, identityFence: () => () => true, onIdentityChange: () => () => {} } }));
vi.mock('#lib/services/homeLive.ts', () => ({ homeLive: { register: (fn: () => void) => { hint.fn = fn; return () => {}; } } }));

const { default: Page } = await import('./+page.svelte');

const row = (ws: string, n: number) => ({
	workspace: { slug: ws, name: `WS ${ws}`, owner_username: 'dave' },
	item: { ref: `T-${n}`, title: `Title ${n}`, collection: 'Tasks', collection_slug: 'tasks', created_at: '2026-10-01T00:00:00Z', updated_at: '2026-10-01T00:00:00Z', path: `/dave/${ws}/tasks/t-${n}` },
	why: { rule: 'assigned', text: 'It is assigned to you.' },
	because: [],
	waiting_since: '2026-10-01T00:00:00Z',
	marker: { seen_comment_at: '', seen_comment_ids: [], seen_transition_seq: 0 }
});
/** Page 1 holds one row of three; the workspace's own list has them all. */
const answer = (p: { workspace?: string }) => {
	const rows = p.workspace ? [row('work', 1), row('work', 2), row('work', 3)] : [row('work', 1)];
	return { rows, total: 3, hidden: 0, workspaces: [{ slug: 'work', name: 'WS work', owner_username: 'dave', count: 3 }] };
};

let host: HTMLElement;
let app: Record<string, unknown> | null = null;
async function settle() {
	flushSync();
	for (let i = 0; i < 10; i++) await Promise.resolve();
	await tick();
	flushSync();
}
const open = async () => {
	app = mount(Page, { target: host });
	await settle();
};
const close = async () => {
	if (app) await unmount(app);
	app = null;
};
const button = (label: RegExp) => [...host.querySelectorAll('button')].find((b) => label.test(b.textContent!.trim()))!;
const press = async (label: RegExp) => {
	button(label).click();
	await settle();
};
const rows = () => host.querySelectorAll('[data-testid="needs-row"]').length;
const asked = () => list.mock.calls.map(([p]) => [p.sort, p.view, p.workspace ?? 'all'].join(' '));

/** Back, in SvelteKit's order: the page's effects run, then the restore, then `navigating` clears. */
async function back(values: Record<string, unknown>) {
	list.mockClear();
	history.pop();
	await open();
	expect(asked(), 'nothing is asked before the restore').toEqual([]);
	expect(host.querySelector('h1'), 'the defaults are not shown').toBeNull();
	hint.fn!();
	history.popped(values);
	await settle();
}

beforeEach(() => {
	host = document.body.appendChild(document.createElement('div'));
	host.className = 'main-content';
	// jsdom has no layout; an element scrolls to whatever it is told.
	host.scrollTo = ((to: ScrollToOptions) => { host.scrollTop = to.top!; }) as typeof host.scrollTo;
	user.id = 'user-a';
	navigating.type = null;
	history.arriveIdle(null);
	list.mockReset().mockImplementation(async (p) => answer(p));
	vi.spyOn(window, 'scrollTo').mockImplementation(() => {});
	vi.spyOn(console, 'error').mockImplementation(() => {});
});
afterEach(async () => {
	await close();
	host.remove();
	vi.restoreAllMocks();
});

async function leaveOpened() {
	await open();
	expect(asked()).toEqual(['age active all']);
	await press(/^Importance$/);
	await press(/^Hidden/);
	await press(/^Show 2 more$/);
	expect(rows()).toBe(3);
	host.scrollTop = 250;
	const values = history.leave();
	await close();
	host.scrollTop = 0;
	return values;
}

describe('Back to Needs you', () => {
	it('loads once, with the sort, the view and the opened group', async () => {
		await back(await leaveOpened());
		expect(asked()).toEqual(['importance hidden all', 'importance hidden work']);
		expect(button(/^Importance$/).getAttribute('aria-pressed')).toBe('true');
		expect(host.querySelector('h1')!.textContent).toContain('Hidden');
		expect(rows()).toBe(3);
		await vi.waitFor(() => expect(host.scrollTop).toBe(250));
	});

	it('loads once when a layout renders the page after the navigation', async () => {
		history.arriveIdle(await leaveOpened());
		list.mockClear();
		await open();
		expect(asked()).toEqual(['importance hidden all', 'importance hidden work']);
		expect(rows()).toBe(3);
	});

	it.each([
		['has no rows left', async () => ({ rows: [], total: 0, hidden: 0, workspaces: [] })],
		['is refused', async () => { throw new Error('gone'); }]
	])('skips an opened group that %s', async (_name, own) => {
		const values = await leaveOpened();
		list.mockImplementation(async (p) => (p.workspace ? own() : { rows: [row('home', 9)], total: 1, hidden: 0, workspaces: [{ slug: 'home', name: 'WS home', owner_username: 'dave', count: 1 }] }));
		await back(values);
		expect([...host.querySelectorAll('[data-testid="needs-group"]')].map((g) => g.getAttribute('aria-label'))).toEqual(['WS home']);
		expect(host.querySelector('[role="alert"]')).toBeNull();
	});

	it('keeps the place when it is left again before the list has landed', async () => {
		const values = await leaveOpened();
		list.mockImplementation(() => new Promise(() => {}));
		await back(values);
		expect(history.leave()).toEqual(values);
	});

	it('starts at the defaults for another user, and for a value it cannot read', async () => {
		const values = await leaveOpened();
		user.id = 'user-b';
		await back(values);
		expect(asked()).toEqual(['age active all']);
		await close();
		await back({ 'needs-place': { user: 'user-b', place: 'old' } });
		expect(asked()).toEqual(['age active all']);
	});

	it('leaves the page alone when Back stays on it', async () => {
		const values = await leaveOpened();
		await open();
		list.mockClear();
		history.pop();
		await settle();
		history.popped(values);
		await settle();
		expect(asked()).toEqual([]);
		expect(button(/^Oldest waiting$/).getAttribute('aria-pressed')).toBe('true');
	});
});
