import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, cleanup } from '@testing-library/svelte';
import { tick } from 'svelte';

const h = vi.hoisted(() => ({
	ws: { current: { slug: 'ws', owner_username: 'u', is_guest: false } as { slug: string; owner_username: string; is_guest: boolean } },
	auth: { authenticated: true },
	chatOn: true,
	opened: [] as string[]
}));
vi.mock('#lib/stores/chatSurface.svelte.ts', async (importOriginal) => ({
	// The You-group Chat link asks the real pure helper whether to close (TASK-5030).
	closesFromList: (await importOriginal<typeof import('#lib/stores/chatSurface.svelte.ts')>()).closesFromList,
	chatSurface: {
		isOpen: false,
		target: null,
		routeMode: false,
		handleLinkClick: (e: MouseEvent, href: string) => {
			if (e.ctrlKey) return;
			e.preventDefault();
			h.opened.push(href);
		}
	}
}));

vi.mock('#lib/api/client.ts', () => ({
	api: {
		health: vi.fn(async () => ({ version: 'dev', commit: 'abcdef0' })),
		collections: { list: vi.fn(async () => []), update: vi.fn() }
	},
	isPlanLimitError: () => false,
	planLimitMessage: () => ''
}));
vi.mock('$app/navigation', () => ({ goto: vi.fn(), afterNavigate: vi.fn(), beforeNavigate: vi.fn() }));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: {
		get current() {
			return h.ws.current;
		},
		canEditCollection: () => true,
		membershipKnown: true
	}
}));
vi.mock('#lib/stores/collections.svelte.ts', async () => await import('./sidebarQuickAdd.fixture.svelte'));
vi.mock('#lib/stores/chatSetting.svelte.ts', () => ({
	chatSetting: {
		get enabled() {
			return h.chatOn;
		}
	}
}));
vi.mock('#lib/stores/chat.svelte.ts', () => ({ chatStore: { unreadTotal: 4 } }));
vi.mock('#lib/stores/auth.svelte.ts', async (orig) => {
	const real = await orig<typeof import('#lib/stores/auth.svelte.ts')>();
	return {
		...real,
		authStore: new Proxy(real.authStore, {
			get: (t, k) => (k === 'authenticated' ? h.auth.authenticated : Reflect.get(t, k))
		})
	};
});

import Sidebar from './Sidebar.svelte';

const entry = () => document.querySelector<HTMLAnchorElement>('nav[aria-label="You"] a[href="/messages"]');

// TASK-4044 3c (Option C, ruling 687eb810 Q-e): chat is per user, so the entry is
// gated on being signed in, not on the workspace's guest flag.
describe('Sidebar Chat entry (TASK-4044 3c)', () => {
	beforeEach(() => {
	cleanup();
	h.chatOn = true;
});

	it('a member sees it, after Agenda, with the unread badge and a global href', async () => {
		h.ws.current = { slug: 'ws', owner_username: 'u', is_guest: false };
		h.auth.authenticated = true;
		render(Sidebar);
		await tick();
		const a = entry()!;
		expect(a).not.toBeNull();
		expect(a.getAttribute('href')).toBe('/messages');
		expect(a.getAttribute('aria-label')).toBe('Chat, 4 unread');
		expect(a.querySelector('.unread-badge')?.textContent).toBe('4');
		expect(a.previousElementSibling?.getAttribute('href')).toBe('/agenda');
	});

	it('a signed-in guest member of the workspace sees it too', async () => {
		h.ws.current = { slug: 'ws', owner_username: 'u', is_guest: true };
		h.auth.authenticated = true;
		render(Sidebar);
		await tick();
		expect(document.querySelector('a[href="/u/ws/tags"]')).toBeNull();
		expect(entry()).not.toBeNull();
	});

	it('a signed-in user with Chat off does not see it (TASK-4315)', async () => {
		h.ws.current = { slug: 'ws', owner_username: 'u', is_guest: false };
		h.auth.authenticated = true;
		h.chatOn = false;
		render(Sidebar);
		await tick();
		expect(document.querySelector('nav.collection-nav')).not.toBeNull();
		expect(entry()).toBeNull();
	});

	it('a signed-out visitor does not', async () => {
		h.ws.current = { slug: 'ws', owner_username: 'u', is_guest: false };
		h.auth.authenticated = false;
		render(Sidebar);
		await tick();
		expect(document.querySelector('nav.collection-nav')).not.toBeNull();
		expect(entry()).toBeNull();
	});
});

describe('Sidebar Chat entry click (TASK-4315 PR 3b)', () => {
	it('a plain click opens the Chat surface; a modified click keeps the plain href', async () => {
		cleanup();
		h.chatOn = true;
		h.opened = [];
		h.ws.current = { slug: 'ws', owner_username: 'u', is_guest: false };
		h.auth.authenticated = true;
		render(Sidebar);
		await tick();
		const a = entry()!;
		a.click();
		expect(h.opened).toEqual(['/messages']);
		a.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, ctrlKey: true }));
		expect(h.opened).toEqual(['/messages']);
		expect(a.getAttribute('href')).toBe('/messages');
	});
});
