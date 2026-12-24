// The phone bottom bar: Home, Workspace, plus, Recent, Search for everyone, whatever
// the Chat setting (TASK-5303). Activity is in the Workspace sheet; Chat and its unread
// count are in the account menu (AccountButton.svelte.test.ts).
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, cleanup } from '@testing-library/svelte';
import { tick, flushSync } from 'svelte';
import { cs, parked, chatSurfaceMock } from './chatSurfaceMock.fixture.svelte';

const h = vi.hoisted(() => ({ chatOn: true, resets: [] as (() => void)[] }));
vi.mock('#lib/stores/auth.svelte.ts', () => ({ authStore: {
 authenticated: true, userId: 'user-a', user: { timezone: 'UTC' },
 identityFence: () => () => true, onIdentityChange: (reset: () => void) => { h.resets.push(reset); return () => {}; }
} }));
vi.mock('#lib/api/client.ts', () => ({ api: {
 needs: { list: vi.fn(async () => ({ rows: [], total: 7, hidden: 0, workspaces: [] })) },
 getMyAgenda: vi.fn(async () => ({ entries: [], priority_list: [] }))
} }));
vi.mock('$app/state', async () => await import('./youNavPage.fixture.svelte'));
vi.mock('$app/navigation', () => ({ goto: vi.fn(), afterNavigate: vi.fn() }));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: { current: { slug: 'ws', owner_username: 'u', name: 'WS' } }
}));
vi.mock('#lib/stores/ui.svelte.ts', () => ({
	uiStore: {
		isMobile: true,
		keyboardVisible: false,
		searchOpen: false,
		closeSearch: vi.fn(),
		openSearch: vi.fn()
	}
}));
vi.mock('#lib/components/layout/QuickCaptureSheet.svelte', async () => await import('./bottomNavSheetStub.fixture.svelte'));
vi.mock('#lib/components/layout/WorkspaceSheet.svelte', async () => await import('./bottomNavSheetStub.fixture.svelte'));
vi.mock('#lib/stores/chatSurface.svelte.ts', async () => ({
	chatSurface: (await import('./chatSurfaceMock.fixture.svelte')).chatSurfaceMock
}));
vi.mock('#lib/stores/chatSetting.svelte.ts', () => ({
	chatSetting: {
		get enabled() {
			return h.chatOn;
		}
	}
}));

import BottomNav from './BottomNav.svelte';
import { page } from '$app/state';
import { goto } from '$app/navigation';
import { workspaceStore } from '#lib/stores/workspace.svelte.ts';
import { api } from '#lib/api/client.ts';
import { homeOverview } from '#lib/stores/homeOverview.svelte.ts';
import { recentVisit } from '#lib/stores/recentVisit.svelte.ts';
import { chatStore } from '#lib/stores/chat.svelte.ts';

const slots = () => [...document.querySelectorAll<HTMLElement>('.bottom-nav .bn-item')];
const slot = (text: string) => slots().find((b) => (b.getAttribute('aria-label') ?? b.textContent ?? '').includes(text))!;
const names = () => slots().map((b) => b.getAttribute('aria-label') ?? b.querySelector('.bn-label')?.textContent);
const lit = () => slots().filter((b) => b.classList.contains('active')).map((b) => b.querySelector('.bn-label')?.textContent);
const current = () => slots().filter((b) => b.getAttribute('aria-current') === 'page').map((b) => b.querySelector('.bn-label')?.textContent);
const workspaceSlot = () => slot('Workspace');

beforeEach(() => {
	cleanup();
	h.chatOn = true;
	h.resets.forEach(reset => reset());
	vi.clearAllMocks();
	page.url = new URL('http://localhost/u/ws');
	page.params = {};
	(workspaceStore as { current: unknown }).current = { slug: 'ws', owner_username: 'u', name: 'WS' };
	cs.open = false;
	parked.length = 0;
	chatSurfaceMock.open.mockClear();
	chatSurfaceMock.closeThen.mockClear();
	chatStore.unreadTotal = 0;
});
afterEach(() => {
	cleanup();
	chatStore.unreadTotal = 0;
});

describe('BottomNav slots', () => {
	it.each([true, false])('are Home, Workspace, Quick capture, Recent, Search with Chat on = %s', async (chatOn) => {
		h.chatOn = chatOn;
		render(BottomNav);
		await tick();
		expect(names()).toEqual(['Home', 'Workspace', 'Quick capture', 'Recent', 'Search']);
		const children = [...document.querySelector('.bottom-nav')!.children];
		expect(children).toHaveLength(5);
		expect(children[2].classList.contains('bn-capture')).toBe(true);
		expect(document.querySelector('.bn-spacer, [data-chat-spacer], [data-chat-slot]')).toBeNull();
		expect(document.querySelector('.bottom-nav a[href$="/activity"]')).toBeNull();
		expect(document.querySelector('.bottom-nav')!.textContent).not.toMatch(/Activity|Chat/);
	});

	it('Workspace is lit on the activity page', async () => {
		page.url = new URL('http://localhost/u/ws/activity');
		render(BottomNav);
		await tick();
		expect(slot('Workspace').classList.contains('active')).toBe(true);
	});

	it('renders inline SVG line glyphs with no emoji and preserves accessible names', async () => {
		chatStore.unreadTotal = 3;
		homeOverview.needs = { rows: [], total: 4, hidden: 0, workspaces: [] };
		render(BottomNav);
		await tick();

		const nav = document.querySelector<HTMLElement>('.bottom-nav')!;
		expect(nav.textContent).not.toMatch(/\p{Extended_Pictographic}/u);
		expect(nav.textContent).not.toContain('＋');

		const svgs = [...nav.querySelectorAll('svg')];
		expect(svgs).toHaveLength(4); // Home, plus, Recent, Search
		const strokeWidths = new Set<string | null>();
		for (const svg of svgs) {
			expect(svg.getAttribute('aria-hidden')).toBe('true');
			expect(svg.getAttribute('width')).toBe('24');
			expect(svg.getAttribute('height')).toBe('24');
			expect(svg.getAttribute('viewBox')).toBe('0 0 24 24');
			expect(svg.getAttribute('fill')).toBe('none');
			expect(svg.getAttribute('stroke')).toBe('currentColor');
			expect(svg.getAttribute('stroke-linecap')).toBe('round');
			expect(svg.getAttribute('stroke-linejoin')).toBe('round');
			strokeWidths.add(svg.getAttribute('stroke-width'));
		}
		expect(strokeWidths.size).toBe(1);
		expect([...strokeWidths][0]).toBeTruthy();

		// Workspace keeps its avatar tile initial and accessible names stay unchanged.
		expect(workspaceSlot().querySelector('.bn-avatar')?.textContent?.trim()).toBe('W');
		expect(workspaceSlot().querySelector('.bn-avatar')?.getAttribute('aria-hidden')).toBe('true');
		expect(slot('Home').querySelector('.bn-label')?.textContent).toBe('Home');
		expect(slot('Home').querySelector('.sr-only')?.textContent).toBe('4 need you');
		expect(workspaceSlot().querySelector('.bn-label')?.textContent).toBe('Workspace');
		expect(slot('Quick capture').getAttribute('aria-label')).toBe('Quick capture');
		expect(slot('Recent').textContent?.trim()).toBe('Recent');
		expect(slot('Agenda')).toBeUndefined();
		expect(slot('Search').querySelector('.bn-label')?.textContent).toBe('Search');
	});
});

describe('BottomNav and unread chat messages', () => {
	it.each([true, false])('shows no unread badge anywhere, with Chat on = %s', async (chatOn) => {
		h.chatOn = chatOn;
		chatStore.unreadTotal = 3;
		render(BottomNav);
		await tick();
		expect(document.querySelectorAll('.bottom-nav .unread-badge')).toHaveLength(0);
		chatStore.unreadTotal = 5;
		flushSync();
		expect(document.querySelectorAll('.bottom-nav .unread-badge')).toHaveLength(0);
	});
});

describe('BottomNav Recent link', () => {
	it('goes to /recent and closes an open sheet', async () => {
		render(BottomNav);
		await tick();
		workspaceSlot().click();
		flushSync();
		expect(workspaceSlot().getAttribute('aria-expanded')).toBe('true');
		const recent = slot('Recent');
		expect(recent.tagName).toBe('A');
		expect(recent.getAttribute('href')).toBe('/recent');
		let held = true;
		document.addEventListener('click', (e) => { held = e.defaultPrevented; e.preventDefault(); }, { once: true });
		recent.click();
		flushSync();
		expect(held, 'with Chat closed the link navigates by itself').toBe(false);
		expect(workspaceSlot().getAttribute('aria-expanded')).toBe('false');
	});

	it('tells the Recent page which item is open', async () => {
		page.url = new URL('http://localhost/u/ws/tasks/TASK-1');
		page.params = { username: 'u', workspace: 'ws', collection: 'tasks', slug: 'TASK-1' };
		render(BottomNav);
		await tick();
		document.addEventListener('click', (e) => e.preventDefault(), { once: true });
		slot('Home').click();
		expect(recentVisit.take()).toEqual([]);
		document.addEventListener('click', (e) => e.preventDefault(), { once: true });
		slot('Recent').click();
		expect(recentVisit.take()).toEqual([{ ws: 'ws', key: 'TASK-1' }]);
	});

	it.each([['Home', '/'], ['Recent', '/recent']])('%s waits for an open Chat to close, then goes', async (name, href) => {
		cs.open = true;
		render(BottomNav);
		await tick();
		const click = new MouseEvent('click', { bubbles: true, cancelable: true });
		slot(name).dispatchEvent(click);
		expect(click.defaultPrevented).toBe(true);
		expect(chatSurfaceMock.closeThen).toHaveBeenCalledTimes(1);
		expect(goto).not.toHaveBeenCalled();
		parked.shift()!();
		expect(goto).toHaveBeenCalledTimes(1);
		expect(goto).toHaveBeenCalledWith(href);
	});
});

describe('BottomNav while Chat is open', () => {
	it('Workspace waits for Chat to close, then opens', async () => {
		cs.open = true;
		render(BottomNav);
		await tick();
		workspaceSlot().click();
		flushSync();
		expect(chatSurfaceMock.closeThen).toHaveBeenCalledTimes(1);
		expect(workspaceSlot().getAttribute('aria-expanded')).toBe('false');
		cs.open = false;
		parked.shift()!();
		flushSync();
		expect(workspaceSlot().getAttribute('aria-expanded')).toBe('true');
	});

	it('Workspace and Quick capture wait the same way', async () => {
		cs.open = true;
		render(BottomNav);
		await tick();
		slot('Workspace').click();
		slot('Quick capture').click();
		flushSync();
		expect(chatSurfaceMock.closeThen).toHaveBeenCalledTimes(2);
		expect(slot('Workspace').getAttribute('aria-expanded')).toBe('false');
		expect(slot('Quick capture').getAttribute('aria-expanded')).toBe('false');
	});

	it('with Chat closed a slot opens straight away, without closeThen holding it', async () => {
		render(BottomNav);
		await tick();
		workspaceSlot().click();
		flushSync();
		expect(workspaceSlot().getAttribute('aria-expanded')).toBe('true');
		expect(parked).toHaveLength(0);
	});
});

describe('Home and Workspace active states', () => {
 it.each([['/', 'Home'], ['/needs', 'Home'], ['/agenda', 'Home'], ['/recent', 'Recent']])('on %s only %s is active', async (path, name) => {
  page.url = new URL('http://localhost' + path);
  render(BottomNav); await tick();
  expect(lit()).toEqual([name]);
  expect(current()).toEqual([name]);
 });
 it('neither Home nor Recent is active on a workspace page', async () => {
  render(BottomNav); await tick();
  expect(lit()).toEqual(['Workspace']);
  expect(current()).toEqual([]);
 });
 it.each(['/', '/needs'])('Home is active on %s and shows Needs you count', async path => {
  homeOverview.needs = { rows: [], total: 7, hidden: 0, workspaces: [] };
  page.url = new URL('http://localhost' + path);
  render(BottomNav); await tick();
  expect(slot('Home').getAttribute('href')).toBe('/');
  expect(slot('Home').classList.contains('active')).toBe(true);
  expect(slot('Home').querySelector('.needs-count')?.textContent).toBe('7');
  expect(slot('Workspace').classList.contains('active')).toBe(false);
  expect(slot('You')).toBeUndefined();
 });
 it('Workspace yields its active state to Chat and Quick capture', async () => {
  render(BottomNav); await tick();
  cs.open = true; flushSync();
  expect(slot('Workspace').classList.contains('active')).toBe(false);
  cs.open = false; flushSync();
  slot('Quick capture').click(); flushSync();
  expect(slot('Workspace').classList.contains('active')).toBe(false);
 });
});


async function go(path: string) { page.url = new URL('http://localhost' + path); for (let i = 0; i < 8; i++) await tick(); }
it('leaves agenda arrival to the page, then refreshes once on each needs arrival', async () => {
 page.url = new URL('http://localhost/agenda');
 render(BottomNav); await go('/agenda');
 expect(api.getMyAgenda).not.toHaveBeenCalled();
 expect(api.needs.list).not.toHaveBeenCalled();
 await go('/needs');
 expect(api.getMyAgenda).toHaveBeenCalledTimes(1);
 expect(api.needs.list).toHaveBeenCalledTimes(1);
 await go('/agenda');
 expect(api.getMyAgenda).toHaveBeenCalledTimes(1);
 expect(api.needs.list).toHaveBeenCalledTimes(1);
 await go('/needs');
 expect(api.getMyAgenda).toHaveBeenCalledTimes(2);
 expect(api.needs.list).toHaveBeenCalledTimes(2);
});

// BUG-4802: owner_username can be ''. On the workspace's own route the bar uses
// that route's prefix; elsewhere it builds none (no `//ws` or `/undefined/ws`).
describe('BottomNav with no owner name', () => {
 it('lights Workspace on the route the workspace is open at', async () => {
  (workspaceStore as { current: unknown }).current = { slug: 'ws', owner_username: '', owner_id: 'u-other', name: 'WS' };
  page.url = new URL('http://localhost/x/ws/activity');
  page.params = { username: 'x', workspace: 'ws' };
  render(BottomNav); await tick();
  expect(slot('Workspace').classList.contains('active')).toBe(true);
 });
 it('is not in the workspace on an app-root path', async () => {
  (workspaceStore as { current: unknown }).current = { slug: 'ws', owner_username: '', owner_id: 'u-other', name: 'WS' };
  page.url = new URL('http://localhost/activity');
  render(BottomNav); await tick();
  expect(slot('Workspace').classList.contains('active')).toBe(false);
 });
});
