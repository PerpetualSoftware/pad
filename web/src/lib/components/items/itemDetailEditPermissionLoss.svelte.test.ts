/**
 * BUG-5524: a tab that loses edit permission while typing keeps its text. The
 * collab provider is torn down on the loss, so the text must be kept before
 * that, and the kept-draft notice must show it, to copy, without a reload.
 * BUG-5600: the notice stays away while the editor still holds the text.
 */
import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest';
import { cleanup, fireEvent, render, waitFor } from '@testing-library/svelte';
import { flushSync, tick } from 'svelte';
import { readFileSync } from 'node:fs';

// The editor stub records its props and is destroyed with its branch, like the
// real one: text read after that is gone.
const editor = vi.hoisted(() => ({ props: [] as Record<string, unknown>[], destroyed: false }));
vi.mock('#lib/components/editor/Editor.svelte', () => ({
	default: (_anchor: unknown, props: Record<string, unknown>) => {
		editor.props.push(props);
		if (props.editable !== false) $effect(() => () => void (editor.destroyed = true));
	},
}));
vi.mock('#lib/components/editor/EditorBubbleMenu.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/editor/EditorLinkPopover.svelte', () => import('../../../test/StubComponent.svelte'));
const raw = vi.hoisted(() => ({ onUpdate: null as ((md: string) => void) | null }));
vi.mock('#lib/components/editor/RawMarkdownEditor.svelte', () => ({
	default: (_anchor: unknown, props: { onUpdate: (md: string) => void }) => {
		raw.onUpdate = props.onUpdate;
	},
}));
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

// Text sent moments ago: not overdue, so only editsMayBeMissing reports it.
const provider = vi.hoisted(() => ({ destroyed: 0 }));
vi.mock('#lib/collab/wsProvider.svelte.ts', () => ({
	CollabProvider: class {
		state = 'synced';
		synced = true;
		editsMayBeMissing = true;
		editsAtRiskOnClose = false;
		lastOpLogID = 42;
		itemID: string;
		awareness = { setLocalStateField() {}, on() {}, off() {}, getStates: () => new Map() };
		constructor(itemId: string) {
			this.itemID = itemId;
		}
		destroy() {
			provider.destroyed++;
		}
	},
}));

const COLL = vi.hoisted(() => ({
	id: 'c1',
	slug: 'tasks',
	name: 'Tasks',
	prefix: 'TASK',
	schema: '{"fields":[]}',
	settings: '{}',
}));
function itemFor(slug: string) {
	return {
		id: slug,
		slug,
		title: `Item ${slug}`,
		item_number: 1,
		collection_slug: 'tasks',
		collection_id: 'c1',
		fields: '{}',
		tags: '[]',
		content: `original body of ${slug}`,
		seq: 1,
		created_at: '2026-01-01T00:00:00Z',
		updated_at: '2026-01-01T00:00:00Z',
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
		collections: { get: vi.fn(async () => COLL), list: vi.fn(async () => [COLL]) },
		links: { list: vi.fn(async () => []) },
		members: { list: vi.fn(async () => ({ members: [] })) },
		agentRoles: { list: vi.fn(async () => []) },
		tags: { list: vi.fn(async () => []) },
	},
	PadApiError: class PadApiError extends Error {
		code = '';
	},
	isUpdateConflictError: () => false,
	isSupersededWriteError: () => false,
}));

vi.mock('#lib/services/sse.svelte.ts', () => ({
	sseService: {
		onItemEvent: () => () => {},
		connect: vi.fn(),
		disconnect: vi.fn(),
		get connected() {
			return true;
		},
		get state() {
			return 'open';
		},
	},
}));
vi.mock('#lib/services/sync.svelte.ts', () => ({
	syncService: {
		onSync: () => () => {},
		markSynced: vi.fn(),
	},
}));
vi.mock('#lib/stores/localIndex.svelte.ts', () => ({
	localIndex: {
		bootstrap: vi.fn(async () => {}),
		getAll: () => [],
		retagCollection: vi.fn(),
		bootstrapStateFor: () => 'cold',
	},
}));
const perms = vi.hoisted(() => ({ read: () => true }));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: {
		canEditItem: () => perms.read(),
		get isOwner() {
			return true;
		},
		setCurrent: vi.fn(async () => {}),
	},
}));
vi.mock('#lib/stores/auth.svelte.ts', () => ({
	authStore: {
		get identityEpoch() {
			return 0;
		},
		get userId() {
			return 'u1';
		},
		get user() {
			return { id: 'u1', name: 'A' };
		},
		get authenticated() {
			return true;
		},
		identityFence: () => () => true,
		onIdentityChange: () => () => {},
	},
}));

import ItemDetail from './ItemDetail.svelte';
import { api } from '#lib/api/client.ts';
import { offerKeptDraft, readRefusedRawDraft } from '#lib/items/refusedRawDraft.ts';
import { page } from '$app/state';

// A workspace route, so the workspace scope these components read forwards
// to the mocked global stores (TASK-4902).
page.params = { username: 'u', workspace: 'ws' };

let canEdit = $state(true);

beforeEach(() => {
	localStorage.clear();
	editor.props = [];
	editor.destroyed = false;
	provider.destroyed = 0;
	canEdit = true;
	perms.read = () => canEdit;
});
afterEach(() => cleanup());

describe('ItemDetail: edit permission lost while typing (BUG-5524)', () => {
	it('keeps the live text before the editor goes, and offers it to copy but not to restore', async () => {
		const r = render(ItemDetail, { props: { username: 'u', wsSlug: 'ws', collSlug: 'tasks', ref: 'i1' } });
		const rich = await waitFor(() => {
			const p = editor.props.find((s) => s.editable !== false && typeof s.onEditor === 'function');
			if (!p) throw new Error('rich editor did not mount');
			return p;
		});
		(rich.onEditor as (e: unknown) => void)({
			get isDestroyed() {
				return editor.destroyed;
			},
			isEditable: true,
			storage: { markdown: { getMarkdown: () => 'typed as permission went' } },
			commands: { setContent() {}, focus() {} },
			on() {},
			off() {},
		});
		flushSync();
		await tick();
		expect(r.queryByTestId('refused-raw-draft'), 'PREMISE: nothing kept yet').toBeNull();

		canEdit = false;
		flushSync();
		await tick();

		expect(editor.destroyed && provider.destroyed === 1, 'PREMISE: the editor and its provider went').toBe(true);
		expect(offerKeptDraft('u1', 'i1', 'original body of i1', () => false)?.draft.markdown).toBe('typed as permission went');
		expect(r.getByTestId('refused-raw-draft-waiting').textContent).toBe(
			"You can't edit this item now, so this can't be restored. You can still copy it.",
		);
		expect((r.getByRole('button', { name: 'Restore it' }) as HTMLButtonElement).disabled).toBe(true);
		expect((r.getByRole('button', { name: 'Copy it' }) as HTMLButtonElement).disabled).toBe(false);
		expect((r.getByRole('button', { name: 'Discard' }) as HTMLButtonElement).disabled).toBe(false);
		// The crash keeper's next tick must not read the missing provider as saved.
		expect(readFileSync('src/lib/components/items/ItemDetail.svelte', 'utf8')).toMatch(
			/registerCrashDraftKeeper\(\{[\s\S]*?writable: \(\) => canEdit,[\s\S]*?\n\t\t\}\);/,
		);
	});
});

describe('ItemDetail: unsaved Markdown the editor still holds (BUG-5600)', () => {
	it('is not offered back when another save moves the item on', async () => {
		vi.mocked(api.items.update).mockImplementation((async (_ws: string, id: string, patch: { content?: string; title?: string }) => {
			if (patch.content !== undefined) throw new Error('not stored');
			return { ...itemFor(id), title: patch.title, seq: 2 };
		}) as never);
		const r = render(ItemDetail, { props: { username: 'u', wsSlug: 'ws', collSlug: 'tasks', ref: 'i1' } });
		await fireEvent.click(await r.findByTitle('Raw markdown editor'));
		await waitFor(() => expect(raw.onUpdate).not.toBeNull());
		raw.onUpdate!('typed in Markdown');
		await waitFor(() => expect(readRefusedRawDraft('u1', 'i1')?.markdown).toBe('typed in Markdown'), { timeout: 4000 });

		await fireEvent.click(r.getByRole('button', { name: 'Item i1' }));
		const title = r.getByRole('textbox', { name: 'Item title' });
		await fireEvent.input(title, { target: { value: 'Renamed' } });
		await fireEvent.keyDown(title, { key: 'Enter' });
		await r.findByRole('button', { name: 'Renamed' });
		flushSync();
		await tick();

		expect(r.queryByTestId('refused-raw-draft')).toBeNull();
		expect(readRefusedRawDraft('u1', 'i1')?.markdown, 'still kept for a crash').toBe('typed in Markdown');
	}, 10000);
});
