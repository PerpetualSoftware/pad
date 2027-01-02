// TASK-4315 PR 4: the phone bars in the root layout. Outside a workspace the compact
// GlobalBottomBar serves signed-in pages; the Chat sheet covers the page but never the
// bar; <main> is only left live for the sheet when a workspace's own BottomNav is in it.
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, cleanup, screen } from '@testing-library/svelte';
import { createRawSnippet, tick, flushSync } from 'svelte';

const api = vi.hoisted(() => ({
	auth: { session: vi.fn(), setTimezoneIfUnset: vi.fn(async () => ({ timezone: 'UTC' })) },
	workspaces: { list: vi.fn(), me: vi.fn(async () => ({ role: 'owner' })) },
	chat: { unread: vi.fn() },
}));
const vp = vi.hoisted(() => ({ mobile: false }));

vi.mock('$app/state', async () => await import('../test/mocks/app-state-reactive.svelte'));
vi.mock('#lib/api/client.ts', () => {
	const never = () => new Promise(() => {});
	return {
		api: new Proxy(api, {
			get: (t, k) => (k in t ? (t as never)[k] : new Proxy({}, { get: () => never })),
		}),
		setAccessRevokedHandler: () => {},
		setIdentityProvider: () => {},
		setReturnPathProvider: () => {},
		setRateLimitHandler: () => {},
		setDatabaseBusyHandler: () => {},
		setNetworkUnreachableHandler: () => {},
		isPlanLimitError: () => false,
		planLimitMessage: () => '',
	};
});
vi.mock('#lib/stores/identityReload.svelte.ts', () => ({
	reloadForIdentityChange: vi.fn(),
	clearPersistentIdentityState: vi.fn(),
}));
vi.mock('#lib/services/accessStream.svelte.ts', () => ({ accessStream: { start: vi.fn() } }));
vi.mock('#lib/stores/breakpoint.svelte.ts', () => ({
	viewport: {
		get isMobile() {
			return vp.mobile;
		},
		get isCoarsePointer() {
			return false;
		},
	},
	MOBILE_MEDIA_QUERY: '(max-width: 768px)',
}));
vi.mock('$app/navigation', () => ({
	goto: vi.fn(),
	beforeNavigate: () => {},
	afterNavigate: () => {},
	onNavigate: () => {},
	snapshot: () => {},
	invalidateAll: vi.fn(),
	pushState: vi.fn(),
	replaceState: vi.fn(),
}));

import { uiStore } from '#lib/stores/ui.svelte.ts';
import Layout from './+layout.svelte';
import PhoneShellRoutes from '../test/PhoneShellRoutes.svelte';
import { authStore } from '#lib/stores/auth.svelte.ts';
import { chatInbox } from '#lib/stores/chatInbox.svelte.ts';
import { page } from '$app/state';
import { goto } from '$app/navigation';
import { lastWorkspace } from '#lib/stores/lastWorkspace.svelte.ts';
import { workspaceStore } from '#lib/stores/workspace.svelte.ts';

const childSnippet = createRawSnippet(() => ({ render: () => `<div data-testid="child">child</div>` }));

async function settle(): Promise<void> {
	for (let i = 0; i < 10; i++) {
		await Promise.resolve();
		await tick();
		flushSync();
	}
}

function setWidth(w: number) {
	Object.defineProperty(window, 'innerWidth', { configurable: true, writable: true, value: w });
	window.dispatchEvent(new Event('resize'));
}

async function mountAt(path: string, params: Record<string, string> = {}) {
	page.url = new URL(`http://localhost${path}`);
	page.params = params;
	render(Layout, { props: { children: childSnippet } });
	await settle();
}

// jsdom has no `inert` attribute reflection: Svelte assigns the property.
const inertAncestor = (el: Element | null): Element | null => {
	for (let n = el; n; n = n.parentElement) if ((n as HTMLElement).inert) return n;
	return null;
};

const openChat = (path = '/messages') => {
	page.state = { chatDepth: 1 };
	page.shallow = { url: new URL(`http://localhost${path}`), route: null, params: null };
};
const closeChat = () => {
	page.state = {};
	page.shallow = null;
};

beforeEach(() => {
	vp.mobile = true;
	setWidth(390);
	page.shallow = null;
	page.state = {};
	api.auth.session.mockResolvedValue({
		authenticated: true,
		user: { id: 'u1', email: 'u1@example.com', chat_enabled: true },
	});
	api.workspaces.list.mockResolvedValue([]);
	api.chat.unread.mockResolvedValue({ conversations: [], total: 0 });
});

afterEach(() => {
	cleanup();
	uiStore.closeSearch();
	authStore.clear();
	chatInbox.stop();
	chatInbox.stopPresence();
	document.body.classList.remove('has-mobile-topbar', 'has-bottom-nav');
	page.params = {};
	closeChat();
	vi.clearAllMocks();
});

const bar = () => document.querySelector('nav.bottom-nav[aria-label="Primary"]');

describe('phone route landmarks and Account access', () => {
	async function mountRoute(path: string) {
		page.url = new URL(`http://localhost${path}`);
		page.params = {};
		render(PhoneShellRoutes);
		await settle();
	}

	it.each(['/', '/needs', '/recent', '/settings/account', '/messages'])('has exactly one main landmark at %s', async (path) => {
		await mountRoute(path);
		expect(document.querySelectorAll('main')).toHaveLength(1);
		expect(document.querySelector('main.main-content')).not.toBeNull();
		expect(document.querySelector(path === '/messages' ? '.messages-main' : '.console-main')?.closest('main')).not.toBeNull();
	});

	it.each([
		['/', '.console-main'],
		['/messages', '.messages-main'],
	])('checks the session once at %s and stays when a second check would fail', async (path, container) => {
		// beforeEach replaces the rejection for the next test.
		api.auth.session
			.mockResolvedValueOnce({
				authenticated: true,
				user: { id: 'u1', email: 'u1@example.com', chat_enabled: true },
			})
			.mockRejectedValue(new Error('offline'));
		await mountRoute(path);
		expect(document.querySelector(container)).not.toBeNull();
		expect(api.auth.session).toHaveBeenCalledTimes(1);
		expect(goto).not.toHaveBeenCalled();
	});

	it('opens Account from the standalone phone inbox header', async () => {
		await mountRoute('/messages');
		const account = screen.getByRole('button', { name: 'Account', exact: true });
		expect(account.closest('header.chat-header')).not.toBeNull();
		expect(screen.queryByRole('navigation', { name: 'You pages' })).toBeNull();
		account.click();
		await settle();
		const sheet = screen.getByRole('dialog', { name: 'Account', exact: true });
		expect(inertAncestor(sheet)).toBeNull();
		expect((document.querySelector('main.main-content') as HTMLElement).inert).toBe(true);
	});
});

describe('the compact bar outside a workspace', () => {
	it.each([
		['account settings', '/settings/account'],
		['the workspace picker', '/'],
		['a standalone /messages', '/messages'],
		['a standalone thread', '/messages/3'],
	])('is shown on a phone at %s', async (_n, path) => {
		await mountAt(path);
		expect(bar()).not.toBeNull();
		expect([...bar()!.querySelectorAll('.bn-label')].map((e) => e.textContent)).toEqual(['Home', 'Workspace', 'Recent', 'Search']);
		expect(document.body.classList.contains('has-bottom-nav')).toBe(true);
	});

	it.each([
		['login', '/login'],
		['a share page', '/s/abc'],
	])('is not shown on %s', async (_n, path) => {
		await mountAt(path);
		expect(bar()).toBeNull();
	});

	it('is not shown on a wide screen', async () => {
		vp.mobile = false;
		setWidth(1600);
		await mountAt('/');
		expect(bar()).toBeNull();
	});

	it('is not shown signed out', async () => {
		api.auth.session.mockResolvedValue({ authenticated: false });
		await mountAt('/');
		expect(bar()).toBeNull();
	});

	it('is not shown inside a workspace (BottomNav owns it there)', async () => {
		await mountAt('/alice/ws/tasks', { username: 'alice', workspace: 'ws' });
		expect(bar()).toBeNull();
	});

	it.each([
		['account settings', '/settings/account'],
		['the workspace picker', '/'],
	])('stays outside every inert region while the Chat sheet covers %s', async (_n, path) => {
		await mountAt(path);
		openChat();
		await settle();
		expect(document.querySelector('.ds-panel')).not.toBeNull();
		expect(inertAncestor(bar())).toBeNull();
		expect(inertAncestor(document.querySelector('.ds-panel'))).toBeNull();
		expect(inertAncestor(document.querySelector('[data-testid="child"]'))).not.toBeNull();
	});
});

describe('<main> under the phone Chat sheet', () => {
	it('is inert outside a workspace even though the sheet keeps a bottom nav live', async () => {
		await mountAt('/messagesfoo');
		openChat();
		await settle();
		expect((document.querySelector('main.main-content') as HTMLElement).inert).toBe(true);
		closeChat();
		await settle();
		expect((document.querySelector('main.main-content') as HTMLElement).inert).toBe(false);
	});

	it('stays live inside a workspace, where the nav is in it', async () => {
		await mountAt('/alice/ws/tasks', { username: 'alice', workspace: 'ws' });
		openChat();
		await settle();
		expect(document.querySelector('.ds-panel')).not.toBeNull();
		expect((document.querySelector('main.main-content') as HTMLElement).inert).toBe(false);
	});
});

describe('phone You header', () => {
 it.each(['/', '/needs', '/agenda'])('shows Home, Needs you and Agenda tabs on %s', async path => {
  await mountAt(path);
  const tabs = document.querySelector('nav[aria-label="You pages"]')!;
  expect(tabs).not.toBeNull();
  expect([...tabs.querySelectorAll('a')].map(a => a.getAttribute('href'))).toEqual(['/', '/needs', '/agenda']);
  expect(tabs.querySelector('[aria-current="page"]')?.getAttribute('href')).toBe(path);
  expect(tabs.querySelector('a[href="/messages"]')).toBeNull();
 });
 it('opens Account from the phone avatar outside inert content', async () => {
  await mountAt('/');
  document.querySelector<HTMLButtonElement>('button[aria-label="Account"]')!.click(); await settle();
  const sheet = document.querySelector('[role="dialog"][aria-label="Account"]');
  expect(sheet).not.toBeNull(); expect(inertAncestor(sheet)).toBeNull();
 });
 it('keeps the tabs on /recent, with none of them current', async () => {
  await mountAt('/recent');
  const tabs = document.querySelector<HTMLElement>('nav[aria-label="You pages"]')!;
  expect(tabs.querySelectorAll('a')).toHaveLength(3);
  expect(tabs.querySelector('[aria-current="page"]')).toBeNull();
 });
 it('reserves the You page scroll container on agenda', async () => {
  await mountAt('/agenda');
  expect(document.body.classList.contains('has-bottom-nav')).toBe(true);
  expect(document.querySelector('[data-testid="child"]')?.closest('.main-content')).not.toBeNull();
 });
});

// jsdom does not provide the Web Animations API used by sheet transitions.
if (!('animate' in Element.prototype)) {
	(Element.prototype as unknown as { animate: unknown }).animate = function () {
		const animation = {
			onfinish: null as null | (() => void),
			cancel() {},
			finish() {},
			currentTime: 0,
			addEventListener() {},
			finished: Promise.resolve()
		};
		queueMicrotask(() => animation.onfinish?.());
		return animation;
	};
}

describe('the plain phone top bar', () => {
	it('links the logo to Home and has no sidebar button', async () => {
		await mountAt('/messagesfoo');
		const top = document.querySelector<HTMLElement>('header.topbar')!;
		expect(top.querySelector('a[href="/"]')).toHaveAccessibleName('Pad Home');
		expect(top.querySelector('.mobile-hamburger')).toBeNull();
		expect(screen.queryByRole('button', { name: /sidebar/i })).toBeNull();
	});
});

describe('phone workspace actions from You pages', () => {
 it('opens the last workspace sheet from Home', async () => {
  // Root auth initialization clears identity-scoped stores; pin after mounting.
  await mountAt('/');
  const first = { id: 'first', slug: 'first', owner_username: 'u1', name: 'First' };
  const last = { id: 'last', slug: 'last', owner_username: 'u1', name: 'Last' };
  api.workspaces.list.mockResolvedValue([first, last]);
  await workspaceStore.loadAll();
  lastWorkspace.note('u1', 'last');
  await settle();
  const button = [...bar()!.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.includes('Workspace'))!;
  button.click(); await settle();
  const sheet = document.querySelector('[role="dialog"][aria-label="Workspace"]')!;
  expect(sheet.textContent).toContain('Last');
  expect(sheet.textContent).toContain('Navigate');
  expect(sheet.textContent).toContain('Switch');
 });
 it('opens the mounted search palette from the last bar slot', async () => {
  await mountAt('/');
  [...bar()!.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.includes('Search'))!.click();
  await settle();
  expect(document.querySelector('input[placeholder*="Search"]')).not.toBeNull();
 });
});

describe('shell keyboard navigation', () => {
	afterEach(() => {
		uiStore.openSidebar();
		uiStore.openTopbar();
	});

	it.each([true, false])('skips to main without navigating (mobile %s)', async mobile => {
		vp.mobile = mobile;
		if (!mobile) setWidth(1600);
		await mountAt('/');
		const skip = screen.getByRole('link', { name: 'Skip to content' });
		expect(document.querySelector('a[href], button, input, [tabindex="0"]')).toBe(skip);
		const main = screen.getByRole('main');
		expect(inertAncestor(skip)).toBeNull();
		expect(skip.getAttribute('href')).toBe(`#${main.id}`);
		expect(main).not.toHaveAttribute('tabindex');
		const { href } = window.location;
		const { length } = history;
		skip.focus();
		main.focus();
		expect(skip).toHaveFocus();
		const click = new MouseEvent('click', { bubbles: true, cancelable: true });
		skip.dispatchEvent(click);
		await settle();
		expect(click.defaultPrevented).toBe(true);
		expect(main).toHaveFocus();
		expect(main).toHaveAttribute('tabindex', '-1');
		skip.focus();
		expect(main).not.toHaveAttribute('tabindex');
		expect(window.location.href).toBe(href);
		expect(history.length).toBe(length);
	});

	it('removes the temporary tabindex if main cannot take focus', async () => {
		await mountAt('/');
		const main = screen.getByRole('main');
		const focus = vi.spyOn(main, 'focus').mockImplementation(() => {});
		screen.getByRole('link', { name: 'Skip to content' }).click();
		await settle();
		expect(focus).toHaveBeenCalled();
		expect(main).not.toHaveAttribute('tabindex');
	});

	it('disables skipping while Chat covers the page', async () => {
		await mountAt('/');
		const skip = screen.getByRole('link', { name: 'Skip to content' });
		openChat();
		await settle();
		const main = document.querySelector('main')!;
		expect(inertAncestor(main)).toBeTruthy();
		expect(!skip.isConnected || inertAncestor(skip)).toBeTruthy();
		skip.click();
		await settle();
		expect(main).not.toHaveFocus();
	});

	function shortcut() {
		window.dispatchEvent(new KeyboardEvent('keydown', { key: '\\', metaKey: true, cancelable: true }));
	}

	it.each(['button', 'shortcut', 'outside'])('keeps focus when the desktop sidebar closes via %s', async via => {
		vp.mobile = false;
		setWidth(1600);
		uiStore.openSidebar();
		await mountAt('/');
		const control = via === 'outside' ? document.querySelector<HTMLElement>('[data-testid="child"]')!
			: document.querySelector<HTMLElement>(via === 'button' ? '.collapse-sidebar-btn' : 'aside .search-btn')!;
		if (via === 'outside') control.tabIndex = 0;
		expect(inertAncestor(control)).toBeNull();
		control.focus();
		if (via === 'button') control.click();
		else shortcut();
		await settle();
		expect(inertAncestor(document.querySelector('aside.sidebar'))).toBeTruthy();
		expect(via === 'outside' ? control : screen.getByRole('button', { name: 'Open sidebar' })).toHaveFocus();
	});

	it.each(['button', 'shortcut', 'outside'])('preserves focus when opening the desktop sidebar via %s', async via => {
		vp.mobile = false;
		setWidth(1600);
		uiStore.closeSidebar();
		uiStore.closeTopbar();
		await mountAt('/');
		const expand = screen.getByRole('button', { name: 'Open sidebar' });
		const outside = screen.getByRole('link', { name: 'Skip to content' });
		const control = via === 'outside' ? outside : expand;
		control.focus();
		if (via === 'shortcut') shortcut();
		else expand.click();
		await settle();
		expect(expand).not.toBeInTheDocument();
		expect(via === 'outside' ? outside : screen.getByRole('button', { name: 'Hide sidebar' })).toHaveFocus();
	});

	it.each([
		['a workspace page', '/alice/ws/tasks', { username: 'alice', workspace: 'ws' }],
		['a page with the plain top bar', '/messagesfoo', {}],
	])('the hide-sidebar shortcut changes nothing on a phone: %s', async (_n, path, params) => {
		uiStore.closeSidebar();
		await mountAt(path, params as Record<string, string>);
		const event = new KeyboardEvent('keydown', { key: '\\', metaKey: true, cancelable: true });
		window.dispatchEvent(event);
		await settle();
		expect({ sidebar: uiStore.sidebarOpen, topbar: uiStore.topbarOpen, prevented: event.defaultPrevented }).toEqual({
			sidebar: false,
			topbar: true,
			prevented: false,
		});
		expect(document.querySelector('aside.sidebar')).toBeNull();
	});
});
