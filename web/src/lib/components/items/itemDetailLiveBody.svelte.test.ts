/**
 * What the item page shows and sends when the item changes under it: a viewer's
 * body after a live update, the Markdown editor after a version restore, and
 * the tag list sent when a tag is added and removed again during a save.
 *
 * The editors, TagInput and HistoryView are probes that expose their live props.
 */
import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest';
import { cleanup, fireEvent, render, waitFor } from '@testing-library/svelte';
import { flushSync, tick } from 'svelte';

type Props = Record<string, unknown>;
const probes = vi.hoisted(() => ({}) as Record<string, Record<string, unknown> | undefined>);
const probe = vi.hoisted(() => (who: string) => ({
	default: (_anchor: unknown, props: Record<string, unknown>) => {
		probes[who] = props;
	},
}));
vi.mock('#lib/components/editor/Editor.svelte', () => probe('editor'));
vi.mock('#lib/components/editor/RawMarkdownEditor.svelte', () => probe('raw'));
vi.mock('#lib/components/fields/TagInput.svelte', () => probe('tags'));
vi.mock('#lib/components/timeline/HistoryView.svelte', () => probe('history'));
vi.mock('#lib/components/timeline/ItemTimeline.svelte', () => ({
	default: (_anchor: unknown, props: Record<string, unknown>) => {
		// The headless owner publishes the feed the History tab renders from.
		if (props.headless) props.feed = { entries: [], loading: false, error: null, hasMore: false, loadMore: () => {}, refresh: () => {} };
	},
}));
vi.mock('#lib/components/editor/EditorBubbleMenu.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/editor/EditorLinkPopover.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/fields/FieldEditor.svelte', () => import('../../../test/StubComponent.svelte'));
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
		state = 'connected';
		synced = true;
		lastOpLogID = 1;
		itemID: string;
		awareness = { setLocalStateField() {}, on() {}, off() {}, getStates: () => new Map() };
		constructor(itemId: string) {
			this.itemID = itemId;
		}
		destroy() {}
	},
}));

const COLL = vi.hoisted(() => ({
	id: 'c1', slug: 'tasks', name: 'Tasks', prefix: 'TASK', schema: '{"fields":[]}', settings: '{}',
}));
function itemFor(slug: string, over: Props = {}) {
	return {
		id: slug, slug, title: `Item ${slug}`, item_number: 1, collection_slug: 'tasks', collection_id: 'c1',
		fields: '{}', tags: '[]', content: `body of ${slug}`, seq: 1,
		created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z',
		...over,
	};
}

vi.mock('#lib/api/client.ts', () => ({
	api: {
		items: {
			get: vi.fn(async (_ws: string, slug: string) => itemFor(slug)),
			update: vi.fn(async (_ws: string, id: string) => itemFor(id)),
			flushCollabContent: vi.fn(async (_ws: string, id: string, content: string) => itemFor(id, { content, seq: 2 })),
			progress: vi.fn(async () => ({ total: 0, done: 0, percentage: 0 })),
		},
		collections: { get: vi.fn(async () => COLL), list: vi.fn(async () => [COLL]) },
		links: { list: vi.fn(async () => []) },
		members: { list: vi.fn(async () => ({ members: [] })) },
		agentRoles: { list: vi.fn(async () => []) },
		tags: { list: vi.fn(async () => []) },
	},
	PadApiError: class PadApiError extends Error { code = ''; },
	isUpdateConflictError: () => false,
}));
const sse = vi.hoisted(() => ({ handlers: new Set<(e: unknown) => void>() }));
vi.mock('#lib/services/sse.svelte.ts', () => ({
	sseService: {
		onItemEvent: (h: (e: unknown) => void) => {
			sse.handlers.add(h);
			return () => sse.handlers.delete(h);
		},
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
const perms = vi.hoisted(() => ({ canEdit: true }));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: { canEditItem: () => perms.canEdit, get isOwner() { return perms.canEdit; }, setCurrent: vi.fn(async () => {}) },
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
import ItemDetail from './ItemDetail.svelte';
import { page } from '$app/state';

page.params = { username: 'u', workspace: 'ws' };

async function settle() {
	flushSync();
	await tick();
	await new Promise((r) => setTimeout(r, 0));
	await tick();
}

async function mounted(who: string): Promise<Props> {
	return waitFor(() => {
		const p = probes[who];
		if (!p) throw new Error(`${who} did not mount`);
		return p;
	});
}

async function load(canEdit: boolean) {
	perms.canEdit = canEdit;
	const r = render(ItemDetail, { props: { username: 'u', wsSlug: 'ws', collSlug: 'tasks', ref: 'i1' } });
	await settle();
	await waitFor(() => expect(r.container.textContent).toContain('Item i1'));
	return r;
}

beforeEach(() => {
	for (const k of Object.keys(probes)) delete probes[k];
	sse.handlers.clear();
	vi.mocked(api.items.get).mockReset().mockImplementation(async (_ws, slug) => itemFor(slug) as never);
	vi.mocked(api.items.update).mockReset().mockImplementation(async (_ws, id) => itemFor(id) as never);
});
afterEach(() => cleanup());

describe('ItemDetail keeps up with changes to the open item', () => {
	it('a viewer sees the new body after a live update', async () => {
		await load(false);
		const editor = await mounted('editor');
		expect(editor.editable).toBe(false);
		expect(editor.content).toBe('body of i1');

		vi.mocked(api.items.get).mockImplementation(async (_ws, slug) => itemFor(slug, { content: 'new body', seq: 2 }) as never);
		for (const h of sse.handlers) h({ type: 'item_updated', item_id: 'i1' });
		await waitFor(() => expect(editor.content).toBe('new body'));
	});

	it('a version restore replaces the text of a Markdown editor opened from rich mode', async () => {
		const r = await load(true);
		const editor = await mounted('editor');
		(editor.onEditor as (e: unknown) => void)({
			isDestroyed: false,
			isEditable: true,
			storage: { markdown: { getMarkdown: () => 'edited body' } },
			commands: { setContent() {}, focus() {} },
			on() {},
			off() {},
		});
		await settle();
		(editor.onLocalChange as () => void)();
		await fireEvent.click(r.getByTitle('Raw markdown editor'));
		const raw = await mounted('raw');
		expect(raw.content).toBe('edited body');

		const history = await mounted('history');
		(history.onRestore as (item: unknown) => void)(itemFor('i1', { content: 'restored body', seq: 5 }));
		await settle();
		expect(raw.content).toBe('restored body');
	});

	it('a tag added and removed again during the first save ends up removed', async () => {
		let release!: () => void;
		vi.mocked(api.items.update).mockImplementationOnce(
			(_ws, id) => new Promise((resolve) => {
				release = () => resolve(itemFor(id, { tags: '["red"]', seq: 2 }) as never);
			}),
		);
		await load(true);
		const tags = await mounted('tags');
		const change = tags.onchange as (t: string[]) => void;
		change(['red']);
		change([]);
		const sent = () => vi.mocked(api.items.update).mock.calls.map((c) => (c[2] as { tags?: string }).tags);
		expect(sent()).toEqual(['["red"]']);

		release();
		await waitFor(() => expect(sent()).toHaveLength(2));
		expect(sent().at(-1)).toBe('[]');
	});
});
