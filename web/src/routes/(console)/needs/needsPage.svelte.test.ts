import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { flushSync, mount, unmount, tick } from 'svelte';

import { intercepted } from '../../../test/paneClick';
import { homePaneHostStubCalls as pane } from '#lib/components/home/__fixtures__/homePaneHostStubCalls.ts';
import { viewport } from '#lib/stores/breakpoint.svelte.ts';

vi.mock('#lib/components/home/HomePaneHost.svelte', () => import('#lib/components/home/__fixtures__/HomePaneHostStub.svelte'));

/**
 * TASK-3923 (IDEA-3906 A6): the "Needs you" page. The API client is stubbed;
 * what is pinned is what the page does with the server's answers.
 */
const list = vi.hoisted(() => vi.fn());
const snooze = vi.hoisted(() => vi.fn());
const restore = vi.hoisted(() => vi.fn());
const notMine = vi.hoisted(() => vi.fn());
const undoNotMine = vi.hoisted(() => vi.fn());
const itemGet = vi.hoisted(() => vi.fn());
const itemUpdate = vi.hoisted(() => vi.fn());
const rolesList = vi.hoisted(() => vi.fn());
const membersList = vi.hoisted(() => vi.fn());
// Every call the not-mine flows make, in order, so the tests can pin the order.
const calls = vi.hoisted(() => [] as string[]);

vi.mock('#lib/api/client.ts', () => ({
	api: {
		comments: { list: vi.fn(async () => []) },
		needs: {
			list: (p: unknown) => list(p),
			snooze: (ws: string, ref: string, body: unknown) => snooze(ws, ref, body),
			restore: (ws: string, ref: string) => restore(ws, ref),
			notMine: (ws: string, ref: string, body: unknown) => (calls.push('PUT not-mine'), notMine(ws, ref, body)),
			undoNotMine: (ws: string, ref: string) => (calls.push('DELETE not-mine'), undoNotMine(ws, ref))
		},
		items: {
			get: (ws: string, ref: string) => (calls.push('GET item'), itemGet(ws, ref)),
			update: (ws: string, ref: string, body: unknown) => (calls.push('PATCH item'), itemUpdate(ws, ref, body))
		},
		agentRoles: { list: (ws: string) => rolesList(ws) },
		members: { list: (ws: string) => membersList(ws) }
	},
	isUpdateConflictError: (e: unknown) => (e as { code?: string } | null)?.code === 'update_conflict'
}));

// The page's home_changed callback, captured so a test can deliver a hint directly.
const homeHint = vi.hoisted(() => ({ fn: null as null | (() => unknown) }));
vi.mock('#lib/services/homeLive.ts', () => ({
	homeLive: {
		register: (fn: () => unknown) => {
			homeHint.fn = fn;
			return () => {
				if (homeHint.fn === fn) homeHint.fn = null;
			};
		}
	}
}));

const { toastStore } = await import('#lib/stores/toast.svelte.ts');

const { signalRecovered, __resetConnectivityForTests } = await import('#lib/services/connectivity.svelte.ts');
const { default: Page } = await import('./+page.svelte');

const marker = (n: number) => ({
	seen_comment_at: `2026-10-0${n}T10:00:00Z`,
	seen_comment_ids: [`c${n}`],
	seen_transition_seq: n
});

function row(ws: string, ref: string, extra: Record<string, unknown> = {}) {
	return {
		workspace: { slug: ws, name: `WS ${ws}`, owner_username: 'dave' },
		item: {
			ref,
			title: `Title ${ref}`,
			collection: 'Tasks',
			collection_slug: 'tasks',
			created_at: '2026-10-01T00:00:00Z',
			updated_at: '2026-10-01T00:00:00Z',
			path: `/dave/${ws}/tasks/${ref.toLowerCase()}`
		},
		why: { rule: 'assigned', text: 'It is assigned to you.' },
		because: [],
		waiting_since: '2026-10-01T00:00:00Z',
		marker: marker(Number(ref.split('-')[1]) % 9),
		...extra
	};
}

function resp(rows: ReturnType<typeof row>[], extra: Record<string, unknown> = {}) {
	const counts = new Map<string, number>();
	for (const r of rows) counts.set(r.workspace.slug, (counts.get(r.workspace.slug) ?? 0) + 1);
	return {
		rows,
		total: rows.length,
		hidden: 0,
		workspaces: [...counts].map(([slug, count]) => ({
			slug,
			name: `WS ${slug}`,
			owner_username: 'dave',
			count
		})),
		...extra
	};
}

/** A workspaces[] answer: [slug, rows in the view]. */
const counts = (...of: [string, number][]) => ({
	total: of.reduce((n, [, count]) => n + count, 0),
	workspaces: of.map(([slug, count]) => ({ slug, name: `WS ${slug}`, owner_username: 'dave', count }))
});

type Asked = { sort: string; view: string; workspace?: string; limit?: number; cursor?: string };
/** The requests for the whole view (page 1), without the ones a group made for itself. */
const pageOneCalls = () => list.mock.calls.map(([p]) => p as Asked).filter((p) => !p.workspace);
const groupCalls = () => list.mock.calls.map(([p]) => p as Asked).filter((p) => p.workspace);

let host: HTMLElement;
let app: Record<string, unknown> | null = null;

async function settle() {
	flushSync();
	for (let i = 0; i < 6; i++) await Promise.resolve();
	await tick();
	flushSync();
}

async function mountWith(body: unknown) {
	list.mockResolvedValue(body);
	app = mount(Page, { target: host, props: {} }) as Record<string, unknown>;
	await settle();
}

function btn(label: string | RegExp, scope: ParentNode = host): HTMLButtonElement {
	const found = [...scope.querySelectorAll('button')].find((b) =>
		typeof label === 'string' ? b.textContent?.trim() === label : label.test(b.textContent ?? '')
	);
	if (!found) throw new Error(`no button ${label}`);
	return found as HTMLButtonElement;
}

async function click(el: HTMLElement) {
	el.click();
	await settle();
}

const refs = () => [...host.querySelectorAll('[data-testid="needs-row"]')].map((r) => r.getAttribute('data-ref'));
const groupCounts = () =>
	[...host.querySelectorAll('[data-testid="needs-group"]')].map((g) => [
		g.querySelector('h2')?.firstChild?.textContent?.trim(),
		g.querySelector('[data-testid="needs-group-count"]')?.textContent?.trim()
	]);

beforeEach(() => {
	host = document.createElement('div');
	document.body.appendChild(host);
	list.mockReset();
	snooze.mockReset();
	restore.mockReset();
	notMine.mockReset();
	undoNotMine.mockReset();
	itemGet.mockReset();
	itemUpdate.mockReset();
	rolesList.mockReset();
	membersList.mockReset();
	calls.length = 0;
	toastStore.clearAll();
});

afterEach(() => {
	vi.useRealTimers();
	toastStore.clearAll();
	if (app) unmount(app);
	app = null;
	host.remove();
});

describe('Needs you item pane', () => {
	beforeEach(() => { pane.open.length = 0; });
	it('opens the row in its workspace only on a plain desktop click', async () => {
		await mountWith(resp([row('alpha', 'TASK-7')]));
		const link = host.querySelector('a.title')!;
		for (const init of [{ metaKey: true }, { ctrlKey: true }, { button: 1 }]) {
			expect(intercepted(link, init)).toBe(false);
		}
		expect(pane.open).toEqual([]);
		expect(intercepted(link)).toBe(true);
		expect(pane.open).toEqual([{ owner: 'dave', workspace: 'alpha', collection: 'tasks', ref: 'TASK-7' }]);
	});

	it('keeps normal item navigation on phones', async () => {
		const mobile = vi.spyOn(viewport, 'isMobile', 'get').mockReturnValue(true);
		try {
			await mountWith(resp([row('alpha', 'TASK-7')]));
			const link = host.querySelector('a.title')!;
			expect(link).toHaveAttribute('href', '/dave/alpha/tasks/task-7');
			expect(intercepted(link)).toBe(false);
			expect(pane.open).toEqual([]);
		} finally {
			mobile.mockRestore();
		}
	});
});

describe('needs page: grouping', () => {
	it('groups by first appearance and takes header counts from workspaces[]', async () => {
		const rows = [
			row('beta', 'TASK-1', { importance: { value: 80 } }),
			row('alpha', 'TASK-2'),
			row('beta', 'TASK-3')
		];
		const body = resp(rows);
		body.workspaces = [
			{ slug: 'alpha', name: 'WS alpha', owner_username: 'dave', count: 1 },
			{ slug: 'beta', name: 'WS beta', owner_username: 'dave', count: 7 }
		];
		body.total = 8;
		await mountWith(body);
		// beta appears first in rows although alpha sorts first in workspaces[].
		expect(groupCounts()).toEqual([
			['WS beta', '2 of 7'],
			['WS alpha', '1']
		]);
		expect(refs()).toEqual(['TASK-1', 'TASK-3', 'TASK-2']);
	});
});

describe('needs page: item link', () => {
	// BUG-4050: a row whose workspace owner no longer resolves arrives with an
	// empty path; href="" would be a link to the current page.
	it('renders the title as text, not a link, when the path is empty, and links a normal row', async () => {
		const orphan = row('alpha', 'TASK-1');
		orphan.item.path = '';
		await mountWith(resp([orphan, row('beta', 'TASK-2')]));
		expect(host.querySelectorAll('a[href=""]').length).toBe(0);
		const [first, second] = [...host.querySelectorAll('[data-testid="needs-row"]')];
		expect(first.querySelector('a.title')).toBeNull();
		expect(first.querySelector('span.title')?.textContent).toBe('Title TASK-1');
		expect(second.querySelector('a.title')?.getAttribute('href')).toBe('/dave/beta/tasks/task-2');
	});
});

describe('needs page: sort', () => {
	it('defaults to age and sends the toggle server-side', async () => {
		await mountWith(resp([row('a', 'TASK-1')]));
		expect(list).toHaveBeenLastCalledWith({ sort: 'age', view: 'active' });
		await click(btn('Importance'));
		expect(list).toHaveBeenLastCalledWith({ sort: 'importance', view: 'active' });
		await click(btn('Simplicity'));
		expect(list).toHaveBeenLastCalledWith({ sort: 'simplicity', view: 'active' });
	});

	it('ignores a stale response that lands after a newer sort', async () => {
		let resolveAge!: (v: unknown) => void;
		list.mockImplementationOnce(() => new Promise((r) => (resolveAge = r)));
		app = mount(Page, { target: host, props: {} }) as Record<string, unknown>;
		await settle();
		list.mockResolvedValueOnce(resp([row('a', 'TASK-9')]));
		await click(btn('Importance'));
		expect(refs()).toEqual(['TASK-9']);
		resolveAge(resp([row('a', 'TASK-1')]));
		await settle();
		expect(refs()).toEqual(['TASK-9']);
	});

	it('ignores a stale response that lands after a view toggle', async () => {
		let resolveActive!: (v: unknown) => void;
		list.mockImplementationOnce(() => new Promise((r) => (resolveActive = r)));
		app = mount(Page, { target: host, props: {} }) as Record<string, unknown>;
		await settle();
		list.mockResolvedValueOnce(resp([row('a', 'TASK-5', { snooze: { kind: 'dismiss' } })], { hidden: 1 }));
		await click(btn(/^Hidden/));
		resolveActive(resp([row('a', 'TASK-1')]));
		await settle();
		expect(refs()).toEqual(['TASK-5']);
		expect(host.textContent).toContain('Back to needs you');
	});
});

describe('needs page: dismiss', () => {
	it('sends the marker verbatim, removes the row, adjusts counts and drops an empty group', async () => {
		const a = row('alpha', 'TASK-1');
		const b = row('beta', 'TASK-2');
		const c = row('beta', 'TASK-3');
		await mountWith(resp([a, b, c], { hidden: 2 }));
		snooze.mockResolvedValue({ ref: 'TASK-1', snooze: {} });
		await click(btn('Dismiss', host.querySelector('[data-ref="TASK-1"]')!));
		expect(snooze).toHaveBeenCalledTimes(1);
		const [ws, ref, body] = snooze.mock.calls[0];
		expect(ws).toBe('alpha');
		expect(ref).toBe('TASK-1');
		expect(body).toStrictEqual({ kind: 'dismiss', marker: a.marker });
		expect(refs()).toEqual(['TASK-2', 'TASK-3']);
		// alpha had one row: its group is gone, beta's count is untouched.
		expect(groupCounts()).toEqual([['WS beta', '2']]);
		expect(host.querySelector('h1')?.textContent).toContain('2');
		expect(btn(/^Hidden/).textContent).toContain('(3)');

		await click(btn('Dismiss', host.querySelector('[data-ref="TASK-2"]')!));
		expect(groupCounts()).toEqual([['WS beta', '1']]);
		expect(btn(/^Hidden/).textContent).toContain('(4)');
	});

	it('keeps the row and shows the error when the PUT is rejected', async () => {
		await mountWith(resp([row('alpha', 'TASK-1')], { hidden: 0 }));
		snooze.mockRejectedValue(new Error('boom'));
		await click(btn('Dismiss'));
		expect(refs()).toEqual(['TASK-1']);
		expect(host.querySelector('[data-testid="needs-action-error"]')?.textContent).toContain('boom');
		expect(btn(/^Hidden/).textContent).toContain('(0)');
		expect(groupCounts()).toEqual([['WS alpha', '1']]);
	});
});

describe('needs page: defer menu', () => {
	// Thursday 2026-10-22, 14:30 local.
	const NOW = new Date(2026, 9, 22, 14, 30, 0);

	async function openMenu() {
		vi.useFakeTimers({ toFake: ['Date'] });
		vi.setSystemTime(NOW);
		await mountWith(resp([row('alpha', 'TASK-1')]));
		await click(btn('Defer'));
	}
	const deferCall = () => snooze.mock.calls[0];

	it('tomorrow is 09:00 local the next day', async () => {
		await openMenu();
		snooze.mockResolvedValue({});
		await click(btn('Tomorrow 09:00'));
		const [ws, ref, body] = deferCall();
		expect([ws, ref]).toEqual(['alpha', 'TASK-1']);
		expect(body.kind).toBe('defer');
		expect(body.defer_until).toBe(new Date(2026, 9, 23, 9, 0, 0).toISOString());
		expect(body.marker).toStrictEqual(resp([row('alpha', 'TASK-1')]).rows[0].marker);
		expect(refs()).toEqual([]);
	});

	it('next week is the following Monday 09:00 local', async () => {
		await openMenu();
		snooze.mockResolvedValue({});
		await click(btn(/^Next week/));
		expect(deferCall()[2].defer_until).toBe(new Date(2026, 9, 26, 9, 0, 0).toISOString());
	});

	it('a picked date is that day at 09:00 local', async () => {
		await openMenu();
		snooze.mockResolvedValue({});
		const input = host.querySelector<HTMLInputElement>('input[type="date"]')!;
		input.value = '2026-11-05';
		input.dispatchEvent(new Event('input', { bubbles: true }));
		await settle();
		await click(btn('Defer', host.querySelector('.defer-menu')!));
		expect(deferCall()[2].defer_until).toBe(new Date(2026, 10, 5, 9, 0, 0).toISOString());
	});

	it('blocks a past date and a blank one', async () => {
		await openMenu();
		const menu = host.querySelector('.defer-menu')!;
		// Blank: the button is disabled and nothing is sent.
		expect(btn('Defer', menu).disabled).toBe(true);
		await click(btn('Defer', menu));
		expect(snooze).not.toHaveBeenCalled();
		// Past: refused with a message.
		const input = host.querySelector<HTMLInputElement>('input[type="date"]')!;
		input.value = '2026-10-20';
		input.dispatchEvent(new Event('input', { bubbles: true }));
		await settle();
		await click(btn('Defer', menu));
		expect(snooze).not.toHaveBeenCalled();
		expect(menu.querySelector('[role="alert"]')?.textContent).toContain('future');
		// Today at 09:00 has already passed at 14:30.
		input.value = '2026-10-22';
		input.dispatchEvent(new Event('input', { bubbles: true }));
		await settle();
		await click(btn('Defer', menu));
		expect(snooze).not.toHaveBeenCalled();
	});

	it('Escape closes the menu without deferring', async () => {
		await openMenu();
		const menu = host.querySelector('.defer-menu')!;
		menu.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
		await settle();
		expect(host.querySelector('.defer-menu')).toBeNull();
		expect(snooze).not.toHaveBeenCalled();
		expect(refs()).toEqual(['TASK-1']);
	});
});

describe('needs page: hidden view', () => {
	it('asks for view=hidden, offers Restore only, and restore sends no body and updates counts', async () => {
		await mountWith(resp([row('alpha', 'TASK-1')], { hidden: 1 }));
		list.mockResolvedValue(
			resp([row('alpha', 'TASK-7', { snooze: { kind: 'dismiss', holds: true } }), row('alpha', 'TASK-8')], {
				hidden: 2
			})
		);
		await click(btn(/^Hidden/));
		expect(list).toHaveBeenLastCalledWith({ sort: 'age', view: 'hidden' });
		const labels = [...host.querySelectorAll('button')].map((b) => b.textContent?.trim());
		expect(labels).toContain('Restore');
		expect(labels).not.toContain('Dismiss');
		expect(labels).not.toContain('Defer');
		restore.mockResolvedValue({ ref: 'TASK-7', snooze: null });
		await click(btn('Restore', host.querySelector('[data-ref="TASK-7"]')!));
		expect(restore).toHaveBeenCalledWith('alpha', 'TASK-7');
		expect(snooze).not.toHaveBeenCalled();
		expect(refs()).toEqual(['TASK-8']);
		expect(groupCounts()).toEqual([['WS alpha', '1']]);
		expect(host.querySelector('h1')?.textContent).toContain('1');
		expect(btn(/^Back to needs you/)).toBeTruthy();
	});
});

describe('needs page: degraded, empty, paging', () => {
	it('names the degraded workspaces without hiding the rows', async () => {
		await mountWith(resp([row('alpha', 'TASK-1')], { degraded: ['alpha'] }));
		expect(host.querySelector('[data-testid="needs-degraded"]')?.textContent).toContain('alpha');
		expect(refs()).toEqual(['TASK-1']);
	});

	it('shows the empty state, and none of the degraded banner when there is none', async () => {
		await mountWith(resp([]));
		expect(host.querySelector('[data-testid="needs-empty"]')?.textContent).toContain('Nothing needs you');
		expect(host.querySelector('[data-testid="needs-degraded"]')).toBeNull();
	});

	it('Show more sends the workspace with the current sort and fills the group', async () => {
		await mountWith(resp([row('alpha', 'TASK-1')], { next_cursor: 'cur-1', ...counts(['alpha', 2]) }));
		list.mockResolvedValue(resp([row('alpha', 'TASK-1'), row('alpha', 'TASK-2')]));
		await click(btn('Show 1 more'));
		expect(list).toHaveBeenLastCalledWith({ sort: 'age', view: 'active', workspace: 'alpha', limit: 200 });
		expect(refs()).toEqual(['TASK-1', 'TASK-2']);
		expect(host.textContent).not.toContain('Load more');
		expect(host.textContent).not.toMatch(/Show \d/);
	});

	it('a home_changed hint reloads page 1 quietly while only page 1 is shown', async () => {
		await mountWith(resp([row('alpha', 'TASK-1')], { next_cursor: 'cur-1' }));
		list.mockResolvedValue(resp([row('alpha', 'TASK-1'), row('alpha', 'TASK-3')], { next_cursor: 'cur-2' }));
		homeHint.fn?.();
		await settle();
		expect(list).toHaveBeenCalledTimes(2);
		expect(list).toHaveBeenLastCalledWith({ sort: 'age', view: 'active' });
		expect(refs()).toEqual(['TASK-1', 'TASK-3']);
	});

	it('a home_changed hint keeps the rows loaded with Show more', async () => {
		await mountWith(resp([row('alpha', 'TASK-1')], { next_cursor: 'cur-1', ...counts(['alpha', 2]) }));
		const both = resp([row('alpha', 'TASK-1'), row('alpha', 'TASK-2')]);
		list.mockResolvedValue(both);
		await click(btn('Show 1 more'));
		expect(refs()).toEqual(['TASK-1', 'TASK-2']);
		list.mockImplementation(async (p: Asked) =>
			p.workspace ? both : resp([row('alpha', 'TASK-1')], { next_cursor: 'cur-1', ...counts(['alpha', 2]) })
		);
		homeHint.fn?.();
		await settle();
		expect(pageOneCalls().length).toBe(2);
		expect(groupCalls().length).toBe(2);
		expect(refs()).toEqual(['TASK-1', 'TASK-2']);
	});

	it('a home_changed hint does not cancel a Show more in flight', async () => {
		await mountWith(resp([row('alpha', 'TASK-1')], { next_cursor: 'cur-1', ...counts(['alpha', 2]) }));
		let finish!: (v: unknown) => void;
		list.mockReturnValueOnce(new Promise((r) => (finish = r)));
		btn('Show 1 more').click();
		flushSync();
		homeHint.fn?.();
		await settle();
		finish(resp([row('alpha', 'TASK-1'), row('alpha', 'TASK-2')]));
		await settle();
		expect(list).toHaveBeenCalledTimes(2);
		expect(refs()).toEqual(['TASK-1', 'TASK-2']);
	});

	it('shows a load failure', async () => {
		list.mockRejectedValue(new Error('nope'));
		app = mount(Page, { target: host, props: {} }) as Record<string, unknown>;
		await settle();
		expect(host.querySelector('[role="alert"]')?.textContent).toContain('nope');
	});
});

describe('needs page: r1 fixes', () => {
	const deferred = () => {
		let resolve!: (v: unknown) => void;
		const promise = new Promise((r) => (resolve = r));
		return { promise, resolve };
	};

	it('hidden-view copy says deferrals hold until their time and only dismissals return on news', async () => {
		await mountWith(resp([row('a', 'TASK-1')], { hidden: 1 }));
		list.mockResolvedValue(resp([row('a', 'TASK-7', { snooze: { kind: 'dismiss' } })], { hidden: 1 }));
		await click(btn(/^Hidden/));
		const text = host.textContent ?? '';
		expect(text).not.toContain('on their own');
		expect(text).toMatch(/Dismissed items come back when something new happens/);
		expect(text).toMatch(/Deferred items come back at the time you chose/);
	});

	it('a dismissed row is not shown by a list started before the PUT finished, whichever lands first', async () => {
		await mountWith(resp([row('a', 'TASK-1'), row('a', 'TASK-3')]));
		const put = deferred();
		snooze.mockImplementationOnce(() => put.promise);
		await click(btn('Dismiss', host.querySelector('[data-ref="TASK-1"]')!));
		// Sort change while the PUT is pending; the new list still holds the row.
		list.mockResolvedValueOnce(resp([row('a', 'TASK-1'), row('a', 'TASK-3')]));
		await click(btn('Importance'));
		expect(refs()).toEqual(['TASK-1', 'TASK-3']);
		put.resolve({});
		await settle();
		expect(refs()).toEqual(['TASK-3']);
	});

	it('restoring stops the filter, and dismissing does not hide the row from the hidden view', async () => {
		await mountWith(resp([row('a', 'TASK-1'), row('a', 'TASK-3')], { hidden: 0 }));
		snooze.mockResolvedValue({});
		await click(btn('Dismiss', host.querySelector('[data-ref="TASK-1"]')!));
		list.mockResolvedValue(resp([row('a', 'TASK-1', { snooze: { kind: 'dismiss' } })], { hidden: 1 }));
		await click(btn(/^Hidden/));
		expect(refs()).toEqual(['TASK-1']);
		restore.mockResolvedValue({});
		await click(btn('Restore'));
		expect(refs()).toEqual([]);
		list.mockResolvedValue(resp([row('a', 'TASK-1'), row('a', 'TASK-3')]));
		await click(btn(/^Back to needs you/));
		expect(refs()).toEqual(['TASK-1', 'TASK-3']);
	});

	describe('stale responses (class fix): one fresh page-1 load of the current view', () => {
		const heading = () => host.querySelector('h1')?.textContent ?? '';
		const hiddenN = () => btn(/^Hidden/).textContent ?? '';
		const lastCall = () => list.mock.calls[list.mock.calls.length - 1][0];
		const never = () => new Promise(() => {});

		it('row 1: a stale active response shows a dismissed row; the refetch drops it and fixes every count', async () => {
			await mountWith(resp([row('a', 'TASK-1'), row('a', 'TASK-3')]));
			const put = deferred();
			snooze.mockImplementationOnce(() => put.promise);
			await click(btn('Dismiss', host.querySelector('[data-ref="TASK-1"]')!));
			const reload = deferred();
			list.mockImplementationOnce(() => reload.promise);
			await click(btn('Importance'));
			put.resolve({});
			await settle();
			list.mockImplementationOnce(() => Promise.resolve(resp([row('a', 'TASK-3')], { hidden: 1 })));
			reload.resolve(resp([row('a', 'TASK-1'), row('a', 'TASK-3')], { hidden: 0 }));
			await settle();
			expect(list).toHaveBeenCalledTimes(3);
			expect(lastCall()).toEqual({ sort: 'importance', view: 'active' });
			expect(refs()).toEqual(['TASK-3']);
			expect(groupCounts()).toEqual([['WS a', '1']]);
			expect(heading()).toContain('1');
			expect(heading()).not.toContain('2');
			expect(hiddenN()).toContain('(1)');
		});

		it('row 2: a stale hidden response shows a restored row; the refetch drops it', async () => {
			await mountWith(resp([]));
			list.mockResolvedValueOnce(resp([row('a', 'TASK-1'), row('a', 'TASK-3')], { hidden: 2 }));
			await click(btn(/^Hidden/));
			const put = deferred();
			restore.mockImplementationOnce(() => put.promise);
			await click(btn('Restore', host.querySelector('[data-ref="TASK-1"]')!));
			const reload = deferred();
			list.mockImplementationOnce(() => reload.promise);
			await click(btn('Importance'));
			put.resolve({});
			await settle();
			list.mockImplementationOnce(() => Promise.resolve(resp([row('a', 'TASK-3')], { hidden: 1 })));
			reload.resolve(resp([row('a', 'TASK-1'), row('a', 'TASK-3')], { hidden: 2 }));
			await settle();
			expect(lastCall()).toEqual({ sort: 'importance', view: 'hidden' });
			expect(refs()).toEqual(['TASK-3']);
			expect(groupCounts()).toEqual([['WS a', '1']]);
			expect(heading()).toContain('1');
			expect(heading()).not.toContain('2');
			list.mockResolvedValueOnce(resp([row('a', 'TASK-1')], { hidden: 1 }));
			await click(btn(/^Back to needs you/));
			expect(hiddenN()).toContain('(1)');
		});

		it('row 3: a stale first-page response whose counts include a filtered row (two workspaces; one group empties)', async () => {
			await mountWith(resp([row('a', 'TASK-1'), row('b', 'TASK-2')]));
			const put = deferred();
			snooze.mockImplementationOnce(() => put.promise);
			await click(btn('Dismiss', host.querySelector('[data-ref="TASK-1"]')!));
			const reload = deferred();
			list.mockImplementationOnce(() => reload.promise);
			await click(btn('Importance'));
			put.resolve({});
			await settle();
			list.mockImplementationOnce(() => Promise.resolve(resp([row('b', 'TASK-2')], { hidden: 1 })));
			reload.resolve(resp([row('a', 'TASK-1'), row('b', 'TASK-2')], { hidden: 0 }));
			await settle();
			expect(refs()).toEqual(['TASK-2']);
			expect(groupCounts()).toEqual([['WS b', '1']]);
			expect(heading()).toContain('1');
			expect(heading()).not.toContain('2');
			expect(hiddenN()).toContain('(1)');
		});

		it('row 4: the acted row is on page 2 of the stale response; the refetch corrects the counts', async () => {
			await mountWith(
				resp([row('a', 'TASK-1'), row('a', 'TASK-3')], {
					total: 4,
					workspaces: [{ slug: 'a', name: 'WS a', owner_username: 'dave', count: 4 }]
				})
			);
			const put = deferred();
			snooze.mockImplementationOnce(() => put.promise);
			await click(btn('Dismiss', host.querySelector('[data-ref="TASK-1"]')!));
			const reload = deferred();
			list.mockImplementationOnce(() => reload.promise);
			await click(btn('Importance'));
			put.resolve({});
			await settle();
			list.mockImplementationOnce(() =>
				Promise.resolve(resp([row('a', 'TASK-3'), row('a', 'TASK-4'), row('a', 'TASK-5')], { hidden: 1 }))
			);
			// Row 1 sits on page 2 of this stale response, so nothing is filtered.
			reload.resolve(
				resp([row('a', 'TASK-3'), row('a', 'TASK-4'), row('a', 'TASK-5')], {
					total: 4,
					hidden: 0,
					next_cursor: 'p2',
					workspaces: [{ slug: 'a', name: 'WS a', owner_username: 'dave', count: 4 }]
				})
			);
			await settle();
			expect(list).toHaveBeenCalledTimes(3);
			expect(refs()).toEqual(['TASK-3', 'TASK-4', 'TASK-5']);
			expect(groupCounts()).toEqual([['WS a', '3']]);
			expect(heading()).toContain('3');
			expect(heading()).not.toContain('4');
			expect(hiddenN()).toContain('(1)');
		});

		it('row 5: a stale DESTINATION response omits the acted row; the refetch shows it and Hidden (N) is right', async () => {
			await mountWith(resp([row('a', 'TASK-1'), row('a', 'TASK-3')]));
			const put = deferred();
			snooze.mockImplementationOnce(() => put.promise);
			await click(btn('Dismiss', host.querySelector('[data-ref="TASK-1"]')!));
			const toHidden = deferred();
			list.mockImplementationOnce(() => toHidden.promise);
			await click(btn(/^Hidden/));
			// The PUT completing while the destination load is in flight takes the
			// H-F2 refetch (the stale load is then superseded and writes nothing).
			list.mockImplementationOnce(() =>
				Promise.resolve(resp([row('a', 'TASK-1', { snooze: { kind: 'dismiss' } })], { hidden: 1 }))
			);
			put.resolve({});
			await settle();
			toHidden.resolve(resp([], { hidden: 0 }));
			await settle();
			expect(list).toHaveBeenCalledTimes(3);
			expect(lastCall()).toEqual({ sort: 'age', view: 'hidden' });
			expect(refs()).toEqual(['TASK-1']);
			expect(groupCounts()).toEqual([['WS a', '1']]);
			expect(heading()).toContain('1');
			list.mockResolvedValueOnce(resp([row('a', 'TASK-3')], { hidden: 1 }));
			await click(btn(/^Back to needs you/));
			expect(refs()).toEqual(['TASK-3']);
			expect(hiddenN()).toContain('(1)');
		});

		it('row 6: a stale Show more brings an acted row back; it stays filtered and page 1 is reloaded', async () => {
			await mountWith(
				resp([row('a', 'TASK-1'), row('a', 'TASK-3')], { next_cursor: 'c1', ...counts(['a', 3]) })
			);
			const more = deferred();
			list.mockImplementationOnce(() => more.promise);
			await click(btn('Show 1 more'));
			snooze.mockResolvedValue({});
			await click(btn('Dismiss', host.querySelector('[data-ref="TASK-1"]')!));
			expect(refs()).toEqual(['TASK-3']);
			list.mockImplementation(async (p: Asked) =>
				resp([row('a', 'TASK-3'), row('a', 'TASK-2')], { hidden: p.workspace ? 9 : 1 })
			);
			more.resolve(resp([row('a', 'TASK-1'), row('a', 'TASK-3'), row('a', 'TASK-2')], { hidden: 0 }));
			await settle();
			// One refetch: page 1 (no cursor), with the expanded group's own rows.
			expect(pageOneCalls().length).toBe(2);
			expect(pageOneCalls().at(-1)).toEqual({ sort: 'age', view: 'active' });
			expect(list).toHaveBeenCalledTimes(4);
			expect(refs()).toEqual(['TASK-3', 'TASK-2']);
			expect(groupCounts()).toEqual([['WS a', '2']]);
			expect(heading()).toContain('2');
			expect(hiddenN()).toContain('(1)');
		});

		it('row 7: a stale Show more in the destination view omits the row; the refetch shows it', async () => {
			await mountWith(resp([row('a', 'TASK-1'), row('a', 'TASK-3')]));
			const put = deferred();
			snooze.mockImplementationOnce(() => put.promise);
			await click(btn('Dismiss', host.querySelector('[data-ref="TASK-1"]')!));
			// The hidden view loads before the PUT commits: it lacks TASK-1.
			list.mockResolvedValueOnce(
				resp([row('a', 'TASK-7', { snooze: { kind: 'dismiss' } })], {
					hidden: 2,
					next_cursor: 'h1',
					...counts(['a', 2])
				})
			);
			await click(btn(/^Hidden/));
			expect(refs()).toEqual(['TASK-7']);
			const more = deferred();
			list.mockImplementationOnce(() => more.promise);
			await click(btn('Show 1 more'));
			list.mockImplementation(async () =>
				resp(
					[row('a', 'TASK-1', { snooze: { kind: 'dismiss' } }), row('a', 'TASK-7', { snooze: { kind: 'dismiss' } })],
					{ hidden: 2 }
				)
			);
			put.resolve({});
			await settle();
			more.resolve(resp([row('a', 'TASK-8', { snooze: { kind: 'dismiss' } })], { hidden: 1 }));
			await settle();
			expect(pageOneCalls().length).toBe(3);
			expect(pageOneCalls().at(-1)).toEqual({ sort: 'age', view: 'hidden' });
			expect(refs()).toEqual(['TASK-1', 'TASK-7']);
			expect(groupCounts()).toEqual([['WS a', '2']]);
			expect(heading()).toContain('2');
			list.mockResolvedValueOnce(resp([row('a', 'TASK-3')], { hidden: 2 }));
			await click(btn(/^Back to needs you/));
			expect(hiddenN()).toContain('(2)');
		});

		it('row 8: the error path clears degraded, rows, total and workspaces (Hidden stays)', async () => {
			await mountWith(resp([row('alpha', 'TASK-1')], { degraded: ['alpha'], hidden: 4 }));
			expect(host.querySelector('[data-testid="needs-degraded"]')).not.toBeNull();
			list.mockRejectedValueOnce(new Error('nope'));
			await click(btn('Importance'));
			expect(host.querySelector('[role="alert"]')?.textContent).toContain('nope');
			expect(host.querySelector('[data-testid="needs-degraded"]')).toBeNull();
			expect(refs()).toEqual([]);
			expect(groupCounts()).toEqual([]);
			expect(heading()).not.toContain('1');
			expect(hiddenN()).toContain('(4)');
		});

		async function staleSetup() {
			await mountWith(resp([row('a', 'TASK-1'), row('a', 'TASK-3')]));
			const put = deferred();
			snooze.mockImplementationOnce(() => put.promise);
			await click(btn('Dismiss', host.querySelector('[data-ref="TASK-1"]')!));
			const reload = deferred();
			list.mockImplementationOnce(() => reload.promise);
			await click(btn('Importance'));
			put.resolve({});
			await settle();
			return reload;
		}

		it('(a) no loop: one stale response leads to exactly one refetch', async () => {
			const reload = await staleSetup();
			expect(list).toHaveBeenCalledTimes(2);
			let after = 0;
			// A loop would keep asking; cap it so a regression fails instead of hanging.
			list.mockImplementation(() => (++after > 5 ? never() : Promise.resolve(resp([row('a', 'TASK-3')], { hidden: 1 }))));
			reload.resolve(resp([row('a', 'TASK-1'), row('a', 'TASK-3')], { hidden: 0 }));
			for (let i = 0; i < 5; i++) await settle();
			expect(list).toHaveBeenCalledTimes(3);
			expect(refs()).toEqual(['TASK-3']);
		});

		it('(c) a sort toggle during the refetch supersedes it, and the superseded refetch writes no state', async () => {
			const reload = await staleSetup();
			const refetch = deferred();
			list.mockImplementationOnce(() => refetch.promise);
			reload.resolve(resp([row('a', 'TASK-1'), row('a', 'TASK-3')], { hidden: 0 }));
			await settle();
			expect(list).toHaveBeenCalledTimes(3);
			list.mockImplementationOnce(() => Promise.resolve(resp([row('a', 'TASK-9')], { hidden: 1 })));
			await click(btn('Simplicity'));
			expect(lastCall()).toEqual({ sort: 'simplicity', view: 'active' });
			expect(refs()).toEqual(['TASK-9']);
			refetch.resolve(resp([row('a', 'TASK-3')], { total: 5, hidden: 7 }));
			await settle();
			expect(refs()).toEqual(['TASK-9']);
			expect(heading()).not.toContain('5');
			expect(hiddenN()).toContain('(1)');
			expect(list).toHaveBeenCalledTimes(4);
		});

		it('no double count: settle adjusted the row, and a reload started after the PUT is used as-is, with no refetch', async () => {
			await mountWith(resp([row('a', 'TASK-1'), row('a', 'TASK-3')]));
			snooze.mockResolvedValue({});
			await click(btn('Dismiss', host.querySelector('[data-ref="TASK-1"]')!));
			expect(groupCounts()).toEqual([['WS a', '1']]);
			list.mockResolvedValueOnce(resp([row('a', 'TASK-3')], { hidden: 1 }));
			await click(btn('Importance'));
			expect(list).toHaveBeenCalledTimes(2);
			expect(groupCounts()).toEqual([['WS a', '1']]);
			expect(heading()).toContain('1');
			expect(hiddenN()).toContain('(1)');
		});
	});

	it('a failed reload clears the previous total next to the error', async () => {
		await mountWith(resp([row('a', 'TASK-1'), row('a', 'TASK-2'), row('a', 'TASK-3')]));
		expect(host.querySelector('h1')?.textContent).toContain('3');
		list.mockRejectedValueOnce(new Error('nope'));
		await click(btn('Importance'));
		expect(host.querySelector('[role="alert"]')?.textContent).toContain('nope');
		expect(host.querySelector('h1')?.textContent).not.toContain('3');
	});

	describe('defer menus', () => {
		async function twoRows() {
			await mountWith(resp([row('a', 'TASK-1'), row('a', 'TASK-2')]));
		}
		const deferBtn = (ref: string) => btn(/^Defer$/, host.querySelector(`[data-ref="${ref}"]`)!);

		it('a press outside the menu closes it, a press inside does not', async () => {
			await twoRows();
			await click(deferBtn('TASK-1'));
			const menu = host.querySelector('.defer-menu')!;
			menu.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }));
			await settle();
			expect(host.querySelector('.defer-menu')).not.toBeNull();
			host.querySelector('h2')!.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }));
			await settle();
			expect(host.querySelector('.defer-menu')).toBeNull();
		});

		it('opening a second row menu closes the first, and one Escape leaves nothing open', async () => {
			await twoRows();
			await click(deferBtn('TASK-1'));
			await click(deferBtn('TASK-2'));
			const menus = host.querySelectorAll('.defer-menu');
			expect(menus.length).toBe(1);
			expect(host.querySelector('[data-ref="TASK-2"] .defer-menu')).not.toBeNull();
			menus[0].dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
			await settle();
			expect(host.querySelectorAll('.defer-menu').length).toBe(0);
		});
	});
});

describe('needs page: r4 (empty state vs the cursor; a settle that did not apply)', () => {
	const deferred = () => {
		let resolve!: (v: unknown) => void;
		const promise = new Promise((r) => (resolve = r));
		return { promise, resolve };
	};
	const heading = () => host.querySelector('h1')?.textContent ?? '';
	const hiddenN = () => btn(/^Hidden/).textContent ?? '';
	const empty = () => host.querySelector('[data-testid="needs-empty"]');
	const never = () => new Promise(() => {});
	const inRow = (ref: string) => host.querySelector(`[data-ref="${ref}"]`)! as HTMLElement;
	const held = (extra: Record<string, unknown> = {}) => ({ snooze: { kind: 'dismiss' }, ...extra });
	// A mock that fails instead of hanging if something keeps asking.
	const bounded = (after: number, make: () => unknown) => {
		let n = 0;
		list.mockImplementation(() => (++n > after ? never() : Promise.resolve(make())));
	};
	async function drain() {
		for (let i = 0; i < 5; i++) await settle();
	}

	describe('H-F1: the empty state needs no rows AND no more in the counts', () => {
		it('dismissing every loaded row while the counts say more reloads page 1; the empty text never shows', async () => {
			await mountWith(resp([row('a', 'TASK-1'), row('a', 'TASK-3')], { total: 4, next_cursor: 'c1' }));
			snooze.mockResolvedValue({});
			await click(btn('Dismiss', inRow('TASK-1')));
			expect(empty()).toBeNull();
			const reload = deferred();
			list.mockImplementationOnce(() => reload.promise);
			await click(btn('Dismiss', inRow('TASK-3')));
			// In flight: a loading state, not the empty text.
			expect(empty()).toBeNull();
			expect(host.textContent).toContain('Loading');
			expect(list).toHaveBeenCalledTimes(2);
			expect(list).toHaveBeenLastCalledWith({ sort: 'age', view: 'active' });
			reload.resolve(resp([row('a', 'TASK-5'), row('a', 'TASK-6')], { total: 2, hidden: 2 }));
			await drain();
			expect(list).toHaveBeenCalledTimes(2);
			expect(empty()).toBeNull();
			expect(refs()).toEqual(['TASK-5', 'TASK-6']);
			expect(groupCounts()).toEqual([['WS a', '2']]);
			expect(heading()).toContain('2');
			expect(hiddenN()).toContain('(2)');
		});

		it('with nothing more in the counts, dismissing the last row shows the empty text and issues no reload', async () => {
			await mountWith(resp([row('a', 'TASK-1')]));
			snooze.mockResolvedValue({});
			await click(btn('Dismiss', inRow('TASK-1')));
			await drain();
			expect(list).toHaveBeenCalledTimes(1);
			expect(empty()?.textContent).toContain('Nothing needs you');
		});

		it('hidden view mirror: restoring every loaded row while the counts say more reloads page 1', async () => {
			await mountWith(resp([row('a', 'TASK-3')], { hidden: 2 }));
			list.mockResolvedValueOnce(
				resp([row('a', 'TASK-7', held()), row('a', 'TASK-8', held())], {
					hidden: 3,
					next_cursor: 'h1',
					...counts(['a', 3])
				})
			);
			await click(btn(/^Hidden/));
			restore.mockResolvedValue({});
			await click(btn('Restore', inRow('TASK-7')));
			const reload = deferred();
			list.mockImplementationOnce(() => reload.promise);
			await click(btn('Restore', inRow('TASK-8')));
			expect(empty()).toBeNull();
			expect(list).toHaveBeenCalledTimes(3);
			expect(list).toHaveBeenLastCalledWith({ sort: 'age', view: 'hidden' });
			reload.resolve(resp([row('a', 'TASK-9', held())], { hidden: 1 }));
			await drain();
			expect(list).toHaveBeenCalledTimes(3);
			expect(empty()).toBeNull();
			expect(refs()).toEqual(['TASK-9']);
			expect(groupCounts()).toEqual([['WS a', '1']]);
			expect(heading()).toContain('1');
		});
	});

	describe('H-F2 (population row 9): a list that started and landed while the PUT was in flight', () => {
		it('dismiss X, toggle to Hidden, the hidden list resolves BEFORE the PUT (lacking X): the refetch shows X and Hidden (1) is right', async () => {
			await mountWith(resp([row('a', 'TASK-1'), row('a', 'TASK-3')]));
			const put = deferred();
			snooze.mockImplementationOnce(() => put.promise);
			await click(btn('Dismiss', inRow('TASK-1')));
			list.mockResolvedValueOnce(resp([], { hidden: 0 }));
			await click(btn(/^Hidden/));
			expect(refs()).toEqual([]);
			list.mockResolvedValueOnce(resp([row('a', 'TASK-1', held())], { hidden: 1 }));
			put.resolve({});
			await drain();
			expect(list).toHaveBeenCalledTimes(3);
			expect(list).toHaveBeenLastCalledWith({ sort: 'age', view: 'hidden' });
			expect(refs()).toEqual(['TASK-1']);
			expect(groupCounts()).toEqual([['WS a', '1']]);
			expect(heading()).toContain('1');
			list.mockResolvedValueOnce(resp([row('a', 'TASK-3')], { hidden: 1 }));
			await click(btn(/^Back to needs you/));
			expect(refs()).toEqual(['TASK-3']);
			expect(hiddenN()).toContain('(1)');
		});

		it('Restore mirror: the active list resolves BEFORE the restore PUT (lacking the row): the refetch shows it', async () => {
			await mountWith(resp([row('a', 'TASK-3')], { hidden: 2 }));
			list.mockResolvedValueOnce(resp([row('a', 'TASK-7', held()), row('a', 'TASK-8', held())], { hidden: 2 }));
			await click(btn(/^Hidden/));
			const put = deferred();
			restore.mockImplementationOnce(() => put.promise);
			await click(btn('Restore', inRow('TASK-7')));
			list.mockResolvedValueOnce(resp([row('a', 'TASK-3')], { hidden: 2 }));
			await click(btn(/^Back to needs you/));
			expect(refs()).toEqual(['TASK-3']);
			list.mockResolvedValueOnce(resp([row('a', 'TASK-3'), row('a', 'TASK-7')], { hidden: 1 }));
			put.resolve({});
			await drain();
			expect(list).toHaveBeenCalledTimes(4);
			expect(list).toHaveBeenLastCalledWith({ sort: 'age', view: 'active' });
			expect(refs()).toEqual(['TASK-3', 'TASK-7']);
			expect(groupCounts()).toEqual([['WS a', '2']]);
			expect(heading()).toContain('2');
			expect(hiddenN()).toContain('(1)');
		});
	});

	describe('(a) extended: one action completion yields at most one refetch', () => {
		it('(i) the r3 accept-time path alone', async () => {
			await mountWith(resp([row('a', 'TASK-1'), row('a', 'TASK-3')]));
			const put = deferred();
			snooze.mockImplementationOnce(() => put.promise);
			await click(btn('Dismiss', inRow('TASK-1')));
			const reload = deferred();
			list.mockImplementationOnce(() => reload.promise);
			await click(btn('Importance'));
			put.resolve({});
			await settle();
			expect(list).toHaveBeenCalledTimes(2);
			bounded(5, () => resp([row('a', 'TASK-3')], { hidden: 1 }));
			reload.resolve(resp([row('a', 'TASK-1'), row('a', 'TASK-3')]));
			await drain();
			expect(list).toHaveBeenCalledTimes(3);
			expect(refs()).toEqual(['TASK-3']);
		});

		it('(ii) the H-F2 path alone', async () => {
			await mountWith(resp([row('a', 'TASK-1'), row('a', 'TASK-3')]));
			const put = deferred();
			snooze.mockImplementationOnce(() => put.promise);
			await click(btn('Dismiss', inRow('TASK-1')));
			list.mockResolvedValueOnce(resp([], { hidden: 0 }));
			await click(btn(/^Hidden/));
			bounded(5, () => resp([row('a', 'TASK-1', held())], { hidden: 1 }));
			put.resolve({});
			await drain();
			expect(list).toHaveBeenCalledTimes(3);
			expect(refs()).toEqual(['TASK-1']);
		});

		it('(iii) both: a stale response lands while the H-F2 refetch is pending; still one refetch', async () => {
			await mountWith(resp([row('a', 'TASK-1'), row('a', 'TASK-3')]));
			const put = deferred();
			snooze.mockImplementationOnce(() => put.promise);
			await click(btn('Dismiss', inRow('TASK-1')));
			const toHidden = deferred();
			list.mockImplementationOnce(() => toHidden.promise);
			await click(btn(/^Hidden/));
			const refetch = deferred();
			list.mockImplementationOnce(() => refetch.promise);
			put.resolve({});
			await settle();
			expect(list).toHaveBeenCalledTimes(3);
			bounded(0, () => resp([]));
			toHidden.resolve(resp([], { hidden: 0 }));
			await drain();
			expect(list).toHaveBeenCalledTimes(3);
			refetch.resolve(resp([row('a', 'TASK-1', held())], { hidden: 1 }));
			await drain();
			expect(list).toHaveBeenCalledTimes(3);
			expect(refs()).toEqual(['TASK-1']);
		});

		it('(iv) H-F1 together with the r3 path: a stale page filtered to nothing with a cursor refetches once', async () => {
			await mountWith(resp([row('a', 'TASK-1'), row('a', 'TASK-3')], { total: 3, next_cursor: 'c1' }));
			const put = deferred();
			snooze.mockImplementationOnce(() => put.promise);
			await click(btn('Dismiss', inRow('TASK-1')));
			const reload = deferred();
			list.mockImplementationOnce(() => reload.promise);
			await click(btn('Importance'));
			put.resolve({});
			await settle();
			// Settled with TASK-3 left: no refetch yet.
			expect(list).toHaveBeenCalledTimes(2);
			bounded(5, () => resp([row('a', 'TASK-5')], { total: 1, hidden: 1 }));
			// The stale page holds only the dismissed row and a cursor: the display
			// filter empties it, so both H-F1 and r3 want a refetch.
			reload.resolve(resp([row('a', 'TASK-1')], { total: 3, next_cursor: 'c2' }));
			await drain();
			expect(list).toHaveBeenCalledTimes(3);
			expect(refs()).toEqual(['TASK-5']);
			expect(empty()).toBeNull();
		});
	});
});

describe('needs page: r5 (a quiet automatic refetch)', () => {
	const deferred = () => {
		let resolve!: (v: unknown) => void;
		let reject!: (e: unknown) => void;
		const promise = new Promise((res, rej) => {
			resolve = res;
			reject = rej;
		});
		return { promise, resolve, reject };
	};
	const inRow = (ref: string) => host.querySelector(`[data-ref="${ref}"]`)! as HTMLElement;
	const actionErr = () => host.querySelector('[data-testid="needs-action-error"]');
	const heading = () => host.querySelector('h1')?.textContent ?? '';
	const alerts = () => [...host.querySelectorAll('[role="alert"]')].map((a) => a.textContent?.trim());

	// Rows 1, 3, 5 of 5. A Show more is in flight when TASK-1's dismiss
	// completes, so the Show more lands stale and requests ONE quiet refetch:
	// page 1, which stays pending (`refetch`), and the expanded group's rows.
	async function pendingRefetch() {
		await mountWith(
			resp([row('a', 'TASK-1'), row('a', 'TASK-3'), row('a', 'TASK-5')], { hidden: 0, next_cursor: 'c1', ...counts(['a', 5]) })
		);
		const more = deferred();
		list.mockImplementationOnce(() => more.promise);
		await click(btn('Show 2 more'));
		snooze.mockResolvedValueOnce({});
		await click(btn('Dismiss', inRow('TASK-1')));
		const refetch = deferred();
		list.mockImplementation((p: Asked) =>
			p.workspace
				? Promise.resolve(resp([row('a', 'TASK-3'), row('a', 'TASK-5'), row('a', 'TASK-7')]))
				: refetch.promise
		);
		more.resolve(
			resp([row('a', 'TASK-1'), row('a', 'TASK-3'), row('a', 'TASK-5'), row('a', 'TASK-7')], counts(['a', 5]))
		);
		await settle();
		expect(pageOneCalls().length).toBe(2);
		expect(pageOneCalls().at(-1)).toEqual({ sort: 'age', view: 'active' });
		expect(list).toHaveBeenCalledTimes(4);
		return refetch;
	}

	it('a quiet refetch shows no Loading over the list and does not close an open defer menu', async () => {
		const refetch = await pendingRefetch();
		expect(host.textContent).not.toContain('Loading');
		expect(refs()).toEqual(['TASK-3', 'TASK-5', 'TASK-7']);
		await click(btn('Defer', inRow('TASK-3')));
		expect(btn('Defer', inRow('TASK-3')).getAttribute('aria-expanded')).toBe('true');
		refetch.resolve(resp([row('a', 'TASK-3'), row('a', 'TASK-5'), row('a', 'TASK-7')], { total: 3, hidden: 1 }));
		await settle();
		expect(refs()).toEqual(['TASK-3', 'TASK-5', 'TASK-7']);
		expect(heading()).toContain('3');
		expect(host.textContent).not.toContain('Loading');
		// Still the same open menu after the response landed.
		expect(btn('Defer', inRow('TASK-3')).getAttribute('aria-expanded')).toBe('true');
	});

	it('a quiet refetch does not clear an action error', async () => {
		await mountWith(
			resp([row('a', 'TASK-1'), row('a', 'TASK-3'), row('a', 'TASK-5')], { next_cursor: 'c1', ...counts(['a', 5]) })
		);
		const more = deferred();
		list.mockImplementationOnce(() => more.promise);
		await click(btn('Show 2 more'));
		const putA = deferred();
		snooze.mockImplementationOnce(() => putA.promise);
		await click(btn('Dismiss', inRow('TASK-1')));
		snooze.mockRejectedValueOnce(new Error('B failed'));
		await click(btn('Dismiss', inRow('TASK-3')));
		expect(actionErr()?.textContent).toContain('B failed');
		putA.resolve({});
		await settle();
		const refetch = deferred();
		list.mockImplementation((p: Asked) =>
			p.workspace ? Promise.resolve(resp([row('a', 'TASK-3'), row('a', 'TASK-5')])) : refetch.promise
		);
		more.resolve(resp([row('a', 'TASK-1'), row('a', 'TASK-7')], counts(['a', 5])));
		await settle();
		expect(pageOneCalls().length).toBe(2);
		expect(actionErr()?.textContent).toContain('B failed');
		refetch.resolve(resp([row('a', 'TASK-3'), row('a', 'TASK-5')], { total: 2, hidden: 1 }));
		await settle();
		expect(refs()).toEqual(['TASK-3', 'TASK-5']);
		expect(actionErr()?.textContent).toContain('B failed');
	});

	it('a FAILED quiet refetch keeps the list and counts and sets neither loadError nor actionError', async () => {
		const warn = vi.spyOn(console, 'warn').mockImplementation(() => {});
		const refetch = await pendingRefetch();
		const before = { refs: refs(), counts: groupCounts(), head: heading(), hid: btn(/^Hidden/).textContent, more: btn(/^Show/).textContent };
		refetch.reject(new Error('boom'));
		await settle();
		expect(refs()).toEqual(before.refs);
		expect(groupCounts()).toEqual(before.counts);
		expect(heading()).toBe(before.head);
		expect(btn(/^Show/).textContent).toBe(before.more);
		expect(btn(/^Hidden/).textContent).toBe(before.hid);
		expect(alerts()).toEqual([]);
		expect(actionErr()).toBeNull();
		expect(host.textContent).not.toContain('boom');
		expect(host.textContent).not.toContain('Loading');
		expect(pageOneCalls().length).toBe(2);
		expect(list).toHaveBeenCalledTimes(4);
		expect(warn).toHaveBeenCalledTimes(1);
		warn.mockRestore();
	});

	it('a user-initiated toggle still shows Loading and clears the errors', async () => {
		await mountWith(resp([row('a', 'TASK-1'), row('a', 'TASK-3')]));
		snooze.mockRejectedValueOnce(new Error('nope'));
		await click(btn('Dismiss', inRow('TASK-1')));
		expect(actionErr()?.textContent).toContain('nope');
		const next = deferred();
		list.mockImplementationOnce(() => next.promise);
		await click(btn('Importance'));
		expect(host.textContent).toContain('Loading');
		expect(refs()).toEqual([]);
		expect(actionErr()).toBeNull();
		next.resolve(resp([row('a', 'TASK-3')]));
		await settle();
		expect(refs()).toEqual(['TASK-3']);
		expect(host.textContent).not.toContain('Loading');
	});
});

describe('needs page: not mine (TASK-4643)', () => {
	// The row's marker as the server builds it for not-mine: the snooze fields
	// plus the three it reads, the caller's own id as the assignee.
	const fullMarker = {
		seen_comment_at: '2026-10-05T10:00:00Z',
		seen_comment_ids: ['c5'],
		seen_transition_seq: 5,
		seen_at: '2026-10-06T08:00:00Z',
		seen_collection_id: 'col-1',
		seen_assignee_id: 'u-me'
	};
	function editable(ref: string, extra: Record<string, unknown> = {}) {
		const r = row('alpha', ref, { can_edit: true, marker: fullMarker, ...extra });
		(r.item as Record<string, unknown>).seq = 41;
		return r;
	}
	const ROLES = [{ id: 'role-rev', slug: 'reviewer', name: 'Reviewer', icon: '🔍' }];
	const MEMBERS = {
		members: [{ user_id: 'u-bob', user_name: 'Bob Person', user_email: 'bob@x.test', role: 'editor' }],
		invitations: []
	};
	const PREV = { assigned_user_id: 'u-me', agent_role_id: 'role-old', seq: 41 };

	const rowEl = (ref: string) => host.querySelector(`[data-ref="${ref}"]`)!;
	const errText = () => host.querySelector('[data-testid="needs-action-error"]')?.textContent ?? '';
	const lastToast = () => toastStore.toasts[toastStore.toasts.length - 1];

	async function openMore(ref: string) {
		await click(btn('⋯', rowEl(ref)));
	}
	async function giveTo(ref: string, label: string | RegExp) {
		rolesList.mockResolvedValue(ROLES);
		membersList.mockResolvedValue(MEMBERS);
		await openMore(ref);
		await click(btn('Not mine, give to…', document.body));
		await settle();
		await click(btn(label, document.body));
	}

	it('not mine: the PUT carries row.marker verbatim with no source key; the row leaves, Hidden +1, toast offers Undo', async () => {
		const r = editable('TASK-1');
		await mountWith(resp([r, row('alpha', 'TASK-2')], { hidden: 2 }));
		notMine.mockResolvedValue({ ref: 'TASK-1', not_mine: {} });
		await openMore('TASK-1');
		await click(btn('Not mine', document.body));
		expect(notMine).toHaveBeenCalledTimes(1);
		const [ws, ref, body] = notMine.mock.calls[0];
		expect([ws, ref]).toEqual(['alpha', 'TASK-1']);
		expect(body).toStrictEqual({ marker: fullMarker });
		expect(Object.keys(body)).not.toContain('source');
		expect(calls).toEqual(['PUT not-mine']);
		expect(refs()).toEqual(['TASK-2']);
		expect(btn(/^Hidden/).textContent).toContain('(3)');
		expect(lastToast().message).toBe('TASK-1 marked not mine');
		expect(lastToast().action?.label).toBe('Undo');
	});

	it('menu: "give to…" is absent when can_edit is false and present when true', async () => {
		await mountWith(resp([editable('TASK-1'), row('alpha', 'TASK-2', { can_edit: false })]));
		await openMore('TASK-2');
		const labels = () => [...document.body.querySelectorAll('[role="menuitem"]')].map((b) => b.textContent?.trim());
		expect(labels()).toEqual(['Not mine']);
		await openMore('TASK-1');
		expect(labels()).toEqual(['Not mine', 'Not mine, give to…']);
	});

	it('give to a role: GET, then PATCH {agent_role_id, clear_assigned_user, expected_seq = row seq}, then the PUT, in that order', async () => {
		await mountWith(resp([editable('TASK-1')]));
		itemGet.mockResolvedValue(PREV);
		itemUpdate.mockResolvedValue({ ...PREV, assigned_user_id: null, agent_role_id: 'role-rev', seq: 42 });
		notMine.mockResolvedValue({});
		await giveTo('TASK-1', /Reviewer/);
		expect(calls).toEqual(['GET item', 'PATCH item', 'PUT not-mine']);
		expect(itemUpdate.mock.calls[0]).toEqual([
			'alpha',
			'TASK-1',
			{ agent_role_id: 'role-rev', clear_assigned_user: true, expected_seq: 41 }
		]);
		expect(notMine.mock.calls[0][2]).toStrictEqual({ marker: fullMarker });
		expect(refs()).toEqual([]);
		expect(lastToast().message).toBe('TASK-1 given to Reviewer and marked not mine');
	});

	it('give sends the row seq, not the seq the GET read, so a change since the list refuses it', async () => {
		await mountWith(resp([editable('TASK-1')]));
		itemGet.mockResolvedValue({ ...PREV, seq: 44 });
		itemUpdate.mockResolvedValue({ ...PREV, assigned_user_id: 'u-bob', seq: 45 });
		notMine.mockResolvedValue({});
		await giveTo('TASK-1', 'Bob Person');
		expect(itemUpdate.mock.calls[0][2]).toStrictEqual({ assigned_user_id: 'u-bob', expected_seq: 41 });
	});

	it('give to a person: PATCH {assigned_user_id, expected_seq} only', async () => {
		await mountWith(resp([editable('TASK-1')]));
		itemGet.mockResolvedValue(PREV);
		itemUpdate.mockResolvedValue({ ...PREV, assigned_user_id: 'u-bob', seq: 42 });
		notMine.mockResolvedValue({});
		await giveTo('TASK-1', 'Bob Person');
		expect(itemUpdate.mock.calls[0][2]).toStrictEqual({ assigned_user_id: 'u-bob', expected_seq: 41 });
		expect(calls).toEqual(['GET item', 'PATCH item', 'PUT not-mine']);
	});

	it('PATCH fails on a conflict: the error says so, no PUT is sent, the row stays', async () => {
		await mountWith(resp([editable('TASK-1')], { hidden: 0 }));
		itemGet.mockResolvedValue(PREV);
		itemUpdate.mockRejectedValue(Object.assign(new Error('conflict'), { code: 'update_conflict' }));
		await giveTo('TASK-1', 'Bob Person');
		expect(notMine).not.toHaveBeenCalled();
		expect(errText()).toBe('The item changed since you loaded the list. Reload and try again.');
		expect(refs()).toEqual(['TASK-1']);
		expect(btn(/^Hidden/).textContent).toContain('(0)');
		expect(toastStore.toasts.length).toBe(0);
	});

	it('PATCH ok, PUT fails: the error names the reassignment, one refetch, no local settle', async () => {
		await mountWith(resp([editable('TASK-1')], { hidden: 0 }));
		itemGet.mockResolvedValue(PREV);
		itemUpdate.mockResolvedValue({ ...PREV, assigned_user_id: 'u-bob', seq: 42 });
		notMine.mockRejectedValue(new Error('boom'));
		let resolveRefetch!: (v: unknown) => void;
		list.mockImplementation(() => new Promise((r) => (resolveRefetch = r)));
		const before = list.mock.calls.length;
		await giveTo('TASK-1', 'Bob Person');
		expect(errText()).toBe('Gave TASK-1 to Bob Person, but marking it not mine failed: boom');
		// Not settled locally: the row and the counts wait for the server.
		expect(refs()).toEqual(['TASK-1']);
		expect(btn(/^Hidden/).textContent).toContain('(0)');
		expect(list.mock.calls.length - before).toBe(1);
		resolveRefetch(resp([editable('TASK-1')], { hidden: 0 }));
		await settle();
		expect(list.mock.calls.length - before).toBe(1);
		expect(toastStore.toasts.length).toBe(0);
	});

	it('undo after a plain not mine: DELETE only, then one refetch that brings the row back', async () => {
		await mountWith(resp([editable('TASK-1')], { hidden: 0 }));
		notMine.mockResolvedValue({});
		await openMore('TASK-1');
		await click(btn('Not mine', document.body));
		expect(refs()).toEqual([]);
		undoNotMine.mockResolvedValue({ ref: 'TASK-1', not_mine: null });
		list.mockResolvedValue(resp([editable('TASK-1')], { hidden: 0 }));
		const before = list.mock.calls.length;
		lastToast().action!.onAction();
		await settle();
		expect(calls).toEqual(['PUT not-mine', 'DELETE not-mine']);
		expect(undoNotMine).toHaveBeenCalledWith('alpha', 'TASK-1');
		expect(itemUpdate).not.toHaveBeenCalled();
		expect(list.mock.calls.length - before).toBe(1);
		expect(refs()).toEqual(['TASK-1']);
	});

	it('undo after a role give: DELETE, then a PATCH restoring the previous role and person with expected_seq = the give PATCH seq', async () => {
		await mountWith(resp([editable('TASK-1')]));
		itemGet.mockResolvedValue(PREV);
		itemUpdate.mockResolvedValue({ ...PREV, assigned_user_id: null, agent_role_id: 'role-rev', seq: 42 });
		notMine.mockResolvedValue({});
		await giveTo('TASK-1', /Reviewer/);
		undoNotMine.mockResolvedValue({});
		itemUpdate.mockResolvedValue({ ...PREV, seq: 43 });
		list.mockResolvedValue(resp([editable('TASK-1')]));
		lastToast().action!.onAction();
		await settle();
		expect(calls).toEqual(['GET item', 'PATCH item', 'PUT not-mine', 'DELETE not-mine', 'PATCH item']);
		expect(itemUpdate.mock.calls[1][2]).toStrictEqual({
			agent_role_id: 'role-old',
			assigned_user_id: 'u-me',
			expected_seq: 42
		});
	});

	it('undo after a person give onto an unassigned item clears the person and leaves the role alone', async () => {
		await mountWith(resp([editable('TASK-1')]));
		itemGet.mockResolvedValue({ assigned_user_id: null, agent_role_id: 'role-old', seq: 41 });
		itemUpdate.mockResolvedValue({ assigned_user_id: 'u-bob', agent_role_id: 'role-old', seq: 42 });
		notMine.mockResolvedValue({});
		await giveTo('TASK-1', 'Bob Person');
		undoNotMine.mockResolvedValue({});
		list.mockResolvedValue(resp([editable('TASK-1')]));
		lastToast().action!.onAction();
		await settle();
		expect(itemUpdate.mock.calls[1][2]).toStrictEqual({ clear_assigned_user: true, expected_seq: 42 });
	});

	it('undo conflict: a 409 on the restoring PATCH says the reassignment was kept', async () => {
		await mountWith(resp([editable('TASK-1')]));
		itemGet.mockResolvedValue(PREV);
		itemUpdate.mockResolvedValue({ ...PREV, assigned_user_id: 'u-bob', seq: 42 });
		notMine.mockResolvedValue({});
		await giveTo('TASK-1', 'Bob Person');
		undoNotMine.mockResolvedValue({});
		itemUpdate.mockRejectedValue(Object.assign(new Error('conflict'), { code: 'update_conflict' }));
		list.mockResolvedValue(resp([editable('TASK-1')]));
		lastToast().action!.onAction();
		await settle();
		expect(calls.slice(-2)).toEqual(['DELETE not-mine', 'PATCH item']);
		expect(lastToast().message).toBe('The item changed since; the reassignment was kept.');
		expect(lastToast().type).toBe('info');
		expect(refs()).toEqual(['TASK-1']);
	});

	it('hidden: a not-mine row shows "Not mine since <date>" and Restore sends DELETE not-mine, not the snooze DELETE', async () => {
		await mountWith(resp([row('alpha', 'TASK-1')], { hidden: 1 }));
		const created = '2026-10-07T12:00:00Z';
		list.mockResolvedValue(
			resp([row('alpha', 'TASK-7', { not_mine: { created_at: created, source: 'web', marker: fullMarker } })], { hidden: 1 })
		);
		await click(btn(/^Hidden/));
		const note = rowEl('TASK-7').querySelector('.snooze')?.textContent;
		expect(note).toBe(`Not mine since ${new Date(created).toLocaleDateString()}`);
		expect(rowEl('TASK-7').textContent).not.toContain('Dismissed');
		undoNotMine.mockResolvedValue({});
		await click(btn('Restore', rowEl('TASK-7')));
		expect(undoNotMine).toHaveBeenCalledWith('alpha', 'TASK-7');
		expect(restore).not.toHaveBeenCalled();
		expect(refs()).toEqual([]);
	});

	it('hidden-view copy says a not-mine item comes back only when it comes back to you', async () => {
		await mountWith(resp([], { hidden: 0 }));
		list.mockResolvedValue(resp([], { hidden: 0 }));
		await click(btn(/^Hidden/));
		expect(host.textContent).toContain('Items you marked not mine come back only when they come back to you');
	});
});

describe('needs page: a group shows and loads its own rows (TASK-4692)', () => {
	const deferred = () => {
		let resolve!: (v: unknown) => void;
		let reject!: (e: unknown) => void;
		const promise = new Promise((res, rej) => {
			resolve = res;
			reject = rej;
		});
		return { promise, resolve, reject };
	};
	const group = (name: string) => host.querySelector(`section[aria-label="${name}"]`)! as HTMLElement;
	const inRow = (ref: string) => host.querySelector(`[data-ref="${ref}"]`)! as HTMLElement;
	const order = () => groupCounts().map(([name]) => name);
	const heading = () => host.querySelector('h1')?.textContent ?? '';
	const actionErr = () => host.querySelector('[data-testid="needs-action-error"]');
	const alpha = (...ns: number[]) => ns.map((n) => row('alpha', `TASK-${n}`));
	const beta = (...ns: number[]) => ns.map((n) => row('beta', `TASK-${n}`));

	// Page 1 holds one row of alpha's three, all of beta, and none of gamma.
	const pageOne = () =>
		resp([...alpha(1), ...beta(2)], {
			next_cursor: 'global-1',
			...counts(['alpha', 3], ['beta', 1], ['gamma', 5])
		});

	it('a partial group says how many of how many, and a workspace page 1 missed has a group', async () => {
		await mountWith(pageOne());
		expect(groupCounts()).toEqual([
			['WS alpha', '1 of 3'],
			['WS beta', '1'],
			['WS gamma', '0 of 5']
		]);
		expect(btn('Show 2 more', group('WS alpha')).getAttribute('aria-label')).toBe('Show 2 more in WS alpha');
		expect(btn('Show 5', group('WS gamma')).getAttribute('aria-label')).toBe('Show 5 in WS gamma');
		expect([...group('WS beta').querySelectorAll('button')].some((b) => /^\s*Show/.test(b.textContent ?? ''))).toBe(false);
		expect(host.textContent).not.toContain('Load more');
	});

	it('a quiet load that replaced the first load and fails shows the error, not an empty list', async () => {
		list.mockReturnValueOnce(new Promise(() => {}));
		app = mount(Page, { target: host });
		flushSync();
		list.mockRejectedValueOnce(new Error('boom'));
		homeHint.fn?.();
		await settle();
		expect(host.textContent).toContain('boom');
		expect(host.querySelector('[data-testid="needs-empty"]')).toBeNull();
	});

	it('the count is never below the rows shown', async () => {
		await mountWith(resp(alpha(1, 2), counts(['alpha', 1])));
		expect(groupCounts()).toEqual([['WS alpha', '2']]);
	});

	it('Show more asks for that workspace only, and fills only that group and its counts', async () => {
		await mountWith(pageOne());
		list.mockResolvedValue(pageOne());
		await click(btn('Simplicity'));
		expect(heading()).toContain('9');
		// The workspace has gained a row since page 1: 4, not 3.
		list.mockResolvedValue(resp(alpha(1, 4, 5, 6), { hidden: 8, degraded: ['alpha'] }));
		await click(btn('Show 2 more'));
		expect(list).toHaveBeenLastCalledWith({ sort: 'simplicity', view: 'active', workspace: 'alpha', limit: 200 });
		expect(refs()).toEqual(['TASK-1', 'TASK-4', 'TASK-5', 'TASK-6', 'TASK-2']);
		expect(groupCounts()).toEqual([
			['WS alpha', '4'],
			['WS beta', '1'],
			['WS gamma', '0 of 5']
		]);
		expect(heading()).toContain('10');
		// hidden and degraded of that answer cover one workspace; neither is shown.
		expect(btn(/^Hidden/).textContent).toContain('(0)');
		expect(host.querySelector('[data-testid="needs-degraded"]')).toBeNull();
	});

	it('Show more in the hidden view sends that view', async () => {
		await mountWith(pageOne());
		await click(btn(/^Hidden/));
		await click(btn('Show 5'));
		expect(list).toHaveBeenLastCalledWith({ sort: 'age', view: 'hidden', workspace: 'gamma', limit: 200 });
	});

	it('a group whose answer holds nothing leaves, and the total follows', async () => {
		await mountWith(pageOne());
		list.mockResolvedValue(resp([]));
		await click(btn('Show 5'));
		expect(order()).toEqual(['WS alpha', 'WS beta']);
		expect(heading()).toContain('4');
	});

	it('an answer with a cursor: the next press continues from it and appends without duplicates', async () => {
		await mountWith(pageOne());
		list.mockResolvedValue(resp(alpha(1, 4), { next_cursor: 'alpha-1', ...counts(['alpha', 3]) }));
		await click(btn('Show 2 more'));
		expect(groupCounts()[0]).toEqual(['WS alpha', '2 of 3']);
		list.mockResolvedValue(resp(alpha(4, 5), counts(['alpha', 3])));
		await click(btn('Show 1 more'));
		expect(list).toHaveBeenLastCalledWith({
			sort: 'age',
			view: 'active',
			workspace: 'alpha',
			limit: 200,
			cursor: 'alpha-1'
		});
		expect(refs()).toEqual(['TASK-1', 'TASK-4', 'TASK-5', 'TASK-2']);
		expect(groupCounts()[0]).toEqual(['WS alpha', '3']);
	});

	it('two groups load at once, and only the pressed button is disabled', async () => {
		await mountWith(pageOne());
		const a = deferred();
		const g = deferred();
		list.mockImplementation((p: Asked) => (p.workspace === 'alpha' ? a.promise : g.promise));
		await click(btn('Show 2 more'));
		expect(btn('Loading…', group('WS alpha')).disabled).toBe(true);
		expect(btn('Show 5').disabled).toBe(false);
		await click(btn('Show 5'));
		g.resolve(resp([row('gamma', 'TASK-8')]));
		await settle();
		expect(groupCounts().at(-1)).toEqual(['WS gamma', '1']);
		expect(btn('Loading…', group('WS alpha')).disabled).toBe(true);
		a.resolve(resp(alpha(1, 4, 5)));
		await settle();
		expect(refs()).toEqual(['TASK-1', 'TASK-4', 'TASK-5', 'TASK-2', 'TASK-8']);
	});

	it('a failed Show more keeps the rows and the button and shows the error; a retry clears it', async () => {
		await mountWith(pageOne());
		list.mockRejectedValueOnce(new Error('offline'));
		await click(btn('Show 2 more'));
		expect(actionErr()?.textContent).toContain('offline');
		expect(refs()).toEqual(['TASK-1', 'TASK-2']);
		expect(groupCounts()[0]).toEqual(['WS alpha', '1 of 3']);
		expect(btn('Show 2 more').disabled).toBe(false);
		list.mockResolvedValueOnce(resp(alpha(1, 4, 5)));
		await click(btn('Show 2 more'));
		expect(actionErr()).toBeNull();
		expect(refs()).toEqual(['TASK-1', 'TASK-4', 'TASK-5', 'TASK-2']);
	});

	it('a sort change while Show more is in flight: the late answer writes nothing', async () => {
		for (const late of ['answer', 'failure']) {
			if (app) unmount(app);
			await mountWith(pageOne());
			const more = deferred();
			list.mockImplementationOnce(() => more.promise);
			await click(btn('Show 2 more'));
			await click(btn('Importance'));
			expect(btn('Show 2 more').disabled).toBe(false);
			if (late === 'answer') more.resolve(resp(alpha(1, 4, 5, 6, 7)));
			else more.reject(new Error('late'));
			await settle();
			expect(refs()).toEqual(['TASK-1', 'TASK-2']);
			expect(groupCounts()[0]).toEqual(['WS alpha', '1 of 3']);
			expect(heading()).toContain('9');
			expect(actionErr()).toBeNull();
		}
	});

	it('a row acted on while Show more is in flight does not come back, and one refetch follows', async () => {
		await mountWith(pageOne());
		const more = deferred();
		list.mockImplementationOnce(() => more.promise);
		await click(btn('Show 2 more'));
		snooze.mockResolvedValue({});
		await click(btn('Dismiss', inRow('TASK-1')));
		const page = deferred();
		list.mockImplementation((p: Asked) => (p.workspace ? Promise.resolve(resp(alpha(4, 5))) : page.promise));
		more.resolve(resp(alpha(1, 4, 5)));
		await settle();
		expect(refs()).toEqual(['TASK-4', 'TASK-5', 'TASK-2']);
		page.resolve(resp([...beta(2), ...alpha(4)], { hidden: 1, ...counts(['alpha', 2], ['beta', 1], ['gamma', 5]) }));
		for (let i = 0; i < 4; i++) await settle();
		expect(pageOneCalls().length).toBe(2);
		expect(refs()).toEqual(['TASK-4', 'TASK-5', 'TASK-2']);
		expect(groupCounts()).toEqual([
			['WS alpha', '2'],
			['WS beta', '1'],
			['WS gamma', '0 of 5']
		]);
		expect(heading()).toContain('8');
	});

	it('every loaded row dismissed while other groups have more: one page-1 refetch, the groups stay', async () => {
		await mountWith(resp(alpha(1), counts(['alpha', 1], ['gamma', 5])));
		snooze.mockResolvedValue({});
		const page = deferred();
		list.mockImplementation(() => page.promise);
		await click(btn('Dismiss', inRow('TASK-1')));
		expect(list).toHaveBeenCalledTimes(2);
		expect(list).toHaveBeenLastCalledWith({ sort: 'age', view: 'active' });
		expect(groupCounts()).toEqual([['WS gamma', '0 of 5']]);
		expect(host.querySelector('[data-testid="needs-empty"]')).toBeNull();
		page.resolve(resp([row('gamma', 'TASK-8')], counts(['gamma', 5])));
		await settle();
		expect(list).toHaveBeenCalledTimes(2);
		expect(groupCounts()).toEqual([['WS gamma', '1 of 5']]);
	});

	describe('order', () => {
		it('clearing the oldest row of the first group leaves the groups where they are', async () => {
			await mountWith(resp([...alpha(1), ...beta(2), ...alpha(3)]));
			snooze.mockResolvedValue({});
			await click(btn('Dismiss', inRow('TASK-1')));
			expect(order()).toEqual(['WS alpha', 'WS beta']);
			expect(refs()).toEqual(['TASK-3', 'TASK-2']);
		});

		it('a quiet refetch in another order moves nothing and adds a new workspace last; a sort change reorders', async () => {
			await mountWith(resp([...alpha(1), ...beta(2)]));
			const moved = resp([row('delta', 'TASK-7'), ...beta(2), ...alpha(1)]);
			list.mockResolvedValue(moved);
			homeHint.fn?.();
			await settle();
			expect(order()).toEqual(['WS alpha', 'WS beta', 'WS delta']);
			await click(btn('Importance'));
			expect(order()).toEqual(['WS delta', 'WS beta', 'WS alpha']);
		});

		it('a sort change superseded by a quiet refetch still reorders', async () => {
			await mountWith(resp([...alpha(1), ...beta(2)]));
			list.mockImplementationOnce(() => new Promise(() => {}));
			await click(btn('Importance'));
			list.mockResolvedValue(resp([...beta(2), ...alpha(1)]));
			homeHint.fn?.();
			await settle();
			expect(order()).toEqual(['WS beta', 'WS alpha']);
		});

		it('a group that left and comes back with Undo takes its old place', async () => {
			await mountWith(resp([...alpha(1), ...beta(2)]));
			notMine.mockResolvedValue({});
			await click(btn('⋯', inRow('TASK-1')));
			await click(btn('Not mine', document.body));
			expect(order()).toEqual(['WS beta']);
			undoNotMine.mockResolvedValue({});
			list.mockResolvedValue(resp([...beta(2), ...alpha(1)]));
			toastStore.toasts[toastStore.toasts.length - 1].action!.onAction();
			await settle();
			expect(order()).toEqual(['WS alpha', 'WS beta']);
		});
	});

	describe('a quiet refetch', () => {
		async function expanded() {
			await mountWith(pageOne());
			list.mockResolvedValueOnce(resp(alpha(1, 4, 5)));
			await click(btn('Show 2 more'));
			expect(refs()).toEqual(['TASK-1', 'TASK-4', 'TASK-5', 'TASK-2']);
			list.mockClear();
		}

		it('asks for page 1 and each expanded group, and keeps the group expanded', async () => {
			await expanded();
			list.mockImplementation(async (p: Asked) => (p.workspace ? resp(alpha(1, 4, 5, 6)) : pageOne()));
			homeHint.fn?.();
			await settle();
			expect(list.mock.calls.map(([p]) => p)).toEqual([
				{ sort: 'age', view: 'active' },
				{ sort: 'age', view: 'active', workspace: 'alpha', limit: 200 }
			]);
			expect(refs()).toEqual(['TASK-1', 'TASK-4', 'TASK-5', 'TASK-6', 'TASK-2']);
			// Counts and total agree even when the two answers differ by a row.
			expect(groupCounts()[0]).toEqual(['WS alpha', '4']);
			expect(heading()).toContain('10');
		});

		it('changes nothing on screen when the group request fails', async () => {
			const warn = vi.spyOn(console, 'warn').mockImplementation(() => {});
			await expanded();
			const before = [refs(), groupCounts(), heading()];
			list.mockImplementation(async (p: Asked) => {
				if (p.workspace) throw new Error('boom');
				return resp(beta(9));
			});
			homeHint.fn?.();
			await settle();
			expect([refs(), groupCounts(), heading()]).toEqual(before);
			expect(host.querySelector('[role="alert"]')).toBeNull();
			warn.mockRestore();
		});

		it('a visible load resets the expansion', async () => {
			await expanded();
			list.mockResolvedValue(pageOne());
			await click(btn('Importance'));
			expect(list).toHaveBeenCalledTimes(1);
			expect(groupCounts()[0]).toEqual(['WS alpha', '1 of 3']);
		});

		it('does not collapse a group that was filled while the refetch was in flight', async () => {
			await mountWith(pageOne());
			const page = deferred();
			list.mockImplementation((p: Asked) => (p.workspace ? Promise.resolve(resp(alpha(1, 4, 5, 6))) : page.promise));
			homeHint.fn?.();
			await settle();
			await click(btn('Show 2 more'));
			page.resolve(pageOne());
			await settle();
			expect(refs()).toEqual(['TASK-1', 'TASK-4', 'TASK-5', 'TASK-6', 'TASK-2']);
			expect(groupCounts()[0]).toEqual(['WS alpha', '4']);
			expect(heading()).toContain('10');
		});
	});

	describe('focus', () => {
		async function press(label: string) {
			const b = btn(label);
			b.focus();
			await click(b);
		}

		it('moves to the first newly shown row', async () => {
			await mountWith(pageOne());
			list.mockResolvedValue(resp(alpha(1, 4, 5)));
			await press('Show 2 more');
			expect(document.activeElement).toBe(inRow('TASK-4').querySelector('a.title'));
		});

		it('moves there too when the browser dropped focus from the disabled button', async () => {
			await mountWith(pageOne());
			const more = deferred();
			list.mockImplementationOnce(() => more.promise);
			await press('Show 2 more');
			(document.activeElement as HTMLElement).blur();
			expect(document.activeElement).toBe(document.body);
			more.resolve(resp(alpha(1, 4, 5)));
			await settle();
			expect(document.activeElement).toBe(inRow('TASK-4').querySelector('a.title'));
		});

		it('leaves focus alone when the person moved it elsewhere', async () => {
			await mountWith(pageOne());
			const more = deferred();
			list.mockImplementationOnce(() => more.promise);
			await press('Show 2 more');
			const elsewhere = btn('Importance');
			elsewhere.focus();
			more.resolve(resp(alpha(1, 4, 5)));
			await settle();
			expect(document.activeElement).toBe(elsewhere);
		});

		it('returns to the button after a failure', async () => {
			await mountWith(pageOne());
			const more = deferred();
			list.mockImplementationOnce(() => more.promise);
			await press('Show 2 more');
			(document.activeElement as HTMLElement).blur();
			more.reject(new Error('offline'));
			await settle();
			expect(document.activeElement).toBe(btn('Show 2 more'));
		});
	});
});

it('keeps independent context through a quiet refresh and drops it when a row leaves', async () => {
	const rows = () => [row('one', 'TASK-1'), row('two', 'TASK-1')];
	itemGet.mockImplementation(async ws => ({ content: `Opening from ${ws}` }));
	await mountWith(resp(rows()));
	const toggles = () => [...host.querySelectorAll<HTMLButtonElement>('button[aria-controls][aria-expanded]')];
	expect(toggles()).toHaveLength(2);
	const [one, two] = toggles();
	expect(one.getAttribute('aria-controls')).not.toBe(two.getAttribute('aria-controls'));
	await click(one);
	await click(two);
	async function refresh(next: ReturnType<typeof rows>) {
		list.mockResolvedValue(resp(next));
		homeHint.fn?.();
		await settle();
	}
	await refresh(rows());
	expect(host).toHaveTextContent('Opening from one');
	expect(host).toHaveTextContent('Opening from two');
	expect(itemGet).toHaveBeenCalledTimes(2);
	await refresh(rows().slice(1));
	await refresh(rows());
	expect(host).not.toHaveTextContent('Opening from one');
	expect(host).toHaveTextContent('Opening from two');
	expect(snooze).not.toHaveBeenCalled();
	expect(notMine).not.toHaveBeenCalled();
});

describe('needs page: a failed load and the recovery signal', () => {
	beforeEach(() => __resetConnectivityForTests());

	async function mountFailed(error: Error) {
		list.mockRejectedValueOnce(error);
		await mountWith(resp([row('alpha', 'TASK-1')]));
		expect(host).toHaveTextContent(error.message);
		expect(list).toHaveBeenCalledTimes(1);
	}

	it('loads once more and shows the rows', async () => {
		await mountFailed(new Error('offline'));
		signalRecovered();
		await settle();
		expect(refs()).toEqual(['TASK-1']);
		expect(list).toHaveBeenCalledTimes(2);
	});

	it('leaves shown rows alone', async () => {
		await mountWith(resp([row('alpha', 'TASK-1')]));
		signalRecovered();
		await settle();
		expect(refs()).toEqual(['TASK-1']);
		expect(list).toHaveBeenCalledTimes(1);
	});

	it('does not ask again after a refusal', async () => {
		await mountFailed(Object.assign(new Error('Forbidden'), { code: 'forbidden' }));
		signalRecovered();
		await settle();
		expect(list).toHaveBeenCalledTimes(1);
	});
});
