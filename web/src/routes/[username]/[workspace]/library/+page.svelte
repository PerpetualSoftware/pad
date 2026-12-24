<script lang="ts">
	import { onDestroy, untrack } from 'svelte';
	import { ownValue } from '#lib/utils/ownValue.ts';
	import { page } from '$app/state';
	import { chatSurface } from '#lib/stores/chatSurface.svelte.ts';
	import { titleStore } from '#lib/stores/title.svelte.ts';
	import { goto } from '$app/navigation';
	import { api } from '#lib/api/client.ts';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import { reloadFailedOnRecovery } from '#lib/services/connectivity.svelte.ts';
	import { createScrollRestoration } from '#lib/scroll/restore.svelte.ts';
	import Chip from '#lib/components/common/Chip.svelte';
	import PlaybookInvokeChips from '#lib/components/playbooks/PlaybookInvokeChips.svelte';
	import AgentTermsLegend from '#lib/components/agent/AgentTermsLegend.svelte';
	import { termTitle } from '#lib/agent/agentTerms.ts';
	import ContentError from '#lib/components/common/ContentError.svelte';
	import { loadFailure } from '#lib/api/loadFailure.ts';
	import { statusColor } from '#lib/utils/fieldColors.ts';
	import { itemUrlId, type LibraryCategory, type LibraryConvention, type PlaybookCategory, type LibraryPlaybook, type Item } from '#lib/types/index.ts';
	import { canCreateIn } from '#lib/collections/canCreateIn.ts';
	import { artifactSlugFor } from '#lib/collections/artifactSlug.ts';
	import type { BuiltinListEntry } from '#lib/types/index.ts';
	import { builtinOfferLabel, builtinActive } from '#lib/library/builtinOffers.ts';

	/**
	 * IDENTITY FENCE — surface 3 of 7 (BUG-3084). Every async commit point on
	 * this page is checked against the signed-in identity, so a response or a
	 * click that lands after a sign-in or sign-out cannot commit the previous
	 * session's data. Same shape as the collection page (#1372/#1374), settings
	 * (#1370) and the roles board (#1375); the rules below are the family's,
	 * carried here rather than re-derived.
	 *
	 * WHAT IS DIFFERENT HERE. The population is 7, not the 3 a function-level
	 * count sees: four DEFERRED TIMERS (`setTimeout(… , 3000)` clearing the
	 * toast) are commit points that fire long after their handler returned, and
	 * the filed survey missed all four (BUG-3084 checkpoint 6).
	 *
	 * `activateConvention` / `activatePlaybook` COMPOSE A WRITE from state
	 * chosen under the previous identity — the `convention` / `playbook` the
	 * user clicked came from a list `loadData` fetched then. A click after an
	 * identity change is the current epoch, so every entry capture passes; the
	 * question that catches it is `pageIdentityHeld()`, exactly as on the roles
	 * board's drag handlers.
	 *
	 * `identityHeld(captured)` takes a handler's own ENTRY capture, because
	 * `loadData` re-stamps the page epoch and a handler comparing against that
	 * can be defeated by a concurrent load.
	 *
	 * `pageIdentityHeld()` asks whether this PAGE still belongs to the
	 * signed-in user.
	 */
	// `$state` for the same reason the roles board needs it: `pageIdentityHeld()`
	// is read from an `$effect` below, and an untracked value would leave that
	// effect with whichever answer it saw first.
	let identityEpochAtLoad = $state(authStore.identityEpoch);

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

	let categories = $state<LibraryCategory[]>([]);
	let playbookCategories = $state<PlaybookCategory[]>([]);
	let activeConventionTitles = $state<Set<string>>(new Set());
	let activePlaybookTitles = $state<Set<string>>(new Set());
	// The workspace items those titles came from, so "Active" can link to the
	// item activation created (TASK-2256, audit C67). Keyed by title, like
	// the sets above, for an item with no built-in origin on the listing.
	let conventionItemsByTitle = $state<Map<string, Item>>(new Map());
	let playbookItemsByTitle = $state<Map<string, Item>>(new Map());
	// Every item made from a built-in, with its state (TASK-3462 U3b): what
	// makes an entry "Active" by KEY, and where an update is on offer.
	let builtinEntries = $state<BuiltinListEntry[]>([]);
	let loading = $state(true);
	// TASK-2203: a failed load is an error with a retry, never "No conventions
	// available." (the library ships with entries; empty means it did not load).
	let loadError = $state<unknown>(null);

	// Scroll position restoration (BUG-1425). persistKey includes `?tab=…`
	// so the conventions and playbooks tabs each keep their own offset.
	const scrollRestoration = createScrollRestoration({
		// `loading` flips true on workspace change. Length-based gate
		// omitted.
		ready: () => !loading,
		persistKey: () =>
			wsSlug
				? `pad-last-scroll-${wsSlug}-${page.url.pathname}${page.url.search}`
				: null,
	});
	export const snapshot = scrollRestoration.snapshot;
	let activatingTitle = $state<string | null>(null);
	let toast = $state<string | null>(null);
	// The tab lives in the URL (TASK-2256, audit C66). It used to be read once
	// and never written, so a refresh landed on Conventions and both tabs
	// shared one scroll key, which defeated the per-tab offsets above.
	let activeTab = $derived<'conventions' | 'playbooks'>(
		page.url.searchParams.get('tab') === 'playbooks' ? 'playbooks' : 'conventions'
	);
	const TABS = ['conventions', 'playbooks'] as const;

	function selectTab(tab: 'conventions' | 'playbooks', focus = false) {
		if (tab !== activeTab) {
			// activeTab derives from page.url, so a held write would not switch it: close Chat first.
			if (chatSurface.closeThen(() => selectTab(tab, focus))) return;
			const url = new URL(page.url.href);
			url.searchParams.set('tab', tab);
			// replaceState: switching tabs is not a navigation to come back
			// through. Not reset: false, because each tab restores its own
			// offset. Kit 3 folded keepFocus into `reset`, which also resets
			// focus, so a tab that held focus gets it back once the navigation
			// lands (TASK-3423).
			const tabHadFocus = document.activeElement?.getAttribute('role') === 'tab';
			void goto(url, { replaceState: true }).then(() => {
				if (focus || tabHadFocus) document.getElementById(`library-tab-${tab}`)?.focus();
			});
			return;
		}
		if (focus) document.getElementById(`library-tab-${tab}`)?.focus();
	}

	// The tabs pattern's keys: arrows move between the two tabs, Home and End
	// jump to the ends, and selection follows focus.
	function onTabKeydown(e: KeyboardEvent) {
		const i = TABS.indexOf(activeTab);
		let next: number | null = null;
		if (e.key === 'ArrowRight') next = (i + 1) % TABS.length;
		else if (e.key === 'ArrowLeft') next = (i - 1 + TABS.length) % TABS.length;
		else if (e.key === 'Home') next = 0;
		else if (e.key === 'End') next = TABS.length - 1;
		if (next === null) return;
		e.preventDefault();
		selectTab(TABS[next], true);
	}

	// Which cards show their full text (TASK-2256, audit C67): activation
	// commits to an entry, and a 100-character excerpt is not enough to
	// decide on. The text is already here; this only shows it.
	let expandedCards = $state<Set<string>>(new Set());

	function toggleCard(key: string) {
		const next = new Set(expandedCards);
		if (next.has(key)) next.delete(key);
		else next.add(key);
		expandedCards = next;
	}

	/** Where "Active" links: the item made from this entry, by key, else by title. */
	function activeItemHref(entry: { key?: string; title: string }, byTitle: Map<string, Item>, collSlug: string): string | null {
		const builtin = entry.key ? builtinEntries.find((e) => e.key === entry.key) : undefined;
		if (builtin) return `/${username}/${wsSlug}/${builtin.collection_slug}/${builtin.ref ?? builtin.slug}`;
		const item = byTitle.get(entry.title);
		if (item) return `/${username}/${wsSlug}/${item.collection_slug || collSlug}/${itemUrlId(item)}`;
		return null;
	}

	const categoryIcons: Record<string, string> = {
		git: '\u{1F500}',
		quality: '\u{2705}',
		pm: '\u{1F4CB}',
		docs: '\u{1F4DD}',
		build: '\u{1F527}',
		workflow: '\u{2699}\u{FE0F}',
		planning: '\u{1F4C5}',
		operations: '\u{1F680}',
	};

	const priorityColors: Record<string, string> = {
		must: 'var(--accent-orange)',
		should: 'var(--accent-amber)',
		'nice-to-have': 'var(--accent-gray)',
	};

	function conventionSurfaceLabel(convention: LibraryConvention): string {
		return convention.surfaces?.join(', ') || 'all';
	}

	/**
	 * Every piece of TRANSIENT INTERACTION STATE on this page — something a
	 * click started and a later response or timer would finish. Distinct from
	 * the page's DATA (the four collections `loadData` replaces) and from its
	 * identity bookkeeping.
	 *
	 * The source guard holds this against the file's own `$state` declarations,
	 * so a new piece of interaction state cannot arrive without being
	 * dispositioned here (BUG-3084, the roles board's checkpoint-14 lesson
	 * carried forward rather than re-learned).
	 */
	function resetTransientState() {
		activatingTitle = null;
		toast = null;
		expandedCards = new Set();
	}

	/**
	 * RE-LOAD ON AN IDENTITY CHANGE. The `$effect` below is keyed on `wsSlug`
	 * alone, so it does NOT re-run when the identity moves — and
	 * `routes/+layout.svelte` deliberately does not reload on an anonymous ->
	 * signed-in transition. Without this the page keeps a dead epoch and every
	 * `pageIdentityHeld()` is false for ever: both activate handlers go
	 * silently inert and never recover (#1372's regression, repaired in #1374).
	 *
	 * The reset runs FIRST: `activatingTitle` gates both handlers at their very
	 * first line, so a stale value latches them shut, and `toast` would keep the
	 * previous session's message on screen for whoever is signed in now.
	 */
	const stopIdentityWatch = authStore.onIdentityChange(() => {
		resetTransientState();
		if (wsSlug) void loadData(wsSlug);
	});
	onDestroy(stopIdentityWatch);

	$effect(() => {
		// UNTRACKED. `loadData` reads `authStore.identityEpoch`
		// synchronously via `captureIdentity()` before its first await, so
		// without this the effect takes a dependency on the epoch and re-runs
		// when the identity moves — on top of the listener above, which already
		// re-loads for exactly that event. Two loads, eight requests, and
		// `loadGen` quietly discarding half of them: correct on screen, wasteful
		// on the wire, and the kind of thing that reads as a mystery in a
		// network log.
		//
		// The key this effect is FOR is the workspace. Settings (#1370) suppresses
		// the same class the same way; naming the real key is what makes the
		// suppression safe rather than a blanket silencing.
		const ws = wsSlug;
		// And the two collections' CURRENT slugs (BUG-3481): a renamed
		// conventions or playbooks collection is listed under its new slug.
		// The default slug resolves to itself, so an unrenamed workspace loads
		// once, as before.
		const convSlug = conventionsSlug;
		const pbSlug = playbooksSlug;
		if (ws) untrack(() => loadData(ws, convSlug, pbSlug));
	});

	// Bumped by every `loadData()`. The identity fence and this ask different
	// questions and neither implies the other: the fence asks whether the
	// SIGNED-IN USER changed, this asks whether a NEWER LOAD for the same user
	// already landed. A workspace switch produces exactly the second.
	let loadGen = 0;

	const conventionsSlug = $derived(artifactSlugFor(wsSlug, 'convention'));
	const playbooksSlug = $derived(artifactSlugFor(wsSlug, 'playbook'));

	async function loadData(ws: string, convSlug: string = conventionsSlug, pbSlug: string = playbooksSlug) {
		const epochAtEntry = captureIdentity();
		const myLoad = ++loadGen;
		loading = true;
		try {
			const [libraryRes, playbookRes, existingConventions, existingPlaybooks, builtins] = await Promise.all([
				api.library.get(),
				api.library.getPlaybooks(),
				// No `all` param (TASK-3462 U3b): the server has none, reads any
				// unknown parameter as a FIELD filter, and so answered [] here, which
				// left the title match below matching nothing. A plain list already
				// returns every status.
				api.items.listAllByCollection(ws, convSlug).catch(() => [] as Item[]),
				api.items.listAllByCollection(ws, pbSlug).catch(() => [] as Item[]),
				// A server before TASK-3462 has no listing: the title match
				// below then decides "Active" alone, as it always did.
				api.builtins.list(ws).catch(() => [] as BuiltinListEntry[]),
			]);
			if (!identityHeld(epochAtEntry)) return;
			if (myLoad !== loadGen) return;
			categories = libraryRes.categories;
			playbookCategories = playbookRes.categories;
			// THE SHARPEST READS ON THIS PAGE. These two sets are what the
			// activate handlers consult to decide whether a library entry is
			// already in the workspace, so a set belonging to the previous
			// session's workspace makes the NEW user's activate button either
			// dead or duplicating.
			activeConventionTitles = new Set(existingConventions.map((item) => item.title));
			activePlaybookTitles = new Set(existingPlaybooks.map((item) => item.title));
			conventionItemsByTitle = new Map(existingConventions.map((item) => [item.title, item]));
			playbookItemsByTitle = new Map(existingPlaybooks.map((item) => [item.title, item]));
			builtinEntries = builtins;
			// RE-STAMPED HERE, AFTER the data it vouches for has landed — never
			// before the await (BUG-3084, the roles board's checkpoint-14
			// lesson). `pageIdentityHeld()` means "this page's DATA belongs to
			// the signed-in user", and the activate handlers compose writes from
			// that data. Re-stamping at the top answers yes for the whole
			// round-trip while the four collections are still the previous
			// session's, so the guard would vouch for data it has not replaced.
			identityEpochAtLoad = epochAtEntry;
			loadError = null;
		} catch (err) {
			if (!identityHeld(epochAtEntry)) return;
			if (myLoad !== loadGen) return;
			loadError = err;
			categories = [];
			playbookCategories = [];
			// CLEARED here too, because the re-stamp below vouches for whatever
			// is left and a failed load replaces neither set.
			activeConventionTitles = new Set();
			activePlaybookTitles = new Set();
			conventionItemsByTitle = new Map();
			playbookItemsByTitle = new Map();
			builtinEntries = [];
			// RE-STAMPED ON THE ERROR PATH TOO: omitting it pins the page inert
			// for ever on a transient network error, which is the outage #1374
			// was opened to repair, and is the worse failure of the two.
			identityEpochAtLoad = epochAtEntry;
		} finally {
			// NOT identity-fenced: this must run on every exit path or the page
			// is pinned at its skeleton, and the flag discloses nothing about
			// either user. GENERATION-gated though, so only the NEWEST load may
			// declare the page loaded.
			if (myLoad === loadGen) loading = false;
		}
	}

	// One load serves both tabs, so one subscription does too.
	onDestroy(reloadFailedOnRecovery({
		key: () => wsSlug,
		loading: () => loading,
		failed: () => !!loadError && loadFailure('', loadError).retryable,
		load: () => loadData(wsSlug)
	}));

	// Activate renders only for an account that may create in the collection
	// the activation writes to (BUG-3264); the server refuses the rest.
	let canActivateConventions = $derived(canCreateIn(conventionsSlug));
	let canActivatePlaybooks = $derived(canCreateIn(playbooksSlug));

	async function activateConvention(convention: LibraryConvention) {
		if (builtinActive(builtinEntries, convention, activeConventionTitles) || activatingTitle) return;
		// BOTH QUESTIONS. `pageIdentityHeld()` first, for the reason the roles
		// board's drag handlers need it: the convention this writes was chosen
		// from a list `loadData` fetched under the PREVIOUS identity, and a
		// click after the change is the current epoch, so an entry capture
		// passes and the previous session's choice is activated into whatever
		// workspace is on screen now.
		if (!pageIdentityHeld()) return;
		const epochAtEntry = captureIdentity();
		activatingTitle = convention.title;
		try {
			const created = await api.library.activate(wsSlug, convention);
			if (!identityHeld(epochAtEntry)) return;
			activeConventionTitles = new Set([...activeConventionTitles, convention.title]);
			if (created?.id) conventionItemsByTitle = new Map(conventionItemsByTitle).set(convention.title, created);
			toast = `Activated: ${convention.title}`;
			// FENCED, and the timer is the reason this surface's population is
			// 7 rather than 3: it commits 3 seconds after the handler returned,
			// by which time the identity may have moved. Clearing then would
			// wipe a toast belonging to whoever is signed in NOW. The identity
			// listener already clears `toast`, so the stale timer has nothing
			// legitimate left to do.
			setTimeout(() => {
				if (!identityHeld(epochAtEntry)) return;
				toast = null;
			}, 3000);
		} catch {
			if (!identityHeld(epochAtEntry)) return;
			toast = `Failed to activate: ${convention.title}`;
			setTimeout(() => {
				if (!identityHeld(epochAtEntry)) return;
				toast = null;
			}, 3000);
		} finally {
			// FENCED, unlike `loading` above, and the asymmetry is deliberate.
			// `activatingTitle` is cleared by `resetTransientState()` on every
			// identity change, so a stale continuation clearing it again can
			// only release a gate the NEW user's own click is holding — which
			// permits a second concurrent activation.
			if (identityHeld(epochAtEntry)) activatingTitle = null;
		}
	}

	async function activatePlaybook(playbook: LibraryPlaybook) {
		if (builtinActive(builtinEntries, playbook, activePlaybookTitles) || activatingTitle) return;
		// BOTH QUESTIONS. `pageIdentityHeld()` first, for the reason the roles
		// board's drag handlers need it: the playbook this writes was chosen
		// from a list `loadData` fetched under the PREVIOUS identity, and a
		// click after the change is the current epoch, so an entry capture
		// passes and the previous session's choice is activated into whatever
		// workspace is on screen now.
		if (!pageIdentityHeld()) return;
		const epochAtEntry = captureIdentity();
		activatingTitle = playbook.title;
		try {
			const created = await api.library.activatePlaybook(wsSlug, playbook);
			if (!identityHeld(epochAtEntry)) return;
			activePlaybookTitles = new Set([...activePlaybookTitles, playbook.title]);
			if (created?.id) playbookItemsByTitle = new Map(playbookItemsByTitle).set(playbook.title, created);
			toast = `Activated: ${playbook.title}`;
			// See the timer note in activateConvention.
			setTimeout(() => {
				if (!identityHeld(epochAtEntry)) return;
				toast = null;
			}, 3000);
		} catch {
			if (!identityHeld(epochAtEntry)) return;
			toast = `Failed to activate: ${playbook.title}`;
			setTimeout(() => {
				if (!identityHeld(epochAtEntry)) return;
				toast = null;
			}, 3000);
		} finally {
			// See the note in activateConvention.
			if (identityHeld(epochAtEntry)) activatingTitle = null;
		}
	}

	function truncate(text: string, max: number): string {
		return text.length > max ? text.slice(0, max) + '...' : text;
	}

	function previewSteps(content: string): string {
		const lines = content.split('\n').filter((l) => l.match(/^\d+\./));
		return lines.slice(0, 3).join('\n');
	}

	// The browser tab names this section (TASK-2261, audit C99). Pathname is
	// read so a reuse across workspaces re-sets it (see activity/+page.svelte).
	$effect(() => {
		page.url.pathname;
		titleStore.setPageTitle({ section: 'Library', item: null });
	});
</script>

<div class="library">
	{#if loading}
		<div class="loading">Loading library...</div>
	{:else}
		<header class="library-header">
			<h1>Library</h1>
			<p class="subtitle">Pre-built conventions and playbooks to guide agent behavior. Activate the ones that fit your workflow.</p>
		</header>
		<AgentTermsLegend />

		<div class="tabs" role="tablist" aria-label="Library">
			{#each TABS as tab (tab)}
				<button
					id="library-tab-{tab}"
					class="tab"
					class:active={activeTab === tab}
					role="tab"
					aria-selected={activeTab === tab}
					aria-controls="library-tabpanel"
					tabindex={activeTab === tab ? 0 : -1}
					onclick={() => selectTab(tab)}
					onkeydown={onTabKeydown}
				>
					{tab === 'conventions' ? 'Conventions' : 'Playbooks'}
				</button>
			{/each}
		</div>

		<div id="library-tabpanel" role="tabpanel" aria-labelledby="library-tab-{activeTab}">

		{#if activeTab === 'conventions'}
			{#if loadError}
				{@const failure = loadFailure('the convention library', loadError)}
				<ContentError
					title={failure.title}
					detail={failure.detail}
					onRetry={failure.retryable ? () => { if (wsSlug) void loadData(wsSlug); } : undefined}
				/>
			{:else if categories.length === 0}
				<p class="empty">No conventions available.</p>
			{/if}

			{#each categories as category (category.name)}
				<section class="category">
					<div class="category-header">
						<span class="category-icon">{categoryIcons[category.name] ?? '\u{1F4E6}'}</span>
						<div>
							<h2>{category.name}</h2>
							{#if category.description}
								<p class="category-desc">{category.description}</p>
							{/if}
						</div>
					</div>

					<div class="card-grid">
						{#each category.conventions as convention (convention.title)}
							{@const isActive = builtinActive(builtinEntries, convention, activeConventionTitles)}
							{@const offer = builtinOfferLabel(builtinEntries, convention.key)}
							{@const isActivating = activatingTitle === convention.title}
							{@const cardKey = `c-${category.name}-${convention.key ?? convention.title}`.replace(/[^A-Za-z0-9_-]/g, '-')}
							{@const isExpanded = expandedCards.has(cardKey)}
							<div class="card">
								<div class="card-body">
									<h3 class="card-title">{convention.title}</h3>
									<div class="badges">
										<!-- TASK-2257 (C72): each chip says what it is, to a pointer
										     (title) and to a screen reader (the hidden prefix). -->
										<Chip size="sm" color="var(--status-blue)" title={termTitle('trigger', convention.trigger)}><span class="sr-only">{'Trigger: '}</span>{convention.trigger}</Chip>
										<Chip size="sm" color="var(--accent-purple)" title={termTitle('surface', conventionSurfaceLabel(convention))}><span class="sr-only">{'Surface: '}</span>{conventionSurfaceLabel(convention)}</Chip>
										<Chip size="sm" color={ownValue(priorityColors, convention.enforcement) ?? 'var(--accent-gray)'} title={termTitle('enforcement', convention.enforcement)}>
											<span class="sr-only">{'Enforcement: '}</span>{convention.enforcement}
										</Chip>
										{#if convention.commands?.length}
											<Chip size="sm" color="var(--accent-purple)">{convention.commands.length} cmd{convention.commands.length > 1 ? 's' : ''}</Chip>
										{/if}
									</div>
									{#if isExpanded}
										<p class="card-content card-full" id="card-full-{cardKey}">{convention.content}</p>
									{:else}
										<p class="card-content">{truncate(convention.content, 100)}</p>
									{/if}
									{#if convention.content.length > 100}
										<button class="expand-btn" aria-expanded={isExpanded} aria-controls={isExpanded ? `card-full-${cardKey}` : undefined} onclick={() => toggleCard(cardKey)}>
											{isExpanded ? 'Show less' : 'Show full text'}
										</button>
									{/if}
								</div>
								<div class="card-action">
									{#if isActive}
										{@const href = activeItemHref(convention, conventionItemsByTitle, conventionsSlug)}
										{#if href}
											<a class="active-link" {href} title="Open the convention this created"><Chip color={statusColor('active')}>Active</Chip><span class="sr-only">{`: open ${convention.title}`}</span></a>
										{:else}
											<Chip color={statusColor('active')}>Active</Chip>
										{/if}
										{#if offer}
											<a
												class="builtin-offer"
												href={`/${username}/${wsSlug}/${offer.entry.collection_slug}/${offer.entry.ref ?? offer.entry.slug}`}
												title={offer.title}
											>{offer.label}</a>
										{/if}
									{:else if canActivateConventions}
										<button
											class="activate-btn"
											disabled={isActivating}
											onclick={() => activateConvention(convention)}
										>
											{#if isActivating}
												<span class="spinner"></span>
											{:else}
												Activate
											{/if}
										</button>
									{/if}
								</div>
							</div>
						{/each}
					</div>
				</section>
			{/each}
		{:else}
			{#if loadError}
				{@const failure = loadFailure('the playbook library', loadError)}
				<ContentError
					title={failure.title}
					detail={failure.detail}
					onRetry={failure.retryable ? () => { if (wsSlug) void loadData(wsSlug); } : undefined}
				/>
			{:else if playbookCategories.length === 0}
				<p class="empty">No playbooks available.</p>
			{/if}

			{#each playbookCategories as category (category.name)}
				<section class="category">
					<div class="category-header">
						<span class="category-icon">{categoryIcons[category.name] ?? '\u{1F4D8}'}</span>
						<div>
							<h2>{category.name}</h2>
							{#if category.description}
								<p class="category-desc">{category.description}</p>
							{/if}
						</div>
					</div>

					<div class="card-grid">
						{#each category.playbooks as playbook (playbook.title)}
							{@const isActive = builtinActive(builtinEntries, playbook, activePlaybookTitles)}
							{@const offer = builtinOfferLabel(builtinEntries, playbook.key)}
							{@const isActivating = activatingTitle === playbook.title}
							{@const cardKey = `p-${category.name}-${playbook.key ?? playbook.title}`.replace(/[^A-Za-z0-9_-]/g, '-')}
							{@const isExpanded = expandedCards.has(cardKey)}
							<div class="card">
								<div class="card-body">
									<h3 class="card-title">{playbook.title}</h3>
									<div class="badges">
										<PlaybookInvokeChips slug={playbook.invocation_slug} />
										<Chip size="sm" color="var(--status-blue)" title={termTitle('trigger', playbook.trigger)}><span class="sr-only">{'Trigger: '}</span>{playbook.trigger}</Chip>
										<Chip size="sm" color="var(--accent-purple)" title={termTitle('surface', playbook.scope)}><span class="sr-only">{'Scope: '}</span>{playbook.scope}</Chip>
										<PlaybookInvokeChips argCount={playbook.arguments?.length ?? 0} />
									</div>
									{#if isExpanded}
										<p class="card-content card-full" id="card-full-{cardKey}">{playbook.content}</p>
									{:else}
										<p class="card-content card-steps">{previewSteps(playbook.content)}</p>
									{/if}
									{#if playbook.content.trim() !== previewSteps(playbook.content).trim()}
										<button class="expand-btn" aria-expanded={isExpanded} aria-controls={isExpanded ? `card-full-${cardKey}` : undefined} onclick={() => toggleCard(cardKey)}>
											{isExpanded ? 'Show less' : 'Show full text'}
										</button>
									{/if}
								</div>
								<div class="card-action">
									{#if isActive}
										{@const href = activeItemHref(playbook, playbookItemsByTitle, playbooksSlug)}
										{#if href}
											<a class="active-link" {href} title="Open the playbook this created"><Chip color={statusColor('active')}>Active</Chip><span class="sr-only">{`: open ${playbook.title}`}</span></a>
										{:else}
											<Chip color={statusColor('active')}>Active</Chip>
										{/if}
										{#if offer}
											<a
												class="builtin-offer"
												href={`/${username}/${wsSlug}/${offer.entry.collection_slug}/${offer.entry.ref ?? offer.entry.slug}`}
												title={offer.title}
											>{offer.label}</a>
										{/if}
									{:else if canActivatePlaybooks}
										<button
											class="activate-btn"
											disabled={isActivating}
											onclick={() => activatePlaybook(playbook)}
										>
											{#if isActivating}
												<span class="spinner"></span>
											{:else}
												Activate
											{/if}
										</button>
									{/if}
								</div>
							</div>
						{/each}
					</div>
				</section>
			{/each}
		{/if}
		</div>
	{/if}

	{#if toast}
		<div class="toast">{toast}</div>
	{/if}
</div>

<style>
	.library { max-width: var(--content-max-width); margin: 0 auto; padding: var(--space-8) var(--space-6); }
	.loading { text-align: center; padding-top: 20vh; color: var(--text-muted); }
	.empty { color: var(--text-muted); text-align: center; padding-top: 10vh; }
	.library-header { margin-bottom: var(--space-6); }
	.library-header h1 { font-size: 1.6em; margin-bottom: var(--space-2); }
	.subtitle { color: var(--text-secondary); font-size: 0.95em; }

	.tabs {
		display: flex;
		gap: var(--space-1);
		margin-bottom: var(--space-8);
		border-bottom: 1px solid var(--border);
		padding-bottom: 0;
	}
	.tab {
		padding: var(--space-2) var(--space-4);
		background: none;
		border: none;
		border-bottom: 2px solid transparent;
		color: var(--text-secondary);
		font-size: 0.95em;
		font-weight: 600;
		cursor: pointer;
		transition: color 0.15s, border-color 0.15s;
		margin-bottom: -1px;
	}
	.tab:hover { color: var(--text-primary); }
	.tab.active {
		color: var(--accent-blue);
		border-bottom-color: var(--accent-blue);
	}

	.category { margin-bottom: var(--space-8); }
	.category-header { display: flex; align-items: center; gap: var(--space-3); margin-bottom: var(--space-4); }
	.category-icon { font-size: 1.4em; }
	.category-header h2 { font-size: 1.1em; text-transform: capitalize; }
	.category-desc { font-size: 0.85em; color: var(--text-muted); margin-top: 2px; }

	.card-grid { display: grid; grid-template-columns: 1fr; gap: var(--space-3); }
	@media (min-width: 640px) {
		.card-grid { grid-template-columns: 1fr 1fr; }
	}

	.card {
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		padding: var(--space-4);
		display: flex;
		flex-direction: column;
		justify-content: space-between;
		gap: var(--space-3);
		transition: border-color 0.15s;
	}
	.card:hover { border-color: var(--accent-blue); }

	.card-body { display: flex; flex-direction: column; gap: var(--space-2); }
	.card-title { font-size: 0.95em; font-weight: 600; }
	.card-content { font-size: 0.85em; color: var(--text-secondary); line-height: 1.5; }
	.card-steps { white-space: pre-line; }
	.card-full { white-space: pre-wrap; overflow-wrap: anywhere; }
	.expand-btn {
		align-self: flex-start;
		background: none;
		border: none;
		padding: 0;
		color: var(--accent-blue);
		font-size: 0.8em;
		font-weight: 600;
		cursor: pointer;
	}
	.expand-btn:hover { text-decoration: underline; }
	.active-link { text-decoration: none; border-radius: 999px; }
	.active-link:hover :global(*) { text-decoration: underline; }

	.badges { display: flex; flex-wrap: wrap; gap: var(--space-1); }

	.card-action { display: flex; justify-content: flex-end; align-items: center; gap: var(--space-2, 8px); flex-wrap: wrap; }
	.builtin-offer {
		font-size: 0.75rem;
		font-weight: 600;
		color: var(--status-blue);
		text-decoration: none;
		border: 1px solid currentColor;
		border-radius: 999px;
		padding: 2px 8px;
	}
	.builtin-offer:hover { text-decoration: underline; }

	.activate-btn {
		padding: var(--space-1) var(--space-4);
		background: var(--accent-blue);
		color: #fff;
		border-radius: var(--radius);
		font-size: 0.8em;
		font-weight: 600;
		cursor: pointer;
		border: none;
		display: flex;
		align-items: center;
		gap: var(--space-2);
		transition: opacity 0.15s;
	}
	.activate-btn:hover { opacity: 0.9; }
	.activate-btn:disabled { opacity: 0.6; cursor: not-allowed; }

	.spinner {
		width: 14px;
		height: 14px;
		border: 2px solid rgba(255, 255, 255, 0.3);
		border-top-color: #fff;
		border-radius: 50%;
		animation: spin 0.6s linear infinite;
	}
	@keyframes spin { to { transform: rotate(360deg); } }

	.toast {
		position: fixed;
		bottom: var(--space-6);
		left: 50%;
		transform: translateX(-50%);
		background: var(--bg-tertiary);
		border: 1px solid var(--border);
		padding: var(--space-3) var(--space-6);
		border-radius: var(--radius-lg);
		font-size: 0.85em;
		color: var(--text-primary);
		z-index: 100;
		box-shadow: 0 4px 12px rgba(0, 0, 0, 0.3);
		animation: fade-in 0.2s ease;
	}
	@keyframes fade-in { from { opacity: 0; transform: translateX(-50%) translateY(8px); } }
</style>
