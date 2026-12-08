import { describe, it, expect, vi } from 'vitest';
import {
	createRenameHealGate,
	resolveRenameNavTarget,
	resolveSyncRenameTarget,
	type RenameNavInput,
	type SyncRenameInput,
} from './renameNav';

// Convenience builder — every field is named so each scenario reads as the
// concrete route/snapshot/tracker state at the moment the SSE event arrives.
function input(over: Partial<RenameNavInput>): RenameNavInput {
	return {
		eventOldSlug: 'a',
		eventNewSlug: 'b',
		loadedCollectionSlug: 'a',
		routeSlug: 'a',
		renameNav: null,
		...over,
	};
}

describe('resolveRenameNavTarget', () => {
	it('applies a normal single rename in steady state (snapshot matches route)', () => {
		// Viewing collection X at slug A; a remote A→B rename arrives.
		expect(
			resolveRenameNavTarget(
				input({ eventOldSlug: 'a', eventNewSlug: 'b', loadedCollectionSlug: 'a', routeSlug: 'a', renameNav: null }),
			),
		).toBe('b');
	});

	it('converges a synchronous chained burst A→B→C (pre-goto-commit) on the final slug', () => {
		// Both events fire before any goto commits: routeSlug + snapshot stay at A.
		const afterAB = resolveRenameNavTarget(
			input({ eventOldSlug: 'a', eventNewSlug: 'b', loadedCollectionSlug: 'a', routeSlug: 'a', renameNav: null }),
		);
		expect(afterAB).toBe('b'); // handler sets renameNav = 'b'
		const afterBC = resolveRenameNavTarget(
			input({ eventOldSlug: 'b', eventNewSlug: 'c', loadedCollectionSlug: 'a', routeSlug: 'a', renameNav: 'b' }),
		);
		expect(afterBC).toBe('c');
	});

	it('REGRESSION: applies a chained B→C during the goto→reload window (stale snapshot, continuation)', () => {
		// A→B has committed: routeSlug = B and renameNav = B, but loadCollection(B)
		// is still in flight so the loaded snapshot is briefly the pre-rename slug A.
		// A live B→C must still retarget to C rather than strand on dead slug B.
		expect(
			resolveRenameNavTarget(
				input({ eventOldSlug: 'b', eventNewSlug: 'c', loadedCollectionSlug: 'a', routeSlug: 'b', renameNav: 'b' }),
			),
		).toBe('c');
	});

	it('rejects a stale FOREIGN snapshot in the reused-slug X/B → Y/A window (renameNav reset)', () => {
		// X renamed A→B settled; user navigates X/B → Y/A (Y reused the freed slug
		// A). renameNav is reset to null on the cross-collection nav. A replayed X
		// A→B event arrives while `collection` is still stale X (its current slug
		// is B). It must NOT hijack the Y navigation.
		expect(
			resolveRenameNavTarget(
				input({ eventOldSlug: 'a', eventNewSlug: 'b', loadedCollectionSlug: 'b', routeSlug: 'a', renameNav: null }),
			),
		).toBeNull();
	});

	it('rejects the reused-slug hijack even before renameNav is reset (renameNav still B)', () => {
		// Timing sub-window: collSlug already flipped to A (Y route) but the effect
		// has not yet reset renameNav from B. pendingContinuation needs
		// renameNav === routeSlug (B === A → false), so it stays rejected.
		expect(
			resolveRenameNavTarget(
				input({ eventOldSlug: 'a', eventNewSlug: 'b', loadedCollectionSlug: 'b', routeSlug: 'a', renameNav: 'b' }),
			),
		).toBeNull();
	});

	it('drops a duplicate/superseded replay of an already-applied rename (fresh snapshot at B)', () => {
		// Settled at B; a duplicate A→B replay arrives. believed = B, eventOldSlug
		// = A ≠ believed → no redundant goto.
		expect(
			resolveRenameNavTarget(
				input({ eventOldSlug: 'a', eventNewSlug: 'b', loadedCollectionSlug: 'b', routeSlug: 'b', renameNav: 'b' }),
			),
		).toBeNull();
	});

	it('skips a no-op where the new slug already equals the believed slug', () => {
		expect(
			resolveRenameNavTarget(
				input({ eventOldSlug: 'a', eventNewSlug: 'a', loadedCollectionSlug: 'a', routeSlug: 'a', renameNav: null }),
			),
		).toBeNull();
	});

	it('does not treat a same-slug snapshot match as a continuation shortcut for a foreign old-slug', () => {
		// Snapshot matches route (fresh, at A), renameNav null: only an event whose
		// OLD slug is the current slug A applies. An event routed by some other old
		// slug is dropped.
		expect(
			resolveRenameNavTarget(
				input({ eventOldSlug: 'z', eventNewSlug: 'q', loadedCollectionSlug: 'a', routeSlug: 'a', renameNav: null }),
			),
		).toBeNull();
	});
});

// --- Sync-side reconciliation (BUG-2601) ---

function syncInput(over: Partial<SyncRenameInput>): SyncRenameInput {
	return {
		collectionId: 'id-1',
		loadedCollectionSlug: 'old',
		routeSlug: 'old',
		collections: [{ id: 'id-1', slug: 'new' }],
		renameNav: null,
		...over,
	};
}

describe('resolveSyncRenameTarget', () => {
	it('heals a dead route slug whose stable id lives under a new slug (the missed-SSE strand)', () => {
		expect(resolveSyncRenameTarget(syncInput({}))).toBe('new');
	});

	it('does nothing when the route slug is still live (no rename happened)', () => {
		expect(
			resolveSyncRenameTarget(
				syncInput({ collections: [{ id: 'id-1', slug: 'old' }] }),
			),
		).toBeNull();
	});

	it('skips a REUSED slug — the route slug is live but names a different collection', () => {
		// Ambiguous: our collection renamed away AND another took the slug.
		// Yanking the user off a live route is worse; the SSE path owns it.
		expect(
			resolveSyncRenameTarget(
				syncInput({
					collections: [
						{ id: 'id-2', slug: 'old' },
						{ id: 'id-1', slug: 'new' },
					],
				}),
			),
		).toBeNull();
	});

	it('skips a DELETED collection — dead slug, id absent from the list', () => {
		expect(
			resolveSyncRenameTarget(syncInput({ collections: [{ id: 'id-9', slug: 'other' }] })),
		).toBeNull();
	});

	it('skips a mid-navigation foreign snapshot — loaded slug belongs to the PREVIOUS route', () => {
		// Navigating A→B while A's snapshot is still loaded: B's route must
		// not be steered by A's id, even when B's slug is dead.
		expect(
			resolveSyncRenameTarget(
				syncInput({
					loadedCollectionSlug: 'a',
					routeSlug: 'b-dead',
					collections: [{ id: 'id-1', slug: 'a' }],
				}),
			),
		).toBeNull();
	});

	it('skips when nothing is loaded (no stable id to reconcile by)', () => {
		expect(resolveSyncRenameTarget(syncInput({ collectionId: null }))).toBeNull();
	});

	it('skips while a rename goto to a DIFFERENT slug is in flight (no dueling navigations)', () => {
		expect(resolveSyncRenameTarget(syncInput({ renameNav: 'elsewhere' }))).toBeNull();
	});

	it('still heals in the continuation window (renameNav caught up to the route)', () => {
		// We goto'd `old` earlier (renameNav === routeSlug), then a rename we
		// never saw moved it again — same admit rule as the SSE helper's
		// continuation case.
		expect(resolveSyncRenameTarget(syncInput({ renameNav: 'old' }))).toBe('new');
	});

	it('empty collections list: treated as dead-slug + missing id → skip (not a heal)', () => {
		// A failed/empty list must never navigate anywhere.
		expect(resolveSyncRenameTarget(syncInput({ collections: [] }))).toBeNull();
	});

	// BUG-5060: a heal that adopted the renamed snapshot (slug = new) and then did
	// not commit leaves the route on the dead from-slug. The caller records the
	// slug that heal was renamed FROM and passes it while the route is still there.
	it('heals a route left on the from-slug after a heal adopted the renamed snapshot and did not commit', () => {
		expect(
			resolveSyncRenameTarget(syncInput({ loadedCollectionSlug: 'new', routeSlug: 'old', renamedFromSlug: 'old' })),
		).toBe('new');
	});

	it('PIN: without the from-slug the same strand is skipped (the slug check is not loosened)', () => {
		expect(resolveSyncRenameTarget(syncInput({ loadedCollectionSlug: 'new', routeSlug: 'old' }))).toBeNull();
		expect(
			resolveSyncRenameTarget(syncInput({ loadedCollectionSlug: 'new', routeSlug: 'old', renamedFromSlug: null })),
		).toBeNull();
	});

	it('PIN: a from-slug that is not the route admits nothing (a navigation to another dead slug is not bounced back)', () => {
		expect(
			resolveSyncRenameTarget(
				syncInput({ loadedCollectionSlug: 'new', routeSlug: 'other-dead', renamedFromSlug: 'old' }),
			),
		).toBeNull();
	});

	it('PIN: the from-slug relaxes only the snapshot check; every other skip still holds', () => {
		const stranded = { loadedCollectionSlug: 'new', routeSlug: 'old', renamedFromSlug: 'old' };
		// Reused slug: the route slug is live again under another collection.
		expect(
			resolveSyncRenameTarget(
				syncInput({ ...stranded, collections: [{ id: 'id-2', slug: 'old' }, { id: 'id-1', slug: 'new' }] }),
			),
		).toBeNull();
		// Deleted: the id is gone.
		expect(resolveSyncRenameTarget(syncInput({ ...stranded, collections: [{ id: 'id-9', slug: 'x' }] }))).toBeNull();
		// A rename goto to another slug is in flight.
		expect(resolveSyncRenameTarget(syncInput({ ...stranded, renameNav: 'elsewhere' }))).toBeNull();
		// Nothing loaded.
		expect(resolveSyncRenameTarget(syncInput({ ...stranded, collectionId: null }))).toBeNull();
	});
});

describe('createRenameHealGate (BUG-4378)', () => {
	function deferred<T>() {
		let resolve!: (v: T) => void;
		let reject!: (e: unknown) => void;
		const promise = new Promise<T>((res, rej) => {
			resolve = res;
			reject = rej;
		});
		return { promise, resolve, reject };
	}

	it('holds nothing while no heal is in flight', () => {
		expect(createRenameHealGate().hold(() => {})).toBe(false);
	});

	it('holds a write during a heal and runs the LAST one once, with the slug the heal committed to', async () => {
		const gate = createRenameHealGate();
		const nav = deferred<boolean>();
		const tracked = gate.track('jobs', nav.promise);
		const first = vi.fn();
		const last = vi.fn();
		expect(gate.hold(first)).toBe(true);
		expect(gate.hold(last)).toBe(true);
		nav.resolve(true);
		await expect(tracked).resolves.toBe(true);
		expect(first).not.toHaveBeenCalled();
		expect(last).toHaveBeenCalledOnce();
		expect(last).toHaveBeenCalledWith('jobs');
		expect(gate.hold(() => {}), 'released after the heal settled').toBe(false);
	});

	it('a heal that did not commit (a guard cancelled it) still releases the write, with null', async () => {
		const gate = createRenameHealGate();
		const nav = deferred<boolean>();
		void gate.track('jobs', nav.promise);
		const run = vi.fn();
		gate.hold(run);
		nav.resolve(false);
		await Promise.resolve();
		await Promise.resolve();
		expect(run).toHaveBeenCalledWith(null);
	});

	it('a rejected heal releases the write too, and the rejection passes through', async () => {
		const gate = createRenameHealGate();
		const nav = deferred<boolean>();
		const tracked = gate.track('jobs', nav.promise);
		const run = vi.fn();
		gate.hold(run);
		nav.reject(new Error('boom'));
		await expect(tracked).rejects.toThrow('boom');
		expect(run).toHaveBeenCalledWith(null);
	});

	it('only the latest heal releases: an older one settling leaves the write held', async () => {
		const gate = createRenameHealGate();
		const older = deferred<boolean>();
		const newer = deferred<boolean>();
		const olderTracked = gate.track('b', older.promise);
		const newerTracked = gate.track('c', newer.promise);
		const run = vi.fn();
		gate.hold(run);
		older.resolve(false);
		await olderTracked;
		expect(run).not.toHaveBeenCalled();
		newer.resolve(true);
		await newerTracked;
		expect(run).toHaveBeenCalledWith('c');
	});

	it('a throwing write does not turn the heal outcome into a rejection', async () => {
		const gate = createRenameHealGate();
		const nav = deferred<boolean>();
		const tracked = gate.track('jobs', nav.promise);
		const err = vi.spyOn(console, 'error').mockImplementation(() => {});
		gate.hold(() => {
			throw new Error('write');
		});
		nav.resolve(true);
		await expect(tracked).resolves.toBe(true);
		expect(err).toHaveBeenCalled();
		err.mockRestore();
	});

	it('reset forgets the heal and drops the held write', async () => {
		const gate = createRenameHealGate();
		const nav = deferred<boolean>();
		const tracked = gate.track('jobs', nav.promise);
		const run = vi.fn();
		gate.hold(run);
		gate.reset();
		expect(gate.hold(() => {})).toBe(false);
		nav.resolve(true);
		await tracked;
		expect(run).not.toHaveBeenCalled();
	});
});
