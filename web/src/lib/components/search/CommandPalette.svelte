<script lang="ts" module>
	// TASK-5099: "All workspaces" is the default and `in:` narrows, so the
	// scope toggle's stored preference is dead. Removed once per load.
	if (typeof window !== 'undefined') {
		try {
			window.localStorage.removeItem('pad-search-all-workspaces');
		} catch {
			// Storage disabled: nothing was stored either.
		}
	}
</script>

<script lang="ts">
	import { untrack, tick } from 'svelte';
	import { goto } from '$app/navigation';
	import { api, isNetworkUnreachable } from '#lib/api/client.ts';
	import { uniqueBy } from '#lib/utils/unique.ts';
	import { statusColor } from '#lib/utils/fieldColors.ts';
	import { snippetSegments, windowSnippet, type SnippetSegment } from '#lib/utils/snippetSegments.ts';
	import { canPersistWorkspace } from '#lib/stores/workspacePersistence.ts';
	import { storeWorkspaceName } from '#lib/stores/workspaceScope.svelte.ts';
	import { workspaceStore } from '#lib/stores/workspace.svelte.ts';
	import { collectionStore } from '#lib/stores/collections.svelte.ts';
	import { categoricalValueFor } from '#lib/collections/categoricalFieldValue.ts';
	import { localIndex } from '#lib/stores/localIndex.svelte.ts';
	import { localSearch, parseSearchQuery, parseGoToTarget } from '#lib/stores/localSearch.svelte.ts';
	import { uiStore } from '#lib/stores/ui.svelte.ts';
	// Importing the store here loads it at app start (the root layout mounts
	// the palette), so its identity and workspace-write listeners are live
	// before the first item is opened.
	import { EMPTY_RECENTS, recentItems, type RecentItem } from '#lib/stores/recentItems.svelte.ts';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import { toastStore } from '#lib/stores/toast.svelte.ts';
	import { ESCAPE_PRIORITY, runTopEscape, topEscapePriority } from '#lib/stores/escapeStack.ts';
	import {
		parsePaletteQuery,
		removeToken,
		removeTokenAt,
		resolveStatus,
		setToken,
		statusLabel,
		type PaletteQuery,
		type PaletteToken,
	} from './paletteQuery';
	import SearchFilterPanel, {
		type FilterSection,
		type FilterSectionId,
		type SortMode,
	} from './SearchFilterPanel.svelte';
	import {
		reselectAfterAppend,
		resultAnnouncement,
		matchMarker,
		workspaceLabel,
		collectionChipLabel,
		localStatusFactor,
		localIsTerminal,
		sortLocalResults,
		numberGroup,
		touchLabel,
		type PaletteResult
	} from './groupResults';
	import type {
		SearchFacets,
		SearchFilters,
		Collection,
		Item,
		ItemIndexRow,
	} from '#lib/types/index.ts';
	import { getFieldValue, itemUrlId, formatItemRef } from '#lib/types/index.ts';
	import { relativeTime } from '#lib/utils/markdown.ts';
	import { fieldMatches } from '#lib/fields/fieldShape.ts';
	import StaleBodyDot from '#lib/components/common/StaleBodyDot.svelte';
	import { isBodyStale } from '#lib/items/staleBody.ts';
	import { backdropDismiss } from '#lib/utils/backdropDismiss.ts';
	import { createFocusReturn } from '#lib/a11y/focusReturn.ts';
	import { coveredPage } from '#lib/stores/coveredPage.svelte.ts';
	import { paneFocusables, nextTrapTarget } from '#lib/collections/paneFocus.ts';
	import { isBlockedByModal } from '#lib/a11y/viewerBackdrop.ts';

	const RECENT_SEARCHES_KEY = 'pad-recent-searches';
	const MAX_RECENT = 10;
	// The empty palette shows this many of each (TASK-5099).
	const MAX_RECENT_SHOWN = 3;
	const MAX_VIEWED_SHOWN = 8;
	const PAGE_SIZE = 20;
	// Cross-workspace results merged from N ready workspaces — cap the
	// fan-out so an extreme power user with 50 hydrated workspaces
	// doesn't pay a 50× O(matching-docs) cost per keystroke. 20 is the
	// max display anyway (PAGE_SIZE), but pulling the top 60 across
	// workspaces (20 each from top 3) gives enough headroom for the
	// merge step to keep representative coverage. PLAN-1343 / TASK-1365.
	const LOCAL_PER_WS_LIMIT = 20;
	// Below this many local hits, fire a supplementary server FTS query so
	// matches that live only in the rich-text body (which the local index
	// deliberately excludes) still surface. TASK-2008.
	const CONTENT_SEARCH_THRESHOLD = 5;

	// Augmented result — adds the source workspace so cross-workspace
	// navigation lands on the right URL. Server results carry it
	// (TASK-3604); local results are tagged from `workspaceStore.workspaces`.
	// When absent (an older server), `selectResult` falls back to
	// `workspaceStore.current`.
	interface AugmentedSearchResult extends PaletteResult {
		workspace?: { slug: string; name?: string; owner_username: string };
	}

	interface WorkspaceRef {
		slug: string;
		name?: string;
		owner_username: string;
	}

	// The typed query is the palette's only filter state (TASK-5099): the
	// Filter panel writes tokens into it and the summary line renders them.
	// Sort is the one setting outside it; it resets on every open.
	let query = $state('');
	let sortMode = $state<SortMode>('relevance');
	let results = $state<AugmentedSearchResult[]>([]);
	let total = $state(0);
	// The local list was capped: `total` is then what is shown, not how many
	// matched (TASK-3604). Set only by the local paths; cleared on every
	// other dispatch.
	let localCapped = $state(false);
	let facets = $state<SearchFacets | undefined>(undefined);
	// -1 means "no result armed". The user must press an arrow key (or type a
	// bare number) before Enter will navigate. See BUG-864.
	let selectedIdx = $state(-1);
	let loading = $state(false);
	let loadingMore = $state(false);
	let searchTimeout: ReturnType<typeof setTimeout>;
	let inputEl = $state<HTMLInputElement>();

	// Supplementary "Matches in content" section (TASK-2008). The local
	// MiniSearch index covers title/ref/tags/fields but NOT the rich-text
	// body, so on the local path a query that only matches an item's
	// content shows nothing. When local hits are sparse we fire a
	// debounced server FTS query (which greps content) and render the
	// extra hits below the local results. Scoped to the current workspace
	// only — a single network round-trip, not one-per-ready-workspace.
	let contentResults = $state<AugmentedSearchResult[]>([]);
	let contentLoading = $state(false);
	// TASK-3587: a search that could not finish is not "No results". Each
	// flag is set by its request's failure and cleared by the next dispatch,
	// so a network blip reads as an error with Retry, never as lost data.
	let searchFailed = $state(false);
	let contentFailed = $state(false);
	let loadMoreFailed = $state(false);
	// TASK-5099: the server search failed and the list shows local matches
	// from this many loaded workspaces instead. 0 when not offline.
	let offlineFrom = $state(0);
	let contentSearchTimeout: ReturnType<typeof setTimeout>;
	// Monotonic token: every dispatch (or clear) bumps it so an in-flight
	// supplementary fetch that lands after the query moved on is dropped.
	let contentReqId = 0;

	// Filter panel (TASK-5099).
	const FILTER_PANEL_ID = 'cp-filter-panel';
	let filterOpen = $state(false);
	let filterBtnEl = $state<HTMLButtonElement>();
	let summaryEl = $state<HTMLElement>();
	// "Sticky lists" (DESIGN 1.8): facets are counted AFTER the filters, so
	// once `status:open` is applied the response's statuses hold only `open`.
	// Each list keeps the values from the last response that did not filter
	// that dimension; counts come from the current response only.
	let stickyWorkspaces = $state<string[]>([]);
	let stickyCollections = $state<string[]>([]);
	let stickyStatuses = $state<string[]>([]);

	// Recent searches
	let recentSearches = $state<string[]>(loadRecentSearches());

	// Recently viewed (TASK-5110). The list is synced with the server, so an
	// answer can land while the palette is open. Everything here that reads it
	// (the empty list, the number group's order and ages, Enter's own lookup)
	// reads this one copy, taken on open, so what Enter opens never changes
	// under the user.
	let recents = $state.raw(EMPTY_RECENTS);
	// Which copy is showing; an answer asked for by an earlier one is ignored.
	let recentsTurn = 0;

	// Before the palette renders, and again if the signed-in user changes while
	// it is open, so one user's list never stays up for the next.
	$effect.pre(() => {
		const open = uiStore.searchOpen;
		void authStore.userId;
		untrack(() => showRecents(open));
	});

	function showRecents(open: boolean) {
		const turn = ++recentsTurn;
		recents = open ? recentItems.snapshot() : EMPTY_RECENTS;
		selectedIdx = -1;
		if (!open) return;
		// The answer replaces the copy once, and only while nothing is typed or
		// armed. Otherwise it shows at the next open.
		void recentItems.refresh().then((answered) => {
			if (answered && turn === recentsTurn && emptyQuery && selectedIdx < 0) recents = recentItems.snapshot();
		});
	}

	async function clearRecentItems() {
		const turn = recentsTurn;
		try {
			await recentItems.clear();
		} catch {
			toastStore.show("Couldn't clear recently viewed.", 'error');
			return;
		}
		if (turn !== recentsTurn) return;
		const cleared = recentItems.snapshot();
		if (!emptyQuery) {
			// A number is typed: the order on screen, and so what Enter opens,
			// stays until the next open. Only the list goes.
			recents = { ...recents, items: cleared.items };
			return;
		}
		const gone = viewedRows.length;
		recents = cleared;
		// An armed recent search stays armed; an armed viewed row is gone.
		if (selectedIdx >= 0) selectedIdx = selectedIdx < gone ? -1 : selectedIdx - gone + viewedRows.length;
	}

	function paletteContext() {
		return {
			workspaces: workspaceStore.workspaces.map((w) => ({ slug: w.slug, name: w.name ?? '' })),
			currentSlug: workspaceStore.current?.slug ?? null,
		};
	}

	function parseQuery(raw: string): PaletteQuery {
		return parsePaletteQuery(raw, paletteContext());
	}

	let pq = $derived(parseQuery(query));
	let emptyQuery = $derived(!query.trim());
	let filterCount = $derived(
		(pq.workspace ? 1 : 0) +
			(pq.collection ? 1 : 0) +
			(pq.status ? 1 : 0) +
			(pq.includeArchived ? 1 : 0) +
			(pq.nonTerminal ? 1 : 0),
	);
	// The summary line lists every token but one still being typed.
	let summaryTokens = $derived(pq.tokens.filter((t) => t.state !== 'incomplete'));

	// Number group (TASK-5099): a bare number or a ref (the residual after the
	// filter tokens, so `260 in:pad` is a go-to inside one workspace).
	let goTo = $derived(parseGoToTarget(pq.text));
	let numberRows = $derived(goTo ? numberGroup(results, goTo, recents) : []);
	let textRows = $derived(numberRows.length ? results.filter((r) => !numberRows.includes(r)) : results);
	let numberWorkspaces = $derived(new Set(numberRows.map((r) => r.workspace?.slug ?? '')).size);

	// Derived: flat index list for keyboard navigation and
	// aria-activedescendant: the number group, then the other results, then
	// content matches (TASK-2008). Server rows are never reordered beyond
	// lifting the number group out.
	let flatResults = $derived([...numberRows, ...textRows, ...contentResults]);

	// The empty palette: recently viewed items, then recent searches.
	let viewedRows = $derived(emptyQuery ? recents.items.slice(0, MAX_VIEWED_SHOWN) : []);
	let searchRows = $derived(emptyQuery ? recentSearches.slice(0, MAX_RECENT_SHOWN) : []);

	// ARIA COMBOBOX (TASK-2234, audit C8/C45), mirroring GraphToolbar's: the
	// input controls the listbox(es) on screen and points at the selected
	// option with aria-activedescendant, so a screen reader hears what the
	// arrows select and what Enter will open. With an empty query the
	// recently viewed items and recent searches are the listboxes, and the
	// arrows and Enter work on them too.
	const LISTBOX_ID = 'cp-listbox';
	const VIEWED_LISTBOX_ID = 'cp-listbox-viewed';
	const RECENTS_LISTBOX_ID = 'cp-listbox-recents';
	const ENTER_HINT_ID = 'cp-enter-hint';
	let showingResults = $derived(flatResults.length > 0 || contentLoading);
	let navCount = $derived(emptyQuery ? viewedRows.length + searchRows.length : flatResults.length);
	let comboboxControls = $derived(
		emptyQuery
			? [viewedRows.length ? VIEWED_LISTBOX_ID : '', searchRows.length ? RECENTS_LISTBOX_ID : '']
					.filter(Boolean)
					.join(' ') || undefined
			: showingResults
				? LISTBOX_ID
				: undefined
	);
	let activeDescendant = $derived(
		selectedIdx < 0
			? undefined
			: emptyQuery
				? selectedIdx < viewedRows.length
					? `cp-viewed-${selectedIdx}`
					: selectedIdx < navCount
						? `cp-recent-${selectedIdx - viewedRows.length}`
						: undefined
				: selectedIdx < flatResults.length
					? `cp-opt-${selectedIdx}`
					: undefined
	);
	// What Enter opens while a number query is showing: the arrowed row, else
	// the number group's top row. The `↵` badge is aria-hidden; the input's
	// description says it instead.
	let enterTarget = $derived(
		numberRows.length ? (selectedIdx >= 0 ? flatResults[selectedIdx] : numberRows[0]) : undefined
	);
	let enterHint = $derived(
		enterTarget
			? `Enter opens ${formatItemRef(enterTarget.item) ?? enterTarget.item.title} in ${rowWorkspaceName(enterTarget)}`
			: ''
	);

	// The filter-only hint (DESIGN 1.2): "Type to search in pad, status Open".
	let filterHint = $derived.by(() => {
		const phrase = scopePhrase(pq);
		if (!phrase) return 'Type to search';
		return phrase.startsWith('in ') ? `Type to search ${phrase}` : `Type to search: ${phrase}`;
	});

	// What the live region says (DESIGN 1.6): the count and the scope, the
	// number group's reach, the offline fallback, and unknown-token warnings.
	// Content matches are results too: a body-only match has a local total
	// of 0, so nothing is said until the content search answers.
	let announcement = $derived.by(() => {
		if (searchFailed && !loading) return "Search couldn't finish.";
		if (emptyQuery) return '';
		const parts: string[] = [];
		if (!pq.text.trim()) {
			parts.push(filterHint);
		} else if (loading || contentLoading) {
			return '';
		} else if (goTo && numberRows.length) {
			parts.push(`Item ${goTo.ref ?? goTo.num} in ${numberWorkspaces} workspace${numberWorkspaces === 1 ? '' : 's'}`);
		} else {
			const scope = scopeList(pq);
			const count = resultAnnouncement(query, false, false, total + contentResults.length);
			parts.push(scope ? `${count}, filtered to ${scope}` : count);
		}
		if (offlineFrom) parts.push(offlineText(offlineFrom));
		for (const t of summaryTokens) if (t.state === 'unknown') parts.push(tokenWarning(t));
		return parts.join('. ');
	});

	let panelSections = $derived(buildSections());
	let panelExample = $derived(
		pq.tokens.filter((t) => t.state === 'applied').map((t) => t.raw).join(' ') || 'in: is: status:'
	);

	/*
		TASK-2235: the palette is a dialog. It keeps its own element rather than
		the Modal primitive's native showModal. TASK-5099: on a phone it is a
		full-screen sheet (input at the top, Cancel) rather than a sheet docked
		above the bottom nav, so it is aria-modal everywhere and Tab stays
		inside it. Focus returns to whatever opened it.
	*/
	let paletteEl = $state<HTMLElement>();
	const focusReturn = createFocusReturn();
	$effect(() => () => void tick().then(() => focusReturn.restore()));

	// The page behind leaves the screen-reader tree while the palette is open
	// (TASK-3520). It covers the bottom nav too (TASK-5099).
	$effect(() => {
		if (!uiStore.searchOpen) return;
		return coveredPage.enter({ keepBottomNav: false });
	});

	function handleWindowKeydown(e: KeyboardEvent) {
		if (!uiStore.searchOpen || !paletteEl) return;
		if (isBlockedByModal(paletteEl, e)) return;
		// Escape from INSIDE the palette is handleKeydown's (on the palette
		// element). This covers focus that has escaped it.
		if (e.key === 'Escape') {
			if (e.repeat || paletteEl.contains(document.activeElement)) return;
			e.preventDefault();
			uiStore.closeSearch();
			return;
		}
		if (e.key !== 'Tab') return;
		const target = nextTrapTarget(paneFocusables(paletteEl), document.activeElement, e.shiftKey, paletteEl);
		if (target) {
			e.preventDefault();
			target.focus({ preventScroll: true });
		}
	}

	$effect(() => {
		if (uiStore.searchOpen) {
			focusReturn.save();
			requestAnimationFrame(() => inputEl?.focus());
		} else {
			// After a tick (TASK-3520): the trigger may be in a region the
			// palette made inert, where focus() silently does nothing.
			void tick().then(() => focusReturn.restore());
			query = '';
			results = [];
			total = 0;
			facets = undefined;
			selectedIdx = -1;
			sortMode = 'relevance';
			loading = false;
			filterOpen = false;
			offlineFrom = 0;
			stickyWorkspaces = [];
			stickyCollections = [];
			stickyStatuses = [];
			// Clear content-search state with UNCONDITIONAL writes only —
			// this runs inside a $effect, so reading `contentResults` here
			// (as clearContentSearch does) would register it as a tracked
			// dependency and self-invalidate the effect (CONVE-1688). The
			// other call sites are reached via `untrack(() => doSearch())`,
			// where the guarded read is safe.
			clearTimeout(contentSearchTimeout);
			contentReqId++;
			contentResults = [];
			contentLoading = false;
		}
	});

	/*
		Body-scroll lock while the palette is open (TASK-1124 follow-up).
		Prevents the page underneath from scrolling — both for general
		modal-correctness reasons and so the underlying page's sticky
		elements can't shift into view behind the overlay.

		Critical: only lock `overflow`, NOT `touch-action`. Setting
		`touch-action: none` on body kills scrolling on every descendant
		too — touches starting on .results would walk up the ancestor
		chain, find `none` on body, and the browser refuses to scroll
		ANY element. `overflow: hidden` alone is enough to stop body
		scroll while leaving child overflow:auto regions scrollable.
	*/
	$effect(() => {
		if (!uiStore.searchOpen) return;
		const prevOverflow = document.body.style.overflow;
		document.body.style.overflow = 'hidden';
		return () => {
			document.body.style.overflow = prevOverflow;
		};
	});

	/** The stored status values the palette knows: the sticky list and the current facets. */
	function knownStatuses(): string[] {
		return [...stickyStatuses, ...Object.keys(facets?.statuses ?? {})];
	}

	// `p` is the query the caller parsed for its request, so the filters and
	// the text it sends come from the same query, not from whatever the input
	// holds when this runs (BUG-3709). Every filter comes from a token:
	// `in:` the workspace (none means every workspace the caller may see,
	// TASK-3604 / TASK-4805), `is:`/`coll:` the collection (BUG-3709),
	// `status:` the status, `is:archived` include_archived (TASK-2864),
	// `is:open` non_terminal (TASK-5111, ANDed with `status:`). An
	// explicit wsSlug (the content search) scopes to it. The server compares
	// a status exactly, so the typed one is mapped onto the known stored value
	// it names (`status:In-Progress` sends `in-progress`), else sent as typed.
	function buildFilters(p: PaletteQuery, offset = 0, wsSlug?: string): SearchFilters {
		const filters: SearchFilters = {
			workspace: wsSlug ?? p.workspace ?? undefined,
			limit: PAGE_SIZE,
			offset
		};
		if (p.collection) filters.collection = p.collection;
		if (p.status) filters.status = resolveStatus(p.status, knownStatuses());
		if (p.includeArchived) filters.includeArchived = true;
		if (p.nonTerminal) filters.nonTerminal = true;
		if (sortMode === 'updated_at') filters.sort = 'updated_at';
		return filters;
	}

	/**
	 * Materialize a localSearch `{ id, score }[]` hit list into the
	 * SearchResult shape consumed by the palette template. Drops hits
	 * whose row has fallen out of `localIndex` (stale rebuild race) and
	 * tags each result with its source workspace so cross-workspace
	 * navigation works. TASK-1365. A hit that is the go-to target is
	 * marked as a ref match, as the server marks its direct hits, so the
	 * number group holds it (TASK-5099). `collections` is the list of `ws`
	 * itself: it ranks done and abandoned rows below open ones.
	 */
	function materializeLocalHits(
		ws: WorkspaceRef,
		hits: { id: string; score: number }[],
		target: ReturnType<typeof parseGoToTarget>,
		collections: Collection[],
	): AugmentedSearchResult[] {
		const out: AugmentedSearchResult[] = [];
		for (const h of hits) {
			const row = localIndex.findByIdOrSlug(ws.slug, h.id);
			if (!row) continue;
			// `Item` widens `ItemIndexRow` by adding `content` (always ''
			// since the local index doesn't carry the rich-text body).
			// The CommandPalette only reads title/fields/ref/etc., so an
			// empty content body is fine — and matches the same widening
			// pattern the collection page uses at TASK-1357.
			const item: Item = { ...(row as ItemIndexRow), content: '', content_state: undefined } as Item;
			const result: AugmentedSearchResult = {
				item,
				snippet: '',
				rank: h.score * localStatusFactor(item, collections),
				workspace: { slug: ws.slug, name: ws.name, owner_username: ws.owner_username },
			};
			if (
				target &&
				item.item_number === target.num &&
				(!target.ref || formatItemRef(item)?.toUpperCase() === target.ref)
			) {
				result.matched_in = 'ref';
			}
			out.push(result);
		}
		return out;
	}

	/**
	 * The workspaces whose local index is `'ready'`: the current one first,
	 * then every other. Non-ready workspaces are not included — triggering a
	 * bootstrap from the palette would be surprising.
	 */
	function loadedWorkspaces(): WorkspaceRef[] {
		const out: WorkspaceRef[] = [];
		const current = workspaceStore.current;
		if (current && localIndex.bootstrapStateFor(current.slug) === 'ready') {
			out.push({ slug: current.slug, name: current.name, owner_username: current.owner_username ?? '' });
		}
		for (const ws of workspaceStore.workspaces) {
			if (current && ws.slug === current.slug) continue;
			if (localIndex.bootstrapStateFor(ws.slug) !== 'ready') continue;
			out.push({ slug: ws.slug, name: ws.name, owner_username: ws.owner_username ?? '' });
		}
		return out;
	}

	/**
	 * Search the local index of `ready` workspaces with the query's filters.
	 * Merged by score descending — ties broken by `updated_at DESC`.
	 *
	 * Per-workspace limit: with a status or `is:open` filter we expand the
	 * per-workspace pull so the post-fetch filter (it walks the parsed `fields`
	 * blob after materialization) has headroom to find matches outside the
	 * top 20. "Recent" widens it the same way: the index returns its top hits
	 * by SCORE, and sorting only those by date would hide a newer match
	 * ranked below the cut. Past the wider cut, `capped` marks the list
	 * incomplete.
	 *
	 * The list is truncated to PAGE_SIZE * 2. The caller sets `total` to the
	 * shown length so "Load more" stays hidden — loadMore hits the server,
	 * which would inject scope-mismatched rows into a local list.
	 *
	 * `collectionsFor` gives the ranking and `is:open` each row's OWN
	 * workspace's collections. The default, the live list, is only the
	 * current workspace's; a caller searching other workspaces passes their
	 * cached lists (TASK-5111).
	 */
	function searchLocal(
		ready: WorkspaceRef[],
		p: PaletteQuery,
		text: string,
		collectionsFor: (wsSlug: string) => Collection[] = () => collectionStore.collections,
	): { rows: AugmentedSearchResult[]; capped: boolean } {
		const perWsLimit = p.status || p.nonTerminal || sortMode === 'updated_at'
			? LOCAL_PER_WS_LIMIT * 5
			: LOCAL_PER_WS_LIMIT;
		const target = parseGoToTarget(text);
		const merged: AugmentedSearchResult[] = [];
		let perWsCapped = false;
		for (const ws of ready) {
			const hits = localSearch.search(ws.slug, text, {
				collection: p.collection ?? undefined,
				includeArchived: p.includeArchived,
				limit: perWsLimit,
			});
			if (hits.length >= perWsLimit) perWsCapped = true;
			merged.push(...materializeLocalHits(ws, hits, target, collectionsFor(ws.slug)));
		}
		const sorted = sortLocalResults(merged, sortMode);
		// Resolved as the server path resolves it, with the hits' own stored
		// values as known values too (facets are server-only), then compared
		// exactly, as the server compares.
		const status = p.status
			? resolveStatus(p.status, [
					...knownStatuses(),
					...sorted.map((r) => getFieldValue(r.item, 'status')).filter((v): v is string => typeof v === 'string'),
				])
			: null;
		let filtered = status
			? sorted.filter((r) => fieldMatches(getFieldValue(r.item, 'status'), status))
			: sorted;
		// `is:open`: the server's non_terminal rule, mirrored (TASK-5111).
		if (p.nonTerminal) {
			filtered = filtered.filter((r) => !localIsTerminal(r.item, collectionsFor(r.workspace?.slug ?? '')));
		}
		const rows = filtered.slice(0, PAGE_SIZE * 2);
		// The local list is cut twice: per workspace and overall. Either cut
		// means more matches exist than are shown (TASK-3604).
		return { rows, capped: filtered.length > rows.length || perWsCapped };
	}

	/**
	 * The server search failed: when any workspace's index is loaded, show
	 * local matches from the loaded workspaces (narrowed by `in:`) under an
	 * Offline banner instead of an error (TASK-5099, DESIGN Q4). Returns
	 * false when nothing is loaded, leaving the TASK-3587 error state.
	 *
	 * The ranking (TASK-5118) and `is:open` (TASK-5111) judge each row by its
	 * own workspace's collections: the live list when it is that workspace's,
	 * else the durable per-workspace cache (TASK-2946), read without a request.
	 * A workspace with no usable cache gets an empty list, so its rows fall
	 * back to `status` and the default words, as an unknown collection does.
	 * The lists are loaded for every offline search. The read is async, so
	 * `isCurrent` is asked again after it: true without touching state when a
	 * newer dispatch owns the list.
	 */
	async function showOffline(p: PaletteQuery, text: string, isCurrent: () => boolean): Promise<boolean> {
		const ready = loadedWorkspaces().filter((ws) => !p.workspace || ws.slug === p.workspace);
		if (ready.length === 0) return false;
		const byWs = new Map<string, Collection[]>();
		await Promise.all(
			ready.map(async (ws) => {
				const list = collectionStore.collectionsAreFreshFor(ws.slug)
					? collectionStore.collections
					: await collectionStore.cachedCollections(ws.slug).catch(() => null);
				byWs.set(ws.slug, list ?? []);
			}),
		);
		if (!isCurrent()) return true;
		const local = searchLocal(ready, p, text, (slug) => byWs.get(slug) ?? []);
		results = local.rows;
		total = results.length;
		localCapped = local.capped;
		facets = undefined;
		selectedIdx = -1;
		offlineFrom = ready.length;
		return true;
	}

	function rememberFacets(p: PaletteQuery, f: SearchFacets | undefined) {
		if (!f) return;
		const byCount = (o?: Record<string, number>) =>
			o ? Object.entries(o).sort((a, b) => b[1] - a[1]).map(([k]) => k) : null;
		if (!p.workspace) {
			const w = byCount(f.workspaces);
			if (w) stickyWorkspaces = w;
		}
		if (!p.collection) {
			const c = byCount(f.collections);
			if (c) stickyCollections = c;
		}
		if (!p.status) {
			const s = byCount(f.statuses);
			if (s) stickyStatuses = s;
		}
	}

	// The query, sort and workspace doSearch last ran for. A plain let: no effect reads it.
	let searchedFor = '';

	function doSearch() {
		clearTimeout(searchTimeout);
		searchFailed = false;
		contentFailed = false;
		loadMoreFailed = false;
		localCapped = false;
		offlineFrom = 0;
		const trimmed = query.trim();
		const searchKey = `${workspaceStore.current?.slug ?? ''}\n${sortMode}\n${trimmed}`;
		const edited = searchKey !== searchedFor;
		searchedFor = searchKey;
		const p = parseQuery(trimmed);
		const text = p.text.trim();
		if (!text) {
			// Nothing typed, or filter tokens only: /search requires `q`, so
			// nothing is sent (as `is:archived` alone never sent anything,
			// TASK-2864). The list shows the empty state or the hint.
			results = [];
			total = 0;
			facets = undefined;
			selectedIdx = -1;
			loading = false;
			clearContentSearch();
			return;
		}

		const parsed = parseSearchQuery(text);
		const currentSlug = workspaceStore.current?.slug;
		// The local index answers only a query scoped to the current
		// workspace (`in:here` or `in:<its slug>`) once that index is
		// loaded. Everything else asks the server, which searches every
		// workspace the caller may see, loaded here or not (TASK-3604,
		// TASK-5099). `body:` / `content:` queries always ask the server:
		// the local index does not hold the rich-text body.
		//
		// CRITICAL: the readiness read happens only for an eligible query,
		// and doSearch runs untracked, so it adds no reactive dependency
		// (TASK-1365).
		const scopedHere = !parsed.body && !!currentSlug && p.workspace === currentSlug;
		const currentReady = scopedHere && localIndex.bootstrapStateFor(currentSlug!) === 'ready';

		if (!currentReady) {
			// The server result set already greps content, so there's no
			// separate "Matches in content" section on this path — drop any
			// stale one. TASK-2008.
			clearContentSearch();
			loading = true;
			// The rows on screen answer the previous query until the new ones
			// land, so Enter must not open one armed before the edit. A re-run
			// for the same query (the workspace list loaded, say) keeps it.
			if (edited) selectedIdx = -1;
			// Snapshot what determines the request at dispatch time: the
			// query text (every filter is in it) and the sort. The current
			// workspace too, since `in:here` resolves against it. An
			// `in:here` request went to the server only because the index
			// was cold; once it is ready the local path owns the answer, so
			// readiness is read LIVE.
			const snapshotQuery = trimmed;
			const snapshotSortMode = sortMode;
			const snapshotWsSlug = currentSlug;
			const isSameDispatch = () => {
				if (query.trim() !== snapshotQuery) return false;
				if (sortMode !== snapshotSortMode) return false;
				if (workspaceStore.current?.slug !== snapshotWsSlug) return false;
				if (!scopedHere) return true;
				return !(snapshotWsSlug && localIndex.bootstrapStateFor(snapshotWsSlug) === 'ready');
			};
			searchTimeout = setTimeout(async () => {
				try {
					// Bare `body:` / `content:` with no following text: a
					// no-op until the user keeps typing (TASK-1365).
					if (parsed.body && !parsed.text) {
						if (isSameDispatch()) {
							results = [];
							total = 0;
							facets = undefined;
						}
						return;
					}
					const serverQuery = parsed.body ? parsed.text : text;
					const resp = await api.search(serverQuery, buildFilters(p, 0));
					if (!isSameDispatch()) return;
					results = resp.results ?? [];
					total = resp.total ?? 0;
					facets = resp.facets;
					selectedIdx = -1;
					rememberFacets(p, resp.facets);
				} catch (err) {
					if (isSameDispatch()) {
						// Only an unreachable server falls back to the local
						// index. A server that answered with an error (400, 401,
						// 403, 5xx) keeps the error state, so a refusal is not
						// hidden behind local rows.
						if (!parsed.body && isNetworkUnreachable(err) && (await showOffline(p, text, isSameDispatch))) return;
						// The rows on screen belong to an earlier query; clearing
						// them is right, but the empty list must not read as "No
						// results" (TASK-3587).
						results = [];
						total = 0;
						facets = undefined;
						searchFailed = true;
					}
				} finally {
					if (isSameDispatch()) loading = false;
				}
			}, 200);
			return;
		}

		// Local synchronous path: the current workspace only.
		const current = workspaceStore.current!;
		const local = searchLocal(
			[{ slug: current.slug, name: current.name, owner_username: current.owner_username ?? '' }],
			p,
			text,
		);
		results = local.rows;
		total = results.length;
		localCapped = local.capped;
		// Facets are server-only.
		facets = undefined;
		selectedIdx = -1;
		loading = false;

		// The local index never carries the rich-text body, so a query
		// that only matches content wouldn't appear above. When local
		// hits are sparse, supplement with a server FTS query. TASK-2008.
		maybeRunContentSearch(trimmed, p, current.slug);
	}

	/**
	 * Fire a debounced, current-workspace-scoped server FTS query to
	 * surface body-content matches the local index can't see, and stash
	 * them in `contentResults` for the "Matches in content" section.
	 * Only runs when the local path yielded few hits — plenty of local
	 * matches means the body is unlikely to add signal worth a network
	 * round-trip per keystroke. Bare-digit "go to N" queries and
	 * single-char queries are skipped to avoid noise. TASK-2008.
	 */
	function maybeRunContentSearch(trimmed: string, p: PaletteQuery, wsSlug: string) {
		clearTimeout(contentSearchTimeout);
		const sparse = results.length < CONTENT_SEARCH_THRESHOLD;
		const text = p.text.trim();
		const bareDigit = /^\d+$/.test(text);
		if (!sparse || bareDigit || text.length < 2) {
			// Nothing to supplement — invalidate any in-flight fetch and
			// drop stale content matches.
			contentReqId++;
			if (contentResults.length) contentResults = [];
			contentLoading = false;
			return;
		}
		const myReqId = ++contentReqId;
		contentLoading = true;
		contentSearchTimeout = setTimeout(async () => {
			try {
				const resp = await api.search(text, buildFilters(p, 0, wsSlug));
				// Superseded by a newer dispatch, or the query moved on
				// while the request was in flight — discard.
				if (myReqId !== contentReqId || query.trim() !== trimmed) return;
				// Drop items already shown in the local result set so the
				// section is strictly additive (mostly body-only matches).
				const seen = new Set(results.map((r) => r.item.id || r.item.slug));
				contentResults = (resp.results ?? []).filter(
					(r) => !seen.has(r.item.id || r.item.slug),
				);
			} catch {
				// The local results above stay; the missing section says it
				// could not load rather than vanishing (TASK-3587).
				if (myReqId === contentReqId) {
					contentResults = [];
					contentFailed = true;
				}
			} finally {
				if (myReqId === contentReqId) contentLoading = false;
			}
		}, 250);
	}

	/** Run the current query again after a failed search (TASK-3587). */
	function retrySearch() {
		doSearch();
	}

	/** Cancel any pending supplementary content fetch and clear its state. */
	function clearContentSearch() {
		clearTimeout(contentSearchTimeout);
		contentReqId++; // invalidate any in-flight fetch
		if (contentResults.length) contentResults = [];
		contentLoading = false;
	}

	// Re-run the search whenever any tracked dependency changes:
	//   - `query` typed by the user (keystroke, recent search, a token the
	//     Filter panel or the summary line wrote) — every filter is in it
	//   - `sortMode`
	//   - the workspace list (an `in:` token may resolve once it loads)
	//   - for a query the local index answers (`in:here`), the current
	//     workspace's readiness and epoch (SSE-driven upserts / removes) —
	//     without this, an open-palette user wouldn't see freshly-created
	//     items. PLAN-1343 / TASK-1365.
	//
	// EXCEPTION: body queries and bare-digit queries never subscribe to the
	// local index (TASK-1365, BUG-1531): an SSE bump would re-fire doSearch
	// from offset 0 and wipe an in-flight `loadMore` append, and bare-digit
	// re-fires stacked into `effect_update_depth_exceeded`. Server queries
	// do not subscribe either: nothing local changes their answer.
	//
	// `doSearch` is called via `untrack` so its INTERNAL reads don't add
	// hidden tracked dependencies to this effect. The dependencies that
	// should re-fire it are the ones read explicitly below — nothing else.
	$effect(() => {
		if (!uiStore.searchOpen) return;
		void query;
		void sortMode;
		void workspaceStore.workspaces.length;
		// Track the current workspace slug unconditionally (BUG-1531):
		// `in:here` resolves against it, and an in-flight response for the
		// old workspace is dropped by `isSameDispatch()`.
		const currentSlug = workspaceStore.current?.slug;
		const p = parseQuery(query.trim());
		const text = p.text.trim();
		const parsed = text ? parseSearchQuery(text) : null;
		const isBareDigit = /^\d+$/.test(text);
		if (parsed && !parsed.body && !isBareDigit && currentSlug && p.workspace === currentSlug) {
			void localIndex.bootstrapStateFor(currentSlug);
			void localSearch.epoch(currentSlug);
		}
		untrack(() => doSearch());
	});

	async function loadMore() {
		if (loadingMore || results.length >= total) return;
		// Only the server path ever sets `total > results.length` — the
		// local paths pin them equal — so a `loadMore` always means
		// fetching another server page. Snapshot the dispatch scope
		// (the query text holds every filter) and bail if any of it has
		// shifted before the response lands.
		loadingMore = true;
		const snapshotQuery = query;
		const snapshotSortMode = sortMode;
		const snapshotWsSlug = workspaceStore.current?.slug;
		const p = parseQuery(query.trim());
		// Parse once and use the stripped query for the API call so
		// `body:foo` → page 2 sends `foo`, not the literal `body:foo`.
		// A bare `body:` / `content:` with no following text is a
		// no-op — there's nothing to load a second page of.
		const parsed = parseSearchQuery(p.text);
		if (parsed.body && !parsed.text) {
			loadingMore = false;
			return;
		}
		const serverQuery = parsed.body ? parsed.text : p.text;
		// One check for both outcomes: a page for a scope that has moved on
		// neither appends nor reports a failure (TASK-3599, retro of #2063).
		const scopeMoved = () =>
			query !== snapshotQuery ||
			sortMode !== snapshotSortMode ||
			workspaceStore.current?.slug !== snapshotWsSlug;
		try {
			const resp = await api.search(serverQuery, buildFilters(p, results.length));
			if (scopeMoved()) return;
			// An `in:here` page: if the current workspace hydrated while
			// the request was in flight, the local path has likely already
			// replaced `results`; appending server rows would inject
			// scope-mismatched results.
			if (
				!parsed.body &&
				!!snapshotWsSlug &&
				p.workspace === snapshotWsSlug &&
				localIndex.bootstrapStateFor(snapshotWsSlug) === 'ready'
			) {
				return;
			}
			const before = flatResults;
			// A row can come back on the next offset page when something was
			// written in between; a keyed group throws on the repeat (TASK-3539).
			results = uniqueBy([...results, ...(resp.results ?? [])], (r) => r.item.id || r.item.slug);
			selectedIdx = reselectAfterAppend(before, flatResults, selectedIdx);
			loadMoreFailed = false;
		} catch {
			// The results already shown stay (TASK-3587). A failure for a query
			// or workspace the palette has since left is not this list's.
			if (!scopeMoved()) loadMoreFailed = true;
		} finally {
			loadingMore = false;
		}
	}

	// ── Filter tokens (TASK-5099) ──────────────────────────────────────────

	/** A result row's workspace: its own name, else its slug, else the current one. */
	function rowWorkspaceName(r: AugmentedSearchResult): string {
		return (
			workspaceLabel(r, undefined, true) ??
			(workspaceStore.current?.name || workspaceStore.current?.slug || '')
		);
	}

	function typeLabel(slug: string): string {
		const fromResults = collectionChipLabel(slug, results);
		if (fromResults !== slug) return fromResults;
		return collectionStore.collections.find((c) => c.slug === slug)?.name ?? slug;
	}

	function typeIcon(slug: string): string | undefined {
		return (
			results.find((r) => r.item.collection_slug === slug && r.item.collection_icon)?.item.collection_icon ??
			(collectionStore.collections.find((c) => c.slug === slug)?.icon || undefined)
		);
	}

	function filterParts(p: PaletteQuery): { ws: string | null; rest: string[] } {
		return {
			ws: p.workspace ? storeWorkspaceName(p.workspace) : null,
			rest: [
				p.collection ? `type ${typeLabel(p.collection)}` : '',
				p.status ? `status ${statusLabel(p.status)}` : '',
				p.includeArchived ? 'including archived' : '',
				p.nonTerminal ? 'not done' : '',
			].filter(Boolean),
		};
	}

	/** "in pad, status Open": the applied filters, for the hint and No results. */
	function scopePhrase(p: PaletteQuery): string {
		const { ws, rest } = filterParts(p);
		return [ws ? `in ${ws}` : '', ...rest].filter(Boolean).join(', ');
	}

	/** "pad, status Open": the applied filters, for "filtered to …". */
	function scopeList(p: PaletteQuery): string {
		const { ws, rest } = filterParts(p);
		return [ws ?? '', ...rest].filter(Boolean).join(', ');
	}

	function tokenWarning(t: PaletteToken): string {
		if (t.reason === 'ambiguous') return `${t.raw} — matches ${(t.candidates ?? []).join(', ')}`;
		return `${t.raw} — no such workspace`;
	}

	/** How the summary line shows an applied token: a quiet word and the value. */
	function tokenView(t: PaletteToken): { word: string; value: string; name: string } {
		switch (t.kind) {
			case 'workspace': {
				const value = storeWorkspaceName(t.slug ?? t.value);
				return { word: 'in', value, name: `workspace ${value}` };
			}
			case 'collection': {
				const value = typeLabel(t.value);
				return { word: 'type', value, name: `type ${value}` };
			}
			case 'status': {
				const value = statusLabel(t.value);
				return { word: 'status', value, name: `status ${value}` };
			}
			case 'open':
				return { word: '', value: 'Not done', name: 'not done' };
			default:
				return { word: '', value: 'including archived', name: 'including archived' };
		}
	}

	function removerName(t: PaletteToken): string {
		if (t.state === 'replaced') return `Remove filter: ${t.raw} (replaced)`;
		if (t.state === 'unknown') return `Remove filter: ${t.raw}`;
		return `Remove filter: ${tokenView(t).name}`;
	}

	/**
	 * The summary line's ×: cut that token out of the input, keep the caret
	 * where it was, and move focus to the next remover (the input when it was
	 * the last).
	 */
	async function removeSummaryToken(i: number) {
		const t = summaryTokens[i];
		if (!t) return;
		const caret = inputEl?.selectionStart ?? query.length;
		const before = query;
		query = removeTokenAt(query, t.start, t.end);
		const removed = before.length - query.length;
		const nextCaret = caret >= t.end ? Math.max(0, caret - removed) : Math.min(caret, t.start);
		await tick();
		inputEl?.setSelectionRange(Math.min(nextCaret, query.length), Math.min(nextCaret, query.length));
		const removers = summaryEl?.querySelectorAll<HTMLButtonElement>('.summary-x');
		const next = removers?.[i];
		if (next) next.focus();
		else inputEl?.focus();
	}

	/** Remove every filter token; the free text stays. */
	function clearFilters() {
		let q = query;
		for (const kind of ['workspace', 'collection', 'status', 'archived', 'open'] as const) q = removeToken(q, kind);
		query = q;
		inputEl?.focus();
	}

	function searchAllWorkspacesInstead() {
		query = removeToken(query, 'workspace');
		inputEl?.focus();
	}

	// The panel's value for "This workspace". A colon cannot occur in a
	// slug, so a workspace slugged `here` keeps its own row and key.
	const THIS_WORKSPACE = ':here';

	function buildSections(): FilterSection[] {
		const cur = workspaceStore.current;
		const hasText = !!pq.text.trim();
		// Workspace: All, This workspace, then the workspaces with hits for
		// the current text by hit count, then the rest in membership order.
		const ranked = [
			...(hasText ? stickyWorkspaces : []),
			...Object.keys(facets?.workspaces ?? {}),
			...workspaceStore.workspaces.map((w) => w.slug),
		];
		const others = [...new Set(ranked)].filter((s) => s !== cur?.slug);
		const wsCounts = facets?.workspaces;
		const workspace: FilterSection = {
			id: 'workspace',
			label: 'Workspace',
			selected: pq.workspace === null ? null : pq.workspace === cur?.slug ? THIS_WORKSPACE : pq.workspace,
			options: [
				{ value: null, label: 'All workspaces' },
				...(cur
					? [{ value: THIS_WORKSPACE, label: `This workspace (${cur.name || cur.slug})`, count: wsCounts?.[cur.slug] }]
					: []),
				...others.map((slug) => ({ value: slug, label: storeWorkspaceName(slug), count: wsCounts?.[slug] })),
			],
		};
		// Type: the response's collections (merged across workspaces); with
		// none yet, the current workspace's collections.
		let collSlugs = [...stickyCollections, ...Object.keys(facets?.collections ?? {})];
		if (collSlugs.length === 0) collSlugs = collectionStore.collections.map((c) => c.slug);
		if (pq.collection && !collSlugs.includes(pq.collection)) collSlugs = [...collSlugs, pq.collection];
		const collection: FilterSection = {
			id: 'collection',
			label: 'Type',
			selected: pq.collection,
			options: [
				{ value: null, label: 'All types' },
				...[...new Set(collSlugs)].filter(Boolean).map((slug) => ({
					value: slug,
					label: typeLabel(slug),
					icon: typeIcon(slug),
					count: facets?.collections?.[slug],
				})),
			],
		};
		// A typed status selects the row the request sends, matched by
		// statusKey (`status:In-Progress` selects the stored `in-progress`).
		// A value no row holds, or one that matches several, gets its own row.
		let statuses = [...new Set(knownStatuses())].filter(Boolean);
		const statusSelected = pq.status ? resolveStatus(pq.status, statuses) : null;
		if (statusSelected !== null && !statuses.includes(statusSelected)) statuses = [...statuses, statusSelected];
		const status: FilterSection = {
			id: 'status',
			label: 'Status',
			selected: statusSelected,
			options: [
				{ value: null, label: 'Any status' },
				...statuses.map((v) => ({
					value: v,
					label: statusLabel(v),
					dot: statusColor(v),
					count: facets?.statuses?.[v],
				})),
			],
		};
		return [workspace, collection, status];
	}

	/** A pick in the panel writes its token into the query and applies at once. */
	function pickFilter(section: FilterSectionId, value: string | null) {
		query = setToken(query, section, value === THIS_WORKSPACE ? 'here' : value);
	}

	function closeFilter() {
		filterOpen = false;
		void tick().then(() => filterBtnEl?.focus());
	}

	function panelHolds(target: EventTarget | null): boolean {
		return target instanceof Node && !!document.getElementById(FILTER_PANEL_ID)?.contains(target);
	}

	function offlineText(n: number): string {
		return `Offline — showing matches from ${n} loaded workspace${n === 1 ? '' : 's'}`;
	}

	function scrollSelectedIntoView() {
		requestAnimationFrame(() => {
			const el = document.querySelector('.result.selected, .recent-item.selected');
			el?.scrollIntoView({ block: 'nearest' });
		});
	}

	async function handleKeydown(e: KeyboardEvent) {
		// The Filter panel handles its own keys: arrows move within a list,
		// and its Esc (already consumed) closes only the panel.
		if (panelHolds(e.target)) return;
		if (e.key === 'Escape' && e.defaultPrevented) return;
		if (e.altKey && e.code === 'KeyF') {
			// Alt+F / Option+F opens the Filter panel (matched on the key's
			// position: Option+F types "ƒ" on a Mac).
			e.preventDefault();
			filterOpen = true;
			return;
		}
		if (e.key === 'Escape') {
			// Consumed here (TASK-2235): the route's window keydown handlers
			// stand down for a defaultPrevented key. Without it they ran on
			// the same press and closed the item pane under the palette, and
			// the palette's role="dialog" could not stop that: the browser runs
			// microtasks between listeners, so Svelte had already removed the
			// palette before the route asked whether a dialog was open.
			e.preventDefault();
			// An open Filter panel takes the first Esc, whatever has focus.
			if (filterOpen && topEscapePriority() === ESCAPE_PRIORITY.searchFilterPanel) {
				runTopEscape(e);
				return;
			}
			uiStore.closeSearch();
		} else if (e.key === 'ArrowDown') {
			e.preventDefault();
			// From -1 ("nothing armed") this lands on 0, the first result, or
			// the first recent entry when the query is empty (TASK-2234).
			selectedIdx = Math.min(selectedIdx + 1, navCount - 1);
			scrollSelectedIntoView();
		} else if (e.key === 'ArrowUp') {
			e.preventDefault();
			// Clamp at 0 — once the user has armed a selection, ArrowUp
			// shouldn't deselect back to -1.
			if (navCount > 0) selectedIdx = Math.max(selectedIdx - 1, 0);
			scrollSelectedIntoView();
		} else if (e.key === 'Enter') {
			e.preventDefault();
			// Empty query: Enter opens the arrowed recently viewed item, or
			// reruns the arrowed recent search (TASK-2234, audit C45).
			if (emptyQuery) {
				if (selectedIdx < 0) return;
				if (selectedIdx < viewedRows.length) {
					openRecentItem(viewedRows[selectedIdx]);
					return;
				}
				const recent = searchRows[selectedIdx - viewedRows.length];
				if (recent !== undefined) useRecentSearch(recent);
				return;
			}
			// An arrowed row is what Enter opens, number query or not
			// (TASK-5099; BUG-864 for everything that is not a number).
			if (selectedIdx >= 0 && flatResults[selectedIdx]) {
				selectResult(flatResults[selectedIdx]);
				return;
			}
			// Go-to mode: a bare number (BUG-910) or a full `TASK-1345`-style
			// ref (BUG-2128) + Enter jumps without arming — the number
			// group's top row, the one the ↵ badge marks. See BUG-864 for
			// why everything else requires an explicit arrow-selection.
			const target = goTo;
			if (!target) return;
			// Ref form must match prefix AND number (a typo'd prefix is a
			// no-op, never a cross-collection jump); bare number matches
			// any collection, as before.
			const matches = (r: AugmentedSearchResult) =>
				target.ref
					? formatItemRef(r.item)?.toUpperCase() === target.ref
					: r.item.item_number === target.num;
			// Flush any pending debounced search so Enter feels instant
			// even if the user beats the 200ms debounce.
			clearTimeout(searchTimeout);
			const typedAtEnter = query.trim();
			// The rows on screen answer the query only once its search has
			// landed: while one is pending (a filter token was just added, say)
			// they may sit outside the new filters, so look the target up
			// fresh with the query as typed.
			let item: AugmentedSearchResult | undefined = loading ? undefined : (numberRows[0] ?? results.find(matches));
			if (!item) {
				loading = true;
				try {
					const p = parseQuery(typedAtEnter);
					// Ref form probes the bare number (the query shape the
					// item_number path has always relied on server-side) and
					// filters by prefix client-side; bare-number form
					// searches what was typed, minus the filter tokens.
					const resp = await api.search(
						target.ref ? String(target.num) : p.text,
						buildFilters(p, 0)
					);
					// Stale-query fence: if the user kept typing while
					// the probe was in flight, discard it — don't
					// navigate to (or render) a target they've moved
					// past.
					if (query.trim() !== typedAtEnter) return;
					const rows = resp.results ?? [];
					item = numberGroup(rows, target, recents)[0] ?? rows.find(matches);
					if (!target.ref) {
						// Probe only for the ref form: on a miss, the displayed
						// results must not be clobbered with a different
						// query's result set.
						results = rows;
						total = resp.total ?? 0;
						facets = resp.facets;
					}
				} catch {
					// ignore — falls through to no-op below
				} finally {
					loading = false;
				}
			}
			if (item) {
				selectResult(item);
			}
		}
	}

	function selectResult(r: AugmentedSearchResult) {
		// The search history is shared across workspaces. A support query
		// must never enter the list a later selection will save.
		const current = workspaceStore.current?.slug ?? '';
		if (canPersistWorkspace(current) && canPersistWorkspace(r.workspace?.slug ?? current)) {
			saveRecentSearch(query.trim());
		}
		// Results carry their source workspace (server, TASK-3604; local,
		// TASK-1365). An older server's rows do not: fall back to the
		// current workspace.
		const ws = r.workspace?.slug ?? workspaceStore.current?.slug;
		const wsUsername =
			r.workspace?.owner_username ?? workspaceStore.current?.owner_username;
		const collSlug = r.item.collection_slug;
		if (ws && wsUsername && collSlug) {
			// A comment match opens at that comment (the item page reads ?comment=).
			const comment =
				r.matched_in === 'comment' && r.comment_id
					? `?comment=${encodeURIComponent(r.comment_id)}`
					: '';
			goto(`/${wsUsername}/${ws}/${collSlug}/${itemUrlId(r.item)}${comment}`);
		}
		uiStore.closeSearch();
	}

	/** Open a recently viewed item: the same URL shape as a result row's. */
	function openRecentItem(e: RecentItem) {
		const id = e.ref || e.item_id;
		if (e.ws && e.owner_username && e.collection_slug && id) {
			goto(`/${e.owner_username}/${e.ws}/${e.collection_slug}/${id}`);
		}
		uiStore.closeSearch();
	}

	function useRecentSearch(q: string) {
		// Assignment alone re-triggers the reactive search effect.
		query = q;
		requestAnimationFrame(() => inputEl?.focus());
	}

	// TASK-4520: the snippet is raw stored text with <mark> around matched
	// terms. It becomes text segments (never HTML), and the lead before the
	// first match is cut short so a row that truncates at its end still shows
	// the match. On desktop the FTS window is already short, so this rarely
	// trims there.
	const SNIPPET_LEAD = 24;
	function snippetParts(s: string): SnippetSegment[] {
		return windowSnippet(snippetSegments(s), SNIPPET_LEAD);
	}

	// statusColor imported from #lib/utils/fieldColors.ts (canonical palette).

	function priorityDot(priority: string): string {
		const p = priority?.toLowerCase();
		if (p === 'critical') return '\u{1F534}';
		if (p === 'high') return '\u{1F7E0}';
		if (p === 'medium') return '\u{1F7E1}';
		if (p === 'low') return '⚪';
		return '';
	}

	/** A workspace's letter tile in the number group: a stable colour per slug. */
	const TILE_COLOURS = [
		'var(--accent-primary)',
		'var(--accent-cyan)',
		'var(--accent-green)',
		'var(--accent-orange)',
		'var(--accent-amber)',
		'var(--status-blue)',
	];
	function tileColour(slug: string): string {
		let h = 0;
		for (const ch of slug) h = (h * 31 + ch.charCodeAt(0)) >>> 0;
		return TILE_COLOURS[h % TILE_COLOURS.length];
	}

	// Recent searches persistence
	function loadRecentSearches(): string[] {
		try {
			const raw = localStorage.getItem(RECENT_SEARCHES_KEY);
			return raw ? JSON.parse(raw) : [];
		} catch {
			return [];
		}
	}

	function saveRecentSearch(q: string) {
		if (!q) return;
		const filtered = recentSearches.filter((s) => s !== q);
		recentSearches = [q, ...filtered].slice(0, MAX_RECENT);
		try {
			localStorage.setItem(RECENT_SEARCHES_KEY, JSON.stringify(recentSearches));
		} catch {
			// ignore
		}
	}

	function clearRecentSearches() {
		recentSearches = [];
		try {
			localStorage.removeItem(RECENT_SEARCHES_KEY);
		} catch {
			// ignore
		}
	}

	function renderResultCard(r: AugmentedSearchResult): { ref: string | null; status: string | undefined; priority: string | undefined } {
		// ASKED OF EACH RESULT'S OWN COLLECTION (BUG-3067). The palette searches
		// across every collection, so the declared type of `status`/`priority` is
		// a per-RESULT question — and reading them by name with no schema printed
		// a stored item id as a title-cased pill whenever either field had been
		// retyped to a relation, exactly as the cards did before BUG-3016.
		//
		// This was the cheap half of the class all along: the file already looks a
		// result's collection up by slug in two other places.
		return {
			ref: formatItemRef(r.item),
			status:
				categoricalValueFor(collectionStore.collections, r.item, 'status', getFieldValue(r.item, 'status')) ||
				undefined,
			priority:
				categoricalValueFor(collectionStore.collections, r.item, 'priority', getFieldValue(r.item, 'priority')) ||
				undefined
		};
	}

</script>

<svelte:window onkeydown={handleWindowKeydown} />

<!--
	The snippet line of a result card, shared by the result lists. A
	comment match carries a source label after the text; screen readers hear
	it as ", matched in comment" so it does not run into the snippet.
-->
{#snippet snippetLine(r: PaletteResult)}
	{@const marker = matchMarker(r)}
	<div class="result-snippet" class:has-marker={!!marker}>
		{#if isBodyStale(r.item)}<StaleBodyDot />{/if}<span class="snippet-text"
			>{#each snippetParts(r.snippet) as seg, k (k)}{#if seg.hit}<mark class="snippet-hit"
						>{seg.text}</mark
					>{:else}{seg.text}{/if}{/each}</span
		>{#if marker}<span class="match-marker" data-testid="match-marker"
				><span class="sr-only">{', matched '}</span>{marker}</span
			>{/if}
	</div>
{/snippet}

{#snippet statusPill(status: string)}
	<span
		class="result-status"
		style="background: color-mix(in srgb, {statusColor(status)} 15%, transparent); color: color-mix(in srgb, {statusColor(status)} 55%, var(--text-primary));"
	>
		{status.replace(/_/g, ' ')}
	</span>
{/snippet}

<!--
	A result row: icon, ref, title, status, an inline `workspace · Type`
	label (the workspace part hidden once `in:` is applied, DESIGN Q7), age.
	On a phone the title takes the first line and the rest the second.
-->
{#snippet resultRow(r: AugmentedSearchResult, idx: number)}
	{@const meta = renderResultCard(r)}
	{@const collLabel = r.item.collection_name || r.item.collection_slug}
	<button
		class="result"
		class:selected={idx === selectedIdx}
		role="option"
		id="cp-opt-{idx}"
		aria-selected={idx === selectedIdx}
		tabindex="-1"
		onclick={() => selectResult(r)}
	>
		<div class="result-main">
			<span class="result-icon">{r.item.collection_icon || '📦'}</span>
			{#if meta.ref}
				<span class="result-ref">{meta.ref}</span>
			{/if}
			<span class="result-title">{r.item.title}</span>
			{#if meta.priority}
				{@const dot = priorityDot(meta.priority)}
				{#if dot}
					<span class="result-priority" title={meta.priority}>{dot}</span>
				{/if}
			{/if}
			{#if meta.status}
				{@render statusPill(meta.status)}
			{/if}
			<span class="result-where" title={r.workspace ? `${r.workspace.owner_username}/${r.workspace.slug}` : undefined}
				>{#if !pq.workspace}<span class="where-ws">{rowWorkspaceName(r)}</span>{#if collLabel}{' · '}{/if}{/if}{#if collLabel}<span class="where-type">{collLabel}</span>{/if}</span
			>
			{#if r.item.updated_at}
				<span class="result-date">{relativeTime(r.item.updated_at)}</span>
			{/if}
		</div>
		{#if r.snippet}
			{@render snippetLine(r)}
		{/if}
	</button>
{/snippet}

{#if uiStore.searchOpen}
	<!-- svelte-ignore a11y_click_events_have_key_events -->
	<!-- svelte-ignore a11y_no_static_element_interactions -->
	<div class="overlay" use:backdropDismiss={{ onDismiss: () => uiStore.closeSearch() }}>
		<div
			bind:this={paletteEl}
			class="palette"
			role="dialog"
			aria-modal="true"
			aria-label="Search"
			tabindex="-1"
			onclick={(e) => e.stopPropagation()}
			onkeydown={handleKeydown}
		>
			<!-- Search input -->
			<div class="search-row">
				<div class="search-field">
					<svg
						class="search-icon"
						width="16"
						height="16"
						viewBox="0 0 24 24"
						fill="none"
						stroke="currentColor"
						stroke-width="2"
						aria-hidden="true"
						><circle cx="11" cy="11" r="8" /><line
							x1="21"
							y1="21"
							x2="16.65"
							y2="16.65"
						/></svg
					>
					<input
						bind:this={inputEl}
						bind:value={query}
						placeholder="Search, or type a number…"
						class="search-input"
						role="combobox"
						aria-label="Search"
						aria-autocomplete="list"
						aria-expanded={comboboxControls !== undefined}
						aria-controls={comboboxControls}
						aria-activedescendant={activeDescendant}
						aria-describedby={enterHint ? ENTER_HINT_ID : undefined}
					/>
					{#if loading}
						<span class="search-spinner"></span>
					{/if}
				</div>
				<button
					bind:this={filterBtnEl}
					type="button"
					class="filter-btn"
					class:active={filterCount > 0}
					aria-haspopup="dialog"
					aria-expanded={filterOpen}
					aria-controls={filterOpen ? FILTER_PANEL_ID : undefined}
					aria-label={filterCount ? `Filter, ${filterCount} active` : 'Filter'}
					title="Filter (Alt+F)"
					onclick={() => (filterOpen = !filterOpen)}
				>
					<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linejoin="round" aria-hidden="true"
						><path d="M3 5h18l-7 8.5V19l-4 2v-7.5L3 5z" /></svg
					>
					<span class="filter-btn-text">Filter</span>
					{#if filterCount}<span class="filter-badge" aria-hidden="true">{filterCount}</span>{/if}
				</button>
				<kbd class="search-hint">esc</kbd>
				<!-- Phone: the sheet fills the screen, so Cancel closes it. -->
				<button type="button" class="cp-cancel" onclick={() => uiStore.closeSearch()}>Cancel</button>
			</div>
			{#if enterHint}<span id={ENTER_HINT_ID} class="sr-only">{enterHint}</span>{/if}

			<!--
				Summary line (TASK-5099, DESIGN 1.5): a rendering of the parsed
				filter tokens, each with a remover. Not chips: plain text and a
				small ×. Replaced tokens are struck through and unknown ones say
				why, so nothing typed silently disappears.
			-->
			{#if summaryTokens.length}
				<div class="summary" bind:this={summaryEl} role="group" aria-label="Active filters">
					<span class="summary-label">Filtered:</span>
					<div class="summary-parts">
						{#each summaryTokens as t, i (t.start)}
							<span class="summary-part" class:replaced={t.state === 'replaced'} class:unknown={t.state === 'unknown'}>
								{#if t.state === 'replaced'}
									<s>{t.raw}</s><span class="sr-only"> (replaced)</span>
								{:else if t.state === 'unknown'}
									<span class="summary-warn">{tokenWarning(t)}</span>
								{:else}
									{@const v = tokenView(t)}
									{#if v.word}<span class="summary-word">{v.word}</span>{/if}
									<strong>{v.value}</strong>
								{/if}
								<button type="button" class="summary-x" aria-label={removerName(t)} onclick={() => removeSummaryToken(i)}
									><svg width="10" height="10" viewBox="0 0 10 10" aria-hidden="true"
										><path d="M2 2l6 6M8 2l-6 6" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" /></svg
									></button
								>
							</span>
						{/each}
					</div>
					<button type="button" class="summary-clear" onclick={clearFilters}>Clear</button>
				</div>
			{/if}

			{#if filterOpen}
				<SearchFilterPanel
					id={FILTER_PANEL_ID}
					sections={panelSections}
					{sortMode}
					{total}
					example={panelExample}
					nonTerminal={pq.nonTerminal}
					onpick={pickFilter}
					ontoggleopen={() => (query = setToken(query, 'open', pq.nonTerminal ? null : true))}
					onsort={(m) => (sortMode = m)}
					onclear={clearFilters}
					onclose={closeFilter}
				/>
			{/if}

			<div class="sr-only" aria-live="polite">{announcement}</div>

			{#if offlineFrom}
				<div class="offline-banner" role="status" aria-label="Offline">
					<span>{offlineText(offlineFrom)}.</span>
					<button class="search-retry-link" onclick={retrySearch}>Retry</button>
				</div>
			{/if}

			{#if pq.text.trim() && results.length > 0 && !numberRows.length}
				<div class="result-count" aria-hidden="true">
					{total} result{total === 1 ? '' : 's'}{sortMode === 'updated_at' ? ' · newest first' : ''}
				</div>
			{/if}

			<!-- Results -->
			{#if flatResults.length > 0 || contentLoading}
				<div class="results">
					<div role="listbox" id={LISTBOX_ID} aria-label="Search results">
						{#if numberRows.length && goTo}
							{@const heading = goTo.ref
								? `${goTo.ref} in ${numberWorkspaces} workspace${numberWorkspaces === 1 ? '' : 's'}`
								: `Items numbered ${goTo.num} · ${numberWorkspaces} workspace${numberWorkspaces === 1 ? '' : 's'}`}
							<div class="result-group number-group" role="group" aria-label={heading}>
								<div class="group-header" aria-hidden="true">
									<span class="group-name">{heading}</span>
									<span class="group-hint"><kbd>↵</kbd> opens the first</span>
								</div>
								{#each numberRows as r, i (r.item.id || r.item.slug)}
									{@const meta = renderResultCard(r)}
									{@const wsName = rowWorkspaceName(r)}
									{@const touch = touchLabel(r, recents)}
									<button
										class="result num-row"
										class:selected={i === selectedIdx}
										role="option"
										id="cp-opt-{i}"
										aria-selected={i === selectedIdx}
										tabindex="-1"
										onclick={() => selectResult(r)}
									>
										<div class="result-main">
											<span class="ws-tile" style:background={tileColour(r.workspace?.slug ?? wsName)} aria-hidden="true"
												>{wsName.charAt(0).toUpperCase()}</span
											>
											<span class="num-ws">{wsName}</span>
											{#if meta.ref}<span class="result-ref">{meta.ref}</span>{/if}
											<span class="result-title">{r.item.title}</span>
											{#if meta.status}{@render statusPill(meta.status)}{/if}
											{#if touch}<span class="num-touch">{touch.text}</span>{/if}
											{#if i === 0}<kbd class="enter-badge" aria-hidden="true">↵</kbd>{/if}
										</div>
									</button>
								{/each}
							</div>
						{/if}
						{#if textRows.length}
							<div
								class="result-group"
								class:text-group={numberRows.length > 0}
								role="group"
								aria-label={numberRows.length ? 'Text matches' : 'Results'}
							>
								{#if numberRows.length}
									<div class="group-header" aria-hidden="true">
										<span class="group-name">Text matches · {textRows.length}</span>
									</div>
								{/if}
								{#each textRows as r, i (r.item.id || r.item.slug)}
									{@render resultRow(r, numberRows.length + i)}
								{/each}
							</div>
						{/if}
						<!--
							"Matches in content" (TASK-2008). Supplementary server-FTS
							hits that live in the rich-text body the local index can't
							see. Deduped against the local results above, so this is
							strictly additive. Loading spinner while the debounced
							query is in flight; the section (and the surrounding
							`.results` container) collapses to the honest "No results"
							state if it resolves empty with no local hits.
						-->
						{#if contentLoading || contentResults.length > 0}
							<div class="result-group content-group" role="group" aria-label="Matches in content">
								<div class="group-header" aria-hidden="true">
									<span class="group-icon">🔎</span>
									<span class="group-name">Matches in content</span>
									{#if contentLoading}
										<span class="content-spinner"></span>
									{:else}
										<span class="group-count">{contentResults.length}</span>
									{/if}
								</div>
								{#each contentResults as r, i (r.item.id || r.item.slug)}
									{@render resultRow(r, results.length + i)}
								{/each}
							</div>
						{/if}
					</div>

					<!-- What the list covers (TASK-3604): a capped local list is not a
					     total, and a server page is part of one. -->
					{#if localCapped}
						<div class="coverage-line" role="status">
							Showing the first {results.length} matches. Refine the search to narrow it.
						</div>
					{:else if results.length > 0 && results.length < total}
						<div class="coverage-line" role="status">Showing {results.length} of {total}</div>
					{/if}

					<!-- Load more -->
					{#if results.length < total}
						<div class="load-more-row">
							<button class="load-more-btn" onclick={loadMore} disabled={loadingMore}>
								{loadingMore ? 'Loading...' : `Load more (${total - results.length} remaining)`}
							</button>
						</div>
						{#if loadMoreFailed && !loadingMore}
							<div class="search-failed-line" role="status">Couldn't load more results.</div>
						{/if}
					{/if}

					{#if contentFailed && !contentLoading}
						<div class="search-failed-line" role="status">
							Couldn't search item content.
							<button class="search-retry-link" onclick={retrySearch}>Retry</button>
						</div>
					{/if}
				</div>
			{:else if searchFailed && !loading}
				<div class="no-results search-failed" role="alert">
					<p>Search couldn't finish. Check your connection and try again.</p>
					<button class="search-retry-btn" onclick={retrySearch}>Retry</button>
				</div>
			{:else if !emptyQuery && !pq.text.trim()}
				<!-- Filter tokens only: nothing is sent until there is text (DESIGN 1.2). -->
				<div class="no-results">{filterHint}</div>
			{:else if !emptyQuery && !loading && contentFailed}
				<div class="no-results search-failed" role="alert">
					<p>No title matches for "{pq.text}", and item content couldn't be searched.</p>
					<button class="search-retry-btn" onclick={retrySearch}>Retry</button>
				</div>
			{:else if !emptyQuery && !loading}
				{@const phrase = scopePhrase(pq)}
				<div class="no-results">
					<p>
						No results for "{pq.text}"{#if phrase}{phrase.startsWith('in ') ? ' ' : ', '}{phrase}.{/if}
					</p>
					{#if filterCount}
						<div class="no-results-actions">
							{#if pq.workspace}
								<button class="search-retry-btn" onclick={searchAllWorkspacesInstead}>Search all workspaces</button>
							{/if}
							<button class="search-retry-btn" onclick={clearFilters}>Clear filters</button>
						</div>
					{/if}
				</div>
			{:else if emptyQuery}
				<!-- Recently viewed, recent searches, then the tip (DESIGN 1.3). -->
				<div class="results recents">
					{#if viewedRows.length}
						<div class="recent-header">
							<span class="recent-label" id="cp-viewed-label">Recently viewed</span>
							<button class="clear-recent" aria-label="Clear recently viewed" onclick={clearRecentItems}>Clear</button>
						</div>
						<div role="listbox" id={VIEWED_LISTBOX_ID} aria-labelledby="cp-viewed-label">
							{#each viewedRows as v, i (v.item_id)}
								{@const wsName = v.ws_name || storeWorkspaceName(v.ws, v.owner_username)}
								{@const typeName = v.collection_name || v.collection_slug}
								{@const viewed = `viewed ${relativeTime(v.viewed_at)}`}
								<button
									class="result recent-item viewed-item"
									class:selected={i === selectedIdx}
									role="option"
									id="cp-viewed-{i}"
									aria-selected={i === selectedIdx}
									tabindex="-1"
									onclick={() => openRecentItem(v)}
								>
									<div class="result-main">
										<span class="result-icon" aria-hidden="true">{v.icon || '📦'}</span>
										{#if v.ref}<span class="result-ref">{v.ref}</span>{/if}
										<span class="result-title">{v.title}</span>
										<span class="result-where"
											><span class="where-ws">{wsName}</span>{#if typeName}{' · '}<span class="where-type">{typeName}</span>{/if}</span
										>
										<span class="result-date">{viewed}</span>
									</div>
								</button>
							{/each}
						</div>
					{/if}
					{#if searchRows.length}
						<div class="recent-header">
							<span class="recent-label" id="cp-recents-label">Recent searches</span>
							<button class="clear-recent" aria-label="Clear recent searches" onclick={clearRecentSearches}>Clear</button>
						</div>
						<div role="listbox" id={RECENTS_LISTBOX_ID} aria-labelledby="cp-recents-label">
							{#each searchRows as recent, i (recent)}
								{@const idx = viewedRows.length + i}
								<button
									class="recent-item"
									class:selected={idx === selectedIdx}
									role="option"
									id="cp-recent-{i}"
									aria-selected={idx === selectedIdx}
									tabindex="-1"
									onclick={() => useRecentSearch(recent)}
								>
									<svg
										width="14"
										height="14"
										viewBox="0 0 24 24"
										fill="none"
										stroke="currentColor"
										stroke-width="2"
										class="recent-icon"
										aria-hidden="true"
									>
										<polyline points="1 4 1 10 7 10" />
										<path d="M3.51 15a9 9 0 1 0 2.13-9.36L1 10" />
									</svg>
									<span class="recent-text">{recent}</span>
								</button>
							{/each}
						</div>
					{/if}
					<p class="search-tip">
						Type a number like <code>260</code> to jump. Narrow with <code>in:</code>
						<code>is:</code> <code>status:</code>; start with <code>body:</code> to search inside content.
					</p>
				</div>
			{/if}
		</div>
	</div>
{/if}
<style>
	.overlay {
		position: fixed;
		inset: 0;
		background: rgba(0, 0, 0, 0.5);
		z-index: 50;
		display: flex;
		justify-content: center;
		/* Top-aligned, so the palette sizes to its content (up to max-height)
		   instead of stretching to the cap under short results. */
		align-items: flex-start;
		padding-top: 12vh;
	}
	.palette:focus {
		outline: none;
	}
	.palette {
		width: 100%;
		max-width: 640px;
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-radius: var(--radius-lg);
		box-shadow: 0 20px 60px rgba(0, 0, 0, 0.5);
		overflow: hidden;
		max-height: 65vh;
		display: flex;
		flex-direction: column;
	}
	.search-row {
		display: flex;
		align-items: center;
		gap: var(--space-3);
		padding: 0 var(--space-4);
		border-bottom: 1px solid var(--border);
		flex-shrink: 0;
	}
	/* The row, not the bare input, shows focus: its bottom edge turns accent. */
	.search-row:focus-within {
		box-shadow: inset 0 -2px 0 var(--accent-blue);
	}
	.search-field {
		display: flex;
		align-items: center;
		gap: var(--space-3);
		flex: 1;
		min-width: 0;
	}
	.search-icon {
		color: var(--text-muted);
		flex-shrink: 0;
	}
	.search-input {
		flex: 1;
		min-width: 0;
		/* Inline padding keeps the inset focus ring off the first glyph. */
		padding: var(--space-4) var(--space-2);
		background: transparent;
		border: none;
		font-size: 1.1em;
		border-radius: 0;
	}
	.search-input:focus {
		border: none;
	}
	/*
		The app-wide field ring (app.css) drew a box around the bare input,
		inside the search row (TASK-4520, TASK-5099). The row carries the
		focus state instead (.search-row:focus-within above; the field pill on
		phone), so the input draws no ring of its own.
	*/
	.search-input:focus-visible {
		outline: none;
	}
	.search-spinner {
		width: 16px;
		height: 16px;
		border: 2px solid var(--border);
		border-top-color: var(--text-muted);
		border-radius: 50%;
		animation: spin 0.6s linear infinite;
		flex-shrink: 0;
	}
	@keyframes spin {
		to {
			transform: rotate(360deg);
		}
	}
	.search-hint {
		font-size: 0.7em;
		color: var(--text-muted);
		background: var(--bg-tertiary);
		border: 1px solid var(--border);
		padding: 1px 6px;
		border-radius: 3px;
		font-family: var(--font-mono);
		flex-shrink: 0;
	}


	/* Filter button (TASK-5099): opens the Filter panel; the badge counts the
	   applied filters. */
	.filter-btn {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		padding: 4px 10px;
		border: 1px solid var(--border);
		border-radius: var(--radius);
		background: none;
		color: var(--text-secondary);
		font-size: 0.85em;
		cursor: pointer;
		flex-shrink: 0;
	}
	.filter-btn:hover {
		background: var(--bg-hover);
		color: var(--text-primary);
	}
	/* Active text is the accent mixed with the theme's text colour, as the
	   status pills do: plain accent on its own tint misses 4.5:1. */
	.filter-btn.active,
	.filter-btn[aria-expanded='true'] {
		border-color: color-mix(in srgb, var(--accent-primary) 50%, transparent);
		background: color-mix(in srgb, var(--accent-primary) 12%, transparent);
		color: color-mix(in srgb, var(--accent-primary) 55%, var(--text-primary));
	}
	.filter-badge {
		min-width: 16px;
		height: 16px;
		padding: 0 4px;
		border-radius: 999px;
		background: var(--accent-primary);
		color: var(--text-on-accent);
		font-size: 0.75em;
		font-weight: 600;
		line-height: 16px;
		text-align: center;
	}
	.cp-cancel {
		display: none;
	}

	/* Summary line (TASK-5099): the parsed filter tokens, each with a remover. */
	.summary {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		padding: var(--space-1) var(--space-4);
		border-bottom: 1px solid var(--border);
		font-size: 0.8em;
		color: var(--text-muted);
		flex-shrink: 0;
	}
	.summary-parts {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-1) var(--space-3);
		flex: 1;
		min-width: 0;
	}
	.summary-part {
		display: inline-flex;
		align-items: center;
		gap: 4px;
		white-space: nowrap;
	}
	.summary-part strong {
		color: var(--text-primary);
		font-weight: 600;
	}
	.summary-part.replaced s {
		color: var(--text-muted);
	}
	.summary-warn {
		color: color-mix(in srgb, var(--accent-amber) 70%, var(--text-primary));
	}
	.summary-x {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 24px;
		height: 24px;
		border: none;
		border-radius: var(--radius-sm);
		background: none;
		color: var(--text-muted);
		cursor: pointer;
		padding: 0;
	}
	.summary-x:hover {
		color: var(--text-primary);
		background: var(--bg-hover);
	}
	.summary-clear {
		border: none;
		background: none;
		color: var(--text-muted);
		cursor: pointer;
		padding: 2px 6px;
		border-radius: var(--radius-sm);
		flex-shrink: 0;
		font-size: 1em;
	}
	.summary-clear:hover {
		color: var(--text-primary);
		background: var(--bg-hover);
	}

	/* Offline fallback (TASK-5099). */
	.offline-banner {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		padding: var(--space-2) var(--space-4);
		border-bottom: 1px solid var(--border);
		font-size: 0.8em;
		color: color-mix(in srgb, var(--accent-amber) 70%, var(--text-primary));
		background: color-mix(in srgb, var(--accent-amber) 8%, transparent);
		flex-shrink: 0;
	}
	/* Result count */
	.result-count {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: var(--space-2);
		padding: var(--space-1) var(--space-4);
		font-size: 0.75em;
		color: var(--text-muted);
		border-bottom: 1px solid var(--border);
		flex-shrink: 0;
	}

	/* Results */
	.results {
		overflow-y: auto;
		padding: var(--space-2);
	}

	/* Group headers */
	.result-group {
		margin-bottom: var(--space-2);
	}
	.group-header {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		padding: var(--space-2) var(--space-3);
		font-size: 0.75em;
		color: var(--text-muted);
		text-transform: uppercase;
		letter-spacing: 0.04em;
		font-weight: 600;
	}
	.group-icon {
		font-size: 1.1em;
	}
	.group-name {
		flex: 1;
	}
	.group-count {
		font-weight: 400;
	}

	/*
		"Matches in content" section (TASK-2008). A hairline separator sets
		the supplementary server-FTS hits apart from the local results above.
	*/
	.content-group {
		border-top: 1px solid var(--border);
		margin-top: var(--space-2);
		padding-top: var(--space-1);
	}
	.content-spinner {
		width: 12px;
		height: 12px;
		border: 2px solid var(--border);
		border-top-color: var(--text-muted);
		border-radius: 50%;
		animation: spin 0.6s linear infinite;
		flex-shrink: 0;
	}

	/* Result cards */
	.result {
		display: block;
		width: 100%;
		text-align: left;
		padding: var(--space-2) var(--space-3);
		border-radius: var(--radius);
	}
	.result:hover,
	.result.selected {
		background: var(--bg-hover);
	}
	.result-main {
		display: flex;
		align-items: center;
		gap: var(--space-2);
	}
	.result-icon {
		font-size: 1em;
		flex-shrink: 0;
	}
	.result-ref {
		font-family: var(--font-mono);
		font-size: 0.75em;
		color: var(--text-muted);
		flex-shrink: 0;
	}
	.result-title {
		font-weight: 500;
		flex: 1;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.result-priority {
		font-size: 0.8em;
		flex-shrink: 0;
		line-height: 1;
	}
	.result-status {
		font-size: 0.7em;
		padding: 2px 8px;
		border-radius: 999px;
		flex-shrink: 0;
		text-transform: capitalize;
	}
	.result-date {
		font-size: 0.7em;
		color: var(--text-muted);
		flex-shrink: 0;
		white-space: nowrap;
	}
	.result-snippet {
		font-size: 0.85em;
		color: var(--text-muted);
		margin-top: 2px;
		margin-left: 24px;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	/* A matched term: bolder and lightly tinted, not the browser's yellow. */
	.snippet-hit {
		color: var(--text-secondary);
		font-weight: 600;
		background: color-mix(in srgb, var(--accent-blue) 18%, transparent);
		border-radius: 3px;
		padding: 0;
	}
	/*
		A comment match: the snippet was cut from a comment, not the body, so a
		quiet source label sits beside it. The row becomes a flex line so a long
		snippet truncates and the label stays whole at its end.
	*/
	.result-snippet.has-marker {
		display: flex;
		align-items: center;
		gap: var(--space-2);
	}
	.result-snippet.has-marker .snippet-text {
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.match-marker {
		flex-shrink: 0;
		/* 0.7em of the palette text, the size of the status pill above it. */
		font-size: calc(0.7em / 0.85);
		/* Low enough that a marked row is as tall as an unmarked one. */
		line-height: 1.2;
		padding: 1px 8px;
		border-radius: 999px;
		background: color-mix(in srgb, var(--text-muted) 15%, transparent);
		color: var(--text-secondary);
		white-space: nowrap;
	}

	/* TASK-3587: a search that could not finish. */
	.search-failed p {
		margin: 0 0 var(--space-2);
	}
	.search-retry-btn {
		padding: var(--space-1) var(--space-3);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		background: var(--bg-tertiary);
		color: var(--text-primary);
		cursor: pointer;
	}
	.search-failed-line {
		padding: var(--space-1) var(--space-3);
		font-size: 0.85em;
		color: var(--text-muted);
	}
	.search-retry-link {
		border: 0;
		background: none;
		padding: 0;
		color: var(--accent-primary);
		cursor: pointer;
		text-decoration: underline;
	}

	/* TASK-3604: what the result list covers */
	.coverage-line {
		padding: var(--space-2) var(--space-4);
		font-size: 0.8em;
		color: var(--text-muted);
	}

	/* Load more */
	.load-more-row {
		padding: var(--space-2) var(--space-3);
		text-align: center;
	}
	.load-more-btn {
		font-size: 0.8em;
		color: var(--text-secondary);
		background: var(--bg-tertiary);
		border: 1px solid var(--border);
		padding: var(--space-2) var(--space-4);
		border-radius: var(--radius);
		cursor: pointer;
		width: 100%;
	}
	.load-more-btn:hover:not(:disabled) {
		background: var(--bg-hover);
	}
	.load-more-btn:disabled {
		opacity: 0.6;
		cursor: not-allowed;
	}

	/* No results / tips */
	.no-results {
		padding: var(--space-4);
		text-align: center;
		color: var(--text-muted);
	}

	/* Recently viewed, recent searches */
	.recent-header {
		display: flex;
		align-items: center;
		justify-content: space-between;
		padding: var(--space-1) var(--space-3);
		margin-bottom: var(--space-1);
	}
	.recent-label {
		font-size: 0.75em;
		color: var(--text-muted);
		text-transform: uppercase;
		letter-spacing: 0.04em;
		font-weight: 600;
	}
	.clear-recent {
		font-size: 0.72em;
		color: var(--text-muted);
		background: none;
		border: none;
		cursor: pointer;
		padding: 2px 6px;
		border-radius: var(--radius);
	}
	.clear-recent:hover {
		color: var(--text-primary);
		background: var(--bg-hover);
	}
	.recent-item {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		width: 100%;
		text-align: left;
		padding: var(--space-2) var(--space-3);
		border-radius: var(--radius);
		font-size: 0.9em;
		color: var(--text-secondary);
	}
	.recent-item:hover,
	.recent-item.selected {
		background: var(--bg-hover);
	}
	.recent-icon {
		color: var(--text-muted);
		flex-shrink: 0;
	}
	.recent-text {
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	/*

	/* Inline `workspace · Type` label on a row (TASK-5099). */
	.result-where {
		font-size: 0.75em;
		color: var(--text-muted);
		flex-shrink: 1;
		min-width: 0;
		max-width: 40%;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	/* Number group (TASK-5099): one row per workspace, the workspace leading. */
	.group-hint {
		font-weight: 400;
		text-transform: none;
		letter-spacing: 0;
	}
	.group-hint kbd,
	.enter-badge {
		font-family: var(--font-mono);
		font-size: 0.9em;
		padding: 0 5px;
		border: 1px solid var(--border);
		border-radius: 3px;
		background: var(--bg-tertiary);
		color: var(--text-muted);
	}
	.text-group {
		border-top: 1px solid var(--border);
		margin-top: var(--space-2);
		padding-top: var(--space-1);
	}
	.ws-tile {
		width: 20px;
		height: 20px;
		border-radius: 5px;
		color: var(--text-on-accent);
		font-size: 0.72em;
		font-weight: 700;
		display: inline-flex;
		align-items: center;
		justify-content: center;
		flex-shrink: 0;
	}
	.num-ws {
		font-weight: 600;
		width: 96px;
		flex-shrink: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.num-touch {
		font-size: 0.75em;
		color: var(--text-muted);
		flex-shrink: 0;
		white-space: nowrap;
	}

	/* Empty state (TASK-5099). */
	.search-tip {
		margin: var(--space-3) var(--space-3) var(--space-2);
		font-size: 0.8em;
		color: var(--text-muted);
	}
	.search-tip code {
		font-family: var(--font-mono);
		font-size: 0.95em;
		background: var(--bg-tertiary);
		border: 1px solid var(--border);
		border-radius: 3px;
		padding: 0 4px;
		color: var(--text-primary);
	}
	.no-results p {
		margin: 0;
	}
	.no-results-actions {
		display: flex;
		justify-content: center;
		gap: var(--space-2);
		margin-top: var(--space-3);
	}

	/*
		Phone (<=768px, the breakpoint uiStore.isMobile uses), TASK-5099: a
		full-screen sheet with the input at the TOP and a Cancel button, so
		the on-screen keyboard rises below the input and `.results` is the
		one scroll target. It covers the bottom nav (the overlay sits above
		it). Rows are two lines: the title, then ref · workspace · Type ·
		status · age, at least 56px tall. Desktop is unchanged above this.

		• 100dvh (dynamic viewport height): on iOS Safari 15+ and modern
		  Chrome it shrinks when the keyboard is shown, so the sheet is
		  sized to the visible viewport above the keyboard.
		• 16px input font: below 16px iOS Safari zooms the page on focus.
	*/
	@media (max-width: 768px) {
		.overlay {
			padding-top: 0;
			background: var(--bg-secondary);
			overflow: hidden;
			overscroll-behavior: contain;
		}
		.palette {
			max-width: none;
			width: 100%;
			height: 100dvh;
			max-height: none;
			border: none;
			border-radius: 0;
			box-shadow: none;
			padding-top: var(--safe-top);
		}
		.search-row {
			gap: var(--space-2);
			padding: var(--space-2) var(--space-3);
		}
		.search-field {
			gap: var(--space-2);
			padding: 0 var(--space-3);
			border-radius: var(--radius);
			background: var(--bg-tertiary);
		}
		/* On phone the field pill shows focus; the row edge stays plain. */
		.search-row:focus-within {
			box-shadow: none;
		}
		.search-field:focus-within {
			box-shadow: 0 0 0 2px var(--accent-blue);
		}
		.search-input {
			/* iOS Safari skips its focus-zoom only when font-size ≥ 16px. */
			font-size: 16px;
			padding: var(--space-2) 0;
		}
		.search-hint {
			display: none;
		}
		.filter-btn {
			position: relative;
			width: 40px;
			height: 40px;
			justify-content: center;
			padding: 0;
		}
		.filter-btn-text {
			display: none;
		}
		.filter-badge {
			position: absolute;
			top: -6px;
			right: -6px;
		}
		.cp-cancel {
			display: block;
			border: none;
			background: none;
			padding: var(--space-2) 0 var(--space-2) var(--space-1);
			color: var(--accent-primary);
			font-size: 1em;
			cursor: pointer;
			flex-shrink: 0;
		}
		/* One line that scrolls sideways rather than wrapping. */
		.summary {
			padding: var(--space-1) var(--space-3);
		}
		.summary-parts {
			flex-wrap: nowrap;
			overflow-x: auto;
			scrollbar-width: none;
		}
		.summary-x {
			width: 36px;
			height: 36px;
		}
		.results {
			flex: 1;
			min-height: 0;
			overscroll-behavior: contain;
			-webkit-overflow-scrolling: touch;
		}
		.result {
			min-height: 56px;
		}
		.result-main {
			flex-wrap: wrap;
			row-gap: 2px;
		}
		/* The row is a flex box: fill it, so every date ends at the same edge. */
		.viewed-item .result-main {
			flex: 1;
			min-width: 0;
		}
		.result-title {
			order: 1;
			flex: 1 1 calc(100% - 32px);
		}
		.result-icon {
			order: 0;
		}
		.result-ref,
		.result-where,
		.result-priority,
		.result-status,
		.result-date,
		.num-ws,
		.num-touch {
			order: 2;
		}
		.result-ref {
			margin-left: 28px;
		}
		.result-where {
			max-width: none;
		}
		/* Number rows: the workspace leads the meta line, at the ref's size:
		   "voi-rewards · TASK-260 · Open … viewed just now". */
		.num-ws {
			width: auto;
			margin-left: 28px;
			font-size: 0.75em;
			font-weight: 500;
			color: var(--text-secondary);
		}
		.num-ws::after {
			content: ' ·';
			color: var(--text-muted);
		}
		.num-row .result-ref {
			margin-left: 0;
		}
		.num-row .result-ref::after {
			content: ' ·';
		}
		.result-date,
		.num-touch {
			margin-left: auto;
		}
		.ws-tile {
			order: 0;
		}
		.enter-badge {
			display: none;
		}
	}
	.sr-only {
		position: absolute;
		width: 1px;
		height: 1px;
		padding: 0;
		margin: -1px;
		overflow: hidden;
		clip: rect(0, 0, 0, 0);
		white-space: nowrap;
		border: 0;
	}
</style>
