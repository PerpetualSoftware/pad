<script lang="ts">
	import { singularCollectionName } from '#lib/collections/singularName.ts';
	import { canPersistWorkspace } from '#lib/stores/workspacePersistence.ts';
	import { categoricalValueFor } from '#lib/collections/categoricalFieldValue.ts';
	import { RECENT_ACTIVITY_CAP, dashboardCaps, orderAttention, pinnedFirst, visibleRows, loadExpanded, saveExpanded } from '#lib/dashboard/caps.ts';
	import { viewport } from '#lib/stores/breakpoint.svelte.ts';
	import { page } from '$app/state';
	import { onMount, onDestroy, untrack } from 'svelte';
	import { browser } from '$app/env';
	import { statusColor, priorityColor } from '#lib/utils/fieldColors.ts';
	import { api, PadApiError } from '#lib/api/client.ts';
	import { workspaceStore } from '#lib/stores/workspace.svelte.ts';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import { uiStore } from '#lib/stores/ui.svelte.ts';
	import { syncService } from '#lib/services/sync.svelte.ts';
	import { sseService } from '#lib/services/sse.svelte.ts';
	import { onConnectivityRecovered } from '#lib/services/connectivity.svelte.ts';
	import SSEStatusIndicator from '#lib/components/SSEStatusIndicator.svelte';
	import { relativeTime } from '#lib/utils/markdown.ts';
	import { agentNameFromMetadata } from '#lib/utils/agentActor.ts';
	import { formatChangesForDisplay } from '#lib/utils/activityChanges.ts';
	import OnboardingLaunchpad from '#lib/components/OnboardingLaunchpad.svelte';
	import ConnectWorkspaceModal from '#lib/components/ConnectWorkspaceModal.svelte';
	import Button from '#lib/components/common/Button.svelte';
	import CreateCollectionModal from '#lib/components/collections/CreateCollectionModal.svelte';
	import { collectionStore } from '#lib/stores/collections.svelte.ts';
	import { titleStore } from '#lib/stores/title.svelte.ts';
	import { createScrollRestoration } from '#lib/scroll/restore.svelte.ts';
	import type { DashboardResponse, Collection } from '#lib/types/index.ts';
	import { collectionTracksWork } from '#lib/types/index.ts';
	import { statusState } from '#lib/collections/childProgress.ts';
	import PartialImportBanner from '#lib/components/PartialImportBanner.svelte';
	import CatchUpCard from '#lib/components/activity/CatchUpCard.svelte';

	let wsSlug = $derived(page.params.workspace ?? '');
	let username = $derived(page.params.username ?? '');

	let loading = $state(true);
	let dashboard = $state<DashboardResponse | null>(null);
	// `dashError` captures a dashboard LOAD failure (network / 5xx /
	// 429) so the template can render an error + Retry state instead of
	// the flat "No dashboard data available." message, which used to
	// show on ANY transient failure and read as "this workspace is
	// empty" (BUG-2025). A dashboard is a computed aggregate that never
	// legitimately 404s, so any thrown error is treated as transient.
	// Only shown when there's no `dashboard` to fall back to — a failed
	// silent poll never clobbers an already-rendered board. Cleared on
	// every successful load.
	let dashError = $state<Error | null>(null);
	// The workspace slug the current `dashboard` data was fetched for. A silent
	// reload leaves stale `dashboard` in place while `wsSlug` already changed on
	// a workspace switch, so route-param-keyed logic can read mismatched state.
	// Stamping the data's own slug lets consumers (the aha-highlight effect) gate
	// on data that actually belongs to the current route.
	let dashboardSlug = $state<string | null>(null);
	// The workspace slug whose dashboard load answered 404 `not_found`: the
	// workspace does not exist, or the signed-in user cannot open it (the
	// access middleware answers both alike). Terminal, so no Retry; the page
	// says so and links to the caller's workspaces instead, because nothing
	// else on the page may offer a way out (on mobile the bottom nav needs a
	// resolved workspace) (BUG-4472). Stamped with the slug, like
	// `dashboardSlug`, so it never answers for a different route.
	let notFoundSlug = $state<string | null>(null);
	let collections = $state<Collection[]>([]);

	// Memoised so the effects below re-run on a change of USER and not on every
	// replacement of the session object. `authStore.userId`
	// reads the reactive `session`, so any `authStore.load()` — including the
	// routine refetch that returns the same user — assigns a new object and
	// would otherwise re-fire both. A `$derived` propagates only when its value
	// actually changes.
	let sessionUserId = $derived(authStore.userId);

	/**
	 * IDENTITY FENCE (BUG-3084 surface 4 of 7). Every async commit point on
	 * this page checks that the signed-in user has not changed since the work
	 * started, so a load that lands after a sign-in or sign-out cannot paint
	 * the previous session's board. Same shape as settings (#1370), the
	 * collection page (#1372/#1374), the roles board (#1375) and the library
	 * (#1378); the rules are the family's, carried rather than re-derived.
	 *
	 * WHAT IS DIFFERENT HERE. The population is two — `load()` and the 30 s
	 * poll — plus a sync-subscription callback no instrument enumerates, and
	 * EVERY path funnels into `load()`: the poll, the sync signal, the Retry
	 * button and the create-collection modal all delegate to it, so the fence
	 * lives in one place and the callers are held to writing nothing else.
	 *
	 * This page already had the RECOVERY half before it had a fence: the load
	 * effect below is keyed on `(sessionUserId, wsSlug)` and DROPS the data
	 * before reloading (BUG-2991), so an identity change that reaches the effect
	 * flush replaces the board. What it could not stop is the GAP — a
	 * continuation queued before that flush commits the previous user's board
	 * first, and the effect then paints over it. A fence at each commit closes
	 * the gap; the keyed effect stays the recovery, which is why the identity
	 * listener below deliberately does NOT reload (that would be the library's
	 * double load, in a page that already has the single one).
	 *
	 * NO `identityEpochAtLoad` / `pageIdentityHeld()` on this surface, and it
	 * is a decision rather than an omission: no handler here composes a write
	 * from state the previous identity loaded. The two modal toggles and the
	 * onboarding dismissal write nothing derived from the board, and the
	 * "does this PAGE still belong to the signed-in user" question is answered
	 * by the `(sessionUserId, wsSlug)` key rather than by a stamped epoch. A
	 * handler that starts reading board state into a write is the moment this
	 * surface needs the page-level helper, and the source guard names that.
	 *
	 * `identityHeld(captured)` takes the handler's own ENTRY capture. The
	 * page has no stamped epoch a concurrent load could re-stamp, but the rule
	 * is kept in the family's shape so a reader of any surface finds one form.
	 */
	/** The epoch as of now — captured at a handler's entry, before its awaits. */
	function captureIdentity(): number {
		return authStore.identityEpoch;
	}

	function identityHeld(captured: number): boolean {
		return authStore.identityEpoch === captured;
	}

	// Scroll position restoration (BUG-1425). Dashboard renders progressively
	// (active items, attention list, etc.) — wait for the initial dashboard
	// fetch before applying a saved offset so the document is tall enough.
	const scrollRestoration = createScrollRestoration({
		ready: () => !loading && dashboard !== null,
		persistKey: () =>
			wsSlug ? `pad-last-scroll-${wsSlug}-${page.url.pathname}` : null,
	});
	export const snapshot = scrollRestoration.snapshot;
	let pollTimer: ReturnType<typeof setInterval> | undefined;
	// TASK-2227: a poll tick is wanted only for a visible tab without a live
	// stream.
	function pollTickWanted(): boolean {
		if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return false;
		return sseService.status !== 'connected';
	}
	let onboardingDismissed = $state(false);
	// Whether the person expanded a capped list here (TASK-2210): per
	// workspace, per browser, like `onboardingDismissed`.
	let attentionExpanded = $state(false);
	let plansExpanded = $state(false);
	// Lists capped only on phones (TASK-5254). Held here, not saved.
	let activeWorkExpanded = $state(false);
	let starredExpanded = $state(false);
	let activityExpanded = $state(false);
	let connectOpen = $state(false);
	let showCreateCollection = $state(false);

	// Owner-gate state for the New Collection trigger.
	//
	// Reading `workspaceStore.isOwner` directly USED TO make the trigger button
	// flicker visibility every 30 s: the dashboard's silent poll (and sync
	// signals) call `load()` → `workspaceStore.setCurrent()`, which cleared
	// `currentMembership` to null before `/me` resolved. During that window
	// `workspaceStore.isOwner` returned false even for owners, hiding the CTA
	// and dropping any focus on it. TASK-2988 closed that window in the store
	// for a workspace already answered, which this poll normally is — though not
	// one that lands before the first membership answer settles. The cache here
	// is kept as defence in depth and still covers that first resolution.
	//
	// Two effects per CONVE-606 (split reactive-state sync from route-change
	// effects): one resets the cache on a real workspace switch, the other
	// updates it only when membership is definitively known.
	// Initial default is `false` so we never flash owner-only UI before /me
	// confirms ownership. Server enforcement (handlers_collections.go:48)
	// remains the security boundary; this is purely a stability fix for the
	// UX gate.
	let isOwner = $state(false);
	// KEYED ON (USER, WORKSPACE), not on workspace alone (BUG-2991). A sticky permission is an answer about a PERSON as much as
	// about a workspace, and since BUG-2991 the store drops membership to
	// UNKNOWN when the signed-in user changes. Unknown does not update the
	// cache — that is the whole point of the `membershipKnown` gate below — so
	// keyed on slug alone the previous owner's `true` survived a sign-in as
	// somebody else on the same route, and the new user saw owner-only chrome
	// until their own `/me` landed. Adding identity to the key closes it
	// declaratively: no subscription, no lifecycle, and it cannot be forgotten
	// on a path that does not exist yet.
	let lastOwnerKey: string | null = null;
	$effect(() => {
		const key = `${sessionUserId}\n${wsSlug}`;
		if (key !== lastOwnerKey) {
			lastOwnerKey = key;
			isOwner = false;
		}
	});
	$effect(() => {
		// Gated on `membershipKnown`, NOT on `currentMembership !== null`
		// (BUG-2990). Null means both "not fetched yet" and "no access", so
		// gating on non-null holds the last good answer forever once the answer
		// becomes a definitive DENIAL: an owner removed from the workspace, or
		// a `/me` that 403s, kept the New Collection CTA and the collection
		// editor's trigger on screen for the life of the page. `membershipKnown`
		// is false for the span of any call that will replace membership, which
		// is exactly the window this cache exists to ride out, and true for an
		// answer of either sign — so a denial now clears the cache.
		//
		// Read through the store's `isOwner` getter rather than re-deriving the
		// role test, matching settings/+page.svelte: the helpers mirror the
		// server's ResolveUserPermission and must not be forked.
		if (workspaceStore.membershipKnown) isOwner = workspaceStore.isOwner;
	});

	// Post IDEA-1516 / TASK-1530: the canonical onboarding signal is
	// `dashboard.needs_onboarding` (mirrors AgentBootstrap.NeedsOnboarding
	// from PLAN-1496 / TASK-1504). The old `onboarding_seed` field still
	// rides on the dashboard response (its backend cleanup is out of
	// scope) but no longer has a consumer in this page — the
	// OnboardingIdeaBanner that read it was retired with this task.
	let needsOnboarding = $derived(dashboard?.needs_onboarding ?? false);

	// Sprint-to-aha (PLAN-1847 Phase 2 / TASK-1853). When needs_onboarding
	// flips true→false, the first real item(s) have just appeared — an agent
	// created them while the launchpad was showing. Capture their slugs so
	// their dashboard cards get a "✨ your agent just created this" highlight
	// for the rest of the session.
	//
	// Scoped tightly to the live transition: on a later page load
	// needs_onboarding is already false, so no transition fires and nothing
	// is highlighted — it only celebrates the launchpad→board moment, never
	// every subsequent create. The track is keyed on `dashboardSlug` (the
	// workspace the data belongs to), NOT the route `wsSlug`: on a switch,
	// `wsSlug` flips before the new dashboard arrives, so a route-keyed edge
	// would read the OLD dashboard's onboarding=true under the NEW slug and
	// then false-positive when fresh data lands. Keying on the data's own
	// slug means the true→false edge is only ever computed across two loads
	// of the SAME workspace's data.
	let justCreatedSlugs = $state<Set<string>>(new Set());
	let onboardingTrack: { slug: string; onboarding: boolean } | null = null;
	$effect(() => {
		const slug = dashboardSlug;
		const onboarding = needsOnboarding;
		untrack(() => {
			if (slug === null) return;
			const prev = onboardingTrack;
			if (!prev || prev.slug !== slug) {
				// First load of this workspace's data (or a switch) — clear stale highlight.
				justCreatedSlugs = new Set();
			} else if (prev.onboarding && !onboarding) {
				// Same workspace, onboarding just completed: these are the first items.
				justCreatedSlugs = new Set((dashboard?.active_items ?? []).map((i) => i.slug));
			}
			onboardingTrack = { slug, onboarding };
		});
	});

	// Sync the per-workspace preferences from localStorage when the workspace
	// changes: the onboarding dismissal and the capped lists' expansion
	// (TASK-2210).
	$effect(() => {
		if (browser && wsSlug) {
			attentionExpanded = loadExpanded(wsSlug, 'attention');
			plansExpanded = loadExpanded(wsSlug, 'plans');
			activeWorkExpanded = false;
			starredExpanded = false;
			activityExpanded = false;
			// Storage can throw (blocked site data); the dismissal then defaults
			// to not dismissed rather than taking the effect down.
			try {
				onboardingDismissed = localStorage.getItem(`pad-onboarding-dismissed-${wsSlug}`) === 'true';
			} catch {
				onboardingDismissed = false;
			}
		}
	});
	function toggleAttention() {
		attentionExpanded = !attentionExpanded;
		saveExpanded(wsSlug, 'attention', attentionExpanded);
	}
	function togglePlans() {
		plansExpanded = !plansExpanded;
		saveExpanded(wsSlug, 'plans', plansExpanded);
	}
	// Most urgent first, so a capped list shows the rows that matter.
	let attentionOrdered = $derived(dashboard ? orderAttention(dashboard.attention) : []);

	// Phones get a shorter board (TASK-5254); every other device is unchanged.
	let caps = $derived(dashboardCaps(viewport.isPhone));
	const isJustCreated = (item: { slug: string }) => justCreatedSlugs.has(item.slug);
	// The cap must not hide an item the agent just created: on a phone those come
	// first, and the cap grows if there are more of them than it allows.
	let activeWork = $derived(
		viewport.isPhone ? pinnedFirst(dashboard?.active_items ?? [], isJustCreated) : (dashboard?.active_items ?? []),
	);
	let activeWorkCap = $derived(Math.max(caps.activeWork, activeWork.filter(isJustCreated).length));
	let recentActivity = $derived(dashboard?.recent_activity.slice(0, RECENT_ACTIVITY_CAP) ?? []);
	// On a phone the bottom bar's quick capture creates items. The bar shows at
	// phone chrome width with a session (BottomNav.svelte), so a wide landscape
	// phone keeps the header buttons.
	let captureInBottomBar = $derived(viewport.isPhone && viewport.isMobile && authStore.authenticated);

	// Phase F (PLAN-1519 / TASK-1526): consume the post-create Connect-modal
	// auto-open signal staged by CreateWorkspaceModal via +layout.svelte.
	// Kept as its OWN effect per CONVE-606 — entangling it with the
	// dismissed-state sync (or with the load() effect below) would re-fire
	// on unrelated reactive churn. The consume helper is single-shot, so
	// re-runs after a workspace switch are harmless: any non-matching slug
	// is left in place for the right destination page to pick up.
	$effect(() => {
		if (!browser || !wsSlug) return;
		const requestedSlug = uiStore.connectAfterNavigateSlug;
		if (requestedSlug && requestedSlug === wsSlug) {
			uiStore.consumeConnectAfterNavigate();
			connectOpen = true;
		}
	});

	function dismissOnboarding() {
		onboardingDismissed = true;
		if (browser && canPersistWorkspace(wsSlug)) localStorage.setItem(`pad-onboarding-dismissed-${wsSlug}`, 'true');
	}

	function showOnboarding() {
		onboardingDismissed = false;
		if (browser) localStorage.removeItem(`pad-onboarding-dismissed-${wsSlug}`);
	}

	/**
	 * TRANSIENT INTERACTION STATE, reset on an identity change. Named in one
	 * place so the source guard can hold it against the file's own `$state`
	 * declarations: a new piece of interaction state cannot arrive without
	 * being dispositioned (BUG-3084, the roles board's checkpoint-14 lesson).
	 *
	 * The lists whose expansion is not saved collapse with the session.
	 *
	 * The other two are modal toggles, and both modals belong to the session
	 * that opened them. The Connect modal mints a CLAIM CODE for the signed-in user the
	 * moment its agent tab is shown, so one left open across a sign-in would
	 * hand the previous user's code to whoever is signed in now; the
	 * create-collection form holds the previous user's draft. Closing is the
	 * conservative disposition — a modal is chrome, and chrome opened under
	 * another identity is stale.
	 *
	 * NOT reset here, each for a reason the guard records: the board data and
	 * the aha-highlight track are dropped by the keyed load effect, `isOwner`
	 * by its own keyed effect, `loading` is owned by `load()`, and
	 * `onboardingDismissed` is a per-workspace preference in localStorage that
	 * belongs to the BROWSER rather than to either identity.
	 */
	function resetTransientState() {
		connectOpen = false;
		showCreateCollection = false;
		activeWorkExpanded = false;
		starredExpanded = false;
		activityExpanded = false;
	}

	/**
	 * Reset ONLY — no reload. The keyed load effect below already re-runs on
	 * an identity change (it reads `sessionUserId`, which moves with the
	 * epoch), drops the data and reloads; a second load from here would be the
	 * library's double load (#1378) on a page that has the
	 * single one built in.
	 *
	 * A listener rather than a line in that effect because the effect ALSO
	 * fires on a workspace switch, where closing the Connect modal would race
	 * the effect above that OPENS it for the post-create navigation
	 * (`uiStore.connectAfterNavigateSlug`): both key on `wsSlug`, and the
	 * consume effect is declared first, so the load effect would close what it
	 * had just opened. The identity event is the only one this reset is for.
	 */
	const stopIdentityWatch = authStore.onIdentityChange(() => {
		resetTransientState();
	});
	onDestroy(stopIdentityWatch);

	// `load(wsSlug)` calls `workspaceStore.setCurrent(slug)`, which
	// SYNCHRONOUSLY reads `workspaces.find(...)` before its first await.
	// That synchronous read would otherwise establish a reactive dependency
	// on `workspaceStore.workspaces`, so any reorder via the topbar (which
	// calls `workspaceStore.loadAll()`) would re-fire this effect and cause
	// the dashboard to refetch + re-render — a visible flicker. Wrap in
	// `untrack` so the only tracked dep is `wsSlug` from the if-check.
	// Keyed on (USER, WORKSPACE) — see `lastOwnerKey` above for the identity
	// half (BUG-2991). A sign-in as somebody else on the same
	// route changes no route param, so without the user in this key the board
	// kept showing the previous user's items, counts and activity.
	//
	// The DATA IS DROPPED before the reload, not merely hidden behind `loading`.
	// Relying on the loading branch was a fail-open: if the
	// new user's dashboard request FAILS, `loading` goes false with `dashboard`
	// still holding the previous key's board, and the template renders it —
	// the `dashError` branch sits after it. So the previous user's data came
	// back on a 500 or a 403, which is the worst moment for it to.
	let lastLoadKey: string | null = null;
	// Event-driven board reload state (BUG-5631, see `scheduleBoardReload`).
	// Plain `let`, never `$state`: nothing renders from it.
	const BOARD_RELOAD_SETTLE_MS = 1000;
	const BOARD_RELOAD_MIN_MS = 30000;
	let boardReloadTimer: ReturnType<typeof setTimeout> | undefined;
	let boardReloadPending = false;
	let lastBoardReloadAt = 0; // 0: no event reload yet
	let destroyed = false;
	$effect(() => {
		const key = `${sessionUserId}\n${wsSlug}`;
		if (key === lastLoadKey) return;
		lastLoadKey = key;
		untrack(() => {
			dashboard = null;
			dashboardSlug = null;
			collections = [];
			dashError = null;
			notFoundSlug = null;
			// The aha-highlight track goes with the data it describes. It is keyed on `dashboardSlug`, which does NOT change
			// on a same-route identity change, so the previous user's
			// `onboarding: true` was still standing when the new user's first
			// response arrived with `false` — read as the true→false edge, and
			// the new user's items were highlighted as though they had just
			// created them.
			onboardingTrack = null;
			justCreatedSlugs = new Set();
			// A reload owed to the previous key is not owed to this one.
			clearTimeout(boardReloadTimer);
			boardReloadTimer = undefined;
			boardReloadPending = false;
			lastBoardReloadAt = 0;
			if (wsSlug) load(wsSlug);
		});
	});

	// Workspace home shows only the workspace-level title — clear section/item.
	$effect(() => {
		titleStore.setPageTitle({ section: null, item: null });
	});

	let unsubscribeSync: (() => void) | null = null;
	let unsubscribeRecovered: (() => void) | null = null;
	let unsubscribeItems: (() => void) | null = null;

	// LIVE WHILE ONBOARDING (BUG-3447). The launchpad promises that an agent's
	// collections and first items appear here without a refresh, and the swap
	// to the dashboard comes from `needs_onboarding` going false — both were
	// waiting on the 30 s poll, because item and collection events update the
	// sidebar, not this page. While the workspace still needs onboarding, those
	// events schedule one silent reload, coalesced so an agent's burst of
	// writes costs one request. Once onboarding is over, item events reload the
	// board through `scheduleBoardReload` instead, at a minimum interval
	// (BUG-5631). The callback is synchronous and only schedules `load`, which
	// carries its own identity fence and sequence token.
	const LIVE_ONBOARDING_RELOAD_MS = 400;
	let liveReloadTimer: ReturnType<typeof setTimeout> | undefined;

	onMount(() => {
		// The 30 s poll is the fallback for a board with no live stream
		// (TASK-2227). It used to tick unconditionally: every open tab, hidden
		// or not, refetched the server's heaviest aggregation twice a minute,
		// even with SSE connected and syncService already reloading on real
		// changes. It now skips a tick in a hidden tab and while the stream is
		// live (item events reload the board then, BUG-5631), and runs when it
		// is reconnecting, refused, or polling under the HTTP/1.1 stream budget
		// (BUG-3320). A hidden tab coming back with no live stream catches up
		// once.
		pollTimer = setInterval(() => {
			if (wsSlug && pollTickWanted()) load(wsSlug, true);
		}, 30000);
		// Dashboard always does a full reload on any sync signal since it's
		// an aggregated view (counts, activity, suggestions change with any item update)
		// TASK-2201: reload as soon as the connection returns, not on the next
		// 30 s tick, so an error card or stale counts heal with the rest of
		// the app. Silent: the board stays up while it refreshes.
		unsubscribeRecovered = onConnectivityRecovered(() => {
			if (wsSlug) load(wsSlug, true);
		});
		unsubscribeSync = syncService.onSync((result) => {
			// A result names the workspace it was SYNCED FOR (TASK-2921).
			if (result.workspace !== wsSlug) return;
			if (result.type !== 'caught_up' && wsSlug) {
				load(wsSlug, true);
			}
		});
		unsubscribeItems = sseService.onItemEvent((event) => {
			// Settled only once THIS workspace's board is known to be past
			// onboarding. Before its first load commits, the load in flight may
			// have read the state before the agent's write, so the event still
			// arms a reload.
			const settled = dashboardSlug === wsSlug && !needsOnboarding;
			if (!settled && (event.type === 'item_created' || event.type === 'collection_updated')) {
				// Trailing debounce: a burst re-arms one timer, whose body is only
				// the fenced load() call, and only for the workspace it was armed
				// in: a timer that outlives a workspace switch would otherwise
				// start a load for the next one and supersede its own.
				const armedFor = wsSlug;
				clearTimeout(liveReloadTimer);
				liveReloadTimer = setTimeout(() => {
					if (wsSlug && wsSlug === armedFor) load(wsSlug, true);
				}, LIVE_ONBOARDING_RELOAD_MS);
				return;
			}
			// Other events are not progress on the launchpad.
			if (dashboardSlug === wsSlug && needsOnboarding) return;
			// The board shows no reactions.
			if (event.type === 'reaction_added' || event.type === 'reaction_removed') return;
			scheduleBoardReload();
		});
		const onVisible = () => {
			if (document.visibilityState === 'visible' && wsSlug && sseService.status !== 'connected') {
				load(wsSlug, true);
			} else if (boardReloadPending) {
				scheduleBoardReload();
			}
		};
		document.addEventListener('visibilitychange', onVisible);
		return () => {
			clearInterval(pollTimer);
			document.removeEventListener('visibilitychange', onVisible);
		};
	});

	onDestroy(() => {
		unsubscribeSync?.();
		unsubscribeRecovered?.();
		unsubscribeItems?.();
		clearTimeout(liveReloadTimer);
		destroyed = true;
		clearTimeout(boardReloadTimer);
	});

	// BUG-5631: item events reload the board while the stream is live. The
	// request is heavy, so event reloads start at least BOARD_RELOAD_MIN_MS
	// apart. An armed timer is never re-armed, so a steady stream of events
	// cannot starve the reload. A hidden tab only records that one is owed;
	// `onVisible` schedules it.
	function scheduleBoardReload() {
		boardReloadPending = true;
		if (document.visibilityState === 'hidden') return;
		if (boardReloadTimer !== undefined) return;
		const armedFor = wsSlug;
		const delay = Math.max(BOARD_RELOAD_SETTLE_MS, lastBoardReloadAt + BOARD_RELOAD_MIN_MS - Date.now());
		boardReloadTimer = setTimeout(() => {
			boardReloadTimer = undefined;
			if (!wsSlug || wsSlug !== armedFor) return;
			if (document.visibilityState === 'hidden') return;
			boardReloadPending = false;
			lastBoardReloadAt = Date.now();
			reloadBoard(armedFor);
		}, delay);
	}

	// A failed refresh is owed again, so it heals after the interval.
	async function reloadBoard(slug: string) {
		await load(slug, true);
		if (dashError && wsSlug === slug && !destroyed) scheduleBoardReload();
	}

	// Monotonic load token (plain, non-reactive) guarding against a
	// superseded dashboard fetch committing out of order. Concurrent
	// navigation / 30s poll / sync / retry loads can resolve in any
	// order; only the latest may write `dashboard` / `dashboardSlug` /
	// `dashError` / `loading`. Mirrors the
	// collection page's `loadSeq`.
	let dashLoadSeq = 0;

	async function load(slug: string, silent = false) {
		const seq = ++dashLoadSeq;
		// The fence and the sequence token ask DIFFERENT questions and neither
		// implies the other: the token asks whether a NEWER load for the same
		// user already landed (a workspace switch produces exactly that), the
		// fence asks whether the SIGNED-IN USER changed. Both are checked at
		// every commit.
		const epochAtEntry = captureIdentity();
		if (!silent) loading = true;
		try {
			// All three requests go out TOGETHER, at entry (TASK-2229). The board
			// and the collection list authorise themselves server-side, so they
			// never needed to wait for setCurrent's workspace + /me round trips,
			// which used to serialise ~300-400 ms in front of them on an 80 ms
			// RTT. Issued at entry, every request carries the identity the load
			// started under, so a load still issues nothing on behalf of an
			// identity it has lost (the rule the old check between the awaits
			// kept); the commit below is fenced as before.
			const [, dash, colls] = await Promise.all([
				workspaceStore.setCurrent(slug),
				api.dashboard.get(slug),
				api.collections.list(slug)
			]);
			// Superseded by a newer load, or issued under a previous identity —
			// drop this result.
			if (seq !== dashLoadSeq || !identityHeld(epochAtEntry)) return;
			dashboard = dash;
			dashboardSlug = slug;
			collections = colls;
			// A clean load clears any prior transient error so a recovered
			// dashboard renders normally rather than pinning the retry state.
			dashError = null;
			notFoundSlug = null;
		} catch (err) {
			// Superseded, or the previous session's failure — don't commit this
			// stale outcome. The identity half matters here as much as on the
			// success path: a Retry state belonging to the previous user is a
			// commit, and it would be read by whoever is signed in now.
			if (seq !== dashLoadSeq || !identityHeld(epochAtEntry)) return;
			// A genuine not-found (nonexistent workspace → 404 `not_found`
			// from the workspace-access middleware) is terminal, not
			// transient — show the "workspace not found" state, with a link to
			// the caller's workspaces, rather than a Retry loop that can never
			// succeed (BUG-2025, BUG-4472). Any OTHER thrown error (network / 5xx / 429) is
			// transient: surface an error + Retry state instead of the flat
			// empty state. A silent poll that fails while `dashboard`
			// already holds data for the CURRENT workspace leaves it in
			// place — the error branch is gated on `dashboardSlug === wsSlug`
			// in the template, so a background poll blip never clobbers the
			// live board (and stale data from a previous workspace never
			// masks a failed load of the new one).
			if (err instanceof PadApiError && err.code === 'not_found') {
				// Terminal: drop any stale dashboard for this route so the
				// not-found state shows instead of a workspace that's since
				// been deleted/revoked lingering on screen.
				dashboard = null;
				dashboardSlug = null;
				dashError = null;
				notFoundSlug = slug;
			} else {
				// `notFoundSlug` is left as it is: a transient failure says
				// nothing new about access, so a poll blip must not turn the
				// not-found state into a Retry that can only 404 again.
				dashError = err instanceof Error ? err : new Error('Failed to load dashboard');
			}
		} finally {
			// Only the latest load owns the loading flag. DELIBERATELY NOT
			// identity-gated, the library's asymmetry (#1378): a load that lost
			// its identity has already dropped out above with the board empty,
			// and the keyed effect's reload sets `loading` for itself. Gating
			// this on the identity would pin the skeleton for ever on any path
			// where that reload does not come, and a pinned skeleton is the
			// worse failure — it is #1372's latch in a different costume.
			if (seq === dashLoadSeq) loading = false;
		}
	}

	let totalItems = $derived(dashboard?.summary.total_items ?? 0);
	// The header's create buttons offer only collections the caller may create
	// in, grant-aware (BUG-3258); the server refuses the rest.
	let firstCollection = $derived(collections.filter(c => !c.is_system && c.slug !== 'tasks' && workspaceStore.canEditCollection(c.id)).sort((a, b) => a.sort_order - b.sort_order)[0]);
	let hasTasksCollection = $derived(collections.some(c => c.slug === 'tasks' && workspaceStore.canEditCollection(c.id)));
	// A workspace with no user-facing collections (only system ones, or none)
	// has no manual path to create anything from the board. Drives the
	// web-only escape hatch on the skipped-onboarding board (TASK-1856).
	let hasUserCollections = $derived(collections.some(c => !c.is_system));

	// statusColor imported from #lib/utils/fieldColors.ts (canonical palette).

	// priorityColor imported from #lib/utils/fieldColors.ts (canonical palette).

	// A collection card's item count and completion bar. The count is every
	// item (the summary's totals). The bar judges each status by the
	// collection's own done rule (childProgress.statusState; it used a
	// hardcoded done list), with abandoned items out of both numbers, and a
	// REFERENCE collection (PLAN-3535) has no bar at all: its items do not
	// finish as work.
	function collProgress(coll: Collection): { total: number; done: number; pct: number; counted: number; work: boolean } {
		const breakdown = dashboard?.summary.by_collection[coll.name] ?? dashboard?.summary.by_collection[coll.slug] ?? {};
		let total = 0, done = 0, counted = 0;
		for (const [status, count] of Object.entries(breakdown)) {
			total += count;
			const state = statusState(coll, status);
			if (state === 'out') continue;
			counted += count;
			if (state === 'done') done += count;
		}
		return { total, done, counted, pct: counted > 0 ? Math.round((done / counted) * 100) : 0, work: collectionTracksWork(coll) };
	}

	function activityVerb(action: string): string {
		switch (action) {
			case 'created': return 'Created';
			case 'updated': return 'Updated';
			case 'archived': return 'Archived';
			case 'restored': return 'Restored';
			case 'reordered': return 'Reordered';
			case 'field_changed': return 'Changed';
			default: return action;
		}
	}



	function attentionIcon(type: string): string {
		if (type === 'overdue') return '\u23f0';
		if (type === 'stalled') return '\u26a0';
		if (type === 'blocked') return '\u26d4';
		if (type === 'plan_complete' || type === 'plan_completion' || type === 'phase_complete' || type === 'phase_completion') return '\ud83c\udf89';
		if (type === 'orphaned_task' || type === 'orphaned') return '\ud83d\udd17';
		return '?';
	}

	function activityIcon(action: string): string {
		if (action === 'created') return '+';
		if (action === 'updated' || action === 'field_changed') return '\u2022';
		if (action === 'archived') return '\u2212';
		if (action === 'restored') return '\u21ba';
		if (action === 'reordered') return '\u2195';
		return '\u2022';
	}

	// Renders the change string as TEXT, so it needs the same suppression the
	// pill surfaces get — otherwise a legacy notes blob shows here as a wall
	// of Go map literal (BUG-2628).
	function parseActivityChanges(metadata?: string): string {
		if (!metadata) return '';
		try {
			const meta = JSON.parse(metadata);
			return formatChangesForDisplay(meta.changes);
		} catch {
			return '';
		}
	}
</script>

{#snippet showAllButton(total: number, expanded: boolean, toggle: () => void)}
	<button type="button" class="show-all-btn" aria-expanded={expanded} onclick={toggle}>
		{expanded ? 'Show fewer' : `Show all (${total})`}
	</button>
{/snippet}

{#snippet upNext(suggestions: DashboardResponse['suggested_next'])}
	{#if suggestions.length > 0}
		<section class="section dual-section">
			<div class="dual-col">
				<div class="section-header">
					<span class="section-label">Up Next</span>
				</div>
				<div class="suggested-list">
					<!-- Keyed by POSITION (BUG-3538): item_slug is not unique here. Two
					     fired reminders on one item are two entries by design, and a
					     duplicate key throws during render, which left the whole
					     dashboard on its skeleton. The list is three static rows. -->
					{#each suggestions.slice(0, 3) as sug, i (i)}
						<div class="suggested-card">
							<span class="sug-num">{i + 1}</span>
							<div class="sug-content">
								<a href="/{username}/{wsSlug}/{sug.collection}/{sug.item_ref ?? sug.item_slug}" class="sug-title">{sug.item_title}</a>
								<span class="sug-reason">{sug.reason}</span>
							</div>
						</div>
					{/each}
				</div>
			</div>
		</section>
	{/if}
{/snippet}

<div class="dashboard">
	{#if loading}
		<div class="skeleton-dashboard">
			<div class="skeleton-header">
				<div class="skeleton-line" style="width: 200px; height: 28px;"></div>
				<div class="skeleton-line" style="width: 60px; height: 16px;"></div>
			</div>
			<div class="skeleton-grid">
				{#each Array(4) as _, i (i)}
					<div class="skeleton-card">
						<div class="skeleton-line" style="width: 60%; height: 14px;"></div>
						<div class="skeleton-line" style="width: 80%; height: 12px;"></div>
						<div class="skeleton-line" style="width: 100%; height: 4px;"></div>
					</div>
				{/each}
			</div>
		</div>
	{:else if dashboard && dashboardSlug === wsSlug}
		{#if !workspaceStore.currentMembership?.support_view && needsOnboarding && !onboardingDismissed}
			<!--
				Launchpad render-mode (PLAN-1847 Phase 2 / TASK-1852). While
				needs_onboarding is true and not dismissed, the workspace renders
				as a dedicated setup launchpad INSTEAD of the empty board (which
				reads as broken, not new). Dismissing ("Skip setup") falls through
				to the normal board with a reshow affordance. The flag flips to
				false on the first real item, swapping back to the board.
			-->
			<OnboardingLaunchpad
				workspaceName={workspaceStore.current?.name ?? wsSlug}
				agentActive={dashboard.has_agent_activity}
				onconnect={() => (connectOpen = true)}
				ondismiss={dismissOnboarding}
			/>
		{:else}
		<!-- 1. Header -->
		<header class="dash-header">
			<div class="dash-header-left">
				<h1><bdi>{workspaceStore.current?.name ?? wsSlug}</bdi></h1>
				<span class="item-count">{totalItems} item{totalItems !== 1 ? 's' : ''}</span>
				<!-- TASK-2201 (C90): an outage was invisible here; the board kept
				     rendering with no staleness cue while its poll failed silently. -->
				<SSEStatusIndicator compact />
			</div>
			{#if !captureInBottomBar}
				<div class="dash-header-actions">
					{#if firstCollection}
						<Button variant="secondary" onclick={() => uiStore.requestQuickAdd(firstCollection.slug)}>{firstCollection.icon} New {singularCollectionName(firstCollection.name)}</Button>
					{/if}
					{#if hasTasksCollection}
						<Button variant="primary" onclick={() => uiStore.requestQuickAdd('tasks')}>+ New Task</Button>
					{/if}
				</div>
			{/if}
		</header>

		<!-- Partial-import banner (TASK-896). -->
		<PartialImportBanner
			slug={wsSlug}
			status={workspaceStore.current?.slug === wsSlug ? workspaceStore.current?.import_status : undefined}
			{isOwner}
			deleteHref="/{username}/{wsSlug}/settings#danger"
		/>

		<!-- Degraded-load banner (BUG-2014). When one or more best-effort
			dashboard sub-queries failed server-side, the response still returns
			200 with the sections that loaded, but `degraded` is set so the
			affected sections aren't misread as genuinely empty. -->
		{#if dashboard.degraded}
			<div class="degraded-banner" role="status">
				<span class="degraded-icon">⚠</span>
				<span>
					Some dashboard data couldn't be loaded and may be incomplete.
					{#if dashboard.degraded_sections && dashboard.degraded_sections.length > 0}
						<span class="degraded-sections">Affected: {dashboard.degraded_sections.join(', ')}.</span>
					{/if}
					Try refreshing.
				</span>
			</div>
		{/if}

		<!-- 2. Onboarding nudge (IDEA-1516 §3 / TASK-1530) -->
		<!--
			Single banner triggered by `dashboard.needs_onboarding`. The
			pre-IDEA-1516 design split this into two banners — an
			OnboardingIdeaBanner gated on the seeded primary entry
			(IDEA-1 / BACK-1 / FEAT-1) plus an OnboardingChecklist gated
			on totalItems === 0. Both were wired to retired signals
			(seed-item pattern from PLAN-1496, item-count heuristic
			predating needs_onboarding) and produced two competing CTAs
			in the same screen. The new banner reads the canonical
			AgentBootstrap.NeedsOnboarding signal (mirrored onto the
			dashboard response by TASK-1530's backend change) and
			delegates "Connect agent →" to the workspace's already-mounted
			ConnectWorkspaceModal — same modal the Phase F auto-open hook
			and ConnectBanner use.
		-->
		{#if !workspaceStore.currentMembership?.support_view && needsOnboarding && onboardingDismissed}
			{#if isOwner && !hasUserCollections}
				<!--
					Web-only escape hatch (TASK-1856). A user who skipped the
					launchpad on a still-empty workspace has no manual path to
					create anything from the board (collections live behind
					Settings). Offer a direct "create a collection" affordance so
					declining an agent isn't a dead end — owner-gated to match the
					server's create-collection boundary, with a reshow link back to
					the launchpad. Hidden once any user collection exists.
				-->
				<div class="empty-escape">
					<span class="empty-escape-icon" aria-hidden="true">📋</span>
					<div class="empty-escape-body">
						<p class="empty-escape-title">Your workspace is empty</p>
						<p class="empty-escape-text">
							Connect an agent and say <strong>set up my workspace</strong> to
							have it set up for you — or create your first collection by hand.
						</p>
						<div class="empty-escape-actions">
							<Button variant="primary" onclick={() => (showCreateCollection = true)}>+ Create a collection</Button>
							<Button variant="secondary" onclick={showOnboarding}>Show setup guide</Button>
						</div>
					</div>
				</div>
			{:else}
				<!--
					Reshow affordance for users who skipped the launchpad. Clicking
					restores the launchpad render-mode (clears the dismissed flag).
				-->
				<div class="onboarding-reshow">
					<button class="reshow-btn" onclick={showOnboarding}>Show setup guide</button>
				</div>
			{/if}
		{/if}

		<!-- 2b. Needs Attention, first when it has anything (TASK-3588): the
		     daily question is "what needs me?", and it matters more as agents
		     produce work faster than people inspect it. Compact (capped, with
		     the same Show all toggle); absent when empty, which leaves the
		     rest of the layout exactly as before. -->
		{#if dashboard.attention.length > 0}
			<section class="section attention-first" data-testid="needs-attention">
				<div class="section-header">
					<span class="section-label">Needs Attention</span>
					<span class="section-badge">{dashboard.attention.length}</span>
				</div>
				<div class="attention-list">
					{#each visibleRows(attentionOrdered, caps.attention, attentionExpanded) as alert (`${alert.type}:${alert.item_slug}`)}
						<div class="attention-card">
							<span class="attention-icon">{attentionIcon(alert.type)}</span>
							<div class="attention-content">
								<a href="/{username}/{wsSlug}/{alert.collection}/{alert.item_ref ?? alert.item_slug}" class="attention-title">{alert.item_title}</a>
								<span class="attention-reason">{alert.reason}</span>
							</div>
						</div>
					{/each}
				</div>
				{#if dashboard.attention.length > caps.attention}
					{@render showAllButton(dashboard.attention.length, attentionExpanded, toggleAttention)}
				{/if}
			</section>
		{/if}

		<!-- Catch-up digest (TASK-3615): above Active Work, per DOC-3616. -->
		<CatchUpCard {username} {wsSlug} readOnly={!!workspaceStore.currentMembership?.support_view} />

		<!-- Up Next on a phone (TASK-5254): what to do next, before the inventory. -->
		{#if viewport.isPhone}{@render upNext(dashboard.suggested_next)}{/if}

		<!-- 3. Active Work -->
		{#if dashboard.active_items.length > 0}
			<section class="section">
				<div class="section-header">
					<span class="section-label">Active Work</span>
					<span class="section-badge">{dashboard.active_items.length}</span>
				</div>
				<div class="active-grid">
					{#each visibleRows(activeWork, activeWorkCap, activeWorkExpanded) as item (item.slug)}
						<!-- TWO RENDERERS, one defect. Both values are server projections
						     read BY NAME (`extractFieldValue`), so a retyped field arrives as
						     a stored item id (BUG-3067). The row carries its collection slug,
						     so the declared type is answerable here. This pair appears twice
						     on the page — active cards and starred cards — which is why the
						     enumeration is a grep and not a reading. -->
						{@const cardStatus = categoricalValueFor(collections, item, 'status', item.status)}
						{@const cardPriority = categoricalValueFor(collections, item, 'priority', item.priority)}
						<a href="/{username}/{wsSlug}/{item.collection_slug}/{item.item_ref ?? item.slug}" class="active-card" class:just-created={justCreatedSlugs.has(item.slug)}>
							{#if justCreatedSlugs.has(item.slug)}
								<span class="just-created-badge">✨ your agent just created this</span>
							{/if}
							<div class="active-card-top">
								{#if item.item_ref}
									<span class="active-ref">{item.item_ref}</span>
								{/if}
								<span class="active-icon">{item.collection_icon}</span>
							</div>
							<div class="active-title">{item.title}</div>
							<div class="active-card-bottom">
								{#if cardStatus}
									<span class="status-pill" style="background: color-mix(in srgb, {statusColor(cardStatus)} 15%, transparent); color: {statusColor(cardStatus)};">
										{cardStatus.replace(/-/g, ' ')}
									</span>
								{/if}
								{#if cardPriority}
									<span class="active-priority" style="--chip-c: {priorityColor(cardPriority)};">{cardPriority}</span>
								{/if}
								<span class="active-time" title={new Date(item.updated_at).toLocaleString()}>{relativeTime(item.updated_at)}</span>
							</div>
						</a>
					{/each}
				</div>
				{#if activeWork.length > activeWorkCap}
					{@render showAllButton(activeWork.length, activeWorkExpanded, () => (activeWorkExpanded = !activeWorkExpanded))}
				{/if}
			</section>
		{/if}

		<!-- Starred Items -->
		{#if dashboard.starred_items && dashboard.starred_items.length > 0}
			<section class="section">
				<div class="section-header">
					<span class="section-label">⭐ Starred</span>
					<span class="section-badge">{dashboard.starred_items.length}</span>
					<a href="/{username}/{wsSlug}/starred" class="section-link">View all</a>
				</div>
				<div class="active-grid">
					{#each visibleRows(dashboard.starred_items, caps.starred, starredExpanded) as item (item.slug)}
						<!-- TWO RENDERERS, one defect. Both values are server projections
						     read BY NAME (`extractFieldValue`), so a retyped field arrives as
						     a stored item id (BUG-3067). The row carries its collection slug,
						     so the declared type is answerable here. This pair appears twice
						     on the page — active cards and starred cards — which is why the
						     enumeration is a grep and not a reading. -->
						{@const cardStatus = categoricalValueFor(collections, item, 'status', item.status)}
						{@const cardPriority = categoricalValueFor(collections, item, 'priority', item.priority)}
						<a href="/{username}/{wsSlug}/{item.collection_slug}/{item.item_ref ?? item.slug}" class="active-card">
							<div class="active-card-top">
								{#if item.item_ref}
									<span class="active-ref">{item.item_ref}</span>
								{/if}
								<span class="active-icon">{item.collection_icon}</span>
							</div>
							<div class="active-title">{item.title}</div>
							<div class="active-card-bottom">
								{#if cardStatus}
									<span class="status-pill" style="background: color-mix(in srgb, {statusColor(cardStatus)} 15%, transparent); color: {statusColor(cardStatus)};">
										{cardStatus.replace(/-/g, ' ')}
									</span>
								{/if}
								{#if cardPriority}
									<span class="active-priority" style="--chip-c: {priorityColor(cardPriority)};">{cardPriority}</span>
								{/if}
							</div>
						</a>
					{/each}
				</div>
				{#if dashboard.starred_items.length > caps.starred}
					{@render showAllButton(dashboard.starred_items.length, starredExpanded, () => (starredExpanded = !starredExpanded))}
				{/if}
			</section>
		{/if}

		<!-- 4. Active Plans -->
		{#if dashboard.active_plans.length > 0}
			<section class="section">
				<div class="section-header">
					<span class="section-label">Active Plans</span>
				</div>
				<div class="plan-list">
					{#each visibleRows(dashboard.active_plans, caps.plans, plansExpanded) as plan (plan.slug)}
						<a href="/{username}/{wsSlug}/plans/{plan.ref ?? plan.slug}" class="plan-row">
							<span class="plan-title" title={plan.title}>{plan.title}</span>
							<div class="progress-bar">
								<div class="progress-fill" style="width: {plan.progress}%"></div>
							</div>
							<span class="plan-meta">{plan.done_count}/{plan.task_count} &middot; {plan.progress}%</span>
						</a>
					{/each}
				</div>
				{#if dashboard.active_plans.length > caps.plans}
					{@render showAllButton(dashboard.active_plans.length, plansExpanded, togglePlans)}
				{/if}
			</section>
		{/if}

		<!-- 5. Collections Grid -->
		<section class="section">
			<div class="section-header">
				<span class="section-label">Collections</span>
			</div>
			<div class="coll-grid">
				{#each collections as coll (coll.slug)}
					{@const breakdown = dashboard.summary.by_collection[coll.name] ?? dashboard.summary.by_collection[coll.slug] ?? {}}
					{@const prog = collProgress(coll)}
					<a href="/{username}/{wsSlug}/{coll.slug}" class="coll-card">
						<div class="coll-card-header">
							<span class="coll-card-name">
								{#if coll.icon}<span class="coll-icon">{coll.icon}</span>{/if}
								{coll.name}
							</span>
							<span class="coll-card-count">{prog.total}</span>
						</div>
						<div class="coll-statuses">
							{#if Object.keys(breakdown).length > 0}
								{#each Object.entries(breakdown) as [status, count] (status)}
									<span class="coll-status-item">
										<span class="coll-status-dot" style="background: {statusColor(status)};"></span>
										<span class="coll-status-count">{count}</span>
										<span class="coll-status-name">{status.replace(/-/g, ' ')}</span>
									</span>
								{/each}
							{:else}
								<span class="coll-status-empty">No items yet</span>
							{/if}
						</div>
						{#if prog.work}
							<div class="coll-progress-bar">
								<div class="coll-progress-fill" style="width: {prog.pct}%"></div>
							</div>
						{/if}
					</a>
				{/each}
				{#if isOwner}
					<button
						type="button"
						class="coll-card coll-card-new"
						onclick={() => { showCreateCollection = true; }}
					>
						<div class="coll-card-header">
							<span class="coll-card-name">
								<span class="coll-icon">+</span>
								New Collection
							</span>
						</div>
						<div class="coll-statuses">
							<span class="coll-status-empty">Create a custom collection</span>
						</div>
					</button>
				{/if}
			</div>
		</section>

		<!-- 6. Up Next. Needs Attention, when it has anything, renders first
		     (TASK-3588); with it empty this row is what it always was. On a phone
		     it is above, after the catch-up card. -->
		{#if !viewport.isPhone}{@render upNext(dashboard.suggested_next)}{/if}

		<!-- 7. Recent Activity -->
		{#if dashboard.recent_activity.length > 0}
			<section class="section">
				<div class="section-header">
					<span class="section-label">Recent Activity</span>
					<a href="/{username}/{wsSlug}/activity" class="section-link">View all</a>
				</div>
				<div class="activity-list">
					{#each visibleRows(recentActivity, caps.activity, activityExpanded) as activity, i (i)}
						{@const changes = parseActivityChanges(activity.metadata)}
						{@const agentName = agentNameFromMetadata(activity.metadata)}
						<div class="activity-row">
							{#if activity.actor === 'agent'}
								<!-- `named` drops the badge's uppercasing: the generic "agent" is a
								     CATEGORY word and reads as a chip, but a stamped name is a name,
								     and upper-casing it would make `Wren` and `wren` identical —
								     breaking the verbatim contract in CSS. Humans already get this
								     treatment (the .actor-name span below is never transformed). -->
								<bdi
									class="actor-badge agent"
									class:named={agentName}
									title={agentName}>{agentName ?? 'agent'}</bdi
								>
							{:else if activity.actor_name}
								<bdi class="actor-name">{activity.actor_name}</bdi>
							{:else if activity.source === 'cli'}
								<span class="actor-badge cli">cli</span>
							{/if}
							<span class="activity-dot" style="color: {activity.action === 'created' ? 'var(--accent-green)' : activity.action === 'archived' ? 'var(--text-muted)' : 'var(--status-blue)'};">{activityIcon(activity.action)}</span>
							<span class="activity-verb">{activityVerb(activity.action)}</span>
							{#if activity.reorder_count}
								<!-- one entry for a whole reorder batch (TASK-3517) -->
								<span class="activity-item">{activity.reorder_count} items</span>
							{:else}
							{#if activity.item_ref}
								<span class="activity-ref">{activity.item_ref}</span>
							{/if}
							{#if activity.item_title}
								<a href="/{username}/{wsSlug}/{activity.collection_slug}/{activity.item_ref ?? activity.item_slug}" class="activity-item">{activity.item_title}</a>
							{/if}
							{/if}
							{#if changes}
								<span class="activity-changes">{changes}</span>
							{/if}
							<span class="activity-time" title={new Date(activity.created_at).toLocaleString()}>{relativeTime(activity.created_at)}</span>
						</div>
					{/each}
				</div>
				{#if recentActivity.length > caps.activity}
					{@render showAllButton(recentActivity.length, activityExpanded, () => (activityExpanded = !activityExpanded))}
				{/if}
			</section>
		{/if}
		{/if}
	{:else if wsSlug && notFoundSlug === wsSlug}
		<!-- 404 `not_found`: the workspace doesn't exist or this account can't
		     open it (BUG-4472). Terminal, so no Retry; the link is the way out,
		     since on mobile no other chrome renders without a workspace. -->
		<div class="dash-not-found">
			<div class="dash-error-icon">🔒</div>
			<h2>Workspace not found</h2>
			<p>
				This workspace doesn't exist, or {authStore.user?.email ?? 'your account'} doesn't have access to it.
			</p>
			<a class="dash-not-found-link" href="/">Go to your workspaces</a>
		</div>
	{:else if dashError}
		<!-- Transient dashboard load failure (network / 5xx / 429) —
		     NOT an empty workspace (BUG-2025). Offer a Retry instead of
		     the flat "No dashboard data available." message that reads
		     as "nothing here". -->
		<div class="dash-error">
			<div class="dash-error-icon">⚠️</div>
			<h2>Couldn't load the dashboard</h2>
			<p>Something went wrong while loading. It may be a temporary network or server issue.</p>
			<Button variant="primary" onclick={() => { if (wsSlug) load(wsSlug); }}>Retry</Button>
		</div>
	{:else}
		<div class="loading">No dashboard data available.</div>
	{/if}
</div>

<!--
	Mount the connect modal unconditionally at the page root so it
	survives re-renders of the conditional onboarding block above —
	closing the modal must not be entangled with that branch's state.
-->
<ConnectWorkspaceModal
	bind:open={connectOpen}
	serverUrl={typeof window !== 'undefined' ? window.location.origin : ''}
	workspaceSlug={wsSlug}
	workspaceName={workspaceStore.current?.name ?? ''}
	mcpPublicUrl={authStore.mcpPublicUrl}
	mcpAuth={authStore.mcpAuth}
/>

{#if wsSlug}
	<!--
		Mount unconditionally (gated on wsSlug, not isOwner) so an owner editing
		the modal isn't unmounted mid-edit when the 30s dashboard poll or a sync
		signal calls load() → workspaceStore.setCurrent(). That call used to
		transiently clear currentMembership and flip isOwner false until /me
		resolved; TASK-2988 stopped it for a workspace already answered, and
		found the same unmount-mid-edit defect at four sites that had NOT been
		written this way. This mount stays unconditional regardless — it does
		not depend on the store's guarantee.
		The trigger button is owner-gated above; this matches Sidebar.svelte's
		pattern, and the server-side owner check (handlers_collections.go:48)
		remains the enforcement boundary.
	-->
	<CreateCollectionModal
		open={showCreateCollection}
		{wsSlug}
		oncreated={() => {
			showCreateCollection = false;
			// Refresh dashboard-local data (summary + collections grid) AND
			// the shared collectionStore the Sidebar/quick-add read from,
			// matching Sidebar.svelte's create-flow pattern.
			load(wsSlug, true);
			collectionStore.loadCollections(wsSlug);
		}}
		onclose={() => { showCreateCollection = false; }}
	/>
{/if}

<style>
	/* ── Layout ─────────────────────────────────────────────────────────── */
	.dashboard {
		max-width: var(--content-max-width);
		margin: 0 auto;
		padding: var(--space-8) var(--space-6);
	}
	.loading {
		text-align: center;
		padding-top: 20vh;
		color: var(--text-muted);
	}
	/* Transient dashboard load failure state (BUG-2025), and the
	   not-found state (BUG-4472), which shares its layout. */
	.dash-error,
	.dash-not-found {
		text-align: center;
		padding-top: 15vh;
		color: var(--text-secondary);
		display: flex;
		flex-direction: column;
		align-items: center;
		gap: var(--space-3);
	}
	.dash-error-icon {
		font-size: 2em;
	}
	.dash-error h2,
	.dash-not-found h2 {
		font-size: 1.2em;
		font-weight: 700;
		color: var(--text-primary);
	}
	.dash-error p,
	.dash-not-found p {
		color: var(--text-muted);
		max-width: 32em;
	}
	/* Matches Button's primary variant; Button renders a <button>, and this
	   is a navigation, so it stays a real link. */
	.dash-not-found-link {
		display: inline-flex;
		align-items: center;
		padding: 6px 14px;
		font-size: calc(13px * var(--text-scale, 1));
		line-height: 1.5;
		border-radius: var(--radius);
		background: var(--accent-primary-strong, var(--accent-primary));
		color: var(--text-on-accent);
		font-weight: 600;
		text-decoration: none;
	}
	.dash-not-found-link:hover {
		filter: brightness(1.08);
	}
	.dash-not-found-link:focus-visible {
		outline: 2px solid color-mix(in srgb, var(--accent-primary) 65%, transparent);
		outline-offset: 2px;
	}

	/* ── Header ─────────────────────────────────────────────────────────── */
	.dash-header {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-4);
		margin-bottom: var(--space-8);
		flex-wrap: wrap;
	}
	.dash-header-left {
		display: flex;
		max-width: 100%;
		flex-wrap: wrap;
		align-items: baseline;
		gap: var(--space-3);
	}
	.dash-header h1 {
		overflow-wrap: anywhere;
		font-size: 1.6em;
		font-weight: 700;
	}
	.item-count {
		font-size: 0.55em;
		font-weight: 600;
		color: var(--text-muted);
		background: var(--bg-tertiary);
		border-radius: 99px;
		padding: 2px 9px;
		font-variant-numeric: tabular-nums;
	}
	.dash-header-actions {
		display: flex;
		gap: var(--space-2);
	}

	/* ── Onboarding ─────────────────────────────────────────────────────── */
	.onboarding-reshow {
		margin-bottom: var(--space-4);
	}
	.reshow-btn {
		background: none;
		border: 1px dashed var(--border);
		color: var(--text-muted);
		font-size: 0.85em;
		cursor: pointer;
		padding: var(--space-2) var(--space-4);
		border-radius: var(--radius);
		transition: color 0.15s, border-color 0.15s;
	}
	.reshow-btn:hover {
		color: var(--text-primary);
		border-color: var(--text-muted);
	}

	/* Web-only escape hatch (TASK-1856) — manual start for users who skip the
	   agent flow on an empty workspace. */
	.empty-escape {
		display: flex;
		align-items: flex-start;
		gap: var(--space-3);
		margin-bottom: var(--space-4);
		padding: var(--space-4);
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
	}
	.empty-escape-icon {
		font-size: 1.4em;
		line-height: 1.2;
		flex-shrink: 0;
	}
	.empty-escape-body {
		flex: 1;
		min-width: 0;
		display: flex;
		flex-direction: column;
		gap: var(--space-2);
	}
	.empty-escape-title {
		margin: 0;
		font-size: 0.95em;
		font-weight: 600;
		color: var(--text-primary);
	}
	.empty-escape-text {
		margin: 0;
		font-size: 0.85em;
		line-height: 1.45;
		color: var(--text-secondary);
	}
	.empty-escape-actions {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-2);
		margin-top: var(--space-1);
	}

	/* ── Section headers ────────────────────────────────────────────────── */
	.section {
		margin-bottom: var(--space-8);
	}
	.degraded-banner {
		display: flex;
		align-items: flex-start;
		gap: var(--space-2);
		padding: var(--space-3) var(--space-4);
		margin-bottom: var(--space-4);
		border: 1px solid var(--accent-amber);
		border-radius: var(--radius);
		background: color-mix(in srgb, var(--accent-amber) 12%, transparent);
		color: var(--text-secondary);
		font-size: 0.85em;
		line-height: 1.4;
	}
	.degraded-icon {
		color: var(--accent-amber);
		flex-shrink: 0;
	}
	.degraded-sections {
		color: var(--text-muted);
	}
	.section-header {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		margin-bottom: var(--space-4);
	}
	.section-label {
		font-size: 0.8em;
		font-weight: 600;
		text-transform: uppercase;
		letter-spacing: 0.06em;
		color: var(--text-muted);
	}
	.section-badge {
		font-size: 0.7em;
		background: var(--bg-tertiary);
		padding: 2px 8px;
		border-radius: 10px;
		color: var(--text-secondary);
	}
	.section-link {
		font-size: 0.8em;
		color: var(--accent-blue);
		text-decoration: none;
		margin-left: auto;
	}
	.section-link:hover {
		text-decoration: underline;
	}

	/* ── Active Work cards ──────────────────────────────────────────────── */
	.active-grid {
		display: grid;
		grid-template-columns: repeat(2, 1fr);
		gap: var(--space-3);
	}
	.active-card {
		display: block;
		padding: var(--space-3) var(--space-4);
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-left: 3px solid var(--accent-amber);
		border-radius: var(--radius);
		text-decoration: none;
		color: inherit;
		transition: border-color 0.15s, background 0.15s;
	}
	.active-card:hover {
		border-left-color: var(--accent-blue);
		border-color: var(--accent-blue);
		background: var(--bg-hover);
		text-decoration: none;
	}
	/* Sprint-to-aha highlight (TASK-1853): the first agent-created item(s)
	   surfaced live as the launchpad handed off to the board. */
	.active-card.just-created {
		border-left-color: var(--accent-blue);
		border-color: color-mix(in srgb, var(--accent-blue) 45%, var(--border));
		background: color-mix(in srgb, var(--accent-blue) 6%, var(--bg-secondary));
	}
	.just-created-badge {
		display: inline-block;
		margin-bottom: var(--space-1);
		font-size: 0.72em;
		font-weight: 600;
		color: var(--accent-blue);
	}
	.active-card-top {
		display: flex;
		align-items: center;
		justify-content: space-between;
		margin-bottom: var(--space-1);
	}
	.active-ref {
		font-family: var(--font-mono);
		font-size: 0.75em;
		color: var(--text-muted);
	}
	.active-icon {
		font-size: 1em;
	}
	.active-title {
		font-weight: 600;
		font-size: 0.95em;
		color: var(--text-primary);
		margin-bottom: var(--space-2);
		line-height: 1.3;
	}
	.active-card-bottom {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		flex-wrap: wrap;
	}
	.status-pill {
		display: inline-flex;
		font-size: 0.75em;
		padding: 2px 10px;
		border-radius: 10px;
		white-space: nowrap;
		text-transform: capitalize;
	}
	/* Chip treatment (PLAN-2290): tinted pill, not bare colored text. */
	.active-priority {
		font-size: 0.72em;
		font-weight: 500;
		text-transform: capitalize;
		padding: 1px 6px;
		border-radius: 6px;
		background: color-mix(in srgb, var(--chip-c, var(--accent-gray)) var(--chip-alpha, 16%), transparent);
		color: color-mix(in srgb, var(--chip-c, var(--accent-gray)) var(--chip-text-mix, 100%), #000);
	}
	.active-time {
		font-size: 0.75em;
		color: var(--text-muted);
		margin-left: auto;
	}

	/* ── Active Plans ──────────────────────────────────────────────────── */
	.plan-list {
		display: flex;
		flex-direction: column;
		gap: var(--space-2);
	}
	.plan-row {
		display: flex;
		align-items: center;
		gap: var(--space-3);
		padding: var(--space-3) var(--space-4);
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		text-decoration: none;
		color: inherit;
		transition: border-color 0.15s, background 0.15s;
	}
	.plan-row:hover {
		border-color: var(--accent-blue);
		text-decoration: none;
	}
	.plan-title {
		font-weight: 600;
		font-size: 0.9em;
		color: var(--text-primary);
		/* BUG-3440: a long title shrinks and clips with an ellipsis instead of
		   pushing the row (and the page) wider; the full text is in its title
		   attribute for hover. min-width: 0 is what lets a flex item shrink
		   below its content. */
		flex: 0 1 auto;
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.progress-bar {
		flex: 1;
		min-width: 48px;
		height: 6px;
		background: var(--bg-tertiary);
		border-radius: 3px;
		overflow: hidden;
	}
	.progress-fill {
		height: 100%;
		background: var(--accent-green);
		border-radius: 3px;
		transition: width 0.3s ease;
	}
	.plan-meta {
		font-size: 0.8em;
		color: var(--text-secondary);
		white-space: nowrap;
		min-width: 80px;
		text-align: right;
		flex-shrink: 0;
	}
	/* On a phone the title takes its own line, so the bar and the counts are
	   not squeezed to nothing beside it (BUG-3440). */
	@media (max-width: 480px) {
		.plan-row {
			flex-wrap: wrap;
		}
		.plan-title {
			flex-basis: 100%;
		}
	}

	/* ── Collections Grid ───────────────────────────────────────────────── */
	.coll-grid {
		display: grid;
		grid-template-columns: repeat(auto-fill, minmax(200px, 1fr));
		gap: var(--space-3);
	}
	.coll-card {
		display: flex;
		flex-direction: column;
		gap: var(--space-2);
		padding: 14px;
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		text-decoration: none;
		color: inherit;
		transition: border-color 0.15s, background 0.15s;
	}
	.coll-card:hover {
		border-color: var(--accent-blue);
		text-decoration: none;
	}
	.coll-card-header {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-2);
	}
	.coll-card-name {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		font-weight: 600;
		font-size: 0.92em;
		color: var(--text-primary);
	}
	.coll-icon {
		font-size: 1.05em;
	}
	.coll-card-count {
		font-size: 1.3em;
		font-weight: 700;
		color: var(--text-muted);
		line-height: 1;
	}
	.coll-statuses {
		display: flex;
		flex-wrap: wrap;
		gap: 4px 8px;
	}
	.coll-status-item {
		display: inline-flex;
		align-items: center;
		gap: 4px;
		font-size: 0.75em;
		color: var(--text-muted);
	}
	.coll-status-dot {
		display: inline-block;
		width: 7px;
		height: 7px;
		border-radius: 50%;
		flex-shrink: 0;
	}
	.coll-status-count {
		font-weight: 600;
		color: var(--text-secondary);
	}
	.coll-status-name {
		text-transform: capitalize;
	}
	.coll-status-empty {
		font-size: 0.78em;
		color: var(--text-muted);
		font-style: italic;
	}
	.coll-progress-bar {
		height: 4px;
		background: var(--bg-tertiary);
		border-radius: 2px;
		overflow: hidden;
		margin-top: auto;
	}
	.coll-progress-fill {
		height: 100%;
		background: var(--accent-green);
		border-radius: 2px;
		transition: width 0.3s ease;
	}
	.coll-card-new {
		border-style: dashed;
		opacity: 0.6;
		transition: opacity 0.15s, border-color 0.15s;
		justify-content: center;
	}
	.coll-card-new:hover {
		opacity: 1;
	}
	/* Reset <button> defaults so the trigger card matches its sibling <a> cards. */
	button.coll-card-new {
		font: inherit;
		text-align: left;
		cursor: pointer;
		width: 100%;
	}

	/* ── Dual section (Attention + Up Next) ─────────────────────────────── */
	.dual-section {
		display: grid;
		grid-template-columns: 1fr 1fr;
		gap: var(--space-6);
	}
	.dual-col {
		min-width: 0;
	}

	/* ── Attention ──────────────────────────────────────────────────────── */
	.show-all-btn {
		margin-top: var(--space-2, 8px);
		background: none;
		border: none;
		padding: 4px 0;
		color: var(--accent-primary);
		font-size: 0.85em;
		cursor: pointer;
	}
	.show-all-btn:hover {
		text-decoration: underline;
	}
	.attention-list {
		display: flex;
		flex-direction: column;
		gap: var(--space-2);
	}
	.attention-card {
		display: flex;
		align-items: flex-start;
		gap: var(--space-3);
		padding: var(--space-3) var(--space-4);
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-left: 3px solid var(--accent-amber);
		border-radius: var(--radius);
	}
	.attention-icon {
		flex-shrink: 0;
		font-size: 1em;
	}
	.attention-content {
		display: flex;
		flex-direction: column;
		gap: 2px;
		min-width: 0;
	}
	.attention-title {
		font-weight: 600;
		font-size: 0.9em;
		color: var(--text-primary);
		text-decoration: none;
	}
	.attention-title:hover {
		color: var(--accent-blue);
		text-decoration: underline;
	}
	.attention-reason {
		font-size: 0.78em;
		color: var(--text-muted);
	}

	/* ── Suggested / Up Next ────────────────────────────────────────────── */
	.suggested-list {
		display: flex;
		flex-direction: column;
		gap: var(--space-2);
	}
	.suggested-card {
		display: flex;
		align-items: flex-start;
		gap: var(--space-3);
		padding: var(--space-3) var(--space-4);
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
	}
	.sug-num {
		width: 22px;
		height: 22px;
		display: flex;
		align-items: center;
		justify-content: center;
		font-size: 0.75em;
		font-weight: 700;
		background: var(--bg-tertiary);
		color: var(--text-muted);
		border-radius: 50%;
		flex-shrink: 0;
	}
	.sug-content {
		display: flex;
		flex-direction: column;
		gap: 2px;
		min-width: 0;
	}
	.sug-title {
		font-weight: 600;
		font-size: 0.9em;
		color: var(--text-primary);
		text-decoration: none;
	}
	.sug-title:hover {
		color: var(--accent-blue);
		text-decoration: underline;
	}
	.sug-reason {
		font-size: 0.78em;
		color: var(--text-muted);
	}

	/* ── Recent Activity ────────────────────────────────────────────────── */
	.activity-list {
		display: flex;
		flex-direction: column;
	}
	.activity-row {
		display: flex;
		align-items: baseline;
		gap: var(--space-2);
		padding: var(--space-2) var(--space-3);
		font-size: 0.85em;
		border-radius: var(--radius-sm);
		transition: background 0.15s;
	}
	.activity-row:hover {
		background: var(--bg-secondary);
	}
	.activity-dot {
		font-size: 0.9em;
		font-weight: 700;
		flex-shrink: 0;
		width: 14px;
		text-align: center;
	}
	.activity-verb {
		white-space: nowrap;
		color: var(--text-secondary);
	}
	.activity-ref {
		font-family: var(--font-mono);
		font-size: 0.8em;
		color: var(--text-muted);
		white-space: nowrap;
	}
	.activity-item {
		font-weight: 600;
		color: var(--text-primary);
		text-decoration: none;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.activity-item:hover {
		color: var(--accent-blue);
		text-decoration: underline;
	}
	.activity-time {
		color: var(--text-muted);
		font-size: 0.9em;
		margin-left: auto;
		white-space: nowrap;
		flex-shrink: 0;
	}
	.actor-badge {
		font-size: 0.7em;
		font-weight: 600;
		text-transform: uppercase;
		letter-spacing: 0.05em;
		padding: 1px 6px;
		border-radius: 3px;
		flex-shrink: 0;
	}
	.actor-badge.agent {
		background: color-mix(in srgb, var(--accent-purple) 15%, transparent);
		color: var(--accent-purple);
	}
	/* A stamped agent name is a name, not a category word — see the markup.
	   Bounded because the badge is `flex-shrink: 0` and the name is arbitrary
	   client-supplied text, not one of the fixed words this badge used to
	   hold. 24ch matches the activity page's badge, where the reasoning for
	   the number and what it does not cover is written out. */
	.actor-badge.named {
		text-transform: none;
		letter-spacing: normal;
		max-width: 24ch;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.actor-badge.cli {
		background: color-mix(in srgb, var(--accent-blue) 15%, transparent);
		color: var(--accent-blue);
	}
	.actor-name {
		font-size: 0.8em;
		font-weight: 600;
		color: var(--text-secondary);
		white-space: nowrap;
		flex-shrink: 0;
	}
	.activity-changes {
		font-size: 0.75em;
		color: var(--text-muted);
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
		max-width: 200px;
	}

	/* ── Skeleton loader ────────────────────────────────────────────────── */
	.skeleton-dashboard {
		max-width: var(--content-max-width);
		margin: 0 auto;
		padding: var(--space-8) var(--space-6);
	}
	.skeleton-header {
		display: flex;
		align-items: baseline;
		gap: var(--space-3);
		margin-bottom: var(--space-8);
	}
	.skeleton-grid {
		display: grid;
		grid-template-columns: repeat(auto-fill, minmax(200px, 1fr));
		gap: var(--space-3);
	}
	.skeleton-card {
		display: flex;
		flex-direction: column;
		gap: var(--space-3);
		padding: 14px;
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
	}
	.skeleton-line {
		border-radius: var(--radius-sm);
		background: var(--bg-tertiary);
		animation: skeleton-pulse 1.5s ease-in-out infinite;
	}
	@keyframes skeleton-pulse {
		0%, 100% { opacity: 0.5; }
		50% { opacity: 1; }
	}

	/* ── Responsive ─────────────────────────────────────────────────────── */
	@media (max-width: 768px) {
		.active-grid {
			grid-template-columns: 1fr;
		}
		.dual-section {
			grid-template-columns: 1fr;
		}
		.dash-header {
			flex-direction: column;
			align-items: flex-start;
			gap: var(--space-3);
		}
		.coll-grid {
			grid-template-columns: repeat(auto-fill, minmax(160px, 1fr));
		}
	}

	/* ── Phones (TASK-5254) ─────────────────────────────────────────────── */
	/* The query is PHONE_MEDIA_QUERY in stores/breakpoint.svelte.ts. */
	@media (pointer: coarse) and (max-width: 640px), (pointer: coarse) and (max-height: 480px) {
		/* 44x44 tap areas. The negative margins give the extra height back to the
		   space around each control, which keeps clear of the next tap area. */
		.show-all-btn {
			display: flex;
			align-items: center;
			min-width: 44px;
			min-height: 44px;
			margin-top: 1px;
			margin-bottom: -12px;
		}
		.section-link {
			display: flex;
			align-items: center;
			justify-content: flex-end;
			min-width: 44px;
			min-height: 44px;
			margin-block: -14px;
		}
		/* Collections: icon, name and total, two to a row. */
		.coll-grid {
			grid-template-columns: repeat(2, minmax(0, 1fr));
			gap: var(--space-2);
		}
		.coll-card {
			justify-content: center;
			min-width: 0;
			min-height: 44px;
			padding: var(--space-2) var(--space-3);
		}
		.coll-card-name {
			display: block;
			min-width: 0;
			overflow: hidden;
			text-overflow: ellipsis;
			white-space: nowrap;
		}
		/* A fixed label with no count beside it: it wraps rather than being cut. */
		.coll-card-new .coll-card-name {
			white-space: normal;
		}
		.coll-statuses,
		.coll-progress-bar {
			display: none;
		}
		/* Activity rows fit 320px at the largest text: the title gives way
		   first, then the actor shortens. */
		.activity-row .activity-item {
			flex-shrink: 4;
		}
		.activity-row {
			padding-inline: 0;
		}
		.activity-row :is(.actor-name, .actor-badge) {
			flex-shrink: 1;
			min-width: 0;
			overflow: hidden;
			text-overflow: ellipsis;
			white-space: nowrap;
		}
	}
</style>
