<script lang="ts">
	import { page } from '$app/state';
	import { chatSurface } from '$lib/stores/chatSurface.svelte';
	import { goto, replaceState } from '$app/navigation';
	import { browser } from '$app/env';
	import { onMount, onDestroy, untrack } from 'svelte';
	import { collapseReorderBatches, type CollapsedActivity } from '$lib/activity/reorderBatches';
	import { api } from '$lib/api/client';
	import { workspaceStore } from '$lib/stores/workspace.svelte';
	import { collectionStore } from '$lib/stores/collections.svelte';
	import { authStore } from '$lib/stores/auth.svelte';
	import { enterWorkspaceIndex } from '$lib/stores/workspaceIndexEntry';
	import { titleStore } from '$lib/stores/title.svelte';
	import { relativeTime } from '$lib/utils/markdown';
	import { parseFieldChanges, formatChangesForDisplay } from '$lib/utils/activityChanges';
	import { agentNameOf } from '$lib/utils/agentActor';
	import { createScrollRestoration } from '$lib/scroll/restore.svelte';
	import PageHeader from '$lib/components/common/PageHeader.svelte';
	import SSEStatusIndicator from '$lib/components/SSEStatusIndicator.svelte';
	import { onConnectivityRecovered } from '$lib/services/connectivity.svelte';
	import EmptyState from '$lib/components/common/EmptyState.svelte';
	import ContentError from '$lib/components/common/ContentError.svelte';
	import { loadFailure } from '$lib/api/loadFailure';
	import EpisodeFeed from '$lib/components/activity/EpisodeFeed.svelte';
	import { ACTOR_OPTIONS, activityFilterParams, hasActivityFilters, actorBadgeTitle, sinceFromUrl } from '$lib/activity/activityFilters';
	import type { Activity, Collection, FieldDef } from '$lib/types';
	import { parseSchema } from '$lib/types';
	import ActivityChangeValue from '$lib/components/timeline/ActivityChangeValue.svelte';
	import { createChangeContext, type ChangeContext } from '$lib/timeline/changeContext';
	import { appendUnique, cursorAfter, mergeHead } from '$lib/utils/activityPaging';
	import { sseService } from '$lib/services/sse.svelte';
	import { createThrottledRefresh } from '$lib/utils/throttledRefresh';

	let wsSlug = $derived(page.params.workspace ?? '');
	let username = $derived(page.params.username ?? '');

	// Data
	let activities = $state<Activity[]>([]);
	let collections = $state<Collection[]>([]);
	// Field definitions by collection slug, so a relation change renders as a
	// chip instead of the item ID it stores (BUG-2872). The CURRENT schema of
	// the row's collection, as the item timeline uses.
	let fieldsBySlug = $derived(
		new Map(collections.map((c) => [c.slug, new Map<string, FieldDef>(parseSchema(c).fields.map((f) => [f.key, f]))])),
	);
	let changeContexts = $derived(
		new Map<string, ChangeContext>(
			[...fieldsBySlug].map(([slug, fields]) => [slug, createChangeContext(() => wsSlug, (key) => fields.get(key), () => collectionStore.collections)]),
		),
	);
	let loading = $state(true);
	let loadingMore = $state(false);
	let hasMore = $state(true);

	// Scroll position restoration (BUG-1425). Wait for the first page of
	// activities to render before applying a saved offset. The persistKey
	// includes the URL so filtered views (`?action=…`) keep their own entry.
	const scrollRestoration = createScrollRestoration({
		// `loading` flips true when filters/workspace change (loadActivities
		// reset path), giving the helper its required ready=false
		// transition. `length > 0` deliberately omitted: a
		// late SSE-driven new activity shouldn't re-fire a stale restore.
		ready: () => !loading,
		persistKey: () =>
			wsSlug
				? `pad-last-scroll-${wsSlug}-${page.url.pathname}${page.url.search}`
				: null,
	});
	export const snapshot = scrollRestoration.snapshot;

	// Filters
	let filterAction = $state('');
	let filterSource = $state('');
	let filterActor = $state('');
	let filterCollection = $state('');
	// TASK-3615: the catch-up card's "See everything" opens this page with
	// ?since=<its window's start>&view=audit. There is no control to SET it
	// here; the chip below shows it and clears it. Re-read whenever the URL's
	// value changes, so a second See everything on a mounted page applies.
	let filterSince = $state('');
	const urlSince = $derived(sinceFromUrl(page.url.searchParams.get('since')));
	$effect(() => {
		filterSince = urlSince;
	});
	// A link-set value the user clears or overrides also leaves the URL: both
	// `since` (chip ×, Clear filters) and `view` (a Live or Audit click). Kept
	// in the URL, a reload re-applies the dropped value, and re-following the
	// same link changes no URL value, so the effect that reads it never
	// re-runs. A real (replacing) navigation, not the shallow replaceState:
	// that one leaves page.url, and the values derived from it, stale
	// (TASK-3615 PR B). This route has no load
	// function, so the navigation re-fetches nothing. A superseded goto
	// needs nothing (the newer navigation decides the URL). A rejected one
	// falls back to the shallow replaceState, so the address bar, and with
	// it a reload, at least stays cleared.
	function dropFromUrl(name: 'since' | 'view'): Promise<unknown> | undefined {
		if (!page.url.searchParams.has(name)) return;
		// The local value is already cleared; only the address waits while Chat is open.
		if (chatSurface.deferPageWrite(`${page.url.pathname}#drop-${name}`, () => dropFromUrl(name))) return;
		const url = new URL(page.url.href);
		url.searchParams.delete(name);
		// Returned, so a deferred run waits for it: chatSurface runs the held writes one after
		// another, each re-reading the live page.url (a second drop must start from the first's URL).
		return goto(url, { replaceState: true, reset: false }).catch(() => {
			try {
				replaceState(url, page.state);
			} catch {
				// The router is not up; nothing else can carry the clear.
			}
		});
	}
	function clearSince() {
		filterSince = '';
		dropFromUrl('since');
	}
	function chooseView(v: 'live' | 'audit') {
		viewFromUrl = false;
		view = v;
		dropFromUrl('view');
	}
	// Every filter is applied by the server (TASK-2219), so the first load,
	// Load more and the live head re-read all send the same query.
	const filters = $derived({ action: filterAction, source: filterSource, actor: filterActor, collection: filterCollection, since: filterSince });
	const filtered = $derived(hasActivityFilters(filters));

	// View mode: episode cards (Live) vs the raw audit timeline. Persisted so
	// the choice survives navigation.
	// Server HTML and the client's hydration pass must agree, and the server
	// cannot read localStorage — so BOTH default to 'live', and the stored
	// choice applies in onMount, strictly after hydration. (`browser`, not
	// `typeof localStorage`: Node 25 ships an experimental global
	// localStorage, so the typeof probe stops discriminating SSR from the
	// browser on the runtime this repo actually develops on.)
	let view = $state<'live' | 'audit'>('live');
	let viewRestored = false;
	// A `?view=` from a link (TASK-3615) wins over the stored choice, but is
	// not persisted: following a link is not choosing a view. A click on the
	// toggle clears it, and that choice is persisted as before.
	let viewFromUrl = $state(false);
	// The `?view=` onMount applied. A later See everything on the mounted
	// page changes it, and the effect below applies that, as the since effect
	// does for `?since=` (TASK-3615 PR B).
	let appliedLinkedView: string | null = null;
	const urlView = $derived(page.url.searchParams.get('view'));

	onMount(() => {
		const stored = localStorage.getItem('pad-activity-view');
		if (stored === 'audit' || stored === 'live') view = stored;
		const linked = page.url.searchParams.get('view');
		appliedLinkedView = linked;
		if (linked === 'audit' || linked === 'live') {
			view = linked;
			viewFromUrl = true;
		}
		viewRestored = true;
	});

	$effect(() => {
		const linked = urlView;
		untrack(() => {
			if (!viewRestored || linked === appliedLinkedView) return;
			appliedLinkedView = linked;
			if (linked === 'audit' || linked === 'live') {
				view = linked;
				viewFromUrl = true;
			}
		});
	});

	$effect(() => {
		// Persist only after the restore read, or the SSR default clobbers
		// the stored choice before onMount can apply it.
		if (browser && viewRestored && !viewFromUrl) {
			localStorage.setItem('pad-activity-view', view);
		}
	});

	const PAGE_SIZE = 30;

	// Bring the workspace's local index up (BUG-3181), so an activity change on
	// a relation field resolves to its target's REF · title rather than
	// reading "Linked item" until some other page happens to load the index.
	// The shared helper is the collection page's own sequence (bootstrap →
	// identity check → reconcile); this effect mirrors that page's entry:
	// it reads `authStore.userId` on purpose, so it re-runs for a new
	// identity, and captures the epoch here, synchronously, for the fence.
	$effect(() => {
		if (!wsSlug) return;
		const uid = authStore.userId || null;
		const epochAtEntry = authStore.identityEpoch;
		void enterWorkspaceIndex(wsSlug, uid, epochAtEntry);
	});

	// Reload when workspace or filters change
	$effect(() => {
		if (wsSlug) {
			// Access filter values to track them as dependencies
			filterAction;
			filterSource;
			filterActor;
			filterCollection;
			filterSince;
			// UNTRACKED past the dependencies named above: loadActivities reads
			// the identity epoch for its fence (TASK-2203), and tracked, that
			// read would add an identity reload the layout already owns.
			const ws = wsSlug;
			untrack(() => loadActivities(ws, true));
		}
	});

	// Load collections once
	$effect(() => {
		if (wsSlug) {
			loadCollections(wsSlug);
		}
	});

	onMount(() => {
		workspaceStore.setCurrent(wsSlug);
	});

	// Reflect the activity feed in the browser tab title.
	// Track pathname so this re-runs on SPA navigation — the component is
	// reused across workspaces (e.g. /alice/ws1/activity → /alice/ws2/activity)
	// and the workspace layout clears `section` on every pathname change, so
	// without this dep the title would drop to `{Workspace} · Pad` after a
	// workspace switch.
	$effect(() => {
		page.url.pathname;
		titleStore.setPageTitle({ section: 'Activity', item: null });
	});

	async function loadCollections(slug: string) {
		try {
			collections = await api.collections.list(slug);
		} catch {
			// allow partial render
		}
	}

	// Latest request wins. A reset (filter or workspace change) supersedes
	// any load-more still in flight: without this, that older response
	// appended rows from the PREVIOUS filter onto the new feed, and a slower
	// reset could overwrite a newer one (BUG-2781).
	let activityRequest = 0;
	// Bumped only by a RESET (filter or workspace change). A head re-read that
	// lands after one is describing the previous feed and is dropped; a
	// load-more does not bump it, because the two merge by id and commute.
	let resetGeneration = 0;

	// TASK-2203: a failed first page is an error with a retry, never "No
	// activity found"; a failed later page keeps what is shown and says so on
	// the load-more button.
	let loadError = $state<unknown>(null);
	let moreError = $state<unknown>(null);

	async function loadActivities(slug: string, reset = false) {
		const thisRequest = ++activityRequest;
		// The identity that asked (TASK-2203): a failure that lands
		// after an account swap is not the new account's to see.
		const isSameIdentity = authStore.identityFence();
		if (reset) {
			loadError = null;
			moreError = null;
			resetGeneration++;
			loading = true;
			loadingMore = false;
			activities = [];
		} else {
			loadingMore = true;
			moreError = null;
		}

		try {
			// Keyset, not offset (BUG-2781): the cursor names the last row held,
			// so a row restamped to the head between pages cannot shift the
			// next page back onto rows already shown.
			const params: Record<string, string | number> = { limit: PAGE_SIZE, ...activityFilterParams(filters) };
			const cursor = reset ? null : cursorAfter(activities);
			if (cursor) {
				params.before = cursor.before;
				params.before_id = cursor.before_id;
			}

			const result = await api.activity.list(slug, params);
			if (thisRequest !== activityRequest || !isSameIdentity()) return;
			if (reset) {
				activities = result;
			} else {
				activities = appendUnique(activities, result);
			}
			hasMore = result.length >= PAGE_SIZE;
		} catch (err) {
			if (thisRequest === activityRequest && isSameIdentity()) {
				if (reset) loadError = err;
				else moreError = err;
			}
		} finally {
			// Under the identity that asked only: clearing `loading` for a request
			// a swap overtook would show "No activity found" to the new account,
			// a claim this request never made. The layout's identity
			// reload replaces the page.
			if (thisRequest === activityRequest && isSameIdentity()) {
				loading = false;
				loadingMore = false;
				if (headRefreshOwed) {
					headRefreshOwed = false;
					headRefresh.trigger();
				}
			}
		}
	}

	function loadMore() {
		if (!loadingMore && hasMore) {
			loadActivities(wsSlug, false);
		}
	}

	// BUG-3160: this page never re-read its head, so a row the debounce merge
	// restamped to now (it moves AHEAD of every cursor held) and every new row
	// stayed invisible until a reload. Any item event now re-reads the first
	// page and folds it in by id (mergeHead). Throttled exactly as the item
	// timeline is: at most one re-read per 10s, trailing, none while the tab is
	// hidden. The cap matters most here, because this listens
	// WORKSPACE-wide — two busy seats must still mean at most 6 requests a
	// minute per open tab.
	// A head read skipped because a load was running. That load's read may have
	// been sent BEFORE the event's write, so the event is owed a re-read once
	// the load settles; skipping it silently lost the change.
	let headRefreshOwed = false;

	async function refreshHead() {
		const gen = resetGeneration;
		const slug = wsSlug;
		if (!slug) return;
		if (loading) {
			headRefreshOwed = true;
			return;
		}
		const params: Record<string, string | number> = { limit: PAGE_SIZE, ...activityFilterParams(filters) };
		try {
			const fresh = await api.activity.list(slug, params);
			if (gen !== resetGeneration || slug !== wsSlug) return;
			activities = mergeHead(activities, fresh);
		} catch {
			// The next event re-reads; a failed head read loses nothing held.
		}
	}

	const headRefresh = createThrottledRefresh(() => void refreshHead(), { intervalMs: 10_000 });
	const unsubscribeItemEvents = sseService.onItemEvent(() => headRefresh.trigger());
	// BUG-3554: retry a failed first page with backoff while the error remains.
	// A visible feed only needs to refresh its head for what it missed.
	const unsubscribeRecovered = onConnectivityRecovered(() => {
		const ws = wsSlug;
		if (!ws) return;
		if (loadError) return loadActivities(ws, true).then(() => ws !== wsSlug || !loadError);
		headRefresh.trigger();
	});
	function onVisibilityChange() {
		if (document.visibilityState === 'visible') headRefresh.onVisible();
	}
	if (browser) document.addEventListener('visibilitychange', onVisibilityChange);
	onDestroy(() => {
		unsubscribeItemEvents();
		unsubscribeRecovered();
		headRefresh.dispose();
		if (browser) document.removeEventListener('visibilitychange', onVisibilityChange);
	});

	// Group activities by date. A reorder writes one row per moved item;
	// each run of one batch shows as a single line (TASK-3517).
	let groupedActivities = $derived.by(() => {
		const groups: { label: string; date: string; items: CollapsedActivity[] }[] = [];
		const now = new Date();
		const today = new Date(now.getFullYear(), now.getMonth(), now.getDate());
		const yesterday = new Date(today.getTime() - 86400000);

		for (const activity of collapseReorderBatches(activities)) {
			const actDate = new Date(activity.created_at);
			const actDay = new Date(actDate.getFullYear(), actDate.getMonth(), actDate.getDate());
			const dayKey = actDay.toISOString().slice(0, 10);

			let label: string;
			if (actDay.getTime() === today.getTime()) {
				label = 'Today';
			} else if (actDay.getTime() === yesterday.getTime()) {
				label = 'Yesterday';
			} else {
				label = actDay.toLocaleDateString('en-US', {
					weekday: 'long',
					month: 'long',
					day: 'numeric'
				});
			}

			const lastGroup = groups[groups.length - 1];
			if (lastGroup && lastGroup.date === dayKey) {
				lastGroup.items.push(activity);
			} else {
				groups.push({ label, date: dayKey, items: [activity] });
			}
		}
		return groups;
	});

	function activityVerb(action: string): string {
		switch (action) {
			case 'created':
				return 'Created';
			case 'updated':
				return 'Updated';
			case 'archived':
				return 'Archived';
			case 'restored':
				return 'Restored';
			case 'moved':
				return 'Moved';
			case 'reordered':
				return 'Reordered';
			case 'field_changed':
				return 'Changed';
			default:
				return action;
		}
	}

	function activityIcon(action: string): string {
		if (action === 'created') return '+';
		if (action === 'updated' || action === 'field_changed') return '\u2022';
		if (action === 'archived') return '\u2212';
		if (action === 'restored') return '\u21ba';
		if (action === 'moved') return '\u2192';
		if (action === 'reordered') return '\u2195';
		return '\u2022';
	}

	function actionColor(action: string): string {
		switch (action) {
			case 'created':
				return 'var(--accent-green)';
			case 'archived':
				return 'var(--text-muted)';
			case 'restored':
				return 'var(--accent-cyan)';
			case 'moved':
				return 'var(--accent-amber)';
			default:
				return 'var(--status-blue)';
		}
	}

	function getSourceLabel(
		source: string,
		actor: string,
		actorName?: string,
		metadata?: Record<string, unknown>
	): { label: string; kind: string; named: boolean } {
		// An agent's own name when it sent one, else the generic badge. The
		// name is never merged with `actorName` — that is the human whose
		// credentials the write rode on, and conflating the two is the
		// mis-attribution this renders to end.
		//
		// `named` drives the badge's uppercasing off. "agent" / "cli" / "web"
		// are CATEGORY words and read as chips; a stamped name is a name, and
		// upper-casing it would collapse `Wren` and `wren` into the same
		// pixels — breaking the verbatim contract in CSS rather than in code.
		// The `user` kind has always opted out for exactly this reason.
		if (actor === 'agent') {
			const name = agentNameOf(metadata);
			return { label: name ?? 'agent', kind: 'agent', named: name !== undefined };
		}
		if (actorName) return { label: actorName, kind: source === 'cli' ? 'cli' : 'user', named: true };
		if (source === 'cli') return { label: 'cli', kind: 'cli', named: false };
		return { label: 'web', kind: 'web', named: false };
	}

	function borderClass(source: string, actor: string): string {
		if (source === 'cli' && actor === 'agent') return 'border-agent';
		if (source === 'cli') return 'border-cli';
		return '';
	}

	function parseMeta(metadata: string): Record<string, any> {
		try {
			return JSON.parse(metadata);
		} catch {
			return {};
		}
	}
</script>

<div class="activity-page">
	<PageHeader title="Activity" count={loading ? undefined : activities.length}>
		{#snippet actions()}
			<!-- TASK-2201 (C90): an outage was invisible on this page. -->
			<SSEStatusIndicator compact />
		{/snippet}
	</PageHeader>

	<!-- Filters -->
	<div class="filters-row">
		<div class="filter-group">
			<span class="filter-label">View</span>
			<div class="view-toggle" role="group" aria-label="View mode">
				<button
					class="view-segment"
					class:selected={view === 'live'}
					onclick={() => chooseView('live')}
				>
					Live
				</button>
				<button
					class="view-segment"
					class:selected={view === 'audit'}
					onclick={() => chooseView('audit')}
				>
					Audit
				</button>
			</div>
		</div>

		<div class="filter-group">
			<label class="filter-label" for="filter-action">Action</label>
			<select id="filter-action" class="filter-select" bind:value={filterAction}>
				<option value="">All actions</option>
				<option value="created">Created</option>
				<option value="updated">Updated</option>
				<option value="archived">Archived</option>
				<option value="restored">Restored</option>
				<option value="moved">Moved</option>
				<option value="reordered">Reordered</option>
			</select>
		</div>

		<div class="filter-group">
			<label class="filter-label" for="filter-source">Source</label>
			<select id="filter-source" class="filter-select" bind:value={filterSource}>
				<option value="">All sources</option>
				<option value="web">Web</option>
				<option value="cli">CLI</option>
			</select>
		</div>

		<div class="filter-group">
			<label class="filter-label" for="filter-actor">Actor</label>
			<select id="filter-actor" class="filter-select" bind:value={filterActor}>
				{#each ACTOR_OPTIONS as opt (opt.value)}
					<option value={opt.value}>{opt.label}</option>
				{/each}
			</select>
		</div>

		<div class="filter-group">
			<label class="filter-label" for="filter-collection">Collection</label>
			<select id="filter-collection" class="filter-select" bind:value={filterCollection}>
				<option value="">All collections</option>
				{#each collections as coll (coll.id)}
					<option value={coll.slug}>{coll.icon} {coll.name}</option>
				{/each}
			</select>
		</div>

		{#if filterSince}
			<span class="since-chip" data-testid="activity-since-chip">
				Since {new Date(filterSince).toLocaleString()}
				<button
					class="since-chip-clear"
					aria-label="Remove the since filter"
					onclick={clearSince}
				>
					×
				</button>
			</span>
		{/if}

		{#if filtered}
			<button
				class="clear-filters"
				onclick={() => {
					filterAction = '';
					filterSource = '';
					filterActor = '';
					filterCollection = '';
					clearSince();
				}}
			>
				Clear filters
			</button>
		{/if}
	</div>

	<!-- Content -->
	{#if loading}
		<div class="skeleton-list">
			{#each Array(8) as _, i (i)}
				<div class="skeleton-row">
					<div class="skeleton-dot"></div>
					<div class="skeleton-line" style="width: {50 + Math.random() * 30}%;"></div>
					<div class="skeleton-line-sm"></div>
				</div>
			{/each}
		</div>
	{:else if loadError}
		{@const failure = loadFailure('the activity feed', loadError)}
		<ContentError
			title={failure.title}
			detail={failure.detail}
			onRetry={failure.retryable ? () => loadActivities(wsSlug, true) : undefined}
		/>
	{:else if view === 'live'}
		<EpisodeFeed activities={activities} {wsSlug} {username} />
		{@render loadMoreButton()}
	{:else if activities.length === 0}
		<EmptyState
			icon="~"
			title="No activity found"
			message={filtered
				? 'Try changing or clearing the filters.'
				: 'Activity will appear here as items are created, updated, and managed.'}
		/>
	{:else}
		<div class="timeline">
			{#each groupedActivities as group (group.date)}
				<div class="date-group">
					<div class="date-header">
						<span class="date-label">{group.label}</span>
						<span class="date-line"></span>
					</div>
					<div class="date-entries">
						{#each group.items as activity (activity.id)}
							{@const meta = parseMeta(activity.metadata)}
							{@const itemTitle = activity.item_title || meta.item_title || meta.title}
							{@const itemSlug = activity.item_slug || meta.item_slug}
							{@const itemRef = activity.item_ref || meta.item_ref}
							{@const collSlug = activity.collection_slug || meta.collection_slug}
							{@const fieldChanges = parseFieldChanges(meta.changes)}
							{@const src = getSourceLabel(activity.source, activity.actor, activity.actor_name, meta)}
							<div class="entry {borderClass(activity.source, activity.actor)}" data-activity-id={activity.id}>
								<span
									class="entry-icon"
									style="color: {actionColor(activity.action)}"
								>
									{activityIcon(activity.action)}
								</span>
								<div class="entry-content">
									<div class="entry-main">
										<span class="entry-verb">{activityVerb(activity.action)}</span>
										{#if activity.reorder_count}
											<span class="entry-item-name">{activity.reorder_count} items</span>
										{:else if itemRef}
											<span class="entry-ref">{itemRef}</span>
										{/if}
										{#if activity.reorder_count}
											<!-- a collapsed reorder names no single item -->
										{:else if itemTitle && itemSlug && collSlug}
											<a
												href="/{username}/{wsSlug}/{collSlug}/{itemSlug}"
												class="entry-item-link">{itemTitle}</a
											>
										{:else if itemTitle}
											<span class="entry-item-name">{itemTitle}</span>
										{/if}
										{#if collSlug}
											<span class="entry-collection">{collSlug}</span>
										{/if}
									</div>
									{#if fieldChanges.length > 0}
										<div class="entry-detail">
											{#each fieldChanges as change, i (i)}
												<span class="change-pill">
													<span class="change-field">{change.field}:</span>
													<span class="change-from"><ActivityChangeValue text={change.from} field={collSlug ? fieldsBySlug.get(collSlug)?.get(change.field) : undefined} context={collSlug ? changeContexts.get(collSlug) : undefined} /></span>
													<span class="change-arrow">&rarr;</span>
													<span class="change-to"><ActivityChangeValue text={change.to} field={collSlug ? fieldsBySlug.get(collSlug)?.get(change.field) : undefined} context={collSlug ? changeContexts.get(collSlug) : undefined} /></span>
												</span>
											{/each}
										</div>
									{:else if formatChangesForDisplay(meta.changes)}
										<div class="entry-detail entry-detail-raw">
											{formatChangesForDisplay(meta.changes)}
										</div>
									{/if}
								</div>
								<div class="entry-meta">
									<bdi
										class="actor-badge {src.kind}"
										class:named={src.named}
										title={actorBadgeTitle(src.kind, src.label, src.named)}
										aria-hidden="true">{src.label}</bdi
									>
									<span class="sr-only">{actorBadgeTitle(src.kind, src.label, src.named)}</span>
									<span
										class="entry-time"
										title={new Date(activity.created_at).toLocaleString()}
										>{relativeTime(activity.created_at)}</span
									>
								</div>
							</div>
						{/each}
					</div>
				</div>
			{/each}
		</div>

		{@render loadMoreButton()}
	{/if}
</div>

{#snippet loadMoreButton()}
	{#if hasMore}
		<div class="load-more-wrapper">
			<button class="load-more-btn" onclick={loadMore} disabled={loadingMore || (moreError != null && !loadFailure('more activity', moreError).retryable)}>
				{#if loadingMore}
					Loading...
				{:else if moreError}
					{loadFailure('more activity', moreError).retryable ? "Couldn't load more. Try again" : "You don't have access to more activity"}
				{:else}
					Load more activity
				{/if}
			</button>
		</div>
	{/if}
{/snippet}

<style>
	/* ── Page Layout ──────────────────────────────────────────────────── */
	.activity-page {
		max-width: var(--content-max-width);
		margin: 0 auto;
		padding: var(--space-8) var(--space-6);
	}

	/* ── Filters ──────────────────────────────────────────────────────── */
	.filters-row {
		display: flex;
		align-items: flex-end;
		gap: var(--space-4);
		margin-bottom: var(--space-6);
		flex-wrap: wrap;
	}
	.filter-group {
		display: flex;
		flex-direction: column;
		gap: var(--space-1);
	}
	.filter-label {
		font-size: 0.7em;
		font-weight: 600;
		text-transform: uppercase;
		letter-spacing: 0.06em;
		color: var(--text-muted);
	}
	.filter-select {
		appearance: none;
		background: var(--bg-secondary);
		color: var(--text-primary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		padding: var(--space-2) var(--space-4) var(--space-2) var(--space-3);
		font-size: 0.85em;
		min-width: 140px;
		cursor: pointer;
		background-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='10' height='6'%3E%3Cpath d='M0 0l5 6 5-6z' fill='%23666'/%3E%3C/svg%3E");
		background-repeat: no-repeat;
		background-position: right 10px center;
		transition: border-color 0.15s;
	}
	.filter-select:hover {
		border-color: var(--text-muted);
	}
	.filter-select:focus {
		border-color: var(--accent-blue);
	}
	.view-toggle {
		display: inline-flex;
		gap: 2px;
		background: var(--bg-tertiary);
		border-radius: 8px;
		padding: 2px;
	}
	.view-segment {
		border: none;
		background: transparent;
		color: var(--text-secondary);
		font-size: 12px;
		font-weight: 600;
		padding: 4px 12px;
		border-radius: 6px;
		cursor: pointer;
		transition: background 0.15s, color 0.15s;
	}
	.view-segment:hover:not(.selected) {
		color: var(--text-primary);
	}
	.view-segment.selected {
		background: var(--accent-primary);
		color: white;
	}
	.since-chip {
		display: inline-flex;
		align-items: center;
		gap: 0.25rem;
		padding: 0.125rem 0.25rem 0.125rem 0.5rem;
		border: 1px solid var(--border);
		border-radius: 999px;
		font-size: 0.8125rem;
		color: var(--text-secondary);
	}

	.since-chip-clear {
		border: none;
		background: none;
		color: inherit;
		cursor: pointer;
		font-size: 1rem;
		line-height: 1;
		padding: 0 0.25rem;
	}

	.clear-filters {
		background: none;
		border: none;
		color: var(--accent-blue);
		font-size: 0.85em;
		cursor: pointer;
		padding: var(--space-2) 0;
		white-space: nowrap;
	}
	.clear-filters:hover {
		text-decoration: underline;
	}

	/* ── Timeline ─────────────────────────────────────────────────────── */
	.timeline {
		display: flex;
		flex-direction: column;
		gap: var(--space-6);
	}

	/* ── Date Groups ──────────────────────────────────────────────────── */
	.date-header {
		display: flex;
		align-items: center;
		gap: var(--space-3);
		margin-bottom: var(--space-3);
	}
	.date-label {
		font-size: 0.75em;
		font-weight: 600;
		text-transform: uppercase;
		letter-spacing: 0.06em;
		color: var(--text-muted);
		white-space: nowrap;
	}
	.date-line {
		flex: 1;
		height: 1px;
		background: var(--border);
	}

	.date-entries {
		display: flex;
		flex-direction: column;
		gap: 2px;
	}

	/* ── Entry Row ────────────────────────────────────────────────────── */
	.entry {
		display: flex;
		align-items: flex-start;
		gap: var(--space-3);
		padding: var(--space-2) var(--space-3);
		border-radius: var(--radius-sm);
		border-left: 3px solid transparent;
		transition: background 0.15s;
	}
	.entry:hover {
		background: var(--bg-secondary);
	}
	.entry.border-agent {
		border-left-color: var(--accent-purple);
	}
	.entry.border-cli {
		border-left-color: var(--accent-blue);
	}

	.entry-icon {
		flex-shrink: 0;
		width: 18px;
		height: 18px;
		display: flex;
		align-items: center;
		justify-content: center;
		font-size: 1em;
		font-weight: 700;
		margin-top: 1px;
	}

	.entry-content {
		flex: 1;
		min-width: 0;
		display: flex;
		flex-direction: column;
		gap: 2px;
	}
	.entry-main {
		display: flex;
		align-items: baseline;
		gap: var(--space-2);
		flex-wrap: wrap;
		font-size: 0.875em;
	}
	.entry-verb {
		color: var(--text-secondary);
		white-space: nowrap;
	}
	.entry-ref {
		font-family: var(--font-mono);
		font-size: 0.9em;
		color: var(--text-muted);
		white-space: nowrap;
	}
	.entry-item-link {
		font-weight: 600;
		color: var(--text-primary);
		text-decoration: none;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.entry-item-link:hover {
		color: var(--accent-blue);
		text-decoration: underline;
	}
	.entry-item-name {
		font-weight: 600;
		color: var(--text-primary);
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.entry-collection {
		font-size: 0.8em;
		color: var(--text-muted);
		background: var(--bg-tertiary);
		padding: 1px 8px;
		border-radius: 10px;
		white-space: nowrap;
	}
	.entry-detail {
		display: flex;
		flex-wrap: wrap;
		gap: var(--space-1);
		font-size: 0.8em;
		color: var(--text-muted);
	}
	.entry-detail-raw {
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.change-pill {
		display: inline-flex;
		align-items: center;
		gap: 0.3em;
		padding: 1px 8px;
		background: var(--bg-tertiary);
		border-radius: var(--radius-sm);
		color: var(--text-muted);
		white-space: nowrap;
	}
	.change-field {
		font-weight: 600;
		color: var(--text-primary);
	}
	.change-arrow {
		opacity: 0.5;
	}
	/* PLAN-2290 sweep: the 'from' value was near-invisible in dark theme. */
	.change-from {
		color: var(--text-secondary);
	}
	.change-to {
		color: var(--text-primary);
	}

	.entry-meta {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		flex-shrink: 0;
		margin-top: 1px;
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
	/* A name, not a category word — same reasoning as `.actor-badge.user`
	   below, which has always opted out. See getSourceLabel's `named`.

	   Bounded because the badge is `flex-shrink: 0` and a name is arbitrary
	   text — an agent's is whatever went in X-Pad-Agent, a person's is
	   whatever they set — not one of the four fixed words this badge used to
	   hold. Unbounded, one long name pushes the timestamp off the row.

	   24ch is a judgement, not a measurement: it comfortably fits ordinary
	   full names ("Alexandra Whitfield" is 19) while still bounding the
	   pathological case. It is a LAYOUT bound and says nothing about which
	   names are valid — nothing is rejected or altered, and the full value is
	   on the title attribute. What it does NOT cover: `title` is not reachable
	   by touch and awkward by keyboard, so a clipped name is effectively
	   unreadable on a phone. Raising the bound trades that against the
	   overflow it exists to prevent; a real disclosure affordance would be the
	   actual fix and is not this unit's. */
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
	.actor-badge.web {
		background: var(--bg-tertiary);
		color: var(--text-muted);
	}
	.actor-badge.user {
		background: color-mix(in srgb, var(--accent-green) 15%, transparent);
		color: var(--accent-green);
		text-transform: none;
		letter-spacing: normal;
	}

	.entry-time {
		font-size: 0.8em;
		color: var(--text-muted);
		white-space: nowrap;
	}

	/* ── Load More ────────────────────────────────────────────────────── */
	.load-more-wrapper {
		display: flex;
		justify-content: center;
		padding: var(--space-6) 0;
	}
	.load-more-btn {
		background: var(--bg-secondary);
		color: var(--text-secondary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		padding: var(--space-2) var(--space-6);
		font-size: 0.85em;
		font-weight: 600;
		cursor: pointer;
		transition: background 0.15s, border-color 0.15s, color 0.15s;
	}
	.load-more-btn:hover:not(:disabled) {
		border-color: var(--text-muted);
		color: var(--text-primary);
		background: var(--bg-hover);
	}
	.load-more-btn:disabled {
		opacity: 0.5;
		cursor: not-allowed;
	}

	/* ── Skeleton ─────────────────────────────────────────────────────── */
	.skeleton-list {
		display: flex;
		flex-direction: column;
		gap: var(--space-3);
		padding-top: var(--space-4);
	}
	.skeleton-row {
		display: flex;
		align-items: center;
		gap: var(--space-3);
		padding: var(--space-2) var(--space-3);
	}
	.skeleton-dot {
		width: 18px;
		height: 18px;
		border-radius: 50%;
		background: var(--bg-tertiary);
		flex-shrink: 0;
		animation: skeleton-pulse 1.5s ease-in-out infinite;
	}
	.skeleton-line {
		height: 14px;
		border-radius: var(--radius-sm);
		background: var(--bg-tertiary);
		animation: skeleton-pulse 1.5s ease-in-out infinite;
	}
	.skeleton-line-sm {
		width: 60px;
		height: 12px;
		border-radius: var(--radius-sm);
		background: var(--bg-tertiary);
		margin-left: auto;
		animation: skeleton-pulse 1.5s ease-in-out infinite;
	}
	@keyframes skeleton-pulse {
		0%,
		100% {
			opacity: 0.5;
		}
		50% {
			opacity: 1;
		}
	}

	/* ── Responsive ───────────────────────────────────────────────────── */
	@media (max-width: 768px) {
		.filters-row {
			flex-direction: column;
			align-items: stretch;
			gap: var(--space-3);
		}
		.filter-select {
			min-width: unset;
			width: 100%;
		}
		.entry {
			flex-wrap: wrap;
		}
		.entry-meta {
			width: 100%;
			padding-left: 30px;
		}
	}
</style>
