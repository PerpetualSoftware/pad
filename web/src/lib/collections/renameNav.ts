// Cross-tab collection-rename re-navigation decision (BUG-2272).
//
// The collection route (`[collection]/+page.svelte`) subscribes to
// `collection_updated` SSE events. On a RENAME, the route's URL slug is now
// dead and must be re-targeted to the new slug. This helper is the pure
// decision at the heart of that handler — extracted here because the live
// handler lives inside a component `$effect` with no mount seam, so this is the
// only way to deterministically unit-test the two subtle behaviours it
// balances:
//
//   1. Reject a rename computed against a STALE collection snapshot from a
//      PREVIOUS route (the reused-slug X/B → Y/A window). `routeSlug`
//      (page.params.collection) flips synchronously on navigation, but the
//      loaded `collection` snapshot is refreshed asynchronously, so the
//      handler's stable-id gate can still pass for the previous collection —
//      firing a goto that hijacks the new navigation.
//
//   2. STILL apply a legitimate chained-rename CONTINUATION on the current
//      route during the goto→reload window (a live A→B commits, then B→C
//      arrives while `loadCollection(B)` is in flight so the snapshot is briefly
//      stale). Dropping it would strand the route on the dead intermediate slug.
//
// The distinguishing signal is `renameNav` — the synchronous tracker of the
// slug we most recently goto'd. It equals `routeSlug` ONLY in the continuation
// window (we just navigated there and the route caught up); it is reset to
// null / a different value on a real cross-collection navigation, so it never
// equals the reused slug in case 1.

export interface RenameNavInput {
	/** The event's OLD (routed-by) slug — `event.collection` on a `collection_updated`. */
	eventOldSlug: string;
	/** The event's NEW slug — `event.new_slug` (present only on a rename). */
	eventNewSlug: string;
	/**
	 * The loaded collection snapshot's slug. May be STALE — briefly the previous
	 * collection's slug during a cross-collection load, or the pre-rename slug
	 * during a same-collection goto→reload window.
	 */
	loadedCollectionSlug: string;
	/** The live route slug (`page.params.collection`). */
	routeSlug: string;
	/** The synchronous pending-rename tracker (the slug we last goto'd), or null. */
	renameNav: string | null;
}

/**
 * Decide the slug a collection-rename event should navigate the route to, or
 * `null` to skip (already there, superseded/duplicate replay, or a stale
 * foreign snapshot). The caller (the `+page.svelte` handler) sets
 * `renameNav = <result>` and `goto`s it when non-null.
 */
export function resolveRenameNavTarget(input: RenameNavInput): string | null {
	const { eventOldSlug, eventNewSlug, loadedCollectionSlug, routeSlug, renameNav } = input;

	// A pending-rename CONTINUATION on THIS route: we just goto'd `renameNav`,
	// the route caught up (`renameNav === routeSlug`), and this event renames the
	// slug we're now on. Admit it even though the loaded snapshot is briefly
	// stale. Never holds in the reused-slug X/B → Y/A case (renameNav is
	// reset / ≠ the new route slug on a real cross-collection navigation).
	const pendingContinuation = renameNav === routeSlug && eventOldSlug === routeSlug;

	// Reject a snapshot that belongs to the PREVIOUS collection (the reused-slug
	// hijack window) unless it's the continuation above.
	if (loadedCollectionSlug !== routeSlug && !pendingContinuation) return null;

	// Chained/replayed serialization: retarget from wherever we're actually
	// headed (`renameNav` if a rename is pending, else the live route slug), so a
	// burst A→B→C converges on the final slug and a stale/duplicate replay of an
	// already-applied rename is dropped.
	const believed = renameNav ?? routeSlug;
	if (eventOldSlug === believed && eventNewSlug !== believed) return eventNewSlug;
	return null;
}

// --- Sync-side rename reconciliation (BUG-2601) ---
//
// The SSE handler above is the PRIMARY rename recovery, but it only fires if
// the `collection_updated` event actually arrives. A client that missed it
// (replay-buffer gap, disconnect) is stranded: delta-sync reconciles ITEM
// changes only, `/changes` says nothing about collection renames — a
// rename-only gap even reports `caught_up` — and every slug-keyed fetch on
// the route 404s until a manual navigation. This helper is the pure decision
// for the sync-pass fallback: given the freshly fetched collections list,
// heal the route iff its slug is DEAD and the loaded collection's STABLE id
// maps to a live entry under a new slug.

export interface SyncRenameInput {
	/** The mounted collection snapshot's stable id (null → nothing loaded, skip). */
	collectionId: string | null;
	/**
	 * The mounted collection snapshot's slug. Must match `routeSlug` for a
	 * heal to fire — during an A→B navigation the snapshot briefly still
	 * belongs to A, and reconciling B's route against A's id would goto A,
	 * hijacking the navigation (the SSE helper's
	 * loadedCollectionSlug gate guards the same window).
	 */
	loadedCollectionSlug: string;
	/** The live route slug (`page.params.collection`). */
	routeSlug: string;
	/** The freshly fetched workspace collections (only id + slug are read). */
	collections: Array<{ id: string; slug: string }>;
	/** The synchronous pending-rename tracker (slug we last goto'd), or null. */
	renameNav: string | null;
	/**
	 * BUG-5060: the slug a heal of THIS collection was renamed FROM, when that
	 * heal adopted the renamed snapshot (so `loadedCollectionSlug` is already the
	 * new slug) and its navigation did not commit, leaving the route on the dead
	 * from-slug. Equal to `routeSlug`, it stands in for the snapshot check; any
	 * other value (or none) admits nothing. The caller records it per heal and
	 * passes it only while the snapshot is still that collection.
	 */
	renamedFromSlug?: string | null;
}

/**
 * A heal that adopted the renamed snapshot and did not commit (BUG-5060): the
 * collection it healed and the slug it left the route on. A heal site records
 * it when its navigation settles without committing, clears it when a heal
 * claims, and passes `from` as `renamedFromSlug` while the route and the
 * snapshot are still those.
 */
export interface RenameHealStrand {
	collectionId: string;
	from: string;
}

/**
 * Decide the slug a sync pass should heal the route to, or `null` to skip.
 *
 * Deliberately conservative — it only acts when every one of these holds:
 *
 *   - Something is loaded (`collectionId` non-null): a cold route with no
 *     snapshot has no stable id to reconcile by; nothing to do client-side.
 *   - The snapshot belongs to THIS route (`loadedCollectionSlug ===
 *     routeSlug`): mid-navigation the snapshot is briefly the previous
 *     collection's, and its id must not steer this route. The legitimate
 *     missed-SSE strand satisfies this — both slugs are the dead one.
 *     Or the route is the slug a heal of this collection was renamed from
 *     (`renamedFromSlug === routeSlug`): that heal adopted the renamed
 *     snapshot and did not commit (BUG-5060).
 *   - No rename goto is already in flight (`renameNav` null or caught up to
 *     the route): the SSE / reorder-404 paths own their own navigation, and
 *     dueling gotos must not race.
 *   - The route slug is ABSENT from the live list: a present slug is either
 *     our own collection (nothing to heal) or a REUSED slug now naming a
 *     different collection — ambiguous, and yanking the user off a live
 *     route is worse than leaving the SSE path to sort it out.
 *   - The stable id maps to a live entry with a different slug: a missing id
 *     means DELETED, not renamed — the not-found flows own that.
 */
export function resolveSyncRenameTarget(input: SyncRenameInput): string | null {
	const { collectionId, loadedCollectionSlug, routeSlug, collections, renameNav, renamedFromSlug } = input;
	if (!collectionId) return null;
	if (loadedCollectionSlug !== routeSlug && renamedFromSlug !== routeSlug) return null;
	if (renameNav !== null && renameNav !== routeSlug) return null;
	if (collections.some((c) => c.slug === routeSlug)) return null;
	const fresh = collections.find((c) => c.id === collectionId);
	if (!fresh || fresh.slug === routeSlug) return null;
	return fresh.slug;
}

// --- Page writes during an in-flight heal (BUG-4378) ---
//
// A rename heal is a navigation to the new slug. Until it commits, the route
// (and every URL the page builds from it) still names the DEAD slug, so a
// page-owned URL write made in that window (a filter or search change) would
// goto the dead slug and supersede the heal. The gate makes such a write wait:
// the heal's navigation is tracked, a write made while it is in flight is held
// (last write wins), and the held write runs once the heal settles, by any
// path: committed, cancelled (a beforeNavigate guard), failed or rejected.
// The write reads live state when it runs, so it lands on the new slug when
// the heal committed and on the unchanged route when it did not; either way
// the user's change is kept.

export interface RenameHealGate {
	/**
	 * Track a heal navigation to `slug`; returns `nav` unchanged. A newer track
	 * replaces the older one: only the latest heal releases the held write.
	 */
	track(slug: string, nav: Promise<boolean>): Promise<boolean>;
	/**
	 * Hold `run` while a heal is in flight: true when held (the caller returns),
	 * false to run now. `run` receives the slug the heal committed to, or null
	 * when it did not commit.
	 */
	hold(run: (committed: string | null) => void): boolean;
	/** Forget the tracked heal and the held write without running it. */
	reset(): void;
}

export function createRenameHealGate(): RenameHealGate {
	let inFlight: { slug: string } | null = null;
	let held: ((committed: string | null) => void) | null = null;
	return {
		track(slug, nav) {
			const mark = { slug };
			inFlight = mark;
			const release = (ok: boolean) => {
				if (inFlight !== mark) return;
				inFlight = null;
				const run = held;
				held = null;
				try {
					run?.(ok ? slug : null);
				} catch (e) {
					// The heal's outcome stands; a failing write must not turn it into a rejection.
					console.error('[renameNav] held write failed', e);
				}
			};
			return nav.then(
				(ok) => {
					release(ok);
					return ok;
				},
				(e) => {
					release(false);
					throw e;
				}
			);
		},
		hold(run) {
			if (!inFlight) return false;
			held = run;
			return true;
		},
		reset() {
			inFlight = null;
			held = null;
		},
	};
}
