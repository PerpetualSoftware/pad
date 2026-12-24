// The account button is the phone's way into Chat (TASK-5303): your picture carries the
// unread chat count, and the menu it opens has the Chat row.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render, screen } from '@testing-library/svelte';
import { flushSync, tick } from 'svelte';
import { cs, parked, chatSurfaceMock } from './chatSurfaceMock.fixture.svelte';

const h = vi.hoisted(() => ({ chatOn: true }));
vi.mock('$app/navigation', () => ({ goto: vi.fn(), afterNavigate: vi.fn() }));
vi.mock('#lib/api/client.ts', () => ({
	api: { health: vi.fn(async () => ({ version: '1.2.3', commit: 'abcdef0123' })), auth: { logout: vi.fn() } }
}));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({ workspaceStore: { workspaces: [], current: null } }));
vi.mock('#lib/stores/ui.svelte.ts', () => ({ uiStore: { isMobile: true, closeSearch: vi.fn() } }));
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
vi.mock('#lib/stores/auth.svelte.ts', async (orig) => {
	const real = await orig<typeof import('#lib/stores/auth.svelte.ts')>();
	const fake = { authenticated: true, user: { name: 'Ada', email: 'ada@example.com', role: 'member' } };
	return {
		...real,
		authStore: new Proxy(real.authStore, {
			get: (t, k) => (k in fake ? fake[k as keyof typeof fake] : Reflect.get(t, k))
		})
	};
});

import AccountButton from './AccountButton.svelte';
import { phoneNav } from './phoneNav.svelte';
import { chatStore } from '#lib/stores/chat.svelte.ts';
import { __resetCoveredPageForTests } from '#lib/stores/coveredPage.svelte.ts';

// jsdom has no animations; end each one at once so a closed surface leaves the page.
Element.prototype.animate ??= function () {
	const animation = { onfinish: null as null | (() => void), cancel() {}, currentTime: 0, startTime: 0, finished: Promise.resolve() };
	queueMicrotask(() => animation.onfinish?.());
	return animation as unknown as Animation;
};

async function settle() {
	for (let i = 0; i < 10; i++) await tick();
	flushSync();
}
const picture = () => screen.getByRole('button', { name: 'Account' });
const description = () => {
	const id = picture().getAttribute('aria-describedby');
	return id === null ? null : document.getElementById(id)!.textContent;
};
const badge = () => picture().querySelector('.unread-badge');

beforeEach(() => {
	h.chatOn = true;
	cs.open = false;
	parked.length = 0;
	chatStore.unreadTotal = 0;
	vi.clearAllMocks();
});
afterEach(() => {
	cleanup();
	phoneNav.sheet = null;
	chatStore.unreadTotal = 0;
	__resetCoveredPageForTests();
});

describe('the unread chat count on the picture', () => {
	it.each([
		[1, '1', '1 unread chat message'],
		[3, '3', '3 unread chat messages'],
		[150, '99+', '150 unread chat messages']
	])('%i unread shows %s and is described as "%s"', async (count, shown, text) => {
		chatStore.unreadTotal = count;
		render(AccountButton);
		await tick();
		expect(badge()?.textContent).toBe(shown);
		expect(description()).toBe(text);
		expect(picture().getAttribute('aria-label')).toBe('Account');
	});

	it('shows nothing at zero, and follows a live change', async () => {
		render(AccountButton);
		await tick();
		expect(badge()).toBeNull();
		expect(description()).toBeNull();
		chatStore.unreadTotal = 2;
		flushSync();
		expect(badge()?.textContent).toBe('2');
		expect(description()).toBe('2 unread chat messages');
		chatStore.unreadTotal = 0;
		flushSync();
		expect(badge()).toBeNull();
		expect(description()).toBeNull();
	});

	it('shows nothing with Chat off', async () => {
		h.chatOn = false;
		chatStore.unreadTotal = 3;
		render(AccountButton);
		await tick();
		expect(badge()).toBeNull();
		expect(description()).toBeNull();
		expect(picture().getAttribute('aria-label')).toBe('Account');
	});

	it('a tap on the badge is a tap on the picture', async () => {
		chatStore.unreadTotal = 3;
		render(AccountButton);
		await tick();
		badge()!.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }));
		await settle();
		expect(screen.getByRole('dialog', { name: 'Account' })).toBeTruthy();
	});
});

describe('the Chat row in the account menu', () => {
	it('closes the menu, returns focus to the picture, then opens Chat', async () => {
		chatStore.unreadTotal = 3;
		render(AccountButton);
		await tick();
		picture().focus();
		picture().click();
		await settle();
		const seen: { sheet: unknown; focus: Element | null }[] = [];
		chatSurfaceMock.open.mockImplementationOnce(async () => {
			// Chat's own sheet remembers what has focus when it opens.
			seen.push({ sheet: phoneNav.sheet, focus: document.activeElement });
		});
		screen.getByRole('link', { name: 'Chat, 3 unread' }).click();
		await settle();
		expect(chatSurfaceMock.open).toHaveBeenCalledTimes(1);
		expect(chatSurfaceMock.open).toHaveBeenCalledWith('/messages');
		expect(seen).toEqual([{ sheet: null, focus: picture() }]);
		expect(screen.queryByRole('dialog', { name: 'Account' })).toBeNull();
	});

	it('has cancelled the click before SvelteKit\'s link handler on <html> sees it', async () => {
		// The menu is portaled to <body>, outside the app root: a delegated handler there runs
		// at the document, after SvelteKit has already started a full navigation to /messages.
		render(AccountButton);
		await tick();
		picture().click();
		await settle();
		const seen: boolean[] = [];
		const kit = (e: Event) => seen.push(e.defaultPrevented);
		document.documentElement.addEventListener('click', kit);
		screen.getByRole('link', { name: 'Chat' }).click();
		document.documentElement.removeEventListener('click', kit);
		await settle();
		expect(seen).toEqual([true]);
		expect(chatSurfaceMock.open).toHaveBeenCalledTimes(1);
	});

	it('the picture waits for an open Chat to close, then opens the menu', async () => {
		cs.open = true;
		render(AccountButton);
		await tick();
		picture().click();
		await settle();
		expect(phoneNav.sheet).toBeNull();
		cs.open = false;
		parked.shift()!();
		await settle();
		expect(screen.getByRole('dialog', { name: 'Account' })).toBeTruthy();
	});
});
