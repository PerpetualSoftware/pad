// BUG-5292: the account sheet holds the notification history and the version on a phone.
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { cleanup, render, screen } from '@testing-library/svelte';
import { flushSync, tick } from 'svelte';

const h = vi.hoisted(() => ({
	health: vi.fn(async () => ({ version: '1.2.3', commit: 'abcdef0123' })),
	navigated: [] as ((nav: { type: string }) => void)[]
}));
vi.mock('$app/navigation', () => ({
	goto: vi.fn(),
	afterNavigate: (fn: (nav: { type: string }) => void) => h.navigated.push(fn)
}));
vi.mock('#lib/api/client.ts', () => ({ api: { health: h.health, auth: { logout: vi.fn() } } }));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({ workspaceStore: { workspaces: [], current: null } }));
vi.mock('#lib/stores/ui.svelte.ts', () => ({ uiStore: { isMobile: true, closeSearch: vi.fn() } }));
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
import { toastStore } from '#lib/stores/toast.svelte.ts';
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
const avatar = () => screen.getByRole('button', { name: 'Account' });
const sheet = () => screen.queryByRole('dialog', { name: 'Account' });
const panel = () => screen.queryByRole('dialog', { name: 'Notifications' });
async function openSheet() {
	avatar().focus();
	avatar().click();
	await settle();
}

beforeEach(() => {
	h.navigated.length = 0;
	render(AccountButton);
});
afterEach(() => {
	cleanup();
	phoneNav.sheet = null;
	toastStore.clearHistory();
	__resetCoveredPageForTests();
});

it('asks for the version when the sheet opens, and shows it', async () => {
	await settle();
	expect(h.health).not.toHaveBeenCalled();
	await openSheet();
	expect(sheet()!.textContent).toContain('v1.2.3 (abcdef0)');
});

it('shows the unread count, opens the panel in place of the sheet, and returns focus to the avatar', async () => {
	toastStore.show('First problem', 'error');
	toastStore.show('Second problem', 'error');
	await openSheet();
	screen.getByRole('button', { name: 'Notifications, 2 unread' }).click();
	await settle();
	expect(sheet()).toBeNull();
	expect(document.querySelectorAll('.panel[role="dialog"]')).toHaveLength(1);
	expect(panel()!.textContent).toContain('Second problem');
	expect(panel()!.contains(document.activeElement)).toBe(true);

	screen.getByRole('button', { name: 'Close notifications' }).click();
	await settle();
	expect(panel()).toBeNull();
	expect(document.activeElement).toBe(avatar());

	await openSheet();
	expect(screen.getByRole('button', { name: 'Notifications' }), 'the panel marked them read').toBeTruthy();
});

it('closes the panel when a notification link leaves the page', async () => {
	await openSheet();
	screen.getByRole('button', { name: 'Notifications' }).click();
	await settle();
	expect(panel()).not.toBeNull();
	for (const fn of h.navigated) fn({ type: 'link' });
	await settle();
	expect(panel()).toBeNull();
});
