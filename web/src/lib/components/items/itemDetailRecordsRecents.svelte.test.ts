import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, render, screen } from '@testing-library/svelte';
import { authStore } from '#lib/stores/auth.svelte.ts';
import { recentItems } from '#lib/stores/recentItems.svelte.ts';
import ItemDetail from './ItemDetail.svelte';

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

vi.mock('#lib/api/client.ts', () => ({
	api: {
		auth: { session: async () => ({
			authenticated: true, item_history_available: true, user: { id: 'u', item_history: false }
		}) },
		items: {
			get: async () => ({
				id: 'i1', slug: 'first', title: 'First item', item_number: 1,
				collection_id: 'c1', collection_slug: 'tasks', fields: '{}', tags: '[]', content: '',
				created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z'
			}),
			progress: async () => ({ total: 0, done: 0, percentage: 0 })
		},
		collections: { get: async () => ({
			id: 'c1', slug: 'tasks', name: 'Tasks', prefix: 'TASK', schema: '{"fields":[]}', settings: '{}'
		}) },
		links: { list: async () => [] },
		members: { list: async () => ({ members: [] }) },
		agentRoles: { list: async () => [] },
		tags: { list: async () => [] }
	},
	PadApiError: class extends Error {}
}));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: { canEditItem: () => false, setCurrent: async () => {} }
}));
vi.mock('#lib/stores/localIndex.svelte.ts', () => ({
	localIndex: { bootstrap: async () => {}, bootstrapStateFor: () => 'ready', getAll: () => [] }
}));
vi.mock('#lib/services/sse.svelte.ts', () => ({
	sseService: { onItemEvent: () => () => {}, connected: true, state: 'open' }
}));
vi.mock('#lib/services/sync.svelte.ts', () => ({
	syncService: { onSync: () => () => {} }
}));

afterEach(() => {
	cleanup();
	authStore.clear();
});

it('records the loaded item in recents without storing navigation history when disabled', async () => {
	await authStore.load();
	render(ItemDetail, { props: { username: 'owner', wsSlug: 'home', collSlug: 'tasks', ref: 'i1' } });
	await screen.findByRole('heading', { name: 'First item' });
	expect(recentItems.items.map(row => row.item_id)).toContain('i1');
	expect(Object.keys(sessionStorage).some(key => key.startsWith('pad-item-history:'))).toBe(false);
});
