import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { tick } from 'svelte';

/**
 * The page component is reused when only the workspace or the collection in the
 * route changes. These tests mount it once, move the route, and check what the
 * second collection inherits from the first.
 */

// The route has to be reactive here: moving it is the subject.
vi.mock('$app/state', () => import('../../../../test/mocks/app-state-reactive.svelte'));
vi.mock('#lib/components/collections/BoardView.svelte', () => import('../../../../test/StubComponent.svelte'));
vi.mock('#lib/components/collections/ListView.svelte', () => import('../../../../test/StubComponent.svelte'));
vi.mock('#lib/components/collections/TableView.svelte', () => import('../../../../test/StubComponent.svelte'));
vi.mock('#lib/components/collections/PaneHost.svelte', () => import('../../../../test/StubComponent.svelte'));
vi.mock('#lib/components/collections/FilterBar.svelte', () => import('../../../../test/StubComponent.svelte'));
vi.mock('#lib/components/collections/EditCollectionModal.svelte', () => import('../../../../test/StubComponent.svelte'));
vi.mock('#lib/components/ShareDialog.svelte', () => import('../../../../test/StubComponent.svelte'));
vi.mock('#lib/components/SSEStatusIndicator.svelte', () => import('../../../../test/StubComponent.svelte'));

const collectionGets = vi.hoisted(() => [] as Array<{ coll: string; resolve: (v: unknown) => void }>);
const creates = vi.hoisted(() => [] as Array<{ ws: string; resolve: (v: unknown) => void }>);
const searchOpeners = vi.hoisted(() => [] as Array<() => void>);
// One row, because the views only render on a non-empty collection.
const ROW = vi.hoisted(() => ({
	id: 'i1',
	slug: 'i1',
	title: 'Row',
	item_number: 1,
	collection_slug: 'tasks',
	fields: '{"status":"open"}',
	tags: '[]',
	sort_order: 0,
	created_at: '2026-01-01T00:00:00Z',
	updated_at: '2026-01-01T00:00:00Z',
}));

vi.mock('#lib/api/client.ts', () => ({
	api: {
		collections: {
			get: vi.fn((_ws: string, coll: string) => new Promise((resolve) => { collectionGets.push({ coll, resolve }); })),
			list: vi.fn(async () => []),
		},
		views: { list: vi.fn(async () => []) },
		members: { list: vi.fn(async () => ({ members: [], invitations: [] })) },
		items: {
			create: vi.fn((ws: string) => new Promise((resolve) => { creates.push({ ws, resolve }); })),
			plansProgress: vi.fn(async () => []),
		},
		search: vi.fn(async () => ({ results: [] })),
	},
	PadApiError: class PadApiError extends Error { code = ''; },
	isPlanLimitError: () => false,
	planLimitMessage: () => '',
	isConflictOrNotFound: () => false,
}));
vi.mock('#lib/collections/progressMerge.ts', () => ({
	plansProgressToMap: () => ({}),
	fetchCollectionProgress: vi.fn(async () => ({})),
}));
vi.mock('#lib/services/sse.svelte.ts', () => ({
	sseService: {
		connect: vi.fn(),
		disconnect: vi.fn(),
		onItemEvent: () => () => {},
		get connected() { return true; },
		get state() { return 'open'; },
	},
}));
vi.mock('#lib/services/sync.svelte.ts', () => ({ syncService: { onSync: () => () => {}, sync: vi.fn() } }));
vi.mock('#lib/stores/localIndex.svelte.ts', () => ({
	localIndex: {
		bootstrap: vi.fn(async () => {}),
		reconcile: vi.fn(async () => true),
		getByCollection: () => [ROW],
		findByIdOrSlug: () => null,
		upsert: vi.fn(),
		scopeEpochFor: () => 1,
		bootstrapStateFor: () => 'ready',
		accessRevokedFor: () => false,
		pendingResyncFor: () => false,
		includesUnparentedMetadataFor: () => true,
	},
}));
vi.mock('#lib/stores/localSearch.svelte.ts', () => ({
	localSearch: { epoch: () => 0, search: () => [] },
	parseSearchQuery: (q: string) => ({ text: q, body: false, collection: null, archived: false, ref: null, number: null }),
}));
vi.mock('#lib/stores/ui.svelte.ts', () => ({
	uiStore: {
		registerCollectionSearch: (fn: () => void) => { searchOpeners.push(fn); },
		unregisterCollectionSearch: () => {},
	},
}));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: {
		setCurrent: vi.fn(async () => {}),
		get isOwner() { return true; },
		get currentRole() { return 'owner'; },
		canEditCollection: () => true,
		canEditItem: () => true,
		get current() { return { id: 'ws1', slug: 'one', name: 'One' }; },
	},
}));
vi.mock('#lib/stores/auth.svelte.ts', () => ({
	authStore: {
		identityEpoch: 0,
		userId: 'u1',
		user: { id: 'u1', name: 'A', email: 'a@example.com' },
		identityFence: () => () => true,
		onIdentityChange: () => () => {},
	},
}));
vi.mock('#lib/stores/collections.svelte.ts', () => ({
	collectionStore: {
		loadCollections: vi.fn(async () => {}),
		cachedCollection: vi.fn(async () => null),
		get collections() { return []; },
		get activeItem() { return null; },
	},
}));

import { page } from '$app/state';
import { api } from '#lib/api/client.ts';
import { localIndex } from '#lib/stores/localIndex.svelte.ts';
import CollectionPage from './+page.svelte';

type Props = Record<string, unknown>;

/** The filter bar's live props: the last one mounted. */
function filterBar(): Props {
	const all = (globalThis as { __stubProps?: Props[] }).__stubProps ?? [];
	const bar = all.filter((p) => typeof p.onSearchChange === 'function').at(-1);
	if (!bar) throw new Error('no filter bar yet');
	return bar;
}

/** Point the route at a collection with a clean URL and land its load. */
async function visit(ws: string, coll: string, mount = false) {
	const before = collectionGets.length;
	page.params = { username: 'dave', workspace: ws, collection: coll };
	page.url = new URL(`http://localhost/dave/${ws}/${coll}`);
	if (mount) render(CollectionPage);
	const get = await waitFor(() => {
		const g = collectionGets[before];
		if (!g) throw new Error('no collection fetch yet');
		return g;
	});
	expect(get.coll).toBe(coll);
	get.resolve({
		id: `${ws}-${coll}`,
		slug: coll,
		name: coll === 'tasks' ? 'Tasks' : 'Ideas',
		schema: JSON.stringify({ fields: [{ key: 'status', type: 'select', options: ['open', 'done'] }] }),
		settings: '{}',
		updated_at: '2026-01-01T00:00:00Z',
	});
	await screen.findByRole('button', { name: coll === 'tasks' ? 'New Task' : 'New Idea' });
	await tick();
}

const newButton = () => screen.getByRole('button', { name: /^New (Task|Idea)$/ });
const titleInput = () => screen.findByRole<HTMLInputElement>('textbox', { name: 'New item title' });

async function typeTitle(title: string) {
	await fireEvent.click(newButton());
	await fireEvent.input(await titleInput(), { target: { value: title } });
}

describe('moving to another collection on the reused page', () => {
	beforeEach(() => {
		(globalThis as { __stubProps?: Props[] }).__stubProps = [];
		collectionGets.length = 0;
		creates.length = 0;
		searchOpeners.length = 0;
		vi.mocked(api.items.create).mockClear();
		vi.mocked(localIndex.upsert).mockClear();
	});
	afterEach(cleanup);

	it('does not carry the search or the field filters over', async () => {
		await visit('one', 'tasks', true);
		searchOpeners[0]!();
		const bar = await waitFor(filterBar);
		(bar.onSearchChange as (q: string) => void)('secret');
		(bar.onFilterChange as (f: Record<string, string>) => void)({ status: 'done' });
		await tick();
		expect(filterBar().searchQuery).toBe('secret');
		expect(filterBar().activeFilters).toEqual({ status: 'done' });

		await visit('one', 'ideas');
		expect(filterBar().searchQuery).toBe('');
		expect(filterBar().activeFilters).toEqual({});
	});

	it('keeps a toolbar title with the collection it was typed in', async () => {
		await visit('one', 'tasks', true);
		await typeTitle('Written in tasks');

		await visit('one', 'ideas');
		await fireEvent.click(newButton());
		expect(api.items.create).not.toHaveBeenCalled();
		expect((await titleInput()).value).toBe('');

		await visit('one', 'tasks');
		expect((await titleInput()).value).toBe('Written in tasks');
	});

	it('puts an item created before the move into the workspace it was created in', async () => {
		await visit('one', 'tasks', true);
		await typeTitle('Slow create');
		await fireEvent.click(newButton());
		expect(creates.map((c) => c.ws)).toEqual(['one']);

		await visit('two', 'tasks');
		const item = { ...ROW, id: 'i9', slug: 'i9', title: 'Slow create' };
		creates[0]!.resolve(item);
		await waitFor(() => expect(localIndex.upsert).toHaveBeenCalled());
		expect(localIndex.upsert).toHaveBeenCalledWith('one', item, 1);
	});
});
