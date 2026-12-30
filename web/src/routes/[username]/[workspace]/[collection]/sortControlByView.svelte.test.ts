// The calendar grid ignores sortMode, so a sort control there would do nothing.
import { describe, expect, it, vi, beforeEach } from 'vitest';
import { fireEvent, render, waitFor, screen, within } from '@testing-library/svelte';

vi.mock('#lib/components/collections/CalendarView.svelte', () => import('../../../../test/StubComponent.svelte'));
vi.mock('#lib/components/collections/BoardView.svelte', () => import('../../../../test/StubComponent.svelte'));
vi.mock('#lib/components/collections/ListView.svelte', () => import('../../../../test/StubComponent.svelte'));
vi.mock('#lib/components/collections/TableView.svelte', () => import('../../../../test/StubComponent.svelte'));
vi.mock('#lib/components/collections/PaneHost.svelte', () => import('../../../../test/StubComponent.svelte'));
vi.mock('#lib/components/collections/FilterBar.svelte', () => import('../../../../test/StubComponent.svelte'));
vi.mock('#lib/components/collections/EditCollectionModal.svelte', () => import('../../../../test/StubComponent.svelte'));
vi.mock('#lib/components/ShareDialog.svelte', () => import('../../../../test/StubComponent.svelte'));
vi.mock('#lib/components/SSEStatusIndicator.svelte', () => import('../../../../test/StubComponent.svelte'));

const toasts = vi.hoisted(() => [] as Array<{ message: string; type?: string; action?: { label: string; onAction: () => void } }>);
vi.mock('#lib/stores/toast.svelte.ts', () => ({
	toastStore: {
		show: (
			message: string,
			type?: string,
			_d?: number,
			_l?: string,
			action?: { label: string; onAction: () => void }
		) => {
			toasts.push({ message, type, action });
			return 'toast-id';
		},
		dismiss: () => {},
		get toasts() { return []; },
	},
	quietExternalToasts: () => false,
}));

const ROW = vi.hoisted(() => ({
	id: 'i1', slug: 'i1', title: 'Row', item_number: 1, collection_slug: 'tasks',
	fields: '{"status":"open"}', tags: '[]', sort_order: 0,
	created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z',
}));
const ROW2 = vi.hoisted(() => ({
	id: 'i2', slug: 'i2', title: 'Second row', item_number: 2, collection_slug: 'tasks',
	fields: '{"status":"open"}', tags: '[]', sort_order: 1,
	created_at: '2025-12-31T00:00:00Z', updated_at: '2025-12-31T00:00:00Z',
}));
const collectionGets = vi.hoisted(() => [] as Array<{ resolve: (v: unknown) => void }>);
const deferredBulk = vi.hoisted(() => [] as Array<{ resolve: (v: unknown) => void; reject: (e: unknown) => void }>);
function defer(sink: Array<{ resolve: (v: unknown) => void; reject: (e: unknown) => void }>) {
	return new Promise((resolve, reject) => { sink.push({ resolve, reject }); });
}

vi.mock('$app/navigation', async (importOriginal) => {
	const actual = (await importOriginal()) as Record<string, unknown>;
	return { ...actual, goto: vi.fn(async () => {}), beforeNavigate: () => {}, afterNavigate: () => {} };
});

vi.mock('#lib/api/client.ts', () => ({
	api: {
		collections: {
			get: vi.fn(() => new Promise((resolve) => { collectionGets.push({ resolve }); })),
			list: vi.fn(async () => []),
			update: vi.fn(async () => ({})),
		},
		views: { list: vi.fn(async () => []), create: vi.fn(async () => ({})), delete: vi.fn(async () => ({})) },
		members: { list: vi.fn(async () => ({ members: [], invitations: [] })) },
		items: {
			update: vi.fn(async () => ({})),
			create: vi.fn(async () => ({ id: 'i9', slug: 'i9', title: 'x', item_number: 9 })),
			restore: vi.fn(async () => ({ id: 'i1' })),
			bulk: vi.fn(() => defer(deferredBulk)),
			plansProgress: vi.fn(async () => []),
		},
		search: vi.fn(async () => ({ results: [] })),
	},
	PadApiError: class PadApiError extends Error { code = ''; },
	isPlanLimitError: (e: unknown) => (e as { code?: string })?.code === 'plan_limit_exceeded',
	planLimitMessage: (e: unknown) => (e as { message?: string })?.message ?? '',
	isConflictOrNotFound: () => false,
}));

vi.mock('#lib/collections/progressMerge.ts', () => ({
	plansProgressToMap: () => ({}),
	fetchCollectionProgress: vi.fn(async () => ({})),
}));
vi.mock('#lib/services/sse.svelte.ts', () => ({
	sseService: {
		connect: vi.fn(), disconnect: vi.fn(), onItemEvent: () => () => {},
		get connected() { return true; }, get state() { return 'open'; },
	},
}));
vi.mock('#lib/services/sync.svelte.ts', () => ({ syncService: { onSync: () => () => {}, sync: vi.fn(async () => true) } }));
vi.mock('#lib/stores/localIndex.svelte.ts', () => ({
	localIndex: {
		bootstrap: vi.fn(async () => {}), reconcile: vi.fn(async () => true),
		getByCollection: () => [ROW, ROW2], upsert: () => {}, scopeEpochFor: () => 1,
		retagCollection: vi.fn(), reset: vi.fn(), bootstrapStateFor: () => 'ready',
		accessRevokedFor: () => false, pendingResyncFor: () => false,
		includesUnparentedMetadataFor: () => true,
	},
}));
vi.mock('#lib/stores/localSearch.svelte.ts', () => ({
	localSearch: { epoch: () => 0, search: () => [] },
	parseSearchQuery: (q: string) => ({ text: q, body: false, collection: null, archived: false, ref: null, number: null }),
}));
vi.mock('#lib/stores/ui.svelte.ts', () => ({
	uiStore: { registerCollectionSearch: () => {}, unregisterCollectionSearch: () => {} },
}));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: {
		setCurrent: vi.fn(async () => {}), get isOwner() { return true; },
		get currentRole() { return 'owner'; }, canEditCollection: () => true,
		get current() { return { id: 'ws1', slug: 'ws', name: 'WS' }; },
	},
}));
// Identity never moves here — this suite is about the toast's CONTENT, and the
// fence's behaviour is owned by collectionIdentityFence.svelte.test.ts. A fence
// that always holds is the right double for that: it takes the fence out of the
// set of things that could explain a missing toast.
vi.mock('#lib/stores/auth.svelte.ts', () => ({
	authStore: {
		get identityEpoch() { return 0; },
		get userId() { return 'u1'; },
		get user() { return { id: 'u1', name: 'A', email: 'a@example.com' }; },
		get session() { return { user: { id: 'u1' } }; },
		identityFence() { return () => true; },
		onIdentityChange() { return () => {}; },
		clear() {},
	},
}));
vi.mock('#lib/stores/collections.svelte.ts', () => ({
	collectionStore: {
		loadCollections: vi.fn(async () => {}), cachedCollection: vi.fn(async () => null),
		get collections() { return []; }, get activeItem() { return null; },
	},
}));

import { goto } from '$app/navigation';
import { page } from '$app/state';
import CollectionPage from './+page.svelte';

const COLLECTION = {
	id: 'c1', slug: 'tasks', name: 'Tasks',
	schema: JSON.stringify({ fields: [{ key: 'status', type: 'select', options: ['open', 'done'] }] }),
	settings: '{}', updated_at: '2026-01-01T00:00:00Z',
};

async function mountPage(view: string) {
	(globalThis as { __stubProps?: unknown[] }).__stubProps = [];
	collectionGets.length = 0;
	page.params = { username: 'dave', workspace: 'ws', collection: 'tasks' };
	page.url = new URL(`http://localhost/dave/ws/tasks?view=${view}`);
	render(CollectionPage);
	const get = await waitFor(() => {
		if (collectionGets.length === 0) throw new Error('no collection fetch yet');
		return collectionGets[0]!;
	});
	get.resolve({ ...COLLECTION });
	await waitFor(() => {
		if (!screen.queryByRole('button', { name: 'Toggle filters' })) throw new Error('toolbar not rendered yet');
	});
}

describe('the sort control only appears where sorting applies', () => {
	beforeEach(() => { vi.clearAllMocks(); });
	for (const view of ['list', 'board']) {
		it(`${view} shows the sort menu`, async () => {
			await mountPage(view);
			expect(screen.getAllByRole('button', { name: 'Sort items' }).length).toBeGreaterThan(0);
		});
	}
	for (const view of ['table', 'calendar']) {
		it(`${view} has no sort menu`, async () => {
			await mountPage(view);
			expect(screen.queryByRole('button', { name: 'Sort items' })).toBeNull();
		});
	}
});

it('keeps collection overflow last, immediately after New', async () => {
	await mountPage('list');
	const overflow = screen.getByRole('button', { name: 'Collection menu' });
	const create = screen.getByRole('button', { name: /New Task/ });
	const row = overflow.parentElement!.parentElement!;
	expect(within(row).getAllByRole('button').at(-1)).toBe(overflow);
	expect(row.lastElementChild).toBe(overflow.parentElement);
	expect(create.nextElementSibling).toBe(overflow.parentElement);
});

// Phones hide the button's words with CSS, which leaves "+" (TASK-5298).
it('names the New button without its symbol', async () => {
	await mountPage('list');
	expect(screen.getByRole('button', { name: 'New Task' })).toHaveClass('new-btn');
	expect(screen.getByRole('button', { name: 'New Task' })).toHaveAttribute('aria-label', 'New Task');
});

// jsdom does not click a button on Enter, so whether the page canceled the key
// stands in for whether the browser would activate the control.
describe('Enter on a focused toolbar control while a row is highlighted (TASK-5446)', () => {
	beforeEach(() => { vi.clearAllMocks(); });

	it('is left to a control reached with Tab', async () => {
		await mountPage('list');
		const filters = screen.getByRole('button', { name: 'Toggle filters' });
		await fireEvent.keyDown(document.body, { key: 'Tab' });
		filters.focus();
		await fireEvent.keyDown(filters, { key: 'ArrowDown' });
		expect(document.activeElement).toBe(filters);
		// fireEvent resolves to false when the event was defaultPrevented.
		expect(await fireEvent.keyDown(filters, { key: 'Enter' })).toBe(true);
		expect(goto).not.toHaveBeenCalled();
	});

	it('opens the highlighted row after the control was clicked', async () => {
		await mountPage('list');
		const filters = screen.getByRole('button', { name: 'Toggle filters' });
		await fireEvent.pointerDown(filters);
		filters.focus();
		await fireEvent.keyDown(filters, { key: 'ArrowDown' });
		await fireEvent.keyDown(document.activeElement!, { key: 'ArrowDown' });
		expect(await fireEvent.keyDown(document.activeElement!, { key: 'Enter' })).toBe(false);
		expect(goto).toHaveBeenCalledTimes(1);
		const opened = new URL(String(vi.mocked(goto).mock.calls[0]![0]), 'http://localhost');
		expect(opened.searchParams.get('item')).toBe('#2');
	});
});
