// Runs in the jsdom vitest project (filename ends `.svelte.test.ts`).
//
// TASK-4044 / TASK-4315: /messages is a standalone page on a phone and a page
// inside the Pad shell on a desktop. Account routes supply their own frame.
// On a desktop /messages and /messages/3 get the Sidebar, the TopBar and one
// <main>; on a phone they get none of them. Root uses the account frame;
// a workspace route and /messagesfoo use the workspace shell.
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, cleanup } from '@testing-library/svelte';
import { createRawSnippet, tick } from 'svelte';

const api = vi.hoisted(() => ({
	auth: { session: vi.fn(), setTimezoneIfUnset: vi.fn(async () => ({ timezone: 'UTC' })) },
	workspaces: { list: vi.fn() },
	chat: { unread: vi.fn() },
}));
const vp = vi.hoisted(() => ({ mobile: false }));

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
	invalidateAll: vi.fn(),
	pushState: vi.fn(),
	replaceState: vi.fn(),
}));

import Layout from './+layout.svelte';
import { authStore } from '#lib/stores/auth.svelte.ts';
import { uiStore } from '#lib/stores/ui.svelte.ts';
import { page } from '$app/state';

const childSnippet = createRawSnippet(() => ({ render: () => `<div data-testid="child">child</div>` }));

async function settle(): Promise<void> {
	for (let i = 0; i < 10; i++) {
		await Promise.resolve();
		await tick();
	}
}

async function mountAt(path: string, params: Record<string, string> = {}) {
	page.url = new URL(`http://localhost${path}`);
	page.params = params;
	render(Layout, { props: { children: childSnippet } });
	await settle();
}

function press(key: string, mod = false): KeyboardEvent {
	const e = new KeyboardEvent('keydown', { key, metaKey: mod, bubbles: true, cancelable: true });
	window.dispatchEvent(e);
	return e;
}

const shortcutsDialogs = () =>
	[...document.querySelectorAll<HTMLDialogElement>('dialog[aria-labelledby="keyboard-shortcuts-title"]')];

const hasSidebar = () => document.querySelector('aside') !== null;
const hasTopBar = () => document.querySelector('header.topbar') !== null;
const hasChild = () => document.querySelector('[data-testid="child"]') !== null;

beforeEach(() => {
	vp.mobile = false;
	api.auth.session.mockResolvedValue({ authenticated: true, user: { id: 'u1', email: 'u1@example.com' } });
	api.workspaces.list.mockResolvedValue([]);
	api.chat.unread.mockResolvedValue({ conversations: [], total: 0 });
});

afterEach(() => {
	cleanup();
	uiStore.closeShortcuts();
	uiStore.closeSearch();
	uiStore.clearQuickAddRequest();
	uiStore.openSidebar();
	uiStore.openTopbar();
	authStore.clear();
	document.body.classList.remove('has-mobile-topbar');
	page.params = {};
	vi.clearAllMocks();
});

describe('TASK-4044: the root layout gives /messages no workspace shell', () => {
	it('control: a workspace route renders the Sidebar and the TopBar', async () => {
		await mountAt('/alice/ws', { username: 'alice', workspace: 'ws' });
		expect({ child: hasChild(), sidebar: hasSidebar(), topbar: hasTopBar() }).toEqual({
			child: true,
			sidebar: true,
			topbar: true,
		});
	});

	it('control: / renders its child inside the app shell', async () => {
		await mountAt('/');
		expect({ child: hasChild(), sidebar: hasSidebar(), topbar: hasTopBar() }).toEqual({
			child: true,
			sidebar: true,
			topbar: true,
		});
	});

	it('control: /messagesfoo still renders the Sidebar and the TopBar', async () => {
		await mountAt('/messagesfoo');
		expect({ sidebar: hasSidebar(), topbar: hasTopBar() }).toEqual({ sidebar: true, topbar: true });
	});

	it.each(['/messages', '/messages/3'])('%s on a desktop renders its child inside the Sidebar and the TopBar', async (path) => {
		await mountAt(path);
		expect({ child: hasChild(), sidebar: hasSidebar(), topbar: hasTopBar() }).toEqual({
			child: true,
			sidebar: true,
			topbar: true,
		});
		expect(document.querySelectorAll('main').length).toBe(1);
	});

	it.each(['/messages', '/messages/3'])('%s on a phone is standalone: no Sidebar, no TopBar', async (path) => {
		vp.mobile = true;
		await mountAt(path);
		expect({ child: hasChild(), sidebar: hasSidebar(), topbar: hasTopBar() }).toEqual({
			child: true,
			sidebar: false,
			topbar: false,
		});
		expect(document.querySelector('.chat-panel')).toBeNull();
	});

	it('/messagesfoo is not the chat inbox: it keeps the shell', async () => {
		await mountAt('/messagesfoo');
		expect({ sidebar: hasSidebar(), topbar: hasTopBar() }).toEqual({ sidebar: true, topbar: true });
	});

	it.each([false, true])('/messages keeps the toast surface (phone: %s)', async (mobile) => {
		vp.mobile = mobile;
		await mountAt('/messages');
		expect(document.querySelector('.toast-container [data-toast-region="polite"]')).not.toBeNull();
	});

	it('has-mobile-topbar is on for a mobile shell page and off on /messages', async () => {
		vp.mobile = true;
		await mountAt('/messagesfoo');
		expect(document.body.classList.contains('has-mobile-topbar')).toBe(true);
		cleanup();
		document.body.classList.remove('has-mobile-topbar');

		await mountAt('/messages');
		expect(document.body.classList.contains('has-mobile-topbar')).toBe(false);
	});
});

it.each(['/', '/settings/account'])('TASK-4101: %s starts browser timezone sync', async (path) => {
	api.auth.session.mockResolvedValue({ authenticated: true, user: { id: `timezone-${path}`, name: 'Pat', email: 'pat@example.com', timezone: null } });
	await mountAt(path);
	expect(api.auth.setTimezoneIfUnset).toHaveBeenCalledOnce();
	expect(api.auth.setTimezoneIfUnset).toHaveBeenCalledWith(expect.any(String));
});

describe('BUG-5269: shell shortcuts act only where their surfaces are mounted', () => {
	async function expectOneDialogThatCloses() {
		const e = press('?');
		await settle();
		expect(e.defaultPrevented).toBe(true);
		// Exactly one: a second mount would stack two modals.
		expect(shortcutsDialogs().map((dialog) => dialog.open)).toEqual([true]);

		shortcutsDialogs()[0].querySelector<HTMLButtonElement>('button[aria-label="Close"]')!.click();
		await settle();
		expect(uiStore.shortcutsOpen).toBe(false);
		expect(shortcutsDialogs().map((dialog) => dialog.open)).toEqual([false]);
	}

	it.each(['/settings/account', '/messages', '/messages/3'])('`?` opens the shortcuts dialog on a phone at %s', async (path) => {
		vp.mobile = true;
		await mountAt(path);
		await expectOneDialogThatCloses();
	});

	it('control: `?` opens one shortcuts dialog on a desktop at /settings/account', async () => {
		await mountAt('/settings/account');
		await expectOneDialogThatCloses();
	});

	it('control: `?` opens one shortcuts dialog on a phone workspace route', async () => {
		vp.mobile = true;
		await mountAt('/alice/ws', { username: 'alice', workspace: 'ws' });
		await expectOneDialogThatCloses();
	});

	it.each(['/settings/account', '/messages'])('on a phone %s has no sidebar, so `c` and Mod+\\ are left alone and Mod+K still works', async (path) => {
		vp.mobile = true;
		await mountAt(path);
		const sidebarBefore = uiStore.sidebarOpen;

		const prevented = { c: press('c').defaultPrevented, 'Mod+\\': press('\\', true).defaultPrevented };
		await settle();
		expect({ prevented, quickAdd: uiStore.quickAddRequested, sidebar: uiStore.sidebarOpen }).toEqual({
			prevented: { c: false, 'Mod+\\': false },
			quickAdd: false,
			sidebar: sidebarBefore,
		});

		expect(press('k', true).defaultPrevented).toBe(true);
		expect(uiStore.searchOpen).toBe(true);
	});

	it.each(['/login', '/s/abc'])('%s leaves the shell shortcuts to the browser', async (path) => {
		await mountAt(path);
		expect(hasChild()).toBe(true);
		const sidebarBefore = uiStore.sidebarOpen;

		const prevented = {
			'?': press('?').defaultPrevented,
			c: press('c').defaultPrevented,
			'Mod+K': press('k', true).defaultPrevented,
			'Mod+\\': press('\\', true).defaultPrevented,
		};
		await settle();

		expect({
			prevented,
			shortcutsOpen: uiStore.shortcutsOpen,
			searchOpen: uiStore.searchOpen,
			quickAddRequested: uiStore.quickAddRequested,
			sidebarOpen: uiStore.sidebarOpen,
		}).toEqual({
			prevented: { '?': false, c: false, 'Mod+K': false, 'Mod+\\': false },
			shortcutsOpen: false,
			searchOpen: false,
			quickAddRequested: false,
			sidebarOpen: sidebarBefore,
		});
	});
});
