// Every theme switch shows the same theme, whichever one was used last.
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { cleanup, render } from '@testing-library/svelte';
import { flushSync, tick } from 'svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn(), afterNavigate: vi.fn() }));
vi.mock('$app/state', () => ({ page: { url: new URL('http://localhost/'), state: {}, params: {} } }));
vi.mock('#lib/api/client.ts', () => ({ api: { auth: { logout: vi.fn() } } }));
vi.mock('#lib/stores/auth.svelte.ts', async (orig) => {
	const real = await orig<typeof import('#lib/stores/auth.svelte.ts')>();
	const user = { name: 'Ada', email: 'ada@example.com' };
	return { ...real, authStore: new Proxy(real.authStore, { get: (t, k) => (k === 'user' ? user : Reflect.get(t, k)) }) };
});

import AccountSheet from './AccountSheet.svelte';
import AuthThemeToggle from '#lib/components/auth/AuthThemeToggle.svelte';
import { stubSystemScheme } from '#lib/stores/themeMedia.fixture.ts';

const root = document.documentElement;
beforeEach(() => root.removeAttribute('data-theme'));
afterEach(() => {
	cleanup();
	root.removeAttribute('data-theme');
	vi.unstubAllGlobals();
});

async function settle() {
	await tick();
	await Promise.resolve();
	flushSync();
}

it('the auth toggle and the account sheet follow the system, then each other', async () => {
	const system = stubSystemScheme('light');
	const auth = render(AuthThemeToggle).getByTestId('auth-theme-toggle');
	const sheet = render(AccountSheet, { open: true, onclose: vi.fn() });
	await settle();
	const row = sheet.getByRole('button', { name: 'Dark mode' });
	const pill = row.querySelector('.toggle')!;
	const shown = () => [auth.getAttribute('aria-label'), pill.classList.contains('on')];
	const light = ['Switch to dark theme', false];
	const dark = ['Switch to light theme', true];

	expect(shown()).toEqual(light);
	system.set('dark');
	await settle();
	expect(shown()).toEqual(dark);
	auth.click();
	await settle();
	expect(shown()).toEqual(light);
	expect(root.getAttribute('data-theme')).toBe('light');
	row.click();
	await settle();
	expect(shown()).toEqual(dark);
	expect(root.getAttribute('data-theme')).toBe('dark');
});
