/**
 * TASK-4988 / TASK-4990: the touch-device floating Edit button and double-tap
 * to edit, wired through the real ItemDetail.
 *
 * With the preference on and a coarse primary pointer, an editor's item body
 * is read-only (the collab Editor's `editable` goes false through the reactive
 * freeze: the SAME editor, no remount) until the floating Edit button is tapped
 * or the body is double-tapped; Done locks it again; another item re-locks it.
 * The bubble menu and link popover are not mounted while it is locked. A viewer
 * (no edit permission) gets neither the button nor the popover, only a
 * single-tap link.
 *
 * Same stubs as itemDetailCollabFlushCursor: the Editor records its props and
 * the provider is synced, so the collab branch mounts. The viewport, chat
 * surface, keyboard fit box and preference are driven through reactive fakes,
 * the way the real stores are.
 */
import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest';
import { cleanup, fireEvent, render, waitFor, within } from '@testing-library/svelte';
import { flushSync, tick } from 'svelte';
import { page } from '$app/state';

vi.mock('#lib/components/editor/Editor.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/editor/EditorBubbleMenu.svelte', () => import('../../../test/PresenceProbe.svelte'));
vi.mock('#lib/components/editor/EditorLinkPopover.svelte', () => import('../../../test/PresenceProbe.svelte'));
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

// The options each provider was built with, so a test can fire its callbacks
// (onForceRefresh freezes the editor for recovery).
const prov = vi.hoisted(() => ({ opts: [] as { onForceRefresh?: () => void }[] }));
vi.mock('#lib/collab/wsProvider.svelte.ts', () => ({
	CollabProvider: class {
		state = 'connected';
		synced = true;
		lastOpLogID = 1;
		itemID: string;
		awareness = { setLocalStateField() {}, on() {}, off() {}, getStates: () => new Map() };
		constructor(itemId: string, _doc?: unknown, opts?: { onForceRefresh?: () => void }) {
			this.itemID = itemId;
			if (opts) prov.opts.push(opts);
		}
		destroy() {}
	},
}));

const COLL = vi.hoisted(() => ({
	id: 'c1', slug: 'tasks', name: 'Tasks', prefix: 'TASK', schema: '{"fields":[]}', settings: '{}',
}));
function itemFor(slug: string) {
	return {
		id: slug, slug, title: `Item ${slug}`, item_number: 1, collection_slug: 'tasks', collection_id: 'c1',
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
		collections: { get: vi.fn(async () => COLL), list: vi.fn(async () => [COLL]) },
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

const gate = vi.hoisted(() => ({ canEdit: true }));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: { canEditItem: () => gate.canEdit, get isOwner() { return gate.canEdit; }, setCurrent: vi.fn(async () => {}) },
}));
// The signed-in user is reactive the way authStore's session is, so a test can
// switch identity under a mounted item.
vi.mock('#lib/stores/auth.svelte.ts', async () => {
	const { SvelteMap } = await import('svelte/reactivity');
	fake.signal ??= new SvelteMap<string, number>();
	return {
		authStore: {
			get identityEpoch() { return 0; },
			get userId() { fake.signal!.get('v'); return fake.userId; },
			get user() { fake.signal!.get('v'); return { id: fake.userId, name: 'A' }; },
			get authenticated() { return true; },
			get itemHistoryEnabled() { return fake.mobile; },
			identityFence: () => () => true,
			onIdentityChange: () => () => {},
		},
	};
});

// The inputs of the read-mode / FAB decision, reactive the way the real stores are.
const fake = vi.hoisted(() => ({
	pref: false,
	mobile: false,
	coarse: false,
	userId: 'u1',
	chatOpen: false,
	fitBox: null as { top: number; height: number } | null,
	signal: null as null | { set(k: string, v: number): unknown; get(k: string): unknown },
	n: 0,
}));
vi.mock('#lib/stores/touchEditSetting.svelte.ts', async () => {
	const { SvelteMap } = await import('svelte/reactivity');
	fake.signal ??= new SvelteMap<string, number>();
	return { touchEditSetting: { get editButton() { fake.signal!.get('v'); return fake.pref; }, set: vi.fn() } };
});
vi.mock('#lib/stores/breakpoint.svelte.ts', async (importOriginal) => {
	const actual = await importOriginal<typeof import('#lib/stores/breakpoint.svelte.ts')>();
	const { SvelteMap } = await import('svelte/reactivity');
	fake.signal ??= new SvelteMap<string, number>();
	return {
		...actual,
		viewport: {
			get isMobile() { return fake.mobile || actual.viewport.isMobile; },
			get isCoarsePointer() { fake.signal!.get('v'); return fake.coarse; },
			get dragDisabled() { fake.signal!.get('v'); return fake.coarse; },
		},
	};
});
vi.mock('#lib/stores/chatSurface.svelte.ts', async (importOriginal) => {
	const actual = await importOriginal<typeof import('#lib/stores/chatSurface.svelte.ts')>();
	const { SvelteMap } = await import('svelte/reactivity');
	fake.signal ??= new SvelteMap<string, number>();
	return {
		...actual,
		chatSurface: Object.create(actual.chatSurface, {
			isOpen: {
				enumerable: true,
				get() {
					fake.signal!.get('v');
					return fake.chatOpen;
				},
			},
		}),
	};
});
vi.mock('#lib/chat/viewportOwner.svelte.ts', async () => {
	const { SvelteMap } = await import('svelte/reactivity');
	fake.signal ??= new SvelteMap<string, number>();
	return {
		useViewportFit: () => ({
			get box() {
				fake.signal!.get('v');
				return fake.fitBox;
			},
		}),
	};
});
function setEnv(env: {
	pref?: boolean;
	coarse?: boolean;
	userId?: string;
	chatOpen?: boolean;
	fitBox?: { top: number; height: number } | null;
}) {
	if (env.pref !== undefined) fake.pref = env.pref;
	if (env.coarse !== undefined) fake.coarse = env.coarse;
	if (env.userId !== undefined) fake.userId = env.userId;
	if (env.chatOpen !== undefined) fake.chatOpen = env.chatOpen;
	if (env.fitBox !== undefined) fake.fitBox = env.fitBox;
	fake.signal!.set('v', ++fake.n);
	flushSync();
}

const nav = vi.hoisted(() => ({ goto: vi.fn() }));
vi.mock('$app/navigation', async (importOriginal) => ({
	...(await importOriginal<Record<string, unknown>>()),
	goto: nav.goto,
}));

import ItemDetail from './ItemDetail.svelte';
import { collectionStore } from '#lib/stores/collections.svelte.ts';
import { toastStore } from '#lib/stores/toast.svelte.ts';
import { api } from '#lib/api/client.ts';

page.params = { username: 'u', workspace: 'ws' };

type Props = Record<string, unknown>;
const stubs = () => (globalThis as { __stubProps?: Props[] }).__stubProps ?? [];
const props = (over: Props = {}) => ({ username: 'u', wsSlug: 'ws', collSlug: 'tasks', ref: 'i1', ...over });

async function settle() {
	flushSync();
	await tick();
	await new Promise((r) => setTimeout(r, 0));
	await tick();
}

const fakeEditor = () => ({
	isDestroyed: false,
	isEditable: true,
	storage: { markdown: { getMarkdown: () => 'body' } },
	commands: { setContent() {}, focus: vi.fn(), blur: vi.fn() },
	// The view the host reads to place the Edit caret; set before mounting.
	view: nextView,
	on() {},
	off() {},
});
let nextView: unknown = undefined;
let editors: ReturnType<typeof fakeEditor>[] = [];

/** Every Editor mount since the test began, collab (`ydoc`) or viewer (not). */
const editorMounts = () => stubs().filter((s) => typeof s.onEditor === 'function');
const collabEditors = () => editorMounts().filter((s) => 'ydoc' in s && s.ydoc !== undefined);
const lastCollab = () => collabEditors().at(-1)!;
const lastViewer = () => editorMounts().filter((s) => !('ydoc' in s && s.ydoc !== undefined)).at(-1)!;

async function mountItem(over: Props = {}) {
	const r = render(ItemDetail, { props: props(over) });
	await waitFor(() => expect(r.container.textContent).toContain('Item i1'));
	await waitFor(() => expect(editorMounts().length).toBeGreaterThan(0));
	// Hand the host an editor, as the real Editor does on mount.
	for (const m of editorMounts()) {
		const ed = fakeEditor();
		editors.push(ed);
		(m.onEditor as (e: unknown, d: () => void) => void)(ed, () => {});
	}
	await settle();
	return r;
}

const probes = (c: HTMLElement) => Array.from(c.querySelectorAll('[data-probe]')).map((n) => n.getAttribute('data-probe'));
const fabEl = (c: HTMLElement) => c.querySelector<HTMLButtonElement>('[data-body-edit-fab]');
const editBtn = (c: HTMLElement) => {
	const btn = within(c).queryByRole('button', { name: /^(Edit|Done)$/ });
	return btn && btn.hasAttribute('data-body-edit-fab') ? btn : null;
};

beforeEach(() => {
	(globalThis as { __stubProps?: Props[] }).__stubProps = [];
	editors = [];
	nextView = undefined;
	prov.opts = [];
	gate.canEdit = true;
	fake.pref = false;
	fake.mobile = false;
	fake.coarse = false;
	fake.userId = 'u1';
	fake.chatOpen = false;
	fake.fitBox = null;
	nav.goto.mockClear();
	toastStore.clearAll();
});
afterEach(() => {
	cleanup();
	toastStore.clearAll();
	vi.restoreAllMocks();
	delete (globalThis as { __stubProps?: Props[] }).__stubProps;
});

it.each([
	['the item page', false, 'ws', '.sticky-header .breadcrumb'],
	['an item open over a list', true, 'ws', '.sticky-header .breadcrumb'],
	['an item open on Home', true, undefined, '.pane-header'],
] as const)('on a phone, the header row of %s', async (_name, embedded, workspace, row) => {
	fake.mobile = true;
	page.params = { ...page.params, workspace };
	try {
		const { container } = await mountItem({ embedded });
		const other = row === '.pane-header' ? '.sticky-header' : '.pane-header';
		expect(container.querySelector(row)).not.toBeNull();
		expect(container.querySelector(other)).toBeNull();
		const arrows = within(container).queryByRole('group', { name: 'Item history' });
		if (row === '.pane-header') expect(arrows).toBeNull();
		else expect(container.querySelector(row)).toContainElement(arrows);
	} finally {
		page.params = { ...page.params, workspace: 'ws' };
	}
});

describe('the default is unchanged (TASK-4988)', () => {
	it('preference off, coarse pointer: an editable body, popovers mounted, no Edit button, no tap handler', async () => {
		setEnv({ pref: false, coarse: true });
		const r = await mountItem();
		expect(lastCollab().editable).toBe(true);
		expect(lastCollab().onReadonlyLinkTap).toBeUndefined();
		expect(lastCollab().onReadonlyDoubleTap).toBeUndefined();
		expect(editBtn(r.container)).toBeNull();
		expect(fabEl(r.container)).toBeNull();
		expect(r.container.querySelector('.body-edit-btn')).toBeNull();
		expect(probes(r.container).sort()).toEqual(['bubble-menu', 'link-popover']);
	});

	it('preference on, fine pointer: the same', async () => {
		setEnv({ pref: true, coarse: false });
		const r = await mountItem();
		expect(lastCollab().editable).toBe(true);
		expect(lastCollab().onReadonlyLinkTap).toBeUndefined();
		expect(lastCollab().onReadonlyDoubleTap).toBeUndefined();
		expect(editBtn(r.container)).toBeNull();
		expect(fabEl(r.container)).toBeNull();
		expect(r.container.querySelector('.body-edit-btn')).toBeNull();
		expect(probes(r.container).sort()).toEqual(['bubble-menu', 'link-popover']);
	});
});

describe('the floating Edit button and double-tap (preference on, coarse pointer, editor)', () => {
	it('locks the body, hides the popovers and shows the floating Edit button (none in the action band)', async () => {
		setEnv({ pref: true, coarse: true });
		const r = await mountItem();
		expect(lastCollab().editable).toBe(false);
		expect(typeof lastCollab().onReadonlyLinkTap).toBe('function');
		expect(typeof lastCollab().onReadonlyDoubleTap).toBe('function');
		expect(probes(r.container)).toEqual([]);
		const btn = editBtn(r.container)!;
		expect(btn).not.toBeNull();
		expect(btn).toBe(fabEl(r.container));
		expect(btn).toHaveAttribute('aria-label', 'Edit');
		expect(btn).toHaveClass('body-edit-fab');
		expect(r.container.querySelector('.body-edit-btn')).toBeNull();
		const row = r.container.querySelector<HTMLElement>('.meta-actions')!;
		expect(within(row).queryByRole('button', { name: /^(Edit|Done)$/ })).toBeNull();
	});

	it('Edit unlocks the SAME editor (no remount), brings the popovers back, and focuses the editor', async () => {
		setEnv({ pref: true, coarse: true });
		const r = await mountItem();
		const mountsBefore = collabEditors().length;
		const first = lastCollab();
		let editableAtFocus: unknown = undefined;
		let probesAtFocus: (string | null)[] = [];
		for (const ed of editors) {
			ed.commands.focus.mockImplementation(() => {
				editableAtFocus = first.editable;
				probesAtFocus = probes(r.container);
			});
		}
		await fireEvent.click(editBtn(r.container)!);
		await settle();
		expect(lastCollab()).toBe(first);
		expect(collabEditors().length).toBe(mountsBefore);
		expect(first.editable).toBe(true);
		expect(probes(r.container).sort()).toEqual(['bubble-menu', 'link-popover']);
		const btn = editBtn(r.container)!;
		expect(btn).toHaveAttribute('aria-label', 'Done');
		// Focus is called once with no args, after flushSync has already updated editable and DOM.
		const focusCalls = editors.flatMap((ed) => ed.commands.focus.mock.calls);
		expect(focusCalls).toHaveLength(1);
		expect(focusCalls[0]).toEqual([]);
		expect(editableAtFocus).toBe(true);
		expect(probesAtFocus.sort()).toEqual(['bubble-menu', 'link-popover']);
		// Both read-only tap handlers go with the lock.
		expect(first.onReadonlyLinkTap).toBeUndefined();
		expect(first.onReadonlyDoubleTap).toBeUndefined();
	});

	it('Edit from deep in the body puts the caret on the first text in view and does not scroll', async () => {
		setEnv({ pref: true, coarse: true });
		let editableAtResolve: unknown = undefined;
		const posAtCoords = vi.fn((_: { left: number; top: number }) => {
			editableAtResolve = lastCollab().editable;
			return { pos: 42, inside: -1 };
		});
		nextView = {
			dom: { getBoundingClientRect: () => ({ left: 20, top: -3000, width: 350, bottom: 4000 }) },
			posAtCoords,
		};
		const r = await mountItem();
		await fireEvent.click(editBtn(r.container)!);
		await settle();
		expect(posAtCoords).toHaveBeenCalledTimes(1);
		expect(posAtCoords.mock.calls[0][0]).toEqual({ left: 195, top: 72 });
		expect(editableAtResolve).toBe(true);
		const focusCalls = editors.flatMap((ed) => ed.commands.focus.mock.calls);
		expect(focusCalls).toEqual([[42, { scrollIntoView: false }]]);
	});

	it('Edit with no body text in view (or posAtCoords throwing) focuses as before', async () => {
		setEnv({ pref: true, coarse: true });
		nextView = {
			dom: { getBoundingClientRect: () => ({ left: 20, top: -3000, width: 350, bottom: 4000 }) },
			posAtCoords: () => {
				throw new Error('no layout');
			},
		};
		const r = await mountItem();
		await fireEvent.click(editBtn(r.container)!);
		await settle();
		const focusCalls = editors.flatMap((ed) => ed.commands.focus.mock.calls);
		expect(focusCalls).toEqual([[]]);
	});

	it('Done locks it again and blurs the editor', async () => {
		setEnv({ pref: true, coarse: true });
		const r = await mountItem();
		await fireEvent.click(editBtn(r.container)!);
		await settle();
		const first = lastCollab();
		expect(first.editable).toBe(true);
		for (const ed of editors) ed.commands.blur.mockClear();
		await fireEvent.click(editBtn(r.container)!);
		await settle();
		expect(lastCollab()).toBe(first);
		expect(first.editable).toBe(false);
		expect(probes(r.container)).toEqual([]);
		expect(editBtn(r.container)).toHaveAttribute('aria-label', 'Edit');
		expect(editors.reduce((n, ed) => n + ed.commands.blur.mock.calls.length, 0)).toBe(1);
	});

	it('another item re-locks the body, and coming back to the first stays locked', async () => {
		setEnv({ pref: true, coarse: true });
		const r = await mountItem();
		await fireEvent.click(editBtn(r.container)!);
		await settle();
		expect(lastCollab().editable).toBe(true);

		await r.rerender(props({ ref: 'i2' }));
		await waitFor(() => expect(r.container.textContent).toContain('Item i2'));
		await settle();
		await waitFor(() => expect(lastCollab().editable).toBe(false));
		expect(editBtn(r.container)).toHaveAttribute('aria-label', 'Edit');
		expect(probes(r.container)).toEqual([]);

		await r.rerender(props({ ref: 'i1' }));
		await waitFor(() => expect(r.container.textContent).toContain('Item i1'));
		await settle();
		await waitFor(() => expect(lastCollab().editable).toBe(false));
		expect(editBtn(r.container)).toHaveAttribute('aria-label', 'Edit');
	});

	it('no button over the loading skeleton or the error state, where no body is on screen', async () => {
		setEnv({ pref: true, coarse: true });
		const r = await mountItem();
		expect(fabEl(r.container)).not.toBeNull();

		// Switching to an item whose fetch has not answered: the skeleton.
		let release: (v: unknown) => void = () => {};
		vi.mocked(api.items.get).mockImplementationOnce(() => new Promise((res) => (release = res)));
		await r.rerender(props({ ref: 'i2' }));
		await settle();
		expect(r.container.textContent).not.toContain('Item i2');
		expect(fabEl(r.container)).toBeNull();
		release(itemFor('i2'));
		await waitFor(() => expect(r.container.textContent).toContain('Item i2'));
		await settle();
		expect(fabEl(r.container)).not.toBeNull();

		// A fetch that fails: the error state.
		vi.mocked(api.items.get).mockRejectedValueOnce(new Error('boom'));
		await r.rerender(props({ ref: 'i3' }));
		await settle();
		await waitFor(() => expect(r.container.textContent).not.toContain('Item i2'));
		expect(fabEl(r.container)).toBeNull();
	});

	it('a different signed-in user on the same item finds the body locked again', async () => {
		setEnv({ pref: true, coarse: true, userId: 'userA' });
		const r = await mountItem();
		await fireEvent.click(editBtn(r.container)!);
		await settle();
		const first = lastCollab();
		expect(first.editable).toBe(true);
		expect(editBtn(r.container)).toHaveAttribute('aria-label', 'Done');

		// The identity switches while the same item stays mounted.
		setEnv({ userId: 'userB' });
		await settle();
		expect(lastCollab()).toBe(first);
		expect(first.editable).toBe(false);
		expect(typeof first.onReadonlyLinkTap).toBe('function');
		expect(typeof first.onReadonlyDoubleTap).toBe('function');
		expect(probes(r.container)).toEqual([]);
		expect(editBtn(r.container)).toHaveAttribute('aria-label', 'Edit');
	});

	it('turning the preference off, or leaving a coarse pointer, unlocks and removes the button live', async () => {
		setEnv({ pref: true, coarse: true });
		const r = await mountItem();
		expect(lastCollab().editable).toBe(false);
		setEnv({ pref: false });
		await settle();
		expect(lastCollab().editable).toBe(true);
		expect(editBtn(r.container)).toBeNull();
		expect(fabEl(r.container)).toBeNull();
		setEnv({ pref: true });
		await settle();
		expect(lastCollab().editable).toBe(false);
		setEnv({ coarse: false });
		await settle();
		expect(lastCollab().editable).toBe(true);
		expect(editBtn(r.container)).toBeNull();
		expect(fabEl(r.container)).toBeNull();
	});

	it('a locked-body link tap is the editor callback, and nothing in the body is the editable surface', async () => {
		setEnv({ pref: true, coarse: true });
		await mountItem();
		expect(typeof lastCollab().onReadonlyLinkTap).toBe('function');
	});

	it('hides the floating button while Chat is open and restores it when Chat closes', async () => {
		setEnv({ pref: true, coarse: true, chatOpen: true });
		const r = await mountItem();
		expect(editBtn(r.container)).toBeNull();
		expect(fabEl(r.container)).toBeNull();

		setEnv({ chatOpen: false });
		await settle();
		expect(editBtn(r.container)).toHaveAttribute('aria-label', 'Edit');

		setEnv({ chatOpen: true });
		await settle();
		expect(editBtn(r.container)).toBeNull();
		expect(fabEl(r.container)).toBeNull();

		setEnv({ chatOpen: false });
		await settle();
		expect(editBtn(r.container)).toHaveAttribute('aria-label', 'Edit');
	});

	it('double-tap unlocks the body and focuses at the tapped document position', async () => {
		setEnv({ pref: true, coarse: true });
		const r = await mountItem();
		const first = lastCollab();
		expect(typeof first.onReadonlyDoubleTap).toBe('function');
		let editableAtFocus: unknown = undefined;
		for (const ed of editors) {
			ed.commands.focus.mockImplementation(() => {
				editableAtFocus = first.editable;
			});
		}

		(first.onReadonlyDoubleTap as (pos: number | null) => void)(7);
		await settle();
		expect(first.editable).toBe(true);
		expect(editableAtFocus).toBe(true);
		expect(editBtn(r.container)).toHaveAttribute('aria-label', 'Done');
		expect(first.onReadonlyDoubleTap).toBeUndefined();
		const focusCalls = editors.flatMap((ed) => ed.commands.focus.mock.calls);
		expect(focusCalls).toEqual([[7]]);
	});

	it('double-tap with null position unlocks the body and calls focus(undefined)', async () => {
		setEnv({ pref: true, coarse: true });
		const r = await mountItem();
		const first = lastCollab();
		expect(typeof first.onReadonlyDoubleTap).toBe('function');

		(first.onReadonlyDoubleTap as (pos: number | null) => void)(null);
		await settle();
		expect(first.editable).toBe(true);
		expect(editBtn(r.container)).toHaveAttribute('aria-label', 'Done');
		expect(first.onReadonlyDoubleTap).toBeUndefined();
		const focusCalls = editors.flatMap((ed) => ed.commands.focus.mock.calls);
		expect(focusCalls).toHaveLength(1);
		expect(focusCalls[0][0]).toBeUndefined();
	});

	it('positions the floating button with inline top and bottom: auto while the keyboard is up', async () => {
		setEnv({ pref: true, coarse: true, fitBox: null });
		const r = await mountItem();
		const btn = fabEl(r.container)!;
		expect(btn).not.toBeNull();
		expect(btn.style.top).toBe('');
		expect(btn.style.bottom).toBe('');

		setEnv({ fitBox: { top: 0, height: 400 } });
		await settle();
		expect(btn.style.top).toBe('328px');
		expect(btn.style.bottom).toBe('auto');

		setEnv({ fitBox: null });
		await settle();
		expect(btn.style.top).toBe('');
		expect(btn.style.bottom).toBe('');
	});

	it('an empty-body single tap through the captured Editor callback unlocks the body like a double tap', async () => {
		setEnv({ pref: true, coarse: true });
		vi.mocked(api.items.get).mockResolvedValueOnce({ ...itemFor('i1'), content: '' });
		const r = await mountItem();
		const first = lastCollab();
		expect(first.content).toBe('');
		expect(typeof first.onReadonlyDoubleTap).toBe('function');

		(first.onReadonlyDoubleTap as (pos: number | null) => void)(1);
		await settle();
		expect(first.editable).toBe(true);
		expect(editBtn(r.container)).toHaveAttribute('aria-label', 'Done');
		expect(first.onReadonlyDoubleTap).toBeUndefined();
		expect(first.onReadonlyTapHint).toBeUndefined();
		const focusCalls = editors.flatMap((ed) => ed.commands.focus.mock.calls);
		expect(focusCalls).toEqual([[1]]);
	});

	it('onReadonlyTapHint shows the toast and shakes the FAB, clearing on animationend', async () => {
		setEnv({ pref: true, coarse: true });
		const showSpy = vi.spyOn(toastStore, 'show');
		const r = await mountItem();
		const first = lastCollab();
		expect(typeof first.onReadonlyTapHint).toBe('function');
		const btn = fabEl(r.container)!;
		expect(btn).not.toHaveClass('shake');

		(first.onReadonlyTapHint as () => void)();
		flushSync();
		expect(showSpy).toHaveBeenCalledTimes(1);
		expect(showSpy).toHaveBeenCalledWith('Double-tap or tap Edit', 'info');
		expect(btn).toHaveClass('shake');

		await fireEvent.animationEnd(btn);
		flushSync();
		expect(btn).not.toHaveClass('shake');
	});

	it('onReadonlyTapHint clears the shake class via the 700ms timer if animationend never fires, and a second hint during shake still shows the toast', async () => {
		setEnv({ pref: true, coarse: true });
		const showSpy = vi.spyOn(toastStore, 'show');
		const r = await mountItem();
		const hint = lastCollab().onReadonlyTapHint as () => void;
		const btn = fabEl(r.container)!;

		vi.useFakeTimers();
		try {
			hint();
			flushSync();
			expect(showSpy).toHaveBeenCalledTimes(1);
			expect(btn).toHaveClass('shake');

			// Second hint while shake is already running: shows toast, keeps shaking.
			hint();
			flushSync();
			expect(showSpy).toHaveBeenCalledTimes(2);
			expect(btn).toHaveClass('shake');

			vi.advanceTimersByTime(699);
			flushSync();
			expect(btn).toHaveClass('shake');

			vi.advanceTimersByTime(1);
			flushSync();
			expect(btn).not.toHaveClass('shake');
		} finally {
			vi.useRealTimers();
		}
	});

	it('onReadonlyTapHint shows no toast while peeking or while Chat is open', async () => {
		setEnv({ pref: true, coarse: true });
		const showSpy = vi.spyOn(toastStore, 'show');
		const r = await mountItem();
		const capturedHint = lastCollab().onReadonlyTapHint as () => void;
		expect(typeof capturedHint).toBe('function');

		// While peeking (no FAB):
		await r.rerender(props({ peeking: true }));
		await settle();
		expect(fabEl(r.container)).toBeNull();
		capturedHint();
		flushSync();
		expect(showSpy).not.toHaveBeenCalled();

		// Stop peeking, open Chat (no FAB):
		await r.rerender(props({ peeking: false }));
		await settle();
		setEnv({ chatOpen: true });
		await settle();
		expect(fabEl(r.container)).toBeNull();
		capturedHint();
		flushSync();
		expect(showSpy).not.toHaveBeenCalled();
	});

	it('with the body unlocked the Editor gets no onReadonlyTapHint', async () => {
		setEnv({ pref: true, coarse: true });
		const showSpy = vi.spyOn(toastStore, 'show');
		const r = await mountItem();
		const first = lastCollab();
		const capturedHint = first.onReadonlyTapHint as () => void;
		expect(typeof capturedHint).toBe('function');

		await fireEvent.click(editBtn(r.container)!);
		await settle();
		expect(first.editable).toBe(true);
		expect(first.onReadonlyTapHint).toBeUndefined();

		capturedHint();
		flushSync();
		expect(showSpy).not.toHaveBeenCalled();
	});
});

describe('a frozen editor offers no Edit button (the button must be able to change editability)', () => {
	// With the preference on a frozen body stays in read mode, so its links still
	// open on one tap: the tap handler is wired whether or not the button shows.
	const linksStillTap = () => expect(typeof lastCollab().onReadonlyLinkTap).toBe('function');

	it('peeking: the button goes while a pane is open, the editor stays frozen with its tap handler, and it returns after', async () => {
		setEnv({ pref: true, coarse: true });
		const r = await mountItem();
		expect(editBtn(r.container)).not.toBeNull();

		// The rerender may remount the host, so read the editor afresh each time.
		await r.rerender(props({ peeking: true }));
		await settle();
		await waitFor(() => expect(editBtn(r.container)).toBeNull());
		expect(lastCollab().editable).toBe(false);
		linksStillTap();
		expect(probes(r.container)).toEqual([]);

		await r.rerender(props({ peeking: false }));
		await settle();
		await waitFor(() => expect(editBtn(r.container)).toHaveAttribute('aria-label', 'Edit'));
		expect(lastCollab().editable).toBe(false);
		linksStillTap();
	});

	it('peeking from the first paint: no Edit button, a frozen body, links still tap', async () => {
		setEnv({ pref: true, coarse: true });
		const r = await mountItem({ peeking: true });
		expect(editBtn(r.container)).toBeNull();
		expect(lastCollab().editable).toBe(false);
		linksStillTap();
	});

	it('peeking while the body is unlocked: Done goes too, so a frozen editor never reads as pressed', async () => {
		setEnv({ pref: true, coarse: true });
		const r = await mountItem();
		await fireEvent.click(editBtn(r.container)!);
		await settle();
		expect(editBtn(r.container)).toHaveAttribute('aria-label', 'Done');
		await r.rerender(props({ peeking: true }));
		await settle();
		expect(lastCollab().editable).toBe(false);
		expect(editBtn(r.container)).toBeNull();
	});

	it('peeking: calling a previously captured onReadonlyDoubleTap does nothing', async () => {
		setEnv({ pref: true, coarse: true });
		const r = await mountItem();
		const captured = lastCollab().onReadonlyDoubleTap as (pos: number | null) => void;
		expect(typeof captured).toBe('function');

		await r.rerender(props({ peeking: true }));
		await settle();
		for (const ed of editors) ed.commands.focus.mockClear();

		captured(4);
		await settle();
		expect(lastCollab().editable).toBe(false);
		expect(editors.reduce((n, ed) => n + ed.commands.focus.mock.calls.length, 0)).toBe(0);

		await r.rerender(props({ peeking: false }));
		await settle();
		expect(lastCollab().editable).toBe(false);
		expect(editBtn(r.container)).toHaveAttribute('aria-label', 'Edit');
	});

	it('recovery freeze: no Edit button while the editor is held read-only, links still tap', async () => {
		setEnv({ pref: true, coarse: true });
		// A failed refetch leaves the recovery freeze on for good (BUG-3697).
		vi.spyOn(console, 'warn').mockImplementation(() => {});
		const r = await mountItem();
		expect(editBtn(r.container)).not.toBeNull();
		const first = lastCollab();
		const captured = first.onReadonlyDoubleTap as (pos: number | null) => void;
		expect(typeof captured).toBe('function');
		const opts = prov.opts.at(-1)!;
		expect(typeof opts.onForceRefresh).toBe('function');

		vi.mocked(api.items.get).mockRejectedValueOnce(new Error('offline'));
		opts.onForceRefresh!();
		await settle();
		expect(lastCollab()).toBe(first);
		expect(first.editable).toBe(false);
		expect(editBtn(r.container)).toBeNull();
		linksStillTap();

		// Calling the captured double-tap handler while recovery-frozen does nothing.
		for (const ed of editors) ed.commands.focus.mockClear();
		captured(4);
		await settle();
		expect(first.editable).toBe(false);
		expect(editors.reduce((n, ed) => n + ed.commands.focus.mock.calls.length, 0)).toBe(0);
	});
});

describe('raw markdown mode has its own editor, so the button is not offered', () => {
	it('is hidden in raw mode, and read mode never reaches the raw editor', async () => {
		setEnv({ pref: true, coarse: true });
		const r = await mountItem();
		expect(editBtn(r.container)).not.toBeNull();
		const raw = within(r.container).getByRole('button', { name: 'Markdown' });
		await fireEvent.click(raw);
		await waitFor(() => expect(editBtn(r.container)).toBeNull());
	});
});

describe('viewers (no edit permission)', () => {
	beforeEach(() => {
		gate.canEdit = false;
	});

	it('get no Edit button and no popover, whatever the preference, and a tap handler on the viewer editor', async () => {
		for (const env of [{ pref: false, coarse: true }, { pref: true, coarse: true }, { pref: true, coarse: false }]) {
			(globalThis as { __stubProps?: Props[] }).__stubProps = [];
			setEnv(env);
			const r = await mountItem();
			expect(editBtn(r.container), JSON.stringify(env)).toBeNull();
			expect(within(r.container).queryByRole('button', { name: /^Done$/ })).toBeNull();
			expect(probes(r.container)).toEqual([]);
			expect(r.container.querySelector('.link-popover')).toBeNull();
			expect(lastViewer().editable).toBe(false);
			expect(typeof lastViewer().onReadonlyLinkTap).toBe('function');
			expect(lastViewer().onReadonlyDoubleTap).toBeUndefined();
			expect(collabEditors().length).toBe(0);
			cleanup();
		}
	});
});

describe('what a tap on a body link does', () => {
	function tapFor(over: Props = {}) {
		return async (href: string, e: Props = {}) => {
			const r = await mountItem(over);
			const tap = (typeof lastCollab()?.onReadonlyLinkTap === 'function' ? lastCollab() : lastViewer()).onReadonlyLinkTap as (
				e: unknown,
				href: string
			) => void;
			tap({ button: 0, ctrlKey: false, metaKey: false, shiftKey: false, altKey: false, ...e }, href);
			return r;
		};
	}

	it('a link to another item in this workspace drills the pane when a pane host is wired', async () => {
		setEnv({ pref: true, coarse: true });
		const onOpenTarget = vi.fn();
		// The pane needs the workspace's collections to confirm TASK-5 is an item.
		await collectionStore.loadCollections('ws');
		expect(collectionStore.collectionsAreFreshFor('ws')).toBe(true);
		await tapFor({ onOpenTarget })('/u/ws/tasks/TASK-5');
		expect(onOpenTarget).toHaveBeenCalledTimes(1);
		expect(onOpenTarget.mock.calls[0][0]).toMatchObject({ href: '/u/ws/tasks/TASK-5' });
		expect(nav.goto).not.toHaveBeenCalled();
	});

	it('an app route navigates in the SPA', async () => {
		setEnv({ pref: true, coarse: true });
		await tapFor()('/u/ws/tags/bug');
		expect(nav.goto).toHaveBeenCalledWith('/u/ws/tags/bug');
	});

	it('an external https link opens exactly as a comment link does: a new tab, noopener noreferrer', async () => {
		setEnv({ pref: true, coarse: true });
		const open = vi.spyOn(window, 'open').mockReturnValue(null);
		await tapFor()('https://example.com/a');
		expect(open).toHaveBeenCalledTimes(1);
		expect(open).toHaveBeenCalledWith('https://example.com/a', '_blank', 'noopener,noreferrer');
		expect(nav.goto).not.toHaveBeenCalled();
	});

	it.each(['//evil.example/x', '/\\evil.example/x', '\\\\evil.example/x'])(
		'%j is another origin: a new tab, never goto, never the pane',
		async (href) => {
			setEnv({ pref: true, coarse: true });
			const open = vi.spyOn(window, 'open').mockReturnValue(null);
			const onOpenTarget = vi.fn();
			await tapFor({ onOpenTarget })(href);
			expect(open).toHaveBeenCalledWith('http://evil.example/x', '_blank', 'noopener,noreferrer');
			expect(nav.goto).not.toHaveBeenCalled();
			expect(onOpenTarget).not.toHaveBeenCalled();
		}
	);

	it.each([
		'javascript:alert(1)',
		' JaVaScRiPt:alert(1)',
		'java\tscript:alert(1)',
		'\x01javascript:alert(1)',
		'data:text/html,x',
		'vbscript:x',
		'pad-attachment:11111111-2222-4333-8444-555555555555',
		'',
	])('%j does nothing at all', async (href) => {
		setEnv({ pref: true, coarse: true });
		const open = vi.spyOn(window, 'open').mockReturnValue(null);
		const onOpenTarget = vi.fn();
		await tapFor({ onOpenTarget })(href);
		expect(open).not.toHaveBeenCalled();
		expect(nav.goto).not.toHaveBeenCalled();
		expect(onOpenTarget).not.toHaveBeenCalled();
	});

	it('a modifier-click is left to the browser: nothing here acts', async () => {
		setEnv({ pref: true, coarse: true });
		const open = vi.spyOn(window, 'open').mockReturnValue(null);
		await tapFor()('https://example.com/a', { ctrlKey: true });
		expect(open).not.toHaveBeenCalled();
		expect(nav.goto).not.toHaveBeenCalled();
	});

	it('a viewer taps a link the same way, and cannot reach an edit affordance', async () => {
		gate.canEdit = false;
		setEnv({ pref: false, coarse: false });
		const open = vi.spyOn(window, 'open').mockReturnValue(null);
		const r = await tapFor()('https://example.com/v');
		expect(open).toHaveBeenCalledWith('https://example.com/v', '_blank', 'noopener,noreferrer');
		expect(editBtn(r.container)).toBeNull();
		expect(probes(r.container)).toEqual([]);
	});
});
