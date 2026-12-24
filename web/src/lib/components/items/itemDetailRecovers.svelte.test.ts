/**
 * TASK-5298: an item page that failed to load retries when the connection
 * recovers. Only a load failure retries: a healthy page is left alone (it may
 * hold unsaved text), and so is an item the server says does not exist.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render } from '@testing-library/svelte';
import { flushSync, tick } from 'svelte';

vi.mock('#lib/components/editor/Editor.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/editor/EditorBubbleMenu.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/editor/EditorLinkPopover.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/editor/RawMarkdownEditor.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/fields/FieldEditor.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/fields/TagInput.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/timeline/ItemTimeline.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/timeline/TimelineEntryList.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/ChildItems.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/BacklinksPanel.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/items/ItemCommitmentPanel.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/items/ItemCommitmentLinks.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/items/DecisionChips.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/RelationBacklinksPanel.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('./ItemPicker.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/common/QuickActionsMenu.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/common/BottomSheet.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/collections/EditCollectionModal.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/ShareDialog.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/items/CopyItemDialog.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/items/PushToAgentDialog.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/items/ItemAttachmentStrip.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/attachments/AttachmentSurfaceHost.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/collab/wsProvider.svelte.ts', () => ({
	CollabProvider: class {
		state = 'connecting';
		synced = false;
		lastOpLogID = undefined;
		itemID: string;
		awareness = { setLocalStateField() {}, on() {}, off() {}, getStates: () => new Map() };
		constructor(itemId: string) {
			this.itemID = itemId;
		}
		destroy() {}
	},
}));

const collFor = (slug: string) => ({
	id: `c-${slug}`, slug, name: slug, prefix: 'TASK',
	schema: '{"fields":[]}', settings: '{}',
});
function itemFor(slug: string, collSlug = 'tasks') {
	return {
		id: slug, slug, title: `Item ${slug}`, item_number: 1, collection_slug: collSlug, collection_id: `c-${collSlug}`,
		fields: '{}', tags: '[]', content: `body of ${slug}`, seq: 1,
		created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z',
	};
}

vi.mock('#lib/api/client.ts', () => ({
	api: {
		items: {
			get: vi.fn(async (_ws: string, slug: string) => itemFor(slug)),
			update: vi.fn(async (_ws: string, id: string) => itemFor(id)),
			flushCollabContent: vi.fn(async (_ws: string, id: string) => itemFor(id)),
			progress: vi.fn(async () => ({ total: 0, done: 0, percentage: 0 })),
		},
		collections: { get: vi.fn(async (_ws: string, slug: string) => collFor(slug)), list: vi.fn(async () => [collFor('tasks')]) },
		links: { list: vi.fn(async () => []) },
		members: { list: vi.fn(async () => ({ members: [] })) },
		agentRoles: { list: vi.fn(async () => []) },
		tags: { list: vi.fn(async () => []) },
	},
	PadApiError: class PadApiError extends Error { code = ''; },
	isUpdateConflictError: () => false,
}));
vi.mock('#lib/services/sse.svelte.ts', () => ({
	sseService: {
		onItemEvent: () => () => {},
		connect: vi.fn(), disconnect: vi.fn(),
		get connected() { return true; }, get state() { return 'open'; },
	},
}));
vi.mock('#lib/services/sync.svelte.ts', () => ({
	syncService: { onSync: () => () => {}, markSynced: vi.fn() },
}));
vi.mock('#lib/stores/localIndex.svelte.ts', () => ({
	localIndex: { bootstrap: vi.fn(async () => {}), getAll: () => [], retagCollection: vi.fn(), bootstrapStateFor: () => 'ready' },
}));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: { canEditItem: () => true, get isOwner() { return true; }, setCurrent: vi.fn(async () => {}) },
}));
vi.mock('#lib/stores/auth.svelte.ts', () => ({
	authStore: {
		get identityEpoch() { return 0; },
		get userId() { return 'u1'; },
		get user() { return { id: 'u1', name: 'A' }; },
		get authenticated() { return true; },
		identityFence: () => () => true,
		onIdentityChange: () => () => {},
	},
}));

import { api, PadApiError } from '#lib/api/client.ts';
import { signalRecovered, __resetConnectivityForTests, RETRY_DELAYS_MS } from '#lib/services/connectivity.svelte.ts';
import ItemDetail from './ItemDetail.svelte';

const itemGet = vi.mocked(api.items.get);
const collGet = vi.mocked(api.collections.get);
const offline = () => new Error('Failed to fetch');
function notFound() {
	const err = new (PadApiError as unknown as new (m: string) => Error & { code: string })('no such thing');
	err.code = 'not_found';
	return err;
}

async function settle() {
	flushSync();
	await tick();
	await new Promise((r) => setTimeout(r, 0));
	await tick();
}

/** Mount and let the first load settle, then take over the clock for the follow-ups. */
async function mount() {
	const r = render(ItemDetail, { props: { username: 'u', wsSlug: 'ws', collSlug: 'tasks', ref: 'i1' } });
	await settle();
	await settle();
	vi.useFakeTimers();
	return r;
}

async function advance(ms: number) {
	await vi.advanceTimersByTimeAsync(ms);
	flushSync();
}

async function signal() {
	signalRecovered();
	await advance(0);
}

beforeEach(() => {
	__resetConnectivityForTests(() => 0);
	itemGet.mockReset().mockImplementation(async (_ws, slug) => itemFor(slug) as never);
	collGet.mockReset().mockImplementation(async (_ws, slug) => collFor(slug) as never);
});

afterEach(() => {
	cleanup();
	__resetConnectivityForTests();
	vi.useRealTimers();
});

describe('a failed item page and the recovery signal', () => {
	it('loads the item once when the connection returns', async () => {
		itemGet.mockRejectedValueOnce(offline());
		const r = await mount();
		expect(r.container.textContent).toContain('Could not load item');
		await signal();
		expect(itemGet).toHaveBeenCalledTimes(2);
		expect(r.container.textContent).toContain('Item i1');
		expect(r.container.textContent).not.toContain('Could not load item');
		await advance(60_000);
		expect(itemGet).toHaveBeenCalledTimes(2);
	});

	it('follows up when the retry fails too', async () => {
		itemGet.mockRejectedValueOnce(offline()).mockRejectedValueOnce(offline());
		const r = await mount();
		await signal();
		expect(itemGet).toHaveBeenCalledTimes(2);
		expect(r.container.textContent).toContain('Could not load item');
		await advance(RETRY_DELAYS_MS[0]);
		expect(itemGet).toHaveBeenCalledTimes(3);
		expect(r.container.textContent).toContain('Item i1');
	});

	it('leaves a healthy page alone', async () => {
		const r = await mount();
		expect(r.container.textContent).toContain('Item i1');
		await signal();
		await advance(60_000);
		expect(itemGet).toHaveBeenCalledTimes(1);
	});

	it('does not ask again for an item that was not found', async () => {
		itemGet.mockRejectedValue(notFound());
		const r = await mount();
		expect(r.container.textContent).toContain('Could not load item');
		await signal();
		await advance(60_000);
		expect(itemGet).toHaveBeenCalledTimes(1);
	});

	it('retries when the collection request failed, even with not_found', async () => {
		collGet.mockRejectedValueOnce(notFound());
		const r = await mount();
		expect(r.container.textContent).toContain('Could not load item');
		await signal();
		expect(itemGet).toHaveBeenCalledTimes(2);
		expect(r.container.textContent).toContain('Item i1');
	});

	it('retries a load that was in flight at the signal and then failed', async () => {
		const first = Promise.withResolvers<never>();
		itemGet.mockReturnValueOnce(first.promise);
		const r = await mount();
		await signal();
		expect(itemGet).toHaveBeenCalledTimes(1);
		first.reject(offline());
		await advance(0);
		expect(r.container.textContent).toContain('Could not load item');
		await advance(RETRY_DELAYS_MS[0]);
		expect(itemGet).toHaveBeenCalledTimes(2);
		expect(r.container.textContent).toContain('Item i1');
	});

	it('hears nothing after unmount', async () => {
		itemGet.mockRejectedValue(offline());
		const r = await mount();
		r.unmount();
		await signal();
		await advance(60_000);
		expect(itemGet).toHaveBeenCalledTimes(1);
	});
});
