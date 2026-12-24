import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest';
import { cleanup, render, screen } from '@testing-library/svelte';

// TASK-2203 (audit C46): a failed load is an error with a retry, never
// "No starred items". Since TASK-2231 the page makes no request of its own:
// the starred store's load (which the workspace layout starts) is the one that
// can fail, so this drives that load, with the index and the collection list
// ready.

const answers = vi.hoisted(() => ({ next: [] as Array<'fail' | 'forbidden' | 'empty'> }));
const enterIndex = vi.hoisted(() => vi.fn());

vi.mock('#lib/api/client.ts', () => ({
	api: {
		items: {
			starred: vi.fn(async () => {
				const a = answers.next.shift() ?? 'empty';
				if (a === 'fail') throw new Error('Service unavailable');
				if (a === 'forbidden') throw Object.assign(new Error('Forbidden'), { code: 'forbidden' });
				return [];
			}),
		},
		collections: { list: vi.fn(async () => []) },
	},
}));
vi.mock('#lib/stores/localIndex.svelte.ts', async () => ({
	localIndex: (await import('../../../../test/mocks/indexedPageStores.svelte')).localIndex,
}));
vi.mock('#lib/stores/workspaceIndexEntry.ts', async () => {
	const { enterWorkspaceIndex } = await import('../../../../test/mocks/indexedPageStores.svelte');
	enterIndex.mockImplementation(enterWorkspaceIndex);
	return { enterWorkspaceIndex: enterIndex };
});
vi.mock('#lib/stores/collections.svelte.ts', async () => ({
	collectionStore: (await import('../../../../test/mocks/indexedPageStores.svelte')).collectionStore,
}));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({ workspaceStore: { current: null, setCurrent: vi.fn(async () => {}) } }));
vi.mock('#lib/stores/auth.svelte.ts', () => ({
	authStore: {
		get identityEpoch() { return 0; },
		get userId() { return 'u1'; },
		identityFence: () => () => true,
		onIdentityChange: () => () => {},
	},
}));
vi.mock('#lib/scroll/restore.svelte.ts', () => ({
	createScrollRestoration: () => ({ snapshot: { capture: () => null, restore: () => {} } }),
}));

import { page } from '$app/state';
import StarredPage from './+page.svelte';
import { api } from '#lib/api/client.ts';
import { starredStore } from '#lib/stores/starred.svelte.ts';
import { fake, resetFake } from '../../../../test/mocks/indexedPageStores.svelte';
import { signalRecovered, __resetConnectivityForTests, RETRY_DELAYS_MS } from '#lib/services/connectivity.svelte.ts';

beforeEach(() => {
	answers.next = [];
	resetFake();
	vi.mocked(api.items.starred).mockClear();
	__resetConnectivityForTests();
	page.params = { username: 'dave', workspace: 'ws' };
	page.url = new URL('http://localhost/dave/ws/starred');
});
afterEach(() => {
	cleanup();
	starredStore.clear();
});

describe('Starred: a failed load is not an empty list (TASK-2203)', () => {
	it('shows the error and a retry; the retry that finds nothing shows the empty state', async () => {
		answers.next = ['fail', 'empty'];
		void starredStore.load('ws');
		render(StarredPage);
		await screen.findByText("Couldn't load your starred items");
		expect(screen.queryByText('No starred items')).toBeNull();
		screen.getByRole('button', { name: 'Try again' }).click();
		await screen.findByText('No starred items');
		expect(screen.queryByText("Couldn't load your starred items")).toBeNull();
	});

	it('a refusal says so and offers no retry', async () => {
		answers.next = ['forbidden'];
		void starredStore.load('ws');
		render(StarredPage);
		await screen.findByText("You don't have access to your starred items");
		expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull();
	});
});

describe('Starred: a failed page reloads when the connection returns', () => {
	const starred = vi.mocked(api.items.starred);

	it('reloads the stars when they failed', async () => {
		answers.next = ['fail', 'empty'];
		void starredStore.load('ws');
		render(StarredPage);
		await screen.findByText("Couldn't load your starred items");
		signalRecovered();
		await screen.findByText('No starred items');
		expect(starred).toHaveBeenCalledTimes(2);
	});

	it('reloads the index when it failed, and leaves the loaded stars alone', async () => {
		fake.indexState = 'error';
		await starredStore.load('ws');
		render(StarredPage);
		await screen.findByText("Couldn't load your starred items");
		const before = fake.entries;
		fake.indexOnEntry = 'ready';
		signalRecovered();
		await screen.findByText('No starred items');
		expect(fake.entries).toBe(before + 1);
		expect(starred).toHaveBeenCalledTimes(1);
	});

	it('reloads the collection list when it failed', async () => {
		fake.collectionsFresh = false;
		fake.collectionFailures = 1;
		await starredStore.load('ws');
		render(StarredPage);
		await screen.findByText("Couldn't load your starred items");
		expect(fake.ensures).toBe(1);
		signalRecovered();
		await screen.findByText('No starred items');
		expect(fake.ensures).toBe(2);
	});

	it('follows up when the reload fails too', async () => {
		answers.next = ['fail', 'fail', 'empty'];
		await starredStore.load('ws');
		__resetConnectivityForTests(() => 0);
		render(StarredPage);
		await screen.findByText("Couldn't load your starred items");
		vi.useFakeTimers();
		try {
			signalRecovered();
			await vi.advanceTimersByTimeAsync(0);
			expect(starred).toHaveBeenCalledTimes(2);
			await vi.advanceTimersByTimeAsync(RETRY_DELAYS_MS[0]);
			expect(starred).toHaveBeenCalledTimes(3);
			expect(screen.getByText('No starred items')).toBeTruthy();
		} finally {
			vi.useRealTimers();
		}
	});

	it('leaves a healthy page alone', async () => {
		await starredStore.load('ws');
		render(StarredPage);
		await screen.findByText('No starred items');
		const before = [fake.entries, fake.ensures];
		signalRecovered();
		await new Promise((r) => setTimeout(r, 20));
		expect([fake.entries, fake.ensures]).toEqual(before);
		expect(starred).toHaveBeenCalledTimes(1);
	});

	it('does not ask again after a refusal', async () => {
		answers.next = ['forbidden'];
		await starredStore.load('ws');
		render(StarredPage);
		await screen.findByText("You don't have access to your starred items");
		const before = [fake.entries, fake.ensures];
		signalRecovered();
		await new Promise((r) => setTimeout(r, 20));
		expect([fake.entries, fake.ensures]).toEqual(before);
		expect(starred).toHaveBeenCalledTimes(1);
	});
});
