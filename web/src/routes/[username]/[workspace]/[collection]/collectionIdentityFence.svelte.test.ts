import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest';
import { cleanup, render, screen, waitFor } from '@testing-library/svelte';
import { tick } from 'svelte';
import { bindReactiveEpoch, isEpochReactive } from '../../../../test/identityEpochMock.svelte';
import { bindReactiveCounter } from '../../../../test/reactiveCounter.svelte';

/**
 * BUG-3084 surface 1 — the BEHAVIOURAL half. `collectionIdentityFence.test.ts`
 * beside this file owns the POPULATION (all 21 commit points are fenced, and an
 * unrecognised one fails the build); this file owns the SEMANTICS: that a fence
 * actually stops a commit when the signed-in identity moves mid-flight.
 *
 * Neither is redundant. A source guard checks spellings, so it cannot tell a
 * fence comparing the right two values from one comparing the wrong ones, or
 * one placed after the commit it guards. A behavioural suite covers only the
 * handlers someone wrote a case for, so it cannot say a twenty-second arrived
 * unfenced.
 *
 * THE MOVE EACH TEST MAKES: start a handler, hold its request open, bump the
 * identity epoch, then resolve, and assert the commit did not land.
 *
 * ONE CONTROL PER CASE. "Nothing was committed" is satisfied just as well by a
 * handler that never ran, a mock that was never called, or a mount that failed
 * — so every case asserts the same sequence WITHOUT the identity move and sees
 * the commit land. A leg without its control measures nothing. That is not a
 * precaution taken in the abstract: the first version of the SSE case awaited
 * the callback before releasing the request the callback awaits, and the LEG
 * passed while the CONTROL timed out.
 *
 * WHAT THIS FILE DOES NOT COVER, stated rather than implied. It drives FOUR of
 * the twenty-one commit points the source guard enumerates, chosen as one per
 * TIMING CLASS rather than as a sample of handlers:
 *
 *   1. await-then-commit — `handleStatusChange`, via the `onStatusChange` prop;
 *   2. a callback that ARRIVES after the change — the SSE subscription;
 *   3. a commit that OUTLIVES the page — the bulk Undo toast;
 *   4. a DEFERRED timer — the 200ms debounced body search.
 *
 * The other seventeen share a class with one of these, and the source guard is
 * the instrument that speaks about all twenty-one at once. A behavioural case
 * per handler would be seventeen more mounts measuring the same four shapes.
 *
 * Measured against the page as it stands on `origin/main`: all four legs FAIL
 * and all four controls PASS. A suite that cannot be shown to go red for the
 * case it is named for is not evidence.
 */

// ---------------------------------------------------------------------------
// Mocks. The heavy children are stubbed because the subject is this PAGE's
// async handlers: they reach the children as props, so the page's own script
// runs unchanged while BoardView's drag machinery and PaneHost's pane stack
// stay out of the suite.
// ---------------------------------------------------------------------------
vi.mock('#lib/components/collections/BoardView.svelte', () => import('../../../../test/StubComponent.svelte'));
vi.mock('#lib/components/collections/ListView.svelte', () => import('../../../../test/StubComponent.svelte'));
vi.mock('#lib/components/collections/TableView.svelte', () => import('../../../../test/StubComponent.svelte'));
vi.mock('#lib/components/collections/PaneHost.svelte', () => import('../../../../test/StubComponent.svelte'));
vi.mock('#lib/components/collections/FilterBar.svelte', () => import('../../../../test/StubComponent.svelte'));
vi.mock('#lib/components/collections/EditCollectionModal.svelte', () => import('../../../../test/StubComponent.svelte'));
vi.mock('#lib/components/ShareDialog.svelte', () => import('../../../../test/StubComponent.svelte'));
vi.mock('#lib/components/SSEStatusIndicator.svelte', () => import('../../../../test/StubComponent.svelte'));

const toasts = vi.hoisted(() => [] as Array<{ message: string; action?: { label: string; onAction: () => void } }>);
vi.mock('#lib/stores/toast.svelte.ts', () => ({
	toastStore: {
		show: (
			message: string,
			_t?: string,
			_d?: number,
			_l?: string,
			action?: { label: string; onAction: () => void }
		) => {
			toasts.push({ message, action });
			return 'toast-id';
		},
		dismiss: () => {},
		get toasts() {
			return [];
		},
	},
	quietExternalToasts: () => false,
}));


const deferredBulk = vi.hoisted(() => [] as Array<{ resolve: (v: unknown) => void; reject: (e: unknown) => void }>);
const deferredUpdate = vi.hoisted(() => [] as Array<{ resolve: (v: unknown) => void; reject: (e: unknown) => void }>);
/**
 * The lane-reorder conflict path (BUG-3238). Off by default, so every other leg
 * sees the resolving `collections.update` and the `isConflictOrNotFound: false`
 * it always had.
 */
const reorderConflict = vi.hoisted(() => ({
	on: false,
	updates: [] as Array<{ resolve: (v: unknown) => void; reject: (e: unknown) => void }>,
	lists: 0,
}));
const upserts = vi.hoisted(() => [] as unknown[]);
const sseHandlers = vi.hoisted(() => [] as Array<(e: unknown) => unknown>);
const gotos = vi.hoisted(() => [] as string[]);
// `goto` MOVES `page.url` here, unlike the shared no-op mock.
//
// Same lesson as the epoch double one level down: a mock
// that models a dependency's SHAPE but not the behaviour the code depends on
// turns the assertion into a tautology. The per-session reset deletes `?q=` so
// that `loadUrlFilters()` — which the identity reload calls on success — has
// nothing to restore. Against a no-op `goto`, the URL never changes, the query
// comes back, and a leg asserting the end state passes only because the reload
// never completed.
vi.mock('$app/navigation', async (importOriginal) => {
	const actual = (await importOriginal()) as Record<string, unknown>;
	const { page } = (await import('$app/state')) as { page: { url: URL } };
	return {
		...actual,
		goto: vi.fn(async (url: string | URL) => {
			gotos.push(String(url));
			page.url = new URL(String(url), page.url);
		}),
	};
});

const collectionGets = vi.hoisted(() => [] as Array<{ resolve: (v: unknown) => void }>);

/**
 * One row, because the views (and therefore the handler props this suite
 * drives) only render on a NON-EMPTY collection — an empty one shows the
 * empty-state box instead.
 */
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

/**
 * The reorder settle (BUG-3699 / BUG-3700). `rows` replaces the one-row
 * collection when a case needs a lane of two; `current` is what the local
 * index holds for an id NOW (a collaborator's newer row, say). Both default
 * to off, so every other leg sees the suite as it was.
 */
const reorderState = vi.hoisted(() => ({
	rows: null as null | Array<Record<string, unknown>>,
	current: new Map<string, Record<string, unknown>>(),
	// LIVE: the lane is the current rows, as the real store's is, so a reorder
	// that starts while another holds a card finds that one's optimistic row.
	live: false,
	ver: { read: null as null | (() => number), write: null as null | ((n: number) => void) },
}));

function defer<T>(sink: Array<{ resolve: (v: unknown) => void; reject: (e: unknown) => void }>): Promise<T> {
	return new Promise<T>((resolve, reject) => {
		sink.push({ resolve: resolve as (v: unknown) => void, reject });
	});
}

vi.mock('#lib/api/client.ts', () => ({
	api: {
		collections: {
			get: vi.fn(() => new Promise((resolve) => { collectionGets.push({ resolve }); })),
			list: vi.fn(async () => {
				reorderConflict.lists++;
				return [];
			}),
			update: vi.fn(() => (reorderConflict.on ? defer(reorderConflict.updates) : Promise.resolve({}))),
		},
		views: { list: vi.fn(async () => []), create: vi.fn(async () => ({})), delete: vi.fn(async () => ({})) },
		members: { list: vi.fn(async () => ({ members: [], invitations: [] })) },
		items: {
			update: vi.fn(() => defer(deferredUpdate)),
			create: vi.fn(async () => ({ id: 'i9', slug: 'i9', title: 'x', item_number: 9 })),
			restore: vi.fn(async () => ({ id: 'i1' })),
			bulk: vi.fn(() => defer(deferredBulk)),
			plansProgress: vi.fn(async () => []),
			reorder: vi.fn(async () => []),
			get: vi.fn(async () => ({})),
		},
		search: vi.fn(async () => ({ results: [] })),
	},
	PadApiError: class PadApiError extends Error { code = ''; },
	isPlanLimitError: () => false,
	planLimitMessage: () => '',
	isConflictOrNotFound: () => reorderConflict.on,
}));

vi.mock('#lib/collections/progressMerge.ts', () => ({
	plansProgressToMap: () => ({}),
	fetchCollectionProgress: vi.fn(async () => ({})),
}));

vi.mock('#lib/services/sse.svelte.ts', () => ({
	sseService: {
		connect: vi.fn(),
		disconnect: vi.fn(),
		onItemEvent: (fn: (e: unknown) => unknown) => {
			sseHandlers.push(fn);
			return () => {};
		},
		get connected() { return true; },
		get state() { return 'open'; },
	},
}));

vi.mock('#lib/services/sync.svelte.ts', () => ({
	syncService: { onSync: () => () => {}, sync: vi.fn() },
}));

vi.mock('#lib/stores/localIndex.svelte.ts', () => ({
	localIndex: {
		bootstrap: vi.fn(async () => {}),
		reconcile: vi.fn(async () => true),
		getByCollection: () => {
			reorderState.ver.read?.();
			if (reorderState.live) return [...reorderState.current.values()];
			return reorderState.rows ?? [ROW];
		},
		findByIdOrSlug: (_ws: string, id: string) => reorderState.current.get(id) ?? null,
		upsert: (_ws: string, row: unknown) => {
			upserts.push(row);
			// For the reorder cases, the real seq guard (localIndex.upsert):
			// a stamped row at or below a stamped row already held is refused.
			if (!reorderState.rows) return;
			const r = row as { id: string; seq?: number };
			const held = reorderState.current.get(r.id) as { seq?: number } | undefined;
			if (held?.seq !== undefined && r.seq !== undefined && r.seq <= held.seq) return;
			reorderState.current.set(r.id, row as Record<string, unknown>);
			if (reorderState.live) reorderState.ver.write?.((reorderState.ver.read?.() ?? 0) + 1);
		},
		scopeEpochFor: () => 1,
		markScopeStale: vi.fn(),
		retagCollection: vi.fn(),
		reset: vi.fn(),
		bootstrapStateFor: () => 'ready',
		accessRevokedFor: () => false,
		pendingResyncFor: () => false,
		includesUnparentedMetadataFor: () => true,
	},
}));

vi.mock('#lib/stores/localSearch.svelte.ts', () => ({
	localSearch: { epoch: () => 0, search: () => [] },
	// `body:` routes to the SERVER FTS path, which is the one that schedules a
	// 200ms timer — the deferred-timer case below needs it.
	// `is:archived` is honoured so the TASK-2864 case below can drive it.
	parseSearchQuery: (q: string) => ({
		text: q.replace(/^is:archived /, '').replace(/^body:/, ''),
		body: q.replace(/^is:archived /, '').startsWith('body:'),
		collection: null,
		archived: q.startsWith('is:archived '),
		ref: null,
		number: null,
	}),
}));

const searchOpeners = vi.hoisted(() => [] as Array<() => void>);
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
		get current() { return { id: 'ws1', slug: 'ws', name: 'WS' }; },
	},
}));

/**
 * A FAKE auth store, on #1370's pattern, and the boundary it draws is stated
 * rather than implied: it moves ONLY the epoch, so the real identity-change
 * RELOAD path (`routes/+layout.svelte`, keyed on the user id) never fires here.
 * That is deliberate — the reload is the mechanism that would otherwise tear
 * the page down before a commit could be attempted, and this suite is about
 * what happens when a commit IS attempted, which is precisely the window the
 * reload leaves open on the transitions it declines to fire for. It means
 * these tests say nothing about whether that reload works; its own suites own
 * that.
 *
 * The REAL store would not do here even with a session: it bumps only once an
 * identity has been ESTABLISHED and then changed, so a `clear()` on a store
 * nothing was loaded into sets the baseline and measures nothing. That is not
 * a guess — the first version of this suite did exactly that, and the guard in
 * `flipIdentity` below is what said so.
 */
const auth = vi.hoisted(() => {
	// The epoch is read through a late-bound hook so it can be backed by a REAL
	// `$state` signal (installed below, after the imports). `vi.hoisted` runs
	// before the Svelte runtime is initialised, so `$state` cannot be declared
	// in here — but a module-scope signal can be, and the hook lets this object
	// delegate to it.
	//
	// Why it matters (BUG-3084, the double-load unit): the real store's
	// `identityEpoch` is `$state`, so reading it inside an `$effect` creates a
	// DEPENDENCY. A plain closure variable models the store's values correctly
	// and its reactivity not at all, so a test asking "did this effect re-run
	// when the identity moved?" passes against the defect. That is how the
	// double load survived here while being found on the library page.
	const hook = { read: null as null | (() => number), write: null as null | ((n: number) => void) };
	let fallback = 0;
	const getEpoch = () => (hook.read ? hook.read() : fallback);
	const setEpoch = (n: number) => {
		if (hook.write) hook.write(n);
		else fallback = n;
	};
	// The fake dispatches listeners, because the repair's whole point is what a
	// listener does. Order matches the real store's contract: the epoch is
	// bumped BEFORE listeners run, so a load started from one re-stamps to the
	// NEW value — which is exactly what makes recovery possible.
	const listeners: Array<(previousUserId: string) => void> = [];
	return {
		notifyIdentityChange(previousUserId = 'u0') {
			for (const fn of [...listeners]) fn(previousUserId);
		},
		__hook: hook,
		get identityEpoch() { return getEpoch(); },
		get userId() { return 'u1'; },
		get user() { return { id: 'u1', name: 'A', email: 'a@example.com' }; },
		get session() { return { user: { id: 'u1' } }; },
		bumpEpoch() { setEpoch(getEpoch() + 1); },
		resetEpoch() { setEpoch(0); listeners.length = 0; },
		identityFence() {
			const captured = getEpoch();
			return () => getEpoch() === captured;
		},
		onIdentityChange(fn: (previousUserId: string) => void) {
			listeners.push(fn);
			return () => {
				const i = listeners.indexOf(fn);
				if (i >= 0) listeners.splice(i, 1);
			};
		},
		clear() {},
	};
});
vi.mock('#lib/stores/auth.svelte.ts', () => ({ authStore: auth }));

vi.mock('#lib/stores/collections.svelte.ts', () => ({
	collectionStore: {
		loadCollections: vi.fn(async () => {}),
		cachedCollection: vi.fn(async () => null),
		get collections() { return []; },
		get activeItem() { return null; },
	},
}));

import { page } from '$app/state';
import { goto } from '$app/navigation';
import { api } from '#lib/api/client.ts';
import { localSearch } from '#lib/stores/localSearch.svelte.ts';
import { localIndex } from '#lib/stores/localIndex.svelte.ts';
import CollectionPage from './+page.svelte';

type Props = Record<string, unknown>;
function stubProps(): Props[] {
	return (globalThis as { __stubProps?: Props[] }).__stubProps ?? [];
}
function findPropsObject(): Props | undefined {
	return stubProps().find((p) => typeof p.onStatusChange === 'function');
}
async function waitForBulk(index: number) {
	return waitFor(() => {
		if (deferredBulk.length <= index) throw new Error('no bulk request yet');
		return deferredBulk[index]!;
	});
}
/**
 * The props OBJECT carrying `onSearchChange` — the filter bar's. `findProp`
 * below returns functions only, so a VALUE prop such as `searchQuery` is
 * invisible to it; that is not a quirk to work around silently but the reason
 * this helper exists and says so.
 */
function searchBarProps(): Record<string, unknown> | undefined {
	return stubProps().find((p) => typeof (p as Record<string, unknown>).onSearchChange === 'function') as
		| Record<string, unknown>
		| undefined;
}

function findProp<T>(name: string): T | undefined {
	for (const p of stubProps()) {
		if (typeof p[name] === 'function') return p[name] as T;
	}
	return undefined;
}

/**
 * Move the signed-in identity. `authStore.clear()` bumps `identityEpoch` only
 * once an identity has been ESTABLISHED and then changed — a `clear()` on a
 * store no session was loaded into establishes the baseline and MEASURES
 * NOTHING (#1370 learned this the hard way, and its own guard on the bump is
 * what caught it). So every flip here asserts the epoch actually moved.
 */
// The reactive backing for `auth.identityEpoch`, from the family helper. See
// its header for why a non-reactive double turns every "did this effect
// re-run?" assertion into "does this compile?".
bindReactiveEpoch(auth.__hook);
bindReactiveCounter(reorderState.ver);

function flipIdentity(): void {
	const before = auth.identityEpoch;
	auth.bumpEpoch();
	if (auth.identityEpoch === before) {
		throw new Error(
			'the identity epoch did not move — this test would pass against an unfenced page'
		);
	}
}

const COLLECTION = {
	id: 'c1',
	slug: 'tasks',
	name: 'Tasks',
	schema: JSON.stringify({ fields: [{ key: 'status', type: 'select', options: ['open', 'done'] }] }),
	settings: '{}',
	updated_at: '2026-01-01T00:00:00Z',
};

async function mountPage() {
	(globalThis as { __stubProps?: Props[] }).__stubProps = [];
	toasts.length = 0;
	upserts.length = 0;
	sseHandlers.length = 0;
	searchOpeners.length = 0;
	deferredBulk.length = 0;
	deferredUpdate.length = 0;
	collectionGets.length = 0;
	page.params = { username: 'dave', workspace: 'ws', collection: 'tasks' };
	page.url = new URL('http://localhost/dave/ws/tasks');
	const rendered = render(CollectionPage);
	// Let the load effect run and the collection metadata land, so the views
	// (and therefore the handler props) are rendered.
	const get = await waitFor(() => {
		if (collectionGets.length === 0) throw new Error('no collection fetch yet');
		return collectionGets[0];
	});
	get.resolve({ ...COLLECTION });
	await waitFor(() => {
		if (!findProp('onStatusChange')) throw new Error('views not rendered yet');
	});
	return rendered;
}

describe('unavailable workspace recovery (BUG-4334)', () => {
	afterEach(() => {
		cleanup();
		vi.restoreAllMocks();
	});

	it.each([
		{ username: 'river-pilot', workspace: 'harbor-notes' },
		{ username: 'meadow-owner', workspace: 'meadow-notes' },
	])('returns to the console from /$username/$workspace/tasks', async ({ username, workspace }) => {
		vi.spyOn(localIndex, 'accessRevokedFor').mockReturnValue(true);
		vi.spyOn(localIndex, 'getByCollection').mockReturnValue([]);
		collectionGets.length = 0;
		page.params = { username, workspace, collection: 'tasks' };
		page.url = new URL(`http://localhost/${username}/${workspace}/tasks`);
		render(CollectionPage);
		await waitFor(() => expect(collectionGets.length).toBeGreaterThan(0));
		collectionGets[0].resolve({ ...COLLECTION });

		expect(await screen.findByRole('heading', { name: "This workspace isn't available" })).toBeInTheDocument();
		expect(screen.getByText("It isn't available to you, or it no longer exists.")).toBeInTheDocument();
		expect(screen.getByRole('link', { name: 'Back to your workspaces' })).toHaveAttribute('href', '/');
	});
});

describe('the collection page stops a commit when the identity moves mid-flight', () => {
	it('PRECONDITION: the faked identity epoch is reactive', () => {
		// Without this the suite runs, passes, and measures nothing about
		// re-running — which is how the search-effect defect survived every
		// instrument on this page (BUG-3084 checkpoint 18).
		expect(
			// The MOCK's own getter and bump, not the module signal: the first
			// version of this helper read its own state and returned true with
			// both hooks disconnected, so every leg below passed against the
			// non-reactive double it exists to detect.
			isEpochReactive(
				() => auth.identityEpoch,
				() => auth.bumpEpoch()
			),
			'the mocked identityEpoch is not reactive: every "did this effect re-run?" assertion in ' +
				'this file is measuring whether the code compiles'
		).toBe(true);
	});

	beforeEach(() => {
		auth.resetEpoch();
	});
	afterEach(() => {
		cleanup();
		vi.useRealTimers();
		reorderConflict.on = false;
		reorderConflict.updates.length = 0;
		reorderConflict.lists = 0;
	});

	// ── A request issued on the previous identity's behalf (BUG-3238) ─────
	//
	// The lane-reorder conflict path reseeds with a collections.list AFTER the
	// failed update. A reorder whose update fails after the identity moved must
	// not send that request under whoever's cookie is current now.

	async function reorderIntoConflict(flip: boolean) {
		await mountPage();
		reorderConflict.on = true;
		reorderConflict.lists = 0;
		const onGroupReorder = findProp<(order: string[]) => Promise<void>>('onGroupReorder');
		expect(onGroupReorder, 'no board view rendered, so the reorder handler was never reached').toBeTruthy();
		const call = onGroupReorder!(['done', 'open']);
		const d = await waitFor(() => {
			if (reorderConflict.updates.length === 0) throw new Error('no schema update yet');
			return reorderConflict.updates[0]!;
		});
		if (flip) flipIdentity();
		d.reject(new Error('conflict'));
		await call;
		await tick();
	}

	it('CONTROL: a lane reorder that conflicts reseeds with a collections.list', async () => {
		await reorderIntoConflict(false);
		expect(reorderConflict.lists, 'the control issued no reseed, so the leg below would measure nothing').toBe(1);
	});

	it('a lane reorder that conflicts after an identity move issues no reseed request', async () => {
		await reorderIntoConflict(true);
		expect(reorderConflict.lists).toBe(0);
	});

	it('CONTROL: a status change commits when the identity holds', async () => {
		await mountPage();
		const onStatusChange = findProp<(i: unknown, v: string) => Promise<void>>('onStatusChange')!;
		const call = onStatusChange({ id: 'i1', slug: 'i1', fields: '{}' }, 'done').catch(() => {});
		const d = await waitFor(() => {
			if (deferredUpdate.length === 0) throw new Error('no update yet');
			return deferredUpdate[0];
		});
		d.resolve({ id: 'i1', slug: 'i1' });
		await call;
		await tick();
		expect(upserts, 'the control did not commit — the leg below would measure nothing').toHaveLength(1);
		expect(toasts.map((t) => t.message)).toContain('Moved to Done');
	});

	it('a status change resolving after an identity move commits nothing', async () => {
		await mountPage();
		const onStatusChange = findProp<(i: unknown, v: string) => Promise<void>>('onStatusChange')!;
		const call = onStatusChange({ id: 'i1', slug: 'i1', fields: '{}' }, 'done').catch(() => {});
		const d = await waitFor(() => {
			if (deferredUpdate.length === 0) throw new Error('no update yet');
			return deferredUpdate[0];
		});
		flipIdentity();
		d.resolve({ id: 'i1', slug: 'i1' });
		await call;
		await tick();
		expect(upserts, 'the previous session\'s row was written into the local index').toHaveLength(0);
		expect(toasts, 'the previous session\'s result was reported to the new user').toHaveLength(0);
	});

	// ── Timing class 2: a callback that ARRIVES after the change ──────────
	//
	// An SSE event is delivered when the server says so. `pageIdentityHeld()`
	// rather than an entry capture is the point: by the time the callback runs
	// the epoch has already moved, so a capture taken at its entry is the NEW
	// value and detects nothing.

	it('CONTROL: an SSE collection_updated refreshes the collection snapshot', async () => {
		await mountPage();
		const before = findPropsObject()!.collection as { name: string };
		expect(before.name).toBe('Tasks');
		// NOT awaited here: the callback cannot settle until the request below
		// is released, so awaiting it first deadlocks. The first version of this
		// suite did exactly that, and the identity LEG passed while the control
		// timed out — a leg that passes because nothing ran.
		const cb = sseHandlers[0]!({ type: 'collection_updated', collection_id: 'c1', collection: 'tasks' });
		const get = await waitFor(() => {
			if (collectionGets.length < 2) throw new Error('no refresh fetch yet');
			return collectionGets[1]!;
		});
		get.resolve({ ...COLLECTION, name: 'Renamed' });
		await cb;
		await waitFor(() => {
			expect((findPropsObject()!.collection as { name: string }).name).toBe('Renamed');
		});
	});

	it('an SSE refresh landing after an identity move does not commit', async () => {
		await mountPage();
		const call = sseHandlers[0]!({ type: 'collection_updated', collection_id: 'c1', collection: 'tasks' });
		const get = await waitFor(() => {
			if (collectionGets.length < 2) throw new Error('no refresh fetch yet');
			return collectionGets[1]!;
		});
		flipIdentity();
		get.resolve({ ...COLLECTION, name: 'Renamed' });
		await call;
		await tick();
		expect(
			(findPropsObject()!.collection as { name: string }).name,
			"the previous session's collection snapshot was written into the page"
		).toBe('Tasks');
	});

	it('an SSE event ARRIVING after an identity move is not acted on at all', () => {
		// The case `pageIdentityHeld()` exists for, and the one an entry capture
		// cannot see: the identity moved BEFORE the event was delivered, so a
		// capture taken at the callback's entry is already the new epoch and
		// every later comparison against it passes. Distinguished from the leg
		// above by WHEN the move happens — there, mid-fetch; here, before the
		// callback runs at all. Mutant M2 of this unit's matrix (deleting the
		// `pageIdentityHeld()` call) SURVIVED until this leg existed, because
		// the leg above was still caught by the entry capture further down.
		//
		// Observed at the REQUEST: the callback must not even ask.
		return (async () => {
			await mountPage();
			const before = collectionGets.length;
			flipIdentity();
			await sseHandlers[0]!({ type: 'collection_updated', collection_id: 'c1', collection: 'tasks' });
			expect(
				collectionGets.length,
				"the page fetched the previous session's collection after the identity had already moved"
			).toBe(before);
		})();
	});

	it('RECOVERS after a sign-in: the page re-loads and the subscriptions resume', () => {
		// THE REPAIR (BUG-3084). Without it the fence is a one-way
		// door: `identityEpochAtLoad` is re-stamped only by the page load, that
		// load is driven by a ROUTE-keyed effect, and `routes/+layout.svelte`
		// does not reload the tab on an anonymous -> signed-in transition. So
		// the page keeps a stale epoch and every `pageIdentityHeld()` is false
		// FOR EVER — the SSE and sync callbacks go inert and never come back.
		//
		// This drives the real sequence rather than the epoch alone: bump, THEN
		// notify, which is the order `notifyIdentityChange` uses and the reason
		// a load started from a listener re-stamps to the new value.
		return (async () => {
			await mountPage();

			// Sign in: the epoch moves and listeners run.
			flipIdentity();
			auth.notifyIdentityChange('');

			// The listener re-loads, which is what re-stamps the epoch.
			const reload = await waitFor(() => {
				if (collectionGets.length < 2) throw new Error('the identity change did not re-load the page');
				return collectionGets[1]!;
			});
			// And it CLEARED first: the previous user's collection is not still
			// on screen while the new one is being fetched. Asserted
			// at this point deliberately — after the listener ran, before the
			// reload resolves, which is the whole window in question.
			expect(
				findPropsObject()?.collection ?? null,
				"the previous user's collection stayed rendered for the length of the re-load"
			).toBeNull();
			reload.resolve({ ...COLLECTION });
			await tick();

			// And the subscription callback works again. Without the repair this
			// fetch never happens: `pageIdentityHeld()` is still comparing
			// against the pre-sign-in epoch and returns at the first line.
			const before = collectionGets.length;
			const cb = sseHandlers[0]!({ type: 'collection_updated', collection_id: 'c1', collection: 'tasks' });
			const refresh = await waitFor(() => {
				if (collectionGets.length <= before) {
					throw new Error('the SSE callback is still inert after the sign-in');
				}
				return collectionGets[collectionGets.length - 1]!;
			});
			refresh.resolve({ ...COLLECTION, name: 'Renamed' });
			await cb;
			await waitFor(() => {
				expect((findPropsObject()!.collection as { name: string }).name).toBe('Renamed');
			});
		})();
	});

	// ── Timing class 3: a commit that OUTLIVES the page ───────────────────
	//
	// The bulk Undo button is handed to the global toast store and the page may
	// be gone by the time it is clicked. This is the worst case on the surface:
	// B clicking A's Undo re-mutates A's items.

	it('CONTROL: the bulk Undo button re-runs the action when the identity holds', async () => {
		await mountPage();
		const archive = findProp<(items: unknown[]) => Promise<unknown>>('onArchiveColumn')!;
		const run = archive([{ id: 'i1', slug: 'i1', fields: '{}' }]).catch(() => {});
		(await waitForBulk(0)).resolve({ updated: [{ id: 'i1' }] });
		await run;
		await tick();
		const undo = toasts.find((t) => t.action)?.action;
		expect(undo, 'no Undo action was offered — the leg below would measure nothing').toBeDefined();
		undo!.onAction();
		await waitFor(() => expect(vi.mocked(api.items.bulk).mock.calls.length).toBe(2));
	});

	it('the bulk Undo button does nothing once the identity has moved', async () => {
		await mountPage();
		const archive = findProp<(items: unknown[]) => Promise<unknown>>('onArchiveColumn')!;
		const run = archive([{ id: 'i1', slug: 'i1', fields: '{}' }]).catch(() => {});
		(await waitForBulk(0)).resolve({ updated: [{ id: 'i1' }] });
		await run;
		await tick();
		const undo = toasts.find((t) => t.action)?.action;
		expect(undo).toBeDefined();
		const callsBefore = vi.mocked(api.items.bulk).mock.calls.length;
		flipIdentity();
		undo!.onAction();
		await tick();
		expect(
			vi.mocked(api.items.bulk).mock.calls.length,
			"the new user's click re-ran the previous user's bulk action"
		).toBe(callsBefore);
	});

	// ── Timing class 4: a DEFERRED timer ──────────────────────────────────
	//
	// The body runs 200ms after it was scheduled, so a check at the scheduling
	// site says nothing about who is signed in when it fires. Observed at the
	// REQUEST rather than at the page state it would write: the fence sits at
	// the top of the timer body, so the fetch itself must not happen.

	it('CONTROL: the debounced body search fires when the identity holds', async () => {
		await mountPage();
		searchOpeners[0]!();
		await tick();
		const onSearchChange = await waitFor(() => {
			const fn = findProp<(q: string) => void>('onSearchChange');
			if (!fn) throw new Error('filter bar not rendered yet');
			return fn;
		});
		// The fake clock goes in BEFORE the timer is scheduled. A `setTimeout`
		// armed while real timers are live is not on the fake clock, so
		// advancing it moves nothing — and the test then passes while measuring
		// the wrong thing (#1370 shipped that mistake once).
		vi.useFakeTimers();
		onSearchChange('body:foo');
		await vi.advanceTimersByTimeAsync(250);
		expect(vi.mocked(api.search).mock.calls.length).toBe(1);
	});

	// TASK-2864: the token reaches the body search as includeArchived, and
	// its absence sends none. Observed at api.search, the page's binding.
	it('the debounced body search sends includeArchived only for is:archived', async () => {
		await mountPage();
		searchOpeners[0]!();
		await tick();
		const onSearchChange = await waitFor(() => {
			const fn = findProp<(q: string) => void>('onSearchChange');
			if (!fn) throw new Error('filter bar not rendered yet');
			return fn;
		});
		vi.useFakeTimers();
		onSearchChange('is:archived body:foo');
		await vi.advanceTimersByTimeAsync(250);
		onSearchChange('body:bar');
		await vi.advanceTimersByTimeAsync(250);
		const calls = vi.mocked(api.search).mock.calls as unknown as Array<[string, { includeArchived?: boolean }]>;
		expect(calls.map(([q, f]) => [q, f.includeArchived])).toEqual([
			['foo', true],
			['bar', false],
		]);
	});

	it('typing a search re-reads the collection rows only when is:archived changes', async () => {
		const reads = vi.spyOn(localIndex, 'getByCollection');
		try {
			await mountPage();
			searchOpeners[0]!();
			await tick();
			const onSearchChange = await waitFor(() => {
				const fn = findProp<(q: string) => void>('onSearchChange');
				if (!fn) throw new Error('filter bar not rendered yet');
				return fn;
			});
			reads.mockClear();
			for (const q of ['f', 'fo', 'foo']) {
				onSearchChange(q);
				await tick();
			}
			expect(searchBarProps()?.searchQuery).toBe('foo');
			expect(reads).not.toHaveBeenCalled();
			onSearchChange('is:archived foo');
			await tick();
			expect(reads.mock.calls.at(-1)?.[2]).toEqual({ includeArchived: true });
		} finally {
			reads.mockRestore();
		}
	});

	it('the identity-change listener clears the previous session\'s search text', async () => {
		// DRIVEN, not asserted about (the refusal-vs-absence rule in the shared
		// core's header). The source guard proves `resetPerSessionState()`
		// contains the clear; only this proves the listener reaches it and the
		// page actually forgets what the previous user typed.
		//
		// It matters beyond tidiness: `searchQuery` is synced to the URL, so an
		// inherited query is the previous session's text sitting in the address
		// bar of whoever signs in next.
		await mountPage();
		searchOpeners[0]!();
		await tick();
		const onSearchChange = await waitFor(() => {
			const fn = findProp<(q: string) => void>('onSearchChange');
			if (!fn) throw new Error('filter bar not rendered yet');
			return fn;
		});
		onSearchChange('body:secret');
		await tick();
		expect(
			searchBarProps()?.searchQuery,
			'the query never reached the filter bar — this leg would measure nothing'
		).toBe('body:secret');

		// The query is in the ADDRESS too, which is the half the first version of
		// this leg could not see.
		page.url = new URL(`${page.url.origin}${page.url.pathname}?q=body%3Asecret`);
		expect(page.url.searchParams.get('q'), 'precondition: the query is in the URL').toBe('body:secret');

		flipIdentity();
		auth.notifyIdentityChange('u0');
		await tick();
		await tick();

		// Asserted on the ADDRESS, not on a goto COUNT. The count coupled this
		// leg to the page's own URL-sync effect, which the faithful `goto` mock
		// makes reactive — so it could pass or fail for reasons that have
		// nothing to do with the reset. What the fix owes is that `q` is gone.
		expect(
			page.url.searchParams.get('q'),
			"the previous session's query is still in the address bar"
		).toBeNull();

		// AND it must survive the reload completing. `loadUrlFilters()` runs on
		// the reload's success path and restores `q` from the URL — so a leg
		// that stops before the reload lands measures nothing about the defect.
		const reload = await waitFor(() => {
			if (collectionGets.length < 2) throw new Error('the identity change did not re-load');
			return collectionGets[collectionGets.length - 1]!;
		});
		reload.resolve({ id: 'c1', slug: 'tasks', name: 'Tasks', schema: '{}', settings: '{}' });
		await tick();
		await tick();

		expect(
			searchBarProps()?.searchQuery,
			"the reload restored the previous session's query from the URL after the reset cleared it"
		).toBe('');
	});

	it('the reload does not restore the query even when the address rewrite has not landed', async () => {
		// ISOLATES THE LATCH from the URL rewrite. Both mechanisms clear the
		// query, and in this harness `goto` resolves immediately, so the rewrite
		// always wins and the latch is never exercised — a mutant deleting it
		// SURVIVED the whole suite. In a browser the ordering is not guaranteed:
		// the rewrite races the page's own URL-sync effect, which is why the
		// deterministic mechanism exists at all.
		//
		// So this leg suppresses the rewrite and asserts the query still does
		// not come back. Without it, the latch is code no instrument can speak
		// for — which is the thing this whole unit exists to stop shipping.
		await mountPage();
		searchOpeners[0]!();
		await tick();
		const onSearchChange = await waitFor(() => {
			const fn = findProp<(q: string) => void>('onSearchChange');
			if (!fn) throw new Error('filter bar not rendered yet');
			return fn;
		});
		onSearchChange('body:secret');
		await tick();
		page.url = new URL(`${page.url.origin}${page.url.pathname}?q=body%3Asecret`);

		// The rewrite lands nowhere: `goto` records the call and leaves the URL
		// exactly as it is, which is the state a real navigation has not reached.
		vi.mocked(goto).mockImplementationOnce(async () => {});

		flipIdentity();
		auth.notifyIdentityChange('u0');
		await tick();
		await tick();

		expect(
			page.url.searchParams.get('q'),
			'precondition: this leg is about the case where the address still carries the query'
		).toBe('body:secret');

		const reload = await waitFor(() => {
			if (collectionGets.length < 2) throw new Error('the identity change did not re-load');
			return collectionGets[collectionGets.length - 1]!;
		});
		reload.resolve({ id: 'c1', slug: 'tasks', name: 'Tasks', schema: '{}', settings: '{}' });
		await tick();
		await tick();

		expect(
			searchBarProps()?.searchQuery,
			"the reload restored the previous session's query from an address the rewrite had not " +
				'reached yet — the case the latch exists for'
		).toBe('');
	});

	it("a query the NEW user navigates to is honoured, not swallowed by the latch", async () => {
		// The latch suppresses ONE value — the one belonging to the session that
		// ended — not "the next load". A bare flag was
		// consumed by whichever load ran next, including a navigation the new
		// user makes to a different `?q=` link, whose query was then discarded
		// although it was theirs.
		await mountPage();
		searchOpeners[0]!();
		await tick();
		const onSearchChange = await waitFor(() => {
			const fn = findProp<(q: string) => void>('onSearchChange');
			if (!fn) throw new Error('filter bar not rendered yet');
			return fn;
		});
		onSearchChange('body:secret');
		await tick();
		page.url = new URL(`${page.url.origin}${page.url.pathname}?q=body%3Asecret`);

		vi.mocked(goto).mockImplementationOnce(async () => {});
		flipIdentity();
		auth.notifyIdentityChange('u0');
		await tick();

		// The new user goes somewhere with a query of their own BEFORE the
		// identity reload lands.
		page.url = new URL(`${page.url.origin}${page.url.pathname}?q=body%3Amine`);

		const reload = await waitFor(() => {
			if (collectionGets.length < 2) throw new Error('the identity change did not re-load');
			return collectionGets[collectionGets.length - 1]!;
		});
		reload.resolve({ id: 'c1', slug: 'tasks', name: 'Tasks', schema: '{}', settings: '{}' });
		await tick();
		await tick();

		expect(
			searchBarProps()?.searchQuery,
			"the new user's own query was swallowed by a latch meant for the previous session's"
		).toBe('body:mine');
	});

	it('the debounced body search does not fire after an identity move', async () => {
		await mountPage();
		searchOpeners[0]!();
		await tick();
		const onSearchChange = await waitFor(() => {
			const fn = findProp<(q: string) => void>('onSearchChange');
			if (!fn) throw new Error('filter bar not rendered yet');
			return fn;
		});
		vi.useFakeTimers();
		onSearchChange('body:foo');
		// The effect that ARMS the timer runs on the next flush, and it is where
		// the epoch is captured. Flipping before that flush captures the NEW
		// epoch and the timer fires — which is what the first version of this
		// leg measured, and why it failed rather than passing vacuously.
		await vi.advanceTimersByTimeAsync(0);
		flipIdentity();
		await vi.advanceTimersByTimeAsync(250);
		expect(
			vi.mocked(api.search).mock.calls.length,
			"the previous session's query was sent under the new identity"
		).toBe(0);
	});
});

// BUG-3710: the search rank map is applied in `filteredItems` AFTER the active
// filters, so a map capped at 200 hid every match past the cap, including one
// the filters would keep (200 done items outranking the one open item a status
// filter asks for). Both search paths now hand the page every match. Observed
// at the page's bindings: the server walk at api.search, the local path at
// localSearch.search.
describe('the collection page searches every match, not the first 200 (BUG-3710)', () => {
	beforeEach(() => {
		auth.resetEpoch();
	});
	afterEach(() => {
		cleanup();
		vi.useRealTimers();
		vi.mocked(api.search).mockReset();
		vi.mocked(api.search).mockImplementation(async () => ({ results: [] }) as never);
	});

	async function searchBox() {
		await mountPage();
		searchOpeners[0]!();
		await tick();
		return waitFor(() => {
			const fn = findProp<(q: string) => void>('onSearchChange');
			if (!fn) throw new Error('filter bar not rendered yet');
			return fn;
		});
	}

	it('the body search walks every page of matches', async () => {
		const onSearchChange = await searchBox();
		const page = (from: number, n: number) => ({
			results: Array.from({ length: n }, (_, i) => ({ item: { id: `m${from + i}` } })),
			total: 201,
		});
		vi.mocked(api.search).mockReset();
		vi.mocked(api.search)
			.mockResolvedValueOnce(page(0, 200) as never)
			.mockResolvedValueOnce(page(200, 1) as never);
		vi.useFakeTimers();
		onSearchChange('body:foo');
		await vi.advanceTimersByTimeAsync(250);
		const calls = vi.mocked(api.search).mock.calls as unknown as Array<[string, { offset?: number; limit?: number }]>;
		expect(calls.map(([, f]) => [f.offset ?? 0, f.limit]), 'the walk stopped at the first page').toEqual([
			[0, 200],
			[200, 200],
		]);
	});

	it('control: a body search whose first page holds every match asks once', async () => {
		const onSearchChange = await searchBox();
		vi.mocked(api.search).mockReset();
		vi.mocked(api.search).mockResolvedValueOnce({ results: [{ item: { id: 'only' } }], total: 1 } as never);
		vi.useFakeTimers();
		onSearchChange('body:foo');
		await vi.advanceTimersByTimeAsync(250);
		expect(vi.mocked(api.search).mock.calls.length).toBe(1);
	});

	// BUG-3710: the 1000 cap stays, but never silently.
	const capPage = (from: number, n: number, total: number | undefined) => ({
		results: Array.from({ length: n }, (_, i) => ({ item: { id: `m${from + i}` } })),
		total,
	});
	const capNotice = () => document.querySelector('.search-cap-notice');

	it('a body search stopped by the 1000 cap says so', async () => {
		const onSearchChange = await searchBox();
		vi.mocked(api.search).mockReset();
		vi.mocked(api.search).mockImplementation((async (_q: string, f: { offset?: number }) =>
			capPage(f.offset ?? 0, 200, 1500)) as never);
		vi.useFakeTimers();
		onSearchChange('body:foo');
		await vi.advanceTimersByTimeAsync(250);
		expect(vi.mocked(api.search).mock.calls.length, 'the walk did not stop at the cap').toBe(5);
		expect(capNotice()?.textContent, 'a capped search showed no notice').toMatch(/Showing the first 1000 matches; refine your search/);
		// A new search that is not capped takes the notice down.
		vi.mocked(api.search).mockReset();
		vi.mocked(api.search).mockResolvedValueOnce(capPage(0, 1, 1) as never);
		onSearchChange('body:bar');
		await vi.advanceTimersByTimeAsync(250);
		expect(capNotice(), 'the notice outlived the capped search').toBeNull();
	});

	it('a capped body search followed by a local search drops the notice', async () => {
		const spy = vi.spyOn(localSearch, 'search');
		try {
			const onSearchChange = await searchBox();
			vi.mocked(api.search).mockReset();
			vi.mocked(api.search).mockImplementation((async (_q: string, f: { offset?: number }) =>
				capPage(f.offset ?? 0, 200, 1500)) as never);
			vi.useFakeTimers();
			onSearchChange('body:foo');
			await vi.advanceTimersByTimeAsync(250);
			expect(capNotice(), 'premise: the body search was capped').not.toBeNull();
			spy.mockClear();
			onSearchChange('foo');
			await vi.advanceTimersByTimeAsync(10);
			expect(spy, 'premise: the local path ran').toHaveBeenCalled();
			expect(capNotice(), 'the body search notice stayed on a local search').toBeNull();
		} finally {
			spy.mockRestore();
		}
	});

	it('a capped body search followed by a failed one drops the notice', async () => {
		const onSearchChange = await searchBox();
		vi.mocked(api.search).mockReset();
		vi.mocked(api.search).mockImplementation((async (_q: string, f: { offset?: number }) =>
			capPage(f.offset ?? 0, 200, 1500)) as never);
		vi.useFakeTimers();
		onSearchChange('body:foo');
		await vi.advanceTimersByTimeAsync(250);
		expect(capNotice(), 'premise: the body search was capped').not.toBeNull();
		vi.mocked(api.search).mockReset();
		vi.mocked(api.search).mockRejectedValueOnce(new Error('network') as never);
		onSearchChange('body:bar');
		await vi.advanceTimersByTimeAsync(250);
		expect(vi.mocked(api.search).mock.calls.length, 'premise: the failing search ran').toBe(1);
		expect(capNotice(), 'a failed search kept the previous notice').toBeNull();
	});

	it('control: exactly 1000 matches, all walked, shows no notice', async () => {
		const onSearchChange = await searchBox();
		vi.mocked(api.search).mockReset();
		vi.mocked(api.search).mockImplementation((async (_q: string, f: { offset?: number }) =>
			capPage(f.offset ?? 0, 200, 1000)) as never);
		vi.useFakeTimers();
		onSearchChange('body:foo');
		await vi.advanceTimersByTimeAsync(250);
		expect(vi.mocked(api.search).mock.calls.length).toBe(5);
		expect(capNotice(), 'every match was shown, yet the page said it was capped').toBeNull();
	});

	it('control: a short walk shows no notice', async () => {
		const onSearchChange = await searchBox();
		vi.mocked(api.search).mockReset();
		vi.mocked(api.search)
			.mockResolvedValueOnce(capPage(0, 200, 201) as never)
			.mockResolvedValueOnce(capPage(200, 1, 201) as never);
		vi.useFakeTimers();
		onSearchChange('body:foo');
		await vi.advanceTimersByTimeAsync(250);
		expect(vi.mocked(api.search).mock.calls.length).toBe(2);
		expect(capNotice()).toBeNull();
	});

	it('a walk overtaken by a newer run of the same search does not commit', async () => {
		const onSearchChange = await searchBox();
		let releaseOld!: (v: unknown) => void;
		vi.mocked(api.search).mockReset();
		vi.mocked(api.search)
			.mockImplementationOnce(() => new Promise((r) => (releaseOld = r)) as never)
			.mockResolvedValueOnce({ results: [{ item: { id: 'i1' } }], total: 1 } as never);
		vi.useFakeTimers();
		onSearchChange('body:foo');
		await vi.advanceTimersByTimeAsync(250); // the old walk is in flight
		onSearchChange('body:foo '); // same trimmed query: same snapshots
		await vi.advanceTimersByTimeAsync(250); // the new walk commits i1
		const shown = () =>
			((stubProps().find((p) => Array.isArray((p as Record<string, unknown>).items)) as Record<string, unknown> | undefined)
				?.items as Array<{ id: string }> | undefined)?.map((i) => i.id);
		expect(shown(), 'premise: the newer walk committed').toEqual(['i1']);
		releaseOld({ results: [], total: 0 });
		await vi.advanceTimersByTimeAsync(10);
		expect(shown(), 'the overtaken walk overwrote the newer result').toEqual(['i1']);
	});

	it('a walk overtaken by a newer run does not clear its results when its page fails', async () => {
		const onSearchChange = await searchBox();
		let failOld!: (e: unknown) => void;
		vi.mocked(api.search).mockReset();
		vi.mocked(api.search)
			.mockImplementationOnce(() => new Promise((_, r) => (failOld = r)) as never)
			.mockResolvedValueOnce({ results: [{ item: { id: 'i1' } }], total: 1 } as never);
		vi.useFakeTimers();
		onSearchChange('body:foo');
		await vi.advanceTimersByTimeAsync(250);
		onSearchChange('body:foo ');
		await vi.advanceTimersByTimeAsync(250);
		const shown = () =>
			((stubProps().find((p) => Array.isArray((p as Record<string, unknown>).items)) as Record<string, unknown> | undefined)
				?.items as Array<{ id: string }> | undefined)?.map((i) => i.id);
		expect(shown(), 'premise: the newer walk committed').toEqual(['i1']);
		failOld(new Error('network'));
		await vi.advanceTimersByTimeAsync(10);
		// A cleared rank map falls back to the substring scan, which "body:foo"
		// does not match on the row's title, so a clear shows up as no items.
		expect(shown(), 'the overtaken walk cleared the newer result').toEqual(['i1']);
	});

	it('the local search is not capped', async () => {
		const spy = vi.spyOn(localSearch, 'search');
		try {
			const onSearchChange = await searchBox();
			onSearchChange('foo');
			await tick();
			await waitFor(() => {
				if (!spy.mock.calls.length) throw new Error('local search not run yet');
			});
			for (const [, , opts] of spy.mock.calls as unknown as Array<[string, string, { limit?: number }]>) {
				expect(opts.limit, 'the local search was capped').toBe(Infinity);
			}
		} finally {
			spy.mockRestore();
		}
	});
});

// BUG-3699 / BUG-3700: the collection page's reorder settles to what the
// server stored. Observed at localIndex.upsert, the page's commit point.
describe('the collection page settles a reorder to what the server stored (BUG-3699, BUG-3700)', () => {
	const A = { ...ROW, id: 'a', slug: 'a', title: 'A', sort_order: 0, seq: 10 };
	const B = { ...ROW, id: 'b', slug: 'b', title: 'B', sort_order: 1, seq: 20 };
	beforeEach(() => {
		auth.resetEpoch();
		reorderState.rows = [A, B];
		reorderState.current = new Map([['a', { ...A }], ['b', { ...B }]]);
		upserts.length = 0;
	});
	afterEach(() => {
		cleanup();
		reorderState.rows = null;
		reorderState.live = false;
		reorderState.current = new Map();
		vi.mocked(api.items.reorder).mockReset();
		vi.mocked(api.items.reorder).mockImplementation(async () => []);
		vi.mocked(api.items.get).mockReset();
		vi.mocked(api.items.get).mockImplementation(async () => ({}) as never);
	});

	async function reorderHandler() {
		await mountPage();
		return waitFor(() => {
			const fn = findProp<(u: { slug: string; sort_order: number }[], moved?: string) => Promise<void>>('onReorder');
			if (!fn) throw new Error('no view rendered yet');
			return fn;
		});
	}
	const lastUpsertFor = (id: string) =>
		[...upserts].reverse().find((r) => (r as { id: string }).id === id) as Record<string, unknown> | undefined;

	it('a collaborator edit that lands during the reorder is kept (BUG-3699)', async () => {
		const onReorder = await reorderHandler();
		let land!: (v: unknown) => void;
		vi.mocked(api.items.reorder).mockImplementationOnce(() => new Promise((r) => (land = r)) as never);
		const pending = onReorder([{ slug: 'b', sort_order: 0 }, { slug: 'a', sort_order: 1 }], 'b');
		await waitFor(() => {
			if (!land) throw new Error('reorder not sent yet');
		});
		// A collaborator renames B at seq 21 while the reorder is in flight.
		reorderState.current.set('b', { ...B, title: 'B renamed', seq: 21 });
		let readBack!: (v: unknown) => void;
		vi.mocked(api.items.get).mockImplementationOnce(() => new Promise((r) => (readBack = r)) as never);
		land([{ id: 'b', seq: 22 }]);
		// The reorder now waits for its read-backs, so the settle is observed
		// before the held read answers.
		await waitFor(() => {
			if (!readBack) throw new Error('no read-back issued yet');
		});
		const settled = lastUpsertFor('b');
		expect(settled, 'premise: the reorder settled B').toBeTruthy();
		expect(settled!.title, 'the settle reverted the collaborator edit').toBe('B renamed');
		expect(settled!.seq, 'the settle stamped a row the server never held').toBeUndefined();
		// The read-back supplies the authoritative row at the reorder's seq.
		readBack({ ...B, title: 'B renamed', sort_order: settled!.sort_order, seq: 22 });
		await pending;
		expect(reorderState.current.get('b')?.seq, 'the read-back did not land').toBe(22);
		expect(reorderState.current.get('b')!.title).toBe('B renamed');
	});

	it('a settle does not replace a newer row that arrived first (BUG-3699)', async () => {
		const onReorder = await reorderHandler();
		let land!: (v: unknown) => void;
		vi.mocked(api.items.reorder).mockImplementationOnce(() => new Promise((r) => (land = r)) as never);
		vi.mocked(api.items.get).mockImplementation(() => new Promise(() => {}) as never); // reads never answer
		const pending = onReorder([{ slug: 'b', sort_order: 0 }, { slug: 'a', sort_order: 1 }], 'b');
		await waitFor(() => {
			if (!land) throw new Error('reorder not sent yet');
		});
		const newer = { ...B, title: 'B later', sort_order: 7, seq: 30 };
		reorderState.current.set('b', newer);
		land([{ id: 'b', seq: 22 }]);
		await pending;
		expect(reorderState.current.get('b'), 'the settle replaced a newer authoritative row').toEqual(newer);
	});

	it('two overlapping reorders: a delayed stale read-back loses to the newer one (BUG-3700)', async () => {
		const onReorder = await reorderHandler();
		// R1 is refused, and its read-back is held; R2 lands and reads back at once.
		vi.mocked(api.items.reorder)
			.mockRejectedValueOnce(new Error('403'))
			.mockResolvedValueOnce([{ id: 'b', seq: 22 }] as never);
		let staleRead!: (v: unknown) => void;
		vi.mocked(api.items.get)
			.mockImplementationOnce(() => new Promise((r) => (staleRead = r)) as never)
			.mockResolvedValueOnce({ ...B, sort_order: -1024, seq: 22 } as never);
		const r1 = onReorder([{ slug: 'b', sort_order: 0 }, { slug: 'a', sort_order: 1 }], 'b');
		await waitFor(() => {
			if (!staleRead) throw new Error('R1 read-back not issued yet');
		});
		await onReorder([{ slug: 'b', sort_order: 0 }, { slug: 'a', sort_order: 1 }], 'b');
		expect(reorderState.current.get('b')?.seq, 'R2 read-back not in').toBe(22);
		staleRead({ ...B, sort_order: 1, seq: 20 });
		await r1;
		expect(reorderState.current.get('b'), 'a stale read-back overwrote the newer row').toMatchObject({ seq: 22, sort_order: -1024 });
	});

	// The rework (BUG-3699 plan): bounded read-back retries,
	// then the last confirmed order and a stale scope; never an unconfirmed
	// order that looks settled.
	const staleCalls = () => vi.mocked(localIndex.markScopeStale).mock.calls;
	const unstampedFor = (id: string) =>
		upserts.filter((r) => (r as { id: string; seq?: number }).id === id && (r as { seq?: number }).seq === undefined);

	it('a landed write without a seq writes no settle; the read-back confirms it', async () => {
		const onReorder = await reorderHandler();
		vi.mocked(api.items.reorder).mockResolvedValueOnce([] as never); // no seq for b
		vi.mocked(api.items.get).mockResolvedValueOnce({ ...B, sort_order: -1024, seq: 22 } as never);
		await onReorder([{ slug: 'b', sort_order: 0 }, { slug: 'a', sort_order: 1 }], 'b');
		expect(unstampedFor('b'), 'only the optimistic write may be unstamped').toHaveLength(1);
		expect(reorderState.current.get('b')).toMatchObject({ seq: 22, sort_order: -1024 });
		expect(staleCalls()).toHaveLength(0);
	});

	it('a read-back that fails once is retried and converges', async () => {
		const onReorder = await reorderHandler();
		vi.mocked(api.items.reorder).mockResolvedValueOnce([{ id: 'b', seq: 22 }] as never);
		vi.mocked(api.items.get)
			.mockRejectedValueOnce(new Error('network'))
			.mockResolvedValueOnce({ ...B, sort_order: -1024, seq: 22 } as never);
		vi.useFakeTimers();
		try {
			const pending = onReorder([{ slug: 'b', sort_order: 0 }, { slug: 'a', sort_order: 1 }], 'b');
			await vi.advanceTimersByTimeAsync(5000);
			await pending;
		} finally {
			vi.useRealTimers();
		}
		expect(vi.mocked(api.items.get).mock.calls.length, 'the failed read was not retried').toBe(2);
		expect(reorderState.current.get('b')).toMatchObject({ seq: 22, sort_order: -1024 });
		expect(staleCalls(), 'a converged reorder marked the scope stale').toHaveLength(0);
	});

	it('a read-back that fails every retry restores the confirmed order and marks the scope stale', async () => {
		const onReorder = await reorderHandler();
		vi.mocked(api.items.reorder).mockResolvedValueOnce([{ id: 'b', seq: 22 }] as never);
		vi.mocked(api.items.get).mockRejectedValue(new Error('network'));
		vi.useFakeTimers();
		try {
			const pending = onReorder([{ slug: 'b', sort_order: 0 }, { slug: 'a', sort_order: 1 }], 'b');
			await vi.advanceTimersByTimeAsync(5000);
			await pending;
		} finally {
			vi.useRealTimers();
		}
		expect(vi.mocked(api.items.get).mock.calls.length, 'the retries are bounded').toBe(4);
		// Not the optimistic order: the card is back on its last stamped row.
		expect(reorderState.current.get('b'), 'an unconfirmed order looks settled').toMatchObject({ seq: B.seq, sort_order: B.sort_order });
		expect(staleCalls(), 'the scope was not marked stale').toEqual([['ws']]);
	});

	it('a read-back older than the landed write is retried, not taken as confirmation', async () => {
		const onReorder = await reorderHandler();
		vi.mocked(api.items.reorder).mockResolvedValueOnce([{ id: 'b', seq: 22 }] as never);
		vi.mocked(api.items.get)
			.mockResolvedValueOnce({ ...B, seq: 20 } as never) // a lagging read: before the write
			.mockResolvedValueOnce({ ...B, sort_order: -1024, seq: 22 } as never);
		vi.useFakeTimers();
		try {
			const pending = onReorder([{ slug: 'b', sort_order: 0 }, { slug: 'a', sort_order: 1 }], 'b');
			await vi.advanceTimersByTimeAsync(5000);
			await pending;
		} finally {
			vi.useRealTimers();
		}
		expect(vi.mocked(api.items.get).mock.calls.length, 'the stale read counted as confirmation').toBe(2);
		expect(reorderState.current.get('b')).toMatchObject({ seq: 22, sort_order: -1024 });
		expect(staleCalls()).toHaveLength(0);
	});

	it('an identity change during the retries stops them and commits nothing', async () => {
		const onReorder = await reorderHandler();
		vi.mocked(api.items.reorder).mockResolvedValueOnce([{ id: 'b', seq: 22 }] as never);
		vi.mocked(api.items.get).mockRejectedValue(new Error('network'));
		vi.useFakeTimers();
		try {
			const pending = onReorder([{ slug: 'b', sort_order: 0 }, { slug: 'a', sort_order: 1 }], 'b');
			await vi.advanceTimersByTimeAsync(10); // the first read has failed
			const before = upserts.length;
			const reads = vi.mocked(api.items.get).mock.calls.length;
			auth.bumpEpoch();
			await vi.advanceTimersByTimeAsync(5000);
			await pending;
			expect(vi.mocked(api.items.get).mock.calls.length, 'retried under a new identity').toBe(reads);
			expect(upserts.length, 'committed under a new identity').toBe(before);
		} finally {
			vi.useRealTimers();
		}
		expect(staleCalls()).toHaveLength(0);
	});

	it('a failed reorder does not restore over a later reorder that wrote the card', async () => {
		const onReorder = await reorderHandler();
		vi.mocked(api.items.reorder)
			.mockResolvedValueOnce([{ id: 'b', seq: 22 }] as never)
			.mockImplementationOnce(() => new Promise(() => {}) as never); // R2 never answers
		vi.mocked(api.items.get).mockRejectedValue(new Error('network'));
		vi.useFakeTimers();
		try {
			const r1 = onReorder([{ slug: 'b', sort_order: 0 }, { slug: 'a', sort_order: 1 }], 'b');
			await vi.advanceTimersByTimeAsync(10);
			// R2 writes B again while R1's read-backs are still failing (the
			// mocked lane is the stored order, so B to the front is a write).
			void onReorder([{ slug: 'b', sort_order: 0 }, { slug: 'a', sort_order: 1 }], 'b');
			await vi.advanceTimersByTimeAsync(10);
			const r2Row = reorderState.current.get('b');
			expect(r2Row?.seq, 'premise: R2 wrote B optimistically').toBeUndefined();
			await vi.advanceTimersByTimeAsync(5000);
			await r1;
			expect(reorderState.current.get('b'), "R1's restore replaced R2's write").toEqual(r2Row);
		} finally {
			vi.useRealTimers();
		}
	});

	it("an older reorder's late read-back does not replace a newer reorder's optimistic row", async () => {
		const onReorder = await reorderHandler();
		let r1Read!: (v: unknown) => void;
		vi.mocked(api.items.reorder)
			.mockRejectedValueOnce(new Error('403')) // R1 refused
			.mockImplementationOnce(() => new Promise(() => {}) as never); // R2 in flight
		vi.mocked(api.items.get).mockImplementationOnce(() => new Promise((r) => (r1Read = r)) as never);
		const r1 = onReorder([{ slug: 'b', sort_order: 0 }, { slug: 'a', sort_order: 1 }], 'b');
		await waitFor(() => {
			if (!r1Read) throw new Error('R1 read-back not issued');
		});
		void onReorder([{ slug: 'b', sort_order: 0 }, { slug: 'a', sort_order: 1 }], 'b');
		await waitFor(() => {
			if (vi.mocked(api.items.reorder).mock.calls.length < 2) throw new Error('R2 not sent');
		});
		const r2Row = reorderState.current.get('b');
		expect(r2Row?.seq, 'premise: R2 holds B optimistically').toBeUndefined();
		r1Read({ ...B, seq: 20 });
		await r1;
		expect(reorderState.current.get('b'), "R1's read-back replaced R2's row").toEqual(r2Row);
	});

	it('overlapping reorders that both fail restore the last CONFIRMED order, not the earlier optimistic one', async () => {
		reorderState.live = true;
		const onReorder = await reorderHandler();
		let landR1!: (v: unknown) => void;
		vi.mocked(api.items.reorder)
			.mockImplementationOnce(() => new Promise((r) => (landR1 = r)) as never)
			.mockResolvedValueOnce([{ id: 'b', seq: 23 }] as never);
		vi.mocked(api.items.get).mockRejectedValue(new Error('network'));
		vi.useFakeTimers();
		try {
			// R1 moves B to the front; R2 starts while R1 holds B optimistically,
			// so R2 finds R1's unstamped row as B's original.
			const r1 = onReorder([{ slug: 'b', sort_order: 0 }, { slug: 'a', sort_order: 1 }], 'b');
			await vi.advanceTimersByTimeAsync(10);
			expect(reorderState.current.get('b')?.seq, 'premise: R1 holds B optimistically').toBeUndefined();
			const r2 = onReorder([{ slug: 'a', sort_order: 0 }, { slug: 'b', sort_order: 1 }], 'b');
			await vi.advanceTimersByTimeAsync(10);
			landR1([{ id: 'b', seq: 22 }]);
			await vi.advanceTimersByTimeAsync(10000);
			await r1;
			await r2;
		} finally {
			vi.useRealTimers();
		}
		expect(reorderState.current.get('b'), 'an unconfirmed order was left looking settled').toMatchObject({ seq: B.seq, sort_order: B.sort_order });
		expect(staleCalls().length).toBeGreaterThan(0);
	});

	it('a drop repeating an in-flight reorder still writes, so it survives that reorder being refused', async () => {
		reorderState.live = true;
		const onReorder = await reorderHandler();
		let refuseR1!: (e: unknown) => void;
		const server = fakeServer();
		vi.mocked(api.items.reorder)
			.mockImplementationOnce(() => new Promise((_, rej) => (refuseR1 = rej)) as never)
			.mockImplementationOnce((async (_ws: string, w: Array<{ id: string; sort_order: number }>) => server.apply(w)) as never);
		vi.mocked(api.items.get).mockImplementation(async (_ws: string, id: string) => ({ ...server.rows.get(id) }) as never);
		const r1 = onReorder([{ slug: 'b', sort_order: 0 }, { slug: 'a', sort_order: 1 }], 'b');
		await waitFor(() => {
			if (!refuseR1) throw new Error('R1 not sent');
		});
		// The same order again, while R1's optimistic rows are what is on screen.
		const r2 = onReorder([{ slug: 'b', sort_order: 0 }, { slug: 'a', sort_order: 1 }], 'b');
		await waitFor(() => {
			if (vi.mocked(api.items.reorder).mock.calls.length < 2) throw new Error('the repeated drop wrote nothing');
		});
		const sent = vi.mocked(api.items.reorder).mock.calls[1][1] as Array<{ id: string }>;
		expect(sent.map((w) => w.id), 'the repeated drop did not write B').toContain('b');
		refuseR1(new Error('network'));
		await r1;
		await r2;
		expect(server.rows.get('b')!.sort_order, "premise: the repeated drop reached the server").not.toBe(B.sort_order);
		expectEveryCardOnServer(server);
	});

	// A fake server for the overlap cases: applies a landing reorder's writes
	// with fresh seqs and answers reads from what it holds.
	function fakeServer() {
		const rows = new Map<string, Record<string, unknown>>([['a', { ...A }], ['b', { ...B }]]);
		let seq = 20;
		return {
			rows,
			apply(writes: Array<{ id: string; sort_order: number }>) {
				return writes.map((w) => {
					seq += 1;
					rows.set(w.id, { ...rows.get(w.id)!, sort_order: w.sort_order, seq });
					return { id: w.id, seq };
				});
			},
		};
	}
	// Every card the server holds, as the page holds it: order and seq.
	function expectEveryCardOnServer(server: ReturnType<typeof fakeServer>) {
		for (const [id, want] of server.rows) {
			const local = reorderState.current.get(id)!;
			expect({ id, sort_order: local.sort_order, seq: local.seq }, `card ${id} did not end on the server order`).toEqual({
				id,
				sort_order: want.sort_order,
				seq: want.seq,
			});
		}
	}

	// Every completion order of two overlapping reorders that both write B,
	// each landing or refused, against a fake server: the card ends on the
	// order the server holds (#2150, the interleavings gap).
	for (const r1Lands of [true, false])
		for (const r2Lands of [true, false])
			for (const r1First of [true, false])
				it(`overlap: R1 ${r1Lands ? 'lands' : 'refused'}, R2 ${r2Lands ? 'lands' : 'refused'}, ${r1First ? 'R1' : 'R2'} answers first`, async () => {
					reorderState.live = true;
					const server = fakeServer();
					const answers: Array<() => void> = [];
					const reorderCall = (lands: boolean) => (_ws: string, writes: Array<{ id: string; sort_order: number }>) =>
						new Promise((resolve, reject) => {
							answers.push(() => (lands ? resolve(server.apply(writes)) : reject(new Error('refused'))));
						});
					const onReorder = await reorderHandler();
					vi.mocked(api.items.reorder)
						.mockImplementationOnce(reorderCall(r1Lands) as never)
						.mockImplementationOnce(reorderCall(r2Lands) as never);
					vi.mocked(api.items.get).mockImplementation(async (_ws: string, id: string) => ({ ...server.rows.get(id) }) as never);
					const r1 = onReorder([{ slug: 'b', sort_order: 0 }, { slug: 'a', sort_order: 1 }], 'b');
					await waitFor(() => {
						if (answers.length < 1) throw new Error('R1 not sent');
					});
					const r2 = onReorder([{ slug: 'a', sort_order: 0 }, { slug: 'b', sort_order: 1 }], 'b');
					await waitFor(() => {
						if (answers.length < 2) throw new Error('R2 not sent');
					});
					const [first, second] = r1First ? [answers[0], answers[1]] : [answers[1], answers[0]];
					first();
					await new Promise((r) => setTimeout(r, 0));
					second();
					await Promise.all([r1, r2]);
					expectEveryCardOnServer(server);
				});

	// Read-backs completing OUT OF ORDER (a blocking case): two landed
	// reorders on B, their read-backs answering newer-first and older-first.
	for (const newerFirst of [true, false])
		it(`overlap: both land, read-backs answer ${newerFirst ? 'newer' : 'older'} first`, async () => {
			reorderState.live = true;
			const server = fakeServer();
			const onReorder = await reorderHandler();
			vi.mocked(api.items.reorder)
				.mockImplementationOnce((async (_ws: string, w: Array<{ id: string; sort_order: number }>) => server.apply(w)) as never)
				.mockImplementationOnce((async (_ws: string, w: Array<{ id: string; sort_order: number }>) => server.apply(w)) as never);
			// Each read is answered by hand, with the server row as of the moment
			// it was ISSUED: a slow read of an older state.
			const reads: Array<{ id: string; row: Record<string, unknown>; answer: (v: unknown) => void }> = [];
			vi.mocked(api.items.get).mockImplementation(((_ws: string, id: string) =>
				new Promise((answer) => reads.push({ id, row: { ...server.rows.get(id) }, answer }))) as never);
			const r1 = onReorder([{ slug: 'b', sort_order: 0 }, { slug: 'a', sort_order: 1 }], 'b');
			await waitFor(() => {
				if (!reads.some((r) => r.id === 'b')) throw new Error('R1 read-back not issued');
			});
			const r2 = onReorder([{ slug: 'a', sort_order: 0 }, { slug: 'b', sort_order: 1 }], 'b');
			await waitFor(() => {
				if (reads.filter((r) => r.id === 'b').length < 2) throw new Error('R2 read-back not issued');
			});
			const [olderB, newerB] = reads.filter((r) => r.id === 'b');
			expect((newerB.row.seq as number) > (olderB.row.seq as number), 'premise: the reads saw different states').toBe(true);
			const afterR2 = reorderState.current.get('b')!.sort_order;
			const r2Wrote = (vi.mocked(api.items.reorder).mock.calls[1][1] as Array<{ id: string; sort_order: number }>).find((w) => w.id === 'b');
			expect(r2Wrote, 'premise: R2 wrote B').toBeTruthy();
			expect(afterR2, "premise: R2's order is the one on screen").toBe(r2Wrote!.sort_order);
			if (newerFirst) {
				newerB.answer(newerB.row);
				await new Promise((r) => setTimeout(r, 0));
				olderB.answer(olderB.row);
			} else {
				olderB.answer(olderB.row);
				await new Promise((r) => setTimeout(r, 0));
				// The older read must not have put R1's order back over R2's drop.
				expect(reorderState.current.get('b')!.sort_order, "an older read-back replaced the newer reorder's order").toBe(afterR2);
				newerB.answer(newerB.row);
			}
			for (const r of reads.filter((r) => r.id !== 'b')) r.answer(r.row);
			await Promise.all([r1, r2]);
			expectEveryCardOnServer(server);
		});

	it('a refused reorder reads each written card back from the server (BUG-3700)', async () => {
		const onReorder = await reorderHandler();
		vi.mocked(api.items.reorder).mockRejectedValueOnce(new Error('403'));
		const stored = { ...B, sort_order: 1, seq: 20, title: 'B' };
		vi.mocked(api.items.get).mockResolvedValue(stored as never);
		await onReorder([{ slug: 'b', sort_order: 0 }, { slug: 'a', sort_order: 1 }], 'b');
		await waitFor(() => {
			const r = lastUpsertFor('b');
			if (!r || r.seq !== 20 || r.sort_order !== 1) throw new Error('no read-back yet');
		});
		expect(vi.mocked(api.items.get).mock.calls.map((c) => c[1])).toContain('b');
	});
});
