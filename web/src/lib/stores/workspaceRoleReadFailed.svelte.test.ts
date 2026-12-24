import { beforeEach, describe, expect, it, vi } from 'vitest';

// `membershipReadFailed` separates a role read that ERRORED, which is worth
// asking again, from one the server answered with a refusal.

const api = vi.hoisted(() => ({
	workspaces: { get: vi.fn(), me: vi.fn(), list: vi.fn(), create: vi.fn() },
}));
vi.mock('#lib/api/client.ts', () => ({ api }));

const auth = vi.hoisted(() => ({
	userId: 'user-1',
	onIdentityChange: () => () => {},
}));
vi.mock('./auth.svelte', () => ({ authStore: auth }));

const OWNER = { role: 'owner', collection_grants: [], item_grants: [] };
const down = () => new TypeError('Failed to fetch');
const refusal = (code: string) => Object.assign(new Error(code), { code });

function deferred<T>() {
	let resolve!: (v: T) => void;
	let reject!: (e: unknown) => void;
	const promise = new Promise<T>((res, rej) => { resolve = res; reject = rej; });
	return { promise, resolve, reject };
}

async function load() {
	return (await import('./workspace.svelte')).workspaceStore;
}

beforeEach(() => {
	// Fresh module per test: the store's state is module state.
	vi.resetModules();
	vi.resetAllMocks();
	auth.userId = 'user-1';
	api.workspaces.get.mockImplementation(async (slug: string) => ({ id: `id-${slug}`, slug, name: slug }));
	api.workspaces.me.mockResolvedValue(OWNER);
});

describe('workspaceStore.membershipReadFailed', () => {
	it.each([
		['a network error', down()],
		['a 500', refusal('internal_error')],
	])('is true after %s on the role read', async (_name, err) => {
		const store = await load();
		expect(store.membershipReadFailed('a')).toBe(false);
		api.workspaces.me.mockRejectedValueOnce(err);
		await store.setCurrent('a');
		expect(store.membershipReadFailed('a')).toBe(true);
		// What the UI shows is unchanged: settled, with no access.
		expect(store.membershipKnown).toBe(true);
		expect(store.isOwner).toBe(false);
	});

	it('is true after a network error on the workspace read', async () => {
		const store = await load();
		api.workspaces.get.mockRejectedValueOnce(down());
		await store.setCurrent('a');
		expect(api.workspaces.me).not.toHaveBeenCalled();
		expect(store.membershipReadFailed('a')).toBe(true);
	});

	it.each(
		(['me', 'get'] as const).flatMap((call) =>
			['forbidden', 'not_found', 'permission_denied', 'support_access_not_available', 'support_access_read_only']
				.map((code) => [code, call] as const)),
	)('is false after %s from workspaces.%s', async (code, call) => {
		const store = await load();
		api.workspaces[call].mockRejectedValueOnce(refusal(code));
		await store.setCurrent('a');
		expect(store.membershipKnown).toBe(true);
		expect(store.membershipReadFailed('a')).toBe(false);
	});

	it.each([
		['success', () => api.workspaces.me.mockResolvedValueOnce(OWNER)],
		['refusal', () => api.workspaces.me.mockRejectedValueOnce(refusal('forbidden'))],
	])('is cleared by a later %s', async (_name, answer) => {
		const store = await load();
		api.workspaces.me.mockRejectedValueOnce(down());
		await store.setCurrent('a');
		expect(store.membershipReadFailed('a')).toBe(true);
		answer();
		await store.setCurrent('a');
		expect(store.membershipReadFailed('a')).toBe(false);
	});

	it('is kept when another workspace is read successfully', async () => {
		const store = await load();
		api.workspaces.me.mockRejectedValueOnce(down());
		await store.setCurrent('a');
		await store.setCurrent('b');
		expect(store.membershipReadFailed('b')).toBe(false);
		expect(store.membershipReadFailed('a')).toBe(true);
	});

	it('is kept while a repeat read is in flight', async () => {
		const store = await load();
		api.workspaces.me.mockRejectedValueOnce(down());
		await store.setCurrent('a');
		const held = deferred<typeof OWNER>();
		api.workspaces.me.mockReturnValueOnce(held.promise);
		const repeat = store.setCurrent('a');
		expect(store.membershipReadFailed('a')).toBe(true);
		held.resolve(OWNER);
		await repeat;
		expect(store.membershipReadFailed('a')).toBe(false);
	});

	it('ignores a superseded failure that arrives after another workspace settled', async () => {
		const store = await load();
		const held = deferred<typeof OWNER>();
		api.workspaces.me.mockReturnValueOnce(held.promise);
		const first = store.setCurrent('a');
		await vi.waitFor(() => expect(api.workspaces.me).toHaveBeenCalledTimes(1));
		await store.setCurrent('b');
		held.reject(down());
		await first;
		expect(store.membershipReadFailed('b')).toBe(false);
		expect(store.membershipReadFailed('a')).toBe(false);
		expect(store.isOwner).toBe(true);
	});

	it('ignores an older failure that arrives after a newer answer for the same workspace', async () => {
		const store = await load();
		const held = deferred<typeof OWNER>();
		api.workspaces.me.mockReturnValueOnce(held.promise);
		const first = store.setCurrent('a');
		await vi.waitFor(() => expect(api.workspaces.me).toHaveBeenCalledTimes(1));
		await store.refreshCurrentMembership();
		held.reject(down());
		await first;
		expect(store.membershipReadFailed('a')).toBe(false);
		expect(store.isOwner).toBe(true);
	});

	it('is not visible to another user', async () => {
		const store = await load();
		api.workspaces.me.mockRejectedValueOnce(down());
		await store.setCurrent('a');
		auth.userId = 'user-2';
		expect(store.membershipReadFailed('a')).toBe(false);
		auth.userId = 'user-1';
		expect(store.membershipReadFailed('a')).toBe(true);
	});
});
