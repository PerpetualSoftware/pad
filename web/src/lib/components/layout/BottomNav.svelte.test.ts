// TASK-4315 PR 4: the phone bottom bar. Slots are Workspace, Search, plus, Chat, You;
// Activity moved into the Workspace sheet. The Chat slot opens the Chat sheet and
// carries the unread badge (it moved from You, TASK-4186).
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, cleanup } from '@testing-library/svelte';
import { tick, flushSync } from 'svelte';
import { cs, parked, chatSurfaceMock } from './chatSurfaceMock.fixture.svelte';

const h = vi.hoisted(() => ({ chatOn: true, resets: [] as (() => void)[] }));
vi.mock('$lib/stores/auth.svelte', () => ({ authStore: {
 authenticated: true, userId: 'user-a', user: { timezone: 'UTC' },
 identityFence: () => () => true, onIdentityChange: (reset: () => void) => { h.resets.push(reset); return () => {}; }
} }));
vi.mock('$lib/api/client', () => ({ api: {
 needs: { list: vi.fn(async () => ({ rows: [], total: 7, hidden: 0, workspaces: [] })) },
 getMyAgenda: vi.fn(async () => ({ entries: [], priority_list: [] }))
} }));
vi.mock('$app/state', async () => await import('./youNavPage.fixture.svelte'));
vi.mock('$app/navigation', () => ({ goto: vi.fn(), afterNavigate: vi.fn() }));
vi.mock('$lib/stores/workspace.svelte', () => ({
	workspaceStore: { current: { slug: 'ws', owner_username: 'u', name: 'WS' } }
}));
vi.mock('$lib/stores/ui.svelte', () => ({
	uiStore: {
		isMobile: true,
		keyboardVisible: false,
		searchOpen: false,
		closeSearch: vi.fn(),
		openSearch: vi.fn(),
		onNavigate: vi.fn()
	}
}));
vi.mock('$lib/components/layout/QuickCaptureSheet.svelte', async () => await import('./bottomNavSheetStub.fixture.svelte'));
vi.mock('$lib/components/layout/WorkspaceSheet.svelte', async () => await import('./bottomNavSheetStub.fixture.svelte'));
vi.mock('$lib/stores/chatSurface.svelte', async () => ({
	chatSurface: (await import('./chatSurfaceMock.fixture.svelte')).chatSurfaceMock
}));
vi.mock('$lib/stores/chatSetting.svelte', () => ({
	chatSetting: {
		get enabled() {
			return h.chatOn;
		}
	}
}));

import BottomNav from './BottomNav.svelte';
import { page } from '$app/state';
import { workspaceStore } from '$lib/stores/workspace.svelte';
import { api } from '$lib/api/client';
import { homeOverview } from '$lib/stores/homeOverview.svelte';
import { chatStore } from '$lib/stores/chat.svelte';

const slots = () => [...document.querySelectorAll<HTMLElement>('.bottom-nav .bn-item')];
const slot = (text: string) => slots().find((b) => (b.getAttribute('aria-label') ?? b.textContent ?? '').includes(text))!;
const chatSlot = () => document.querySelector<HTMLButtonElement>('.bottom-nav [data-chat-slot]')!;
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
	it('are Home, Workspace, Quick capture, Chat, Search, with no You or Activity', async () => {
		render(BottomNav);
		await tick();
		const names = slots().map((b) => b.getAttribute('aria-label')?.replace(/,.*/, '') ?? b.querySelector('.bn-label')?.textContent);
		expect(names).toEqual(['Home', 'Workspace', 'Quick capture', 'Chat', 'Search']);
		expect(document.querySelector('.bottom-nav a[href$="/activity"]')).toBeNull();
		expect(document.querySelector('.bottom-nav')!.textContent).not.toContain('Activity');
	});

	it('Workspace is lit on the activity page', async () => {
		page.url = new URL('http://localhost/u/ws/activity');
		render(BottomNav);
		await tick();
		expect(slot('Workspace').classList.contains('active')).toBe(true);
	});

	it('with Chat off, a spacer holds the Chat place so the ＋ stays centered', async () => {
		h.chatOn = false;
		render(BottomNav);
		await tick();
		const children = [...document.querySelector('.bottom-nav')!.children];
		expect(children).toHaveLength(5);
		expect(children[2].classList.contains('bn-capture')).toBe(true);
		const spacer = children[3];
		expect(spacer.classList.contains('bn-spacer')).toBe(true);
		expect(spacer.getAttribute('aria-hidden')).toBe('true');
		expect(spacer.hasAttribute('tabindex')).toBe(false);
		expect(spacer.textContent).toBe('');
		expect(spacer.classList.contains('bn-item')).toBe(false);
		const names = slots().map((b) => b.getAttribute('aria-label')?.replace(/,.*/, '') ?? b.querySelector('.bn-label')?.textContent);
		expect(names).toEqual(['Home', 'Workspace', 'Quick capture', 'Search']);
	});

	it('with Chat on, there is no spacer', async () => {
		render(BottomNav);
		await tick();
		expect(document.querySelector('.bottom-nav .bn-spacer')).toBeNull();
		const children = [...document.querySelector('.bottom-nav')!.children];
		expect(children).toHaveLength(5);
		expect(children[3].matches('[data-chat-slot]')).toBe(true);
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
		expect(svgs).toHaveLength(4);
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
		expect(chatSlot().getAttribute('aria-label')).toBe('Chat, 3 unread');
		expect(slot('Search').querySelector('.bn-label')?.textContent).toBe('Search');
	});
});

describe('BottomNav Chat slot (TASK-4186, TASK-4315)', () => {
	it('is a button naming the dialog it opens, with the unread count in its label', async () => {
		chatStore.unreadTotal = 3;
		render(BottomNav);
		await tick();
		const chat = chatSlot();
		expect(chat.tagName).toBe('BUTTON');
		expect(chat.getAttribute('aria-haspopup')).toBe('dialog');
		expect(chat.getAttribute('aria-label')).toBe('Chat, 3 unread');
		expect(chat.querySelector('.unread-badge')?.textContent).toBe('3');
	});

	it('the Workspace slot carries no chat badge', async () => {
		chatStore.unreadTotal = 3;
		render(BottomNav);
		await tick();
		expect(workspaceSlot().querySelector('.unread-badge')).toBeNull();
		expect(workspaceSlot().getAttribute('aria-label')).toBeNull();
		expect(document.querySelectorAll('.bottom-nav .unread-badge')).toHaveLength(1);
	});

	it('shows no badge and a plain label at zero', async () => {
		render(BottomNav);
		await tick();
		expect(chatSlot().querySelector('.unread-badge')).toBeNull();
		expect(chatSlot().getAttribute('aria-label')).toBe('Chat');
	});

	it('follows a live change from 0 to 2', async () => {
		render(BottomNav);
		await tick();
		chatStore.unreadTotal = 2;
		flushSync();
		expect(chatSlot().querySelector('.unread-badge')?.textContent).toBe('2');
		expect(chatSlot().getAttribute('aria-label')).toBe('Chat, 2 unread');
	});

	it('shows no badge while the Chat setting is off', async () => {
		h.chatOn = false;
		chatStore.unreadTotal = 3;
		render(BottomNav);
		await tick();
		expect(document.querySelectorAll('.bottom-nav .unread-badge')).toHaveLength(0);
		expect(chatSlot()).toBeNull();
	});

	it('tapping it opens Chat through the surface', async () => {
		render(BottomNav);
		await tick();
		chatSlot().click();
		expect(chatSurfaceMock.open).toHaveBeenCalledWith('/messages');
	});

	it('tapping it closes the other sheets', async () => {
		render(BottomNav);
		await tick();
		workspaceSlot().click();
		flushSync();
		expect(workspaceSlot().getAttribute('aria-expanded')).toBe('true');
		chatSlot().click();
		flushSync();
		expect(workspaceSlot().getAttribute('aria-expanded')).toBe('false');
	});

	it('is lit and expanded while the Chat sheet is open', async () => {
		render(BottomNav);
		await tick();
		expect(chatSlot().getAttribute('aria-expanded')).toBe('false');
		expect(chatSlot().classList.contains('active')).toBe(false);
		cs.open = true;
		flushSync();
		expect(chatSlot().getAttribute('aria-expanded')).toBe('true');
		expect(chatSlot().classList.contains('active')).toBe(true);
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
 it.each(['/', '/needs', '/agenda'])('Home is active on %s and shows Needs you count', async path => {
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
