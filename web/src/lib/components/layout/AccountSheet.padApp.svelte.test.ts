// In the phone app the page's bar can be the only one, so the account menu also leads to
// the app's accounts, sharing and settings (TASK-5285).
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render, screen } from '@testing-library/svelte';
import { flushSync, tick } from 'svelte';

const ui = vi.hoisted(() => ({ isMobile: true }));
vi.mock('$app/navigation', () => ({ goto: vi.fn(), afterNavigate: vi.fn() }));
vi.mock('#lib/api/client.ts', () => ({
	api: { health: vi.fn(async () => ({ version: '1.2.3', commit: 'abcdef0123' })), auth: { logout: vi.fn() } }
}));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({ workspaceStore: { workspaces: [], current: null } }));
vi.mock('#lib/stores/ui.svelte.ts', () => ({
	uiStore: { get isMobile() { return ui.isMobile; }, closeSearch: vi.fn() }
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
import { __resetCoveredPageForTests } from '#lib/stores/coveredPage.svelte.ts';

// jsdom has no animations; end each one at once so a closed surface leaves the page.
Element.prototype.animate ??= function () {
	const animation = { onfinish: null as null | (() => void), cancel() {}, currentTime: 0, startTime: 0, finished: Promise.resolve() };
	queueMicrotask(() => animation.onfinish?.());
	return animation as unknown as Animation;
};

const rows = [
	['Switch account or server', 'accounts'],
	['Share this page', 'share'],
	['App settings', 'settings']
] as const;
let sent: string[];
const sheet = () => screen.queryByRole('dialog', { name: 'Account' });
async function settle() {
	for (let i = 0; i < 10; i++) await tick();
	flushSync();
}
async function openSheet() {
	render(AccountButton);
	screen.getByRole('button', { name: 'Account' }).click();
	await settle();
}

beforeEach(() => {
	sent = [];
	ui.isMobile = true;
	(window as unknown as Record<string, unknown>).padApp = { postMessage: (m: string) => sent.push(m) };
});
afterEach(() => {
	cleanup();
	phoneNav.sheet = null;
	delete (window as unknown as Record<string, unknown>).padApp;
	__resetCoveredPageForTests();
});

describe('in the phone app', () => {
	it('names the server under your name', async () => {
		await openSheet();
		expect(sheet()!.querySelector('.profile')!.textContent).toContain(window.location.host);
	});

	it.each(rows)('%s closes the menu, then asks the app for its sheet', async (label, message) => {
		await openSheet();
		sent = [];
		screen.getByRole('button', { name: label }).click();
		expect(sent).toEqual([]);
		await settle();
		expect(phoneNav.sheet).toBeNull();
		expect(sent).toEqual([message]);
	});

	it('says the header is on screen, with the theme chosen here', async () => {
		// The last test's header is given up on only after a moment.
		await new Promise((done) => setTimeout(done, 450));
		sent = [];
		render(AccountButton);
		await settle();
		expect(sent).toEqual(['shown system']);
		document.documentElement.setAttribute('data-theme', 'light');
		await new Promise((done) => setTimeout(done));
		await settle();
		document.documentElement.removeAttribute('data-theme');
		expect(sent).toEqual(['shown system', 'shown light']);
	});

	it('does not say the page has a bar in the wide layout, which has no account button', async () => {
		ui.isMobile = false;
		render(AccountButton);
		await settle();
		expect(sent).toEqual([]);
	});
});

it('in a browser the menu has none of it', async () => {
	delete (window as unknown as Record<string, unknown>).padApp;
	await openSheet();
	for (const [label] of rows) expect(screen.queryByRole('button', { name: label })).toBeNull();
	expect(sheet()!.querySelector('.profile')!.textContent).not.toContain(window.location.host);
});
