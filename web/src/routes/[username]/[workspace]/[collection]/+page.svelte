<script lang="ts">
 import CalendarView from '#lib/components/collections/CalendarView.svelte';
 import CalendarFieldPicker from '#lib/components/calendar/CalendarFieldPicker.svelte';
 import { calendarFilters, type CalendarConfig } from '#lib/calendar/monthGrid.ts';
 import { loadCalendarConfig, storeCalendarConfig } from '#lib/collections/viewPersistence.ts';
	import { singularCollectionName } from '#lib/collections/singularName.ts';
	import { canPersistWorkspace } from '#lib/stores/workspacePersistence.ts';
	import { isRelationType } from '#lib/items/relationFieldTypes.ts';
	import { ownValue } from '#lib/utils/ownValue.ts';
	import { page, navigating } from '$app/state';
	import { browser } from '$app/env';
	import { goto, beforeNavigate, afterNavigate } from '$app/navigation';
	import { api, PadApiError, isPlanLimitError, isConflictOrNotFound } from '#lib/api/client.ts';
	import { showPlanLimitToast } from '#lib/billing/planLimitToast.ts';
	import type { BulkItemFailure, BulkItemsRequest, Collection, Item, PaneTarget, QuickAction, View, ViewConfig } from '#lib/types/index.ts';
	import type { ItemIndexRow } from '#lib/types/index.ts';
	import { parseSettings, parseFields, parseSchema, parseTags, getStatusOptions, itemUrlId, formatItemRef } from '#lib/types/index.ts';
	import { parseStoredSchema } from '#lib/types/index.ts';
	import { plansProgressToMap, fetchCollectionProgress } from '#lib/collections/progressMerge.ts';
	import { createRenameHealGate, resolveRenameNavTarget, resolveSyncRenameTarget } from '#lib/collections/renameNav.ts';
	import type { RenameHealStrand } from '#lib/collections/renameNav.ts';
	import { laneWriteValue, laneWriteRefusalMessage } from '#lib/collections/laneWriteValue.ts';
	import { summarizeBulkFailures, bulkToastMessage } from '#lib/collections/bulkFailureReason.ts';
	import { createDefaultFields } from '#lib/collections/createDefaults.ts';
	import { reorderedOptions } from '#lib/collections/reorderedOptions.ts';
	import { filterSummaryParts, filteredCountLabel, relationSummaryLabel } from '#lib/collections/filterSummary.ts';
	import PlanLimitPrompt from '#lib/components/billing/PlanLimitPrompt.svelte';
	import { blockedDraftMessage, draftCreateFields, draftTargets, lostLaneLabel, saveAllDrafts } from '#lib/collections/laneDrafts.ts';
	import BoardView from '#lib/components/collections/BoardView.svelte';
	import ListView from '#lib/components/collections/ListView.svelte';
	import TableView from '#lib/components/collections/TableView.svelte';
	import PaneHost from '#lib/components/collections/PaneHost.svelte';
	import FilterBar from '#lib/components/collections/FilterBar.svelte';
	import QuickActionsMenu from '#lib/components/common/QuickActionsMenu.svelte';
	import BottomSheet from '#lib/components/common/BottomSheet.svelte';
	import Menu from '#lib/components/common/Menu.svelte';
	import MenuItem from '#lib/components/common/MenuItem.svelte';
	import { viewport } from '#lib/stores/breakpoint.svelte.ts';
	import SSEStatusIndicator from '#lib/components/SSEStatusIndicator.svelte';
	import { onDestroy, onMount, untrack } from 'svelte';
	import { prefetchItemDetail } from '#lib/components/items/itemDetailLoader.ts';
	import { captureListAnchor, captureRowPlace, holdListAnchor, rowFinder, watchRowAnchor, type ListHandoff, type RowWatch } from '#lib/collections/listScrollHandoff.ts';
	import { sseService } from '#lib/services/sse.svelte.ts';
	import { syncService } from '#lib/services/sync.svelte.ts';
	import { toastStore } from '#lib/stores/toast.svelte.ts';
	import { titleLimitError } from '#lib/items/titleLimit.ts';
	import ShareDialog from '#lib/components/ShareDialog.svelte';
	import EditCollectionModal from '#lib/components/collections/EditCollectionModal.svelte';
	import Modal from '#lib/components/common/Modal.svelte';
	import { collectionStore } from '#lib/stores/collections.svelte.ts';
	import { uiStore } from '#lib/stores/ui.svelte.ts';
	import { chatSurface, navigated } from '#lib/stores/chatSurface.svelte.ts';
	import { currentSearch } from '#lib/utils/pageLocation.ts';
	import { titleStore } from '#lib/stores/title.svelte.ts';
	import { workspaceStore } from '#lib/stores/workspace.svelte.ts';
	import { planLaneOrder, persistReorder } from '#lib/collections/reorderPlan.ts';
	import {
		MoveHistory,
		checkStep,
		moveUndoChord,
		snapshotField,
		stepTargets,
		undoKeyTargetAllowed,
		type MoveRecord,
		type MoveStepDir,
	} from '#lib/collections/moveUndo.ts';
	import { sleep } from '#lib/utils/sleep.ts';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import { localIndex } from '#lib/stores/localIndex.svelte.ts';
	import { enterWorkspaceIndex } from '#lib/stores/workspaceIndexEntry.ts';
	import { onConnectivityRecovered } from '#lib/services/connectivity.svelte.ts';
	import { localSearch, parseSearchQuery } from '#lib/stores/localSearch.svelte.ts';
	import { createScrollRestoration } from '#lib/scroll/restore.svelte.ts';
	import { readOffsetFrom } from '#lib/scroll/stored.ts';
	import { keepBoardPlace } from '#lib/collections/boardPlace.svelte.ts';
	import { confirmOpenChildrenOrThrow, isOpenChildrenError } from '#lib/items/openChildrenError.ts';
	import { SORT_OPTIONS, priorityField, type SortMode } from '#lib/collections/itemSort.ts';
	import {
		UNPARENTED_FILTER_FIELD,
		buildUnparentedViewFilter,
		clearParentFilter,
		filtersSetParent,
		readUnparentedParam,
		resolveParentUnparentedMutex,
		unparentedConfirmedRestricted,
		unparentedEffective,
		viewHasUnparentedFilter,
	} from '#lib/collections/unparentedFilter.ts';
	import { relationFilterMatches } from '#lib/collections/relationGroups.ts';
	import { KNOWN_COLLECTION_URL_PARAMS, applyCalendarUrlParam, buildCollectionUrlParams } from '#lib/collections/paneUrlParams.ts';
	import { type ResolvedPaneState } from '#lib/collections/paneController.ts';
	import { createPaneController } from '#lib/collections/paneHostController.ts';
	import { resolvePaneReturnTarget } from '#lib/collections/paneFocus.ts';
	import { createPaneMintSettle, PANE_MINT_SETTLE_MS } from '#lib/collections/paneMintSettle.ts';
	import { pushEscapeHandler, runTopEscape, topEscapePriority, ESCAPE_PRIORITY } from '#lib/stores/escapeStack.ts';
	import { hasForeignEscapeOwner, isBlockedByModal } from '#lib/a11y/viewerBackdrop.ts';
	import { isTextEntryTarget } from '#lib/a11y/textEntryTarget.ts';
	import { dismissPaneOnBackgroundClick as dismissOnBackgroundClick } from '#lib/collections/paneDismiss.ts';
	import { boardKeyNav, type BoardNavColumn, type BoardNavDirection } from '#lib/collections/boardNav.ts';
	import { listKeyNav } from '#lib/collections/listNav.ts';
	import { fieldMatches } from '#lib/fields/fieldShape.ts';
	import { characterKey } from '#lib/a11y/characterShortcuts.svelte.ts';
	import { provideCardPriorityWriter } from '#lib/collections/cardPriority.ts';
	import { parentFilterOptions } from '#lib/collections/parentFilter.ts';
	import { type ViewMode, isViewMode, loadViewMode, storeViewMode, loadSortMode, storeSortMode } from '#lib/collections/viewPersistence.ts';
	import { loadSortReversed, storeSortReversed } from '#lib/collections/viewPersistence.ts';

	// TASK-2212: one ViewMode predicate for the URL, storage and saved views,
	// and workspace-scoped persistence.

	// `metaLoading` tracks the collection-metadata / saved-views /
	// members fetch. The overall `loading` indicator combines that
	// with the localIndex bootstrap state so the empty-state CTA
	// doesn't flash for non-empty collections while items are still
	// hydrating (TASK-1357). Scroll restoration
	// also gates on `loading`, so this prevents the "attempt-and-fail"
	// case where filteredItems is briefly empty.
	let metaLoading = $state(true);
	let collection = $state<Collection | null>(null);
	// `metaError` distinguishes a TRANSIENT collection-metadata load
	// failure (network blip / 5xx / 429) from a genuine not-found
	// (BUG-2025). A genuine 404 (`PadApiError.code === 'not_found'`)
	// leaves `collection` null and `metaError` null so the template
	// renders the terminal "Collection not found" empty state. Any
	// other thrown error sets `metaError`, which the template renders
	// as an error + Retry state — mirroring the items branch's
	// `indexError` retry box — instead of masking a
	// live collection as deleted. Cleared at the top of every load.
	let metaError = $state<Error | null>(null);
	// TASK-2946 — this render came off the durable cache because the server was
	// unreachable. Drives the degraded banner; cleared at the start of every
	// load so a later success cannot leave it standing.
	let metaFromCache = $state(false);
	let viewMode = $state<ViewMode>('board');
 let calendarConfig = $state<CalendarConfig>({});
 let calendarPickerOpen = $state(false);
 let viewSheetFields = $state(false);
 let calendarRefresh = $state(0);
 function changeCalendarConfig(config: CalendarConfig) {
  calendarConfig = config;
  storeCalendarConfig(wsSlug, collSlug, config);
  updateUrlFilters();
 }
 function showCalendarFields() {
  if (viewport.isMobile) { viewSheetFields = true; viewSheetOpen = true; }
  else { viewMenuOpen = false; calendarPickerOpen = true; }
 }

	// Page-wide within-group sort (TASK-1670 / IDEA-1648). 'manual' is the
	// stored sort_order (drag order). Persisted per collection.
	let sortMode = $state<SortMode>('manual');
	let sortReversed = $state(false);
	let activeFilters = $state<Record<string, string>>({});
	// Multi-select tag filter (OR semantics). Tags live on the top-level
	// `tags` column, not in `fields` JSON, so they're tracked separately
	// from `activeFilters` and applied in their own `filteredItems` branch.
	let selectedTags = $state<string[]>([]);
	// "Unparented only" chip state (TASK-2099 / PLAN-2095). Tracked separately
	// from `activeFilters` — it isn't a schema field filter, it's a structural
	// predicate over the local-first projection's `is_unparented` bit, and it
	// requires the caller to be unrestricted (DR-2). This is raw user/URL/
	// saved-view INTENT; whether it actually takes effect always routes
	// through `unparentedEffective` against `unparentedMetadataAvailable`
	// below, so a restricted caller's carried-over intent never filters
	// anything or renders the chip.
	let unparentedFilter = $state(false);
	let searchQuery = $state('');
	let showArchived = $state(false);
	let itemProgress = $state<Record<string, { total: number; done: number; label?: string }>>({});
	let progressLabel = $state('tasks');
	// `relationLabels` maps plan id → plan title for the task-card
	// "relates to" badge. `$derived` so it picks up plans as they
	// hydrate through the local index — the previous one-shot fetch
	// in loadCollection raced the localIndex bootstrap on cold loads
	// and could leave the badge empty until a manual refresh (TASK-1357).
	// `relationLabels` (the parent filter options) is derived below `items`.

	// Saved views state
	let savedViews = $state<View[]>([]);
	let activeViewId = $state<string | null>(null);
	let savingView = $state(false);
	let saveViewOpen = $state(false);
	let saveViewName = $state('');
	let saveViewInput = $state<HTMLInputElement>();

	let shareDialogOpen = $state(false);
	let editCollectionOpen = $state(false);
	let editCollectionSection = $state<'general' | 'fields' | 'display' | 'actions' | undefined>(undefined);
	let workspaceMembers = $state<{ user_id: string; role: string; user_name?: string; user_email?: string }[]>([]);
	let searchInputEl = $state<HTMLInputElement>();
	// `searchResultRank` is a Map<itemId, rank> where rank is the 0-indexed
	// position in the ranked result list. `null` means no search active.
	// Storing the rank (not just IDs) lets `filteredItems` sort matched
	// rows by relevance so the localSearch exact-ref hoist + boost tuning
	// from TASK-1367 actually surfaces in the UI: a `Set`-only filter let `updated_at DESC` order override the
	// ranking.
	let searchResultRank = $state<Map<string, number> | null>(null);
	// The most matches one body search walks (BUG-3710), matching the
	// server's list max (#2143). Never silent: a walk that stops here with
	// more matches left sets `bodySearchCapped`, and the page says so,
	// because a filter can then hide a match past the cap.
	const BODY_SEARCH_MAX = 1000;
	let bodySearchCapped = $state(false);
	let searchTimeout: ReturnType<typeof setTimeout>;

	/**
	 * BUG-3084: the page's signed-in-identity fence.
	 *
	 * Every commit point here is its own async unit with its own awaits, its
	 * own toast and, in several cases, its own navigation — and NOTHING on this
	 * page relates them to who is signed in. The page needs this even though
	 * `routes/+layout.svelte` reloads the tab on an identity change, because
	 * that reload is CONDITIONAL and this page sits in every window it leaves
	 * open:
	 *
	 *   - `'' -> user` (sign-IN from anonymous) returns early with NO reload and
	 *     no clear, so an in-flight handler here runs to completion and commits
	 *     under the new identity;
	 *   - `user -> ''` (sign-out) clears persistent state but does not reload,
	 *     because a reload aborts the sign-out sites' own navigation;
	 *   - `user -> user` (swap) reloads, leaving the pre-reload window the
	 *     workspace layout's SSE-disconnect comment already names.
	 *
	 * TWO CAPTURES, because there are two questions and neither answers the
	 * other (BUG-3006 / #1370):
	 *
	 *   `identityHeld(captured)` — "has the identity moved since THIS WORK
	 *   started?" Captured at a handler's ENTRY, before its first await. An
	 *   earlier version of that fix compared against the page's load epoch
	 *   instead, which is defeated in a reachable way: an identity change fires
	 *   the page's own load, `loadCollection` RE-STAMPS the load epoch to the
	 *   new value, and an older in-flight mutation then compares new against
	 *   new and commits.
	 *
	 *   `pageIdentityHeld()` — "does this PAGE still belong to the signed-in
	 *   user?" The right question for work whose arrival is ITSELF after the
	 *   change: the SSE and sync subscription callbacks below fire when the
	 *   server says so, and a capture taken at their entry is already the new
	 *   epoch and can detect nothing.
	 *
	 * COMMIT POINT, not entry: the check belongs immediately before anything
	 * that writes page state, writes a shared store, shows a toast, navigates,
	 * or writes localStorage — and AFTER EACH await, since an identity can move
	 * during the second as easily as the first.
	 *
	 * NEITHER REPLACES THE ROUTE GUARDS, and the route guards do not replace
	 * these. `loadSeq` / `collectionGen` / `renameNav` / the `ws !== wsSlug`
	 * snapshots ask WHICH ROUTE an answer describes; `localIndex.upsert`'s
	 * `sinceEpoch` / `fencedIds` / `movedOutFloor` refusals ask which PROJECTION
	 * SCOPE a row belongs to, and that store's own comment says all three are
	 * session-local and move only on this tab's resync. A workspace switch under
	 * one identity leaves the epoch alone; a re-login on one workspace leaves the
	 * generations alone. `authStore.identityFence` makes the same point one
	 * layer down.
	 *
	 * Note for the reader who greps this file: `reconcileRouteCollectionSlug`
	 * and `handleGroupReorder` carry older comments that say "capture identity
	 * before the await" and mean the ROUTE's identity. Comments added by this
	 * unit say "signed-in identity" wherever they mean this one.
	 *
	 * The bulk Undo toast uses NEITHER helper's page state, because it outlives
	 * the page: `runBulkOn` takes its epoch from the CALLER at issue time. See
	 * `runBulkOn`.
	 */
	let identityEpochAtLoad = authStore.identityEpoch;

	/** The epoch as of now — captured at a handler's entry, before its awaits. */
	function captureIdentity(): number {
		return authStore.identityEpoch;
	}

	function identityHeld(captured: number): boolean {
		return authStore.identityEpoch === captured;
	}

	function pageIdentityHeld(): boolean {
		return authStore.identityEpoch === identityEpochAtLoad;
	}

	let wsSlug = $derived(page.params.workspace ?? '');
	let username = $derived(page.params.username ?? '');
	let collSlug = $derived(page.params.collection ?? '');

	// PLAN-2105 Phase 2 — split-pane URL state. `?item=<ref>` is the
	// single URL-derived source of truth for which item (if any) has its
	// detail pane open. Derived over `page` (from $app/state) so it reacts
	// to back/forward, `goto`, and any other query-state change WITHOUT
	// being routed through the load cycle — `loadUrlFilters` only runs on a
	// ws/collection/showArchived change, never on same-pathname query
	// edits, so pane state must be a standalone derived over `page.url`.
	// No pane component is mounted yet (TASK-2112); this is the URL-state
	// groundwork the pane will read.
	let openItemRef = $derived(page.url.searchParams.get('item'));
	// The list and the open item share the page side by side. On a phone the item
	// covers the list instead, so the list keeps the layout and the scroller it
	// has with no item open.
	const paneSplit = $derived(!!openItemRef && !viewport.isMobile);

	// ── Provider-mint settle (PLAN-2154 Architecture D / TASK-2166) ────────
	// `openItemRef` above is the immediate URL truth — used for the pane's
	// mount boundary (`{#if openItemRef}`), title precedence, focus, and
	// every other cheap read. The `<ItemDetail>` `ref` PROP is different: it
	// re-drives `loadData`/`collabKey` (destroy + fresh-mint the Y.Doc/WS
	// provider), which is expensive to fire once per intermediate popstate
	// during a held Back/Forward. `paneMintRef` is the coalesced value —
	// updated immediately for a deliberate open/drill/close, but settled
	// (~PANE_MINT_SETTLE_MS, mirroring the j/k `PANE_FOLLOW_DEBOUNCE_MS`
	// coalescing) for a same-pathname popstate burst so only the FINAL ref
	// of the burst ever mints. See `#lib/collections/paneMintSettle.ts` for the
	// pure, unit-tested decision logic this just wires up.
	//
	// This component is REUSED across a workspace/collection switch (same
	// route id, different `page.params`) — `wsSlug`/`collSlug` update
	// IMMEDIATELY on any such popstate. Correcting `paneMintRef` from
	// `afterNavigate` alone isn't enough (PR #971):
	// SvelteKit commits the new `page.params`/`page.url` — and Svelte
	// re-renders every `$derived` over them, including `wsSlug`/`collSlug`
	// AND the `<ItemDetail>` props built from them — BEFORE `afterNavigate`
	// fires. So a plain `afterNavigate`-only fix still lets ONE render pass
	// through with the DESTINATION `wsSlug`/`collSlug` paired against the
	// still-stale SOURCE `paneMintRef`. `paneMintForRoute` below closes that
	// gap: it's a `$derived` — recomputed SYNCHRONOUSLY in the very same
	// reactive pass as `wsSlug`/`collSlug`, not a render-cycle later like an
	// `afterNavigate`-driven correction — that falls back to the live,
	// always-route-consistent `openItemRef` the instant `page.url.pathname`
	// (reactive) diverges from `paneMintPathname` (the plain, non-reactive
	// pathname `paneMintRef` was captured for, corrected by `afterNavigate`
	// below). A same-pathname settle-in-progress (the actual pane-burst
	// case) is unaffected: the pathnames match throughout, so this clamp is
	// a no-op and `paneMintRef` — including a settling `null` — passes
	// through untouched.
	let paneMintRef = $state<string | null>(page.url.searchParams.get('item'));
	// `string`, not SvelteKit's route-typed `Pathname` — `nav.to.url` (a plain
	// `URL`) isn't route-typed, so the annotation avoids a type mismatch on
	// the `afterNavigate` assignment below.
	let paneMintPathname: string = page.url.pathname;
	const paneMintSettle = createPaneMintSettle({
		settleMs: PANE_MINT_SETTLE_MS,
		onSettle: (ref) => {
			paneMintRef = ref;
		},
		// A drill still in flight when the window ends applies itself (TASK-3423).
		deferWhile: () => navigating.type !== null,
	});
	afterNavigate((nav) => {
		if (nav.shallow) return; // the page underneath did not navigate
		const samePathname =
			!!nav.from && nav.to?.url.pathname === nav.from.url.pathname;
		const effectiveType = samePathname ? nav.type : 'goto';
		paneMintPathname = nav.to?.url.pathname ?? paneMintPathname;
		paneMintSettle.onNavigate(effectiveType, nav.to?.url.searchParams.get('item') ?? null);
	});
	let paneMintForRoute = $derived(
		page.url.pathname === paneMintPathname ? paneMintRef : openItemRef,
	);

	// Reactive parse of the current search query — shared with the
	// search-dispatch effect below so it doesn't reparse per run.
	// TASK-1367.
	let parsedSearch = $derived(parseSearchQuery(searchQuery));

	// Archived rows are in view when the Show archived toggle is on OR the
	// query carries `is:archived` (TASK-2864). A boolean of its own, because
	// `parsedSearch` is a new object on every keystroke: reading it inside
	// `items` rebuilt and re-sorted the whole collection as the user typed.
	let archivedRowsInView = $derived(showArchived || parsedSearch.archived);

	// `items` is now a $derived view over the local-first read model
	// (localIndex, PLAN-1343 / TASK-1355-1356). The collection page no
	// longer calls /items-index on every navigation; bootstrap is
	// idempotent and fires once per workspace per session. Filter by
	// the `showArchived` toggle at read time — the store holds both
	// live and archived rows. Widen to `Item` by setting content=''
	// to match the existing prop type contract for view components;
	// the detail page rehydrates content on open.
	let items = $derived<Item[]>(
		wsSlug && collSlug
			? localIndex
					// Search only: loading, progress and the persisted view key
					// keep the toggle.
					.getByCollection(wsSlug, collSlug, { includeArchived: archivedRowsInView })
					.map((row) => ({ ...row, content: '', content_state: undefined }) as Item)
			: [],
	);

	// TASK-2215: the parent filter's options are the parents THIS
	// collection's items have, for any collection, not plans for `tasks` only.
	let parentFilter = $derived(
		parentFilterOptions(items, (slug) => collectionStore.collections.find((c) => c.slug === slug)?.name)
	);
	let relationLabels = $derived(parentFilter.labels);

	// `loading` is true until BOTH the collection metadata fetch AND
	// the localIndex bootstrap have settled. Without this, the empty-
	// state CTA can flash for non-empty collections while items are
	// still hydrating, and scroll restore can be consumed against an
	// empty filteredItems list.
	let indexState = $derived(
		wsSlug ? localIndex.bootstrapStateFor(wsSlug) : 'ready',
	);
	let indexReady = $derived(indexState === 'ready');
	// `indexError` surfaces a cold-load failure (transient /items-index
	// failure with no cache to fall back on) AND the post-revoke
	// reset state (`deltaSync` resets on 401/403 — see TASK-1357 — and the bootstrap effect can't re-trigger on
	// the same wsSlug/userId pair, so we surface the error directly
	// when indexState rolls back to 'cold' after we'd been 'ready'
	// or 'loading'). The template renders an error banner with a
	// retry CTA instead of the misleading "No items yet" empty state
	// or a stuck-forever "Loading…" spinner.
	let indexError = $derived(indexState === 'error');

	// BUG-3554: use the same loads as the Retry buttons and request another
	// attempt if an error or saved copy remains. Only the listener reads page
	// state, so the effect tracks nothing and subscribes once.
	$effect(() => {
		return onConnectivityRecovered(() => {
			const ws = wsSlug;
			const coll = collSlug;
			if (!ws || !coll) return;
			const retries: Promise<unknown>[] = [];
			if (metaError || metaFromCache) retries.push(loadCollection(ws, coll, showArchived));
			if (indexError) retries.push(enterWorkspaceIndex(ws, authStore.userId || null, captureIdentity()));
			if (!retries.length) return;
			return Promise.all(retries).then(() => {
				if (ws !== wsSlug || coll !== collSlug) return true;
				return !(metaError || metaFromCache || indexError);
			});
		});
	});
	// `deltaSyncFailed` was a PAGE-LOCAL memo of "the cache was dropped because
	// access was revoked" (TASK-2921). It existed because a 403 ends in
	// `localIndex.reset(ws)` — fired by the API client's GLOBAL access-revoked
	// handler, before the error reaches any caller — and `reset` DELETES the
	// workspace state, taking any `'error'` bootstrapState with it. The page
	// remembered what the store had just forgotten, so the banner could tell
	// "revoked" from "still loading".
	//
	// The memo is now the STORE's (`accessRevokedFor`), on a module-level set
	// that outlives the reset, exactly as `reconcileTokens` does. Same signal,
	// visible from every route rather than this one — which matters now that the
	// layout drives the reconcile for all of them.
	let accessRevoked = $derived(localIndex.accessRevokedFor(wsSlug));
	let loading = $derived(
		!metaError && (metaLoading || (!indexReady && !indexError && !accessRevoked)),
	);

	// Unparented-filter projection scope (TASK-2099 / PLAN-2095 DR-2). `true`
	// only once the local index has confirmed (via `includes_unparented_
	// metadata` on an index/delta response) that THIS caller is unrestricted.
	// `null` (unknown, pre-bootstrap) and `false` (restricted) both read as
	// unavailable — the chip stays hidden and the filter never applies until
	// this is a confirmed `true`.
	//
	// Deliberately NOT gated on `pendingResyncFor`: a warm-cache boot's
	// PERSISTED capability bit can be momentarily stale (e.g. an offline
	// permission downgrade not yet reconciled), but that's the SAME
	// staleness window every other locally-cached field on `Item` already
	// has under the local-first model (PLAN-1343) — nothing else on this
	// page blocks rendering on `pendingResync`, and any client-side
	// filtering during that window only ever operates on data this caller
	// was already shown before the (possible) downgrade, so it isn't a NEW
	// disclosure. `includesUnparentedMetadataFor` self-corrects reactively
	// the moment a resync installs a fresh value — see the effect below.
	// (Gating this on `pendingResyncFor` was too blunt: it both destroyed
	// legitimate intent mid-resync and could wedge the chip hidden forever after a live permission
	// upgrade, since `pendingResync` is cleared only by `bootstrap()`'s own
	// reconcile loop — never by the page's separate `deltaSync()` calls
	// that also trigger a resync during a live session.)
	let unparentedMetadataAvailable = $derived(
		wsSlug ? localIndex.includesUnparentedMetadataFor(wsSlug) === true : false,
	);
	// The chip's EFFECTIVE state — intent AND availability. Everything that
	// actually filters/badges/persists reads this, not the raw intent flag,
	// so a restricted caller's carried-over `unparentedFilter=true` (from a
	// URL or saved view) never filters anything or counts as an active
	// filter (DR-2).
	let unparentedApplied = $derived(unparentedEffective(unparentedFilter, unparentedMetadataAvailable));
	// A NARROWER signal than `!unparentedMetadataAvailable`, used ONLY to
	// gate the destructive "physically clear a stuck intent" action below.
	// Requires a CONFIRMED restriction (`includesUnparentedMetadataFor ===
	// false`, not just "unavailable" — which also covers `null`/unknown and
	// a mid-resync window where the true answer just hasn't landed yet) AND
	// `!pendingResyncFor` (no resync in flight that could still flip the
	// answer). Without this narrower gate, clearing on mere unavailability
	// would permanently discard a legitimate URL/saved-view intent the
	// instant it loaded during ANY in-flight resync — even one that was
	// about to confirm the caller unrestricted a moment later.
	let isUnparentedConfirmedRestricted = $derived(
		wsSlug
			? unparentedConfirmedRestricted(
					localIndex.includesUnparentedMetadataFor(wsSlug) === false,
					localIndex.pendingResyncFor(wsSlug),
				)
			: false,
	);

	// True once `loadUrlFilters()` has actually run for the CURRENT route
	// (`loadCollection` flips it `true` right after that call, on the
	// success path only; see `loadCollection`). Reset by the route-change
	// effect immediately below. `$state`, not plain — the URL-sync effect
	// below must reactively re-run once this flips, since the load itself
	// is asynchronous and happens well after the route-change flush that
	// resets it.
	let urlFiltersLoaded = $state(false);

	// Reset per-route bookkeeping whenever wsSlug/collSlug change. This
	// effect is declared BEFORE the URL-sync effect below on purpose:
	// Svelte runs effects with no parent/child relationship in declaration
	// order when a shared dependency invalidates them in the same flush, so
	// placing the reset first guarantees it always lands before the sync
	// effect could read a stale value in that same tick (relying on `metaLoading` transitioning was an ordering-fragile
	// proxy for "this is a new route" and also missed the case where a
	// route's `loadCollection` call fails, so `loadUrlFilters()` never ran
	// but `metaLoading` still flips back to `false` in the `finally`).
	//
	//   - `lastSyncedUnparented`: a value carried over from a PREVIOUS
	//     collection could otherwise mask a genuine transition in the new
	//     one — see the sync effect's comment.
	//   - `urlFiltersLoaded`: starts `false` for every new route; only
	//     `loadCollection`'s own `loadUrlFilters()` call (async, run later)
	//     flips it back, which is what actually gates the sync effect below
	//     — not `metaLoading`.
	// Mirrors the existing `defaultViewApplied` reset effect further down.
	$effect(() => {
		void wsSlug;
		void collSlug;
		lastSyncedUnparented = false;
		urlFiltersLoaded = false;
	});

	// Restricted clearing (DR-2) AND URL honesty as the projection scope
	// resolves. Two things this effect keeps correct once `indexReady`:
	//
	//   1. Once restriction is CONFIRMED (`isUnparentedConfirmedRestricted`),
	//      physically clear a stuck intent flag (from a URL or saved view
	//      carrying the pseudo-filter) instead of leaving it dangling —
	//      otherwise it would silently no-op (via `unparentedApplied`) but
	//      could still get re-persisted into the URL/a new saved view the
	//      moment something else calls `updateUrlFilters()`.
	//   2. Re-sync the URL whenever `unparentedApplied` (the EFFECTIVE
	//      state) actually changes value, in EITHER direction. This covers
	//      not just the clear-on-downgrade case above but also: a default
	//      saved view applied before local-index hydration (gated only on
	//      `!metaLoading`, not `indexReady` — see `applyViewConfig`'s
	//      caller) writes the URL with `unparentedApplied` still false
	//      (metadata unknown); once metadata resolves `true` afterward,
	//      the on-screen list becomes correctly filtered but nothing had
	//      re-written the address bar to match — a copied/reloaded URL
	//      would silently drop the filter.
	//
	//   Note the two conditions are independent, NOT merged into one
	//   `unparentedApplied !== lastSyncedUnparented` check: a restricted caller loading a URL that carries the
	//   pseudo-filter has `unparentedApplied === false` BOTH before and
	//   after clearing the stuck raw intent (it was never effective to
	//   begin with), so that diff alone would never fire — leaving the
	//   literal `$unparented=true` sitting in the address bar even though
	//   internal state is correctly clean. So: sync whenever we just
	//   cleared a confirmed-restricted stuck intent, in addition to syncing
	//   on an effective-value transition.
	// Plain (non-reactive) memo, not `$derived` — we only need last-observed
	// bookkeeping inside the effect below, not a tracked value. `false`
	// matches `unparentedApplied`'s guaranteed value at this point (intent
	// is only ever set after mount, via URL/view load or user interaction).
	let lastSyncedUnparented = false;
	$effect(() => {
		// Gate on `urlFiltersLoaded`, not `metaLoading`: `metaLoading` flips back to `false` on BOTH a successful load
		// (after `loadUrlFilters()` ran) AND a failed one (where it never
		// ran) — and relying on it also implicitly assumed this effect
		// re-runs strictly after the load-triggering effect's synchronous
		// reset, which isn't a documented guarantee across effects declared
		// with a dependency this indirect. `urlFiltersLoaded` is the
		// precise, explicit signal for "this route's URL-derived filter
		// state is real," reset synchronously by the effect declared right
		// above (guaranteed to run first) and only set `true` by
		// `loadCollection` itself once `loadUrlFilters()` has genuinely run.
		if (!wsSlug || !indexReady || !urlFiltersLoaded) return;
		let needsUrlSync = false;
		if (unparentedFilter && isUnparentedConfirmedRestricted) {
			unparentedFilter = false;
			needsUrlSync = true;
		}
		if (unparentedApplied !== lastSyncedUnparented) {
			needsUrlSync = true;
		}
		lastSyncedUnparented = unparentedApplied;
		if (needsUrlSync) updateUrlFilters();
	});

	// Bootstrap the workspace on entry. Idempotent: if already 'ready'
	// (and no pendingResync), this is a no-op; if 'cold', it kicks off
	// the warm-IDB / cold-/items-index flow. Re-runs when the
	// workspace slug or the signed-in user changes so a user switch
	// in the same browser tab gets a fresh per-user cache.
	//
	// Then run a deltaSync regardless of bootstrap state. Once the
	// localIndex is `ready`, bootstrap() no-ops — but an item the
	// user created/updated elsewhere (item detail page, dashboard,
	// or another tab) while this collection was unmounted is still
	// catchable via /items-changes. Without this, returning to the
	// collection page after creating an item elsewhere could miss
	// the new row until the next SSE event arrives (TASK-1357).
	// Untrack the call so bootstrap state changes cannot restart this effect.
	$effect(() => {
		const ws = wsSlug;
		if (!ws) return;
		const uid = authStore.userId || null;
		// The effect re-runs on an identity change (it reads `authStore.userId`),
		// so the capture is the CURRENT one and the fence stops the PREVIOUS
		// run's continuation, not this one (BUG-3084).
		const epochAtEntry = captureIdentity();
		// bootstrap → identity check → reconcile, in the order BUG-3084 fixed,
		// now shared with the workspace activity page (BUG-3181). Errors are the
		// store's to record (the indexError-gated banner surfaces them).
		untrack(() => void enterWorkspaceIndex(ws, uid, epochAtEntry));
	});
	// isOwner now comes from workspaceStore (PLAN-1100 / TASK-1101) — populated
	// by workspaceStore.setCurrent via the /me endpoint. The workspaceMembers
	// array remains for the assignee dropdown / member rows.
	let isOwner = $derived(workspaceStore.isOwner);
	// Per-collection edit predicate (PLAN-1100 / TASK-1104). Drives create-item
	// affordances (+ New, quick-create, empty-state CTA) on this collection
	// page. Mirrors the server's per-collection edit cascade (item CRUD on a
	// collection requires owner / editor / collection grant edit / etc.).
	let canEditThisCollection = $derived(
		collection ? workspaceStore.canEditCollection(collection.id) : false
	);
	// The bulk endpoint (TASK-1668) gates on workspace owner/editor role —
	// it is NOT grant-aware like single-item CRUD. So the lane BULK actions
	// (move/tag/untag/set-priority/assign/archive-all) are gated on role
	// here, not canEditThisCollection, or a collection-edit-grant guest
	// would see them and get a 403 per click (TASK-1672).
	// The single `+` create stays on canEditThisCollection (grant-aware).
	let canBulkEdit = $derived(['owner', 'editor'].includes(workspaceStore.currentRole ?? ''));
	// Saved views (BUG-3262), each gate the server handler's own predicate:
	// saving one is role-gated (handlers_views.go handleCreateView:
	// requireMinRole "editor", so no grant admits it), while deleting one goes
	// through requireViewEditable, which is the grant-aware collection edit
	// check. So a collection-edit grant may delete a view but not save one.
	let canSaveView = $derived(['owner', 'editor'].includes(workspaceStore.currentRole ?? ''));

	// TASK-2214: the cards' priority chip writes through the same per-key
	// patch a lane move uses. A rejection is the toast handleStatusChange
	// already showed; a card has no optimistic move to undo.
	provideCardPriorityWriter((item, value) => {
		void handleStatusChange(item, value, 'priority').catch(() => {});
	});

	// Persist view mode per workspace + collection (TASK-2212: it was per
	// collection slug only, so it leaked across workspaces).
	function saveViewMode(mode: ViewMode) {
		viewMode = mode;
		if (wsSlug && collSlug) storeViewMode(wsSlug, collSlug, mode);
	}

	// Persist the page-wide sort the same way (mirrors saveViewMode).
	function saveSortMode(mode: SortMode) {
		sortMode = mode;
		if (wsSlug && collSlug) storeSortMode(wsSlug, collSlug, mode);
	}

	function saveSortReversed(reversed: boolean) {
		sortReversed = reversed;
		if (wsSlug && collSlug) storeSortReversed(wsSlug, collSlug, reversed);
	}

	// Sort options available for this collection: hide "Priority" when the
	// collection has no `priority` select field (it would be a no-op).
	let sortOptions = $derived(
		collection && priorityField(collection)
			? SORT_OPTIONS
			: SORT_OPTIONS.filter((o) => o.value !== 'priority')
	);

	// Fall back to 'manual' if the active sort isn't valid for this
	// collection (e.g. a 'priority' choice persisted for a collection
	// that has no priority field after switching collections).
	$effect(() => {
		if (!sortOptions.some((o) => o.value === sortMode)) {
			sortMode = 'manual';
		}
	});

	// Sync filters to URL query params (shareable). The full param-build
	// (view/filters/tags/unparented/search, plus preserving an open split
	// pane's `?item=` across the rebuild — PLAN-2105) is factored into
	// `buildCollectionUrlParams` (TASK-2116) so it's unit-testable without
	// mounting this route; this function just supplies the live state and
	// URL and performs the actual navigation.
	// The search box's debounced URL sync (TASK-2232); see scheduleSearchUrlSync.
	const SEARCH_URL_SYNC_MS = 250;
	let searchUrlSyncTimer: ReturnType<typeof setTimeout> | undefined;
	// The board's filter/search/view state is local, so the URL is only a mirror of
	// it. Under an open Chat that write waits (it would rewrite Chat's own history
	// entry): the key is per page, and the write reads live state when it runs.
	const filtersWriteKey = () => `${page.url.pathname}#filters`;
	const liveFilterQuery = () =>
		buildCollectionUrlParams(
			{ viewMode, activeFilters, selectedTags, unparentedApplied, searchQuery, calendarConfig },
			page.url
		).toString();
	// A heal's query string. A filter write still held for Chat has not reached the
	// URL, so the live state is the truth; otherwise it is the page's own address.
	const healSearch = () => {
		if (!chatSurface.hasDeferredWrite(filtersWriteKey())) return currentSearch();
		const qs = liveFilterQuery();
		return qs ? '?' + qs : '';
	};
	function updateUrlFilters(): Promise<void> | undefined {
		// An immediate sync carries the current search too, so it supersedes a
		// pending debounced one.
		clearTimeout(searchUrlSyncTimer);
		searchUrlSyncTimer = undefined;
		if (!collSlug || !wsSlug) return;
		// Runs again, live, once Chat has closed (chatSurface.deferPageWrite).
		if (chatSurface.deferPageWrite(filtersWriteKey(), updateUrlFilters)) return;
		// Runs again once an in-flight rename heal settles (BUG-4378).
		if (holdWriteForHeal()) return;
		const qs = liveFilterQuery();
		const newUrl = `/${username}/${wsSlug}/${collSlug}${qs ? '?' + qs : ''}`;
		// This same-page `goto` PRESERVES `?item=` (via buildCollectionUrlParams),
		// so it MUST re-emit the pane depth+ownership stamp too — a bare
		// replaceState would blank `page.state` and desync the close arithmetic
		// (an owned pane would lose ownership and close via replaceState-delete
		// instead of go(-1)). PLAN-2154 R13. Harmless no-op when no pane is open.
		return goto(newUrl, {
			replaceState: true,
			reset: false,
			state: currentPaneState(),
		});
	}
	// While a rename heal is in flight collSlug still names the dead slug, and a
	// write built from it would supersede the heal. Hold it (last write wins)
	// until the heal settles, then write the live state: on the new slug when the
	// heal committed, on the same route when it did not. Dropped if the identity,
	// the workspace or the collection moved anywhere else meanwhile.
	function holdWriteForHeal(): boolean {
		const ws = wsSlug;
		const slug = collSlug;
		const epochAtHold = captureIdentity();
		return renameHeal.hold((committed) => {
			if (!identityHeld(epochAtHold) || ws !== wsSlug) return;
			if (collSlug !== slug && collSlug !== committed) return;
			void updateUrlFilters();
		});
	}

	// ── Split-pane open/close (PLAN-2105 Phase 2) ──────────────────────
	// Toggle the `?item=` query param that `openItemRef` derives from.
	// Both helpers preserve every OTHER query param (view/sort/filter/
	// tags/search) by mutating a clone of the live URL rather than
	// rebuilding from filter state, and reuse the same
	// `{ noScroll, keepFocus }` goto options as `updateUrlFilters`.
	//
	// History policy (deliberate split):
	//  • The INITIAL open PUSHES a history entry (replaceState:false) so a
	//    single Back closes the pane — matching "back/forward work
	//    naturally".
	//  • RE-TARGETING an already-open pane (row-click / Enter / j-k moving
	//    A→B→C) REPLACES, so paging through N rows doesn't stack N history
	//    entries that Back must unwind before it can close the pane
	//    (PLAN-2105 history policy). `closeItemPane`
	//    likewise REPLACES.
	// The element that opened the pane, captured so closing can return focus to
	// it (TASK-2122). A plain ref (not $state) — it never drives the UI. The
	// live `.focused` row is the primary return target; this is the fallback for
	// a deep-linked item that isn't in the current filtered list.
	let paneReturnFocusEl: HTMLElement | null = null;

	// ── Pane-navigation controller (PLAN-2154 Architecture A/E) ────────────
	// The depth/ownership state machine + the fenced `history.go` traversals +
	// the three-way staged close now live in `#lib/collections/paneHostController.ts`
	// (TASK-2170), so THIS page and the full-page item host mount ONE controller —
	// no duplicated arithmetic. The COLLECTION-SPECIFIC pieces stay here and are
	// injected: the j/k pane-follow cancel, the pane-region focus (owned by the
	// shell), the list-row focus-return capture, and the unsaved-draft leave guard.
	// Depth + ownership live in SvelteKit `page.state`; the pure decision logic is
	// in `#lib/collections/paneController.ts` (unit-tested), executed by the glue.

	// Capture the element that opened the pane so a close can return focus to it
	// (TASK-2122). The controller calls this on FIRST-OPEN only; the live `.focused`
	// row is the primary return target, this is the fallback for a deep-linked item
	// filtered out of the current list.
	function captureReturnFocus() {
		if (!browser) return;
		const active = document.activeElement as HTMLElement | null;
		paneReturnFocusEl = active && active !== document.body ? active : null;
	}

	// The PaneHost shell instance — bound once it mounts (i.e. the pane is
	// open). The controller's `focusPaneRegion` dep AND the list->pane Tab
	// bridge both call `paneHostEl?.focusPaneRegion()`; the closure resolves
	// `paneHostEl` lazily at hop time, after mount (PLAN-2154 Architecture E /
	// TASK-2170).
	let paneHostEl = $state<PaneHost | undefined>();

	// Where the pane's own rename heal is taking the page, as `${ws}/${coll}`;
	// that heal does not claim `renameNav`. The next collection change clears it.
	let paneHealTo: string | null = null;
	const paneController = createPaneController({
		getOpenItemRef: () => openItemRef,
		cancelFollow: () => cancelPaneFollow(),
		focusPaneRegion: () => paneHostEl?.focusPaneRegion(),
		captureReturnFocus,
		setBypassNavGuard: (bypass) => {
			bypassNavGuard = bypass;
		},
		// The pane's collection-rename heal waits like the page's own (BUG-5059),
		// and carries the same query (BUG-5061).
		trackRenameHeal: (s, n) => {
			paneHealTo = `${wsSlug}/${s}`;
			const healed = renameHeal.track(s, n);
			holdSearchSyncForHeal();
			return healed;
		},
		healSearch: () => healSearch(),
	});
	// Destructured with the SAME names the markup/handlers/test-hook already use
	// (`onItemOpen={openItemPane}`, `onClose={closeItemPane}`, the depth-aware ESC
	// handler, `schedulePaneFollow`, `__padPaneController`), so extracting the glue
	// changed no call sites.
	const {
		currentPaneState,
		paneNavInFlight,
		clearPaneGo,
		openItemPane,
		navigatePaneTo,
		handleOpenTarget,
		handlePaneBack,
		handlePaneNavigateAway,
		closeItemPane,
	} = paneController;

	// Click-outside-to-collapse the split pane (IDEA-2148): a primary click on
	// dead space in the list column closes the desktop pane. The rules live in
	// `#lib/collections/paneDismiss.ts`, shared with home.
	function dismissPaneOnBackgroundClick(e: MouseEvent) {
		dismissOnBackgroundClick(e, { open: !!openItemRef, mobile: viewport.isMobile, close: closeItemPane });
	}

	// Move keyboard focus back to the paned row in the list (TASK-2122). Backs
	// the desktop ESC "back to the list" step — the pane stays OPEN, this only
	// relocates focus. Returns false when there's no focused row to land on (e.g.
	// a deep-linked item filtered out of the list) so the ESC handler can fall
	// through to the escape stack (which closes the pane).
	function returnFocusToList(): boolean {
		if (!browser) return false;
		const target = resolvePaneReturnTarget(document, null);
		if (!target) return false;
		target.focus();
		return true;
	}


	// Return focus to the originating row whenever the pane CLOSES while this
	// page stays mounted (PLAN-2105 / TASK-2122). Keyed off `openItemRef` going
	// truthy→null, so it covers EVERY close path uniformly — ESC, the ✕ button,
	// item-deleted, AND browser Back (which drops `?item=` straight from the URL
	// without calling `closeItemPane`). Navigating AWAY (expand to full
	// page / collection rename) unmounts this whole page, so the effect never
	// runs a truthy→null transition for those — and `resolvePaneReturnTarget`
	// returns null once the list is gone, a second guard against stealing focus
	// mid-navigation.
	let prevOpenItemRef: string | null = null;
	let prevRouteKey: string | null = null;
	$effect(() => {
		const current = openItemRef;
		// SvelteKit REUSES this component across collections/workspaces (same
		// `[username]/[workspace]/[collection]` route), so navigating from
		// `/ws/tasks?item=X` to `/ws/ideas` also flips openItemRef truthy→null.
		// That's a NAVIGATION, not a pane close — don't steal focus for it. Only treat truthy→null as a close when the route identity is
		// unchanged (same collection page, only `?item=` dropped).
		const routeKey = `${username}/${wsSlug}/${collSlug}`;
		const sameRoute = prevRouteKey === null || prevRouteKey === routeKey;
		const justClosed = !!prevOpenItemRef && !current && sameRoute;
		prevOpenItemRef = current;
		prevRouteKey = routeKey;
		if (!justClosed || !browser) return;
		// Prefer the originating row; fall back to the list container (a stable
		// tabindex=-1 landmark) so a deep-linked / filtered-out / cross-collection
		// item — which has no `.focused` row and no captured trigger — still lands
		// focus somewhere in the list instead of dropping it to <body>.
		const target =
			resolvePaneReturnTarget(document, paneReturnFocusEl) ??
			document.querySelector<HTMLElement>('.list-column');
		paneReturnFocusEl = null;
		// On a phone the board stayed where it was under the item.
		target?.focus({ preventScroll: viewport.isMobile && viewMode === 'board' });
	});


	// Read filters from URL on load
	// Set by `resetPerSessionState()` to the query belonging to the session that
	// just ended, and consumed by the next `loadUrlFilters()`. The
	// identity-change reload must not restore that query from an address the
	// rewrite has not reached yet — but a query the NEW user navigates to must
	// survive, which is why this holds the value rather than a flag.
	let skipUrlQueryValue: string | null = null;

	function loadUrlFilters() {
		const url = new URL(page.url.href);
		const skipQuery = skipUrlQueryValue;
		skipUrlQueryValue = null;
		const filters: Record<string, string> = {};
		// Reset tags (and the unparented intent) up-front so navigating to a
		// collection whose URL has no `tags`/`$unparented` param clears any
		// selection carried over from the previous collection (absent =
		// cleared). The unparented intent is read here optimistically — a
		// restricted caller's URL carrying it gets corrected by the
		// restricted-clearing effect once `unparentedMetadataAvailable`
		// resolves (DR-2); nothing in this function's synchronous read can
		// know that yet.
		selectedTags = [];
		const unparentedIntent = readUnparentedParam(url.searchParams);
		// `item` is the split-pane param (PLAN-2105) — whitelist it (via the
		// shared `KNOWN_COLLECTION_URL_PARAMS`, TASK-2116) so it's not
		// misread as a schema-field filter and absorbed into activeFilters.
		// It's consumed by the `openItemRef` derived, not by the filter load
		// cycle.
		const knownParams = new Set([...KNOWN_COLLECTION_URL_PARAMS, UNPARENTED_FILTER_FIELD]);
		for (const [k, v] of url.searchParams.entries()) {
			// `table` too (TASK-2212): the page writes ?view=table, and a
			// shared table link used to open as the board.
			if (k === 'view' && isViewMode(v)) {
				viewMode = v;
			} else if (k === 'calendar_date' || k === 'calendar_end') {
				calendarConfig = applyCalendarUrlParam(calendarConfig, k, v);
			} else if (k === 'q') {
				// Skipped exactly once after an identity change, and only for
				// the value that belonged to the session which just ended — a
				// different query is the new user's own and is honoured.
				if (v !== skipQuery) searchQuery = v;
			} else if (k === 'tags') {
				selectedTags = v.split(',').map((t) => t.trim()).filter(Boolean);
			} else if (!knownParams.has(k)) {
				filters[k] = v;
			}
		}
		// Mutual exclusivity (PLAN-2095 DR-3): a hand-crafted or legacy URL
		// could carry both a specific-parent filter (`parent`/`phase`) AND
		// the unparented pseudo-param at once. Resolve it the same way the
		// interactive chip toggle does — unparented wins.
		const resolved = resolveParentUnparentedMutex(filters, unparentedIntent);
		unparentedFilter = resolved.unparented;
		// Assign `activeFilters` whenever the URL expressed EITHER kind of
		// filter intent — plain field params OR the unparented pseudo-param
		// on its own. Gating on `filters` alone
		// missed the "URL carries only `$unparented=true`, no field params"
		// case: `filters` is empty there, so the old guard left a STALE
		// `activeFilters.parent` from a previous navigation in place
		// alongside the freshly-applied unparented intent — breaking the
		// mutex and producing a silently-empty result instead of the
		// mutex-resolved `{}` this URL actually describes.
		if (Object.keys(filters).length > 0 || unparentedIntent) {
			activeFilters = resolved.filters;
		}
	}

	/**
	 * RE-LOAD ON AN IDENTITY CHANGE (BUG-3084, repair).
	 *
	 * `pageIdentityHeld()` compares against `identityEpochAtLoad`, and only
	 * `loadCollection` re-stamps it. The effect below runs it on a ROUTE change
	 * — `wsSlug` / `collSlug` / `showArchived` — and never because the identity
	 * moved. `routes/+layout.svelte` deliberately does NOT reload the tab on an
	 * anonymous -> signed-in transition, so this page stays mounted with a
	 * stale epoch and every `pageIdentityHeld()` is false FOR EVER: the SSE and
	 * sync subscription callbacks go silently inert and never recover. An
	 * anonymous viewer on a public collection who signs in stops receiving live
	 * updates and rename healing, with nothing on screen to say so.
	 *
	 * The stale-data condition the fence detects therefore has to be RESOLVED
	 * rather than refused indefinitely. Re-loading re-stamps the epoch and
	 * replaces the previous session's view with this one's, which is the state
	 * the fence existed to stop being shown.
	 *
	 * SAFE ORDER, by the store's contract rather than by luck: the epoch is
	 * bumped BEFORE listeners run (`notifyIdentityChange`), whose own comment
	 * places the obligation on a listener to load for the identity signed in
	 * NOW rather than re-issue anything captured earlier. `loadCollection` here
	 * reads the LIVE route values and captures nothing, so it satisfies that.
	 *
	 * Not needed by the settings page (#1370), whose load effect is keyed on
	 * `${sessionUserId}\n${wsSlug}` and so re-runs on an identity change by
	 * itself — checked rather than assumed.
	 */
	/**
	 * Every piece of state on this page that carries the PREVIOUS USER'S INPUT
	 * OR INTENT — something they typed, opened, or started and nobody else
	 * should inherit. Distinct from the page's DATA (which the reload replaces),
	 * from URL-DERIVED view state (which belongs to the address, not the
	 * session), and from DOM refs.
	 *
	 * Enumerated rather than sampled, and the source guard holds this list
	 * against the file's own `$state` declarations so a new piece cannot arrive
	 * undispositioned (CONVE-35; the roles board learned this the hard way and it is
	 * carried here rather than re-learned).
	 */
	function resetPerSessionState() {
		calendarPickerOpen = false;
		viewSheetFields = false;
		calendarRefresh = 0;
		// THE QUERY MUST NOT COME BACK, and clearing the variable alone does not
		// achieve that. `searchQuery` is restored from
		// `?q=` by `loadUrlFilters()`, which the reload below calls on success —
		// so the clear is undone a round-trip later and the restored query is
		// then dispatched under the NEW epoch: `api.search('secret', …)` completes after the identity reload.
		//
		// TWO mechanisms, deliberately, because they fail differently:
		//
		//   1. A LATCH consumed by the next `loadUrlFilters()`. Deterministic —
		//      it does not depend on when a navigation lands. The first fix was
		//      the URL rewrite alone and it RACED the page's own URL-sync
		//      effect: both write the address, and which lands first is timing.
		//   2. The URL rewrite, so the previous session's query does not sit in
		//      the next user's address bar. Best-effort by nature; (1) is what
		//      makes the behaviour correct regardless of ordering.
		// Scoped to the VALUE, not to "the next load".
		// A bare boolean is consumed by whichever load runs next — including a
		// navigation the NEW user makes to another collection's `?q=` link,
		// whose query is then discarded although it is theirs. Recording the
		// string means only the previous session's own query is suppressed.
		skipUrlQueryValue = page.url.searchParams.get('q');
		if (browser) {
			const url = new URL(page.url.href);
			if (url.searchParams.has('q')) {
				url.searchParams.delete('q');
				void goto(url.pathname + url.search, {
					replaceState: true,
					reset: false,
					// PRESERVED. Omitting it lets SvelteKit
					// default the history state to `{}`, losing `paneDepth` and
					// `paneOwned` — after which closing a drilled pane takes the
					// replace-delete path instead of unwinding, and Back can
					// reopen earlier pane entries. `updateUrlFilters` preserves
					// it for exactly this reason; this rewrite must too.
					state: currentPaneState(),
				});
			}
		}
		// Typed input.
		searchQuery = '';
		searchResultRank = null;
		bodySearchCapped = false;
		quickCreateTitle = '';
		saveViewName = '';
		draftText = {};
		// Open intent — dialogs, sheets and menus the previous user opened.
		quickCreateOpen = false;
		creatingNew = false;
		saveViewOpen = false;
		savingView = false;
		shareDialogOpen = false;
		editCollectionOpen = false;
		editCollectionSection = undefined;
		filtersOpen = false;
		viewSheetOpen = false;
		viewMenuOpen = false;
		sortMenuOpen = false;
		collMenuOpen = false;
		draftOpen = {};
		savingDrafts = false;
		// Navigation intent formed by the previous user. `leaveDiscard` already
		// refuses to REPLAY this after an identity change; clearing it here
		// means the new user never sees the dialog at all.
		pendingNav = null;
		showLeaveDialog = false;
		// Keyboard focus into a list that is about to be replaced, and the row
		// a pending j/k follow was steering it to (BUG-3204). The follow's own
		// timer is fenced by identityHeld and opens nothing after this.
		focusedIndex = -1;
		pendingFollow = null;
		// The default-view gate. `loadCollection` does not reset it — only the
		// route effect does — so on a same-route identity reload it stayed true
		// and the NEW user's default view was never applied.
		defaultViewApplied = false;
		moveHistory.clear();
		toolbarDrafts.clear();
	}

	const stopIdentityReload = authStore.onIdentityChange(() => {
		// The previous user's typed input and open dialogs, cleared alongside
		// the page data below (BUG-3084). `searchResultRank` is the sharp one:
		// it holds item ids ranked by a query the PREVIOUS identity ran, and
		// once the search effect stopped re-running on an identity change —
		// which is the defect this unit fixes — nothing else cleared it, so
		// those results stayed rendered for whoever signed in next.
		//
		// KNOWN CONSEQUENCE, stated because it is visible: `searchQuery` is
		// synced to the URL, so clearing it rewrites the address on an identity
		// change. That is deliberate — a query string is a thing a person typed,
		// and inheriting it silently is what this clears — but it is a
		// behaviour change and not merely a tidy-up.
		resetPerSessionState();
		// CLEARED FIRST, then re-loaded. `loadCollection` leaves
		// the current `collection`, saved views and progress on screen while it
		// awaits, so re-loading alone would keep the previous user's private
		// collection VISIBLE for the length of a round-trip. The fences stop
		// stale async commits; they say nothing about state already rendered.
		//
		// `items` is derived from `localIndex`, whose own identity listener
		// drops the previous user's rows, so it is not cleared here.
		collection = null;
		savedViews = [];
		activeViewId = null;
		itemProgress = {};
		workspaceMembers = [];
		metaError = null;
		metaFromCache = false;
		if (wsSlug && collSlug) loadCollection(wsSlug, collSlug, showArchived);
	});
	onDestroy(stopIdentityReload);

	// The collection the filters, search and toolbar title belong to, as
	// `${ws}/${coll}`. A plain let: the load effect below reads and writes it.
	let shownCollection: string | null = null;
	// Toolbar titles left behind in other collections, by the same key.
	const toolbarDrafts = new Map<string, string>();

	/** The page moved from one collection to another: nothing typed or filtered comes along. */
	function switchCollection(from: string, to: string) {
		// `unparentedFilter` is not here: loadUrlFilters sets it on every load.
		searchQuery = '';
		searchResultRank = null;
		bodySearchCapped = false;
		activeFilters = {};
		selectedTags = [];
		if (quickCreateTitle.trim()) toolbarDrafts.set(from, quickCreateTitle);
		else toolbarDrafts.delete(from);
		quickCreateTitle = toolbarDrafts.get(to) ?? '';
		toolbarDrafts.delete(to);
		quickCreateOpen = quickCreateTitle.trim() !== '';
	}

	$effect(() => {
		// UNTRACKED (BUG-3084). `loadCollection` reads `authStore.identityEpoch`
		// synchronously — it re-stamps `identityEpochAtLoad` from it before its
		// first await — so without this the effect takes a dependency on the
		// EPOCH and re-runs on every identity change, on top of the
		// `onIdentityChange` listener above that exists to re-load for exactly
		// that event. Two loads, every request issued twice.
		//
		// Nothing renders incorrectly: the fences and the listener's clear make
		// the loser harmless. It is waste, and the kind that reads as a mystery
		// in a network log rather than as a bug anyone would file.
		//
		// The keys this effect is FOR are named explicitly and read OUTSIDE the
		// untracked region, so it still re-runs on a workspace, collection or
		// archived-filter change. Naming them is what makes the suppression
		// targeted rather than a blanket silencing — the same shape settings
		// (#1370) uses, and the library page (#1378).
		const ws = wsSlug;
		const coll = collSlug;
		const archived = showArchived;
		if (!ws || !coll) return;
		untrack(() => {
			const from = shownCollection;
			const to = `${ws}/${coll}`;
			shownCollection = to;
			// A rename heal is the same collection under a new slug. `renameNav`
			// still names it here: the SSE effect that clears it runs later and
			// keeps a value equal to the route.
			if (from !== null && from !== to) {
				const renamed = (renameNav === coll && from.startsWith(`${ws}/`)) || paneHealTo === to;
				paneHealTo = null;
				if (!renamed) switchCollection(from, to);
			}
			loadCollection(ws, coll, archived);
		});
	});

	/** Finds the row a saved list position names. */
	const savedRow = rowFinder(rowScroller);

	// ── Scroll position persistence (TASK-755 → BUG-1425) ──────────────
	// Wire SvelteKit's snapshot API through the shared scroll-restoration
	// helper. The helper:
	//   1. Captures scrollY into sessionStorage on navigate-away (per
	//      history entry — back/forward each get the right offset).
	//   2. Restores via double-RAF gated on `loading` so the document has
	//      hydrated enough that scrollTo isn't clamped to ~0.
	//   3. Mirrors to localStorage under `persistKey` for cross-tab /
	//      tab-close-reopen restoration (the workspace-switcher TASK-754
	//      route restore path).
	//
	// `persistKey` includes pathname, search, and `showArchived` so each
	// filter / view-mode URL gets its own localStorage entry — toggling
	// archived (which changes the dataset but not the URL) doesn't apply
	// a stale offset across the two views.
	//
	// Scope is the list's vertical scroller (see `listScrollTarget`): the page,
	// the split layout's column, or, in table view, the table's own `.table-scroll`
	// (BUG-3164). A board scrolls in its own boxes, which `keepBoardPlace` below
	// covers.
	const scrollRestoration = createScrollRestoration({
		// `collection?.slug === collSlug` is the identity check that
		// prevents firing against stale content when the same component
		// instance handles a different collection URL (e.g. /tasks →
		// /bugs). `length > 0` deliberately omitted.
		ready: () => !loading && collection?.slug === collSlug,
		// persistKey is intentionally pathname-only — filter / view /
		// archive toggles call `goto({ replaceState: true })` which
		// rewrites `page.url.search`, and if those were in the key the
		// helper would treat each filter combo as a separate entry,
		// clear `pending`, re-read LS, and restore-jump the user mid-
		// interaction (BUG-1425): a regression
		// vs. TASK-755's pathname-only restore gate. We
		// trade per-filter offset granularity (was per-`?status=open`)
		// for stable in-page filter behavior.
		persistKey: () =>
			wsSlug ? `pad-last-scroll-${wsSlug}-${page.url.pathname}` : null,
		// In the split layout the list scrolls in `.list-column`, not
		// `.main-content` (which that layout clips to the viewport), so an entry
		// left with the pane open saves — and a Back onto it restores — the
		// column's position (BUG-3165: Expand to full page, then Back). On a
		// phone it is `.main-content` either way.
		// Table view scrolls in its own `.table-scroll` either way (BUG-3164).
		scrollTarget: listScrollTarget,
		contentStart: listStart,
		rowTop: savedRow.top,
		rowDone: savedRow.done,
		place: () => ({ start: listStart(), row: captureRowPlace(rowScroller(), openItemRef) }),
	});
	// The offset is kept with where the list started. After a reload the connect
	// banner above the list comes later than the list does (BUG-5321). It is also
	// kept with a row that shows: rows have a placeholder height until they are
	// drawn, so after a new render the offset alone shows other rows (BUG-5333).
	// The helper's localStorage copy holds the same three.
	export const snapshot = {
		capture: scrollRestoration.capture,
		restore: (stored: unknown) => {
			const { y, start, row } = readOffsetFrom(stored);
			scrollRestoration.snapshot.restore(y, start, row);
		},
	};
	let boardView = $state<BoardView>();
	const boardPlace = keepBoardPlace({
		board: () => listColumnEl?.querySelector<HTMLElement>('.board-view') ?? null,
		ready: () => viewMode === 'board' && !loading && collection?.slug === collSlug,
		group: () => groupField,
		windows: () => boardView?.laneWindows(),
	});

	// ── List position across the split layout coming and going (BUG-3165) ──
	// Opening or closing the pane on a desktop, or crossing the phone breakpoint
	// with an item open, swaps the list's scroll container (see
	// `listScrollTarget`; table view keeps one, but its rows reflow as the table
	// narrows), so the position is handed over explicitly, anchored
	// on a row (`#lib/collections/listScrollHandoff.ts`). The anchor is read in a
	// PRE effect — before the DOM switches layout, while the old container still
	// holds the position — and applied after the switch. A width change has
	// already reflowed the rows by then, so it uses `openRow`, which knows where
	// the open item's row was when the list last stood still.
	let listColumnEl = $state<HTMLElement | null>(null);
	// In table view the TABLE is the scroller, pane or no pane (BUG-3164): it
	// fills the list's visible region and owns both axes, so its sticky header
	// row has a vertical scroll to stick against. Null until the table has
	// rendered, which the restore helper retries per frame.
	function tableScroller(): HTMLElement | null {
		return listColumnEl?.querySelector<HTMLElement>('.table-scroll') ?? null;
	}
	function listScrollTarget(): HTMLElement | Window | null {
		if (viewMode === 'table') return tableScroller();
		if (paneSplit && viewMode !== 'board' && listColumnEl) return listColumnEl;
		return document.querySelector<HTMLElement>('.main-content') ?? window;
	}
	/** The scroller to find rows in; none for a board, which keeps its own place. */
	function rowScroller(): HTMLElement | null {
		const scroller = viewMode === 'board' ? null : listScrollTarget();
		return scroller instanceof HTMLElement ? scroller : null;
	}
	/** Where the list starts inside its scroller: 0 when it is a scroller of its own. */
	function listStart(): number {
		const scroller = listScrollTarget();
		if (!listColumnEl || !(scroller instanceof HTMLElement) || scroller === listColumnEl || !scroller.contains(listColumnEl)) return 0;
		return listColumnEl.getBoundingClientRect().top - scroller.getBoundingClientRect().top + scroller.scrollTop;
	}
	function listScroller(split: boolean): HTMLElement | null {
		if (viewMode === 'table') return tableScroller();
		if (split) return listColumnEl;
		return document.querySelector<HTMLElement>('.main-content');
	}
	let prevSplit: boolean | undefined = undefined;
	let prevPaneRef: string | null = null;
	let openRow: RowWatch | null = null;
	let pendingHandoff: ListHandoff | null = null;
	let releaseHandoff: (() => void) | null = null;
	// The URL a handoff was APPLIED for; the popstate skip below needs it.
	let handoffHref: string | null = null;
	$effect.pre(() => {
		const ref = openItemRef;
		const split = paneSplit;
		untrack(() => {
			const was = prevSplit;
			const wasRef = prevPaneRef;
			prevSplit = split;
			prevPaneRef = ref;
			// First run (mount — including a Back onto a pane entry, which the
			// snapshot restore covers), or no layout change: nothing to hand over.
			if (!browser || was === undefined || was === split) return;
			if (loading || viewMode === 'board') return;
			const from = listScroller(was);
			if (!from) return;
			const navigated = !!ref !== !!wasRef;
			// The open item's row, or on closing the row that was open.
			const anchor = (!navigated && openRow?.settled()) || captureListAnchor(from, ref ?? wasRef);
			pendingHandoff = anchor ? { anchor, split, navigated } : null;
			// WebKit keeps an offset the column has when it stops being a scroller.
			if (!navigated && !split && from === listColumnEl) from.scrollTop = 0;
		});
	});
	$effect(() => {
		const split = paneSplit;
		untrack(() => {
			const h = pendingHandoff;
			pendingHandoff = null;
			if (!h || h.split !== split) return;
			releaseHandoff?.();
			releaseHandoff = holdListAnchor(() => listScroller(split), h.anchor, { resizing: !h.navigated });
			handoffHref = releaseHandoff && h.navigated ? page.url.href : null;
		});
	});
	$effect(() => {
		const ref = openItemRef;
		const split = paneSplit;
		if (!ref || loading || viewMode === 'board') return;
		const watch = watchRowAnchor(() => listScroller(split), ref);
		openRow = watch;
		return () => {
			watch.stop();
			openRow = null;
		};
	});
	onDestroy(() => releaseHandoff?.());
	// A Back / Forward that stays on this page and involves the pane leaves the
	// list where it is rather than applying the entry's saved pixel offset,
	// which was taken in the OTHER layout (open / close) or before the reader
	// scrolled the list (pane-to-pane) and would jump it. Only when there IS a
	// position to keep: a handoff was applied for this very navigation, or —
	// pane-to-pane, or any of these on a phone, where the scroller never
	// switched — the list is rendered.
	// Otherwise (still loading, nothing anchored) the saved offset is the only
	// position there is, so it restores. The skip belongs to the
	// navigation that armed it: that navigation's own `snapshot.restore`
	// consumes it, and the NEXT navigation releases whatever is left (an entry
	// with no saved snapshot is never restored, so nothing would consume it).
	// It used to be released in a microtask, which assumed SvelteKit restores
	// synchronously after these callbacks; kit 3 restores after an `await`, so
	// the microtask released it first and the saved offset jumped the list
	// (TASK-3423). Entering the page from elsewhere (a different pathname —
	// the Back from Expand to full page) always restores.
	let releaseRestoreSkip: (() => void) | null = null;
	beforeNavigate((nav) => {
		if (nav.shallow) return; // no scroll restore follows a shallow navigation
		releaseRestoreSkip?.();
		releaseRestoreSkip = null;
	});
	afterNavigate((nav) => {
		if (nav.shallow) return; // keep the latch for the real navigation it belongs to
		const handedOff = !!nav.to && handoffHref === nav.to.url.href;
		handoffHref = null;
		if (nav.type !== 'popstate' || !nav.from || !nav.to) return;
		if (nav.from.url.pathname !== nav.to.url.pathname) return;
		const fromPane = nav.from.url.searchParams.has('item');
		const toPane = nav.to.url.searchParams.has('item');
		const paneToPane = fromPane && toPane && !loading && viewMode !== 'board';
		const coveredList = viewport.isMobile && (fromPane || toPane) && !loading;
		if (!handedOff && !paneToPane && !coveredList) return;
		releaseRestoreSkip = scrollRestoration.skipNextRestore();
	});

	// Reflect the collection name in the browser tab; clear any stale item ref.
	//
	// Title precedence (PLAN-2105 / TASK-2112): when a detail pane is open the
	// paned item's title WINS the tab title, so yield here while `?item=` is
	// set. The embedded ItemDetail owns the title whenever it's mounted; this
	// effect depends on `openItemRef`, so it re-runs and reclaims the tab
	// title the instant the pane closes.
	$effect(() => {
		if (openItemRef) return;
		titleStore.setPageTitle({
			section: collection?.name ?? null,
			item: null,
		});
	});

	// Subscribe to SSE events for live updates to this collection's items
	let unsubscribeSSE: (() => void) | null = null;

	// BUG-2272: the slug we currently believe this route is on, advanced
	// SYNCHRONOUSLY on each rename `goto` (see the collection_updated handler).
	// Deliberately a PLAIN let, NOT $state: a reactive value here would re-run
	// the SSE $effect on every rename — tearing down the listener mid-burst.
	// It serializes chained/replayed renames (A→B then B→C) that arrive before
	// SvelteKit commits each goto (collSlug/page.params lag the goto), so each
	// event retargets from where we're actually headed. Reset at re-subscribe
	// when a real navigation lands on a slug that isn't the pending target.
	let renameNav: string | null = null;
	// BUG-4378: a page write made while a heal navigation is in flight waits for
	// it (see createRenameHealGate and updateUrlFilters).
	const renameHeal = createRenameHealGate();
	// BUG-5060: the last heal that did not commit, recorded by the collection and
	// the slug it left the route on. The reorder retarget adopts the renamed
	// snapshot before it heals, so after a cancelled heal the snapshot names the
	// new slug while the route stays on the dead one; the sync reconcile passes
	// `from` as resolveSyncRenameTarget's renamedFromSlug. A plain let: no effect
	// reads it. Cleared when a heal claims.
	let healStrand: RenameHealStrand | null = null;

	/**
	 * The one rename heal: claim `target` in renameNav, then navigate there (with
	 * Chat open, after it closes). A navigation that does not commit (a
	 * beforeNavigate guard cancels without rejecting, a racing navigation, a
	 * failure) releases the claim if it is still ours, so a later sync heal is
	 * not vetoed by a slug the page never reached (BUG-4377). (A chained rename
	 * of that unreached slug then matches nothing; the next sync pass heals to
	 * the final slug.) The navigation is
	 * tracked by renameHeal, so a filter or search write made meanwhile waits
	 * for it instead of superseding it from the dead slug; a search sync still
	 * on its debounce becomes such a held write. `replace`: replace the current
	 * history entry instead of pushing one.
	 */
	function healRoute(target: string, replace = false): void {
		renameNav = target;
		healStrand = null;
		const strand = collection ? { collectionId: collection.id, from: collSlug } : null;
		chatSurface.runAfterClose(() => {
			const healed = renameHeal.track(
				target,
				navigated(goto(`/${username}/${wsSlug}/${target}${healSearch()}`, { replaceState: replace })).then((ok) => {
					if (!ok && renameNav === target) {
						renameNav = null;
						healStrand = strand;
					}
					return ok;
				})
			);
			holdSearchSyncForHeal();
			return healed;
		});
	}
	// A search sync still on its debounce would be dropped once the page leaves
	// the old slug; hand it to the heal gate, which writes it on the new one.
	function holdSearchSyncForHeal(): void {
		if (searchUrlSyncTimer === undefined) return;
		clearTimeout(searchUrlSyncTimer);
		searchUrlSyncTimer = undefined;
		holdWriteForHeal();
	}

	$effect(() => {
		// Clean up previous subscription
		unsubscribeSSE?.();
		unsubscribeSSE = null;

		if (!wsSlug || !collSlug) return;

		// BUG-2272: this $effect re-runs whenever collSlug changes (a real
		// navigation OR a committed rename goto). If the new route slug isn't the
		// rename target we were headed to, any pending rename intent is stale —
		// clear it so a later rename event's old-slug match is anchored to the
		// live route rather than a dead target. (renameNav is a plain let, so
		// reading/writing it here creates no reactive dependency.)
		if (renameNav !== null && renameNav !== collSlug) renameNav = null;

		const ws = wsSlug;
		const coll = collSlug;

		unsubscribeSSE = sseService.onItemEvent(async (event) => {
			// `pageIdentityHeld()`, not an entry capture (BUG-3084). This
			// callback ARRIVES when the server says so, which in the case that
			// matters is after the identity already moved — an entry capture
			// would be the new epoch and could detect nothing. The question
			// here is whether the page this subscription was opened for still
			// belongs to whoever is signed in. The layout disconnects SSE on an
			// identity change, which narrows the window but does not close it:
			// an event already dispatched into this callback is past that point.
			if (!pageIdentityHeld()) return;
			const epochAtEntry = captureIdentity();
			if (event.collection_id === collection?.id || event.collection === collSlug) calendarRefresh++;
			// BUG-2265 sibling broadcast: another client changed THIS
			// collection's settings/schema. Refresh the page's own
			// `collection` snapshot so its list-header quick actions / edit
			// controls send a fresh expected_updated_at. Carries no item_id,
			// so short-circuit before the item-delta path below.
			if (event.type === 'collection_updated') {
				// Match by STABLE id, not slug: a replayed rename
				// event's old slug can be re-owned by a DIFFERENT collection, so a
				// slug match could navigate away / refresh from the wrong one.
				if (!collection || event.collection_id !== collection.id) return;
				// Rename (BUG-2272): this route's URL slug is now dead —
				// retarget to the new slug, robust to chained/replayed renames.
				// `renameNav` (a plain, non-reactive tracker advanced synchronously
				// on each rename goto below) is the slug we currently believe we're
				// on; a burst of replayed renames (A→B then B→C) arrives before
				// SvelteKit commits each goto (collSlug/page.params lag), so DON'T
				// compare against the frozen `coll`. Match the event's OLD slug
				// (event.collection) against `renameNav` — or the LIVE route param
				// (collSlug) when no rename is pending — so each event retargets from
				// wherever we're actually headed, chaining to the FINAL slug and
				// dropping a late/duplicate replay of an already-applied rename that
				// would otherwise land us on a dead intermediate. Preserve the query
				// string so an open pane survives, and refresh the global
				// collectionStore so the sidebar/pickers point at the live slug too
				// (they'd otherwise keep the dead slug and 404 on click).
				if (event.new_slug) {
					// BUG-2272: resolveRenameNavTarget balances two concerns —
					// (1) reject a rename computed against a STALE snapshot from the
					// PREVIOUS collection (the reused-slug X/B → Y/A window, where the
					// stale id gate would otherwise fire a goto that hijacks the Y
					// navigation), and (2) STILL apply a chained continuation on THIS
					// route during the goto→reload window (a live A→B commits, then B→C
					// arrives while loadCollection(B) is in flight and the snapshot is
					// briefly stale — dropping it would strand us on dead slug B).
					// `renameNav === collSlug` distinguishes them: it holds only in the
					// continuation window, never in the reused-slug case (renameNav is
					// reset on cross-collection nav, ~line 834). See renameNav.ts +
					// renameNav.test.ts for the deterministic scenarios.
					const target = resolveRenameNavTarget({
						eventOldSlug: event.collection,
						eventNewSlug: event.new_slug,
						loadedCollectionSlug: collection.slug,
						routeSlug: collSlug,
						renameNav,
					});
					if (target) {
						void collectionStore.loadCollections(ws);
						// A dead slug cannot wait: with Chat open this closes it first (never dropped).
						healRoute(target);
					}
					return;
				}
				// Unified generation: bumped here AND by loadCollection /
				// handleGroupReorder, so the last-started write wins and neither
				// a stale refresh nor a stale load can revert a newer snapshot.
				const collGen = ++collectionGen;
				try {
					const fresh = await api.collections.get(ws, coll);
					// Drop if a newer collection write superseded us or the route
					// moved on while fetching.
					if (collGen !== collectionGen || collSlug !== coll) return;
					// Or the signed-in identity moved during the fetch (BUG-3084).
					if (!identityHeld(epochAtEntry)) return;
					collection = fresh;
				} catch {
					// Best-effort; the next save will 409 and self-heal.
				}
				return;
			}
			// Item lifecycle events no longer drive a reconcile from HERE
			// (TASK-2921). The workspace layout does it, for every route rather
			// than only this one — see its `onItemEvent` handler. Leaving a
			// second driver on this page would mean two loops racing on the same
			// workspace for no gain: they are safe together by way of the
			// reconcile token, but the second one buys nothing this route needs.
		});
	});

	// Sync coordinator — handle tab-resume data refresh efficiently
	let unsubscribeSync: (() => void) | null = null;

	// Test-only hook (PLAN-2154 / TASK-2157): exposes the pane controller so e2e
	// can drive `navigatePaneTo` — which has NO real content-link UI caller
	// until TASK-2159/2160 wire relationships/breadcrumb/editor/graph onto
	// `ItemDetail`'s `onOpenTarget` — and read back the depth/ownership stamp.
	// Gated on an opt-in localStorage flag so it adds ZERO surface to
	// production; the e2e harness sets `pad:pane-test-hook=1` before navigating.
	interface PaneTestHook {
		navigatePaneTo: (ref: string) => void;
		closeItemPane: () => void;
		getPaneState: () => ResolvedPaneState;
	}
	function installPaneTestHook() {
		if (!browser) return;
		try {
			if (localStorage.getItem('pad:pane-test-hook') !== '1') return;
		} catch {
			return;
		}
		(window as unknown as { __padPaneController?: PaneTestHook }).__padPaneController = {
			navigatePaneTo: (ref: string) => navigatePaneTo(ref),
			closeItemPane: () => closeItemPane(),
			getPaneState: () => currentPaneState(),
		};
	}
	function removePaneTestHook() {
		if (!browser) return;
		delete (window as unknown as { __padPaneController?: PaneTestHook }).__padPaneController;
	}

	// Warm the item pane's code once the list is up, so the first open
	// rarely waits for it (TASK-2226).
	onMount(() => prefetchItemDetail());

	onMount(() => {
		installPaneTestHook();
		unsubscribeSync = syncService.onSync(async (result) => {
			// Same shape and same reason as the SSE callback above (BUG-3084).
			if (!pageIdentityHeld()) return;
			const epochAtEntry = captureIdentity();
			if (!wsSlug || !collSlug) return;
			// A result names the workspace it was SYNCED FOR (TASK-2921). Every
			// subscriber compares — the field's own doc says so, and four of the
			// five did not until a later pass found them.
			if (result.workspace !== wsSlug) return;
			calendarRefresh++;

			// The reconcile and `markSynced` moved to the workspace layout
			// (TASK-2921) — both are workspace-level, and `markSynced` needs the
			// reconcile's outcome, so it went with it. What stays here is what is
			// genuinely this route's.
			await refreshProgress(wsSlug, collSlug, items);
			if (!identityHeld(epochAtEntry)) return;
			// BUG-2601: renames only travel over the collection_updated
			// SSE; a missed event strands this route on the dead slug and
			// NOTHING above notices — /changes says nothing about
			// collection renames, so a rename-only gap even reports
			// caught_up. Reconcile the route slug by stable id on every
			// sync pass (caught_up included, for exactly that reason).
			await reconcileRouteCollectionSlug();
		});
	});

	onDestroy(() => {
		unsubscribeSSE?.();
		unsubscribeSync?.();
		// A held page write must not run on the unmounted page when a heal settles.
		renameHeal.reset();
		removePaneTestHook();
		// Drop any pending j/k pane-follow so a late timer can't call goto on
		// the unmounted page (PLAN-2105 / TASK-2119).
		cancelPaneFollow();
		// Drop any in-flight `history.go` continuation (and its fallback timer) so
		// a late afterNavigate latch can't write to the unmounted page.
		clearPaneGo();
		// Drop any pending provider-mint settle so a late timer can't write
		// `paneMintRef` on the unmounted page (PLAN-2154 / TASK-2166).
		paneMintSettle.cancel();
		// Scroll save/restore cleanup is owned by createScrollRestoration
		// (snapshot.capture fires on navigate-away; the helper's $effect
		// teardown cancels any in-flight RAF).
	});

	/**
	 * BUG-2601: sync-pass fallback for a MISSED collection-rename SSE.
	 * The collection_updated handler is the primary rename recovery, but
	 * it only fires if the event arrives; a client that missed it
	 * (replay-buffer gap, disconnect) keeps a dead route slug — reloads
	 * and slug-keyed fetches 404 until a manual navigation. After each
	 * sync pass, reconcile the route slug against the live collections
	 * list by STABLE id and re-target exactly like the SSE path —
	 * mirroring the BUG-2272 reorder-404 heal and sharing the same
	 * `renameNav` intent tracker. The decision itself is the pure
	 * `resolveSyncRenameTarget` (renameNav.ts) — see its doc for the
	 * deliberate skips (reused slug, deleted id, rename already in
	 * flight, nothing loaded).
	 */
	async function reconcileRouteCollectionSlug() {
		// SIGNED-IN identity, captured at entry. Distinct from the route capture
		// immediately below, whose comment says "identity" and means the route's
		// (BUG-3084).
		const epochAtEntry = captureIdentity();
		// Capture identity BEFORE the await (no {#key} on this route — a
		// switch mid-await must not navigate the wrong collection).
		const ws = wsSlug;
		const slug = collSlug;
		const baseId = collection?.id ?? null;
		const baseSlug = collection?.slug ?? '';
		if (!ws || !slug || !baseId) return;
		try {
			const list = await api.collections.list(ws);
			// Route or snapshot moved while the list was in flight — a
			// heal computed for the old identity must not fire now.
			if (ws !== wsSlug || slug !== collSlug) return;
			// And the SIGNED-IN identity moved: this heal would navigate the new
			// user to a collection the previous one was looking at, retag their
			// cached rows and refresh their sidebar (BUG-3084).
			if (!identityHeld(epochAtEntry)) return;
			if (collection?.id !== baseId) return;
			const target = resolveSyncRenameTarget({
				collectionId: baseId,
				loadedCollectionSlug: baseSlug,
				routeSlug: slug,
				collections: list,
				renameNav,
				renamedFromSlug: healStrand?.collectionId === baseId && healStrand.from === slug ? slug : null,
			});
			if (!target) return;
			// A user navigation already in flight would be ABORTED by our
			// goto — route props don't update until commit, so the checks
			// above can't see it. Yield; the next sync
			// pass retries if the strand persists.
			if (navigating.to) return;
			// The missed SSE also means the layout's global retag never
			// ran — re-stamp the cached rows' collection_slug by stable id
			// or the healed route renders an empty board (the rows still
			// carry the dead slug and no item delta will ever fix them).
			localIndex.retagCollection(ws, baseId, target, authStore.user?.id ?? null);
			// Refresh the sidebar/pickers off the dead slug too — same
			// side-effect as the SSE + reorder-404 rename paths.
			void collectionStore.loadCollections(ws);
			// replaceState: the healed-away slug is DEAD — Back must not
			// return to a URL that 404s (the item-route
			// healer already replaces). With Chat open it closes first, then replaces.
			healRoute(target, true);
		} catch {
			// Best-effort heal — the next sync pass retries.
		}
	}

	/**
	 * Drive a /items-changes delta apply against the local store. Used
	 * by the SSE event handler and the syncService incremental path —
	 * both signal "something on the server changed; reconcile". The
	 * store's per-row seq guards make the call idempotent even when
	 * SSE + sync both fire for the same change.
	 *
	 * Loops until the cursor stops advancing (the server caps each
	 * response; deeply-behind tabs need multiple pages). Hard cap at
	 * 50 iterations to defend against pathological loops, matching
	 * localIndex.bootstrap's reconcile loop.
	 *
	 * Returns true on a clean catch-up, false on any failure / cap
	 * trip so the caller can avoid advancing its own cursor against a
	 * stale local cache (TASK-1357).
	 */
	async function deltaSync(ws: string): Promise<boolean> {
		const epochAtEntry = captureIdentity();
		try {
			// The reconcile itself is the STORE's (TASK-2921). This page used
			// to carry its own copy of the loop — token discipline, both scope
			// checks, catch-up detection and the ask-clearing — and the copies
			// had drifted: this one reimplemented nothing but also checked no
			// generation, while bootstrap's reimplemented `ensureProjectionScope`
			// inline. What stays here is what is genuinely the page's: the error
			// banner and the reset on a 401/403.
			//
			// `false` means the loop hit its page cap without catching up —
			// pretend success at the page level so we don't thrash, but tell the
			// caller it wasn't a clean catch-up.
			const caughtUp = await localIndex.reconcile(ws);
			// `false` is the honest answer when the signed-in identity moved
			// mid-reconcile: it means "not a clean catch-up", and an answer
			// fetched for someone else is not one (BUG-3084).
			if (!identityHeld(epochAtEntry)) return false;
			return caughtUp;
		} catch {
			// 401 (session expired) / 403 (access revoked) mean the cache is no
			// longer ours to display, and BOTH the purge and the resulting
			// 'error' state are the STORE's now (TASK-2921): `reconcile` runs
			// `dropCacheForAuthError` before it rethrows, so `indexError` is
			// already true by the time we land here and the banner needs nothing
			// from this page. The 401 /login redirect still happens in
			// api/client.ts as before.
			//
			// The page-local `deltaSyncFailed` flag this used to set existed for
			// one reason: the old reaction was `localIndex.reset(ws)`, which
			// DELETES the state entry and with it the 'error' the banner reads,
			// so the page pinned at "Loading…" forever without a private memo.
			// Clearing in place removes the need for the memo, and every other
			// route gets the banner-worthy state for free.
			return false;
		}
	}

	async function refreshProgress(ws: string, coll: string, itemList: typeof items) {
		const epochAtEntry = captureIdentity();
		if (coll === 'plans') {
			const progress = await api.items.plansProgress(ws).catch(() => []);
			if (!identityHeld(epochAtEntry)) return;
			itemProgress = plansProgressToMap(progress);
			progressLabel = 'tasks';
		} else {
			// Non-plans collections: prefer child-item progress (real linked
			// children) per item; fall back to markdown-checkbox progress for
			// items with none (BUG-1509). `showArchived` keeps badges on
			// archived items (PR #491). Shared fetch+merge (TASK-2029).
			const map = await fetchCollectionProgress(ws, coll, { includeArchived: showArchived });
			if (!identityHeld(epochAtEntry)) return;
			itemProgress = map;
		}
	}

	// Monotonic load token (plain, non-reactive) guarding against a
	// superseded fetch committing stale state. A slow load for
	// collection A that resolves AFTER the route already switched to B
	// must not overwrite B's `collection` / `metaError` / `metaLoading`.
	// Every entry bumps the token; each awaited
	// result checks it's still the latest before writing.
	let loadSeq = 0;

	// UNIFIED collection-snapshot generation (BUG-2265): bumped by EVERY
	// operation that assigns `collection` — loadCollection, the SSE
	// collection_updated refresh, and handleGroupReorder — so the last-STARTED
	// write wins and a stale in-flight continuation (e.g. a slow load resolving
	// after a fresh SSE refresh, which uses a different lifecycle than loadSeq)
	// can't revert the collection and its concurrency token. `loadSeq` still
	// guards the route-load's OTHER state (views/members/progress); this token
	// is dedicated to the `collection` object itself.
	let collectionGen = 0;

	async function loadCollection(ws: string, coll: string, includeArchived = false) {
		const seq = ++loadSeq;
		const collGen = ++collectionGen;
		metaLoading = true;
		metaError = null;
		// Reset for the new route; only flips back to `true` once
		// `loadUrlFilters()` below has actually run for THIS load (guarded
		// by the same `seq !== loadSeq` supersede-check). Deliberately NOT
		// derived from `metaLoading` alone: on a
		// failed load (a genuine 404, or a transient error), `metaLoading`
		// still flips back to `false` in the `finally` block below even
		// though `loadUrlFilters()` never ran — `urlFiltersLoaded` stays
		// `false` through that path, correctly keeping the unparented
		// URL-sync effect from firing with stale filter state while this
		// route is erroring.
		urlFiltersLoaded = false;
		// Cleared per load: a successful fetch must not leave the previous
		// load's degraded banner up (TASK-2946).
		metaFromCache = false;
		// RE-STAMPED HERE, before any await: the epoch that matters is the one
		// current when THIS page's data was loaded, not the one current when the
		// module first evaluated. A route component that survives an identity
		// change without remounting — which, per the fence's header comment, is
		// every sign-in from anonymous — would otherwise compare against a dead
		// epoch for the rest of its life (BUG-3084).
		identityEpochAtLoad = authStore.identityEpoch;
		const epochAtEntry = identityEpochAtLoad;
		try {
			// Items now flow through localIndex (the `items` $derived
			// above reads `getByCollection`). We still fetch the
			// collection metadata + saved views + members directly,
			// AND ensure the workspace is bootstrapped — but the
			// bootstrap effect upstream is what drives the items
			// store, so the parallel work is metadata-only here.
			const [collData, viewsData, membersData] = await Promise.all([
				api.collections.get(ws, coll),
				api.views.list(ws, coll).catch(() => [] as View[]),
				api.members.list(ws).catch(() => ({ members: [], invitations: [] })),
			]);
			// A newer load started while this one was in flight — drop
			// this result so it can't overwrite the current route's state.
			if (seq !== loadSeq) return;
			// A different question: this metadata was fetched for whoever was
			// signed in when the load started (BUG-3084).
			if (!identityHeld(epochAtEntry)) return;
			// Gate the collection SNAPSHOT on the unified generation: a newer
			// SSE refresh (which bumps collectionGen but not loadSeq) may have
			// landed fresher data since this load began — don't revert it. The
			// route-load's other state below stays on loadSeq.
			if (collGen === collectionGen) collection = collData;
			savedViews = viewsData;
			workspaceMembers = membersData.members ?? [];
			activeViewId = null;

			// Fetch progress badges for the collection's items. Shared
			// fetch+merge helpers (TASK-2029); the seq-guard, label, and
			// error handling stay here (per call site).
			if (coll === 'plans') {
				try {
					const progress = await api.items.plansProgress(ws);
					if (seq !== loadSeq) return;
					if (!identityHeld(epochAtEntry)) return;
					itemProgress = plansProgressToMap(progress);
					progressLabel = 'tasks';
				} catch {
					// Don't clear a newer load's progress badges if this
					// stale load's progress fetch rejected.
					if (seq !== loadSeq) return;
					// Nor the badges of a DIFFERENT USER: a rejection is a
					// commit too, and `seq` says nothing about who asked
					// (BUG-3084).
					if (!identityHeld(epochAtEntry)) return;
					itemProgress = {};
				}
			} else {
				// Non-plans collections: prefer child-item progress (real
				// linked children, label "tasks") per item; fall back to
				// markdown-checkbox progress (label "done") for items that
				// have no linked children (BUG-1509). `includeArchived`
				// keeps the archived-items toggle's badges (PR #491).
				try {
					const map = await fetchCollectionProgress(ws, coll, { includeArchived });
					if (seq !== loadSeq) return;
					if (!identityHeld(epochAtEntry)) return;
					itemProgress = map;
					progressLabel = 'done';
				} catch {
					// Don't clear a newer load's progress badges if this
					// stale load's progress fetch rejected.
					if (seq !== loadSeq) return;
					// Nor the badges of a DIFFERENT USER: a rejection is a
					// commit too, and `seq` says nothing about who asked
					// (BUG-3084).
					if (!identityHeld(epochAtEntry)) return;
					itemProgress = {};
				}
			}

			// `relationLabels` is computed reactively below — no need
			// to populate it here. (Pre-localIndex this was a one-shot
			// fetch; now plans flow into the local store and the
			// derived map below picks them up as they hydrate.)

			// A newer load may have started during the progress awaits —
			// don't apply this (stale) collection's view/sort/filter state
			// over the current route's.
			if (seq !== loadSeq) return;
			if (!identityHeld(epochAtEntry)) return;
			// Set view mode: URL param > localStorage > collection default
			const settings = parseSettings(collData);
			const defaultMode: ViewMode = isViewMode(settings.default_view) ? settings.default_view : 'board';
			viewMode = loadViewMode(ws, coll, defaultMode);
			calendarConfig = loadCalendarConfig(ws, coll);
			sortMode = loadSortMode(ws, coll);
			sortReversed = loadSortReversed(ws, coll);

			// Override with URL params if present
			loadUrlFilters();
			urlFiltersLoaded = true;
		} catch (err) {
			// Superseded by a newer load — don't clobber the current
			// route's state with this stale failure.
			if (seq !== loadSeq) return;
			// A failure fetched under the previous identity is not this user's
			// error to be shown (BUG-3084).
			if (!identityHeld(epochAtEntry)) return;
			// Distinguish a genuine not-found from a transient failure
			// (BUG-2025). Only a real 404 (`not_found`) collapses to the
			// terminal "Collection not found" empty state; a network
			// blip / 5xx / 429 sets `metaError` so the template shows an
			// error + Retry affordance instead of masking a live
			// collection as deleted.
			if (err instanceof PadApiError && err.code === 'not_found') {
				// Same generation gate as the success path — don't null a
				// collection a newer SSE refresh just repopulated.
				if (collGen === collectionGen) collection = null;
				metaError = null;
				// `items` is derived from localIndex; nothing to clear here.
				// A missing collection shows the empty / not-found state via
				// the `collection` null branch in the template.
			} else {
				// TRANSIENT failure — and the one case where the durable cache
				// can answer instead of an error card (TASK-2946). The rows are
				// already here: `items` is derived from localIndex, which
				// hydrates from IDB before it fetches, so a cold offline load
				// had the user's rows in hand while this page said it could not
				// load the collection.
				//
				// Only reached on a NON-404. A genuine `not_found` above must
				// never render from cache: "deleted" and "unreachable" are
				// different answers and the cache can only speak to the second
				// (BUG-2025 drew that line; this keeps it).
				//
				// The scope fence is inside `cachedCollection` — a cached list
				// whose stamp disagrees with the durable rows' epoch is refused
				// there, so this cannot render a collection the caller may no
				// longer be able to see. That is the disclosure TASK-2922 closed
				// for rows, and it would arrive here through a second door.
				const cached = await collectionStore.cachedCollection(ws, coll);
				if (seq !== loadSeq) return;
				// The cache is scoped to the durable rows' epoch, not to the
				// signed-in user; rendering it after an identity change would
				// show the previous user's collection to the new one (BUG-3084).
				if (!identityHeld(epochAtEntry)) return;
				if (cached && collGen === collectionGen) {
					collection = cached;
					metaError = null;
					// The page is honest about what it is showing: the rows and
					// the collection are both from disk and neither has been
					// confirmed against the server this load.
					metaFromCache = true;
				} else {
					metaError = err instanceof Error ? err : new Error('Failed to load collection');
				}
			}
		} finally {
			// Only the latest load owns the loading flag — a superseded
			// load must not flip it false out from under the current one.
			// NOT identity-fenced, deliberately: this is the one write that must
			// happen on every exit path. A load abandoned by the fence above
			// leaves the spinner up for ever if this is skipped, and the flag
			// discloses nothing about either user (BUG-3084).
			if (seq === loadSeq) metaLoading = false;
		}
	}

	let settings = $derived(collection ? parseSettings(collection) : null);
	let quickActions = $derived<QuickAction[]>(settings?.quick_actions ?? []);
	let schema = $derived(collection ? parseSchema(collection) : null);
	let groupField = $derived(
		viewMode === 'board'
			? (settings?.board_group_by ?? 'status')
			: (settings?.list_group_by ?? 'status')
	);

	/**
	 * The group field's SCHEMA entry — what a lane key has to be converted back
	 * through before it is written (BUG-3057). `undefined` for a `board_group_by`
	 * naming a field the schema does not declare, which `laneWriteValue` treats
	 * as "write the key", matching the server's orphan-key handling.
	 */
	let groupFieldDef = $derived(schema?.fields.find((f) => f.key === groupField));

	let statusOptions = $derived(collection ? getStatusOptions(collection) : []);

	/** Schema keys whose filter value names an item rather than an option. */
	/** Declared type per schema key, for `fieldMatches`. */
	let schemaFieldTypes = $derived(
		new Map((schema?.fields ?? []).map((f) => [f.key, f.type] as const)),
	);
	let relationFilterKeys = $derived(
		new Set((schema?.fields ?? []).filter((f) => isRelationType(f.type)).map((f) => f.key)),
	);

	let filteredItems = $derived.by(() => {
		let result = items;

		// Apply field filters
		for (const [key, value] of Object.entries(activeFilters)) {
			result = result.filter((item) => {
				// Parent filter uses the parent link, not fields JSON
				// Also accept legacy 'phase' key for backward compat with saved views
				if (key === 'parent' || key === 'phase') {
					return item.parent_link_id === value;
				}
				const fields = parseFields(item);
				// A RELATION value is compared trimmed (TASK-2998). The board already trimmed, so without this an item
				// storing `" id-red "` sat in the `Red` lane and vanished when
				// you filtered for `Red` — one value, two answers, one screen
				// apart. Every other field type keeps strict equality.
				if (relationFilterKeys.has(key)) {
					return relationFilterMatches(fields[key], value);
				}
				// `fieldMatches`, not `===` (BUG-3052 unit 3): the filter keeps an
				// item iff it sits in that lane, so a `5` stored in a select is
				// found by filtering for `'5'`, and a multi_select array by any
				// one of its values.
				return fieldMatches(fields[key], value, schemaFieldTypes.get(key));
			});
		}

		// Apply tag filter (OR semantics): keep items carrying ANY selected
		// tag. Tags are a top-level column (not in `fields` JSON), so this
		// is its own branch — mirroring the `parent`/`phase` special-case
		// above. `parseTags` tolerates the JSON-array-string shape the
		// local index stores.
		if (selectedTags.length > 0) {
			const wanted = new Set(selectedTags);
			result = result.filter((item) =>
				parseTags(item).some((t) => wanted.has(t)),
			);
		}

		// Apply the "Unparented only" chip (TASK-2099 / PLAN-2095): keep
		// items the local-first projection marked structurally loose. Gated
		// on `unparentedApplied` (intent AND confirmed unrestricted scope —
		// DR-2), not raw `unparentedFilter`, so a restricted caller's
		// carried-over intent never filters anything.
		//
		// `!== false` (optimistic-inclusive), not `=== true`: a full
		// mutation response (create/update) intentionally omits local-
		// first-only projections (see `localIndex.svelte.ts::toSkinny` /
		// `preserveProjectionMetadata`), so a just-created item's optimistic
		// row carries `is_unparented: undefined` until the authoritative
		// index/delta row lands and merges it in. Requiring strict `true`
		// made a brand-new loose item — the exact case a user creating
		// while this filter is active most wants to see — flash out of the
		// list immediately after creation. Every
		// AUTHORITATIVE row for an unrestricted caller always carries the
		// bit (Phase 1 / TASK-2096), so `undefined` here is bounded to that
		// narrow optimistic window, not a permanent unknown; an item that
		// turns out to be parented is corrected out on the next delta.
		if (unparentedApplied) {
			result = result.filter((item) => item.is_unparented !== false);
		}

		// Apply search query. PLAN-1343 Phase 3b: the local path
		// populates `searchResultRank` synchronously (sub-ms) so the
		// filter just intersects. The substring fallback below covers
		// the body:/content: server-FTS path while its 200ms debounce
		// is in flight — and the very narrow window after a cold
		// workspace load where indexReady is still false.
		//
		// Critically: AFTER filtering, sort matched items by rank so
		// localSearch's exact-ref hoist + boost tuning (TASK-1367)
		// surfaces in the UI. Otherwise the natural `updated_at DESC`
		// order from `localIndex.getByCollection` would override the
		// ranking (TASK-1367).
		if (searchQuery.trim() && searchResultRank !== null) {
			const rank = searchResultRank;
			result = result
				.filter((item) => rank.has(item.id))
				.sort((a, b) => (rank.get(a.id) ?? 0) - (rank.get(b.id) ?? 0));
		} else if (searchQuery.trim()) {
			// Fallback to client-side substring scan while the server
			// FTS response is pending or the local index is mid-bootstrap.
			const q = searchQuery.trim().toLowerCase();
			result = result.filter((item) => {
				if (item.title.toLowerCase().includes(q)) return true;
				const fields = parseFields(item);
				return Object.values(fields).some(
					(v) => typeof v === 'string' && v.toLowerCase().includes(q)
				);
			});
		}

		return result;
	});

	// Per-collection tag counts for the filter chips. Computed client-side
	// from `items` (already collection-scoped via localIndex, and already
	// honoring the `showArchived` toggle) — no network round-trip, and the
	// counts reflect the full collection so each chip's number is stable
	// regardless of which other tags are selected (OR semantics). Ordered
	// by count desc then tag asc to match the workspace tags page.
	let tagCounts = $derived.by(() => {
		const counts = new Map<string, number>();
		for (const item of items) {
			for (const tag of parseTags(item)) {
				counts.set(tag, (counts.get(tag) ?? 0) + 1);
			}
		}
		return [...counts.entries()]
			.map(([tag, count]) => ({ tag, count }))
			.sort((a, b) => b.count - a.count || a.tag.localeCompare(b.tag));
	});

	// Tag suggestions for the lane "Tag all" action (TASK-1672) — the
	// workspace's tags by frequency.
	let tagSuggestions = $derived(tagCounts.map((t) => t.tag));

	const emptyHintMap: Record<string, string> = {
		tasks: '/pad break down my current work into tasks',
		ideas: "/pad I have an idea for...",
		plans: '/pad create a plan for what I\'m working on',
		docs: '/pad document the architecture of this project',
		conventions: '/pad what conventions should this project follow?',
		playbooks: '/pad set up playbooks for our workflow',
		bugs: '/pad triage open issues in this project',
	};

	// A collection slug is user-chosen: own keys only (BUG-3054).
	let emptyHint = $derived(ownValue(emptyHintMap, collSlug) ?? null);

	let filtersOpen = $state(false);
 let calendarFilter = $derived(calendarFilters(activeFilters, selectedTags, searchQuery, unparentedApplied, {
  includeArchived: showArchived || parsedSearch.archived,
  structuredSearch: parsedSearch.body || !!parsedSearch.collection || parsedSearch.itemNumber !== undefined || !!parsedSearch.ref,
 }));
	let hasActiveFilters = $derived(searchQuery.trim() !== '' || Object.keys(activeFilters).length > 0 || selectedTags.length > 0 || unparentedApplied);

	// ── Viewport detection ───────────────────────────────────────────────
	// On mobile the 3-icon view toggle (list/board/table) is swapped for a
	// chip trigger that opens a BottomSheet with labeled options — the raw
	// icon glyphs are ambiguous on touch and a labeled sheet is clearer.
	// Desktop keeps the segmented toggle unchanged. Uses the shared breakpoint
	// store (TASK-2028).
	let viewSheetOpen = $state(false);

	// Toolbar consolidation (PLAN-2290 Phase 3 / TASK-2293): the desktop
	// segmented view toggle + saved-views tab bar merge into one View menu;
	// sort becomes an icon menu; archived/edit/share live in the ⋯ menu.
	let viewMenuOpen = $state(false);
	let viewMenuTrigger = $state<HTMLElement | undefined>(undefined);
	let sortMenuOpen = $state(false);
	let sortMenuTrigger = $state<HTMLElement | undefined>(undefined);
	let collMenuOpen = $state(false);
	let collMenuTrigger = $state<HTMLElement | undefined>(undefined);

	const VIEW_CHOICES = [
		{ mode: 'list' as const, label: 'List', icon: '☰' },
		{ mode: 'board' as const, label: 'Board', icon: '▦' },
		{ mode: 'table' as const, label: 'Table', icon: '☷' },
		{ mode: 'calendar' as const, label: 'Calendar', icon: '▦' }
	];

	let viewModeIcon = $derived(VIEW_CHOICES.find((v) => v.mode === viewMode)?.icon ?? '▦');

	// If the viewport crosses above the mobile breakpoint while the sheet is
	// open (e.g. rotation), close it so a return to mobile doesn't immediately
	// re-mount the open sheet. Reads the shared breakpoint flag; writes only
	// `viewSheetOpen`, so no self-invalidation.
	$effect(() => {
		if (!viewport.isMobile) { viewSheetOpen = false; viewSheetFields = false; }
	});
	let viewModeLabel = $derived(
		VIEW_CHOICES.find(v => v.mode === viewMode)?.label ?? 'List'
	);
	// The view trigger names the active saved view when there is one
	// (TASK-3592); a view deleted while active falls back to the mode.
	let activeViewName = $derived(
		activeViewId ? (savedViews.find((v) => v.id === activeViewId)?.name ?? null) : null
	);
	let viewTriggerLabel = $derived(activeViewName ?? viewModeLabel);

	// With the panel closed, a filtered view says so (TASK-3592): what is
	// filtered, "N of M", and a Clear. Clear is the View menu's "All".
	let filterSummary = $derived(
		filterSummaryParts({
			filters: activeFilters,
			tags: selectedTags,
			search: searchQuery,
			unparented: unparentedApplied,
			fieldLabel: (key) =>
				key === 'parent' || key === 'phase'
					? 'parent'
					: (schema?.fields.find((f) => f.key === key)?.label ?? key),
			valueLabel: (key, value) => {
				if (key === 'parent' || key === 'phase') return relationLabels[value] ?? value;
				if (relationFilterKeys.has(key) && wsSlug) {
					return relationSummaryLabel(
						value,
						(id) => localIndex.findByIdOrSlug(wsSlug, id),
						schema?.fields.find((f) => f.key === key)?.collection,
						new Set(collectionStore.collections.map((c) => c.slug)),
					);
				}
				return value;
			},
		})
	);
	let itemCountLabel = $derived(filteredCountLabel(filteredItems.length, items.length, hasActiveFilters));

	function selectViewMode(mode: ViewMode) {
		saveViewMode(mode);
		updateUrlFilters();
		if (mode === 'calendar' && !calendarConfig.date_field && viewport.isMobile) { viewSheetFields = true; return; }
		viewSheetOpen = false;
		if (mode === 'calendar' && !calendarConfig.date_field) calendarPickerOpen = true;
	}

	function singularName(): string {
		return collection ? singularCollectionName(collection.name) : 'item';
	}

	function handleFilterChange(filters: Record<string, string>) {
		activeFilters = filters;
		// Mutual exclusivity with the unparented chip (PLAN-2095 DR-3):
		// setting a specific-parent filter clears "Unparented only".
		if (filtersSetParent(filters) && unparentedFilter) {
			unparentedFilter = false;
		}
		updateUrlFilters();
	}

	// Mutual exclusivity in the other direction: switching the "Unparented
	// only" chip on clears any specific-parent filter (PLAN-2095 DR-3).
	function handleUnparentedChange(value: boolean) {
		unparentedFilter = value;
		if (value) {
			activeFilters = clearParentFilter(activeFilters);
		}
		updateUrlFilters();
	}

	function handleTagFilterChange(tags: string[]) {
		selectedTags = tags;
		updateUrlFilters();
	}

	// The search box writes the URL on a debounce (TASK-2232, audit C94). Each
	// keystroke used to run a full same-page `goto` (router, replaceState,
	// afterNavigate), and Safari rate-limits replaceState (about 100 per 30s)
	// and then throws SecurityError, so a long query broke search there.
	// `searchQuery` itself stays immediate, so local results still follow every
	// key; only the address lags. The timer is dropped when the page leaves
	// this collection, and on destroy, so it never navigates anywhere the user
	// has already left.
	function scheduleSearchUrlSync() {
		clearTimeout(searchUrlSyncTimer);
		const ws = wsSlug;
		const coll = collSlug;
		const epochAtSchedule = captureIdentity();
		searchUrlSyncTimer = setTimeout(() => {
			searchUrlSyncTimer = undefined;
			// A new identity's page owns its own address; nor may a sync for a
			// collection the page has left navigate back to it.
			if (!identityHeld(epochAtSchedule)) return;
			if (ws !== wsSlug || coll !== collSlug) return;
			updateUrlFilters();
		}, SEARCH_URL_SYNC_MS);
	}
	onDestroy(() => clearTimeout(searchUrlSyncTimer));

	function handleSearchChange(query: string) {
		// Pure setter — the reactive effect below runs the actual search.
		// Keeping this small means non-input entry points (URL load via
		// `loadUrlFilters`, programmatic clears) get the same search
		// behavior without duplicating the local/server dispatch logic
		// (shared `?q=body:foo` URLs previously
		// landed in the local fallback because `loadUrlFilters` set
		// `searchQuery` directly and never invoked the dispatch).
		searchQuery = query;
		scheduleSearchUrlSync();
	}

	// Search dispatch. Tracks `searchQuery` (any entry point that mutates
	// it — typed input, URL load, programmatic clears), `wsSlug` /
	// `collSlug` (navigation across workspaces or collections must drop
	// stale results and re-issue against the new route), `showArchived` (re-run local search when archived rows toggle
	// in/out of scope), and `indexReady` (cold load: query typed before
	// bootstrap finishes; kick the search once the index hydrates).
	// Body-prefix queries route to server FTS with a 200ms debounce;
	// everything else hits the in-memory MiniSearch index synchronously.
	$effect(() => {
		void showArchived;
		void indexReady;
		// Track the localSearch mutation epoch so SSE-driven upserts /
		// removes refresh `searchResultRank` while a query is active —
		// without this, a row created after the query was typed would
		// stay hidden (and a row edited out of relevance would stay
		// visible) until the user retyped (TASK-1364).
		void localSearch.epoch(wsSlug);
		const trimmed = searchQuery.trim();
		// Snapshot the route at effect-run time so a navigation mid-flight
		// can't let an old response populate the new route.
		const snapshotWs = wsSlug;
		const snapshotColl = collSlug;

		clearTimeout(searchTimeout);
		bodySearchCapped = false;
		if (!trimmed) {
			searchResultRank = null; // null = no search active
			return;
		}

		// Reuse the page-level parsed query so the prefix vocabulary
		// (`body:`, `coll:`, `is:archived`, `#5`, ref) — TASK-1367 —
		// drives this effect AND the `items` derived view's archived
		// inclusion uniformly.
		const parsed = parsedSearch;
		// The toggle OR the `is:archived` token, as the items view reads it.
		const archivedInView = showArchived || parsed.archived;

		// `body:` / `content:` prefix — fall through to the server FTS
		// endpoint, which searches the rich-text body. The local index
		// does not hold `content` by design (DOC-1342 decision #4), so
		// this prefix is the only way to grep bodies. A 200ms debounce
		// keeps the network path hammer-resistant while typing.
		if (parsed.body) {
			const bodyQuery = parsed.text;
			if (!bodyQuery) {
				searchResultRank = null;
				return;
			}
			// Clear stale results immediately so the substring fallback
			// renders while the network response is pending.
			searchResultRank = null;
			const snapshotQuery = trimmed;
			const snapshotArchived = archivedInView;
			// The server's /search page size. The walk stops at BODY_SEARCH_MAX,
			// so a body search with more matches than that can still hide one
			// the filters would keep: that is the bound, and the page shows a
			// notice when it bites. The local path has none.
			const BODY_SEARCH_PAGE = 200;
			// Fenced INSIDE the timer body, not at the effect: 200ms separates
			// the two, and a check at the effect says nothing about who is
			// signed in when this fires (BUG-3084).
			//
			// UNTRACKED, and this is the whole bug rather than a tidy-up
			// (BUG-3084 checkpoint 18). `captureIdentity()` reads
			// `authStore.identityEpoch`, which is `$state`, so reading it HERE —
			// synchronously inside the effect — made this effect depend on the
			// epoch. An identity change then re-ran the effect, which
			// `clearTimeout`s the armed timer and arms a new one still reading
			// `searchQuery` (the PREVIOUS user's typed text) while capturing the
			// NEW epoch. 200ms later the fence below passed, because the epoch it
			// captured was current, and the previous session's query went to the
			// server under the new identity with its results rendered.
			//
			// The fence never failed. It was RE-CREATED by the framework at the
			// one moment it needed to stay put — so the fix is to stop the
			// dependency, not to strengthen the check. Untracking keeps exactly
			// what this line is for ("the epoch when this query was scheduled")
			// and removes the re-arm.
			const epochAtSchedule = untrack(() => captureIdentity());
			searchTimeout = setTimeout(async () => {
				if (!identityHeld(epochAtSchedule)) return;
				// Stale-response guard: drop the result if the user
				// navigated away or changed the query while a page was
				// in flight, or a newer run of this effect armed its own
				// timer (same query, so the snapshots alone cannot tell;
				// a multi-page walk is long enough to be overtaken).
				const myTimer = searchTimeout;
				const moved = () =>
					searchTimeout !== myTimer ||
					searchQuery.trim() !== snapshotQuery ||
					wsSlug !== snapshotWs ||
					collSlug !== snapshotColl ||
					(showArchived || parsedSearch.archived) !== snapshotArchived;
				try {
					// Every match, page by page, not the first 200 (BUG-3710):
					// the active filters apply in `filteredItems`, AFTER this
					// rank map, so a capped map hid a match that sat past the
					// cap behind ones the filters then removed. The server
					// pages at 200; BODY_SEARCH_MAX bounds the walk.
					const ranked: string[] = [];
					let capped = false;
					for (;;) {
						const resp = await api.search(bodyQuery, {
							workspace: snapshotWs,
							collection: snapshotColl,
							limit: BODY_SEARCH_PAGE,
							offset: ranked.length,
							includeArchived: snapshotArchived,
						});
						if (moved() || !identityHeld(epochAtSchedule)) return;
						const page = resp.results ?? [];
						for (const r of page) ranked.push(r.item.id);
						// Stopped by the max with more matches left: a full last
						// page, and no total saying this was all of them.
						if (ranked.length >= BODY_SEARCH_MAX && page.length >= BODY_SEARCH_PAGE && ranked.length < (resp.total ?? Infinity)) {
							capped = true;
							break;
						}
						if (page.length < BODY_SEARCH_PAGE || ranked.length >= (resp.total ?? 0) || ranked.length >= BODY_SEARCH_MAX) break;
					}
					searchResultRank = new Map(ranked.map((id, i) => [id, i]));
					bodySearchCapped = capped;
				} catch {
					// The same fence as the success arm, including the timer:
					// an overtaken walk whose page fails must not clear the
					// newer run's results (BUG-3710).
					if (identityHeld(epochAtSchedule) && !moved()) {
						searchResultRank = null;
					}
				}
			}, 200);
			return;
		}

		// Local path (default). MiniSearch is sub-millisecond for 5,000
		// rows — runs synchronously on every dependency change. PLAN-1343
		// Phase 3b acceptance: keystroke → first results <50ms P95.
		// When the index isn't ready yet (very narrow cold-load window),
		// leave `searchResultRank = null` so the substring fallback in
		// `filteredItems` kicks in until hydrate completes.
		if (!indexReady) {
			searchResultRank = null;
			return;
		}
		// Pass the raw query to localSearch — it owns prefix parsing so
		// the `coll:` / `is:archived` / `#N` / ref vocabulary works
		// uniformly across consumers (collection page + CommandPalette,
		// TASK-1367).
		// No cap (BUG-3710): the active filters apply in `filteredItems`,
		// AFTER this rank map, so a capped map hid every match past the cap,
		// including ones the filters would keep. MiniSearch already returns
		// every match; the limit only truncated them.
		const hits = localSearch.search(snapshotWs, trimmed, {
			collection: snapshotColl,
			includeArchived: archivedInView,
			limit: Infinity,
		});
		searchResultRank = new Map(hits.map((h, i) => [h.id, i]));
	});

	/**
	 * Write one field on one item, from a lane move or from a status chip.
	 *
	 * `fieldKey` is EXPLICIT because two different intents arrive here and they
	 * do not name the same field (BUG-3057). A drag
	 * between lanes means "put this item in THIS LANE" — the group field. A
	 * status chip means "set this item's STATUS" — the `status` field and
	 * nothing else. With `groupField` hardcoded, the TABLE's status chip, whose
	 * options come from the `status` schema field, wrote its value into whatever
	 * `list_group_by` named: on a table grouped by `priority`, clicking a status
	 * chip set the priority. Defaulting to `groupField` leaves every drag caller
	 * unchanged.
	 *
	 * The same conflation exists for the status chip on a LIST/BOARD card, where
	 * one prop serves both the drag and the chip — that needs a second callback
	 * through those components rather than an argument here, and is BUG-3068.
	 */
	// Single-move undo/redo state for this collection page. Plain values, NOT
	// `$state`: nothing renders from them.
	const moveHistory = new MoveHistory();
	let pageAlive = true;
	onDestroy(() => {
		pageAlive = false;
		moveHistory.clear();
	});

	async function commitFieldWrite(
		ws: string,
		item: Item | ItemIndexRow,
		fieldKey: string,
		value: unknown,
		opts: { expectedSeq?: number } = {}
	): Promise<Item | null> {
		const epochAtEntry = captureIdentity();
		const fieldsPatch = { [fieldKey]: value };
		const parentRef = formatItemRef(item) ?? item.slug;

		// Record the scope epoch at each request's issue time (BUG-2098). The
		// force-retry below can fire seconds later, after a user confirmation —
		// long enough for a projection resync to bump the epoch — so it must
		// capture its OWN epoch, not reuse the first request's. Setting it inside
		// doUpdate, right before the network call, gives each attempt the epoch
		// that was live when it was issued; a stale one makes upsert() refuse it.
		let epoch = localIndex.scopeEpochFor(ws);
		const doUpdate = (force: boolean) => {
			epoch = localIndex.scopeEpochFor(ws);
			return api.items.update(ws, item.id, {
				fields_patch: fieldsPatch,
				...(opts.expectedSeq !== undefined ? { expected_seq: opts.expectedSeq } : {}),
				...(force ? { force: true } : {}),
			});
		};

		try {
			const updated = await doUpdate(false);
			// The `epoch` above is the PROJECTION scope, not the signed-in
			// identity: `localIndex.upsert`'s own comment says its three
			// refusals bump only on this tab's resync, so none of them moves
			// when the user changes (BUG-3084).
			if (!identityHeld(epochAtEntry)) return null;
			// Push the canonical post-update row into the local index;
			// the `items` derived view re-renders automatically.
			localIndex.upsert(ws, updated, epoch);
			return updated;
		} catch (e) {
			if (opts.expectedSeq !== undefined && e instanceof PadApiError && e.code === 'update_conflict') {
				throw e;
			}
			// BUG-1538 / TASK-1539: the server's open-children guard
			// (IDEA-1494) returns a structured 409 when transitioning a
			// parent to a terminal status while it still has open
			// children. Branch on the error shape so a USER cancel of
			// the modal doesn't get logged as an "update failure" and
			// the toast/log noise matches user intent.
			if (isOpenChildrenError(e) || (e instanceof PadApiError && e.code === 'schedule_active')) {
				let forced;
				try {
					// Still worth asking if it waits in the queue (BUG-3046). This
					// page has no per-item write order, so identity is the only
					// fence it can offer; an identity change already abandons the
					// queue (BUG-3005), so this is belt, stated as such.
					forced = await confirmOpenChildrenOrThrow(e, parentRef, () => doUpdate(true), () =>
						identityHeld(epochAtEntry)
					);
				} catch (retryErr) {
					if (opts.expectedSeq !== undefined && retryErr instanceof PadApiError && retryErr.code === 'update_conflict') {
						throw retryErr;
					}
					// The retry-with-force itself failed (network /
					// 500 / fresh validation error). Surface that
					// distinctly from the original guard.
					const msg = retryErr instanceof Error ? retryErr.message : 'Failed to update status';
					console.error('Forced status update failed:', retryErr);
					// The failure toast is fenced too: the request was refused
					// FOR THE NEW USER and the message still reaches them
					// otherwise. The throw is not — BoardView must unwind its
					// optimistic reorder either way (BUG-3084).
					if (identityHeld(epochAtEntry)) toastStore.show(msg, 'error');
					throw retryErr;
				}
				if (forced) {
					// The force-retry sits behind a USER CONFIRMATION, so its
					// window is the widest on this page — seconds, not the
					// round-trip (BUG-3084).
					if (!identityHeld(epochAtEntry)) return null;
					localIndex.upsert(ws, forced, epoch);
					return forced;
				}
				// User canceled the override. Quiet info toast — this
				// is an intentional no-op, not a failure. Re-throw so
				// the BoardView drag-handler can unwind its optimistic
				// reorder.
				if (identityHeld(epochAtEntry)) toastStore.show('Status change canceled', 'info');
				throw e;
			}
			// Any other failure mode — network, validation, 500, etc.
			console.error('Failed to update item:', e);
			if (identityHeld(epochAtEntry)) toastStore.show('Failed to update status', 'error');
			throw e; // Re-throw so BoardView knows the move failed
		}
	}

	async function handleStatusChange(item: Item, newValue: string, fieldKey: string = groupField) {
		if (!wsSlug) return;
		const epochAtEntry = captureIdentity();
		// BUG-3049: patch ONLY the group field. This used to read the item's
		// fields, set one key and send the whole blob back as a full replace,
		// so a concurrent field edit landing between the read and the write was
		// reverted. `fields_patch` merges per key under the row lock
		// (internal/store/items.go::mergeFieldsPatch), so no other field is
		// reachable by this write at all.
		// BUG-3057: a lane key is a STRING projection of the value, and assigning
		// it straight back sent a string to a field the schema says holds
		// something else. The server REFUSES those writes (`"0"` into a number,
		// `"c"` into a multi_select), so a legitimate drag between lanes simply
		// failed on any board not grouped by a string-shaped field. Convert
		// through the declared type; see `laneWriteValue` for the measured
		// server behavior behind each case.
		const targetFieldDef = schema?.fields.find((f) => f.key === fieldKey);
		const laneWrite = laneWriteValue(targetFieldDef, newValue);
		if (!laneWrite.ok) {
			// Thrown, not swallowed: BoardView unwinds its optimistic reorder on
			// a rejection, which is the same contract the catch below relies on.
			const label = targetFieldDef?.label || fieldKey;
			const msg = laneWriteRefusalMessage(laneWrite.reason, label);
			toastStore.show(msg, 'error');
			throw new Error(msg);
		}
		const ws = wsSlug;
		// A priority set from a card is not a move (TASK-2214).
		const isMove = !(fieldKey === 'priority' && fieldKey !== groupField);
		const doneMessage = isMove
			? `Moved to ${formatLabel(newValue)}`
			: `Priority: ${formatLabel(newValue)}`;
		const before = isMove ? snapshotField(parseFields(item), fieldKey) : null;
		const record =
			isMove && collection
				? moveHistory.begin({ ws, collectionId: collection.id, epoch: epochAtEntry }, item.id)
				: null;

		try {
			const updated = await commitFieldWrite(ws, item, fieldKey, laneWrite.value);
			if (!identityHeld(epochAtEntry) || !updated) {
				if (record) moveHistory.fail(record);
				return;
			}
			if (record && before) {
				moveHistory.setField(record, fieldKey, before, snapshotField(parseFields(updated), fieldKey));
				moveHistory.holdOpen(record);
				moveHistory.end(record);
				toastStore.show(doneMessage, 'success', UNDO_TOAST_MS, undefined, {
					label: 'Undo',
					onAction: () => {
						if (identityHeld(epochAtEntry)) void runMoveStep(record, 'undo');
					},
				});
			} else {
				toastStore.show(doneMessage, 'success');
			}
		} catch (e) {
			if (record) moveHistory.fail(record);
			throw e;
		}
	}

	// Which reorder last wrote each card locally (BUG-3699). A reorder settles,
	// rolls back or restores a card only while the card still holds ITS write,
	// so an overlapping reorder's optimistic row is never replaced by an older
	// one's. PLAIN, not `$state`: nothing renders from it.
	const reorderOwner = new Map<string, symbol>();
	// Each card's last STAMPED row while any reorder holds it unconfirmed: the
	// order a total read-back failure restores. A reorder that starts on a card
	// another reorder still holds finds that one's optimistic row, not a
	// confirmed one, so the stamped row is kept from the first (#2150).
	const lastConfirmed = new Map<string, ItemIndexRow>();
	// Read-back retry delays for a reorder's cards: bounded, then the scope is
	// marked stale for a full resync instead of retrying forever (BUG-3699).
	const REORDER_READBACK_DELAYS_MS = [0, 500, 1000, 2000];

	async function commitSortWrites(
		ws: string,
		rows: ItemIndexRow[],
		writes: { id: string; sort_order: number }[]
	): Promise<{ landed: boolean }> {
		const epochAtEntry = captureIdentity();
		// Optimistic local writes first: the callers (e.g. ListView) don't await
		// onReorder and resync their rendered groups from `items` at once, so
		// without them the rows snap back until the PATCH returns. Clearing
		// `seq` on the optimistic copy bypasses the per-row seq guard so the real
		// response (higher seq) wins on arrival (TASK-1357).
		// Persisted in one all-or-nothing request (TASK-3517). A refusal
		// restores every card to its original row, which carries its original
		// seq, so a fresher SSE row is not overwritten (BUG-3259).
		let epoch = localIndex.scopeEpochFor(ws);
		const token = Symbol('reorder');
		const owns = (id: string) => reorderOwner.get(id) === token;
		// The card's row as this reorder found it: stamped, the last order the
		// server confirmed for it.
		const originals = new Map(rows.map((i) => [i.id, i]));
		const landedSeqs = new Map<string, number>();
		const landed = await persistReorder<ItemIndexRow>(writes, {
			original: (id) => originals.get(id),
			applyLocal: (row) => {
				const found = originals.get(row.id);
				if (found?.seq !== undefined) lastConfirmed.set(row.id, found);
				reorderOwner.set(row.id, token);
				localIndex.upsert(ws, { ...row, seq: undefined });
			},
			// After a refused await: under the identity that made the request
			// only, and only a card still holding this reorder's write. A later
			// reorder's optimistic row is ITS to settle or roll back (BUG-3699).
			restoreLocal: (row) => {
				if (identityHeld(epochAtEntry) && owns(row.id)) localIndex.upsert(ws, row, epoch);
			},
			send: (writes) => {
				// The epoch the settles are checked against: a resync after
				// this point rejects their upserts (BUG-2098).
				epoch = localIndex.scopeEpochFor(ws);
				// One all-or-nothing request (TASK-3517).
				return api.items.reorder(ws, writes);
			},
			settle: (landed) => {
				// An identity change after the request stops the settles
				// (BUG-3084).
				if (!identityHeld(epochAtEntry)) return false;
				// The stored sort_order on the row as it stands NOW, unstamped
				// (BUG-3699): a collaborator's edit that landed during the
				// request is kept, and the authoritative row (the SSE event, or
				// the reconcile below) replaces this one when it arrives. The
				// old code stamped the pre-request snapshot with the new seq,
				// which reverted that edit and could not be refused.
				if (landed.seq !== undefined) landedSeqs.set(landed.id, landed.seq);
				// A card a later reorder has written since is that reorder's to
				// settle (BUG-3699).
				if (!owns(landed.id)) return true;
				// The server stamps every write it stores (PUT /items/sort-order is
				// all-or-nothing). A landed write without a seq cannot be judged
				// by the seq guard, so nothing is written; the read-back below
				// confirms the card or restores it (BUG-3699).
				if (landed.seq === undefined) return true;
				const current = localIndex.findByIdOrSlug(ws, landed.id);
				// A row already at or past this write's seq is authoritative and
				// holds this sort_order or a later one; an unstamped write would
				// bypass the seq guard and replace it.
				if (current?.seq !== undefined && current.seq >= landed.seq) return true;
				if (current) localIndex.upsert(ws, { ...current, sort_order: landed.sort_order, seq: undefined }, epoch);
				return true;
			}
		});
		if (!identityHeld(epochAtEntry)) return { landed: false };
		if (!landed) console.error('Failed to persist sort order');
		// Read each written card back from the server, landed or refused, and
		// let upsert's seq guard keep the newest (BUG-3699, BUG-3700). A
		// landed reorder's unstamped settle needs an authoritative row, and a
		// delta from the cursor may already be past it. A refused reorder's
		// rollback restored each card as this reorder found it, which, when
		// another reorder was in flight, was ITS optimistic row: an order the
		// server never stored. With every reorder reading back, a delayed
		// stale read is refused by a newer stamped row whichever arrives
		// first.
		//
		// Each card retries on a bounded schedule. One that never reads back,
		// and still holds this reorder's unstamped write, is put back to its
		// original stamped row: an order the server never confirmed must not
		// LOOK settled. The scope is then marked stale, so the next reconcile
		// (focus, reconnect, SSE) installs a full snapshot.
		// A landed card is confirmed once the index holds a stamped row at or
		// past its write. A refused card always reads back: the row its
		// rollback restored is only what this reorder found.
		const confirmed = (id: string) => {
			const want = landedSeqs.get(id);
			if (want === undefined) return false;
			const row = localIndex.findByIdOrSlug(ws, id);
			return row?.seq !== undefined && row.seq >= want;
		};
		const readBack = async (id: string): Promise<boolean> => {
			for (const delay of REORDER_READBACK_DELAYS_MS) {
				if (delay > 0) await sleep(delay);
				if (!identityHeld(epochAtEntry)) return true;
				if (confirmed(id)) return true;
				try {
					const row = await api.items.get(ws, id);
					if (!identityHeld(epochAtEntry)) return true;
					// A later reorder holding the card OPTIMISTICALLY is the newer
					// intent: its own read-back settles it, so this one yields
					// (#2150). Over a STAMPED row the seq guard decides,
					// because this write may be the server's newest.
					if (!owns(id) && localIndex.findByIdOrSlug(ws, id)?.seq === undefined) return true;
					localIndex.upsert(ws, row, epoch);
					// A landed card is confirmed only by a row at or past its
					// write; an older read is retried like a failed one.
					if (!landedSeqs.has(id) || confirmed(id)) return true;
				} catch {
					// Retried on the schedule; the last failure falls through.
				}
			}
			return false;
		};
		const ids = writes.map((w) => w.id);
		const read = await Promise.all(ids.map((id) => readBack(id)));
		if (!identityHeld(epochAtEntry)) return { landed: false };
		let unconfirmed = false;
		for (const [i, id] of ids.entries()) {
			const ok = read[i];
			if (!owns(id)) continue;
			reorderOwner.delete(id);
			const confirmedRow = lastConfirmed.get(id);
			lastConfirmed.delete(id);
			if (ok) continue;
			unconfirmed = true;
			const row = localIndex.findByIdOrSlug(ws, id);
			// The card's last STAMPED row, kept across overlapping reorders: an
			// order the server confirmed.
			if (row?.seq === undefined && confirmedRow) localIndex.upsert(ws, confirmedRow, epoch);
		}
		if (unconfirmed) localIndex.markScopeStale(ws);
		return { landed };
	}

	async function handleReorder(updates: { slug: string; sort_order: number }[], movedId?: string) {
		if (!wsSlug) return;
		const ws = wsSlug;
		const epochAtEntry = captureIdentity();
		// The views hand over a whole lane in its new on-screen order, as dense
		// indices. A card the caller may only VIEW (an item grant beats a
		// collection grant) cannot be renumbered, so the plan leaves it where it
		// is and fits the others around it, writing only cards whose value
		// changes (BUG-3259). With every card editable the plan is exactly the
		// dense renumber this used to send.
		const lane = [...updates]
			.sort((a, b) => a.sort_order - b.sort_order)
			.map(({ slug }) => items.find((i) => i.slug === slug || i.id === slug))
			.filter((i): i is Item => !!i);
		// The moved card is written alone when that is enough, so its
		// 'reordered' row is on the card the user moved (TASK-3525).
		const plan = planLaneOrder(lane, (i) => workspaceStore.canEditItem(i), movedId);
		if (!plan.ok) {
			// No integer room between view-only cards for the card that moved.
			// Nothing is written, so the lane re-renders from the stored order.
			toastStore.show("Couldn't keep that order: a card you can only view is in the way.", 'error');
			return;
		}
		// A card another reorder still holds unconfirmed is written too, at the
		// value on screen: this drop asserts it, so the drop holds whether that
		// reorder lands or is refused (#2150).
		const planned = new Set(plan.writes.map((w) => w.id));
		const writes = [
			...plan.writes,
			...lane
				.filter((i) => reorderOwner.has(i.id) && !planned.has(i.id) && workspaceStore.canEditItem(i))
				.map((i) => ({ id: i.id, sort_order: i.sort_order })),
		];
		if (writes.length === 0) return;

		const resolvedMovedId = movedId
			? (items.find((i) => i.id === movedId || i.slug === movedId)?.id ?? movedId)
			: undefined;
		const befores = resolvedMovedId ? new Map(lane.map((i) => [i.id, i.sort_order])) : null;
		const record =
			resolvedMovedId && collection
				? moveHistory.begin({ ws, collectionId: collection.id, epoch: epochAtEntry }, resolvedMovedId)
				: null;

		try {
			const { landed } = await commitSortWrites(ws, lane, writes);
			if (!identityHeld(epochAtEntry)) {
				if (record) moveHistory.fail(record);
				return;
			}
			if (record && befores && landed) {
				const changes = writes
					.filter((w) => {
						const before = befores.get(w.id);
						return before !== undefined && before !== w.sort_order;
					})
					.map((w) => ({ id: w.id, before: befores.get(w.id)!, after: w.sort_order }));
				if (changes.length > 0) moveHistory.addOrders(record, changes);
			}
		} finally {
			if (record) moveHistory.end(record);
		}
	}

	async function runMoveStep(r: MoveRecord, dir: MoveStepDir) {
		const epochAtEntry = captureIdentity();
		const V = dir === 'undo' ? "Can't undo" : "Can't redo";
		if (!identityHeld(r.epoch)) return;
		if (!pageAlive || r.ws !== wsSlug || r.collectionId !== collection?.id) {
			toastStore.show(`${V}: that move was made on another page.`, 'info');
			return;
		}
		const inSlot = dir === 'undo' ? moveHistory.last === r : moveHistory.redo === r;
		if (!inSlot) {
			const msg =
				dir === 'undo'
					? moveHistory.redo === r
						? 'That move is already undone.'
						: 'Only the last move can be undone.'
					: 'Only the last undone move can be redone.';
			toastStore.show(msg, 'info');
			return;
		}
		if (moveHistory.stepping) return;
		const ws = r.ws;
		if (r.inFlight > 0) {
			toastStore.show('Still saving that move. Try again in a moment.', 'info');
			return;
		}
		const check = checkStep(
			r,
			dir,
			(id) => localIndex.findByIdOrSlug(ws, id) ?? undefined,
			(row) => workspaceStore.canEditItem(row),
			(id) => reorderOwner.has(id)
		);
		if (!check.ok) {
			if (check.reason === 'busy') {
				toastStore.show('Still saving that move. Try again in a moment.', 'info');
				return;
			}
			const reasonMsg =
				check.reason === 'gone'
					? `${V}: that item is no longer in this collection.`
					: check.reason === 'forbidden'
						? `${V}: you can no longer edit that item.`
						: `${V}: that item changed after the move.`;
			toastStore.show(reasonMsg, 'info');
			moveHistory.drop(r);
			return;
		}

		const targets = stepTargets(r, dir);
		moveHistory.stepping = true;
		try {
			let wroteField = false;
			if (targets.field) {
				const row = localIndex.findByIdOrSlug(ws, r.itemId);
				if (!row) {
					toastStore.show(`${V}: that item is no longer in this collection.`, 'info');
					moveHistory.drop(r);
					return;
				}
				try {
					const updated = await commitFieldWrite(ws, row, targets.field.key, targets.field.value, {
						expectedSeq: row.seq,
					});
					if (!identityHeld(epochAtEntry)) return;
					if (!updated) return;
					wroteField = true;
				} catch (e) {
					if (!identityHeld(epochAtEntry)) return;
					if (e instanceof PadApiError && e.code === 'update_conflict') {
						toastStore.show(`${V}: that item changed after the move.`, 'info');
						moveHistory.drop(r);
					}
					return;
				}
			}

			if (targets.writes.length > 0) {
				const touchedRows: ItemIndexRow[] = [];
				for (const w of targets.writes) {
					const found = localIndex.findByIdOrSlug(ws, w.id);
					if (found) touchedRows.push(found);
				}
				// A card that left the index while the field write was awaited
				// would have its order write skipped, and the step would still
				// look complete. Stop instead: the step did not happen in full.
				if (touchedRows.length !== targets.writes.length) {
					if (wroteField) {
						const msg =
							dir === 'undo'
								? "Undid the lane change, but the card order couldn't be restored."
								: "Redid the lane change, but the card order couldn't be restored.";
						toastStore.show(msg, 'error');
					} else {
						toastStore.show(`${V}: that item is no longer in this collection.`, 'info');
					}
					moveHistory.drop(r);
					return;
				}
				const { landed } = await commitSortWrites(ws, touchedRows, targets.writes);
				if (!identityHeld(epochAtEntry)) return;
				if (!landed) {
					if (wroteField) {
						const msg =
							dir === 'undo'
								? "Undid the lane change, but the card order couldn't be restored."
								: "Redid the lane change, but the card order couldn't be restored.";
						toastStore.show(msg, 'error');
						moveHistory.drop(r);
					} else {
						const msg = dir === 'undo' ? "Couldn't undo the move." : "Couldn't redo the move.";
						toastStore.show(msg, 'error');
					}
					return;
				}
			}

			moveHistory.stepped(r, dir);
			const other: MoveStepDir = dir === 'undo' ? 'redo' : 'undo';
			toastStore.show(
				dir === 'undo' ? 'Move undone' : 'Move redone',
				'success',
				UNDO_TOAST_MS,
				undefined,
				{
					label: dir === 'undo' ? 'Redo' : 'Undo',
					onAction: () => {
						if (identityHeld(epochAtEntry)) void runMoveStep(r, other);
					},
				}
			);
		} finally {
			moveHistory.stepping = false;
		}
	}

	async function handleGroupReorder(newOrder: string[]) {
		if (!wsSlug || !collSlug || !collection) return;
		// SIGNED-IN identity, captured at entry — distinct from the route
		// capture below, whose comment says "identity" and means the route's
		// (BUG-3084).
		const epochAtEntry = captureIdentity();
		// Capture identity + base snapshot BEFORE the await (no {#key} on this
		// route — a switch mid-await must not write the wrong collection).
		const ws = wsSlug;
		const slug = collSlug;
		const base = collection;

		const s = parseStoredSchema(base);
		const idx = s.fields.findIndex((f) => f.key === groupField);
		if (idx === -1) return;
		// NEVER WRITE LANE ORDER BACK FOR A RELATION FIELD (TASK-2998).
		//
		// `newOrder` is the board's lane values, and for a relation those are
		// ITEM IDS — writing them here would persist uuids into the schema as
		// `options`, which is both meaningless and hard to undo by hand.
		//
		// BoardView already withholds column dragging on a relation board, so
		// nothing should reach this; the guard is here because this is the
		// DESTRUCTIVE end, and a guard at the affordance protects only the
		// affordances somebody remembered.
		// BOTH relation types (U4). This is the DESTRUCTIVE end — it writes item
		// ids into the schema as `options` — so it must refuse a multi_relation
		// too, whose lane values are ARRAYS of ids rather than single ones.
		if (isRelationType(s.fields[idx].type)) return;
		const options = reorderedOptions(s.fields[idx].options, newOrder);
		if (!options) return;
		// Join the unified collection-snapshot fence: bump on start, gate every
		// write, so a concurrent load/SSE-refresh that started later wins and a
		// stale one can't revert our result (and vice-versa). Below the early
		// returns: a bump with no write would discard a load in flight.
		const collGen = ++collectionGen;
		s.fields[idx].options = options;
		const schemaStr = JSON.stringify(s);

		try {
			const updated = await api.collections.update(ws, slug, {
				schema: schemaStr,
				// BUG-2265: reject a stale full-schema write rather than clobber
				// a concurrent collection edit.
				expected_updated_at: base.updated_at
			});
			if (collGen !== collectionGen || ws !== wsSlug || slug !== collSlug) return;
			if (!identityHeld(epochAtEntry)) return;
			collection = updated;
		} catch (err) {
			// A concurrent change defeats our slug-targeted write via a 409
			// (schema changed) OR a 404 (a RENAME killed the slug). Handle BOTH
			// (BUG-2265 Pattern C). Replaying this stale option order onto the
			// fresh field would silently drop concurrent option add/remove/rename,
			// so ABORT — reordering is cosmetic and never worth clobbering a real
			// schema edit. Reseed by STABLE id (a slug refetch would 404 on a
			// rename) — not the SSE broadcast, which may be missed / reconnecting —
			// so the token reseeds and the next re-drag doesn't fail forever.
			if (isConflictOrNotFound(err)) {
				// A load that has lost its identity issues no requests on its
				// behalf (the dashboard's rule), so check BEFORE the reseed fetch
				// as well as after it (BUG-3238).
				if (!identityHeld(epochAtEntry)) return;
				try {
					const list = await api.collections.list(ws);
					const fresh = list.find((c) => c.id === base.id);
					if (!identityHeld(epochAtEntry)) return;
					if (fresh && collGen === collectionGen && ws === wsSlug && slug === collSlug) {
						collection = fresh;
						// BUG-2272: a 404 here means a RENAME (not just a concurrent
						// schema edit) killed the old slug. Reseeding `collection` alone
						// leaves the route on the dead slug, so the NEXT reorder would
						// PATCH it and re-fail forever. Retarget the route (and refresh
						// the sidebar) to the live slug — mirroring the SSE rename
						// navigation and sharing the same `renameNav` intent tracker —
						// so subsequent actions hit a valid slug. A plain 409 (schema
						// edit, no rename) leaves fresh.slug === collSlug, so this is a
						// no-op there.
						if (fresh.slug !== collSlug) {
							void collectionStore.loadCollections(ws);
							healRoute(fresh.slug);
						}
					}
				} catch {
					// Best-effort reseed.
				}
				if (identityHeld(epochAtEntry)) {
					toastStore.show('Columns changed elsewhere — please reorder again', 'error');
				}
				return;
			}
			if (identityHeld(epochAtEntry)) toastStore.show('Failed to save column order', 'error');
		}
	}

	let creatingNew = $state(false);
	let quickCreateTitle = $state('');
	let quickCreateOpen = $state(false);
	let quickCreateInput = $state<HTMLInputElement>();

	async function createNewItem() {
		if (!wsSlug || !collSlug || creatingNew) return;
		// The page may show another collection by the time the create answers.
		const ws = wsSlug;
		const coll = collSlug;
		const owner = username;
		const epochAtEntry = captureIdentity();
		creatingNew = true;
		try {
			// BUG-3078: the status default goes through the declared type.
			const defaultFields: Record<string, any> = createDefaultFields(collection);
			const item = await api.items.create(ws, coll, {
				title: 'Untitled',
				content: '',
				fields: JSON.stringify(defaultFields),
				source: 'web'
			});
			// The item was created for the previous user; navigating the new one
			// into it is the disclosure, and it happens whether or not the
			// server would let them read it (BUG-3084).
			if (!identityHeld(epochAtEntry)) return;
			if (ws === wsSlug && coll === collSlug) {
				goto(`/${owner}/${ws}/${coll}/${itemUrlId(item)}?new=1`);
			} else {
				toastStore.show('Created "Untitled"', 'success');
			}
		} catch (err: any) {
			if (!identityHeld(epochAtEntry)) return;
			if (isPlanLimitError(err)) {
				showPlanLimitToast(err);
			} else {
				toastStore.show(err?.message || 'Failed to create item', 'error');
			}
		} finally {
			// FENCED, and the reasoning has REVERSED.
			//
			// It was unconditional on the grounds that a busy flag left true
			// disables the affordance for ever on a page that did not remount.
			// That held while nothing else cleared it. `resetPerSessionState()`
			// now clears it on every identity change — synchronously, before any
			// stale continuation can resume — so the latch it guarded against is
			// closed elsewhere, and clearing here can only release a gate the NEW
			// user's own in-flight operation is holding, letting them submit
			// twice. Same rule as the roles board's lost-identity exits.
			if (identityHeld(epochAtEntry)) creatingNew = false;
		}
	}

	// Create an item in a board lane from the inline draft card
	// (TASK-1676, refines TASK-1671 / IDEA-1159). Pre-fills the lane's
	// group field so the item lands in that lane. Throws on failure so
	// BoardView can restore the draft. Returns the created item.
	//
	// `reveal` is the caller's INTENT — "the user just submitted this draft,
	// show them the item" (Enter / "Add card") vs. "create it quietly" (the
	// nav-guard's Save-all, which must never open anything on the way out).
	// This page owns what revealing MEANS, so BoardView doesn't have to know
	// the pane exists (IDEA-2298):
	//   - desktop → open the split pane, exactly like clicking an existing card
	//   - mobile  → nothing; the card appears in the lane and the user taps it
	//     if they want it
	// Either way the item is upserted into the local index so it renders in
	// its lane immediately, and either way the draft composer closes
	// (BoardView.submitDraft) — on desktop the pane takes focus.
	//
	// Deliberately NOT the `?new=1` full-page goto this used to do. That flow
	// exists to drop you into the title editor of a fresh "Untitled" item
	// (`createNewItem`), and re-opening the title editor on a title the user
	// just finished typing is the inconsistency IDEA-2298 filed.
	async function quickCreateInColumn(
		groupValue: string,
		title: string,
		reveal: boolean
	): Promise<Item | null> {
		if (!wsSlug || !collSlug) return null;
		const trimmed = title.trim();
		if (!trimmed) return null;
		// BUG-3115: refuse a too-long title before sending. THROWN, like a
		// server refusal, because that is what keeps the caller's draft text.
		const limitError = titleLimitError(trimmed);
		if (limitError) {
			toastStore.show(limitError, 'error');
			throw new Error(limitError);
		}
		// BUG-3043: `groupValue` is the lane the draft was TYPED in, which may
		// no longer exist. `draftCreateFields` decides where it goes (and the
		// BUG-3057 / BUG-3078 conversions through the declared type); a draft
		// that cannot be saved anywhere honest is refused by THROWING, like the
		// title limit above, since that is what keeps the text, rather than by
		// a null a caller could read as done.
		const built = draftCreateFields(groupValue, groupFieldDef, groupField, createDefaultFields(collection), fieldLabelFor);
		if (!built.ok) {
			toastStore.show(built.message, 'error');
			throw new Error(built.message);
		}
		const ws = wsSlug;
		const coll = collSlug;
		const stillHere = () => ws === wsSlug && coll === collSlug;
		const epochAtEntry = captureIdentity();
		try {
			// Epoch before create: a brand-new id is never in the fence set,
			// so this is the case the epoch guard exists for (BUG-2098).
			const epoch = localIndex.scopeEpochFor(ws);
			const item = await api.items.create(ws, coll, {
				title: trimmed,
				content: '',
				fields: JSON.stringify(built.fields),
				source: 'web'
			});
			// The signed-in identity, not the projection scope the `epoch`
			// beside it names (BUG-3084). Returning null rather than the item
			// so `leaveSaveAll`'s loop, its only other caller, does not clear a
			// draft on the strength of a create it must not commit.
			if (!identityHeld(epochAtEntry)) return null;
			localIndex.upsert(ws, item, epoch);
			// Desktop reveal only — `openItemPane` is the same entry point a
			// plain left-click on an existing card uses, so a created card and
			// a clicked card land in the same place.
			if (reveal && !viewport.isMobile && stillHere()) {
				openItemPane(item);
			}
			return item;
		} catch (err: any) {
			// The toast is fenced; the THROW is not — `leaveSaveAll` and the
			// board's column composer both rely on it to stop and keep the
			// user's unsaved text (BUG-3084).
			if (identityHeld(epochAtEntry)) {
				if (isPlanLimitError(err)) {
					showPlanLimitToast(err, { scope: 'new-item-list', blocked: 'add an item' });
				} else if (stillHere()) {
					toastStore.show(err?.message || 'Failed to create item', 'error');
				} else {
					toastStore.show(`Couldn't create "${trimmed}": ${err?.message || 'Failed to create item'}`, 'error');
				}
			}
			// A throw makes the board restore the draft text, and the board on
			// screen now belongs to another collection.
			if (!stillHere()) return null;
			throw err;
		}
	}

	// ── Inline draft cards: page-owned state + leave guard (TASK-1676) ──
	// State lives here (not in BoardView) so a draft survives a
	// board↔list view switch that unmounts BoardView, and so the leave
	// guard + dialog stay mounted regardless of view. BoardView binds
	// these and renders the per-lane draft cards.
	let draftText = $state<Record<string, string>>({});
	let draftOpen = $state<Record<string, boolean>>({});
	let savingDrafts = $state(false);
	let showLeaveDialog = $state(false);
	let pendingNav = $state<(() => void) | null>(null);
	let bypassNavGuard = false;

	let hasUnsavedDrafts = $derived(Object.values(draftText).some((t) => t.trim().length > 0));

	// Where each non-empty draft saves (BUG-3043). BoardView reads this to
	// show an orphaned draft inside Uncategorized, or its blocked notice; the
	// leave dialog reads it to refuse Save all while any draft is blocked.
	let draftPlacement = $derived(draftTargets(draftText, groupFieldDef, createDefaultFields(collection)));
	// Keyed by the draft's MAP key (a `draftKey`), which is what Discard needs;
	// the lost lane and, after a regroup, its field are what the message names.
	let blockedDraftNotices = $derived(
		Object.entries(draftPlacement).flatMap(([key, t]) =>
			t.kind === 'blocked'
				? [{ lane: key, message: blockedDraftMessage(lostLaneLabel(t, fieldLabelFor), groupFieldDef?.label || groupField, t.reason) }]
				: []
		)
	);

	/** A schema field's label by key, for naming a draft's field after a regroup. */
	function fieldLabelFor(fieldKey: string): string {
		return schema?.fields.find((f) => f.key === fieldKey)?.label || fieldKey;
	}

	function discardDraft(lane: string) {
		delete draftText[lane];
		delete draftOpen[lane];
	}

	// Intercept in-app navigation while a draft is unsaved. `nav.to` is
	// null for full unload (reload / tab close / external) — drafts are
	// kept only until reload, so those aren't guarded.
	beforeNavigate((nav) => {
		// A shallow navigation (Chat over the board) leaves the draft in place.
		if (nav.shallow) return;
		if (bypassNavGuard || !hasUnsavedDrafts || !nav.to) return;
		// Only guard CLIENT-SIDE, in-app leaves we can replay with goto.
		// `willUnload` (external links, hard document navigations) and
		// full unload (reload / tab close, nav.to === null) are treated
		// like reload — drafts live only until then, and goto can't replay
		// a native navigation anyway.
		if (nav.willUnload) return;
		// Same-pathname navigations are internal query/view state syncs
		// (updateUrlFilters' replaceState on a view/filter/search change),
		// not a real "leave" — the draft survives those (page state), so
		// prompting would be wrong.
		if (nav.to.url.pathname === nav.from?.url.pathname) return;
		const url = nav.to.url;
		// Replay Back/Forward via history.go(delta) so cancelling +
		// re-navigating preserves history order (a goto would push the
		// target as a NEW entry, corrupting Back).
		const popDelta = nav.type === 'popstate' ? nav.delta : undefined;
		nav.cancel();
		pendingNav = () => {
			bypassNavGuard = true;
			if (typeof popDelta === 'number') {
				history.go(popDelta);
				// popstate has no completion promise — reset the bypass
				// once the navigation has settled.
				//
				// FENCED even at zero delay (BUG-3084). "0ms is too short for an
				// identity to move" is a claim about a race, and the only
				// argument for it is that the window looks small — `setTimeout(…,
				// 0)` still yields to the task queue, and the identity change
				// this fences is a store write that can be queued ahead of it.
				// The check costs one comparison; the claim would cost a
				// measurement nobody has made.
				const epochAtSchedule = captureIdentity();
				setTimeout(() => {
					if (!identityHeld(epochAtSchedule)) return;
					bypassNavGuard = false;
				}, 0);
			} else {
				// Fenced like the popstate arm above (BUG-3238): the two arms of
				// one guard must not disagree about whose flag this is.
				const epochAtSchedule = captureIdentity();
				goto(url).finally(() => {
					if (!identityHeld(epochAtSchedule)) return;
					bypassNavGuard = false;
				});
			}
		};
		showLeaveDialog = true;
	});

	function runPendingNav() {
		const act = pendingNav;
		pendingNav = null;
		showLeaveDialog = false;
		act?.();
	}

	async function leaveSaveAll() {
		if (savingDrafts) return;
		// BUG-3043: a draft that cannot be saved anywhere honest
		// BLOCKS Save all, with the notice the dialog shows. Refused up front
		// rather than after the other drafts saved, so the dialog never ends
		// half-done around a draft it was always going to refuse.
		if (blockedDraftNotices.length > 0) return;
		const epochAtEntry = captureIdentity();
		savingDrafts = true;
		// `saveAllDrafts` clears each draft as its create lands and stops at the
		// first that does not — a throw, or a null with the identity held
		// (BUG-3043), which used to count as a save and delete the text.
		const outcome = await saveAllDrafts(
			draftText,
			(lane, title) => quickCreateInColumn(lane, title, false),
			() => identityHeld(epochAtEntry),
			(lane) => {
				delete draftText[lane];
				delete draftOpen[lane];
			}
		);
		// WRITES NOTHING once the identity has moved. A continuation that has
		// lost it may not touch shared interaction state — `resetPerSessionState()`
		// already cleared this flag, synchronously, before this resumed, so
		// clearing it again can only release a gate the NEW user is holding. Same
		// reversal as the roles board's lost-identity exits.
		// The pending navigation was the PREVIOUS user's intent, formed when they
		// tried to leave the page (BUG-3084).
		if (outcome === 'identity_moved') return;
		// See the note on createNewItem's busy flag. The
		// outcome already says the identity held; the check is repeated in the
		// spelling the fence's source guard reads, rather than exempted there.
		if (identityHeld(epochAtEntry)) savingDrafts = false;
		// A create failed (already toasted): keep the dialog open with the
		// still-unsaved drafts so the user can retry or discard.
		if (outcome === 'failed') return;
		// A RETURN, not only the conditional write above (BUG-3238). With no
		// drafts `saveAllDrafts` checks nothing, and an identity change nulls
		// `pendingNav` (resetPerSessionState), so what this would run is a
		// pending navigation the NEW user set up by opening the dialog again.
		if (!identityHeld(epochAtEntry)) return;
		runPendingNav();
	}

	function leaveDiscard() {
		draftText = {};
		draftOpen = {};
		// `pageIdentityHeld()`, and NOT an entry capture, for the reason the
		// fence's header gives: `pendingNav` was formed when the PREVIOUS user
		// tried to leave, and this function runs when the dialog is answered,
		// which may be after the identity moved. An entry capture taken here is
		// already the new epoch and detects nothing (BUG-3084).
		//
		// The drafts are still discarded — they belong to the previous session
		// and clearing them is the safe direction — but the NAVIGATION is not
		// replayed, because it would send the new user to the previous user's
		// destination.
		//
		// A commit point with NO AWAIT, which is a population neither the
		// function-level enumeration nor the await-counting rules can see. The
		// item's own body warned this shape exists and is found by reading; it
		// was found after the fact instead, which is the same thing arriving
		// later.
		if (!pageIdentityHeld()) {
			pendingNav = null;
			showLeaveDialog = false;
			return;
		}
		runPendingNav();
	}

	function leaveStay() {
		pendingNav = null;
		showLeaveDialog = false;
	}

	async function quickCreate() {
		const title = quickCreateTitle.trim();
		if (!title || !wsSlug || !collSlug || creatingNew) return;
		// BUG-3115: refuse a too-long title before sending; the input keeps it.
		const limitError = titleLimitError(title);
		if (limitError) {
			toastStore.show(limitError, 'error');
			return;
		}
		const ws = wsSlug;
		const coll = collSlug;
		const epochAtEntry = captureIdentity();
		creatingNew = true;
		try {
			// BUG-3078: the status default goes through the declared type.
			const defaultFields: Record<string, any> = createDefaultFields(collection);
			// Epoch before create: brand-new id, never fenced (BUG-2098).
			const epoch = localIndex.scopeEpochFor(ws);
			const item = await api.items.create(ws, coll, {
				title,
				content: '',
				fields: JSON.stringify(defaultFields),
				source: 'web'
			});
			if (!identityHeld(epochAtEntry)) return;
			localIndex.upsert(ws, item, epoch);
			if (ws === wsSlug && coll === collSlug) {
				quickCreateTitle = '';
			} else {
				// The move put the submitted title away as a draft; it is an item now.
				const key = `${ws}/${coll}`;
				if (toolbarDrafts.get(key)?.trim() === title) toolbarDrafts.delete(key);
			}
			toastStore.show(`Created "${title}"`, 'success');
		} catch (err: any) {
			if (!identityHeld(epochAtEntry)) return;
			if (isPlanLimitError(err)) {
				showPlanLimitToast(err, { scope: 'new-item-list', blocked: 'add an item' });
			} else {
				toastStore.show(err?.message || 'Failed to create item', 'error');
			}
		} finally {
			// See the note on createNewItem's busy flag.
			if (identityHeld(epochAtEntry)) creatingNew = false;
		}
	}

	function openQuickCreate() {
		quickCreateOpen = true;
		requestAnimationFrame(() => quickCreateInput?.focus());
	}

	function handleNewButtonClick() {
		if (quickCreateTitle.trim()) {
			quickCreate();
			return;
		}
		openQuickCreate();
	}

	function handleQuickCreateKeydown(e: KeyboardEvent) {
		if (e.key === 'Enter' && quickCreateTitle.trim()) {
			e.preventDefault();
			quickCreate();
		} else if (e.key === 'Escape') {
			quickCreateOpen = false;
			quickCreateTitle = '';
		}
	}

	// --- Keyboard navigation ---
	let focusedIndex = $state(-1);
	// The list row-highlight marker (List/Board/Table read it as
	// `focusedItemId === item.id`). Gated on stamped `depth===0` (PLAN-2154
	// Architecture C / D-detach / TASK-2161): once the pane has DRILLED past its
	// base (depth>0) it's an independent viewer, so the list highlight is
	// CLEARED — the breadcrumb becomes the sole location indicator. `page.state`
	// (read via `currentPaneState`) is reactive, so this recomputes to null on
	// drill and re-highlights the base row on unwind. j/k may still nudge
	// `focusedIndex` underneath a detached pane, but with no visible highlight
	// here and no pane-follow (`schedulePaneFollow` is likewise inert at
	// depth>0), so j/k is INERT while detached.
	let focusedItemId = $derived(
		currentPaneState().paneDepth === 0 &&
			focusedIndex >= 0 &&
			focusedIndex < filteredItems.length
			? filteredItems[focusedIndex].id
			: null
	);

	// Board (kanban) render structure, reported up by BoardView (PLAN-2105 /
	// TASK-2119). `focusedIndex` over `filteredItems` stays the canonical focus
	// pointer for every view (so focusedItemId / pane-follow / the openItemRef
	// sync all keep working); on the board, keyboard nav walks THIS structure
	// (columns × in-column order) to pick the next item, then maps it back to a
	// `filteredItems` index. Empty (`[]`) when not in board view.
	let boardColumns = $state<BoardNavColumn<Item>[]>([]);
	// Stable identity (not an inline arrow) so BoardView's reporting effect
	// depends only on its rendered structure, not on a churning callback ref.
	function handleBoardColumnsRendered(cols: BoardNavColumn<Item>[]) {
		boardColumns = cols;
	}

	// List / table render order, reported by the view that drew it
	// (BUG-3492). j/k step THIS, as the board steps `boardColumns`: the views
	// sort and group rows themselves (sortMode, a column sort, collapsed
	// groups), so `filteredItems` order is not what is on screen. Stepping it
	// sent j to the next row by UPDATE time, which after an edit to an old
	// item is not the row below.
	// Null until a view reports: `[]` is a real answer (every group collapsed,
	// nothing on screen) and must not fall back to `filteredItems`.
	let listOrder = $state<string[] | null>(null);
	function handleListOrderRendered(ids: string[]) {
		listOrder = ids;
	}

	// Reset focus when items or filters change
	$effect(() => {
		filteredItems;
		focusedIndex = -1;
	});

	// Keep the row highlight on the OPEN pane's item (PLAN-2105 / TASK-2112).
	// `focusedItemId` (the marker List/Board/Table read) is otherwise driven
	// only by the keyboard cursor, so a click- / back-forward- / refresh-
	// opened pane wouldn't highlight its row. Snap the cursor to the paned
	// item whenever `?item=` (or the hydrated list) changes. Defined AFTER the
	// reset effect above so, when both fire on a filteredItems change, this one
	// wins and restores the paned row. j/k between openItemRef changes still
	// moves the cursor freely (this effect only re-runs on openItemRef /
	// filteredItems changes, not on focusedIndex).
	//
	// DETACH gate (PLAN-2154 Architecture C / D-detach / TASK-2161): only snap
	// while the pane is at its BASE (depth 0). Once drilled (depth>0) the pane
	// shows an item that may not be in this list at all, and the row highlight
	// is cleared (see `focusedItemId`), so snapping would be meaningless — bail.
	// On unwind back to depth 0 both `openItemRef` and `page.state` change, so
	// this re-runs and restores the base row's highlight.
	//
	// PENDING FOLLOW (BUG-3204): j/k moves the cursor at once and the pane
	// follows ~PANE_FOLLOW_DEBOUNCE_MS later. A list change inside that window
	// re-ran this effect while `?item=` still named the OLD item, so it snapped
	// the cursor back, and the follow snapped it forward again: a visible
	// flicker whenever the list updated mid-move (and attachment-viewer-owners'
	// owner-2 flake). While a follow is pending the cursor belongs on the row
	// it will open, so that row is the target, found by id because the list
	// may have moved it. It stays pending until `?item=` reaches that row (the
	// follow's navigation is async). When the follow ends without opening it
	// (the row was deleted, it was already open, identity moved)
	// `pendingFollow` clears and this re-runs onto the open item, so the pane
	// never loses its highlight.
	// A `?item=` that changed by any other door (a click, Back) supersedes the
	// keypress: the follow is cancelled rather than allowed to re-target the
	// pane away from what the user just opened.
	$effect(() => {
		if (!openItemRef) return;
		if (currentPaneState().paneDepth > 0) return;
		const pending = pendingFollow;
		const target = pending ? filteredItems.find((i) => i.id === pending.id) : undefined;
		if (pending) {
			const landed = !!target && (itemUrlId(target) === openItemRef || target.slug === openItemRef);
			if (landed || pending.fromRef !== openItemRef) {
				// The follow landed, or another door moved `?item=`: either way the
				// pending target is spent. Clearing it re-runs this on the open item.
				cancelPaneFollow();
				return;
			}
		}
		let idx = target ? filteredItems.indexOf(target) : -1;
		if (idx < 0) {
			idx = filteredItems.findIndex(
				(i) => itemUrlId(i) === openItemRef || i.slug === openItemRef,
			);
		}
		if (idx >= 0) focusedIndex = idx;
	});

	// Lowest-priority ESC layer: clear the list keyboard-focus marker
	// (PLAN-2105 / TASK-2118). Registered for the page's lifetime, but the
	// handler DECLINES (returns false) when no row is focused, so ESC falls
	// through to nothing rather than being spuriously swallowed. The pane +
	// graph-drawer layers register at higher priority when open, so a single
	// ESC closes those first; only once they're gone does ESC clear the row.
	$effect(() => {
		return pushEscapeHandler(() => {
			if (focusedIndex < 0) return false;
			focusedIndex = -1;
			return true;
		}, ESCAPE_PRIORITY.listFocus);
	});

	// Register a Cmd+F handler with the layout while this page is mounted.
	// The layout only intercepts Cmd+F when a handler is registered, so on
	// pages without one (e.g. item view) it falls through to browser-native
	// find. (BUG-986)
	$effect(() => {
		uiStore.registerCollectionSearch(() => {
			if (!filtersOpen) {
				filtersOpen = true;
			}
			requestAnimationFrame(() => searchInputEl?.focus());
		});
		return () => uiStore.unregisterCollectionSearch();
	});

	// j/k pane-follow (PLAN-2105 / TASK-2119). While the pane is OPEN, moving
	// the list cursor with j/k/arrows re-targets `?item=` to the newly focused
	// row so the pane follows the selection. Debounced (~PANE_FOLLOW_DEBOUNCE_MS)
	// so HOLDING a key settles on the FINAL row instead of firing a
	// loadData / collab-provider churn per intermediate row. `openItemPane`
	// re-targets via `replaceState` when a pane is already open, so paging
	// through N rows never pushes N history entries — a single Back still just
	// closes the pane. No-op when the pane is CLOSED: j/k moves the cursor only,
	// exactly as before.
	const PANE_FOLLOW_DEBOUNCE_MS = 140;
	// How long a follow's navigation may take to land before its pending
	// target is dropped (BUG-3204). A replaceState lands in milliseconds.
	const PANE_FOLLOW_SETTLE_MS = 1000;
	let paneFollowTimer: ReturnType<typeof setTimeout> | null = null;
	// The row a scheduled follow will open, and the `?item=` it was scheduled
	// from. Reactive, unlike the timer handle: the snap-back effect above keys
	// the cursor on it, and must re-run when it clears (BUG-3204).
	let pendingFollow = $state<{ id: string; fromRef: string } | null>(null);
	function cancelPaneFollow() {
		if (paneFollowTimer) {
			clearTimeout(paneFollowTimer);
			paneFollowTimer = null;
		}
		pendingFollow = null;
	}
	function schedulePaneFollow() {
		if (!browser) return;
		if (!openItemRef) return; // pane closed → keyboard nav moves focus only
		// DETACH (PLAN-2154 D-detach / R3): once the pane has drilled past the
		// base (depth>0) it's an independent viewer — j/k must go INERT so a
		// list follow can't laterally re-target (and RESET) the drilled stack.
		// Guard at SCHEDULE time here AND re-check inside the fired callback
		// below, since a timer armed at depth 0 can otherwise fire AFTER a drill
		// (the R14 late-async-continuation clobber).
		if (currentPaneState().paneDepth > 0) return;

		// THE TARGET IS CAPTURED HERE, BY IDENTITY, NOT READ BACK LATER
		// (BUG-2848). The callback used to re-read `filteredItems[focusedIndex]`
		// when the timer fired, which made the keypress depend on the list
		// holding still for 140 ms. It does not: this list is SSE-live, and an
		// item arriving during the debounce shifts every index below it.
		//
		// The failure that produced was silent. `focusedIndex` had been advanced
		// by the keypress; an insert above then shifted the paned item DOWN onto
		// that very index; the callback read it back, found the focused row was
		// already the paned item, and returned through the guard below. The
		// cursor did not move and the pane did not re-target — a discarded
		// keystroke with nothing to show for it.
		//
		// Measured on this branch with e2e/zz-pin2848.spec.ts: 11 of 12 runs lost
		// the keypress before this change, 0 of 12 after. Suppressing the
		// snap-back $effect during the debounce was tried first and fixed
		// NOTHING (12 of 12) — the stale index lands on the paned item on its
		// own, so there is nothing for the snap-back to be blamed for. (That was
		// the lost keypress. The snap-back DID cause a different symptom, the
		// cursor flicking back mid-move, which BUG-3204 fixed by pointing it at
		// `pendingFollow`.)
		const targetId =
			focusedIndex >= 0 && focusedIndex < filteredItems.length
				? filteredItems[focusedIndex].id
				: null;
		if (!targetId) return;

		cancelPaneFollow();
		// Captured at SCHEDULE time — the keypress is the intent, and the commit
		// is a `replaceState` navigation ~140ms later (BUG-3084).
		const epochAtSchedule = captureIdentity();
		pendingFollow = { id: targetId, fromRef: openItemRef };
		// Whether the follow navigated. If it did, `pendingFollow` stays set
		// until `?item=` reaches the row (the snap-back effect clears it); if it
		// did not, it clears here so the cursor returns to the open item.
		const follow = (): boolean => {
			// Re-check: the pane may have closed OR drilled during the debounce
			// window (R14 fence-on-continuation).
			if (!openItemRef) return false;
			if (currentPaneState().paneDepth > 0) return false;
			// RE-RESOLVE BY ID, do not reuse the snapshot. What is captured is
			// the identity; the OBJECT may be stale by the time this fires,
			// because a rename during the debounce changes the slug and
			// `openItemPane` builds the URL from it — an id-only existence check
			// would pass and then navigate to a dead slug.
			// Re-resolving also covers the row having MOVED, which is the whole
			// point, while a row DELETED during the debounce has nothing to
			// follow to and is skipped.
			const current = filteredItems.find((i) => i.id === targetId);
			if (!current) return false;
			// Skip if the captured row is already the paned item — avoids a
			// redundant replaceState navigation on a same-item settle.
			if (itemUrlId(current) === openItemRef || current.slug === openItemRef) return false;
			// The controller drops an open while a pane navigation is settling;
			// say so instead of claiming a navigation that never starts.
			if (paneNavInFlight()) return false;
			// Pane is open → openItemPane re-targets via replaceState (no push).
			openItemPane(current);
			return true;
		};
		paneFollowTimer = setTimeout(() => {
			paneFollowTimer = null;
			// An identity change already cleared `pendingFollow`
			// (resetPerSessionState); nothing here may write for the new user.
			if (!identityHeld(epochAtSchedule)) return;
			if (!follow()) {
				pendingFollow = null;
				return;
			}
			// The navigation is async and can be superseded without `?item=`
			// moving (another replaceState wins), which nothing would observe.
			// Give it a second to land; a target still pending after that is
			// dropped, so the cursor goes back to the row the pane shows.
			// The same handle as the debounce, so cancelPaneFollow (a new keypress,
			// a landed follow, close, destroy) clears it too.
			const issued = pendingFollow;
			paneFollowTimer = setTimeout(() => {
				paneFollowTimer = null;
				if (!identityHeld(epochAtSchedule)) return;
				if (pendingFollow === issued) pendingFollow = null;
			}, PANE_FOLLOW_SETTLE_MS);
		}, PANE_FOLLOW_DEBOUNCE_MS);
	}

	// Enter belongs to a focused button or link, unless it is a row's own link:
	// there it opens the highlighted row (TASK-5446).
	const ROW_LINK = 'a.card-link, a.title-link';
	function ownsEnter(el: Element | null): boolean {
		return (
			!!el?.matches?.('button, summary, a[href], [role="button"], [role="link"]') &&
			!el.matches(ROW_LINK)
		);
	}

	// A click leaves focus on the control, so click, j, Enter would press that
	// control again instead of opening the row. When a key moves the highlight,
	// drop focus from a control the pointer reached; one reached with Tab keeps
	// it. `:focus-visible` cannot tell them apart: Chromium turns it on for a
	// clicked button at the next key press (TASK-5446).
	let pointerSinceTab = false;
	function blurClickedControl() {
		const active = document.activeElement;
		if (pointerSinceTab && ownsEnter(active)) (active as HTMLElement).blur();
	}

	// Board keyboard nav (PLAN-2105 / TASK-2119): step the focus over the
	// board's ACTUAL rendered structure (from BoardView) so j/k stay within a
	// column and h/l switch columns, instead of stepping the flat sorted list
	// (which jumps across columns). Maps the chosen board item back to its
	// `filteredItems` index so the shared focus pointer / pane-follow / row
	// highlight keep working. No-op when the board reports no items.
	function moveBoardFocus(direction: BoardNavDirection) {
		const focusedId =
			focusedIndex >= 0 && focusedIndex < filteredItems.length
				? filteredItems[focusedIndex].id
				: null;
		const nextId = boardKeyNav(boardColumns, focusedId, direction);
		if (nextId == null) return;
		const idx = filteredItems.findIndex((i) => i.id === nextId);
		if (idx < 0) return;
		focusedIndex = idx;
		blurClickedControl();
		scrollFocusedIntoView();
		schedulePaneFollow();
	}

	// One j/k step in list/table, over the rows on screen (BUG-3492, listKeyNav).
	function moveListFocus(step: 1 | -1) {
		const order = listOrder ?? filteredItems.map((i) => i.id);
		const focusedId =
			focusedIndex >= 0 && focusedIndex < filteredItems.length
				? filteredItems[focusedIndex].id
				: null;
		const nextId = listKeyNav(order, focusedId, step);
		if (nextId == null) return;
		const idx = filteredItems.findIndex((i) => i.id === nextId);
		if (idx < 0) return;
		focusedIndex = idx;
		blurClickedControl();
		scrollFocusedIntoView();
		schedulePaneFollow();
	}

	function handlePageKeydown(e: KeyboardEvent) {
		// Before every guard, so a Tab pressed in a field or the pane counts.
		if (e.key === 'Tab') pointerSinceTab = false;

		const target = e.target as HTMLElement | null;

		// General backstop: a focused control that ALREADY handled this key
		// (called preventDefault) owns it — don't double-process. Chiefly the
		// resizable pane divider (role="separator", TASK-2114), which nudges its
		// width on ArrowLeft/ArrowRight and preventDefaults; without this those
		// arrows would ALSO drive board column-switching + pane-follow mid-resize
		// (PLAN-2105 / TASK-2119). Runs before ESC + nav handling alike.
		if (e.defaultPrevented) return;

		// ESC precedence chain (PLAN-2105 / TASK-2118). Handled FIRST — before
		// the generic form-control guard below — because ESC is a dismiss key
		// that must reach the escape stack even from a NON-text control inside
		// an overlay (the graph drawer's depth <select> / checkbox), which the
		// generic INPUT/SELECT guard would otherwise swallow. It also runs
		// BEFORE the `.item-pane` guard so an open pane's own ESC isn't
		// swallowed. The stack closes exactly ONE layer, innermost-first
		// (graph drawer → pane → clear list focus).
		if (e.key === 'Escape') {
			// Text-editing targets (title edit, tag input, the Tiptap editor)
			// own ESC locally (cancel/blur) — don't hijack it into a layer-close.
			if (isTextEntryTarget(target)) return;
			// Focus inside the docked Chat column is Chat's: the dock has no Escape,
			// and the pane or list beside it must not lose a layer to a key aimed at it.
			if (target?.closest?.('[data-chat-host]')) return;
			// A modal (native <dialog>, or a role="dialog" BottomSheet/DockedSheet
			// opened from within the pane — field selects / Quick Actions / Move
			// To) owns its own ESC — don't also pop the pane/graph/list layer
			// underneath it. EXISTENCE-based, not target-based:
			// `BottomSheet`/`DockedSheet` (both `{#if open}`-gated, so `[role=
			// "dialog"]` only ever matches while genuinely open) don't move focus
			// into themselves on open, so `document.activeElement` can still be
			// the trigger button back inside `.item-pane` while the sheet is up —
			// a target-based `closest()` check misses that and would let this ESC
			// fall through to pop/close the pane underneath the still-open sheet,
			// which ALSO closes from its own independent window listener: two
			// layers from one press (TASK-2163). `dialog[open]`
			// (not bare `dialog`) because `Modal.svelte`'s native <dialog> is
			// ALWAYS mounted and toggled via `showModal()`/`close()` — an
			// existence check without `[open]` would false-positive on every page
			// that merely HAS a Modal instance, open or not.
			// The graph drawer isn't a dialog, so the chain is otherwise unblocked.
			//
			// Now the SHARED helper (TASK-2429): the attachment viewer is a
			// body-portaled `role="dialog"` whose ESC is on the stack, so the helper
			// excludes it — without that, this guard would return here and the
			// viewer's Escape would be dead.
			// The helper keeps the ARIA branch (BottomSheet / DockedSheet own their
			// own ESC and are NOT on the stack) and narrows only the native branch
			// to a feature-detected `dialog:modal`.
			if (hasForeignEscapeOwner()) return;
			// A HELD key fires many auto-repeat keydowns (`e.repeat === true`).
			// Consumed here, BEFORE any layer-close/pop decision, so a hold can
			// never cascade through the chain — only the initial physical press
			// acts. Checked ahead of (not inside) the depth-aware branch below:
			// gating only that branch would let repeats that arrive AFTER a
			// depth>0→0 pop fall through to the two-level/close branches and
			// close the pane within the same held press (TASK-2163) — this bails the whole ESC chain for every repeat,
			// regardless of what the initial press already changed.
			if (e.repeat) {
				e.preventDefault();
				return;
			}
			// Depth-aware ESC (PLAN-2154 Architecture C / R2, TASK-2163): once the
			// pane has drilled to depth>0, ESC pops exactly ONE level via
			// `history.back()` (delta -1) and CONSUMES the key — on desktop AND
			// mobile alike — instead of either the two-level list-focus step below
			// or a full close. It must NOT route through `returnFocusToList` /
			// `resolvePaneReturnTarget` (list-row helpers, meaningless once
			// detached — R2) or through the escape stack's `onClose` (a full
			// close), so it's handled here, before both. Not gated on
			// `target?.closest('.item-pane')` — a detached pane owns ESC
			// regardless of exactly where focus landed, mirroring the depth-0
			// fallback below. Gated on the pane still being the FRONTMOST escape
			// layer so a stacked graph drawer still wins first. Routed through the
			// controller's fenced `handlePaneBack` (not a bare `history.back()`), gated
			// on `paneNavInFlight()` like every other controller entry point
			// (openItemPane / navigatePaneTo / closeItemPane) — a rapid double ESC,
			// or an ESC racing a close/reset click, can't queue a second traversal
			// against stale depth and overshoot (R14). A no-op while a traversal
			// is already armed STILL consumes the key (falls through neither to
			// the two-level step nor a full close).
			if (
				openItemRef &&
				topEscapePriority() === ESCAPE_PRIORITY.pane &&
				currentPaneState().paneDepth > 0
			) {
				e.preventDefault();
				if (!paneNavInFlight()) {
					// Pop exactly one drill level through the controller's fenced
					// traversal — the SAME public primitive the Back chevron uses
					// (`handlePaneBack`), which also lands focus on the stable pane
					// region (R1) so the pop's header-swap / content remount can't
					// strand focus on `<body>`. It targets `paneEl` itself, never a
					// control the pop removes, so it doesn't rely on a `focusin`
					// firing. It doesn't fight the depth-0 two-level ESC below: that's
					// a SEPARATE, later press, and from `paneEl` (inside `.item-pane`)
					// it correctly runs `returnFocusToList` on the way out.
					handlePaneBack();
				}
				return;
			}
			// Desktop two-level ESC (TASK-2122): from INSIDE the open pane (a
			// non-text target), ESC returns focus to the list — the master/detail
			// "back to the list" step — and the pane STAYS open so the user can
			// keep navigating with j/k (which the pane follows). A SECOND ESC, now
			// on the list, falls through to the escape stack below and closes the
			// pane ("ESC-to-close"). Skipped on a phone: the list is
			// covered and inert, so ESC there closes the pane via the stack. Gated on
			// the pane being the FRONTMOST escape layer: a higher-priority layer
			// stacked over it (e.g. the dependency-graph drawer) must own ESC
			// first, so we defer to the stack when one is open. Only
			// fires when there's a focused list row to land on. Depth is always 0
			// here — the depth>0 branch above returned first.
			if (
				openItemRef &&
				!viewport.isMobile &&
				topEscapePriority() === ESCAPE_PRIORITY.pane &&
				target?.closest?.('.item-pane') &&
				returnFocusToList()
			) {
				e.preventDefault();
				return;
			}
			// The event is forwarded (TASK-2448) purely so a handler can mark the
			// DISPATCH it consumed — the stack itself neither reads it nor acts on
			// it.
			if (runTopEscape(e)) e.preventDefault();
			return;
		}

		// ── Everything below is NAVIGATION, and it stops at a front layer ──
		//
		// THREE-WAY PRECEDENCE (TASK-2430), and note WHERE this sits: BELOW the
		// Escape block, deliberately.
		//
		//   1. EMPTY viewer lease, no native modal → false. Nav keys behave
		//      exactly as before; nothing changes without a viewer.
		//   2. Viewer lease frontmost → true. `j`/`k`/`Enter`/Tab would otherwise
		//      keep re-targeting the list UNDER the viewer, which is the half of
		//      this handler Escape-only guards never covered.
		//   3. Native top-layer `<dialog>` co-present → true; it owns the screen.
		//
		// It must NOT be hoisted above the Escape block. Escape's own three-way
		// rule is already complete up there: `hasForeignEscapeOwner()` stands
		// down for a native `dialog:modal` and for foreign sheets, and
		// deliberately EXCLUDES the viewer — because the viewer's Escape lives on
		// `escapeStack`, and THIS handler is the only code that runs the stack
		// (TASK-2429). A blanket `isBlockedByModal` bail at the top of the
		// function would therefore return before `runTopEscape()` and leave the
		// viewer's Escape with no owner at all: a silently dead key, and the
		// exact regression TASK-2429 exists to prevent.
		if (isBlockedByModal(null)) return;
		const chord = moveUndoChord(e);
		if (chord) {
			if (
				e.repeat ||
				!undoKeyTargetAllowed(target) ||
				quickCreateOpen ||
				saveViewOpen ||
				(viewport.isMobile && openItemRef)
			) {
				return;
			}
			const r = chord === 'undo' ? moveHistory.last : moveHistory.redo;
			if (!r || !pageAlive || r.ws !== wsSlug || r.collectionId !== collection?.id) return;
			e.preventDefault();
			void runMoveStep(r, chord);
			return;
		}
		// The calendar owns its date-grid keys; list navigation has no rows here.
		if (viewMode === 'calendar') return;

		// Navigation keys (j/k/arrows/Enter): don't capture when focus is in an
		// input/textarea/select or when quick-create is open.
		const tag = target?.tagName;
		if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return;
		// Also bail when typing inside a contenteditable (the Tiptap editor is
		// a contenteditable DIV), anywhere inside the detail pane, or on the
		// resizable pane divider — otherwise j/k/arrows/Enter typed there (the
		// divider owns ArrowLeft/ArrowRight for width nudging, TASK-2114) would
		// drive list/board navigation instead (PLAN-2105 / TASK-2111 / -2119).
		// `[role="menu"]` (BUG-2610): portaled menu panels live in <body>,
		// outside `.item-pane` — while one has focus, j/k/Enter belong to
		// the menu, not list navigation. Covers every portal-mode menu
		// (board card ⋮ menus had this leak before the pane menus joined).
		if (target?.closest?.('[contenteditable="true"], .item-pane, .pane-divider, [role="menu"]')) return;
		if (quickCreateOpen || saveViewOpen) return;
		// On a PHONE the list is hidden behind the pane, so list nav is
		// meaningless — bail even if focus is outside the pane (in a bar, or on
		// <body> after a focused pane control was removed). Without
		// this, j/k would silently navigate the hidden list and re-target the pane.
		// Desktop split is unaffected; ESC (handled above) still closes.
		if (viewport.isMobile && openItemRef) return;

		// j/k/h/l are vim aliases for the arrows. They are single-character
		// shortcuts, so they come through characterKey() and stop when the
		// single-key switch is off (WCAG 2.1.4, BUG-3465); the arrows never do.
		const ch = characterKey(e);
		const vimArrows: Record<string, string> = { j: 'ArrowDown', k: 'ArrowUp', h: 'ArrowLeft', l: 'ArrowRight' };
		const key = ch !== null && ch in vimArrows ? vimArrows[ch] : e.key;
		switch (key) {
			case 'ArrowDown':
				e.preventDefault();
				// Board: move down WITHIN the focused column (rendered order).
				// List/table: step the rows on screen (BUG-3492).
				if (viewMode === 'board') {
					moveBoardFocus('down');
				} else {
					moveListFocus(1);
				}
				break;
			case 'ArrowUp':
				e.preventDefault();
				if (viewMode === 'board') {
					moveBoardFocus('up');
				} else {
					moveListFocus(-1);
				}
				break;
			case 'ArrowLeft':
				// Column switching is board-only (h/l are vim aliases); in
				// list/table these keys keep their default behavior.
				if (viewMode === 'board') {
					e.preventDefault();
					moveBoardFocus('left');
				}
				break;
			case 'ArrowRight':
				if (viewMode === 'board') {
					e.preventDefault();
					moveBoardFocus('right');
				}
				break;
			case 'Enter':
				// Let the browser activate the focused control (TASK-5446).
				if (ownsEnter(target)) break;
				if (focusedIndex >= 0 && focusedIndex < filteredItems.length) {
					e.preventDefault();
					const item = filteredItems[focusedIndex];
					// Enter opens the focused row in the split pane (PLAN-2105 /
					// TASK-2111) rather than navigating full-page.
					openItemPane(item);
				}
				break;
			case 'Tab':
				// Bridge focus from the LIST into the open pane (desktop keyboard
				// nav, TASK-2122). Forward Tab only — Shift+Tab keeps native order
				// so the user can step back out of the pane. Gated to the list
				// KEYBOARD-NAV context only: the pane is open, we're on the desktop
				// split (mobile focus is already trapped in the overlay), the list
				// cursor is active, and focus is on <body> (where a j/k step leaves
				// it, or puts it by blurring a clicked control) OR ON A ROW ANCHOR. We
				// match the row LINK (`a.card-link` / `a.title-link`), NOT the
				// `.focused` marker — a click focuses row A, then j/k moves the
				// marker to B without moving DOM focus, so the focused-marker check
				// would wrongly reject the still-focused A. Matching the
				// anchor also EXCLUDES toolbar buttons, saved-view tabs, and in-row
				// sub-controls, whose native Tab order must be untouched. ESC brings
				// focus back to the list (handled above); focus lands on the
				// aria-labeled `<aside>` region, and Tab again steps into its
				// controls.
				if (
					openItemRef &&
					!e.shiftKey &&
					!viewport.isMobile &&
					focusedIndex >= 0 &&
					paneHostEl &&
					(target === document.body || !!target?.matches?.(ROW_LINK))
				) {
					e.preventDefault();
					paneHostEl.focusPaneRegion();
				}
				break;
			// Escape is handled above (before the `.item-pane` guard).
		}
	}

	function scrollFocusedIntoView() {
		requestAnimationFrame(() => {
			const el = document.querySelector<HTMLElement>('.item-card.focused, .table-row.focused');
			if (!el) return;
			// A table row scrolls inside the table, under a sticky header row
			// (BUG-3164), so `nearest` would leave a row reached from below
			// hidden behind the header. Scroll the table by exactly the overlap.
			const table = el.closest<HTMLElement>('.table-scroll');
			if (!table) {
				el.scrollIntoView({ block: 'nearest', behavior: 'smooth' });
				return;
			}
			const box = table.getBoundingClientRect();
			const top = table.querySelector('.table-header')?.getBoundingClientRect().bottom ?? box.top;
			const bottom = box.top + table.clientTop + table.clientHeight;
			const row = el.getBoundingClientRect();
			if (row.top < top) table.scrollBy({ top: row.top - top, behavior: 'smooth' });
			else if (row.bottom > bottom) table.scrollBy({ top: row.bottom - bottom, behavior: 'smooth' });
		});
	}

	// The server's bulk endpoint caps a single request at 1000 ids
	// (maxBulkItems). The old per-item archive loop had no ceiling, so
	// chunk to keep very large filtered lanes working — one bulk call per
	// chunk (a few SSE events instead of thousands; still far better than
	// per-item) (TASK-1672).
	const BULK_CHUNK = 1000;

	// Longer dwell for toasts carrying an Undo so the user can react
	// (TASK-1674).
	const UNDO_TOAST_MS = 7000;

	// Shared runner for the lane bulk actions (TASK-1672). Chunks ids,
	// deltaSyncs so the view reflects the change, and toasts the aggregate
	// updated/failed counts. `verb` is the past-tense toast word
	// ("Archived", "Moved", …). `opts.undo` (TASK-1674) adds an Undo button
	// to the success toast, invoked with the affected ids. Returns the
	// affected item ids on success; [] when nothing succeeded.
	// `ws` is captured by the caller at action time, NOT read live —
	// the undo toast lives 7s and is global, so navigating to another
	// workspace before clicking Undo must still target the workspace the
	// original action ran on (TASK-1674).
	async function runBulkOn(
		ws: string,
		req: BulkItemsRequest,
		verb: string,
		opts?: { undo?: (okIds: string[]) => void }
	): Promise<string[]> {
		if (!ws || req.ids.length === 0) return [];
		// Captured at entry and used for BOTH questions this function has. Its
		// own awaits compare against it in the ordinary way; the Undo toast
		// below compares against it at CLICK time, which may be a minute later
		// and on another page (BUG-3084).
		const epochAtEntry = captureIdentity();
		const okIds: string[] = [];
		const failedRows: BulkItemFailure[] = [];
		let errMsg = '';
		// A thrown chunk (network / auth / 4xx) stops further chunks but
		// must NOT skip finalization: earlier chunks may already have
		// mutated up to 1000+ items server-side, so we still deltaSync and
		// report the partial result rather than leaving the UI stale behind
		// a generic error.
		for (let i = 0; i < req.ids.length; i += BULK_CHUNK) {
			const chunk = req.ids.slice(i, i + BULK_CHUNK);
			try {
				const res = await api.items.bulk(ws, { ...req, ids: chunk });
				// Per chunk: an identity change mid-loop must stop the remaining
				// chunks, not merely the reporting at the end (BUG-3084).
				if (!identityHeld(epochAtEntry)) return okIds;
				for (const u of res.updated) okIds.push(u.id);
				// The server's per-row rejections, accumulated ACROSS chunks
				// (BUG-3102). These were read off `res` and discarded: the
				// toast derived a count by subtraction and never looked at why
				// any row was refused, so a `plan_limit_exceeded` row reached
				// the user as a bare "N failed".
				for (const f of res.failed) failedRows.push(f);
			} catch (e: any) {
				errMsg = e?.message || '';
				break;
			}
		}
		const ok = okIds.length;
		// Everything not in okIds — per-row rejections AND items in an
		// un-attempted chunk after a throw — is a failure for the toast.
		const failed = req.ids.length - ok;
		// Sync so the succeeded rows update/disappear. On deltaSync failure
		// the mutation is still real server-side (SSE catches the cache up)
		// — soften the toast (matches the old archive flow, TASK-1357).
		const synced = ok > 0 ? await deltaSync(ws) : true;
		// Everything below writes the GLOBAL toast store, which outlives this
		// page entirely. A result computed for the previous user must not be
		// reported to whoever is signed in now (BUG-3084).
		if (!identityHeld(epochAtEntry)) return okIds;
		// Attach an Undo button only when the action succeeded and the
		// caller supplied an undo (archive / move — the destructive ops).
		// THE WORST CASE ON THIS PAGE, and the reason `epochAtEntry` is captured
		// at entry rather than at any commit: this callback is handed to the
		// global toast store and deliberately outlives the page. Without the
		// check, B can click A's Undo and re-archive or move A's items — and
		// when the server refuses, B is still shown the count (BUG-3084; the
		// same shape as #1370's delete-workspace Undo).
		const undoAction =
			ok > 0 && opts?.undo
				? {
						label: 'Undo',
						onAction: () => {
							if (!identityHeld(epochAtEntry)) return;
							opts.undo?.(okIds);
						},
					}
				: undefined;
		const dwell = undoAction ? UNDO_TOAST_MS : undefined;
		// BUG-3102: the toast now carries the server's reasons. `failedRows` are
		// the rows the server reported and explained; the remainder are items
		// in a chunk that threw, which never reached per-row reporting and so
		// must not borrow another row's reason — they are counted as not
		// attempted, with the CHUNK'S OWN error when there was one.
		const summary = summarizeBulkFailures(failedRows, Math.max(0, failed - failedRows.length));
		const message = bulkToastMessage(verb, ok, summary, {
			synced,
			notAttemptedReason: errMsg
		});
		if (ok === 0) {
			toastStore.show(message, 'error');
		} else {
			toastStore.show(message, 'success', dwell, undefined, undoAction);
		}
		return okIds;
	}

	// Convenience for the non-deferred actions: bind to the live workspace
	// at call time (these complete immediately, no cross-workspace race).
	function runBulk(
		req: BulkItemsRequest,
		verb: string,
		opts?: { undo?: (okIds: string[]) => void }
	): Promise<string[]> {
		return runBulkOn(wsSlug, req, verb, opts);
	}

	const idsOf = (items: Item[]) => items.map((i) => i.id);

	// Destructive bulk actions (archive / move) carry an Undo (TASK-1674):
	// archive undoes via the bulk `restore` op; move undoes by moving the
	// items back to their source lane (they all shared the lane's status).
	// Both capture `ws` so a deferred Undo targets the original workspace
	// even after the user navigates away.
	function handleBulkArchive(items: Item[]) {
		const ws = wsSlug;
		return runBulkOn(ws, { op: 'archive', ids: idsOf(items) }, 'Archived', {
			undo: (okIds) => runBulkOn(ws, { op: 'restore', ids: okIds }, 'Restored')
		});
	}
	function handleBulkMove(items: Item[], status: string) {
		moveHistory.clear();
		const ws = wsSlug;
		// All lane items shared the lane's status; undo moves them back. Only a
		// STRING status is written back (BUG-3052 unit 2): the lane key is the
		// value's text, so moving a `5` back would store `"5"`, a silent change
		// of type, and a `{"toString":0}` made `String` throw. No undo is offered
		// for those rather than a coercing one.
		const rawSource = items.length ? parseFields(items[0]).status : undefined;
		const sourceStatus = typeof rawSource === 'string' ? rawSource : '';
		return runBulkOn(ws, { op: 'move', ids: idsOf(items), status }, 'Moved', {
			undo: sourceStatus
				? (okIds) => runBulkOn(ws, { op: 'move', ids: okIds, status: sourceStatus }, 'Moved back')
				: undefined
		});
	}
	function handleBulkTag(items: Item[], tag: string) {
		return runBulk({ op: 'tag', ids: idsOf(items), tags: [tag] }, 'Tagged');
	}
	function handleBulkUntag(items: Item[], tag: string) {
		return runBulk({ op: 'untag', ids: idsOf(items), tags: [tag] }, 'Untagged');
	}
	function handleBulkSetPriority(items: Item[], priority: string) {
		return runBulk({ op: 'set-priority', ids: idsOf(items), priority }, 'Updated');
	}
	function handleBulkAssign(items: Item[], userId: string) {
		return runBulk({ op: 'assign', ids: idsOf(items), assigned_user_id: userId }, 'Assigned');
	}

	// --- Saved views ---
	//
	// Default view persistence (TASK-1366 / Phase 3d). Pure client-side
	// preference stored in localStorage, keyed by (workspace, collection).
	// No schema change, no cross-device sync — the DOC-1342 design
	// explicitly recommends the localStorage path for v1 ("ships faster,
	// no permission semantics to debate"). A server-side `is_default`
	// column can come in a follow-up if cross-device persistence
	// becomes important.

	const DEFAULT_VIEW_KEY = 'pad-default-view';

	function defaultViewKey(ws: string, coll: string): string {
		return `${DEFAULT_VIEW_KEY}:${ws}:${coll}`;
	}

	function readDefaultViewId(ws: string, coll: string): string | null {
		try {
			return localStorage.getItem(defaultViewKey(ws, coll));
		} catch {
			return null;
		}
	}

	function writeDefaultViewId(ws: string, coll: string, id: string | null) {
		try {
			if (id) {
				if (canPersistWorkspace(ws)) localStorage.setItem(defaultViewKey(ws, coll), id);
			} else localStorage.removeItem(defaultViewKey(ws, coll));
		} catch {
			// Storage unavailable (private mode, quota) — degrade
			// silently. The default stays in-session.
		}
	}

	// Reactive: is the currently active view marked as the user's
	// default for this (ws, coll)? Used to render the "Make default"
	// affordance state. Re-reads localStorage on every render of the
	// affordance — cheap and avoids stale state if another tab flipped
	// the default. Returns null if no view is active.
	let defaultViewId = $state<string | null>(null);
	$effect(() => {
		// Re-read whenever the route or active view changes so the
		// affordance reflects the right state per page entry.
		void wsSlug;
		void collSlug;
		void activeViewId;
		if (!wsSlug || !collSlug) {
			defaultViewId = null;
			return;
		}
		defaultViewId = readDefaultViewId(wsSlug, collSlug);
	});

	let isCurrentDefault = $derived(
		activeViewId !== null && activeViewId === defaultViewId,
	);

	function toggleMakeDefault() {
		if (!wsSlug || !collSlug || !activeViewId) return;
		if (isCurrentDefault) {
			writeDefaultViewId(wsSlug, collSlug, null);
			defaultViewId = null;
			toastStore.show('Removed as default view', 'success');
		} else {
			writeDefaultViewId(wsSlug, collSlug, activeViewId);
			defaultViewId = activeViewId;
			toastStore.show('Set as default view for this collection', 'success');
		}
	}

	// Apply the user's default saved view on collection-page mount.
	// Skip when the URL already carries explicit state (search query,
	// active filters, non-default view mode) — that signals the user
	// arrived from a shared/bookmarked URL and shouldn't be hijacked.
	//
	// CRITICAL: gate on `!metaLoading`. `loadCollection` flips
	// `metaLoading=true` at entry, assigns `savedViews` mid-flight,
	// then calls `loadUrlFilters()` synchronously near the end, and
	// only flips `metaLoading=false` in the `finally` block. Running
	// this effect on a `savedViews` change ALONE has two bugs:
	//   1. Race with URL parsing: savedViews lands before
	//      `loadUrlFilters` does, so `searchQuery` / `activeFilters`
	//      are still stale (empty or from the prior route), and the
	//      effect would overwrite the incoming URL state with the
	//      default view.
	//   2. Cross-collection navigation: after `wsSlug`/`collSlug`
	//      flip, the reset effect zeros `defaultViewApplied` but
	//      `savedViews` still holds the PREVIOUS collection's views
	//      until the new fetch resolves. A `find()` on the wrong list
	//      misses the new default and would erase the localStorage
	//      pointer.
	// Gating on `metaLoading` flipping false guarantees both
	// `savedViews` is for the current collection AND
	// `loadUrlFilters` has applied any incoming URL state.
	let defaultViewApplied = $state(false);
	$effect(() => {
		void wsSlug;
		void collSlug;
		void metaLoading;
		if (!wsSlug || !collSlug) return;
		if (defaultViewApplied) return;
		// Wait for the collection-load cycle to settle entirely.
		if (metaLoading) return;
		// `metaLoading=false` with `savedViews` empty is a legitimate
		// "collection has no saved views yet" state — mark as applied
		// so we don't re-evaluate every render.
		if (savedViews.length === 0) {
			defaultViewApplied = true;
			return;
		}
		// Don't override URL-driven state. Read `page.url` directly —
		// not the parsed `searchQuery` / `activeFilters` state —
		// because:
		//   * `?view=board` doesn't populate either, so a parsed-state
		//     check would miss it.
		//   * `loadUrlFilters` doesn't clear absent params, so after a
		//     reload of the same route a parsed-state check might still
		//     see filters the URL no longer names and skip a default
		//     that the clean URL would have allowed.
		// Any URL param means user has explicit intent; the only
		// params the collection page writes (`view`, `q`, field
		// filters) are all user-driven, so checking for any is safe.
		const urlOverrides = page.url.searchParams.size > 0;
		if (urlOverrides) {
			defaultViewApplied = true;
			return;
		}
		const id = readDefaultViewId(wsSlug, collSlug);
		if (!id) {
			defaultViewApplied = true;
			return;
		}
		const view = savedViews.find((v) => v.id === id);
		if (view) {
			applyViewConfig(view);
		} else {
			// Stale localStorage pointer — the view was deleted by
			// another tab / on another device. Clean up.
			writeDefaultViewId(wsSlug, collSlug, null);
		}
		defaultViewApplied = true;
	});

	// Reset the one-shot apply gate whenever the route changes so the
	// next collection entry re-evaluates its own default.
	$effect(() => {
		void wsSlug;
		void collSlug;
		defaultViewApplied = false;
	});

	function buildViewConfig(): ViewConfig {
		const config: ViewConfig = viewMode === 'calendar' ? {...calendarConfig} : {};
		// Defensive mutex enforcement (PLAN-2095 DR-3): the interactive
		// handlers already keep `activeFilters.parent`/`phase` and
		// `unparentedFilter` mutually exclusive, but a saved view should
		// never persist a contradictory combination even if some other
		// path (a stale prop, a future call site) let both linger.
		const effectiveFilters = unparentedEffective(unparentedFilter, unparentedMetadataAvailable)
			? clearParentFilter(activeFilters)
			: activeFilters;
		const filterEntries = Object.entries(effectiveFilters);
		const filters: NonNullable<ViewConfig['filters']> = filterEntries.map(
			([field, value]) => ({ field, op: 'eq', value }),
		);
		// Tags ride along as a single `in` filter (OR semantics) with an
		// array value — the ViewFilter shape already supports `op: 'in'`
		// + an array `value`.
		if (selectedTags.length > 0) {
			filters.push({ field: 'tags', op: 'in', value: [...selectedTags] });
		}
		// "Unparented only" persists as the reserved `$unparented` condition
		// (PLAN-2095 DR-5). Gated on `unparentedMetadataAvailable` (not just
		// intent) so a restricted caller can never save it into a view.
		const unparentedEntry = buildUnparentedViewFilter(unparentedFilter, unparentedMetadataAvailable);
		if (unparentedEntry) {
			filters.push(unparentedEntry);
		}
		if (filters.length > 0) {
			config.filters = filters;
		}
		return config;
	}

	function applyViewConfig(view: View) {
		// Set view mode
		const vt = view.view_type;
		if (isViewMode(vt)) {
			viewMode = vt;
			saveViewMode(vt);
		}

		// Parse and apply config
		let config: ViewConfig = {};
		try { config = JSON.parse(view.config); } catch {}
		if (vt === 'calendar') { calendarConfig = {date_field: config.date_field, end_field: config.end_field}; storeCalendarConfig(wsSlug, collSlug, calendarConfig); }

		// Apply filters
		const newFilters: Record<string, string> = {};
		let newTags: string[] = [];
		if (config.filters) {
			for (const f of config.filters) {
				if (f.field === 'tags' && f.op === 'in') {
					newTags = Array.isArray(f.value) ? f.value : [f.value];
				} else if (f.op === 'eq' && typeof f.value === 'string') {
					newFilters[f.field] = f.value;
				}
				// The reserved `$unparented` condition (`value: true`, a
				// boolean) never matches the `typeof f.value === 'string'`
				// branch above, so it's naturally skipped here — recovered
				// separately below via `viewHasUnparentedFilter`.
			}
		}
		// Recover "Unparented only" intent from the saved view (PLAN-2095
		// DR-5). Applied as raw intent — same as the URL path — and left to
		// `unparentedApplied` / the restricted-clearing effect to enforce
		// DR-2 once the projection scope is known. This does NOT check
		// `unparentedMetadataAvailable` here because `applyViewConfig` can
		// run before the local index has hydrated (the default-view-on-
		// mount effect gates only on `!metaLoading`); gating here would
		// incorrectly drop the filter for a legitimate unrestricted caller
		// on a cold load.
		const newUnparented = viewHasUnparentedFilter(config.filters);
		// Mutual exclusivity (PLAN-2095 DR-3): a legacy/hand-authored saved
		// view could carry both a specific-parent filter and the
		// unparented pseudo-filter at once — resolve it the same way the
		// interactive chip toggle does.
		const resolved = resolveParentUnparentedMutex(newFilters, newUnparented);
		activeFilters = resolved.filters;
		selectedTags = newTags;
		unparentedFilter = resolved.unparented;
		searchQuery = '';
		searchResultRank = null;

		// Open filters panel if the view has filters
		if (Object.keys(resolved.filters).length > 0 || newTags.length > 0 || resolved.unparented) {
			filtersOpen = true;
		}

		activeViewId = view.id;
		updateUrlFilters();
	}

	function clearActiveView() {
		activeViewId = null;
		activeFilters = {};
		selectedTags = [];
		unparentedFilter = false;
		searchQuery = '';
		searchResultRank = null;
		filtersOpen = false;
		updateUrlFilters();
	}

	async function saveCurrentView() {
		const name = saveViewName.trim();
		if (!name || !wsSlug || !collSlug || savingView) return;
		const epochAtEntry = captureIdentity();
		savingView = true;
		try {
			const config = buildViewConfig();
			const view = await api.views.create(wsSlug, collSlug, {
				name,
				view_type: viewMode,
				config: JSON.stringify(config)
			});
			if (!identityHeld(epochAtEntry)) return;
			// A reload that read after the create may already hold it (TASK-3539).
			if (!savedViews.some((v) => v.id === view.id)) savedViews = [...savedViews, view];
			activeViewId = view.id;
			saveViewOpen = false;
			saveViewName = '';
			toastStore.show(`Saved view "${name}"`, 'success');
		} catch {
			if (!identityHeld(epochAtEntry)) return;
			toastStore.show('Failed to save view', 'error');
		} finally {
			// See the note on createNewItem's busy flag.
			if (identityHeld(epochAtEntry)) savingView = false;
		}
	}

	async function deleteView(viewId: string, viewName: string) {
		if (!wsSlug || !collSlug) return;
		const epochAtEntry = captureIdentity();
		try {
			await api.views.delete(wsSlug, collSlug, viewId);
			// `writeDefaultViewId` below writes LOCALSTORAGE, which no reload
			// drops — the one commit on this page that survives the mechanism
			// BUG-3005 put in place (BUG-3084).
			if (!identityHeld(epochAtEntry)) return;
			savedViews = savedViews.filter((v) => v.id !== viewId);
			if (activeViewId === viewId) {
				clearActiveView();
			}
			// Clear the persisted default if it pointed at the
			// just-deleted view — otherwise the next entry to this
			// collection would re-read a dangling pointer and silently
			// no-op. TASK-1366.
			if (defaultViewId === viewId) {
				writeDefaultViewId(wsSlug, collSlug, null);
				defaultViewId = null;
			}
			toastStore.show(`Deleted view "${viewName}"`, 'success');
		} catch {
			if (!identityHeld(epochAtEntry)) return;
			toastStore.show('Failed to delete view', 'error');
		}
	}

	function openSaveView() {
		saveViewOpen = true;
		requestAnimationFrame(() => saveViewInput?.focus());
	}

	function handleSaveViewKeydown(e: KeyboardEvent) {
		if (e.key === 'Enter' && saveViewName.trim()) {
			e.preventDefault();
			saveCurrentView();
		} else if (e.key === 'Escape') {
			saveViewOpen = false;
			saveViewName = '';
		}
	}

	function formatLabel(value: string): string {
		if (!value) return 'Uncategorized';
		return value.replace(/_/g, ' ').replace(/\b\w/g, (c) => c.toUpperCase());
	}
</script>

<svelte:window onkeydown={handlePageKeydown} onpointerdowncapture={() => (pointerSinceTab = true)} />

<!--
	Split-pane layout (PLAN-2105 / TASK-2112). When `?item=` is set the page
	becomes a flex row: the list column (flex:1, always mounted) + a right-
	docked <ItemDetail embedded> pane. On a phone the pane is fixed over the
	list and the page's layout does not change. The list content is always wrapped in
	.list-column so opening/closing the pane never remounts the list. The pane
	is the ONLY thing that mounts/unmounts on open/close — see the NO-{#key}
	note on the ItemDetail mount below.
-->
<div class="collection-page" class:board-active={viewMode === 'board'} class:table-active={viewMode === 'table'} class:pane-open={paneSplit}>
	<!-- tabindex=-1: a programmatic focus landmark (not a Tab stop) so closing
	     the pane can return focus here when there's no originating row to land on
	     (deep-linked / filtered-out item — TASK-2122).
	     inert on a PHONE: the list is fully hidden behind the pane, so isolate
	     it from BOTH the focus order AND the screen-reader accessibility tree;
	     inert also blocks Cmd+F from focusing the hidden search box. Desktop split leaves the list fully interactive. -->
	<!-- onclick collapses the open pane when the click lands on dead space
	     (IDEA-2148). It's a background dismiss, NOT a control: ESC already
	     provides the keyboard path (handled in the page keydown), so the
	     static-element/keyboard-handler a11y rules don't apply here. -->
	<!-- svelte-ignore a11y_no_static_element_interactions -->
	<!-- svelte-ignore a11y_click_events_have_key_events -->
	<div
		class="list-column"
		bind:this={listColumnEl}
		tabindex="-1"
		inert={viewport.isMobile && !!openItemRef}
		onclick={dismissPaneOnBackgroundClick}
	>
	{#if loading}
		<div class="loading">Loading...</div>
	{:else if metaError}
		<!-- Transient collection-metadata load failure (network / 5xx /
		     429) — NOT a genuine 404 (BUG-2025). Show an error + Retry
		     path instead of the misleading "Collection not found" empty
		     state, mirroring the items branch's retry box. -->
		<div class="empty-state-box">
			<div class="empty-icon">⚠️</div>
			<h2>Couldn't load this collection</h2>
			<p>Something went wrong while loading. It may be a temporary network or server issue.</p>
			<button
				class="empty-cta"
				onclick={() => {
					if (wsSlug && collSlug) loadCollection(wsSlug, collSlug, showArchived);
				}}
			>
				Retry
			</button>
		</div>
	{:else if !collection}
		<div class="empty-state">Collection not found</div>
	{:else}
		{#if metaFromCache}
			<!-- TASK-2946. The collection metadata and the rows below both came
			     off the durable cache because the server was unreachable, and
			     neither has been confirmed this load. Saying so is the point:
			     rendering stale data silently would be worse than the error card
			     this replaces, which at least told the truth. -->
			<div class="offline-banner" role="status">
				<span aria-hidden="true">⚠️</span>
				<span>
					Showing a saved copy — couldn't reach the server, so this may be out of date.
				</span>
				<button
					class="offline-banner-retry"
					onclick={() => {
						if (wsSlug && collSlug) loadCollection(wsSlug, collSlug, showArchived);
					}}
				>
					Retry
				</button>
			</div>
		{/if}
		<!-- Header -->
		<div class="page-header">
			<div class="title-row">
				<div class="title-group">
					<h1>
						{#if collection.icon}<span class="collection-icon">{collection.icon}</span>{/if}
						{collection.name}
						{#if viewMode !== 'calendar'}<span class="item-count">{itemCountLabel}</span>{/if}
					</h1>

					<!-- Realtime stream status (PLAN-1984 / TASK-2027): surfaces the
					     already-computed SSE connection state so a stale board hints
					     when live updates are down or unauthorized.
					     Desktop only — at ≤768px the h1 is hidden, so leaving the badge
					     here held .title-group open as a row containing nothing else
					     (IDEA-2297). The mobile mount lives in .header-actions below. -->
					{#if !viewport.isMobile}
						<SSEStatusIndicator />
					{/if}
				</div>

				<div class="header-actions">
					{#if viewport.isMobile}
						<!--
							Mobile: labeled chip + BottomSheet picker. Icon-only
							segmented buttons are hard to decode on touch, and the
							sheet gives each option a clear label.
						-->
						<button
							class="view-chip"
							type="button"
							onclick={() => (viewSheetOpen = true)}
							aria-label="Change view"
						>
							<!-- No visible "View:" prefix (TASK-2244): at 44px per control the
							     strip only fits one row at 360 without it. The accessible name is
							     the aria-label above, so nothing is lost to assistive tech. -->
							<span class="view-chip-label">{viewTriggerLabel}</span>
							<span class="view-chip-caret" aria-hidden="true">▾</span>
						</button>
						{#if viewSheetOpen}
							<!--
								Gate the sheet on `viewSheetOpen` (gate-on-open
								pattern from TASK-633) so BottomSheet's global
								keydown listener isn't mounted when idle.
							-->
							<BottomSheet
								open={viewSheetOpen}
								onclose={() => { viewSheetOpen = false; viewSheetFields = false; }}
								title={viewSheetFields ? "Choose a date field" : "Choose view"}
                                focusKey={String(viewSheetFields)}
							>
								<div class="view-sheet-body">
                                    {#if viewSheetFields}
                                     <button class="view-sheet-option" onclick={() => viewSheetFields=false}>Back</button>
                                     <CalendarFieldPicker {collection} config={calendarConfig} onchange={changeCalendarConfig} onclose={() => { viewSheetOpen=false; viewSheetFields=false; }} />
                                    {:else}
									<button
										class="view-sheet-option"
										class:active={viewMode === 'list'}
										type="button"
										onclick={() => selectViewMode('list')}
									>
										<span class="view-sheet-icon">&#9776;</span>
										<span>List</span>
									</button>
									<button
										class="view-sheet-option"
										class:active={viewMode === 'board'}
										type="button"
										onclick={() => selectViewMode('board')}
									>
										<span class="view-sheet-icon">&#9638;</span>
										<span>Board</span>
									</button>
									<button
										class="view-sheet-option"
										class:active={viewMode === 'table'}
										type="button"
										onclick={() => selectViewMode('table')}
									>
										<span class="view-sheet-icon">&#9783;</span>
										<span>Table</span>
									</button>
									<button class="view-sheet-option" class:active={viewMode === 'calendar'} type="button" onclick={() => selectViewMode('calendar')}><span class="view-sheet-icon" aria-hidden="true">▦</span><span>Calendar</span></button>
                                    {#if viewMode === 'calendar'}<button class="view-sheet-option" onclick={showCalendarFields}>Date field…</button>{/if}
                                    <!--
										Saved views (TASK-3589): selecting one works on a phone as
										on the desktop menu. Managing them (save, delete, make
										default) stays on the desktop for now.
									-->
									{#if savedViews.length > 0}
										<div class="view-sheet-label" id="view-sheet-saved">Saved views</div>
										<button
											class="view-sheet-option"
											class:active={activeViewId === null}
											type="button"
											aria-describedby="view-sheet-saved"
											onclick={() => { clearActiveView(); viewSheetOpen = false; }}
										>
											<span class="view-sheet-icon" aria-hidden="true">&#9733;</span>
											<span>All</span>
										</button>
										{#each savedViews as view (view.id)}
											<button
												class="view-sheet-option"
												class:active={activeViewId === view.id}
												type="button"
												aria-describedby="view-sheet-saved"
												onclick={() => { applyViewConfig(view); viewSheetOpen = false; }}
											>
												<span class="view-sheet-icon" aria-hidden="true">&#9733;</span>
												<span>{view.name}</span>
												{#if defaultViewId === view.id}
													<span class="saved-view-default" title="Default view — applied on entry" aria-label="Default view">📌</span>
												{/if}
											</button>
										{/each}
									{/if}
								{/if}
                                </div>
							</BottomSheet>
						{/if}
					{:else}
						<div class="menu-anchor">
							<button
								class="view-dd-trigger"
								bind:this={viewMenuTrigger}
								onclick={() => (viewMenuOpen = !viewMenuOpen)}
								aria-haspopup="menu"
								aria-expanded={viewMenuOpen}
								aria-label="Change view"
								title="View, saved views"
							>
								<span class="view-dd-icon" aria-hidden="true">{viewModeIcon}</span>
								<span class="view-dd-label">{viewTriggerLabel}</span>
								<span class="view-dd-caret" aria-hidden="true">▾</span>
							</button>
							<Menu
								open={viewMenuOpen}
								onclose={() => (viewMenuOpen = false)}
								trigger={viewMenuTrigger}
								mode="anchored"
								align="left"
								ariaLabel="View"
							>
								{#each VIEW_CHOICES as choice (choice.mode)}
									<MenuItem
										icon={choice.icon}
										checked={viewMode === choice.mode}
										onclick={() => {
											selectViewMode(choice.mode);
											viewMenuOpen = false;
										}}
									>
										{choice.label}
									</MenuItem>
								{/each}
                                {#if viewMode === 'calendar'}<MenuItem onclick={showCalendarFields}>Date field…</MenuItem>{/if}
								{#if savedViews.length > 0}
									<div class="menu-divider" role="separator"></div>
									<div class="menu-label">Saved views</div>
									<MenuItem
										checked={activeViewId === null}
										onclick={() => { clearActiveView(); viewMenuOpen = false; }}
									>
										All
									</MenuItem>
									{#each savedViews as view (view.id)}
										<div class="saved-view-row">
											<button
												role="menuitem"
												class="saved-view-activate"
												class:active={activeViewId === view.id}
												onclick={() => { applyViewConfig(view); viewMenuOpen = false; }}
											>
												<span class="saved-view-name">{view.name}</span>
												{#if defaultViewId === view.id}
													<span class="saved-view-default" title="Default view — applied on entry" aria-label="Default view">📌</span>
												{/if}
											</button>
											{#if canEditThisCollection}
												<button
													class="saved-view-delete"
													onclick={(e) => { e.stopPropagation(); deleteView(view.id, view.name); }}
													aria-label="Delete view {view.name}"
													title="Delete view"
												>&times;</button>
											{/if}
										</div>
									{/each}
									{#if activeViewId !== null}
										<MenuItem
											icon="📌"
											onclick={() => { toggleMakeDefault(); viewMenuOpen = false; }}
										>
											{isCurrentDefault ? 'Remove as default' : 'Make default'}
										</MenuItem>
									{/if}
								{/if}
								{#if canSaveView}
									<div class="menu-divider" role="separator"></div>
									<MenuItem icon="★" onclick={() => { openSaveView(); viewMenuOpen = false; }}>
										Save current view…
									</MenuItem>
								{/if}
							</Menu>
						</div>
					{/if}

					{#if viewMode !== 'table' && viewMode !== 'calendar'}
						<div class="menu-anchor sort-anchor">
							<button
								class="toolbar-icon-btn"
								bind:this={sortMenuTrigger}
								onclick={() => (sortMenuOpen = !sortMenuOpen)}
								aria-haspopup="menu"
								aria-expanded={sortMenuOpen}
								aria-label="Sort items"
								title="Sort items"
							>
								<svg width="15" height="15" viewBox="0 0 15 15" fill="none" aria-hidden="true"><path d="M4 2v10M4 12l-2.2-2.4M4 12l2.2-2.4M11 13V3M11 3 8.8 5.4M11 3l2.2 2.4" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round"/></svg>
							</button>
							<Menu
								open={sortMenuOpen}
								onclose={() => (sortMenuOpen = false)}
								trigger={sortMenuTrigger}
								mode="anchored"
								sheetOnMobile
								sheetTitle="Sort items"
								ariaLabel="Sort items"
							>
								<div class="menu-label">Sort within groups</div>
								{#each sortOptions as opt (opt.value)}
									<MenuItem
										checked={sortMode === opt.value}
										onclick={() => { saveSortMode(opt.value as SortMode); sortMenuOpen = false; }}
									>
										{opt.label}
									</MenuItem>
								{/each}
								<div class="menu-divider" role="separator"></div>
								<MenuItem checked={sortReversed} onclick={() => saveSortReversed(!sortReversed)}>
									Reverse order
								</MenuItem>
							</Menu>
						</div>
					{/if}

					<button
						class="toolbar-icon-btn filter-toggle-btn"
						class:has-filters={hasActiveFilters}
						onclick={() => filtersOpen = !filtersOpen}
						aria-label="Toggle filters"
						aria-expanded={filtersOpen}
						title="Filters"
					>
						<svg class="filter-icon" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polygon points="22 3 2 3 10 12.46 10 19 14 21 14 12.46 22 3"/></svg>
						{#if hasActiveFilters}
							<span class="filter-badge"></span>
						{/if}
					</button>

					{#if collection && (quickActions.length > 0 || isOwner)}
						<QuickActionsMenu
							actions={quickActions}
							{collection}
							scope="collection"
							{wsSlug}
							canEdit={isOwner}
							onmanage={() => {
								editCollectionSection = 'actions';
								editCollectionOpen = true;
							}}
							oncollectionupdated={(updated) => {
								// Apply the returned collection immediately so a fast
								// follow-up save reads fresh settings.quick_actions
								// instead of stale ones — without this, a second
								// save can overwrite the first before loadCollection
								// resolves. Bump the unified fence so an in-flight
								// stale load/refresh can't revert this fresh write.
								collectionGen++;
								collection = updated;
								loadCollection(wsSlug, collSlug, showArchived);
							}}
						/>
					{/if}

					{#if canEditThisCollection}
						<button class="new-btn" aria-label="New {singularName()}" onclick={handleNewButtonClick} disabled={creatingNew}>
							+ <span class="new-btn-label">New {singularName()}</span>
						</button>
					{/if}

					<div class="menu-anchor">
						<button
							class="toolbar-icon-btn"
							bind:this={collMenuTrigger}
							onclick={() => (collMenuOpen = !collMenuOpen)}
							aria-haspopup="menu"
							aria-expanded={collMenuOpen}
							aria-label="Collection menu"
							title="More"
						>⋯</button>
						<!-- Mobile mount of the realtime badge (IDEA-2297), as a status
						     badge on this button's corner rather than a flex item of its
						     own: at 360 a separate dot wrapped alone onto a second row
						     (TASK-2244). It stays a role="status" region with
						     its label, and takes no taps, so the button keeps them. -->
						{#if viewport.isMobile}
							<span class="sse-badge">
								<SSEStatusIndicator compact />
							</span>
						{/if}
						<Menu
							open={collMenuOpen}
							onclose={() => (collMenuOpen = false)}
							trigger={collMenuTrigger}
							mode="anchored"
							sheetOnMobile
							sheetTitle="Collection"
							ariaLabel="Collection menu"
						>
							<MenuItem
								icon="🗃"
								checked={showArchived}
								onclick={() => { showArchived = !showArchived; collMenuOpen = false; }}
							>
								Show archived
							</MenuItem>
							{#if isOwner}
								<div class="menu-divider" role="separator"></div>
								<MenuItem icon="✎" onclick={() => { editCollectionOpen = true; collMenuOpen = false; }}>
									Edit collection…
								</MenuItem>
								<MenuItem icon="⇗" onclick={() => { shareDialogOpen = true; collMenuOpen = false; }}>
									Share collection…
								</MenuItem>
							{/if}
						</Menu>
					</div>

				</div>
			</div>

			{#if hasActiveFilters && !filtersOpen}
				<div class="filter-summary">
					<button
						type="button"
						class="filter-summary-text"
						onclick={() => (filtersOpen = true)}
						title="Show filters"
					>
						{#if viewMode !== 'calendar'}<span class="filter-summary-count">{itemCountLabel}</span>{/if}
						{#if filterSummary.length > 0}
							<span class="filter-summary-parts">· {filterSummary.join(' · ')}</span>
						{/if}
					</button>
					<button type="button" class="filter-summary-clear" onclick={clearActiveView}>Clear</button>
				</div>
			{/if}

			{#if filtersOpen}
				<div class="filters-panel">
					<FilterBar
						{collection}
						{activeFilters}
						{searchQuery}
						onFilterChange={handleFilterChange}
						onSearchChange={handleSearchChange}
						{relationLabels}
						parentNoun={parentFilter.noun}
						{tagCounts}
						{selectedTags}
						onTagFilterChange={handleTagFilterChange}
						bind:searchInputEl
						unparentedAvailable={unparentedMetadataAvailable}
						unparentedActive={unparentedApplied}
						onUnparentedChange={handleUnparentedChange}
						{wsSlug}
					/>
				</div>
			{/if}

			{#if bodySearchCapped && searchResultRank !== null}
				<p class="search-cap-notice" role="status">
					Showing the first {BODY_SEARCH_MAX} matches; refine your search.
				</p>
			{/if}

			<!-- Saved views live in the View menu now (PLAN-2290 Phase 3);
			     the tab bar is retired. TASK-1366's pin/default semantics
			     carry over unchanged. -->

			{#if saveViewOpen}
				<div class="save-view-form">
					<input aria-label="View name"
						bind:this={saveViewInput}
						bind:value={saveViewName}
						class="save-view-input"
						placeholder="View name — press Enter to save, Esc to cancel"
						onkeydown={handleSaveViewKeydown}
						onblur={() => { if (!saveViewName.trim()) saveViewOpen = false; }}
						disabled={savingView}
					/>
				</div>
			{/if}

			{#if quickCreateOpen && canEditThisCollection}
				<div class="quick-create">
					<input aria-label="New item title"
						bind:this={quickCreateInput}
						bind:value={quickCreateTitle}
						class="quick-create-input"
						placeholder="Title — press Enter to create, Esc to cancel"
						onkeydown={handleQuickCreateKeydown}
						onblur={() => { if (!quickCreateTitle.trim()) quickCreateOpen = false; }}
						disabled={creatingNew}
					/>
				</div>
			{/if}
			<!-- TASK-3601: an item-limit refusal from this list shows here. -->
			<PlanLimitPrompt scope="new-item-list" />

			<div class="header-separator"></div>
		</div>

		<!-- Content -->
		{#if accessRevoked && items.length === 0}
			<!--
				The workspace is not reachable by this caller (BUG-2983). Split
				out of the generic error box below because the two need opposite
				affordances: that one offers RETRY, and retrying this is what
				produced the storm this fix closes.

				THE WORDING IS THE RULE. A non-member and a
				DELETED workspace are the same 404 by design — the server refuses
				to say which, so neither may this. "Access revoked" would assert
				the half that was deliberately withheld, and it is also wrong for
				the commonest case, which is a link into a workspace the user was
				never in.
			-->
			<div class="empty-state-box">
				<div class="empty-icon">🔒</div>
				<h2>This workspace isn't available</h2>
				<p>It isn't available to you, or it no longer exists.</p>
				<a class="empty-cta" href="/">Back to your workspaces</a>
			</div>
		{:else if viewMode === 'calendar'}
   <CalendarView {collection} {wsSlug} basePath={`/${username}/${wsSlug}/${collSlug}`} config={calendarConfig} onConfigChange={changeCalendarConfig} onChooseFields={showCalendarFields}
    filters={calendarFilter.params} filterProblem={calendarFilter.problem} refreshKey={calendarRefresh} bind:pickerOpen={calendarPickerOpen}
    onItemOpen={openItemPane} onItemRefOpen={paneController.openItemPaneByRef}
    onFilters={() => filtersOpen=true} onList={() => selectViewMode('list')}
    onClearFilters={clearActiveView} />
		{:else if indexError && items.length === 0}
			<!-- localIndex bootstrap failed and the cache is empty
			     (e.g. transient /items-index failure on cold load,
			     or auth revoked on /items-changes). Show a retry
			     path instead of the misleading "No items yet" empty
			     state OR a stuck-forever "Loading…" spinner. -->
			<div class="empty-state-box">
				<div class="empty-icon">⚠️</div>
				<h2>Couldn't load {collection.name.toLowerCase()}</h2>
				<p>Something went wrong while loading this workspace.</p>
				<button
					class="empty-cta"
					onclick={() => {
						localIndex.reset(wsSlug);
						void enterWorkspaceIndex(wsSlug, authStore.userId || null, captureIdentity());
					}}
				>
					Retry
				</button>
			</div>
		{:else if items.length === 0}
			<div class="empty-state-box">
				<div class="empty-icon">{collection.icon || '📦'}</div>
				<h2>No items in {collection.name} yet</h2>
				{#if canEditThisCollection}
					<p>Create your first item to start tracking work.</p>
					<button class="empty-cta" onclick={openQuickCreate}>Create item</button>
					{#if emptyHint}
						<p class="empty-hint">Or try: <code>{emptyHint}</code></p>
					{/if}
				{:else}
					<p>This collection is empty.</p>
				{/if}
			</div>
		<!-- TASK-2211: keyed on hasActiveFilters, which counts the tag filter. A
		     tag-only filter matching nothing used to fall through to the views'
		     "create your first item" state on a full collection. -->
		{:else if filteredItems.length === 0 && hasActiveFilters}
			<div class="empty-state-box">
				<div class="empty-icon">🔍</div>
				<h2>No matches</h2>
				<p>No items match your current filters.
					<button class="clear-link" onclick={() => { activeFilters = {}; selectedTags = []; searchQuery = ''; searchResultRank = null; unparentedFilter = false; updateUrlFilters(); }}>Clear filters</button>
				</p>
			</div>
		{:else if viewMode === 'board'}
			<BoardView
				bind:this={boardView}
				windows={boardPlace.windows}
				items={filteredItems}
				{collection}
				{wsSlug}
				{groupField}
				{focusedItemId}
				onLaneChange={handleStatusChange}
				onStatusChange={(it, newStatus) => handleStatusChange(it, newStatus, 'status')}
				onReorder={handleReorder}
				onArchiveColumn={canBulkEdit ? handleBulkArchive : undefined}
				onGroupReorder={handleGroupReorder}
				oncreate={canEditThisCollection ? openQuickCreate : undefined}
				onCreateInColumn={canEditThisCollection ? quickCreateInColumn : undefined}
				bind:draftText
				bind:draftOpen
				{draftPlacement}
				{blockedDraftNotices}
				onDiscardDraft={discardDraft}
				onMoveColumn={canBulkEdit ? handleBulkMove : undefined}
				onTagColumn={canBulkEdit ? handleBulkTag : undefined}
				onUntagColumn={canBulkEdit ? handleBulkUntag : undefined}
				onSetPriorityColumn={canBulkEdit ? handleBulkSetPriority : undefined}
				onAssignColumn={canBulkEdit ? handleBulkAssign : undefined}
				members={workspaceMembers}
				{tagSuggestions}
				filtered={hasActiveFilters}
				{itemProgress}
				{progressLabel}
				canEdit={canEditThisCollection}
				preserveOrder={searchQuery.trim() !== ''}
				{sortMode}
				{sortReversed}
				onItemOpen={openItemPane}
				onColumnsRendered={handleBoardColumnsRendered}
			/>
		{:else if viewMode === 'table'}
			<TableView
				items={filteredItems}
				{collection}
				{wsSlug}
				{focusedItemId}
				onStatusChange={(it, newStatus) => handleStatusChange(it, newStatus, 'status')}
				onReorder={handleReorder}
				oncreate={canEditThisCollection ? openQuickCreate : undefined}
				{itemProgress}
				{progressLabel}
				canEdit={canEditThisCollection}
				preserveOrder={searchQuery.trim() !== ''}
				{sortMode}
				{sortReversed}
				onItemOpen={openItemPane}
				onOrderRendered={handleListOrderRendered}
			/>
		{:else}
			<ListView
				items={filteredItems}
				{collection}
				{wsSlug}
				{groupField}
				{focusedItemId}
				{statusOptions}
				onLaneChange={handleStatusChange}
				onStatusChange={(it, newStatus) => handleStatusChange(it, newStatus, 'status')}
				onReorder={handleReorder}
				onArchiveGroup={canBulkEdit ? handleBulkArchive : undefined}
				onMoveGroup={canBulkEdit ? handleBulkMove : undefined}
				onTagGroup={canBulkEdit ? handleBulkTag : undefined}
				onUntagGroup={canBulkEdit ? handleBulkUntag : undefined}
				onSetPriorityGroup={canBulkEdit ? handleBulkSetPriority : undefined}
				onAssignGroup={canBulkEdit ? handleBulkAssign : undefined}
				members={workspaceMembers}
				{tagSuggestions}
				filtered={hasActiveFilters}
				onGroupReorder={handleGroupReorder}
				oncreate={canEditThisCollection ? openQuickCreate : undefined}
				{itemProgress}
				{progressLabel}
				canEdit={canEditThisCollection}
				preserveOrder={searchQuery.trim() !== ''}
				{sortMode}
				{sortReversed}
				onItemOpen={openItemPane}
				onOrderRendered={handleListOrderRendered}
			/>
		{/if}
	{/if}
	</div>
	{#if openItemRef}
		<PaneHost
			bind:this={paneHostEl}
			{openItemRef}
			{username}
			{wsSlug}
			{collSlug}
			{paneMintForRoute}
			onClose={closeItemPane}
			onGone={closeItemPane}
			onNavigateAway={handlePaneNavigateAway}
			onOpenTarget={handleOpenTarget}
			onBack={handlePaneBack}
		/>
	{/if}
</div>

<!-- Owner-gated block wrapping a STATEFUL dialog: an unmount here destroys
     whatever the user has typed into it, and the returning true cannot
     restore it. What keeps that from happening is a guarantee in the STORE,
     not anything local — `membershipKnown` never drops to false for a
     workspace the session has already answered, so a REPEAT resolution leaves
     `isOwner` alone. Before TASK-2988 it did not, and this block unmounted
     mid-edit; the reachable route is `recoverIfMissing`, which the workspace
     layout calls on every sync result and which re-resolves whenever `current`
     names a different workspace — as it does after a create. These four gates
     are the consumers relying on that guarantee; if it ever moves, they are
     what to re-check. -->
{#if isOwner && collection}
	<ShareDialog
		{wsSlug}
		type="collection"
		targetSlug={collection.slug}
		targetName={collection.name}
		bind:open={shareDialogOpen}
	/>
{/if}

<!-- Owner-gated block wrapping a STATEFUL dialog: an unmount here destroys
     whatever the user has typed into it, and the returning true cannot
     restore it. What keeps that from happening is a guarantee in the STORE,
     not anything local — `membershipKnown` never drops to false for a
     workspace the session has already answered, so a REPEAT resolution leaves
     `isOwner` alone. Before TASK-2988 it did not, and this block unmounted
     mid-edit; the reachable route is `recoverIfMissing`, which the workspace
     layout calls on every sync result and which re-resolves whenever `current`
     names a different workspace — as it does after a create. These four gates
     are the consumers relying on that guarantee; if it ever moves, they are
     what to re-check. -->
{#if isOwner && collection}
	<EditCollectionModal
		bind:open={editCollectionOpen}
		{collection}
		{wsSlug}
		initialSection={editCollectionSection}
		onupdated={(updated) => {
			collectionStore.loadCollections(wsSlug);
			if (updated && updated.slug !== collSlug) {
				healRoute(updated.slug);
			} else {
				loadCollection(wsSlug, collSlug, showArchived);
			}
		}}
		onclose={() => {
			editCollectionOpen = false;
			editCollectionSection = undefined;
		}}
	/>
{/if}

<!-- Leave guard (TASK-1676): an in-app navigation was intercepted because a lane
     has an unsaved draft card. Backdrop/Escape dismiss maps to "Stay" (the safe,
     non-destructive default) via the shared Modal primitive (TASK-2083). -->
<Modal
	open={showLeaveDialog}
	onclose={leaveStay}
	ariaLabel="Unsaved card"
	maxWidth="360px"
	placement="center"
	--modal-bg="var(--bg-primary)"
	--modal-shadow="var(--shadow-lg)"
>
	{#if showLeaveDialog}
		<div class="leave-dialog">
			<h3 class="leave-title">Unsaved card</h3>
			<p class="leave-body">You have an unsaved card. Save it before leaving?</p>
			<!-- BUG-3043: a draft whose lane is gone and which Uncategorized
			     cannot receive blocks Save, and says why, naming the lane. -->
			{#each blockedDraftNotices as notice (notice.lane)}
				<p class="leave-blocked" role="alert">{notice.message}</p>
			{/each}
			<div class="leave-actions">
				<button class="leave-stay" disabled={savingDrafts} onclick={leaveStay}>Stay</button>
				<button class="leave-discard" disabled={savingDrafts} onclick={leaveDiscard}>Discard</button>
				<button class="leave-save" disabled={savingDrafts || blockedDraftNotices.length > 0} onclick={leaveSaveAll}>Save</button>
			</div>
		</div>
	{/if}
</Modal>

<style>
	/* Surface/backdrop/Escape come from the shared <Modal> primitive (TASK-2083);
	   this wrapper just restores the inner padding. */
	.leave-dialog {
		padding: var(--space-4);
	}
	.leave-title {
		margin: 0 0 var(--space-2);
		font-size: 1em;
		color: var(--text-primary);
	}
	.leave-body {
		margin: 0 0 var(--space-4);
		font-size: 0.875em;
		color: var(--text-secondary);
	}
	.leave-blocked {
		margin: 0 0 var(--space-3);
		font-size: 0.8125em;
		color: var(--accent-red);
	}
	.leave-actions {
		display: flex;
		justify-content: flex-end;
		gap: var(--space-2);
	}
	.leave-actions button {
		padding: 6px 14px;
		border-radius: var(--radius-sm);
		font-size: 0.8125em;
		cursor: pointer;
		border: 1px solid var(--border);
	}
	.leave-actions button:disabled {
		opacity: 0.5;
		cursor: default;
	}
	.leave-stay {
		background: var(--bg-secondary);
		color: var(--text-primary);
	}
	.leave-discard {
		background: none;
		border-color: var(--accent-red) !important;
		color: var(--accent-red);
	}
	.leave-save {
		background: var(--accent-blue);
		border-color: var(--accent-blue) !important;
		color: #fff;
	}

	.collection-page {
		max-width: var(--content-max-width);
		margin: 0 auto;
		padding: var(--space-8) var(--space-6);
	}

	.collection-page.board-active {
		max-width: none;
		/* Top/left space-4; very thin (space-2) right + bottom (BUG-2127). The
		   thin bottom sits just under the scrollbar; the thin right gutter keeps
		   the last column off the window edge. Order: top right bottom left. */
		padding: var(--space-4) var(--space-2) var(--space-2) var(--space-4);
		/*
			Fill the scrollable .main-content region, NOT the viewport.
			.main-content (root +layout) already sizes itself below the
			workspace TopBar via flexbox, so `height: 100%` resolves to
			exactly the available space whether the TopBar is shown or
			hidden. The old `height: 100vh` claimed the full viewport and
			overflowed .main-content by the TopBar's height whenever the
			bar was visible — the extra scrollable space in BUG-1844.
		*/
		height: 100%;
		display: flex;
		flex-direction: column;
		overflow: hidden;
	}
	.board-active .page-header {
		flex-shrink: 0;
	}

	/* ── Split-pane layout (PLAN-2105 / TASK-2112) ──────────────────────
	   The list content is always wrapped in .list-column so the detail
	   pane can mount/unmount without remounting the list. In the default
	   (no-pane, list view) layout .list-column is a transparent block, so
	   no styles are needed there. Board view is a fixed-height flex column
	   though, so the wrapper must fill it: the board's own `flex:1;
	   min-height:0` expects its parent to be a constrained flex column,
	   which .list-column now sits in place of. */
	.collection-page.board-active .list-column {
		flex: 1;
		min-height: 0;
		display: flex;
		flex-direction: column;
		overflow: hidden;
	}

	/* Table view fills .main-content the way the board does (BUG-3164, option
	   A as decided on its trail). The table's own `.table-scroll` then owns BOTH
	   scroll axes: it needs `overflow-x: auto` for wide tables, which computes
	   to auto vertically too, so it is the sticky header row's scroll
	   container, and the header can only stick if the vertical scroll happens
	   there as well. The page keeps its default width and padding; only its
	   height is bounded. `.list-column` keeps `overflow-y: auto` so a view with
	   no table (loading, empty, no matches) still scrolls. */
	.collection-page.table-active {
		height: 100%;
		display: flex;
		flex-direction: column;
		overflow: hidden;
	}
	.collection-page.table-active .list-column {
		flex: 1;
		min-height: 0;
		display: flex;
		flex-direction: column;
		overflow-y: auto;
	}

	/* When a detail pane is open beside the list (never on a phone, where it
	   covers the list) the page becomes a flex row: list column
	   (flex:1) + a right-docked pane. Break out of the max-width constraint
	   (mirroring board-active) and fill .main-content so the pane docks
	   full-height and scrolls independently of the list. These rules follow
	   .board-active in source order so, for a board+pane combination (equal
	   specificity), the row layout wins the shared props. */
	.collection-page.pane-open {
		max-width: none;
		margin: 0;
		padding: 0;
		display: flex;
		flex-direction: row;
		align-items: stretch;
		height: 100%;
		overflow: hidden;
	}
	.collection-page.pane-open .list-column {
		flex: 1 1 0;
		min-width: 0;
		overflow-y: auto;
		padding: var(--space-8) var(--space-6);
	}
	/* Beside an open item the board scrolls sideways sooner, so its lanes stay
	   comfortable to read. BoardView falls back to its own floor. */
	.collection-page.pane-open {
		--board-lane-min: 280px;
	}
	/* Board manages its own internal height + horizontal scroll, so keep
	   the column clipped and let the board fill it. Padding: space-4 top/left,
	   very thin (space-2) right + bottom — same treatment as the non-pane board
	   above, but applied to .list-column since .pane-open zeroes the page
	   padding (BUG-2127). Order: top right bottom left. */
	.collection-page.pane-open.board-active .list-column {
		overflow: hidden;
		padding: var(--space-4) var(--space-2) var(--space-2) var(--space-4);
	}

	.loading {
		text-align: center;
		padding-top: 20vh;
		color: var(--text-muted);
	}

	/* TASK-2946 — the degraded-render banner. Deliberately quiet rather than
	   alarming: nothing is broken, the page is simply showing what it has. */
	.offline-banner {
		display: flex;
		align-items: center;
		gap: 0.5rem;
		padding: 0.5rem 0.75rem;
		margin-bottom: 0.75rem;
		border: 1px solid var(--border);
		border-radius: 6px;
		background: var(--bg-secondary);
		color: var(--text-secondary);
		font-size: 0.85rem;
	}

	.offline-banner-retry {
		margin-left: auto;
		padding: 0.2rem 0.6rem;
		border: 1px solid var(--border);
		border-radius: 4px;
		background: var(--bg);
		color: var(--text);
		font-size: 0.8rem;
		cursor: pointer;
	}

	.offline-banner-retry:hover {
		background: var(--bg-hover);
	}

	.empty-state-box {
		text-align: center;
		padding: var(--space-10) var(--space-6);
		color: var(--text-secondary);
	}
	.empty-icon {
		font-size: 3em;
		margin-bottom: var(--space-4);
		opacity: 0.6;
	}
	.empty-state-box h2 {
		font-size: 1.2em;
		font-weight: 600;
		margin: 0 0 var(--space-2) 0;
		color: var(--text-primary);
	}
	.empty-state-box p {
		font-size: 0.9em;
		color: var(--text-muted);
		margin: 0 0 var(--space-5) 0;
	}
	.empty-hint {
		font-size: 0.82em !important;
		color: var(--text-muted) !important;
		margin-top: var(--space-3) !important;
	}
	.empty-hint code {
		background: var(--bg-tertiary);
		border: 1px solid var(--border);
		border-radius: 3px;
		padding: 1px 5px;
		font-size: 0.95em;
	}
	.empty-cta {
		display: inline-block;
		background: var(--accent-blue);
		color: #fff;
		padding: var(--space-2) var(--space-5);
		border-radius: var(--radius);
		font-weight: 600;
		font-size: 0.9em;
		text-decoration: none;
		transition: opacity 0.1s;
	}
	.empty-cta:hover { opacity: 0.85; }
	.clear-link {
		color: var(--accent-blue);
		background: none;
		border: none;
		cursor: pointer;
		font-size: inherit;
		text-decoration: underline;
	}

	/* Header */
	.page-header {
		margin-bottom: var(--space-4);
	}

	.title-row {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-4);
		margin-bottom: var(--space-3);
		flex-wrap: wrap;
	}

	.title-group {
		display: flex;
		align-items: center;
		gap: var(--space-3);
		flex-wrap: wrap;
		min-width: 0;
	}

	h1 {
		font-size: 1.6em;
		margin: 0;
		display: flex;
		align-items: center;
		gap: var(--space-2);
	}

	.collection-icon {
		font-size: 0.9em;
	}

	.item-count {
		font-size: 0.5em;
		font-weight: 400;
		color: var(--text-muted);
		background: var(--bg-tertiary);
		padding: 2px 8px;
		border-radius: 10px;
		vertical-align: middle;
	}

	.header-actions {
		display: flex;
		align-items: center;
		gap: var(--space-3);
		flex-wrap: wrap;
	}

	/* Mobile realtime badge (IDEA-2297, TASK-2244): pinned to the corner of
	   the collection ⋯ button, so the strip keeps one row at 360 on both
	   views. .menu-anchor is the button's positioned ancestor. */
	.sse-badge {
		position: absolute;
		top: 4px;
		right: 4px;
		display: inline-flex;
		pointer-events: none;
		line-height: 0;
	}

	/* Uniform control height across the action bar (IDEA-2297). Before this the
	   row mixed four heights: ⚡ trigger ~22px, New ~24px (no border), view
	   dropdown ~26px, icon buttons 28px. 28px is the tallest, so nothing has to
	   shrink, and the app-wide `* { box-sizing: border-box }` means the
	   unbordered New button lands on the same box as its bordered siblings.
	   .toolbar-icon-btn is already 28px. */
	.view-dd-trigger,
	.view-chip,
	.new-btn {
		height: 28px;
	}
	/* The ⚡ trigger belongs to QuickActionsMenu, whose own rule sets 2px block
	   padding — the shortest control in the row. Normalize it HERE rather than
	   in the component: ItemDetail's meta-actions band sizes the same trigger
	   to its own metrics, and a height baked into the shared component would
	   fight that. Same override pattern (and specificity reasoning) ItemDetail
	   already uses — the child's scoped `.trigger-btn.svelte-<hash>` is (0,2,0),
	   so a bare `:global(.trigger-btn)` would tie and be settled by cross-file
	   source order; the child combinator takes this to (0,3,0) and wins.
	   The wrapper needs `display: flex` for the same reason it does there —
	   QuickActionsMenu sets `inline-block`, whose descender space would make
	   the wrapper taller than the button it contains. The `div` qualifier is
	   load-bearing: it breaks the (0,2,0) tie with the child's own rule. */
	.header-actions :global(div.quick-actions-menu) {
		display: flex;
	}
	.header-actions :global(.quick-actions-menu > .trigger-btn) {
		height: 28px;
		display: inline-flex;
		align-items: center;
	}

	/* Toolbar consolidation (PLAN-2290 Phase 3): View dropdown + icon
	   buttons + ⋯ menu replace the segmented toggle / sort select /
	   labeled buttons row. */
	.menu-anchor {
		position: relative;
		flex-shrink: 0;
	}

	.view-dd-trigger {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		padding: var(--space-1) var(--space-3);
		cursor: pointer;
		font-size: 0.85em;
		font-weight: 550;
		color: var(--text-secondary);
		white-space: nowrap;
	}

	.view-dd-trigger:hover {
		color: var(--text-primary);
		border-color: var(--border-strong, var(--text-muted));
	}

	.view-dd-icon {
		opacity: 0.8;
	}

	.view-dd-caret {
		font-size: 0.75em;
		color: var(--text-muted);
	}

	.toolbar-icon-btn {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 30px;
		height: 28px;
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		cursor: pointer;
		color: var(--text-secondary);
		position: relative;
		flex-shrink: 0;
	}

	.toolbar-icon-btn:hover {
		color: var(--text-primary);
		border-color: var(--border-strong, var(--text-muted));
	}

	.menu-divider {
		border-top: 1px solid var(--border-subtle);
		margin: 5px 4px;
	}

	.menu-label {
		font-size: 0.72em;
		font-weight: 600;
		letter-spacing: 0.07em;
		text-transform: uppercase;
		color: var(--text-muted);
		padding: 4px 9px 2px;
	}

	.saved-view-row {
		display: flex;
		align-items: center;
		gap: 2px;
	}

	.saved-view-activate {
		flex: 1;
		display: flex;
		align-items: center;
		gap: 7px;
		padding: 7px 9px;
		border: none;
		border-radius: var(--radius-sm);
		background: none;
		color: var(--text-primary);
		font: inherit;
		font-size: calc(13px * var(--text-scale, 1));
		text-align: left;
		cursor: pointer;
		min-width: 0;
	}

	.saved-view-activate:hover,
	.saved-view-activate:focus-visible {
		background: var(--bg-hover);
		outline: none;
	}

	.saved-view-activate.active {
		color: var(--accent-primary-soft, var(--accent-blue));
	}

	/* Mobile view chip — replaces the segmented .view-toggle under 640px.
	   The chip shows a labeled summary ("View: Board ▾") that opens a
	   BottomSheet of labeled choices. */
	.view-chip {
		display: inline-flex;
		align-items: center;
		gap: var(--space-1);
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		padding: var(--space-1) var(--space-3);
		font-size: 0.85em;
		color: var(--text-primary);
		cursor: pointer;
		flex-shrink: 0;
	}

	.view-chip:hover {
		border-color: var(--accent-blue);
	}

	.view-chip-caret {
		color: var(--text-muted);
		font-size: 0.9em;
		line-height: 1;
	}

	.view-sheet-body {
		display: flex;
		flex-direction: column;
		padding: 0 var(--space-2) var(--space-3);
	}

	.view-sheet-option {
		display: flex;
		align-items: center;
		gap: var(--space-3);
		width: 100%;
		text-align: left;
		background: none;
		border: none;
		padding: var(--space-3);
		color: var(--text-primary);
		font-size: 1em;
		cursor: pointer;
		border-radius: var(--radius-sm);
	}

	.view-sheet-option:hover {
		background: var(--bg-hover);
	}

	.view-sheet-option.active {
		background: var(--bg-tertiary);
		font-weight: 600;
	}

	/* TASK-3589: the saved-views group in the mobile view sheet. */
	.view-sheet-label {
		padding: var(--space-3) var(--space-3) var(--space-1);
		font-size: 0.8em;
		color: var(--text-muted);
		text-transform: uppercase;
		letter-spacing: 0.04em;
	}

	.view-sheet-icon {
		font-size: 1.1em;
		width: 1.5em;
		text-align: center;
		color: var(--text-secondary);
	}

	/* Filter toggle */
	.filter-toggle-btn.has-filters {
		border-color: color-mix(in srgb, var(--accent-primary, var(--accent-blue)) 55%, transparent);
		color: var(--text-primary);
	}

	.filter-icon {
		flex-shrink: 0;
	}

	/* Active-filter dot rides the icon button's corner (mock treatment). */
	.filter-badge {
		position: absolute;
		top: 3px;
		right: 3px;
		width: 6px;
		height: 6px;
		border-radius: 50%;
		background: var(--accent-primary, var(--accent-blue));
	}

	.search-cap-notice {
		margin: 0 0 var(--space-2);
		font-size: 0.8125rem;
		color: var(--text-muted);
	}

	.filters-panel {
		padding: var(--space-3) 0;
	}

	/* TASK-3592: the closed-panel summary of a filtered view. */
	.filter-summary {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		padding: var(--space-2) 0 0;
		font-size: 0.85em;
		min-width: 0;
	}
	.filter-summary-text {
		display: inline-flex;
		gap: var(--space-1);
		min-width: 0;
		background: none;
		border: none;
		padding: 0;
		color: var(--text-secondary);
		font: inherit;
		cursor: pointer;
		text-align: left;
	}
	.filter-summary-count {
		flex: none;
		font-weight: 600;
		color: var(--text-primary);
	}
	.filter-summary-parts {
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.filter-summary-clear {
		flex: none;
		background: none;
		border: none;
		padding: 0 var(--space-1);
		color: var(--accent-blue);
		font: inherit;
		cursor: pointer;
	}
	.filter-summary-clear:hover,
	.filter-summary-text:hover .filter-summary-parts {
		text-decoration: underline;
	}

	/* A saved view's name can be long (TASK-3592): the trigger truncates. */
	.view-dd-label,
	.view-chip-label {
		max-width: 14em;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	/* Page-wide sort control (TASK-1670) — sits next to the view toggle. */
	@media (min-width: 900px) {
	}

	.new-btn {
		background: var(--accent-blue);
		color: #fff;
		padding: var(--space-1) var(--space-4);
		border-radius: var(--radius);
		font-size: 0.85em;
		font-weight: 500;
		text-decoration: none;
		white-space: nowrap;
		flex-shrink: 0;
		transition: opacity 0.1s;
	}

	.new-btn:hover {
		opacity: 0.85;
		text-decoration: none;
	}

	.header-separator {
		height: 1px;
		background: var(--border);
		margin-top: var(--space-2);
	}

	.quick-create {
		margin-top: var(--space-3);
	}

	.quick-create-input {
		width: 100%;
		padding: var(--space-3) var(--space-4);
		background: var(--bg-secondary);
		border: 1px solid var(--accent-blue);
		border-radius: var(--radius);
		color: var(--text-primary);
		font-size: 0.95em;
		outline: none;
		transition: border-color 0.15s;
	}

	.quick-create-input::placeholder {
		color: var(--text-muted);
	}

	.quick-create-input:focus {
		border-color: var(--accent-blue);
		box-shadow: 0 0 0 2px color-mix(in srgb, var(--accent-blue) 15%, transparent);
	}

	/* Save view button */
	/* Saved views tabs */
	.saved-view-delete {
		display: none;
		font-size: 1.1em;
		line-height: 1;
		color: var(--text-muted);
		cursor: pointer;
		padding: 0 6px;
		border: none;
		background: none;
		border-radius: var(--radius-sm);
		flex-shrink: 0;
	}

	/* Revealed on row hover/focus (was tab-hover in the old saved-views bar). */
	.saved-view-row:hover .saved-view-delete,
	.saved-view-row:focus-within .saved-view-delete {
		display: inline-flex;
	}

	.saved-view-delete:hover {
		color: var(--text-primary);
		background: var(--bg-tertiary);
	}

	/* Pin icon on the default saved view (TASK-1366). */
	.saved-view-default {
		font-size: 0.75em;
		line-height: 1;
		opacity: 0.85;
	}

	/*
		"Make default" affordance, only rendered when a saved view is
		active. Visually subordinate to the tabs themselves — a small
		text button that flips to filled state when the current view is
		the persisted default.
	*/
	/* Save view form */
	.save-view-form {
		padding: var(--space-2) 0;
	}

	.save-view-input {
		width: 100%;
		max-width: 320px;
		padding: var(--space-2) var(--space-3);
		background: var(--bg-secondary);
		border: 1px solid var(--accent-blue);
		border-radius: var(--radius);
		color: var(--text-primary);
		font-size: 0.85em;
		outline: none;
		transition: border-color 0.15s;
	}

	.save-view-input::placeholder {
		color: var(--text-muted);
	}

	.save-view-input:focus {
		border-color: var(--accent-blue);
		box-shadow: 0 0 0 2px color-mix(in srgb, var(--accent-blue) 15%, transparent);
	}

	/* The header answers to its own column, which is narrow beside an open item
	   however wide the window is. */
	@media (min-width: 769px) {
		.page-header {
			container: collection-header / inline-size;
		}
	}
	@container collection-header (max-width: 440px) {
		.title-row {
			gap: var(--space-2);
		}
		/* Every control on one row: tighter gaps, and New is its icon (its
		   accessible name is the aria-label). */
		.header-actions {
			position: relative;
			gap: var(--space-1);
		}
		.view-dd-trigger {
			padding-inline: var(--space-2);
		}
		.view-dd-label {
			max-width: 5em;
		}
		.new-btn {
			padding-inline: var(--space-3);
		}
		.new-btn-label {
			display: none;
		}
		/* These two menus are wider than the room to the left of their buttons,
		   and the column clips them: open them from the row's left edge. */
		.sort-anchor,
		.header-actions :global(div.quick-actions-menu) {
			position: static;
		}
		.sort-anchor > :global(.menu-panel),
		.header-actions :global(.quick-actions-menu > .menu-panel) {
			left: 0;
			right: auto;
		}
	}

	@media (max-width: 768px) {
		/* The collection name now lives in the persistent top bar
		   (MobileContextBar, IDEA-1835) — drop the duplicate in-page heading
		   but keep the view controls in the row. */
		.title-row h1 {
			display: none;
		}

		/* With the h1 hidden and the realtime badge moved into .header-actions
		   (IDEA-2297), .title-group has no rendered children — but a 0-height
		   flex item still collects .title-row's 12px column gap, which was the
		   last of the wasted row. Take it out of layout entirely. */
		.title-group {
			display: none;
		}

		.title-row {
			flex-direction: column;
			align-items: flex-start;
			gap: var(--space-3);
		}

		.header-actions {
			width: 100%;
			justify-content: flex-start;
			/* 4px instead of 12px between controls. The six controls total
			   ~255px, so at 360px (a very common Android width) the content
			   column has ~56px left — not enough for the dot plus its inset
			   plus 12px gaps, and the dot wrapped onto a second line,
			   re-creating the wasted row IDEA-2297 removed. Six gaps × 8px
			   saved keeps the bar on one line down to ~340px. */
			gap: var(--space-1);
		}

		/* Touch targets (TASK-2244): every strip control is
		   at least 44x44 here, VISIBLY. A transparent hit area on a 28px bordered
		   button would overlap its neighbour 4px away, so a tap in the gap would
		   be ambiguous; the buttons themselves grow. Desktop keeps 28px, and the
		   e2e pins both. */
		.view-chip,
		.new-btn,
		.toolbar-icon-btn,
		.header-actions :global(.quick-actions-menu > .trigger-btn) {
			height: 44px;
			min-width: 44px;
		}
		.toolbar-icon-btn {
			width: 44px;
		}

		.new-btn-label {
			display: none;
		}

	}

	/* Share button */
	/* Edit collection button */
</style>
