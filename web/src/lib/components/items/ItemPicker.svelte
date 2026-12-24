<script lang="ts">
	/**
	 * ItemPicker — the shared search-and-choose-an-item control (PLAN-2857 U3 /
	 * TASK-2862).
	 *
	 * Extracted from `ItemDetail`'s inline add-relationship search so the
	 * relation-field editor (U2) and the Relationships tab share ONE picker
	 * rather than a copy each. `ItemDetail` is its first caller, in unscoped
	 * mode; a relation field passes `collection` to scope it to the field's
	 * declared target.
	 *
	 * WHERE THE CANDIDATES COME FROM, and why there is no threshold.
	 *
	 * `localIndex` is a workspace-wide in-RAM read model of every item
	 * (`/workspaces/{ws}/items-index` takes no limit parameter — see
	 * `api.items.listIndex`), and `localSearch` is a MiniSearch index built
	 * over it. So the candidate rows for ANY collection are already in memory,
	 * already ranked, and cost no network call. PLAN-2857's Q1 was framed as
	 * "plain dropdown under N items, search above it"; that threshold was
	 * pricing a round-trip that does not happen. One control, always
	 * filter-shaped, correct at three items and at three thousand.
	 *
	 * The server `/search` endpoint is the COLD path only — used while the
	 * workspace's local index has not finished hydrating
	 * (`bootstrapStateFor(ws) !== 'ready'`), which is also the pre-extraction
	 * behaviour every caller had. It is not a mode the user can observe or
	 * select.
	 *
	 * DEBOUNCE. Only the cold path is debounced, and that is deliberate: the
	 * debounce exists to keep per-keystroke requests off the rate limiter
	 * (BUG-1367 lineage), and the warm path issues no requests to limit. Local
	 * search is synchronous and sub-millisecond, so debouncing it would only
	 * add latency to the common case.
	 *
	 * FENCES. A per-query `seq` invalidates an in-flight cold search when the
	 * query changes, is emptied, or the picker unmounts — a late response can
	 * never repopulate a box the user has moved on from. The ITEM-SWITCH fence
	 * is structural rather than a second counter: every caller mounts this
	 * inside a `{#key}` on the item identity (PLAN-2105 / TASK-2112), so a
	 * switch destroys the instance and its continuation with it.
	 */
	import { onDestroy, onMount, untrack } from 'svelte';
	import { api } from '#lib/api/client.ts';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import { localIndex } from '#lib/stores/localIndex.svelte.ts';
	import { localSearch } from '#lib/stores/localSearch.svelte.ts';
	import { formatItemRef, type ItemIndexRow } from '#lib/types/index.ts';

	interface Props {
		/** Workspace slug the picker searches within. */
		wsSlug: string;
		/**
		 * Target collection slug. Omitted = the whole workspace (the
		 * Relationships tab's mode); set = a relation field's declared target.
		 * When set, an EMPTY query lists the collection's most recently
		 * updated items, so the picker opens with something to choose.
		 */
		collection?: string;
		/** Item ids to hide — the item being edited, anything already linked. */
		excludeIds?: string[];
		/**
		 * Where matches come from. This is a MODEL choice, not a performance
		 * one, and the two callers want different models:
		 *
		 *   `'index'` (default) — the in-RAM workspace index, ranked by
		 *   `localSearch` over title / ref / tags / parent / field values. No
		 *   network call. Falls back to the server only while the index has not
		 *   hydrated. Right for a RELATION field, where you are choosing a row
		 *   from a known collection and know what it is called.
		 *
		 *   `'server'` — always `/search`, whose FTS also indexes item BODY
		 *   CONTENT. `localIndex` strips `content` by design, so the index can
		 *   never answer "the item that mentioned that phrase". Right for the
		 *   Relationships tab, where you are finding an item you remember
		 *   rather than one you can name — and what it did before this
		 *   component existed.
		 */
		source?: 'index' | 'server';
		/** Max rows rendered. Bounded so DOM cost is O(1) in collection size. */
		limit?: number;
		placeholder?: string;
		/** Accessible name for the input. */
		label?: string;
		/** Focus the input on mount. */
		autofocus?: boolean;
		/** Chosen row. The picker does not clear itself — the caller decides. */
		onselect: (item: ItemIndexRow) => void;
		/**
		 * Inline create (PLAN-2857 U8). Passing this adds a trailing
		 * "Create \"<query>\" in <collection>" row; omitting it is how a caller
		 * declines the affordance, and the ONLY way to decline it.
		 *
		 * That opt-in shape is deliberate. Both rules in U8's scope are the
		 * caller's to know and neither is this component's:
		 *
		 *   * *Relation fields only.* The Relationships tab links items that
		 *     already exist, so it passes nothing and renders exactly as before.
		 *   * *Permission.* "Can this user create in the TARGET collection" is
		 *     the collection-level `canEditCollection` cascade — the same
		 *     predicate behind "+ New" — which lives in the workspace store. A
		 *     picker that consulted it here would be a second copy of an answer
		 *     the server also enforces.
		 *
		 * Awaited, and re-entrant calls are dropped while one is in flight, so
		 * two Enters inside one round trip cannot mint two items. Rejections are
		 * swallowed HERE and belong to the caller: it owns the API call, so it
		 * owns the error surface (a toast) and the decision to leave the query in
		 * place for a retry.
		 *
		 * Receives an IDENTITY FENCE as its second argument (BUG-3105). The
		 * caller owns the API call, so the caller is the only one that can refuse
		 * it — this picker cannot unsend a request the parent issued. Call
		 * `isSameIdentity()` after your await and drop the result if it is false:
		 * the signed-in user changed while the create was in flight, and anything
		 * you commit belongs to the previous one. Optional and additive, so a
		 * caller that ignores it behaves exactly as before.
		 */
		oncreate?: (title: string, isSameIdentity: () => boolean) => void | Promise<void>;
		/**
		 * Display name of the target collection, for the create row and the
		 * empty-list messages. Falls back to the slug, which is the wrong register ("in colors" vs "in Colors") but
		 * never wrong about WHERE the item would land — the fact the row exists
		 * to convey.
		 */
		createLabel?: string;
		/**
		 * Escape on an already-empty box.
		 *
		 * Pass one if Escape should close the surface hosting the picker.
		 * Omitting it does NOT hand Escape to the layer above: both pane hosts'
		 * keydown handlers bail on text-entry targets before they reach the
		 * escape stack (`isTextEntryTarget` in `[collection]/+page.svelte` and
		 * `[collection]/[slug]/+page.svelte`), on the deliberate rule that a
		 * text field owns Escape locally. So with no `oncancel`, Escape on an
		 * empty picker does nothing at all — which is what the inline search
		 * this replaces did too.
		 */
		oncancel?: () => void;
	}

	let {
		wsSlug,
		collection,
		excludeIds = [],
		source = 'index',
		limit = 10,
		placeholder = 'Search items...',
		label = 'Search items',
		autofocus = false,
		onselect,
		oncreate,
		createLabel,
		oncancel,
	}: Props = $props();

	const COLD_SEARCH_DEBOUNCE_MS = 250;

	let query = $state('');
	/**
	 * What the source last returned, BEFORE exclusions. Kept separate so
	 * `results` can re-filter reactively when `excludeIds` changes — which it
	 * does late, since `ItemDetail` loads `itemLinks` asynchronously. Deriving
	 * that filter is what lets the server-backed caller
	 * honour a late exclusion without re-issuing a request per change.
	 */
	let rawResults = $state<ItemIndexRow[]>([]);
	let loading = $state(false);
	/**
	 * A cold search ANSWERED, and `rawResults` is that answer.
	 *
	 * Stated positively on purpose. The negative form
	 * — "the last search failed" — was false in three different states that
	 * are not answers at all: before the first request, after a failure, and
	 * after `localIndex.reset()` drops everything on a sign-out or 403 purge.
	 * Each left the flag reading "fine" and put a create row on screen backed
	 * by no evidence. A flag that must be cleared everywhere is a flag that
	 * will be missed somewhere; this one is set in exactly one place, by the
	 * event that earns it.
	 *
	 * Only the COLD path needs it. A settled warm index is authoritative by
	 * itself, and `indexCanProveAbsence` is what asks that question.
	 */
	let coldAnswered = $state(false);
	/**
	 * What became of the search for the text in the box, on either path. `none`
	 * covers an empty box, a request still in flight, and dropped state, so
	 * neither "No results" nor "Search failed." can be shown without an event
	 * that earned it. Separate from `coldAnswered`, which is stricter: a
	 * truncated page is an answer to show, but not proof that a title is unused.
	 */
	let outcome = $state<'none' | 'answered' | 'failed'>('none');
	/**
	 * The highlighted row's ID, not its index. Identity survives the list
	 * changing under it — a delta landing, a late exclusion arriving — where an
	 * index silently moves the highlight onto whatever slid into that position.
	 * `activeIndex` is derived from it, so nothing has to remember to re-resolve
	 * it at each site that can change the list.
	 */
	let activeId = $state<string | null>(null);

	/**
	 * Plain `let`, not `$state`, per CONVE-1688: both are read and written
	 * only inside handlers, never rendered. A `$state` that an `$effect` also
	 * read would silently wedge the production effect scheduler.
	 */
	let seq = 0;
	/**
	 * The (workspace, collection) pair the rows on screen answer for.
	 *
	 * Plain `let` per CONVE-1688 — written and read only inside the refresh
	 * effect, never rendered. Starts NULL rather than seeded from the props:
	 * seeding it would capture their mount-time values outside any reactive
	 * scope (svelte warns `state_referenced_locally`, correctly). Null is also
	 * the value the not-ready branch restores, and it reads the same way in both
	 * places: the rows on screen answer for NO scope, so the next run owes a
	 * refresh. At mount that is inert — the query box is empty, and the only
	 * reader of `scopeChanged` needs a non-empty query.
	 */
	let lastScope: string | null = null;
	let debounceTimer: ReturnType<typeof setTimeout> | undefined;
	let inputEl = $state<HTMLInputElement>();

	const uid = $props.id();

	/**
	 * Identifier for the create row in the same namespace as the result rows'
	 * ids, so ONE `activeId` addresses either. A NUL-prefixed sentinel because
	 * item ids are UUIDs and can never collide with it.
	 */
	const CREATE_OPTION_ID = '\u0000create';

	type PickerOption =
		| { kind: 'item'; id: string; row: ItemIndexRow }
		| { kind: 'create'; id: string };

	let excluded = $derived(new Set(excludeIds));
	let results = $derived(present(rawResults));

	/**
	 * Whether to offer the create row, for the query as it stands.
	 *
	 * "Matches nothing, or nothing EXACTLY" — and the exact-title question is
	 * asked of the INDEX, not of the ranking.
	 *
	 * `rawResults` is checked first because it is free and is the only answer
	 * available while the index is cold. But it is a RANKED, WINDOWED answer:
	 * `warmSearch` asks for `limit + excluded.size` hits, so an exact row that
	 * the ranker placed outside that window is simply absent, and resting the
	 * no-duplicate guarantee on a relevance score rests it on the wrong thing.
	 * "Does an item with this exact title exist in this
	 * collection" has an authoritative answer in `localIndex`, already in RAM,
	 * so the warm path asks it directly. `getByCollection` excludes
	 * soft-deleted rows, which is right: a deleted "Purple" should not stop the
	 * user minting a live one.
	 *
	 * This suppression IS the no-duplicate half of U8's proving test. There is
	 * no create-time uniqueness check anywhere below, and deliberately so: the
	 * second invocation with the same text never reaches a create, because by
	 * then the row exists and this returns false. What makes that true on the
	 * next keystroke is the caller upserting the new item into `localIndex`.
	 *
	 * Not offered while `loading`: mid-flight, "nothing matched" is not yet
	 * known, and a create row there invites a duplicate of a row about to land.
	 */
	let createTitle = $derived(query.trim());
	function titleIs(row: ItemIndexRow, wanted: string): boolean {
		return (row.title ?? '').trim().toLowerCase() === wanted;
	}
	let showCreate = $derived.by((): boolean => {
		// No `loading` term. It and the per-query `coldAnswered` reset below are
		// a redundant PAIR — either alone suppresses the row for the whole
		// in-flight window, and a mutant removing either one survived while the
		// other stood. That is not defence in depth, it is one guard and one
		// line that looks like a guard. `coldAnswered` is the one kept, because
		// it states the actual rule (something authoritative has answered FOR
		// THIS QUERY) where `loading` is a UI state that merely correlates with
		// it, and only the warm path can be settled while nothing is loading.
		if (!oncreate || !collection || !createTitle) return false;
		const wanted = createTitle.toLowerCase();
		if (rawResults.some((r) => titleIs(r, wanted))) return false;
		// Offer only where SOMETHING authoritative has answered "no such item",
		// which is the same rule the permission gate and `coldFailed` follow: no
		// evidence must not read as permission.
		//
		//   * COLD — offer only once `/search` has actually ANSWERED. The server
		//     is authoritative and its empty answer is real evidence; not having
		//     asked yet, a failed request, and a workspace whose state was just
		//     dropped are all silence, and silence is not evidence. (Refusing
		//     outright would strand every user whose index has not hydrated,
		//     which is why this waits for the answer rather than the index.)
		//   * READY, settled — the in-RAM collection is authoritative; scan it.
		//   * READY, resyncing — the rows are a cache snapshot that delta-sync
		//     has not reconciled, and `rawResults` came from THAT, so nothing in
		//     reach can support the inference. Withhold until it settles; the
		//     window is seconds and a duplicate outlives it.
		if (!isWarm()) return coldAnswered;
		if (!indexCanProveAbsence()) return false;
		return !localIndex.getByCollection(wsSlug, collection).some((r) => titleIs(r, wanted));
	});

	/**
	 * Result rows plus the create row, in render AND keyboard order — one list,
	 * so arrowing onto the create row needs no special case and cannot fall out
	 * of step with what is on screen.
	 */
	let options = $derived.by((): PickerOption[] => {
		const out: PickerOption[] = results.map((row) => ({ kind: 'item', id: row.id, row }));
		if (showCreate) out.push({ kind: 'create', id: CREATE_OPTION_ID });
		return out;
	});
	let activeIndex = $derived(activeId ? options.findIndex((o) => o.id === activeId) : -1);

	let failed = $derived(!loading && options.length === 0 && outcome === 'failed');
	/** The one line shown and announced when there is nothing to choose from. */
	let statusText = $derived.by((): string => {
		if (loading) return 'Searching...';
		if (options.length > 0) return '';
		if (query.trim()) {
			if (failed) return 'Search failed.';
			return outcome === 'answered' ? 'No results' : '';
		}
		if (!collection || !indexCanProveAbsence()) return '';
		// Asked of the index, not of `rawResults`, which is still empty on the
		// first render and trails a scope change until the refresh effect runs.
		const rows = localIndex.getByCollection(wsSlug, collection);
		const name = createLabel ?? collection;
		if (rows.length === 0) {
			// "to pick", because the collection may hold items this viewer cannot see.
			const base = `No items to pick in ${name} yet.`;
			return oncreate ? `${base} Type a name to create one.` : base;
		}
		return rows.every((row) => excluded.has(row.id))
			? `Every item in ${name} is already picked.`
			: '';
	});

	function isWarm(): boolean {
		return localIndex.bootstrapStateFor(wsSlug) === 'ready';
	}

	/**
	 * Is the local index a source we may reason about ABSENCE from?
	 *
	 * `ready` is not enough. It coexists with `pendingResync`:
	 * `localIndex` hydrates from the IDB cache and serves those rows while
	 * delta-sync catches up, so during that window a row that EXISTS can be
	 * missing from the snapshot. Presence in the index is still evidence — the
	 * row was real when it was cached — but absence is not, and absence is
	 * exactly what the create row is derived from.
	 *
	 * `showCreate` and the empty-list messages ask this. Search and listing deliberately keep using
	 * `isWarm`: showing cached rows during a resync is right, and it is only
	 * the inference "therefore no such item exists" that the cache cannot bear.
	 */
	function indexCanProveAbsence(): boolean {
		return isWarm() && !localIndex.pendingResyncFor(wsSlug);
	}

	/** Hide excluded rows, then bound the list. Applied to every path. */
	function present(rows: ItemIndexRow[]): ItemIndexRow[] {
		const out: ItemIndexRow[] = [];
		for (const row of rows) {
			if (excluded.has(row.id)) continue;
			out.push(row);
			if (out.length >= limit) break;
		}
		return out;
	}

	/**
	 * Empty-query listing. Scoped pickers show the target collection
	 * most-recently-updated first (`getByCollection` already returns that
	 * order); an unscoped picker shows nothing, because "every item in the
	 * workspace, newest first" is not a useful prompt.
	 */
	function recent(): ItemIndexRow[] {
		// Deliberately independent of `source`: an empty-query LISTING is not a
		// search, `/search` cannot answer one (it requires a `q`), and the index
		// holds the rows either way. A server-backed picker therefore still opens
		// with its collection listed, and only its QUERIES go to the server.
		if (!collection || !isWarm()) return [];
		return localIndex.getByCollection(wsSlug, collection);
	}

	function warmSearch(q: string): ItemIndexRow[] {
		const hits = localSearch.search(wsSlug, q, {
			collection,
			// Over-ask so exclusions can't empty a full page of results. Sized
			// against the exclusion set the caller has RIGHT NOW; a later one is
			// handled by `results` re-filtering, which can only shrink the list.
			limit: limit + excluded.size,
		});
		const rows: ItemIndexRow[] = [];
		for (const hit of hits) {
			const row = localIndex.findByIdOrSlug(wsSlug, hit.id);
			if (row) rows.push(row);
		}
		return rows;
	}

	async function coldSearch(q: string, mySeq: number) {
		// IDENTITY fence (BUG-3105). `seq` is a supersession counter and nothing
		// more — it does not move when the signed-in user changes, so without
		// this the previous identity's search results paint into the next
		// identity's picker. Search results are user-scoped by the server, which
		// is exactly why showing them to someone else matters.
		const isSameIdentity = authStore.identityFence();
		loading = true;
		try {
			const res = await api.search(q, { workspace: wsSlug, collection });
			if (!isSameIdentity()) return;
			if (mySeq !== seq) return;
			const rows = (res.results ?? []).map((r) => r.item);
			rawResults = rows;
			// A TRUNCATED page is not an answer to "does this exact title
			// exist" — the row could be on a page we never fetched. Same defect as
			// trusting the local ranker's window, arriving from the server side.
			//
			// Completeness is read from the PAGE LENGTH, not from `total`.
			// `total` cannot answer it: when the count query
			// fails, `store.search` sets total = -1, floors it to 0, and then
			// floors it again to `len(results)` — "Ensure total is never less
			// than actual results", search.go:604-608 — so a failed count is
			// indistinguishable on the wire from an exact-fit page. A page
			// SHORTER than the limit the server echoes back is proof there is no
			// next page, and it holds whatever the count did. A full page is not
			// proof either way, so it does not count as an answer.
			const pageLimit = res.limit ?? 0;
			coldAnswered = pageLimit > 0 && rows.length < pageLimit;
			outcome = 'answered';
			activeId = null;
		} catch {
			if (!isSameIdentity()) return;
			if (mySeq !== seq) return;
			rawResults = [];
			coldAnswered = false;
			outcome = 'failed';
			activeId = null;
		} finally {
			if (mySeq === seq) loading = false;
		}
	}

	/**
	 * One entry point for every query change. Invalidates whatever was in
	 * flight FIRST, so no branch below can be repopulated by its predecessor.
	 */
	function runQuery() {
		clearTimeout(debounceTimer);
		const mySeq = ++seq;
		const q = query.trim();
		outcome = 'none';

		if (!q) {
			loading = false;
			rawResults = recent();
			activeId = null;
			return;
		}

		// `source: 'server'` skips the warm branch entirely — not as a fallback
		// but as the caller's declared model, since only the server's FTS can
		// match item body content.
		if (source === 'index' && isWarm()) {
			loading = false;
			rawResults = warmSearch(q);
			outcome = 'answered';
			activeId = null;
			return;
		}

		rawResults = [];
		// The previous answer described the PREVIOUS query. This is the line
		// that makes `coldAnswered` mean "answered for what is in the box now",
		// and with the `loading` term gone it is load-bearing on its own: drop
		// it and query B offers a create row on the strength of query A's
		// answer, while B is still in flight.
		coldAnswered = false;
		activeId = null;
		loading = true;
		debounceTimer = setTimeout(() => coldSearch(q, mySeq), COLD_SEARCH_DEBOUNCE_MS);
	}

	/** Focus first: the button that has it is removed once the search starts. */
	function retry() {
		inputEl?.focus();
		runQuery();
	}

	function choose(row: ItemIndexRow) {
		onselect(row);
	}

	/**
	 * Plain `let` for the same reason `seq` is (CONVE-1688): written in a
	 * handler, read in a handler, never rendered. Making it `$state` would put a
	 * write inside the effect graph for a value nothing displays.
	 */
	let creating = false;

	async function invokeCreate() {
		if (creating || !oncreate) return;
		const title = createTitle;
		if (!title) return;
		// IDENTITY fence (BUG-3105), captured before the hand-off and passed UP.
		// This picker cannot fence the request itself — `oncreate` belongs to the
		// caller, which owns the API call — so the honest fix is to give the
		// caller something it can check on the far side of its own await. That is
		// the inverse of the shape this family kept finding: not a child that
		// forgot to fence, but a child that left the parent unable to.
		const isSameIdentity = authStore.identityFence();
		creating = true;
		try {
			await oncreate(title, isSameIdentity);
		} catch {
			// The caller owns the error surface — see the `oncreate` prop doc.
			// Swallowed rather than rethrown so an unhandled rejection cannot
			// escape a keydown handler.
		} finally {
			// A write to a destroyed instance is a no-op, so this needs no fence.
			creating = false;
		}
	}

	function activate(option: PickerOption) {
		if (option.kind === 'create') {
			void invokeCreate();
			return;
		}
		choose(option.row);
	}

	function onKeydown(e: KeyboardEvent) {
		if (e.key === 'ArrowDown') {
			if (options.length === 0) return;
			e.preventDefault();
			const next = activeIndex < options.length - 1 ? activeIndex + 1 : options.length - 1;
			activeId = options[next]?.id ?? null;
			return;
		}
		if (e.key === 'ArrowUp') {
			if (options.length === 0) return;
			e.preventDefault();
			const next = activeIndex - 1;
			activeId = next >= 0 ? (options[next]?.id ?? null) : null;
			return;
		}
		if (e.key === 'Enter') {
			if (activeIndex < 0 || activeIndex >= options.length) return;
			e.preventDefault();
			activate(options[activeIndex]);
			return;
		}
		if (e.key === 'Escape') {
			// Consume ONLY what this picker actually closes.
			//
			// The stopPropagation is belt-and-braces rather than load-bearing:
			// the page's Escape driver is a bubble-phase
			// `<svelte:window onkeydown>`, so it WOULD see the key — but it
			// returns early for text-entry targets before running the escape
			// stack, and this is a text input. Keeping it means the picker's
			// behaviour does not depend on that bail staying in place, and
			// declining still leaves the key untouched for anything that does
			// look at it.
			if (query) {
				e.preventDefault();
				e.stopPropagation();
				query = '';
				runQuery();
				return;
			}
			if (oncancel) {
				e.preventDefault();
				e.stopPropagation();
				oncancel();
			}
		}
	}

	onDestroy(() => {
		// `clearTimeout` is the part that matters and the part that is testable:
		// closing the picker inside the debounce window means the request is
		// never sent at all.
		//
		// The `seq` bump is belt-and-braces for a request already in flight, and
		// deliberately kept even though NO test can kill its removal — a
		// destroyed instance renders nothing, so a late write to its state is
		// unobservable by construction. Said plainly here rather than defended by
		// a test that would pass either way.
		seq++;
		clearTimeout(debounceTimer);
	});

	// Open a scoped picker with its recent list already populated, and focus the
	// input when the caller asked for it.
	//
	// `onMount`, deliberately, not `$effect`: `runQuery` reads `query` and
	// writes `results`, so as an effect it would re-run on every keystroke in
	// addition to `oninput` — two dispatches per character, each bumping `seq`
	// and cancelling the other's cold search. CONVE-1688's neighbourhood; the
	// lifecycle hook says "once, at open" without relying on that reasoning
	// holding as the body grows.
	onMount(() => {
		runQuery();
		if (autofocus) inputEl?.focus();
	});

	// Keep an OPEN picker current with the local index.
	//
	// Four ways it went stale, all the same missing
	// dependency. A picker can open BEFORE the workspace index has hydrated, and
	// a scoped one then has nothing to list — `recent()` returns [] while cold,
	// and nothing re-ran it. Once open it holds a COPY of the rows, so
	// a delta landing while it is on screen left it showing what the workspace
	// used to contain. The first fix for that tracked the wrong
	// signal, missing every mutation that does not advance the cursor.
	// And `excludeIds` arriving late — `ItemDetail` loads `itemLinks`
	// asynchronously, so a picker opened before that resolves was offering items
	// that are already linked.
	//
	// Tracked reads are the two signals that say the INDEX changed: the bootstrap
	// state and `localSearch.epoch(ws)`. The exclusion set is not one of them —
	// `results` derives through `present()`, so a late `excludeIds` re-filters on
	// its own, without a re-query and therefore without a request on the
	// server-backed caller.
	//
	// The epoch, NOT the workspace cursor. A cursor-based version
	// misses every cursorless mutation — `localIndex.upsert()` /
	// `remove()` (optimistic creates, edits, the 403 purge) update the rows and
	// mirror to `localSearch` without advancing it. The epoch is bumped by every
	// `localSearch` write, and EVERY `localIndex` path that touches `state.items`
	// mirrors there — `applyDelta`, `upsert`, `remove`, `removeByCollection`,
	// `applyRetag`, `reset` — so it strictly dominates the cursor as a
	// "something changed" signal. It exists for exactly this consumer shape:
	// its own doc comment describes an `$effect` re-deriving search results,
	// added for the identical staleness bug in TASK-1364.
	//
	// Everything else is read inside `untrack` — reading `query` or `results`
	// reactively would re-run this on every keystroke, racing `oninput` and
	// bumping `seq` twice per character, which is also why `onMount` rather than
	// an effect owns the first run (CONVE-1688's neighbourhood).
	//
	// The re-list PRESERVES the highlighted row by id rather than skipping when
	// the user has typed. Recomputing the index is what makes the refresh safe:
	// re-running blind would take back a row the user had arrowed down to, at a
	// moment they cannot predict — a keystroke they never made. If the row is
	// gone from the new results, the highlight clears rather than silently
	// pointing at whatever slid into that position.
	$effect(() => {
		const state = localIndex.bootstrapStateFor(wsSlug);
		// Read for its dependency; the value carries no meaning here.
		localSearch.epoch(wsSlug);
		// TRACKED, by being read right here: the scope itself.
		// Every other read below is untracked to keep this effect off the
		// keystroke path, and `collection` was swept up in that — but it is not
		// a per-keystroke value, it is the question the results answer.
		// `ItemDetail` can change a relation field's declared target (a schema
		// edit, or an SSE-driven refresh) without remounting this picker, and
		// the rows then on screen belong to the collection it USED to point at
		// while remaining selectable under the new one. Predates U8 (it arrived
		// with the extraction in TASK-2862); fixed here because U8 makes
		// `collection` load-bearing in a new way — it is now the destination an
		// inline create writes to.
		//
		// A SCOPE CHANGE is also not an index delta, and the two need opposite
		// handling below, so decide which this run is while the reads are still
		// tracked. Computing the pair is what SUBSCRIBES to it;
		// a separate `void collection` alongside was redundant and went, since
		// its mutant could not be killed.
		const scope = `${wsSlug}\u0000${collection ?? ''}`;
		// No `lastScope !== null` guard on the first run: its mutant could not be
		// killed, because at mount the query box is empty, so the only branch
		// that reads `scopeChanged` (the server-source early return, which needs
		// a non-empty query) is unreachable then. Measured, not assumed — a line
		// that cannot change an outcome does not get to look like a guard.
		const scopeChanged = scope !== lastScope;
		lastScope = scope;
		untrack(() => {
			if (state !== 'ready') {
				// The workspace's state was DROPPED — `localIndex.reset()` on
				// sign-out, a 403 membership purge, or a workspace deletion. It
				// bumps the search epoch on its way out, so this effect runs, and
				// leaving early would strand rows the viewer may no longer be
				// allowed to see: still listed, still selectable, and a late cold
				// response still able to add more.
				//
				// Unconditional, after measuring that a guard on "actually showing
				// or awaiting something" was dead: on the ordinary cold mount this
				// runs once with nothing to clear, and every other non-ready run
				// reaches it with state worth dropping either way. A mutant that
				// removed the guard could not be killed, so the guard went instead
				// of acquiring a comment claiming it protects something.
				//
				// `seq++` is what stops an in-flight response landing after the
				// reset; `clearTimeout` stops one that has not been sent yet.
				seq++;
				clearTimeout(debounceTimer);
				rawResults = [];
				// The rows this answer described were just dropped, so it
				// describes nothing. Without this the picker
				// offers to create over a purged workspace.
				coldAnswered = false;
				outcome = 'none';
				activeId = null;
				loading = false;
				// INVALIDATED, not committed and not left alone. `lastScope` means "the
				// scope the rows on screen answer for", and this branch just removed the
				// rows — so after it they answer for nothing, which is what null says.
				//
				// Both neighbouring mistakes fall out of that one reading. A
				// scope change arriving while the state is dropped must not be
				// forgotten at hydration; and rehydrating on the SAME scope must
				// not compare equal, or a server-sourced picker takes the early
				// return below and sits empty forever, its rows cleared and
				// nothing left to re-query it.
				//
				// This also settles WHERE the commit above belongs: deferring it
				// past the early return was a second mechanism aimed at the
				// first of those two, and with this invalidation in place it
				// changed no outcome — its mutant could not be killed, so it
				// went. One rule, stated once.
				lastScope = null;
				return;
			}
			// Server-sourced QUERIES are not re-issued on an index change: the
			// index is not their source of truth, and a request per delta is
			// exactly the rate-limiter pressure the debounce exists to avoid. The
			// empty-query LISTING still comes from the index, so it does refresh.
			//
			// A SCOPE change is the exception, and it is the reason this early
			// return is conditional. Rows fetched for the old
			// workspace or collection are not merely stale, they are answers to a
			// different question — and left in place they stay selectable under
			// the new scope. Re-querying costs one request at an event that
			// happens when a schema is edited or a pane is retargeted, not per
			// delta, so the rate-limiter argument does not reach it.
			if (source === 'server' && query.trim() && !scopeChanged) return;
			const keep = activeId;
			runQuery();
			activeId = keep;
		});
	});
</script>

<div class="item-picker">
	<input
		type="text"
		class="picker-input"
		role="combobox"
		aria-label={label}
		aria-expanded={options.length > 0}
		aria-controls="picker-results-{uid}"
		aria-autocomplete="list"
		aria-activedescendant={activeIndex >= 0 ? `picker-option-${uid}-${activeIndex}` : undefined}
		{placeholder}
		bind:this={inputEl}
		bind:value={query}
		oninput={runQuery}
		onkeydown={onKeydown}
	/>

	<!-- Always mounted: a live region has to exist before its text changes for
	     the change to be announced. The button stays outside it. -->
	<div class="picker-status" class:idle={!statusText}>
		<span role="status">{statusText}</span>
		{#if failed}
			<button type="button" class="picker-retry" onclick={retry}>Try again</button>
		{/if}
	</div>

	{#if !loading && options.length > 0}
		<div class="picker-results" role="listbox" id="picker-results-{uid}" aria-label={label}>
			{#each options as option, i (option.id)}
				{#if option.kind === 'create'}
					<button
						type="button"
						class="picker-result picker-create"
						class:active={i === activeIndex}
						role="option"
						id="picker-option-{uid}-{i}"
						aria-selected={i === activeIndex}
						onclick={() => void invokeCreate()}
					>
						<span class="picker-create-mark" aria-hidden="true">+</span>
						<span class="picker-title">
							Create "{createTitle}" in {createLabel ?? collection}
						</span>
					</button>
				{:else}
					<button
						type="button"
						class="picker-result"
						class:active={i === activeIndex}
						role="option"
						id="picker-option-{uid}-{i}"
						aria-selected={i === activeIndex}
						onclick={() => choose(option.row)}
					>
						{#if formatItemRef(option.row)}
							<span class="picker-ref">{formatItemRef(option.row)}</span>
						{/if}
						<span class="picker-title">{option.row.title}</span>
					</button>
				{/if}
			{/each}
		</div>
	{/if}
</div>

<style>
	/*
	 * Self-contained by necessity, not by preference: Svelte scopes styles per
	 * component, so a shared class NAME would silently render unstyled in every
	 * host (the note on ItemDetail's `.timeline-*` copy records that lesson).
	 *
	 * Sized in `em` throughout so a host sets the picker's scale once on its own
	 * wrapper — ItemDetail's relationships form wants 0.8rem, the properties
	 * panel (U2) wants its own — and every part scales together.
	 */
	.item-picker {
		display: flex;
		flex-direction: column;
		gap: var(--space-2);
		min-width: 0;
	}

	.picker-input {
		width: 100%;
		padding: var(--space-1) var(--space-2);
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		background: var(--bg-primary);
		color: var(--text-primary);
		font-size: 1em;
		font-family: inherit;
	}

	.picker-status {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 0 var(--space-2);
		padding: var(--space-2);
		color: var(--text-muted);
		font-size: 1em;
		overflow-wrap: anywhere;
	}

	/* Out of the flow, so the empty region adds no space or gap. Not
	   `display: none`, which would drop it from the accessibility tree. */
	.picker-status.idle {
		position: absolute;
		padding: 0;
	}

	.picker-status > span {
		min-width: 0;
	}

	.picker-retry {
		padding: 0;
		border: none;
		background: none;
		color: var(--text-secondary);
		font: inherit;
		text-decoration: underline;
		cursor: pointer;
	}

	.picker-retry:hover {
		color: var(--text-primary);
	}

	@media (pointer: coarse) {
		.picker-retry {
			min-width: 44px;
			min-height: 44px;
		}
	}

	.picker-results {
		display: flex;
		flex-direction: column;
		gap: 1px;
		max-height: 200px;
		overflow-y: auto;
	}

	.picker-result {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		padding: var(--space-2);
		background: var(--bg-primary);
		border: none;
		border-radius: var(--radius-sm);
		color: var(--text-primary);
		text-align: left;
		cursor: pointer;
		font-size: 1em;
		font-family: inherit;
		min-width: 0;
	}

	.picker-result:hover,
	.picker-result.active {
		background: var(--bg-hover);
	}

	.picker-ref {
		flex-shrink: 0;
		color: var(--text-muted);
		font-family: var(--font-mono);
		font-size: 0.94em;
	}

	.picker-title {
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}

	/*
	 * The create row reads as an action, not as another item — it is the one
	 * row that mints something. Muted until it is the active/hovered row, which
	 * `.picker-result`'s own rule already handles.
	 */
	.picker-create {
		color: var(--text-secondary, var(--text-muted));
	}

	.picker-create-mark {
		flex-shrink: 0;
		color: var(--text-muted);
		font-family: var(--font-mono);
		font-size: 0.94em;
	}
</style>
