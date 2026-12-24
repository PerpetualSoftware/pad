// TASK-5254: the shorter dashboard on phones. The real breakpoint store runs
// here over a controllable matchMedia, so a leg can rotate the device under the
// mounted page. Sizes and tap areas are measured in e2e/task-5254-dashboard.spec.ts.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, within } from '@testing-library/svelte';
import { tick } from 'svelte';

type Device = 'desktop' | 'phone' | 'phone-landscape' | 'phone-landscape-narrow' | 'narrow-desktop';

const mocks = vi.hoisted(() => {
	const mobile = '(max-width: 768px)';
	const coarse = '(pointer: coarse)';
	const phone = '(pointer: coarse) and (max-width: 640px), (pointer: coarse) and (max-height: 480px)';
	const matching: Record<string, string[]> = {
		desktop: [],
		'narrow-desktop': [mobile],
		phone: [mobile, coarse, phone],
		// Wider than 768px: the desktop chrome, so no bottom bar.
		'phone-landscape': [coarse, phone],
		'phone-landscape-narrow': [mobile, coarse, phone],
	};
	let device = 'desktop';
	const lists = new Map<string, { matches: boolean; listeners: Set<(e: { matches: boolean }) => void> }>();
	window.matchMedia = ((query: string) => {
		let list = lists.get(query);
		if (!list) {
			list = { matches: matching[device].includes(query), listeners: new Set() };
			lists.set(query, list);
		}
		const l = list;
		return {
			get matches() { return l.matches; },
			media: query,
			addEventListener: (_: string, cb: (e: { matches: boolean }) => void) => l.listeners.add(cb),
			removeEventListener: (_: string, cb: (e: { matches: boolean }) => void) => l.listeners.delete(cb),
		};
	}) as unknown as typeof window.matchMedia;
	return {
		setDevice(next: string) {
			device = next;
			for (const [query, list] of lists) {
				const matches = matching[next].includes(query);
				if (matches === list.matches) continue;
				list.matches = matches;
				for (const cb of list.listeners) cb({ matches });
			}
		},
		itemEvents: new Set<(e: Record<string, unknown>) => void>(),
		syncs: new Set<(r: Record<string, unknown>) => void>(),
		identityResets: new Set<() => void>(),
		authenticated: true,
		board: {} as Record<string, unknown>,
	};
});

vi.mock('$app/state', async () => ({ page: (await import('../../../test/mocks/reactivePage.svelte')).page }));
vi.mock('#lib/stores/auth.svelte.ts', () => ({
	authStore: {
		identityEpoch: 0,
		userId: 'u1',
		get authenticated() { return mocks.authenticated; },
		user: { id: 'u1', name: 'A', email: 'a@example.com' },
		mcpPublicUrl: '',
		identityFence: () => () => true,
		onIdentityChange: (cb: () => void) => {
			mocks.identityResets.add(cb);
			return () => mocks.identityResets.delete(cb);
		},
	},
}));
vi.mock('#lib/api/client.ts', () => ({
	api: {
		dashboard: { get: vi.fn(async () => mocks.board) },
		collections: { list: vi.fn(async () => COLLECTIONS) },
		catchUp: { get: vi.fn(async () => CATCH_UP) },
		workspaces: { claimCode: vi.fn(async () => ({ code: 'x', expires_at: '' })) },
	},
	PadApiError: class PadApiError extends Error {},
}));
vi.mock('#lib/services/sse.svelte.ts', () => ({
	sseService: {
		status: 'connected',
		onItemEvent: (cb: (e: Record<string, unknown>) => void) => {
			mocks.itemEvents.add(cb);
			return () => mocks.itemEvents.delete(cb);
		},
	},
}));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: {
		setCurrent: vi.fn(async () => {}),
		get current() { return { id: 'w1', slug: 'ws', name: 'WS' }; },
		get isOwner() { return true; },
		get membershipKnown() { return true; },
		get currentRole() { return 'owner'; },
		get workspaces() { return []; },
		canEditCollection: () => true,
		loadAll: vi.fn(async () => {}),
	},
}));
vi.mock('#lib/services/sync.svelte.ts', () => ({
	syncService: {
		onSync: (cb: (r: Record<string, unknown>) => void) => {
			mocks.syncs.add(cb);
			return () => mocks.syncs.delete(cb);
		},
	},
}));
vi.mock('#lib/stores/ui.svelte.ts', () => ({
	uiStore: {
		get connectAfterNavigateSlug() { return null; },
		consumeConnectAfterNavigate() {},
		requestQuickAdd() {},
	},
}));
vi.mock('#lib/stores/collections.svelte.ts', () => ({ collectionStore: { loadCollections: vi.fn() } }));
vi.mock('#lib/stores/title.svelte.ts', () => ({ titleStore: { setPageTitle() {} } }));
vi.mock('#lib/scroll/restore.svelte.ts', () => ({
	createScrollRestoration: () => ({ snapshot: { capture: () => null, restore: () => {} } }),
}));

import { page } from '$app/state';
import DashboardPage from './+page.svelte';

const AT = '2026-10-11T00:00:00Z';
const COLLECTIONS = [
	{ id: 'c1', slug: 'tasks', name: 'Tasks', icon: '✓', sort_order: 1, is_system: false, schema: '{"fields":[]}', settings: '{}' },
	{ id: 'c2', slug: 'ideas', name: 'Ideas', icon: '💡', sort_order: 2, is_system: false, schema: '{"fields":[]}', settings: '{}' },
];
const section = { total: 0, lines: [] };
const CATCH_UP = {
	window: { since: AT, has_cursor: true, capped_at_ceiling: false },
	needs_you: section, finished: section, new_and_reopened: section, comments: section,
	agents: { total: 0, groups: [] },
};

const times = <T,>(n: number, make: (i: number) => T) => Array.from({ length: n }, (_, i) => make(i + 1));
const item = (slug: string) => ({ slug, title: `Title ${slug}`, collection_slug: 'tasks', collection_icon: '✓', status: 'in-progress', updated_at: AT });

function board(over: Record<string, unknown> = {}) {
	return {
		summary: { total_items: 30, by_collection: { tasks: { open: 7 } } },
		active_items: times(9, (i) => item(`act-${i}`)),
		starred_items: times(8, (i) => item(`star-${i}`)),
		active_plans: times(7, (i) => ({ slug: `plan-${i}`, title: `Plan ${i}`, progress: 10, done_count: 1, task_count: 10 })),
		attention: times(8, (i) => ({ type: 'stalled', item_slug: `att-${i}`, item_title: `Att ${i}`, collection: 'tasks', reason: 'Stalled' })),
		recent_activity: times(12, (i) => ({ action: 'updated', actor: 'user', actor_name: 'A', item_title: `Change ${i}`, item_slug: `chg-${i}`, collection_slug: 'tasks', created_at: AT })),
		suggested_next: times(3, (i) => ({ item_slug: `next-${i}`, item_title: `Next ${i}`, collection: 'tasks', reason: 'High priority' })),
		has_agent_activity: false,
		needs_onboarding: false,
		degraded: false,
		degraded_sections: [],
		...over,
	};
}

async function flush() {
	for (let i = 0; i < 12; i++) {
		await Promise.resolve();
		await tick();
	}
}

async function mount(device: Device, over: Record<string, unknown> = {}) {
	mocks.setDevice(device);
	mocks.board = board(over);
	page.params = { username: 'dave', workspace: 'ws' };
	page.url = new URL('http://localhost/dave/ws');
	const r = render(DashboardPage);
	await flush();
	return r.container as HTMLElement;
}

async function rotate(device: Device) {
	mocks.setDevice(device);
	await flush();
}

/** The section carrying this label. */
function sectionOf(c: HTMLElement, label: string): HTMLElement {
	const found = Array.from(c.querySelectorAll('.section-label')).filter((e) => e.textContent?.trim() === label);
	expect(found, `one "${label}" section`).toHaveLength(1);
	return found[0]!.closest('section') as HTMLElement;
}

const ROWS: Record<string, string> = {
	'Needs Attention': '.attention-card',
	'Active Work': '.active-card',
	'⭐ Starred': '.active-card',
	'Active Plans': '.plan-row',
	'Recent Activity': '.activity-row',
};
const rows = (c: HTMLElement, label: string) => sectionOf(c, label).querySelectorAll(ROWS[label]!).length;
const counts = (c: HTMLElement) => Object.fromEntries(Object.keys(ROWS).map((l) => [l, rows(c, l)]));
const toggle = (c: HTMLElement, label: string) => sectionOf(c, label).querySelector<HTMLButtonElement>('.show-all-btn');
const slugs = (c: HTMLElement) => Array.from(sectionOf(c, 'Active Work').querySelectorAll('.active-card')).map((a) => a.getAttribute('href')!.split('/').pop());

/** Section labels in document order, with the catch-up card in its place. */
const order = (c: HTMLElement) =>
	Array.from(c.querySelectorAll('.section-label, [data-testid="catch-up-card"]')).map((e) =>
		e.matches('[data-testid]') ? 'Catch up' : e.textContent?.trim(),
	);

beforeEach(() => {
	vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval'] });
	localStorage.clear();
	mocks.authenticated = true;
});
afterEach(() => {
	cleanup();
	vi.useRealTimers();
});

describe('row caps', () => {
	it('phone: every list is short, and the badges keep the full count', async () => {
		const c = await mount('phone');
		expect(counts(c)).toEqual({ 'Needs Attention': 3, 'Active Work': 4, '⭐ Starred': 3, 'Active Plans': 3, 'Recent Activity': 5 });
		expect(sectionOf(c, 'Needs Attention').querySelector('.section-badge')?.textContent).toBe('8');
		expect(sectionOf(c, 'Active Work').querySelector('.section-badge')?.textContent).toBe('9');
		expect(sectionOf(c, '⭐ Starred').querySelector('.section-badge')?.textContent).toBe('8');
	});

	it.each(['desktop', 'narrow-desktop'] as const)('%s: the counts and toggles are unchanged', async (device) => {
		const c = await mount(device);
		expect(counts(c)).toEqual({ 'Needs Attention': 6, 'Active Work': 9, '⭐ Starred': 8, 'Active Plans': 5, 'Recent Activity': 10 });
		expect(Array.from(c.querySelectorAll('.show-all-btn')).map((b) => b.textContent?.trim())).toEqual(['Show all (8)', 'Show all (7)']);
		expect(slugs(c)).toEqual(times(9, (i) => `act-${i}`));
	});

	it('phone: a list at its cap has no toggle', async () => {
		const b = board();
		const c = await mount('phone', {
			attention: b.attention.slice(0, 3),
			active_items: b.active_items.slice(0, 4),
			starred_items: b.starred_items.slice(0, 3),
			active_plans: b.active_plans.slice(0, 3),
			recent_activity: b.recent_activity.slice(0, 5),
		});
		expect(counts(c)).toEqual({ 'Needs Attention': 3, 'Active Work': 4, '⭐ Starred': 3, 'Active Plans': 3, 'Recent Activity': 5 });
		expect(c.querySelectorAll('.show-all-btn')).toHaveLength(0);
	});
});

describe('toggles on a phone', () => {
	it.each([
		['Needs Attention', 3, 8],
		['Active Work', 4, 9],
		['⭐ Starred', 3, 8],
		['Active Plans', 3, 7],
		// 12 entries, but expanding shows 10: the label says 10.
		['Recent Activity', 5, 10],
	])('%s: expands from %i to %i rows and back', async (label, capped, all) => {
		const c = await mount('phone');
		const button = toggle(c, label)!;
		expect(button).not.toBeNull();
		expect(button).toHaveAttribute('aria-expanded', 'false');
		expect(button.textContent?.trim()).toBe(`Show all (${all})`);
		await fireEvent.click(button);
		expect(rows(c, label)).toBe(all);
		expect(button).toHaveAttribute('aria-expanded', 'true');
		expect(button.textContent?.trim()).toBe('Show fewer');
		await fireEvent.click(button);
		expect(rows(c, label)).toBe(capped);
	});

	it('a short activity list is labeled with the rows it has', async () => {
		const c = await mount('phone', { recent_activity: board().recent_activity.slice(0, 7) });
		expect(toggle(c, 'Recent Activity')?.textContent?.trim()).toBe('Show all (7)');
	});

	it('only attention and plans are saved', async () => {
		const c = await mount('phone');
		for (const label of Object.keys(ROWS)) await fireEvent.click(toggle(c, label)!);
		const saved = Array.from({ length: localStorage.length }, (_, i) => localStorage.key(i)!).filter((k) => k.startsWith('pad:dashboard-expanded'));
		expect(saved.sort()).toEqual(['pad:dashboard-expanded:ws:attention', 'pad:dashboard-expanded:ws:plans']);
	});

	it('starred and recent activity keep their View all link', async () => {
		const c = await mount('phone');
		expect(within(sectionOf(c, '⭐ Starred')).getByRole('link', { name: 'View all' })).toHaveAttribute('href', '/dave/ws/starred');
		expect(within(sectionOf(c, 'Recent Activity')).getByRole('link', { name: 'View all' })).toHaveAttribute('href', '/dave/ws/activity');
	});

	const unsaved = ['Active Work', '⭐ Starred', 'Recent Activity'];

	it('a workspace change collapses the lists whose state is not saved', async () => {
		const c = await mount('phone');
		for (const label of unsaved) await fireEvent.click(toggle(c, label)!);
		page.params = { username: 'dave', workspace: 'other' };
		await flush();
		expect(counts(c)).toMatchObject({ 'Active Work': 4, '⭐ Starred': 3, 'Recent Activity': 5 });
	});

	it('an identity change collapses them too', async () => {
		const c = await mount('phone');
		for (const label of unsaved) await fireEvent.click(toggle(c, label)!);
		for (const reset of mocks.identityResets) reset();
		await flush();
		expect(counts(c)).toMatchObject({ 'Active Work': 4, '⭐ Starred': 3, 'Recent Activity': 5 });
	});
});

describe('just-created items', () => {
	/** Onboarding ends with these items on the board; a sync then brings `later`. */
	async function onboard(device: Device, created: string[], later: string[]) {
		const c = await mount(device, { needs_onboarding: true, active_items: [] });
		mocks.board = board({ active_items: created.map(item) });
		for (const cb of mocks.itemEvents) cb({ type: 'item_created' });
		await vi.advanceTimersByTimeAsync(400);
		await flush();
		mocks.board = board({ active_items: later.map(item) });
		for (const cb of mocks.syncs) cb({ workspace: 'ws', type: 'full' });
		await flush();
		return c;
	}
	const LATER = ['a', 'b', 'c', 'd', 'e', 'new-1', 'new-2'];

	it('phone: they come first, so the cap never hides them', async () => {
		const c = await onboard('phone', ['new-1', 'new-2'], LATER);
		expect(slugs(c)).toEqual(['new-1', 'new-2', 'a', 'b']);
		expect(c.querySelectorAll('.just-created')).toHaveLength(2);
	});

	it('phone: more of them than the cap are all shown', async () => {
		const created = times(6, (i) => `new-${i}`);
		const c = await onboard('phone', created, ['a', ...created]);
		expect(slugs(c)).toEqual(created);
		expect(toggle(c, 'Active Work')?.textContent?.trim()).toBe('Show all (7)');
	});

	it('desktop: the server order stands', async () => {
		expect(slugs(await onboard('desktop', ['new-1', 'new-2'], LATER))).toEqual(LATER);
	});
});

describe('Up Next', () => {
	const REST = ['Active Work', '⭐ Starred', 'Active Plans', 'Collections'];

	it('phone: directly after the catch-up card, once', async () => {
		const c = await mount('phone');
		expect(order(c)).toEqual(['Needs Attention', 'Catch up', 'Up Next', ...REST, 'Recent Activity']);
		expect(c.querySelectorAll('.suggested-card')).toHaveLength(3);
	});

	it('desktop: after the collections, once', async () => {
		const c = await mount('desktop');
		expect(order(c)).toEqual(['Needs Attention', 'Catch up', ...REST, 'Up Next', 'Recent Activity']);
		expect(c.querySelectorAll('.suggested-card')).toHaveLength(3);
	});

	it('no suggestions: no section on a phone', async () => {
		expect(order(await mount('phone', { suggested_next: [] }))).not.toContain('Up Next');
	});
});

describe('header create buttons', () => {
	const names = (c: HTMLElement) => Array.from(c.querySelectorAll('.dash-header button')).map((b) => b.textContent?.trim());
	const BOTH = ['💡 New Idea', '+ New Task'];

	it.each([
		['phone', []],
		['phone-landscape-narrow', []],
		['phone-landscape', BOTH],
		['desktop', BOTH],
		['narrow-desktop', BOTH],
	] as Array<[Device, string[]]>)('%s: %j', async (device, expected) => {
		expect(names(await mount(device))).toEqual(expected);
	});

	it('phone without the bottom bar (no session): kept', async () => {
		mocks.authenticated = false;
		expect(names(await mount('phone'))).toEqual(BOTH);
	});
});

describe('rotation', () => {
	it('the layout follows the device, and an expanded list stays expanded', async () => {
		const c = await mount('phone');
		await fireEvent.click(toggle(c, 'Active Work')!);
		await fireEvent.click(toggle(c, 'Recent Activity')!);
		await fireEvent.click(toggle(c, 'Needs Attention')!);
		await rotate('desktop');
		expect(order(c).indexOf('Up Next')).toBeGreaterThan(order(c).indexOf('Collections'));
		expect(counts(c)).toEqual({ 'Needs Attention': 8, 'Active Work': 9, '⭐ Starred': 8, 'Active Plans': 5, 'Recent Activity': 10 });
		await rotate('phone');
		expect(order(c)[2]).toBe('Up Next');
		expect(counts(c)).toEqual({ 'Needs Attention': 8, 'Active Work': 9, '⭐ Starred': 3, 'Active Plans': 3, 'Recent Activity': 10 });
	});
});
