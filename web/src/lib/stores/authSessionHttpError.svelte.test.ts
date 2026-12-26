import { afterEach, expect, it, vi } from 'vitest';
import { authStore } from './auth.svelte';

// Uses the real API client: the status check under test lives there.
afterEach(() => vi.unstubAllGlobals());

const json = (status: number, body: unknown) =>
	new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

it('a JSON error from /auth/session rejects and is not reported as a sign-out (TASK-5366)', async () => {
	const fetchMock = vi
		.fn()
		.mockResolvedValueOnce(json(200, { authenticated: true, user: { id: 'u1', email: 'u1@example.com' } }))
		.mockResolvedValueOnce(json(500, { error: { code: 'internal_error', message: 'Failed to check user count' } }))
		.mockResolvedValueOnce(json(200, { authenticated: false }));
	vi.stubGlobal('fetch', fetchMock);

	await authStore.load();
	expect(authStore.userId).toBe('u1');
	const changed = vi.fn();
	const off = authStore.onIdentityChange(changed);

	await expect(authStore.load()).rejects.toMatchObject({ code: 'internal_error' });
	expect(changed).not.toHaveBeenCalled();

	// A signed-out visitor is a 200, and still counts as a sign-out.
	await authStore.load();
	expect(changed).toHaveBeenCalledExactlyOnceWith('u1');
	off();
});
