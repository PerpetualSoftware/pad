/**
 * TASK-5254: the phone Properties toggle, on the real ItemDetail with the real
 * field editors. Which rows CSS then hides is e2e/task-5254-compact-item's job:
 * jsdom has no layout, so this checks the classes, the labels and the writes.
 */
import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest';
import { cleanup, fireEvent, render, waitFor } from '@testing-library/svelte';
import { flushSync, tick } from 'svelte';
import { page } from '$app/state';

vi.mock('$lib/components/editor/Editor.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('$lib/components/editor/EditorBubbleMenu.svelte', () => import('../../../test/PresenceProbe.svelte'));
vi.mock('$lib/components/editor/EditorLinkPopover.svelte', () => import('../../../test/PresenceProbe.svelte'));
vi.mock('$lib/components/editor/RawMarkdownEditor.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('$lib/components/timeline/ItemTimeline.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('$lib/components/timeline/TimelineEntryList.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('$lib/components/ChildItems.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('$lib/components/BacklinksPanel.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('$lib/components/items/ItemCommitmentPanel.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('$lib/components/items/ItemCommitmentLinks.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('$lib/components/items/DecisionChips.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('$lib/components/RelationBacklinksPanel.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('./ItemPicker.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('$lib/components/common/QuickActionsMenu.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('$lib/components/common/BottomSheet.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('$lib/components/collections/EditCollectionModal.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('$lib/components/ShareDialog.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('$lib/components/items/CopyItemDialog.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('$lib/components/items/PushToAgentDialog.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('$lib/components/items/ItemAttachmentStrip.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('$lib/components/attachments/AttachmentSurfaceHost.svelte', () => import('../../../test/StubComponent.svelte'));

vi.mock('$lib/collab/wsProvider.svelte', () => ({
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
	id: 'c1', slug: 'tasks', name: 'Tasks', prefix: 'TASK', schema: '', settings: '{}',
}));
function itemFor(slug: string) {
	return {
		id: slug, slug, title: `Item ${slug}`, item_number: 1, collection_slug: 'tasks', collection_id: 'c1',
		fields: '{"status":"open","note":"saved"}', tags: '["one"]', content: `body of ${slug}`, seq: 1,
		created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z',
	};
}

vi.mock('$lib/api/client', () => ({
	api: {
		items: {
			get: vi.fn(async (_ws: string, slug: string) => itemFor(slug)),
			update: vi.fn(async (_ws: string, id: string) => itemFor(id)),
			flushCollabContent: vi.fn(async (_ws: string, id: string) => itemFor(id)),
			progress: vi.fn(async () => ({ total: 0, done: 0, percentage: 0 })),
		},
		collections: { get: vi.fn(async () => COLL), list: vi.fn(async () => [COLL]) },
		links: { list: vi.fn(async () => []) },
		members: { list: vi.fn(async () => ({ members: [{ user_id: 'u1', user_name: 'Ada', user_email: 'a@example.com', role: 'owner' }] })) },
		agentRoles: { list: vi.fn(async () => [{ id: 'r1', slug: 'impl', name: 'Implementer', icon: '', sort_order: 0 }]) },
		tags: { list: vi.fn(async () => []) },
	},
	PadApiError: class PadApiError extends Error { code = ''; },
	isUpdateConflictError: () => false,
}));
vi.mock('$lib/services/sse.svelte', () => ({
	sseService: {
		onItemEvent: () => () => {},
		connect: vi.fn(), disconnect: vi.fn(),
		get connected() { return true; }, get state() { return 'open'; },
	},
}));
vi.mock('$lib/services/sync.svelte', () => ({
	syncService: { onSync: () => () => {}, markSynced: vi.fn() },
}));
vi.mock('$lib/stores/localIndex.svelte', () => ({
	localIndex: { bootstrap: vi.fn(async () => {}), getAll: () => [], retagCollection: vi.fn(), bootstrapStateFor: () => 'ready' },
}));

const gate = vi.hoisted(() => ({ canEdit: true }));
vi.mock('$lib/stores/workspace.svelte', () => ({
	workspaceStore: { canEditItem: () => gate.canEdit, get isOwner() { return gate.canEdit; }, setCurrent: vi.fn(async () => {}) },
}));
vi.mock('$lib/stores/auth.svelte', () => ({
	authStore: {
		identityEpoch: 0, userId: 'u1', user: { id: 'u1', name: 'A' }, authenticated: true, itemHistoryEnabled: false,
		identityFence: () => () => true,
		onIdentityChange: () => () => {},
	},
}));

const fake = vi.hoisted(() => ({ phone: true }));
vi.mock('$lib/stores/breakpoint.svelte', async (importOriginal) => ({
	...(await importOriginal<typeof import('$lib/stores/breakpoint.svelte')>()),
	viewport: {
		get isPhone() { return fake.phone; },
		isMobile: false, isCoarsePointer: false, dragDisabled: false,
	},
}));
vi.mock('$app/navigation', async (importOriginal) => ({
	...(await importOriginal<Record<string, unknown>>()),
	goto: vi.fn(),
}));

import ItemDetail from './ItemDetail.svelte';
import { api } from '$lib/api/client';

page.params = { username: 'u', workspace: 'ws' };

const STATUS = { key: 'status', label: 'Status', type: 'select', options: ['open', 'done'] };
const NOTE = { key: 'note', label: 'Note', type: 'text' };
const TOTAL = { key: 'total', label: 'Total', type: 'number', computed: true };

const props = (over: Record<string, unknown> = {}) => ({ username: 'u', wsSlug: 'ws', collSlug: 'tasks', ref: 'i1', ...over });

async function settle() {
	flushSync();
	await tick();
	await new Promise((r) => setTimeout(r, 0));
	await tick();
}

async function mount({ layout = 'balanced', fields = [TOTAL, NOTE, STATUS] as unknown[], over = {} } = {}) {
	COLL.settings = JSON.stringify({ layout, default_view: 'list' });
	COLL.schema = JSON.stringify({ fields });
	const r = render(ItemDetail, { props: props(over) as never });
	await waitFor(() => expect(labels(r.container)).toContain('Role'));
	await settle();
	return r;
}

const panel = (c: Element) => c.querySelector('.fields-panel')!;
const toggle = (c: Element) => c.querySelector<HTMLButtonElement>('.fields-panel > button.fields-header');
const rows = (c: Element) => [...c.querySelectorAll('.fields-panel > .field-row')];
const labels = (c: Element) => rows(c).map((r) => r.querySelector('.field-label')!.textContent);
const kept = (c: Element) => rows(c).filter((r) => r.classList.contains('row-kept')).map((r) => r.querySelector('.field-label')!.textContent);
const collapsed = (c: Element) => panel(c).classList.contains('props-collapsed');
const noteInput = (c: Element) => rows(c).find((r) => r.textContent!.includes('Note'))!.querySelector('input')!;

beforeEach(() => {
	fake.phone = true;
	gate.canEdit = true;
	vi.mocked(api.items.update).mockClear();
});
afterEach(cleanup);

describe('the phone Properties toggle (TASK-5254)', () => {
	it.each(['balanced', 'content-primary'])('starts collapsed to the status row in %s', async (layout) => {
		const { container } = await mount({ layout });
		const btn = toggle(container)!;
		// Total, Note, Tags, Assigned to, Role.
		expect(btn.textContent!.trim()).toBe('Properties, 5 more');
		expect(btn.type).toBe('button');
		expect(btn.getAttribute('aria-expanded')).toBe('false');
		expect(btn.getAttribute('aria-controls')).toBe(panel(container).id);
		expect(panel(container).id).not.toBe('');
		expect(collapsed(container)).toBe(true);
		expect(kept(container)).toEqual(['Status']);

		await fireEvent.click(btn);
		expect(btn.textContent!.trim()).toBe('Properties');
		expect(btn.getAttribute('aria-expanded')).toBe('true');
		expect(collapsed(container)).toBe(false);
	});

	it('starts open in fields-primary, and collapses', async () => {
		const { container } = await mount({ layout: 'fields-primary' });
		expect(toggle(container)!.textContent!.trim()).toBe('Properties');
		expect(collapsed(container)).toBe(false);
		await fireEvent.click(toggle(container)!);
		expect(toggle(container)!.textContent!.trim()).toBe('Properties, 5 more');
		expect(collapsed(container)).toBe(true);
	});

	it('without a status field keeps the first field that is not computed', async () => {
		const { container } = await mount({ fields: [TOTAL, NOTE] });
		expect(kept(container)).toEqual(['Note']);
		expect(toggle(container)!.textContent!.trim()).toBe('Properties, 4 more');
	});

	it('works for a viewer', async () => {
		gate.canEdit = false;
		const { container } = await mount();
		expect(collapsed(container)).toBe(true);
		expect(kept(container)).toEqual(['Status']);
		await fireEvent.click(toggle(container)!);
		expect(collapsed(container)).toBe(false);
	});

	it('works in the docked pane', async () => {
		const { container } = await mount({ over: { embedded: true } });
		expect(collapsed(container)).toBe(true);
		await fireEvent.click(toggle(container)!);
		expect(collapsed(container)).toBe(false);
	});

	it('forgets the choice when the item changes, also on the way back', async () => {
		const r = await mount();
		await fireEvent.click(toggle(r.container)!);
		expect(collapsed(r.container)).toBe(false);
		for (const ref of ['i2', 'i1']) {
			await r.rerender(props({ ref }));
			await waitFor(() => expect(r.container.textContent).toContain(`Item ${ref}`));
			await settle();
			expect(collapsed(r.container), ref).toBe(true);
		}
	});

	it('keeps every row mounted: the same nodes before and after', async () => {
		const { container } = await mount();
		const before = rows(container);
		const input = noteInput(container);
		expect(before).toHaveLength(6);
		await fireEvent.click(toggle(container)!);
		await fireEvent.click(toggle(container)!);
		const after = rows(container);
		expect(after).toHaveLength(6);
		after.forEach((r, i) => expect(r).toBe(before[i]));
		expect(noteInput(container)).toBe(input);
	});

	it('keeps an unsaved draft, and toggling alone writes nothing', async () => {
		const { container } = await mount();
		await fireEvent.click(toggle(container)!);
		await fireEvent.input(noteInput(container), { target: { value: 'typed draft' } });
		await fireEvent.click(toggle(container)!);
		expect(noteInput(container).value).toBe('typed draft');
		await fireEvent.click(toggle(container)!);
		expect(noteInput(container).value).toBe('typed draft');
		expect(api.items.update).not.toHaveBeenCalled();
		// The pending save still lands, once.
		await waitFor(() => expect(api.items.update).toHaveBeenCalledTimes(1), { timeout: 2000 });
		await new Promise((r) => setTimeout(r, 700));
		expect(api.items.update).toHaveBeenCalledTimes(1);
	});

	it('off a phone the header is the plain one and nothing collapses', async () => {
		fake.phone = false;
		const { container } = await mount();
		expect(toggle(container)).toBeNull();
		const header = container.querySelector('.fields-panel > .fields-header')!;
		expect(header.tagName).toBe('DIV');
		expect(header.textContent).toBe('Properties');
		expect(collapsed(container)).toBe(false);
	});
});
