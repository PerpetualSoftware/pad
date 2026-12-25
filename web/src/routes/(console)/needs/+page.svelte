<script lang="ts">
	import { onDestroy, onMount, tick, untrack } from 'svelte';
	import { homeLive } from '#lib/services/homeLive.ts';
	import { reloadFailedOnRecovery } from '#lib/services/connectivity.svelte.ts';
	import { loadFailure } from '#lib/api/loadFailure.ts';
	import { api } from '#lib/api/client.ts';
	import Button from '#lib/components/common/Button.svelte';
	import PageHeader from '#lib/components/common/PageHeader.svelte';
	import HomePaneHost from '#lib/components/home/HomePaneHost.svelte';
	import type { HomePaneTarget } from '#lib/components/home/homePane.ts';
	import { viewport } from '#lib/stores/breakpoint.svelte.ts';
	import { paneOverlay } from '#lib/stores/paneOverlay.svelte.ts';
	import NeedsRowView from '#lib/components/needs/NeedsRow.svelte';
	import type { GiveTarget } from '#lib/components/needs/NotMinePicker.svelte';
	import {
		createGiveTargetCache,
		errMsg,
		gaveMessage,
		giveTo,
		markedMessage,
		markNotMine,
		undoNotMine as undoNotMineFlow,
		type Gave
	} from '#lib/components/needs/notMineActions.ts';
	import { toastStore } from '#lib/stores/toast.svelte.ts';
	import { createBackPlace, pageScroller } from '#lib/scroll/backPlace.svelte.ts';
	import { createScrollRestoration } from '#lib/scroll/restore.svelte.ts';
	import type { NeedsRow, NeedsSort, NeedsView } from '#lib/types/index.ts';
	import { arrange, groupFromOwn, groupPage, keyOf, replaceGroup, type NeedsGroup } from './needsGroups';
	import { readNeedsPlace, type NeedsPlace } from './needsPlace';

	// "Needs you" (TASK-3923, IDEA-3906 unit A6): what is waiting on this person
	// across every workspace, oldest first by default. Dismiss and Defer hide a
	// row for this person only; Restore brings it back.

	let column = $state<HTMLElement>();
	let paneHost = $state<HomePaneHost>();
	const openInPane = $derived(viewport.isMobile ? undefined : (target: HomePaneTarget) => paneHost?.open(target));

	const SORTS: { value: NeedsSort; label: string }[] = [
		{ value: 'age', label: 'Oldest waiting' },
		{ value: 'importance', label: 'Importance' },
		{ value: 'simplicity', label: 'Simplicity' }
	];

	let sort = $state<NeedsSort>('age');
	let view = $state<NeedsView>('active');

	// One group per workspace with rows in the view, whether or not page 1 holds
	// any of them; a group short of rows loads its own (TASK-4692).
	let groups = $state.raw<NeedsGroup[]>([]);
	let rows = $derived(groups.flatMap((g) => g.rows));
	let total = $state(0);
	let hidden = $state(0);
	let degraded = $state<string[]>([]);
	let loading = $state(true);
	// A quiet refetch is in flight. It shows "Loading…" only when there are no
	// groups to keep on screen.
	let refetching = $state(false);
	// The Show more requests in flight, by workspace slug. An answer whose entry
	// is gone or replaced writes nothing.
	let showing = $state.raw<Record<string, { request: number; from: HTMLElement | null }>>({});
	let loadError = $state('');
	// The failure behind `loadError` is a refusal, which a retry cannot fix. Not rendered.
	let loadRefused = false;
	let actionError = $state('');
	let busy = $state<Record<string, boolean>>({});
	// The one open row menu: a row key for its defer menu (or the compact
	// row's sheet), the key plus MORE for its ⋯ menu. Opening another closes it.
	let openMenu = $state('');
	const MORE = '#more';

	// The rows with their context open, by row key, each with the previews shown whole.
	let contexts = $state.raw<ReadonlyMap<string, readonly string[]>>(new Map());
	// The contexts Back opened that have not loaded yet. The scroll offset waits
	// for them: above it, each one still has to take its height.
	let arriving = $state.raw<ReadonlySet<string>>(new Set());
	function setContext(key: string, full: readonly string[] | null) {
		const next = new Map(contexts);
		if (full) next.set(key, full);
		else next.delete(key);
		contexts = next;
	}
	function contextLoaded(key: string) {
		if (arriving.has(key)) arriving = new Set([...arriving].filter((k) => k !== key));
	}

	// Back returns to the sort, the view, the groups opened with Show more, the
	// contexts and the scroll offset the page was left with.
	const scroll = createScrollRestoration({ ready: () => !loading && !loadError && arriving.size === 0, scrollTarget: pageScroller });
	// The place Back returned to, until the load for it lands. Plain: no effect reads it.
	let returning: NeedsPlace | null = null;
	let returningTop = 0;
	function dropPlace() {
		returning = null;
		arriving = new Set();
		scroll.snapshot.restore(0);
	}
	const place = createBackPlace<NeedsPlace>({
		id: 'needs-place',
		capture: () =>
			returning ?? {
				sort,
				view,
				opened: groups.filter((g) => g.ownRequest > 0 || showing[g.slug]).map((g) => g.slug),
				contexts: rows.flatMap((r) => {
					const full = contexts.get(keyOf(r));
					return full ? [{ row: keyOf(r), full: [...full] }] : [];
				}),
				top: arriving.size > 0 ? returningTop : scroll.snapshot.capture()
			},
		read: readNeedsPlace,
		restore: (to) => {
			returning = to;
			sort = to.sort;
			view = to.view;
			contexts = new Map(to.contexts.map((open) => [open.row, open.full]));
			arriving = new Set(contexts.keys());
			returningTop = to.top;
			scroll.snapshot.restore(to.top);
		},
		forget: () => {
			dropPlace();
			sort = 'age';
			view = 'active';
			contexts = new Map();
		}
	});
	// A context goes with its row. One that Back opened is not waited for then.
	$effect(() => {
		if (loading) return;
		const here = new Set(rows.map(keyOf));
		untrack(() => {
			if ([...contexts.keys()].some((key) => !here.has(key))) contexts = new Map([...contexts].filter(([key]) => here.has(key)));
			if ([...arriving].some((key) => !here.has(key))) arriving = new Set([...arriving].filter((key) => here.has(key)));
		});
	});
	// A reader who uses the list while the contexts load has chosen another place.
	$effect(() => {
		if (loading || arriving.size === 0) return;
		const stay = () => {
			arriving = new Set();
			scroll.snapshot.restore(0);
		};
		const uses = ['wheel', 'touchstart', 'pointerdown', 'keydown'] as const;
		for (const type of uses) window.addEventListener(type, stay, { passive: true });
		return () => {
			for (const type of uses) window.removeEventListener(type, stay);
		};
	});

	// Every list request takes a ticket; only the newest ticket may write state,
	// so a slow response for an old sort or view cannot overwrite a newer one.
	let ticket = 0;

	// Numbers every load and Show more in the order they started, so a landing
	// answer can tell which rows are newer than its own.
	let requests = 0;

	// The groups' order, set by a visible load and kept until the next one, so
	// nothing the reader does to a row moves the group it is in. Plain: no
	// effect or template reads it.
	let order: string[] = [];

	// The server's maximum page.
	const GROUP_LIMIT = 200;
	const groupParams = (s: NeedsSort, v: NeedsView, workspace: string) => ({ sort: s, view: v, workspace, limit: GROUP_LIMIT });

	// Rows this person acted on, per view, with the order the action COMPLETED
	// in. A list request that started before that cannot be trusted about the
	// row (its page may predate the PUT), so its rows are filtered; a request
	// that started after is served by the committed state and passes untouched.
	let actionsDone = 0;
	const acted: Record<NeedsView, Map<string, number>> = { active: new Map(), hidden: new Map() };

	function trusted(rs: NeedsRow[], v: NeedsView, startedAt: number): NeedsRow[] {
		const m = acted[v];
		if (m.size === 0) return rs;
		return rs.filter((r) => (m.get(keyOf(r)) ?? 0) <= startedAt);
	}

	// AT MOST ONE refetch per completed action (TASK-3923). Three paths want
	// one: a stale response accepted, an action that completed without
	// settling the current rows (H-F2), and a change that emptied the rows while
	// the counts say more remain (H-F1). They all go through here; `refetchedFor` records
	// the actionsDone a refetch was issued for, so whichever fires first wins.
	// A refetch starts after the action completed, so it is never stale itself.
	let refetchedFor = -1;
	function requestRefetch() {
		if (refetchedFor >= actionsDone) return;
		refetchedFor = actionsDone;
		void load(sort, view, true);
	}

	// H-F1: no row is loaded but the counts say more waits. The server now
	// excludes the held rows, so page 1 is the next work.
	function refillIfEmpty() {
		if (rows.length === 0 && total > 0) requestRefetch();
	}

	// `quiet` is used by requestRefetch (TASK-3923) and the home_changed hint
	// below: an automatic correction must not look like a page reload. It leaves `loading`, the
	// errors and the rendered list alone until its response lands (through the
	// ticket guard, as any load), and a FAILED quiet load changes nothing on
	// screen. Mount, sort and view toggles and Try again are not quiet.
	//
	// A quiet load asks again for each group that loaded its own rows, or is
	// about to, and applies the answers together with page 1, so no group
	// collapses. A visible load starts over: page 1 only, in the server's order.
	// The first load after a Back also asks for the groups that were open then.
	async function load(s: NeedsSort, v: NeedsView, quiet = false) {
		const mine = ++ticket;
		const startedAt = actionsDone;
		const request = ++requests;
		// A quiet load that supersedes a visible one stands in for it.
		const fresh = !quiet || loading;
		const reopen = fresh ? (returning?.opened ?? []) : [];
		const own = fresh ? reopen.map((slug) => ({ slug, name: slug })) : groups.filter((g) => g.ownRequest > 0 || showing[g.slug]);
		let stale = false;
		if (fresh) showing = {};
		if (fresh && !returning) contexts = new Map();
		if (quiet) {
			refetching = true;
		} else {
			refetching = false;
			loading = true;
			loadError = '';
			actionError = '';
		}
		try {
			const [res, ...ownRes] = await Promise.all([
				api.needs.list({ sort: s, view: v }),
				...own.map((g) => {
					const rows = api.needs.list(groupParams(s, v, g.slug));
					// A group that cannot be reopened keeps its rows from page 1.
					return fresh ? rows.catch(() => null) : rows;
				})
			]);
			if (mine !== ticket) return;
			stale = startedAt < actionsDone;
			let next = groupPage(trusted(res.rows ?? [], v, startedAt), res.workspaces ?? []);
			let sum = res.total ?? 0;
			const put = (g: NeedsGroup) => {
				const r = replaceGroup(next, g);
				next = r.groups;
				sum += r.delta;
			};
			own.forEach((g, i) => {
				const answer = ownRes[i];
				if (answer) put(groupFromOwn(g.slug, g.name, answer, trusted(answer.rows ?? [], v, startedAt), request));
			});
			returning = null;
			// A group that loaded its own rows after this load started holds newer ones.
			if (!fresh) groups.filter((g) => g.ownRequest > request).forEach(put);
			// This answer is newer than a Show more that started before it, so it
			// completes that press.
			const answered = own.map((g) => g.slug).filter((slug) => showing[slug]?.request < request);
			const placeFocus = answered.map(holdFocus);
			showing = Object.fromEntries(Object.entries(showing).filter(([slug]) => !answered.includes(slug)));
			if (fresh) order = [];
			groups = arrange(next, order);
			total = Math.max(0, sum);
			hidden = res.hidden ?? 0;
			degraded = res.degraded ?? [];
			placeFocus.forEach((place) => place());
			loadError = '';
		} catch (e) {
			if (mine !== ticket) return;
			if (!fresh) {
				// Keep the rows, counts and degraded list exactly as they are.
				console.warn('needs: background refresh failed');
				return;
			}
			// Nothing from the previous view survives next to the error. `hidden`
			// does: it counts everything this person hid, whatever the sort or
			// view, so it is still true, and 0 would be a false "Hidden (0)".
			groups = [];
			total = 0;
			degraded = [];
			loadError = e instanceof Error ? e.message : 'Failed to load';
			loadRefused = !loadFailure('', e).retryable;
		} finally {
			if (mine === ticket) {
				loading = false;
				refetching = false;
			}
		}
		// THE CLASS FIX (TASK-3923): a response whose request started before
		// the latest completed dismiss/defer/restore was served by a state that may
		// predate it. `trusted` keeps the acted row from flickering back, but its
		// counts (and a destination view's rows) can still be wrong, so ask again:
		// that request starts after every completed action, so it is authoritative.
		// Exactly one refetch per stale response, and it is not stale itself (its
		// startedAt is the current actionsDone), so it cannot trigger another
		// unless a NEW action completes meanwhile. It goes through the ticket
		// guard like any load: a later sort or view change supersedes it.
		if (stale) requestRefetch();
	}

	/** Loads the rows group `slug` is missing. Pressed again, it continues where the last answer ended. */
	async function showMore(slug: string, button: HTMLElement) {
		const pressed = groups.find((g) => g.slug === slug);
		if (!pressed || showing[slug]) return;
		const request = ++requests;
		const startedAt = actionsDone;
		const v = view;
		const cursor = pressed.cursor;
		// Safari does not focus a button on click; then there is no focus to place.
		const from = document.activeElement === button ? button : null;
		const current = () => showing[slug]?.request === request;
		const finish = () => {
			const { [slug]: _done, ...rest } = showing;
			showing = rest;
		};
		showing = { ...showing, [slug]: { request, from } };
		actionError = '';
		try {
			const res = await api.needs.list({ ...groupParams(sort, v, slug), ...(cursor ? { cursor } : {}) });
			if (!current()) return;
			// `hidden` and `degraded` cover this workspace only here, so they are not written.
			const shown = cursor ? (groups.find((g) => g.slug === slug)?.rows ?? []) : [];
			const { groups: next, delta } = replaceGroup(
				groups,
				groupFromOwn(slug, pressed.name, res, trusted(res.rows ?? [], v, startedAt), request, shown)
			);
			const placeFocus = holdFocus(slug);
			finish();
			groups = arrange(next, order);
			total = Math.max(0, total + delta);
			placeFocus();
		} catch (e) {
			if (!current()) return;
			const placeFocus = holdFocus(slug);
			finish();
			actionError = e instanceof Error ? e.message : 'Failed to load more';
			placeFocus();
			return;
		}
		// Same class fix as `load`.
		if (startedAt < actionsDone) requestRefetch();
		refillIfEmpty();
	}

	/**
	 * Keyboard place for a Show more that is about to end. The button is disabled
	 * while it runs and gone once the group is complete, and the browser drops
	 * focus to the body for both. Call this before the rows change and the result
	 * after: focus goes to the first row that is new, or back to the button when
	 * none is. Focus the person moved elsewhere meanwhile is left alone.
	 */
	function holdFocus(slug: string): () => void {
		const from = showing[slug]?.from;
		const active = document.activeElement;
		if (!from || (active && active !== from && active !== document.body)) return () => {};
		const section = from.closest('section');
		const had = new Set(rows.map(keyOf));
		return () =>
			void tick().then(() => {
				const first = groups.find((g) => g.slug === slug)?.rows.find((r) => !had.has(keyOf(r)));
				const el = first && [...(section?.querySelectorAll<HTMLElement>('[data-ref]') ?? [])].find((li) => li.dataset.ref === first.item.ref);
				const target = el ? el.querySelector<HTMLElement>('a[href], button:not(:disabled)') : from;
				target?.focus();
			});
	}

	// A home_changed hint refetches quietly. It is skipped while a Show more is in
	// flight; the next hint, action, sort or view change reloads. Before the first
	// load there is nothing to refetch.
	onMount(() =>
		homeLive.register(() => {
			if (!place.arrived) return;
			if (Object.keys(showing).length > 0) return;
			void load(sort, view, true);
		})
	);

	// Only the error card reloads, never a list with rows on screen.
	onDestroy(reloadFailedOnRecovery({
		key: () => `${view}/${sort}`,
		loading: () => loading || refetching,
		failed: () => !!loadError && !loadRefused && groups.length === 0,
		load: () => load(sort, view)
	}));

	// The one effect: refetch whenever the sort or the view changes.
	$effect(() => {
		if (!place.arrived) return;
		const s = sort;
		const v = view;
		untrack(() => {
			// Another sort or view than the one returned to starts at its own place.
			if (returning?.sort !== s || returning.view !== v) dropPlace();
			void load(s, v);
		});
	});

	/** The row left this view: drop it and move the counts by one, locally. */
	function settle(row: NeedsRow, hiddenDelta: number) {
		groups = arrange(
			groups.map((g) =>
				g.slug === row.workspace.slug
					? { ...g, count: g.count - 1, rows: g.rows.filter((r) => keyOf(r) !== keyOf(row)) }
					: g
			),
			order
		);
		total = Math.max(0, total - 1);
		hidden = Math.max(0, hidden + hiddenDelta);
		refillIfEmpty();
	}

	/** The row's action completed and it moved from `from` to the other view. */
	function landed(row: NeedsRow, from: NeedsView) {
		const k = keyOf(row);
		const to: NeedsView = from === 'active' ? 'hidden' : 'active';
		acted[from].set(k, ++actionsDone);
		acted[to].delete(k);
		if (openMenu === k || openMenu === k + MORE) openMenu = '';
		// Counts belong to the list that showed the row; a list loaded since
		// (a quick sort or view change) never counted it as ours to adjust.
		if (view === from && rows.some((r) => keyOf(r) === k)) {
			settle(row, from === 'active' ? 1 : -1);
		} else {
			// H-F2: the current rows were not settled (another view, or a list
			// that started and landed while this call was in flight and so was
			// accepted as fresh). Ask the server again.
			requestRefetch();
		}
	}

	/** Runs `fn` with the row marked busy; a second action on it meanwhile is dropped. */
	async function withBusy(row: NeedsRow, fn: () => Promise<void>) {
		const k = keyOf(row);
		if (busy[k]) return;
		busy = { ...busy, [k]: true };
		actionError = '';
		try {
			await fn();
		} finally {
			const { [k]: _gone, ...rest } = busy;
			busy = rest;
		}
	}

	/** `from` is the view the action is taken in; the row leaves it for the other. */
	function act(row: NeedsRow, call: () => Promise<unknown>, from: NeedsView, after?: () => void) {
		return withBusy(row, async () => {
			try {
				await call();
			} catch (e) {
				actionError = errMsg(e);
				return;
			}
			landed(row, from);
			after?.();
		});
	}

	const dismiss = (row: NeedsRow) =>
		act(row, () => api.needs.snooze(row.workspace.slug, row.item.ref, { kind: 'dismiss', marker: row.marker }), 'active');
	const defer = (row: NeedsRow, deferUntil: string) =>
		act(
			row,
			() =>
				api.needs.snooze(row.workspace.slug, row.item.ref, {
					kind: 'defer',
					defer_until: deferUntil,
					marker: row.marker
				}),
			'active'
		);
	// A not-mine row is restored by deleting the mark, a snoozed one by
	// deleting the snooze; a row holds at most one of the two.
	const restore = (row: NeedsRow) =>
		act(
			row,
			() =>
				row.not_mine
					? api.needs.undoNotMine(row.workspace.slug, row.item.ref)
					: api.needs.restore(row.workspace.slug, row.item.ref),
			'hidden'
		);

	// ── Not mine (TASK-4643) ────────────────────────────────────────────────
	// The flows live in notMineActions (shared with Home, TASK-4686); this page
	// keeps its own busy guard and list bookkeeping around them.

	// Roles and members per workspace, loaded once per page visit.
	const loadTargets = createGiveTargetCache();

	function offerUndo(row: NeedsRow, message: string, gave?: Gave) {
		toastStore.show(message, 'success', undefined, undefined, {
			label: 'Undo',
			onAction: () => void undoNotMine(row, gave)
		});
	}

	const notMine = (row: NeedsRow) =>
		act(row, () => markNotMine(row), 'active', () => offerUndo(row, markedMessage(row.item.ref)));

	/** Give the item to someone else, then mark it not mine (see giveTo). */
	const give = (row: NeedsRow, target: GiveTarget) =>
		withBusy(row, async () => {
			const res = await giveTo(row, target);
			if (!res.ok) {
				actionError = res.message;
				if (res.stage === 'mark') {
					// The reassignment stands. Whether the row still needs the caller is
					// the server's call (an open mention keeps it), so ask it once.
					actionsDone++;
					requestRefetch();
				}
				return;
			}
			landed(row, 'active');
			offerUndo(row, gaveMessage(row.item.ref, target.label), res.gave);
		});

	/** Undo: delete the mark and put back what a give-to changed (see undoNotMine). */
	const undoNotMine = (row: NeedsRow, gave?: Gave) =>
		withBusy(row, async () => {
			const k = keyOf(row);
			const res = await undoNotMineFlow(row, gave);
			if (!res.ok) {
				toastStore.show(res.message, 'error');
				return;
			}
			if (res.notice) toastStore.show(res.notice.message, res.notice.type);
			// As a Restore from the hidden view: the row is back in active, and
			// the server says where it now stands.
			acted.hidden.set(k, ++actionsDone);
			acted.active.delete(k);
			if (view === 'hidden' && rows.some((r) => keyOf(r) === k)) settle(row, -1);
			else requestRefetch();
		});
</script>

<svelte:head><title>Needs you · Pad</title></svelte:head>

<div class="console-row">
<!-- svelte-ignore a11y_click_events_have_key_events -->
<!-- svelte-ignore a11y_no_static_element_interactions -->
<div class="console-column" bind:this={column} tabindex="-1" inert={paneOverlay.mobileOverlayActive}
	onclick={(e) => paneHost?.dismissOnBackgroundClick(e)}>
<div class="console-content">
{#if place.arrived}
<PageHeader
	title={view === 'hidden' ? 'Hidden' : 'Needs you'}
	count={loading ? undefined : total}
	description={view === 'hidden'
		? 'Dismissed items come back when something new happens on them. Deferred items come back at the time you chose, whatever happens. Items you marked not mine come back only when they come back to you: a mention, a waiting status, an assignment or a reminder.'
		: 'What is waiting on you, across every workspace.'}
>
	{#snippet actions()}
		{#if view === 'hidden'}
			<Button variant="secondary" onclick={() => (view = 'active')}>Back to needs you</Button>
		{:else}
			<Button variant="secondary" onclick={() => (view = 'hidden')}>Hidden ({hidden})</Button>
		{/if}
	{/snippet}
</PageHeader>

<div class="sorts" role="group" aria-label="Sort by">
	{#each SORTS as s (s.value)}
		<Button
			size="sm"
			variant={sort === s.value ? 'primary' : 'ghost'}
			aria-pressed={sort === s.value}
			onclick={() => (sort = s.value)}
		>
			{s.label}
		</Button>
	{/each}
</div>

{#if degraded.length > 0}
	<p class="degraded" role="status" data-testid="needs-degraded">
		Scoring was unavailable for {degraded.join(', ')}; those rows may be out of order for importance and simplicity.
	</p>
{/if}
{#if actionError}<p class="error" role="alert" data-testid="needs-action-error">{actionError}</p>{/if}

{#if loading || (refetching && groups.length === 0)}
	<p class="muted">Loading…</p>
{:else if loadError}
	<p class="error" role="alert">{loadError}</p>
	<Button onclick={() => load(sort, view)}>Try again</Button>
{:else if groups.length === 0}
	<p class="muted" data-testid="needs-empty">
		{view === 'hidden' ? 'Nothing is hidden.' : 'Nothing needs you right now.'}
	</p>
{:else}
	{#each groups as g (g.slug)}
		{@const missing = g.count - g.rows.length}
		<section class="group" aria-label={g.name} data-testid="needs-group">
			<h2>{g.name} <span class="count" data-testid="needs-group-count">{missing > 0 ? `${g.rows.length} of ${g.count}` : g.count}</span></h2>
			<ul>
				{#each g.rows as row (keyOf(row))}
					<NeedsRowView
						{row}
						onopenitem={openInPane}
						{view}
						menuOpen={openMenu === keyOf(row)}
						onmenu={(open) => (openMenu = open ? keyOf(row) : openMenu === keyOf(row) ? '' : openMenu)}
						moreOpen={openMenu === keyOf(row) + MORE}
						onmore={(open) => (openMenu = open ? keyOf(row) + MORE : openMenu === keyOf(row) + MORE ? '' : openMenu)}
						busy={!!busy[keyOf(row)]}
						ondismiss={dismiss}
						ondefer={defer}
						onrestore={restore}
						onnotmine={notMine}
						ongive={give}
						loadtargets={loadTargets}
						opened={contexts.get(keyOf(row)) ?? null}
						onopened={(full) => setContext(keyOf(row), full)}
						onloaded={() => contextLoaded(keyOf(row))}
					/>
				{/each}
			</ul>
			{#if missing > 0}
				{@const label = g.rows.length > 0 ? `Show ${missing} more` : `Show ${missing}`}
				<div class="more">
					<Button
						size="sm"
						variant="ghost"
						touch
						disabled={!!showing[g.slug]}
						aria-label={showing[g.slug] ? `Loading ${g.name}` : `${label} in ${g.name}`}
						onclick={(e: MouseEvent) => showMore(g.slug, e.currentTarget as HTMLElement)}
					>
						{showing[g.slug] ? 'Loading…' : label}
					</Button>
				</div>
			{/if}
		</section>
	{/each}
{/if}
{/if}
</div>
</div>
<HomePaneHost bind:this={paneHost} fallbackFocus={() => column ?? null} />
</div>

<style>
	.sorts {
		display: flex;
		gap: var(--space-1);
		margin: var(--space-3) 0 var(--space-4);
	}
	.group {
		margin-bottom: var(--space-6);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		background: var(--bg-secondary);
	}
	.group h2 {
		margin: 0;
		padding: var(--space-3) var(--space-4);
		font-size: 0.95rem;
		border-bottom: 1px solid var(--border);
	}
	.group ul {
		margin: 0;
		padding: 0;
	}
	.more {
		padding: var(--space-2);
	}
	.count {
		margin-left: var(--space-1);
		color: var(--text-muted);
		font-weight: 400;
	}
	.muted {
		color: var(--text-muted);
	}
	.error {
		color: var(--accent-red);
	}
	.degraded {
		padding: var(--space-2) var(--space-3);
		border: 1px solid var(--accent-amber);
		border-radius: var(--radius);
		color: var(--text-secondary);
		font-size: 0.85rem;
	}
</style>
