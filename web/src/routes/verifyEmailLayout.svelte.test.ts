import { cleanup, render, screen, waitFor } from '@testing-library/svelte';
import { createRawSnippet } from 'svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { page } from '$app/state';
import { api, type AuthSession } from '#lib/api/client.ts';
import { authStore } from '#lib/stores/auth.svelte.ts';
import Layout from './+layout.svelte';

const goto = vi.hoisted(() => vi.fn());
vi.mock('$app/navigation', async (importOriginal) => ({
	...await importOriginal<typeof import('$app/navigation')>(),
	goto,
	afterNavigate: vi.fn()
}));
vi.mock('#lib/services/accessStream.svelte.ts', () => ({ accessStream: { start: vi.fn() } }));

const children = createRawSnippet(() => ({ render: () => '<div>Page content</div>' }));
const signedOut = { authenticated: false } as AuthSession;

beforeEach(() => {
	goto.mockClear();
	// Keep unrelated shell services offline.
	vi.stubGlobal('fetch', vi.fn(() => new Promise(() => {})));
});

afterEach(() => {
	cleanup();
	authStore.clear();
	vi.restoreAllMocks();
	vi.unstubAllGlobals();
});

describe('email verification links in the root layout', () => {
	it.each([
		['a signed-out session', signedOut],
		['an instance that needs setup', { ...signedOut, setup_required: true } as AuthSession],
		['an empty session response', null as unknown as AuthSession]
	])('keeps the link open for %s', async (_name, session) => {
		vi.spyOn(api.auth, 'session').mockResolvedValue(session);
		page.url = new URL('http://localhost/verify-email/tok123');
		render(Layout, { props: { children } });
		await screen.findByText('Page content');
		expect(goto).not.toHaveBeenCalled();
		expect(document.querySelector('.app-layout')).toBeNull();
	});

	it('sends a signed-out visit to an app page to /login', async () => {
		vi.spyOn(api.auth, 'session').mockResolvedValue(signedOut);
		page.url = new URL('http://localhost/agenda?audience=agents');
		render(Layout, { props: { children } });
		await waitFor(() => expect(goto).toHaveBeenCalledExactlyOnceWith('/login?redirect=%2Fagenda%3Faudience%3Dagents', { replaceState: true }));
	});
});
