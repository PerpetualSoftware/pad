/**
 * TASK-5336 — a file dropped on the attachments strip attaches to the item, like
 * one dropped on the header or the properties. The strip is REAL here: the zone is
 * only as good as the wiring between it and ItemDetail.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render, waitFor } from '@testing-library/svelte';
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

let rows: Record<string, unknown>[] = [];
const coll = { id: 'c-tasks', slug: 'tasks', name: 'tasks', prefix: 'TASK', schema: '{"fields":[]}', settings: '{}' };
const item = {
	id: 'i1', slug: 'i1', title: 'Item i1', item_number: 1, collection_slug: 'tasks', collection_id: 'c-tasks',
	fields: '{}', tags: '[]', content: 'body', seq: 1,
	created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z',
};

vi.mock('#lib/api/client.ts', () => ({
	api: {
		attachments: {
			upload: vi.fn(async (_ws: string, file: File) => ({
				id: file.name, filename: file.name, mime: file.type, size: file.size,
			})),
			list: vi.fn(async () => ({ attachments: rows, total: rows.length, limit: 50, offset: 0 })),
			listDeleted: vi.fn(async () => ({ available: false })),
			downloadUrl: (ws: string, id: string) => `/api/v1/workspaces/${ws}/attachments/${id}`,
		},
		items: {
			get: vi.fn(async () => item),
			update: vi.fn(async () => item),
			flushCollabContent: vi.fn(async () => item),
			progress: vi.fn(async () => ({ total: 0, done: 0, percentage: 0 })),
		},
		collections: { get: vi.fn(async () => coll), list: vi.fn(async () => [coll]) },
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
	localIndex: { bootstrap: vi.fn(async () => {}), getAll: () => [], retagCollection: vi.fn(), bootstrapStateFor: () => 'cold' },
}));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: { canEditItem: vi.fn(() => true), get isOwner() { return true; }, setCurrent: vi.fn(async () => {}) },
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

import { api } from '#lib/api/client.ts';
import { workspaceStore } from '#lib/stores/workspace.svelte.ts';
import ItemDetail from './ItemDetail.svelte';
import { page } from '$app/state';

// A workspace route, so the workspace scope these components read forwards
// to the mocked global stores (TASK-4902).
page.params = { username: 'u', workspace: 'ws' };

const files = [new File(['a'], 'a.txt'), new File(['b'], 'b.txt')];
const upload = vi.mocked(api.attachments.upload);
let peekingNow = $state(false);

const row = {
	id: 'att-1', workspace_id: 'w', uploaded_by: 'u1', storage_key: 'k', content_hash: 'h',
	mime_type: 'application/zip', size_bytes: 10, filename: 'old.zip', created_at: '2026-01-01T00:00:00Z',
};

async function settle() {
	flushSync();
	await tick();
	await new Promise((r) => setTimeout(r, 0));
	await tick();
}

async function mount() {
	const r = render(ItemDetail, {
		props: { username: 'u', wsSlug: 'ws', collSlug: 'tasks', ref: 'i1', get peeking() { return peekingNow; } },
	});
	await settle();
	await waitFor(() => expect(r.container.textContent).toContain('Item i1'));
	return r;
}

async function mountWithStrip() {
	const r = await mount();
	await waitFor(() => expect(r.container.querySelector('.attachment-strip .att-tile')).not.toBeNull());
	return { ...r, tile: r.container.querySelector('.attachment-strip .att-tile')! };
}

function drag(target: Element, type: string, types = ['Files']) {
	const dataTransfer = { types, files: type === 'drop' ? files : [], dropEffect: 'none' };
	const event = Object.assign(new Event(type, { bubbles: true, cancelable: true }), { dataTransfer });
	target.dispatchEvent(event);
	flushSync();
	return { taken: event.defaultPrevented, dropEffect: dataTransfer.dropEffect };
}

beforeEach(() => {
	rows = [row];
	peekingNow = false;
	upload.mockClear();
	vi.mocked(api.items.update).mockClear();
	vi.mocked(api.items.flushCollabContent).mockClear();
	vi.mocked(workspaceStore.canEditItem).mockReturnValue(true);
});
afterEach(cleanup);

describe('a file dropped on the attachments strip', () => {
	it('shows the hint on the strip alone, and attaches to the item without touching the body', async () => {
		const { container, tile } = await mountWithStrip();
		expect(drag(tile, 'dragover')).toEqual({ taken: true, dropEffect: 'copy' });
		expect(container.querySelectorAll('.attachment-drop-hint')).toHaveLength(1);
		expect(container.querySelector('.attachment-strip > .attachment-drop-hint')?.textContent).toBe('Drop to attach');
		drag(tile, 'dragleave');
		expect(container.querySelector('.attachment-drop-hint')).toBeNull();
		drag(tile, 'dragover');
		expect(upload).not.toHaveBeenCalled();
		expect(drag(tile, 'drop').taken).toBe(true);
		expect(container.querySelector('.attachment-drop-hint')).toBeNull();
		await waitFor(() => expect(upload).toHaveBeenCalledTimes(2));
		expect(upload).toHaveBeenNthCalledWith(1, 'ws', files[0], item.id);
		expect(upload).toHaveBeenNthCalledWith(2, 'ws', files[1], item.id);
		expect(api.items.update).not.toHaveBeenCalled();
		expect(api.items.flushCollabContent).not.toHaveBeenCalled();
	});

	it.each([
		['a tile', ['application/x-pad-attachment+json']],
		// A browser may add Files to the drag of an in-page image.
		['an image tile', ['application/x-pad-attachment+json', 'text/uri-list', 'Files']],
		['text', ['text/plain']],
	])('ignores a drag of %s, on every zone', async (_name, types) => {
		const { container, tile } = await mountWithStrip();
		for (const target of [tile, container.querySelector('.title')!, container.querySelector('.fields-panel')!]) {
			expect(drag(target, 'dragover', types).taken).toBe(false);
			expect(container.querySelector('.attachment-drop-hint')).toBeNull();
			expect(drag(target, 'drop', types).taken).toBe(false);
		}
		expect(upload).not.toHaveBeenCalled();
	});

	// `rows` also stand in an archived item's strip: the tiles stay, the zone does not.
	it.each(['read-only', 'peeking', 'archived'])('refuses the drop when %s', async (mode) => {
		vi.mocked(workspaceStore.canEditItem).mockReturnValue(mode !== 'read-only');
		if (mode === 'archived') {
			vi.mocked(api.items.get).mockResolvedValueOnce({ ...item, deleted_at: item.updated_at } as Awaited<ReturnType<typeof api.items.get>>);
		}
		const { container, tile } = await mountWithStrip();
		if (mode === 'peeking') {
			peekingNow = true;
			await settle();
		}
		expect(drag(tile, 'dragover').taken).toBe(false);
		expect(container.querySelector('.attachment-drop-hint')).toBeNull();
		expect(drag(tile, 'drop').taken).toBe(false);
		expect(upload).not.toHaveBeenCalled();
	});

	it('renders no strip, and no stand-in for it, on an item with no attachments', async () => {
		rows = [];
		const { container } = await mount();
		await waitFor(() => expect(api.attachments.list).toHaveBeenCalled());
		await settle();
		expect(container.querySelector('.attachment-strip')).toBeNull();
		// Only the header and the properties are zones; nothing sits before the body.
		expect(container.querySelectorAll('.attachment-drop-zone')).toHaveLength(2);
		expect(container.querySelector('.content-panel')?.previousElementSibling?.classList).toContain('fields-panel');
	});
});
