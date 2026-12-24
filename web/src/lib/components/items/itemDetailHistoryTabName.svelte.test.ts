// TASK-5298: the History tab shows its count beside its label, which read as
// one word ("History2"). With a count it now has a spoken name.
import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, render, screen } from '@testing-library/svelte';

vi.mock('#lib/components/editor/Editor.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/editor/EditorBubbleMenu.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/editor/EditorLinkPopover.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/editor/RawMarkdownEditor.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/fields/FieldEditor.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/fields/TagInput.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/timeline/ItemTimeline.svelte', () => import('../../../test/HistoryFeedStub.svelte'));
vi.mock('#lib/components/timeline/HistoryView.svelte', () => import('../../../test/StubComponent.svelte'));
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

import ItemDetail from './ItemDetail.svelte';

const autosave = (n: number) => ({
	id: `v${n}`, kind: 'version', created_at: `2026-01-0${n}T00:00:00Z`, actor: 'user', actor_name: 'A',
	version: { id: `v${n}`, source: 'collab-snapshot', created_by: 'user' },
});

afterEach(cleanup);

it.each([
	[0, 'History', false],
	[1, 'History, 1 entry', true],
	[2, 'History, 2 entries', true],
])('with %i entries the tab is named "%s"', async (count, name, labeled) => {
	(globalThis as { __historyEntries?: unknown[] }).__historyEntries = [1, 2].slice(0, count).map(autosave);
	render(ItemDetail, { props: { username: 'u', wsSlug: 'ws', collSlug: 'tasks', ref: 'i1' } });
	const tab = await screen.findByRole('tab', { name });
	expect(tab.hasAttribute('aria-label')).toBe(labeled);
	expect(tab).toHaveTextContent(count ? `History${count}` : 'History');
	expect(screen.getByRole('tab', { name: 'Details' })).not.toHaveAttribute('aria-label');
	expect(screen.getByRole('tab', { name: 'Relationships' })).not.toHaveAttribute('aria-label');
});
