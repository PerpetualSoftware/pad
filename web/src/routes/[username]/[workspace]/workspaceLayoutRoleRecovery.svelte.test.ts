import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, cleanup } from '@testing-library/svelte';
import { createRawSnippet, tick } from 'svelte';

const api = vi.hoisted(() => ({
	auth: { session: vi.fn() },
	workspaces: { get: vi.fn(), me: vi.fn(), list: vi.fn() },
	collections: { list: vi.fn() },
	items: { starred: vi.fn(), list: vi.fn(), get: vi.fn() },
	dashboard: { agentActivity: vi.fn() },
	tags: { list: vi.fn() },
}));

vi.mock('#lib/api/client.ts', () => ({
	api,
	setAccessRevokedHandler: () => {},
	setIdentityProvider: () => {},
	setRateLimitHandler: () => {},
	isPlanLimitError: () => false,
	planLimitMessage: () => '',
	PadApiError: class extends Error {},
}));

vi.mock('$app/navigation', () => ({
	goto: vi.fn(),
	beforeNavigate: () => {},
	afterNavigate: () => {},
	invalidateAll: vi.fn(),
	pushState: vi.fn(),
	replaceState: vi.fn(),
}));

vi.mock('#lib/services/sse.svelte.ts', () => ({
	sseService: {
		status: 'connected',
		connect: vi.fn(),
		disconnect: vi.fn(),
		onItemEvent: vi.fn(() => () => {}),
		onCollectionEvent: vi.fn(() => () => {}),
		onWorkspaceEvent: vi.fn(() => () => {}),
		onConnectionChange: vi.fn(() => () => {}),
	},
}));

vi.mock('#lib/services/sync.svelte.ts', () => ({
	syncService: {
		init: vi.fn(),
		setWorkspace: vi.fn(),
		onSync: vi.fn(() => () => {}),
		markSynced: vi.fn(),
		syncNow: vi.fn(),
		destroy: vi.fn(),
	},
}));

vi.mock('#lib/webmcp/register.ts', () => ({ registerWorkspaceTools: vi.fn(async () => null) }));

import Layout from './+layout.svelte';
import { authStore } from '#lib/stores/auth.svelte.ts';
import { workspaceStore } from '#lib/stores/workspace.svelte.ts';
import { signalRecovered, __resetConnectivityForTests, RETRY_DELAYS_MS } from '#lib/services/connectivity.svelte.ts';
import { page } from '$app/state';

const down = () => new TypeError('Failed to fetch');
const children = createRawSnippet(() => ({ render: () => '<div>leaf</div>' }));

async function settle(): Promise<void> {
	for (let i = 0; i < 10; i++) {
		await Promise.resolve();
		await tick();
	}
}

async function mountLayout() {
	const r = render(Layout, { props: { children } });
	await settle();
	return r;
}

const roleReads = () => api.workspaces.me.mock.calls.length;

// The store keeps its answers for the life of the module, so each test opens a
// workspace of its own.
let n = 0;

describe('workspace layout: a failed role read is repeated when the connection recovers', () => {
	beforeEach(async () => {
		vi.useFakeTimers();
		__resetConnectivityForTests(() => 0);
		api.collections.list.mockResolvedValue([]);
		api.items.starred.mockResolvedValue([]);
		api.workspaces.get.mockImplementation(async (slug: string) => ({ id: `id-${slug}`, slug, name: slug }));
		api.workspaces.me.mockReset();
		api.workspaces.me.mockResolvedValue({ role: 'owner' });
		api.dashboard.agentActivity.mockResolvedValue({ has_agent_activity: true });
		api.tags.list.mockResolvedValue([]);
		page.params.workspace = `ws-${++n}`;
		page.params.username = 'alice';
		api.auth.session.mockResolvedValue({ authenticated: true, user: { id: 'user-a', email: 'a@example.com' } });
		await authStore.load();
	});

	afterEach(() => {
		cleanup();
		__resetConnectivityForTests();
		authStore.clear();
		vi.useRealTimers();
	});

	it('reads the role once more and restores the owner', async () => {
		api.workspaces.me.mockRejectedValueOnce(down());
		await mountLayout();
		expect(roleReads()).toBe(1);
		expect(workspaceStore.isOwner).toBe(false);

		signalRecovered();
		await settle();
		expect(roleReads()).toBe(2);
		expect(workspaceStore.isOwner).toBe(true);

		await vi.advanceTimersByTimeAsync(60_000);
		expect(roleReads()).toBe(2);
	});

	it('recovers when the workspace read itself failed', async () => {
		api.workspaces.get.mockRejectedValueOnce(down());
		await mountLayout();
		expect(roleReads()).toBe(0);
		signalRecovered();
		await settle();
		expect(workspaceStore.isOwner).toBe(true);
	});

	it('sends nothing when the role is known', async () => {
		await mountLayout();
		expect(workspaceStore.isOwner).toBe(true);
		signalRecovered();
		await vi.advanceTimersByTimeAsync(60_000);
		expect(roleReads()).toBe(1);
	});

	it('sends nothing when the server refused', async () => {
		api.workspaces.me.mockRejectedValue(Object.assign(new Error('no'), { code: 'forbidden' }));
		await mountLayout();
		signalRecovered();
		await vi.advanceTimersByTimeAsync(60_000);
		expect(roleReads()).toBe(1);
	});

	it('follows up when the read after recovery fails too', async () => {
		api.workspaces.me.mockRejectedValueOnce(down()).mockRejectedValueOnce(down());
		await mountLayout();
		signalRecovered();
		await settle();
		expect(roleReads()).toBe(2);
		expect(workspaceStore.isOwner).toBe(false);
		await vi.advanceTimersByTimeAsync(RETRY_DELAYS_MS[0]);
		await settle();
		expect(roleReads()).toBe(3);
		expect(workspaceStore.isOwner).toBe(true);
	});

	it('follows up a first read that was in flight at recovery and then failed', async () => {
		let reject!: (e: unknown) => void;
		api.workspaces.me.mockReturnValueOnce(new Promise((_, rej) => { reject = rej; }));
		await mountLayout();
		expect(workspaceStore.membershipKnown).toBe(false);
		signalRecovered();
		await settle();
		expect(roleReads()).toBe(1);
		reject(down());
		await settle();
		await vi.advanceTimersByTimeAsync(RETRY_DELAYS_MS[0]);
		await settle();
		expect(roleReads()).toBe(2);
		expect(workspaceStore.isOwner).toBe(true);
	});

	it('stops when the layout is destroyed', async () => {
		api.workspaces.me.mockRejectedValue(down());
		const r = await mountLayout();
		signalRecovered();
		await settle();
		expect(roleReads()).toBe(2); // a follow-up is now pending
		r.unmount();
		await vi.advanceTimersByTimeAsync(60_000);
		signalRecovered();
		await vi.advanceTimersByTimeAsync(60_000);
		expect(roleReads()).toBe(2);
	});
});
