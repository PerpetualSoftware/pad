import { api } from '#lib/api/client.ts';
import type { Workspace, WorkspaceMembership } from '#lib/types/index.ts';
import * as perms from '#lib/utils/permissions.ts';
import { createKeyedSingleFlight } from './singleFlight';
// Identity, for the membership answer cache below. `auth.svelte.ts` does not
// import this module, so this direction adds no cycle.
import { authStore } from './auth.svelte';
import { localIndex } from './localIndex.svelte';
import {
	beginMembership,
	finishMembership,
	onSupportViewSignal,
	pendingMembership,
	type MembershipAnswer,
} from './workspacePersistence';
import { untrack } from 'svelte';

let workspaces = $state<Workspace[]>([]);
let current = $state<Workspace | null>(null);
let currentMembership = $state<WorkspaceMembership | null>(null);
// Whether `currentMembership` is an ANSWER or merely NOT YET FETCHED (BUG-2978).
// It is null in both cases, which makes the two indistinguishable to consumers —
// and they are opposites: one is "wait", the other is "no access".
//
// False from the moment a call that will replace membership begins — which
// includes resolving the workspace itself, and the part of a create that
// follows a successful API call — until that call settles: a fetched
// membership, a 403, or a workspace that did not resolve.
//
// EXCEPT for a workspace this session has already answered once, where it
// stays true across the replacing call and the previous answer keeps being
// served while the refetch runs (TASK-2988, `answeredMembership` below).
// Dropping to "unknown" during a repeat resolution unmounted permission-gated
// blocks that read the store directly, taking the state of any dialog inside
// one with it. A repeat is not constant — `recoverIfMissing` is CALLED on every
// sync result but only re-resolves when `current` is null or names a different
// workspace, and a create makes the latter true while a route stays mounted —
// but it needs no misuse to happen, and the consumer cannot defend itself
// because "unknown" and "denied" look identical from outside.
//
// A create that THROWS is outside all of that. It changes no state at all,
// because a failed create says nothing about the workspace you are still
// looking at; whatever this flag was before such a create, it still is.
let membershipKnown = $state(false);
let loading = $state(false);

// Monotonic sequence guarding async /me responses against navigation races.
// A /me response is only applied if its captured token still matches at
// resolution time, which prevents a slow /me for workspace A from clobbering a
// freshly-set membership for workspace B.
//
// Every `setCurrent` claims the token on entry. `create` OBSERVES it on entry
// and claims only once the workspace exists, so a create that fails or loses a
// selection race increments nothing — see the comment in `create` for the three
// orderings that shapes.
let membershipSeq = 0;
let membershipRefreshSeq = 0;
// The newest question whose answer was published. An older answer that arrives
// after it is stale. One that arrives while the newer question is still open is
// published, because the newer one may error and then nothing else would.
let settledRefreshSeq = 0;

// The last membership ANSWER settled, per user and workspace slug — for the
// life of the PAGE, which outlives a sign-out, so the same user returning after
// a logout can be served an answer from before it
// (TASK-2988). Populated only by `settleMembership`, which is also the only
// writer of `membershipKnown = true` — one function so a future settle site
// cannot record the state without the answer, or the answer without the state.
//
// Read on entry to `setCurrent` to answer a REPEAT resolution of a workspace
// already seen, instead of dropping to "unknown" for the length of the
// refetch. Keyed by the slug being SET (and by user, below), so it can only ever
// serve the grants of that workspace — never the previous one, which is what the
// entry clear exists to prevent.
//
// KEYED BY USER AS WELL AS SLUG, and that is a correctness requirement rather
// than tidiness: logout is an SPA navigation (`authStore.clear()` +
// `goto('/login')`), so this map outlives a sign-out. Keyed by slug alone, the
// NEXT user to resolve the same workspace would be served the PREVIOUS user's
// grants until their own `/me` settled — a cross-account grant leak in the UI.
// Keying on identity makes the CACHE's invalidation
// structural: a different user simply has no entry, so no logout path has to
// remember to clear anything. It does not fence the store's other state —
// `current`, `workspaces` and a `currentMembership` already published are not
// identity-scoped. That used to mean a clean account change with no settle in
// flight left the previous user's live permission state on screen;
// BUG-2991 closed it the same structural way, with the
// `authStore.onIdentityChange` subscription at the foot of this file, so the
// drop happens whether or not anything is racing.
//
// The identity is captured when the CALL starts and carried to its settle, and
// `settleIfCurrent` discards a settle whose captured id no longer matches the
// signed-in one. Taking it at settle time instead would let a `/me` issued as
// one user land under the next user's key — the root layout renders after an
// auth failure, so an empty id is reachable and is not merely a cache miss.
//
// Not a $state: it is never rendered and only ever read here, so tracking it
// would add invalidations with nothing to invalidate.
//
// A cached DENIAL is served too, deliberately — denied is an answer, and a
// denied workspace flickering to "unknown" is the same defect wearing the
// opposite sign. Inherited from the settle sites: a transient /me or
// workspace-resolution failure is recorded as a denial, exactly as those sites
// already treat it as an answer. A serve is normally corrected by the same
// call's settle, but not always and not on a bound: a failed workspace GET
// settles a denial without reaching `/me`, a superseded call returns without
// settling at all (the newer call settles instead), and a request that never
// answers leaves the served value standing indefinitely. A denial that was
// really a failed read is recorded in `failedMembershipReads`, and the
// workspace layout reads it again when the connection recovers. The server
// stays the enforcement boundary throughout; what is at stake here is only what
// the UI shows.
const answeredMembership = new Map<string, WorkspaceMembership | null>();

// Which of those answers are a failed read rather than the server's word, by
// the same key. Written only where `settleIfCurrent` publishes, so serving an
// old answer again or discarding a superseded one leaves it alone. Not a
// $state: it is read when the connection recovers, never rendered.
const failedMembershipReads = new Set<string>();

/**
 * The signed-in user's id, read WITHOUT establishing a reactive dependency.
 *
 * `setCurrent` reads this synchronously before its first await, and not every
 * caller is inside `untrack` — the settings page calls `load(wsSlug)` straight
 * from an `$effect`. A tracked read there would make that effect re-run on any
 * session change, which is a dependency the caller never asked for and cannot
 * see.
 */
function currentUserId(): string {
	return untrack(() => authStore.userId);
}

/** Cache key for `slug` under `userId`. See `answeredMembership`. */
function membershipKey(userId: string, slug: string): string {
	// A newline separator, which appears in neither a user id (uuid) nor a
	// workspace slug (kebab-case), so no id/slug pair can collide with
	// another by concatenation.
	return `${userId}\n${slug}`;
}

/**
 * Settle membership for `userId`'s view of `slug`: publish the answer and
 * remember it. Every path that turns `membershipKnown` true goes through here.
 *
 * Reached through `settleIfCurrent` rather than called directly, so the two
 * fences a settle needs cannot be forgotten at a call site.
 */
function settleMembership(userId: string, slug: string, m: WorkspaceMembership | null) {
	currentMembership = m;
	membershipKnown = true;
	answeredMembership.set(membershipKey(userId, slug), m);
}

function errorCode(err: unknown): unknown {
	return (err as { code?: unknown } | undefined)?.code;
}

/** The server answered, and the answer was no access. */
function isRefusal(err: unknown): boolean {
	const code = errorCode(err);
	return code === 'not_found' || code === 'forbidden' || code === 'permission_denied';
}

/** Support access does not cover the request. Asking again gets the same answer. */
function isSupportRefusal(err: unknown): boolean {
	const code = errorCode(err);
	return code === 'support_access_not_available' || code === 'support_access_read_only';
}

/**
 * What a /me result says about saving this workspace in the browser. Only an
 * answer about access changes it: a request that errored on the way says
 * nothing, and dropping writes for it would leave a gap in the saved copy.
 */
function persistenceAnswer(
	userId: string,
	slug: string,
	m: WorkspaceMembership | null,
	err?: unknown,
): MembershipAnswer {
	if (localIndex.isUnreachable(slug, userId)) return 'private';
	if (m) return m.support_view ? 'private' : 'member';
	return isRefusal(err) ? 'private' : 'unknown';
}

/**
 * Settle only if this call is still the one that speaks for the store.
 *
 * TWO fences, for two different races. `seq` is the navigation fence: a slow
 * `/me` for workspace A must not clobber a membership freshly set for B.
 * `userId` is the identity fence: logout is an SPA navigation, so a `/me`
 * issued as one user can settle after another has signed in — and without this
 * it would both publish that answer and record it under the NEW user's cache
 * key. Neither fence subsumes the other: a sign-in does not
 * advance `membershipSeq`, and a navigation does not change the user.
 *
 * The two fences DISPOSE of a rejected settle differently, and that asymmetry
 * is the point. A superseded call returns silently, because a newer call is
 * already speaking and its state is the right state. An identity mismatch
 * instead CLEARS to unknown: if the answer we were about to publish belongs to
 * a user who is no longer signed in, then so does whatever is published right
 * now — including an answer replayed from the cache a moment ago, which is how
 * a stale owner read would otherwise survive a sign-out.
 * Unknown is the fail-safe reading, since the helpers treat it as no access.
 *
 * It also drops `current`, which is what makes the clear SELF-HEALING rather
 * than terminal. `recoverIfMissing` re-resolves on a null
 * `current` and runs on every sync result, so the new user gets a real answer
 * at the next one; leaving `current` in place would have left them unknown
 * until a navigation, and a sign-in that does not navigate would never get one.
 * The cost is the sidebar's links blanking for that interval — the TASK-2200
 * shape, and the mechanism built for it is exactly what recovers here.
 */
function settleIfCurrent(
	seq: number,
	refreshSeq: number,
	userId: string,
	slug: string,
	m: WorkspaceMembership | null,
	token: number,
	err?: unknown,
) {
	if (seq !== membershipSeq || refreshSeq < settledRefreshSeq) {
		// Another workspace is open now, or a newer question was answered, but
		// rows of this workspace may still be waiting for the answer before
		// they are saved.
		finishMembership(slug, token, userId === currentUserId() ? persistenceAnswer(userId, slug, m, err) : 'unknown');
		return;
	}
	if (userId !== currentUserId()) {
		// A session check that errored also reads as another user, and leaves
		// the question open. Close it, or the saved copy is never read again.
		finishMembership(slug, token, 'unknown');
		currentMembership = null;
		membershipKnown = false;
		current = null;
		return;
	}
	if (m?.support_view) localIndex.startSupportView(slug, userId, m.support_view.expires_at);
	// Only the newest answer may end a support view.
	else if (m && refreshSeq === membershipRefreshSeq && pendingMembership(slug)) localIndex.leaveSupportView(slug);
	finishMembership(slug, token, persistenceAnswer(userId, slug, m, err));
	settledRefreshSeq = refreshSeq;
	const key = membershipKey(userId, slug);
	if (!m && !isRefusal(err) && !isSupportRefusal(err)) failedMembershipReads.add(key);
	else failedMembershipReads.delete(key);
	settleMembership(userId, slug, m);
}

// Workspaces created locally that a list response may not yet know about
// (BUG-2981).
//
// THE DEFECT. `loadAll` commits its list wholesale and `create` appends, and
// the two fence themselves independently and not against each other:
// `loadAll`'s `isLatest()` orders list calls against other LIST calls,
// `create`'s membership token orders selection against navigation. Neither
// pair spans this one. A list request issued BEFORE a create answers without
// the new workspace and, committing after the append, erased it — silently,
// and until the next full reload, because `current` is set separately and
// survives. The symptom is a workspace that is open and usable while absent
// from the switcher and the sidebar.
//
// RECONCILE RATHER THAN DISCARD. The older response is not stale in the
// ordering sense — the server is RIGHT about what existed when it answered —
// so the newer half is the local create, not the whole list. Dropping the
// response instead would also throw away every other change it carried, and
// would leave `recoverIfMissing` (which joins a run to populate an empty list)
// with nothing.
//
// TERMINATION is the `seq > createSeqAtStart` half, and it is what stops this
// from resurrecting the dead: an entry survives only a response that was
// ISSUED before the create completed. Any later response is authoritative
// about it, so a workspace that has since been deleted or become invisible is
// dropped rather than re-added forever.
//
// THE CLASS, asked before choosing (BUG-2981). `workspaces`
// has exactly four writers — this append, `applyUpdate`, `loadAll`'s commit,
// and the identity reset's clear — and `create` and `applyUpdate` are the only
// paths that mutate the list LOCALLY; `pendingUpdates` below is the second
// one's record (BUG-5568). Import, accept-invitation, reorder, delete and restore all
// hand the change to the server and then re-read: import and reorder
// `await workspaceStore.loadAll()`, accept-invitation navigates, delete and
// restore navigate. None of them can be answered by an older request, because
// `createKeyedSingleFlight.run` ALWAYS issues and never joins — so their
// re-read is necessarily newer than the mutation it follows. A two-member
// class, for a structural reason rather than by luck.
//
// WHICH MAKES `run` ALWAYS ISSUING A LOAD-BEARING PROPERTY OF THIS FIX, not
// just of that primitive. `singleFlight.ts` calls it "a property to preserve
// rather than an inconsistency to tidy away" for its own reasons; here is one
// more. The day `run` coalesces — joins an in-flight request instead of
// issuing — import and reorder JOIN THIS CLASS: their post-write `loadAll()`
// would be answered by a request that predates the write, and both would need
// the same reconciliation `create` gets below. Anyone making that change
// should widen this record rather than discover the two sites one bug at a
// time.
let createSeq = 0;
let pendingCreates: { seq: number; ws: Workspace }[] = [];

// Workspace updates the server answered while a list request may have been in
// flight (BUG-5568). That list can predate the save, so `loadAll` lays these
// over it, by the same rule as `pendingCreates`: only an update newer than the
// request, and any later list is authoritative. At most one entry per workspace.
let updateSeq = 0;
let pendingUpdates: { seq: number; ws: Workspace }[] = [];

/**
 * `next` in place of `old`. Replaced, not merged: the server omits `context`
 * and `import_status` once they are cleared, so a merge would bring them back.
 * `sort_order` is the exception, because an update answer does not carry it.
 */
function replaceWorkspace(old: Workspace, next: Workspace): Workspace {
	return { ...next, sort_order: old.sort_order };
}

// The keyed single-flight loader fencing `loadAll` (TASK-2947) — the same
// primitive `collections.svelte.ts` uses, which is the point: generation,
// join slot and ownership-guarded cleanup had been hand-rolled in both stores
// and drifted three times in one afternoon (TASK-2200).
//
// `loadAll` takes no argument, so there is one key. It is still the KEYED
// primitive rather than a bespoke unkeyed one, because a second shape would be
// the sibling that drifts.
//
// `recoverIfMissing` JOINS an in-flight run via `inFlightFor` rather than
// skipping past it: acting on a still-empty `workspaces` sends `setCurrent`
// down its single-workspace fallback for no reason.
const LOAD_ALL_KEY = 'all';
// Slugs `setCurrent` has refreshed the list for, and whether a list has
// committed for this identity. See `setCurrent`'s fallback.
const listRefreshedFor = new Set<string>();
let listCommitted = false;

const loadAllFlight = createKeyedSingleFlight<string>({
	setLoading: (v) => { loading = v; },
});

/**
 * Resource-scoped permission helpers (PLAN-1100 / TASK-1101).
 *
 * Wraps the pure cascade in `#lib/utils/permissions.ts` with the store's
 * `currentMembership` state. The cascade mirrors the server's
 * ResolveUserPermission exactly so the UI cannot show edit affordances the
 * server would reject:
 *
 *     owner → item grant → collection grant → membership role + visibility → deny
 *
 * Item grant beats collection grant beats membership role even when the
 * item grant is less permissive. `currentMembership` is null when not loaded
 * yet or the fetch failed; in that case all helpers return false (treat
 * unknown as no access).
 *
 * That conflation is safe for gating an affordance and NOT safe for caching one:
 * see `membershipKnown` below, which is what tells the two apart.
 */

export const workspaceStore = {
	get workspaces() { return workspaces; },
	get current() { return current; },
	get loading() { return loading; },

	get currentMembership() { return currentMembership; },

	/**
	 * True once membership RESOLUTION has settled for the workspace
	 * `currentMembership` describes, so a null `currentMembership` means "no
	 * access" rather than "not yet loaded". Not necessarily `current`: between
	 * `setCurrent`'s entry and its `current = resolved`, membership already
	 * names the workspace being SET while `current` still names the previous
	 * one. Consumers read grants from the helpers and identity from `current`,
	 * and the grants are the ones for the workspace the route is moving to.
	 * Resolution, not fetch: a workspace that does not resolve at all settles
	 * this without any `/me` request being made.
	 *
	 * False spans the whole replacing call — workspace resolution and creation
	 * included, not just the `/me` request itself — for a workspace this
	 * session has NOT answered before. For one it has, the flag stays true
	 * across the call and the prior answer is served meanwhile (TASK-2988), so
	 * a repeat resolution is invisible to consumers. Only a FIRST resolution
	 * shows "unknown".
	 *
	 * Consumers that cache a permission to avoid flickering during that window
	 * (BUG-2978) must gate on this rather than on `currentMembership !==
	 * null`: gating on non-null holds the last good answer forever when the
	 * answer becomes a definitive denial — a removed member or a 403 keeps
	 * owner-only affordances on screen. The server remains the enforcement
	 * boundary either way, but the UI should not lie.
	 */
	get membershipKnown() { return membershipKnown; },

	/**
	 * True when the last settled read of the signed-in user's role in `slug`
	 * errored instead of being answered, so asking again may help. Not reactive.
	 */
	membershipReadFailed(slug: string): boolean {
		return failedMembershipReads.has(membershipKey(currentUserId(), slug));
	},

	get currentRole() {
		return currentMembership?.role ?? null;
	},

	get isOwner() {
		return currentMembership?.role === 'owner';
	},

	/** Owner-only chrome: settings tabs, members mutation, archive workspace. */
	get canEditWorkspace() {
		return perms.canEditWorkspace(currentMembership);
	},

	/** The workspace bundle download: an owner with unrestricted access (BUG-3614). */
	get canExportWorkspace() {
		return perms.canExportWorkspace(currentMembership);
	},

	canViewCollection(collId: string): boolean {
		return perms.canViewCollection(currentMembership, collId);
	},

	canEditCollection(collId: string): boolean {
		return perms.canEditCollection(currentMembership, collId);
	},

	canViewItem(item: { id: string; collection_id: string }): boolean {
		return perms.canViewItem(currentMembership, item);
	},

	canEditItem(item: { id: string; collection_id: string }): boolean {
		return perms.canEditItem(currentMembership, item);
	},

	async ensureAll() {
		const pending = loadAllFlight.inFlightFor(LOAD_ALL_KEY);
		if (pending) return pending;
		if (!listCommitted) return workspaceStore.loadAll();
	},

	async loadAll() {
		return loadAllFlight.run(LOAD_ALL_KEY, async ({ isLatest }) => {
			// Captured before the request, compared after it (BUG-2991).
			// `isLatest` is a NAVIGATION fence — its generation only advances
			// when a newer `loadAll` starts — so it says nothing about
			// whether the same USER is still signed in. Without this, A's
			// list resolving after A signed out and B signed in commits A's
			// workspaces into B's store, which is the identity reset's own
			// defect arriving through the one door the reset cannot close:
			// the request was issued before the reset and commits after it.
			const callUser = currentUserId();
			// Captured before the request is issued, so it names exactly the
			// creates the server had already seen when it answered (BUG-2981).
			const createSeqAtStart = createSeq;
			const updateSeqAtStart = updateSeq;
			const list = await api.workspaces.list();
			// WHICH RESPONSE COMMITS (TASK-2947, and a behaviour change rather
			// than a move). Two overlapping calls used to leave the OLDER list in
			// `workspaces` if it resolved last — this store had the ownership
			// guard on its CLEANUP and none on its COMMIT, where
			// `collections.svelte.ts` had both. It was unreachable from the
			// recovery path, which only ever joins, and it was named in this
			// store's own comment as pre-existing; extracting the primitive is
			// where it closes, because the primitive owns the rule.
			if (!isLatest()) return;
			if (currentUserId() !== callUser) return;
			// Both the prune and the reconciliation, in one pass: an entry is
			// kept only while it is newer than this request AND absent from its
			// answer. Assigned before the commit reads it, so the two can never
			// disagree about which workspaces are being re-appended.
			pendingCreates = pendingCreates.filter(
				(c) => c.seq > createSeqAtStart && !list.some((w) => w.id === c.ws.id)
			);
			const listed = pendingCreates.length
				? [...list, ...pendingCreates.map((c) => c.ws)]
				: list;
			// After the creates, so an update to a re-appended one lands too.
			pendingUpdates = pendingUpdates.filter((u) => u.seq > updateSeqAtStart);
			workspaces = pendingUpdates.length
				? listed.map((w) => {
					const update = pendingUpdates.find((u) => u.ws.id === w.id);
					return update ? replaceWorkspace(w, update.ws) : w;
				})
				: listed;
			listCommitted = true;
		});
	},

	/**
	 * Re-acquire workspace identity when a previous attempt left it missing
	 * (TASK-2200).
	 *
	 * THE DEFECT THIS EXISTS FOR. A cold load while the server is unreachable
	 * leaves `workspaces` empty and `current` null, and NOTHING retried either:
	 * the root layout attempts `loadAll` once per auth resolution, and
	 * `setCurrent` runs once from an effect keyed on a workspace slug that does
	 * not change. Every other caller of both is a user action — a topbar
	 * reorder, the workspace switcher, the create-workspace modal. So when the
	 * server came back the board could recover (its own Retry, and the items
	 * cache) inside a shell with no navigation at all: the sidebar builds its
	 * links from `current`, so with `current` null there are no links to build,
	 * and only F5 fixed it.
	 *
	 * GATED ON THE CONDITION, NOT ON A SIGNAL TYPE. The caller is the workspace
	 * layout's sync subscriber, and it calls this on EVERY sync result rather
	 * than on `full_refresh` alone. That is deliberate and measured: after a
	 * server returns, `/changes` usually SUCCEEDS with nothing to report, so the
	 * result is `caught_up` — the type that means "nothing was missed" is
	 * exactly the one that arrives when everything was missed, because the
	 * cursor was seeded during the outage. Gating recovery on `full_refresh`
	 * would therefore miss the common case. The condition below is the real
	 * gate, and it is cheap: two reads, both false on a healthy session.
	 *
	 * IDEMPOTENT AND SELF-LIMITING. When identity is intact this does nothing
	 * and issues no request. A concurrent list call is not duplicated either:
	 * `inFlightFor` JOINS the one already running — `loading` is a rendering
	 * signal here and is not consulted for that.
	 */
	async recoverIfMissing(ws: string): Promise<void> {
		if (workspaces.length === 0) {
			try {
				// JOIN an in-flight list request rather than skipping past it.
				// The first draft skipped on `!loading` and
				// went straight to `setCurrent`, which — with `workspaces` still
				// empty — falls back to a single-workspace fetch; if THAT failed
				// while the in-flight list succeeded moments later, `current`
				// stayed null and the shell stayed broken until the next sync
				// result. Recoverable, but a wasted round, and the skip was the
				// same "in flight" question `ensureCollections` answers by
				// joining. Got it right in one place and wrong in the other, in
				// one unit; they now answer it the same way.
				await (loadAllFlight.inFlightFor(LOAD_ALL_KEY) ?? workspaceStore.loadAll());
			} catch {
				// Still unreachable. Leave both pieces of state as they are —
				// the next sync result asks again, and asking again is the whole
				// mechanism. Swallowing here rather than rethrowing keeps a
				// failure from taking the caller's other subscribers down.
				return;
			}
		}
		// Checked AFTER the list attempt, and against the slug rather than for
		// mere presence: `setCurrent` resolves out of `workspaces` when it can
		// and falls back to a single-workspace fetch when it cannot, so running
		// it second gives it the array to work with. A `current` pointing at a
		// DIFFERENT workspace is also wrong here — this is the recovery path for
		// the workspace the layout is showing.
		if (!current || current.slug !== ws) {
			// `setCurrent` catches its own failures into `current = null`, so
			// there is nothing to catch here and nothing to report: a still-down
			// server simply leaves the condition true for the next attempt.
			await workspaceStore.setCurrent(ws);
		}
	},

	async setCurrent(ws: Workspace | string) {
		// Capture a sequence token for this call. Any /me response received
		// after a later setCurrent / create has run will be discarded — see
		// membershipSeq comment at top of file.
		const seq = ++membershipSeq;
		membershipRefreshSeq++;

		// Drop stale membership so helpers can't briefly answer using the
		// PREVIOUS workspace's grants while /me is in flight — but serve this
		// workspace's own last answer if the session has one, rather than
		// dropping to "unknown" (TASK-2988). Both halves matter and they are
		// about different workspaces: what must never be visible is another
		// workspace's grants, and `answeredMembership` is keyed by the slug
		// being set, so what it serves is only ever this workspace's.
		//
		// Without this, a REPEAT setCurrent for a workspace already resolved
		// once made `membershipKnown` false again, and consumers cannot tell
		// that from "no access" — so a permission-gated block reading the store
		// DIRECTLY unmounted for the length of a refetch, destroying the state
		// of any dialog inside one. Consumers holding a sticky copy (the
		// settings page, the dashboard CTA) rode it out, which is why the four
		// sites this was found at are the ones that did not.
		const entrySlug = typeof ws === 'object' ? ws.slug : ws;
		// Captured once, and used for both the lookup here and the settle below,
		// so this call records under the identity that ISSUED it rather than
		// whoever happens to be signed in when its `/me` comes back.
		const callUser = currentUserId();
		const token = beginMembership(entrySlug);
		const entryKey = membershipKey(callUser, entrySlug);
		if (answeredMembership.has(entryKey)) {
			// Re-settling the same answer, so this goes through the one settle
			// function rather than writing the two pieces of state here: it
			// keeps `settleMembership` the sole writer of `membershipKnown =
			// true`, which is the claim its own comment makes.
			settleMembership(callUser, entrySlug, answeredMembership.get(entryKey) ?? null);
		} else {
			currentMembership = null;
			membershipKnown = false;
		}

		// Resolve the workspace itself. Membership is fetched once we know
		// the slug.
		let resolved: Workspace | null = null;
		let resolveError: unknown;
		let slug: string;
		if (typeof ws === 'object') {
			resolved = ws;
			slug = ws.slug;
		} else {
			slug = ws;
			const found = workspaces.find((w) => w.slug === ws);
			if (found) {
				resolved = found;
			} else {
				try {
					resolved = await api.workspaces.get(ws);
				} catch (err) {
					resolved = null;
					resolveError = err;
				}
				// A workspace the caller can open but the list does not hold
				// (joined or restored elsewhere, or deep-linked before the list
				// knew it): refresh the list so it appears there too (TASK-3279,
				// the stale-list gap in PLAN-3002 §1). Once per slug per page
				// load, so a workspace the list never carries cannot turn every
				// navigation into a list request. Not before a list has committed:
				// the first one is already in flight from the root layout, and
				// it will carry the workspace if the list can.
				if (resolved && listCommitted && !listRefreshedFor.has(ws)) {
					// Marked before the request so two navigations in flight send
					// one, and unmarked if it fails, so a transient failure does
					// not leave the list stale for the rest of the page load.
					const refreshed = ws;
					listRefreshedFor.add(refreshed);
					void workspaceStore.loadAll().catch(() => {
						listRefreshedFor.delete(refreshed);
					});
				}
			}
		}

		// A competing selection can supersede these writes, but the caller
		// still needs its resolved slug to canonicalize the active URL.
		if (seq !== membershipSeq) {
			finishMembership(entrySlug, token, 'unknown');
			return callUser === currentUserId() ? resolved : undefined;
		}
		current = resolved;
		const refreshSeq = ++membershipRefreshSeq;

		// Fetch the current user's membership context. If the workspace
		// doesn't resolve (404) or membership fetch fails (403), leave the
		// membership null so helpers return false.
		if (resolved) {
			try {
				const m = await api.workspaces.me(slug);
				settleIfCurrent(seq, refreshSeq, callUser, slug, m, token);
			} catch (err) {
				// A 403 or a removed member is an ANSWER, not a pending state.
				settleIfCurrent(seq, refreshSeq, callUser, slug, null, token, err);
			}
		} else {
			// The workspace itself did not resolve (404, or no access): also an
			// answer, and the same one.
			settleIfCurrent(seq, refreshSeq, callUser, slug, null, token, resolveError);
		}
		if (callUser === currentUserId()) return resolved;
	},

	// Publish a confirmed grant change immediately, including to the membership
	// cache used when navigating back before the stream hint arrives.
	setSupportExpiry(slug: string, expires: string | undefined) {
		if (current?.slug !== slug || currentMembership?.role !== 'owner') return;
		settleMembership(currentUserId(), slug, {
			...currentMembership, support_access: expires ? { expires_at: expires } : undefined
		});
	},

	async refreshCurrentMembership(): Promise<void> {
		const active = current;
		if (!active) return;
		const seq = membershipSeq;
		const refreshSeq = ++membershipRefreshSeq;
		const callUser = currentUserId();
		const slug = active.slug;
		const token = beginMembership(slug);
		try {
			const m = await api.workspaces.me(slug);
			if (seq !== membershipSeq || refreshSeq !== membershipRefreshSeq) {
				finishMembership(slug, token, callUser === currentUserId() ? persistenceAnswer(callUser, slug, m) : 'unknown');
				return;
			}
			settleIfCurrent(seq, refreshSeq, callUser, slug, m, token);
		} catch (err) {
			finishMembership(slug, token, callUser === currentUserId() ? persistenceAnswer(callUser, slug, null, err) : 'unknown');
			// Best-effort refresh on an out-of-band hint: keep the existing
			// membership on transient errors instead of clearing access.
		}
	},

	/**
	 * Take the server's answer to a workspace update (BUG-5568). `setCurrent`
	 * resolves a slug out of `workspaces`, so an answer that reached only
	 * `current` was undone by going to another workspace and back.
	 *
	 * Never selects a workspace, touches membership or adds to the list, so it is
	 * safe for an answer that arrives after the user moved on. The caller checks
	 * that the identity it asked under still holds.
	 */
	applyUpdate(ws: Workspace) {
		pendingUpdates = [...pendingUpdates.filter((u) => u.ws.id !== ws.id), { seq: ++updateSeq, ws }];
		workspaces = workspaces.map((w) => (w.id === ws.id ? replaceWorkspace(w, ws) : w));
		if (current?.id === ws.id) current = replaceWorkspace(current, ws);
	},

	async create(data: { name: string; description?: string; template?: string }) {
		// CLEAR NOTHING UNTIL THE CREATE HAS SUCCEEDED.
		//
		// This used to clear membership at entry, mirroring `setCurrent` — but
		// `setCurrent` is switching to a workspace it already names, while a
		// create that FAILS leaves the current workspace exactly as it was. So
		// the clear was making an assertion about the wrong workspace, and the
		// earlier fix made that assertion louder rather than removing it:
		// settling the flag turned "we don't know" into "no access to the
		// workspace you are still looking at", which hid a mounted settings
		// page's owner controls until the next `setCurrent`. A failed create
		// says nothing about the current membership, so it now changes nothing.
		//
		// OBSERVE the sequence token at entry, CLAIM it only on success.
		// Three orderings have to come out right and the obvious two
		// spellings each get one wrong:
		//
		//  - claiming at entry (the original) makes a FAILED create invalidate a
		//    `setCurrent` that is still in flight — its writes are discarded on
		//    the seq check and membership is left unresolved with nothing coming
		//    to fix it;
		//  - claiming only after the call lets a create that STARTED EARLIER but
		//    resolved later override a navigation the user began in between.
		//
		// Reading the token at entry and comparing before claiming gives all
		// three: a navigation started after this create wins (it bumped the
		// token), a navigation still in flight from before loses (this create is
		// the newer intent), and a failed create claims nothing and therefore
		// invalidates nothing.
		const entrySeq = membershipSeq;
		// Identity captured BEFORE the POST, not after it. A create issued as one
		// user can return after another has signed in, and capturing on success
		// would cache the first user's membership under the SECOND user's key —
		// which is the leak the key was introduced to close.
		const callUser = currentUserId();
		const ws = await api.workspaces.create(data);

		// IDENTITY FENCE, BEFORE ANY STORE MUTATION (BUG-2991).
		//
		// The append below is unconditional and the selection is guarded only by
		// the sequence token — and neither of those is an identity question. A
		// create issued by user A that returns after user B has signed in
		// (logout is an SPA navigation, so no page load tears the store down)
		// put A's workspace into B's list, and, absent an intervening sequence
		// claim, made it B's `current`. The sequence token cannot catch it: a
		// sign-in does not advance `membershipSeq`, which is the same reason
		// `settleIfCurrent` needs two fences rather than one.
		//
		// Returns NULL rather than the workspace. Refusing to
		// touch the store is most of the fix, but not all of it: the only caller
		// navigates to whatever comes back, so returning `ws` sent the NEW user
		// to the PREVIOUS user's workspace. The server denies them, so it is not
		// a bypass — it is a navigation nobody asked for, to a slug that leaks
		// the other account's workspace name in the URL.
		//
		// Null says "no workspace for THIS session", which is the honest answer:
		// the workspace was really created, but not for whoever is signed in
		// now. Throwing would have been worse — it renders as "Failed to create
		// workspace" over a create that succeeded.
		//
		// The membership fetch below is skipped with the rest: a `/me` for a
		// user who is no longer signed in has nowhere to land.
		if (currentUserId() !== callUser) return null;

		// THE LIST IS ADDITIVE; ONLY THE SELECTION IS RACED.
		// Two concurrent creates both succeed on the server, so both workspaces
		// exist and both belong in `workspaces` — but only one can be the
		// selected one. Appending before the token check means the loser of the
		// selection race is still listed rather than invisible until the next
		// `loadAll`. That loss predates this change: the entry-claim spelling
		// dropped the EARLIER-started create's workspace, this one would have
		// dropped the later-COMPLETING one, and neither is a loss anyone chose.
		//
		// Which create ends up SELECTED is first-to-complete, and is left
		// deliberately unspecified beyond that: with two creates in flight there
		// is no intent to honour, and the list — the part a user would notice
		// missing — no longer depends on the answer.
		// RECORDED, not just appended (BUG-2981). A list request already in
		// flight cannot contain this workspace, and its commit replaces the
		// array — so the append alone survives only until that response lands.
		pendingCreates = [...pendingCreates, { seq: ++createSeq, ws }];
		// A list read after the create may already hold it (TASK-3539).
		if (!workspaces.some((w) => w.id === ws.id)) workspaces = [...workspaces, ws];
		if (membershipSeq !== entrySeq) return ws;
		const seq = ++membershipSeq;
		const refreshSeq = ++membershipRefreshSeq;
		currentMembership = null;
		membershipKnown = false;
		current = ws;
		const token = beginMembership(ws.slug);
		// New workspace — refresh membership for the just-created context.
		try {
			const m = await api.workspaces.me(ws.slug);
			settleIfCurrent(seq, refreshSeq, callUser, ws.slug, m, token);
		} catch (err) {
			settleIfCurrent(seq, refreshSeq, callUser, ws.slug, null, token, err);
		}

		// SECOND identity check, for the `/me` phase. The check
		// above covers the POST; this one covers everything after it. A swap
		// landing while the membership request is open leaves the store correct
		// — `settleIfCurrent` refuses the write and the reset listener has
		// already cleared what `create` wrote — but the RETURN VALUE was still
		// A's workspace, and the caller navigates to whatever comes back.
		//
		// Two checks rather than one at the end: the first has to run before the
		// store writes, and the second has to run after the last await. Neither
		// position answers for the other.
		if (currentUserId() !== callUser) return null;
		return ws;
	}
};

/**
 * Drop everything scoped to the signed-in user when the signed-in user changes
 * (BUG-2991).
 *
 * `answeredMembership` is deliberately NOT cleared: it is keyed by user id, so
 * the next user has no entry and the previous user's answers are still correct
 * for them if they sign back in — which is the invalidation TASK-2988 made
 * structural, and clearing it here would undo it.
 *
 * `membershipSeq` is advanced so that anything already in flight — a `/me`, a
 * `setCurrent`, the tail of a `create` — is superseded rather than allowed to
 * write into the new user's store. `settleIfCurrent` would reject those on its
 * own identity fence; the bump also covers the writes that happen BEFORE a
 * settle, which is the half `create` was missing.
 *
 * Registered at module scope rather than called from each sign-out site, so a
 * future sign-out path cannot forget it. Never unsubscribed: this module lives
 * as long as the page does.
 */
authStore.onIdentityChange(() => {
	membershipSeq++;
	membershipRefreshSeq++;
	workspaces = [];
	listCommitted = false;
	listRefreshedFor.clear();
	// REDUNDANT DEFENCE, and said so rather than implied (BUG-2981). The
	// obvious story — that without this B's next commit re-appends A's
	// workspace — does NOT hold, and the mutation matrix is what said so:
	// removing this line fails no test, because two other things already close
	// the leak. A run in flight at the reset cannot commit at all
	// (`invalidate()` below strips its `isLatest`), and any run issued AFTER
	// the reset captures a `createSeqAtStart` at or above A's entry, so the
	// termination rule drops it as an authoritative omission.
	//
	// Kept anyway, because both of those are properties of code that lives
	// elsewhere and could be changed by someone who never reads this file, and
	// a per-identity record surviving an identity change is the wrong shape
	// regardless of who is currently catching it. Cheap, local, and the four
	// lines around it are doing exactly the same job.
	pendingCreates = [];
	pendingUpdates = [];
	current = null;
	currentMembership = null;
	membershipKnown = false;
	// The SINGLE-FLIGHT SLOT, for the reason collectionStore's reset carries
	// the same line (BUG-3005): dropping the list while leaving
	// the previous identity's promise published lets the next caller JOIN it,
	// that run's own fence then refuses to commit, and the joiner gets no data
	// and no request. Not a defect this file was filed for — it is the same
	// defect in the store BUG-2991 fixed, and leaving the identical one line
	// away would be knowing about it and not saying so.
	loadAllFlight.invalidate();
});

onSupportViewSignal((ws) => {
	if (current?.slug === ws) {
		void workspaceStore.refreshCurrentMembership();
	}
});
