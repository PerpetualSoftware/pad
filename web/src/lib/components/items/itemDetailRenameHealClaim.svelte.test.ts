/**
 * BUG-4377: ItemDetail's SSE rename heal claims the new slug in renameOverride
 * (which drives effectiveCollSlug: the breadcrumb, the collection-root link and
 * the slug the sync reconcile believes the route is on) before it navigates.
 * A heal skipped because the load it was made under is gone (callbackGen)
 * releases that claim, unless the same event already installed the renamed
 * collection snapshot. A heal the beforeNavigate guard cancels keeps it: the
 * snapshot is already the renamed one, so the bridge is what keeps the
 * breadcrumb and a chained rename on the live slug.
 *
 * BUG-5060: a heal that installed the renamed snapshot and then did not commit
 * leaves the route on the dead slug; the next sync pass heals it (the from-slug
 * fence of resolveSyncRenameTarget).
 *
 * BUG-5059: the ?new=1 strip is built from the route's collection slug, so while
 * a rename heal is in flight it would name the dead slug and supersede the heal.
 * It waits for the heal and then writes on the slug the heal committed to.
 */
import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest';
import { cleanup, render, waitFor } from '@testing-library/svelte';
import { tick } from 'svelte';

type Nav = { type: string; shallow: boolean; cancel: () => void };
const nav = vi.hoisted(() => ({
	guards: [] as Array<(n: Nav) => void>,
	gotos: [] as string[],
	sse: [] as Array<(e: unknown) => unknown>,
	// When set, the fetch of the renamed slug waits for the test.
	holdJobs: null as null | Array<() => void>,
	// When set, a load's progress read waits (the load is still in flight, its collection installed).
	holdProgress: null as null | Array<() => void>,
	// When set, a goto no guard cancelled waits for the test before the URL moves.
	holdGoto: null as null | Array<() => void>,
	sync: [] as Array<(r: unknown) => unknown>,
	// Called when a goto lands: the route wrapper's collSlug prop follows page.params, as in Kit.
	onLand: null as null | ((url: URL) => void),
}));
// Like Kit: the URL moves after the call returns, and only if no guard cancelled.
vi.mock('$app/navigation', async () => {
	const { page } = (await import('$app/state')) as { page: { url: URL } };
	return {
		beforeNavigate: (fn: (n: Nav) => void) => {
			nav.guards.push(fn);
		},
		afterNavigate: () => {},
		goto: vi.fn(async (url: string) => {
			nav.gotos.push(url);
			await Promise.resolve();
			let cancelled = false;
			for (const g of nav.guards) g({ type: 'goto', shallow: false, cancel: () => (cancelled = true) });
			if (cancelled) return;
			const held = nav.holdGoto;
			if (held) await new Promise<void>((r) => held.push(r));
			page.url = new URL(url, page.url);
			nav.onLand?.(page.url);
		}),
		invalidate: () => Promise.resolve(),
		invalidateAll: () => Promise.resolve(),
		replaceState: () => {},
		pushState: () => {},
		onNavigate: () => {},
		preloadData: () => Promise.resolve(),
		preloadCode: () => Promise.resolve(),
		snapshot: () => {},
		disableScrollHandling: () => {},
	};
});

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
vi.mock('#lib/components/items/DecisionChips.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/RelationBacklinksPanel.svelte', () => import('../../../test/StubComponent.svelte'));
vi.mock('#lib/components/items/ItemPicker.svelte', () => import('../../../test/StubComponent.svelte'));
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
		editsAtRiskOnClose = true;
		destroy() {}
	},
}));

// One collection id under every slug: a rename keeps the id.
const collFor = (slug: string) => ({
	id: 'c1', slug, name: slug, prefix: 'TASK',
	schema: '{"fields":[]}', settings: '{}',
});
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
			progress: vi.fn(async () => {
				const held = nav.holdProgress;
				if (held) await new Promise<void>((r) => held.push(r));
				return { total: 0, done: 0, percentage: 0 };
			}),
		},
		collections: {
			get: vi.fn(async (_ws: string, slug: string) => {
				const held = nav.holdJobs;
				if (slug === 'jobs' && held) await new Promise<void>((r) => held.push(r));
				return collFor(slug);
			}), list: vi.fn(async () => [collFor('jobs')]),
		},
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
		onItemEvent: (fn: (e: unknown) => unknown) => {
			nav.sse.push(fn);
			return () => {};
		},
		connect: vi.fn(), disconnect: vi.fn(),
		get connected() { return true; }, get state() { return 'open'; },
	},
}));
vi.mock('#lib/services/sync.svelte.ts', () => ({
	syncService: {
		onSync: (fn: (r: unknown) => unknown) => {
			nav.sync.push(fn);
			return () => {};
		},
		markSynced: vi.fn(),
	},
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

import ItemDetail from '#lib/components/items/ItemDetail.svelte';
import { page } from '$app/state';
import { __resetChatSurfaceForTests, __checkChatSurfaceForTests } from '#lib/stores/chatSurface.svelte.ts';

const RENAME = { type: 'collection_updated', collection_id: 'c1', collection: 'tasks', new_slug: 'jobs' };
const PROPS = { username: 'u', wsSlug: 'ws', collSlug: 'tasks', ref: 'i1' };
const flush = async () => {
	for (let i = 0; i < 5; i++) await Promise.resolve();
	await tick();
};
/** The collection breadcrumb's href: `effectiveCollSlug`, the slug the page believes it is on. */
const crumb = (c: HTMLElement) =>
	[...c.querySelectorAll('a')].map((a) => a.getAttribute('href')).find((h) => h === '/u/ws/tasks' || h === '/u/ws/jobs');

beforeEach(() => {
	nav.guards.length = 0;
	nav.gotos.length = 0;
	nav.sse.length = 0;
	nav.holdJobs = null;
	nav.holdProgress = null;
	nav.holdGoto = null;
	nav.sync.length = 0;
	nav.onLand = null;
	page.params = { username: 'u', workspace: 'ws', collection: 'tasks' };
	page.url = new URL('http://localhost/u/ws/tasks/i1');
	__resetChatSurfaceForTests();
	vi.spyOn(history, 'go').mockImplementation(() => {});
});
afterEach(() => {
	cleanup();
	vi.restoreAllMocks();
	(page as { shallow: unknown }).shallow = null;
	page.state = {};
	__resetChatSurfaceForTests();
});

async function mount() {
	const r = render(ItemDetail, { props: PROPS });
	await waitFor(() => expect(r.container.textContent).toContain('Item i1'));
	await waitFor(() => expect(crumb(r.container)).toBe('/u/ws/tasks'));
	return r;
}

/** A sync pass with nothing to apply: the one that runs the collection-segment reconcile. */
async function syncPass() {
	await nav.sync.at(-1)!({ type: 'caught_up', workspace: 'ws' });
	await flush();
}

/** Chat open over the item: a heal queues until Close. */
function openChat() {
	(page as { shallow: unknown }).shallow = { url: new URL('http://localhost/messages'), route: null, params: null };
	page.state = { chatDepth: 1 };
}
/** What Kit does when the Close traversal lands on the item. */
function landOnItem() {
	window.dispatchEvent(new PopStateEvent('popstate'));
	(page as { shallow: unknown }).shallow = null;
	page.state = {};
	__checkChatSurfaceForTests();
}

describe('BUG-4377: ItemDetail SSE rename heal and its renameOverride claim', () => {
	it('CONTROL: a heal that commits keeps the claim until the route moves', async () => {
		const r = await mount();
		vi.spyOn(window, 'confirm').mockReturnValue(true);
		nav.sse[0]!(RENAME);
		await flush();
		expect(nav.gotos).toEqual(['/u/ws/jobs/i1']);
		expect(page.url.pathname).toBe('/u/ws/jobs/i1');
		expect(crumb(r.container)).toBe('/u/ws/jobs');
	});

	it('PIN: a heal the guard cancels (Stay) keeps the claim, so the breadcrumb stays on the live slug', async () => {
		const r = await mount();
		// The stubbed provider holds edits at risk, so the offline-edits guard asks; Stay.
		const ask = vi.spyOn(window, 'confirm').mockReturnValue(false);
		nav.sse[0]!(RENAME);
		await flush();
		expect(nav.gotos).toEqual(['/u/ws/jobs/i1']);
		expect(ask, 'the guard never asked, so the cancel is unproven').toHaveBeenCalled();
		expect(page.url.pathname).toBe('/u/ws/tasks/i1');
		expect(crumb(r.container)).toBe('/u/ws/jobs');
	});

	it('a heal skipped because its load is gone, before the renamed snapshot was installed, releases the claim', async () => {
		const r = await mount();
		nav.holdJobs = [];
		openChat();
		nav.sse[0]!(RENAME);
		await flush();
		expect(nav.gotos).toEqual([]);
		expect(crumb(r.container)).toBe('/u/ws/jobs');
		// Another item of the same collection loads: a new load generation.
		await r.rerender({ ...PROPS, ref: 'i2' });
		await waitFor(() => expect(r.container.textContent).toContain('Item i2'));
		landOnItem();
		await flush();
		expect(nav.gotos).toEqual([]);
		expect(crumb(r.container)).toBe('/u/ws/tasks');
		// The renamed fetch answers late: its own callbackGen check drops it.
		for (const go of nav.holdJobs) go();
		await flush();
		expect(crumb(r.container)).toBe('/u/ws/tasks');
	});

	it('PIN: a heal skipped after the same event installed the renamed snapshot keeps the claim', async () => {
		const r = await mount();
		openChat();
		nav.sse[0]!(RENAME);
		await flush();
		expect(crumb(r.container)).toBe('/u/ws/jobs');
		await r.rerender({ ...PROPS, ref: 'i2' });
		await waitFor(() => expect(r.container.textContent).toContain('Item i2'));
		landOnItem();
		await flush();
		expect(nav.gotos).toEqual([]);
		expect(crumb(r.container)).toBe('/u/ws/jobs');
	});
});

describe('BUG-5060: a heal that installed the renamed snapshot and did not commit is healed by the next sync pass', () => {
	it('sync reconcile cancelled by the guard (Stay): the next sync pass heals to the new slug', async () => {
		const r = await mount();
		const ask = vi.spyOn(window, 'confirm').mockReturnValue(false);
		await syncPass();
		expect(nav.gotos).toEqual(['/u/ws/jobs/i1']);
		expect(ask, 'the guard never asked, so the cancel is unproven').toHaveBeenCalled();
		expect(page.url.pathname).toBe('/u/ws/tasks/i1');
		// The released claim puts the breadcrumb back on the route.
		expect(crumb(r.container)).toBe('/u/ws/tasks');
		ask.mockReturnValue(true);
		await syncPass();
		expect(nav.gotos).toEqual(['/u/ws/jobs/i1', '/u/ws/jobs/i1']);
		expect(page.url.pathname).toBe('/u/ws/jobs/i1');
	});

	it('SSE heal cancelled by the guard (Stay): the claim is kept and the next sync pass heals', async () => {
		const r = await mount();
		const ask = vi.spyOn(window, 'confirm').mockReturnValue(false);
		nav.sse[0]!(RENAME);
		await flush();
		expect(page.url.pathname).toBe('/u/ws/tasks/i1');
		expect(crumb(r.container)).toBe('/u/ws/jobs');
		ask.mockReturnValue(true);
		await syncPass();
		expect(nav.gotos).toEqual(['/u/ws/jobs/i1', '/u/ws/jobs/i1']);
		expect(page.url.pathname).toBe('/u/ws/jobs/i1');
	});

	it('a heal skipped after the same event installed the renamed snapshot: the next sync pass heals', async () => {
		const r = await mount();
		vi.spyOn(window, 'confirm').mockReturnValue(true);
		openChat();
		nav.sse[0]!(RENAME);
		await flush();
		await r.rerender({ ...PROPS, ref: 'i2' });
		await waitFor(() => expect(r.container.textContent).toContain('Item i2'));
		landOnItem();
		await flush();
		expect(nav.gotos).toEqual([]);
		await syncPass();
		expect(nav.gotos).toEqual(['/u/ws/jobs/i2']);
	});
});

describe('BUG-5059: the ?new=1 strip and an in-flight rename heal', () => {
	/** The ?new=1 flow opens the title editor in the same step as the strip. */
	const titleEditor = (c: HTMLElement) => c.querySelector('textarea')?.value;

	it('CONTROL: with no heal in flight the strip writes the route at once', async () => {
		vi.spyOn(window, 'confirm').mockReturnValue(true);
		page.url = new URL('http://localhost/u/ws/tasks/i1?new=1');
		const r = render(ItemDetail, { props: PROPS });
		await waitFor(() => expect(titleEditor(r.container)).toBe('Item i1'));
		await flush();
		expect(nav.gotos).toEqual(['/u/ws/tasks/i1']);
		expect(page.url.search).toBe('');
	});

	it('the strip waits for the heal instead of superseding it from the dead slug, then lands on the new slug', async () => {
		vi.spyOn(window, 'confirm').mockReturnValue(true);
		page.url = new URL('http://localhost/u/ws/tasks/i1?new=1');
		nav.holdProgress = [];
		nav.holdGoto = [];
		const r = render(ItemDetail, { props: PROPS });
		nav.onLand = (u) => r.rerender({ ...PROPS, collSlug: u.pathname.split('/')[3]! });
		// The load has installed its collection and waits on its progress read.
		await waitFor(() => expect(nav.holdProgress!.length).toBe(1));
		nav.sse[0]!(RENAME);
		await flush();
		expect(nav.gotos).toEqual(['/u/ws/jobs/i1']);
		// The load finishes while the heal is in flight: the strip is due now.
		for (const go of nav.holdProgress!) go();
		await waitFor(() => expect(titleEditor(r.container)).toBe('Item i1'));
		await flush();
		expect(nav.gotos, 'the strip went to the dead slug while the heal was in flight').toEqual(['/u/ws/jobs/i1']);
		const commits = nav.holdGoto!;
		nav.holdGoto = null;
		for (const go of commits) go();
		await flush();
		await flush();
		// The heal, then the strip on the slug it committed to; never the dead one.
		expect(nav.gotos).toEqual(['/u/ws/jobs/i1', '/u/ws/jobs/i1']);
		expect(page.url.pathname).toBe('/u/ws/jobs/i1');
		expect(page.url.search).toBe('');
	});
});
