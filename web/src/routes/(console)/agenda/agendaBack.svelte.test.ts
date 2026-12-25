import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import { flushSync } from 'svelte';
import { navigating, page } from '../../../test/mocks/app-state-reactive.svelte.ts';
import { history } from '../../../test/mocks/app-navigation-history.svelte.ts';
import type { AgendaPlace } from './agendaPlace';

/** TASK-5315: Back to the Agenda loads once, for the range and day it was left with. */
const h = vi.hoisted(() => ({ agenda: vi.fn(), user: { id: 'user-a', timezone: 'UTC' }, groups: vi.fn(), signal: null as null | { set(key: string, value: number): unknown } }));
vi.mock('$app/state', () => import('../../../test/mocks/app-state-reactive.svelte.ts'));
vi.mock('$app/navigation', () => import('../../../test/mocks/app-navigation-history.svelte.ts'));
vi.mock('#lib/components/home/HomePaneHost.svelte', () => import('#lib/components/home/__fixtures__/HomePaneHostStub.svelte'));
vi.mock('#lib/stores/homeOverview.svelte.ts', () => ({ homeOverview: { arrive: vi.fn() } }));
vi.mock('#lib/api/client.ts', () => ({ api: {
	getMyAgenda: h.agenda, getMyAgendaCounts: async () => ({ counts: [] }), workspaceGroups: { list: h.groups }, workspaces: { list: async () => [] }
} }));
vi.mock('#lib/stores/auth.svelte.ts', async () => {
	const { SvelteMap } = await import('svelte/reactivity');
	const signal = new SvelteMap<string, number>();
	h.signal = signal;
	return { authStore: { get user() { signal.get('auth'); return h.user; }, identityEpoch: 0, identityFence: () => () => true, onIdentityChange: () => () => {} } };
});
import Agenda from './+page.svelte';

const MODE = 'pad-agenda-mode:user-a';
const response = (extra = {}) => ({ from: '', to: '', tz: 'UTC', entries: [], window_complete: true, priority_list: [], priority_list_complete: true, waiting_on: [], waiting_on_complete: true, no_date: [], no_date_complete: true, ...extra });
const settle = async () => {
	for (let i = 0; i < 3; i++) await new Promise((r) => setTimeout(r, 0));
	flushSync();
};
const windows = () => h.agenda.mock.calls.map(([from, to]) => `${from.slice(0, 10)} ${to.slice(0, 10)}`);
const stored = (place: Partial<AgendaPlace> | unknown, user = 'user-a') => ({ 'agenda-place': { user, place } });
const chosen = () => document.querySelector('button[data-strip-day][aria-pressed="true"]')?.getAttribute('data-strip-day');
const today = (iso: string) => vi.spyOn(Date, 'now').mockReturnValue(Date.parse(iso));

async function back(values: Record<string, unknown>) {
	h.agenda.mockClear();
	history.pop();
	render(Agenda);
	await settle();
	expect(windows(), 'nothing is asked before the restore').toEqual([]);
	history.popped(values);
	await settle();
}

beforeEach(() => {
	localStorage.clear();
	h.user = { id: 'user-a', timezone: 'UTC' };
	h.agenda.mockReset().mockImplementation(async () => response());
	h.groups.mockReset().mockResolvedValue({ groups: [{ id: 'all', name: 'All', kind: 'all', workspace_ids: [] }] });
	navigating.type = null;
	history.arriveIdle(null);
	window.history.replaceState({}, '', '/agenda');
	page.url = new URL(window.location.href);
	today('2026-11-05T12:00:00Z');
	vi.spyOn(window, 'scrollTo').mockImplementation(() => {});
});
afterEach(() => {
	cleanup();
	vi.restoreAllMocks();
});

describe('Back to the Agenda', () => {
	it('loads once, with the range and day that were on screen, and keeps the preference', async () => {
		localStorage.setItem(MODE, 'day');
		render(Agenda);
		await settle();
		await fireEvent.click(document.querySelector('button[data-strip-day="2026-11-08"]')!);
		await settle();
		const values = history.leave();
		cleanup();
		localStorage.setItem(MODE, 'month');

		await back(values);
		expect(windows()).toEqual(['2026-11-08 2026-11-09']);
		expect(chosen()).toBe('2026-11-08');
		expect(document.querySelector('button[data-strip-day]')!.getAttribute('data-strip-day'), 'the strip holds').toBe('2026-11-05');
		expect(localStorage.getItem(MODE)).toBe('month');
	});

	it('loads once when a layout renders the page after the navigation', async () => {
		localStorage.setItem(MODE, 'month');
		history.arriveIdle(stored({ mode: 'day', day: '2026-11-08', stripAnchor: '2026-11-05' }));
		render(Agenda);
		await settle();
		expect(windows()).toEqual(['2026-11-08 2026-11-09']);
		expect(chosen()).toBe('2026-11-08');
	});

	it('keeps no chosen day as today, on a later date too', async () => {
		localStorage.setItem(MODE, 'day');
		render(Agenda);
		await settle();
		const values = history.leave();
		expect((values['agenda-place'] as { place: AgendaPlace }).place.day).toBe('');
		cleanup();
		today('2026-11-06T12:00:00Z');
		await back(values);
		expect(windows()).toEqual(['2026-11-06 2026-11-07']);
	});

	it('reads on through the rest when that had been asked for, once', async () => {
		h.agenda.mockImplementation(async (from: string) => response(from.startsWith('2026-11-08') ? { next_from: '2026-11-08T15:00:00Z', window_complete: false } : {}));
		h.agenda.mockResolvedValueOnce(response({ next_from: '2026-11-08T15:00:00Z', window_complete: false }));
		await back(stored({ mode: 'day', day: '2026-11-08', rest: true }));
		expect(h.agenda.mock.calls[0][0]).toMatch(/^2026-11-08T00/);
		expect(h.agenda.mock.calls[1][0]).toBe('2026-11-08T15:00:00Z');
		// Another day does not.
		h.agenda.mockClear();
		await fireEvent.click(screen.getByRole('button', { name: 'Next day' }));
		await settle();
		expect(h.agenda).toHaveBeenCalledTimes(1);
	});

	it.each([['another user', stored({ mode: 'month', day: '2026-12-01' }, 'user-b')], ['an older shape', stored({ day: '2026-12-01' })], ['a bare value', { 'agenda-place': 412 }]])(
		'starts at the defaults for %s', async (_name, values) => {
			await back(values);
			expect(windows()).toEqual(['2026-11-05 2026-11-12']);
		});

	it('keeps nothing for a user who signs in on the page', async () => {
		await back(stored({ mode: 'day', day: '2026-11-08', stripAnchor: '2026-11-05', surface: 'list', top: 90 }));
		expect(chosen()).toBe('2026-11-08');
		h.user = { id: 'user-b', timezone: 'UTC' };
		expect(history.leave()['agenda-place'], 'before the page has caught up').toBeNull();
		h.signal!.set('auth', 1);
		await settle();
		expect(history.leave()['agenda-place']).toMatchObject({ user: 'user-b', place: { mode: 'week', day: '', stripAnchor: '', surface: 'agenda' } });
	});

	it('a link to a day wins on a fresh visit', async () => {
		window.history.replaceState({}, '', '/agenda?day=2026-11-20');
		page.url = new URL(window.location.href);
		render(Agenda);
		await settle();
		expect(windows()).toEqual(['2026-11-20 2026-11-27']);
	});
});

/** TASK-5322: the Outstanding panel comes back as it was left. */
describe('Back to the Outstanding panel', () => {
	const work = (n: number) => ({
		type: 'schedule', item_ref: `T-${n}`, item_title: `Work ${n}`, collection: 'tasks', workspace: 'w', workspace_name: 'W', owner_username: 'a',
		schedule_id: `s${n}`, roles: {}, roles_origin: 'native', rank: 'normal', reason: 'outstanding'
	});
	const rows = (count: number) => Array.from({ length: count }, (_, n) => work(n));
	const tab = () => document.querySelector('.outstanding [role="tab"][aria-selected="true"]')?.textContent?.replace(/\s+/g, ' ').trim();
	const count = () => document.querySelectorAll('.outstanding li').length;
	const kept = () => (history.leave()['agenda-place'] as { place: AgendaPlace }).place;
	const week = { mode: 'week', day: '', stripAnchor: '', surface: 'agenda', surfaceScroll: { agenda: 0, list: 0 }, rest: false, top: 0 };
	beforeEach(() => h.agenda.mockImplementation(async () => response({ priority_list: rows(14), no_date: rows(3) })));

	it('shows the tab that was open', async () => {
		render(Agenda);
		await settle();
		await fireEvent.click(screen.getByRole('tab', { name: /^No date/ }));
		const values = history.leave();
		cleanup();
		await back(values);
		expect(tab()).toBe('No date 3');
	});

	it('shows the whole list that was open', async () => {
		render(Agenda);
		await settle();
		expect(count()).toBe(12);
		await fireEvent.click(screen.getByRole('button', { name: 'Show all' }));
		const values = history.leave();
		cleanup();
		await back(values);
		expect(count()).toBe(14);
	});

	it('starts another week at the defaults, as before', async () => {
		await back(stored({ ...week, tab: 'none', all: true }));
		expect(tab()).toBe('No date 3');
		await fireEvent.click(screen.getByRole('button', { name: 'Next week' }));
		await settle();
		expect([tab(), count()]).toEqual(['By priority 14', 12]);
	});

	it('starts at the defaults for a place stored before this, for another user, and for one who signs in', async () => {
		await back(stored(week));
		expect([tab(), count()]).toEqual(['By priority 14', 12]);
		cleanup();
		await back(stored({ ...week, tab: 'none', all: true }, 'user-b'));
		expect([tab(), count()]).toEqual(['By priority 14', 12]);
		cleanup();
		await back(stored({ ...week, tab: 'none', all: true }));
		h.user = { id: 'user-b', timezone: 'UTC' };
		h.signal!.set('auth', 2);
		await settle();
		expect(kept()).toMatchObject({ tab: 'priority', all: false });
		expect([tab(), count()]).toEqual(['By priority 14', 12]);
	});
});
