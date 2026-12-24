// Where Chat is in the top bar's menus: not in the desktop user menu; first in the phone account sheet.
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, cleanup } from '@testing-library/svelte';
import { tick, flushSync } from 'svelte';

vi.mock('#lib/stores/breakpoint.svelte.ts', () => ({ viewport: { isMobile: true, isCoarsePointer: false }, MOBILE_MEDIA_QUERY: '(max-width: 768px)' }));
const h = vi.hoisted(() => ({ chatOn: true }));
vi.mock('$app/navigation', () => ({ goto: vi.fn(async () => {}), afterNavigate: vi.fn() }));
vi.mock('#lib/api/client.ts', () => ({
	PadApiError: class extends Error {},
	api: {
		workspaces: {
			tabs: { list: vi.fn(), open: vi.fn(), close: vi.fn(), reorder: vi.fn(), update: vi.fn() },
			listDeleted: vi.fn(async () => [])
		}
	}
}));
vi.mock('#lib/stores/pendingInvitations.svelte.ts', () => ({
	pendingInvitations: {
		count: 0,
		invitations: [],
		refresh: vi.fn(async () => {}),
		reserve: () => 0,
		set: () => {},
		remove: () => {}
	}
}));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({ workspaceStore: { current: null, workspaces: [] } }));
// The real store (other modules register identity listeners on it), with the
// fields these components read pinned.
vi.mock('#lib/stores/auth.svelte.ts', async (orig) => {
	const real = await orig<typeof import('#lib/stores/auth.svelte.ts')>();
	const fake = {
		user: { name: 'Ada', email: 'ada@example.com', role: 'member' },
		authenticated: true,
		commerceAllowed: false,
		cloudMode: false,
		mcpPublicUrl: '',
		mcpAuth: ''
	};
	return {
		...real,
		authStore: new Proxy(real.authStore, {
			get: (t, k) => (k in fake ? fake[k as keyof typeof fake] : Reflect.get(t, k))
		})
	};
});
vi.mock('#lib/stores/chat.svelte.ts', () => ({ chatStore: { unreadTotal: 2 } }));

vi.mock('#lib/stores/chatSetting.svelte.ts', () => ({
	chatSetting: {
		get enabled() {
			return h.chatOn;
		}
	}
}));

import TopBar from './TopBar.svelte';

const trigger = () => document.querySelector<HTMLButtonElement>('.user-trigger')!;
const row = () => document.querySelector<HTMLAnchorElement>('a.menu-link[href="/messages"]');

async function settle() {
	for (let i = 0; i < 5; i++) await Promise.resolve();
	await tick();
	flushSync();
}

beforeEach(() => {
	cleanup();
	h.chatOn = true;
});
afterEach(() => cleanup());


describe('desktop TopBar (TASK-4545)', () => {
	it('has no discovery or Chat entry and has the approved account menu', async () => {
		render(TopBar);
		await settle();
		expect(document.querySelector('.workspace-add')).toBeNull();
		expect(document.querySelector('header.topbar a[href^="/messages"]')).toBeNull();
		trigger().click(); await settle();
		expect(row()).toBeNull();
		const labels = [...document.querySelectorAll('[role="menuitem"]')].map(el => el.textContent?.trim());
		expect(labels).toEqual(['Settings', 'Light mode', 'Keyboard shortcuts', 'GitHub', 'Community', 'Docs', 'Tutorials', 'Connect a project…', 'Sign out']);
		expect(document.querySelector('.user-dropdown-email')?.textContent).toBe('ada@example.com');
	});
	it('opens the phone Account sheet with its Chat row and count', async () => {
		render(TopBar, { mobile: true }); await settle();
		document.querySelector<HTMLButtonElement>('button[aria-label="Account"]')!.click(); await settle();
		const chat = document.querySelector('[role="dialog"][aria-label="Account"] a[href="/messages"]');
		expect(chat?.getAttribute('aria-label')).toBe('Chat, 2 unread');
	});
});

it('the phone top bar itself has no Chat button', async () => {
	render(TopBar, { props: { mobile: true } });
	await settle();
	expect(document.querySelector('header.topbar a[href^="/messages"]')).toBeNull();
});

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
