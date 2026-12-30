<!--
	QuickCaptureSheet — the mobile BottomNav's center "＋" action (PLAN-1694,
	TASK-1698). A self-contained capture flow: pick a collection, type a title,
	create. "Add" stays on the current screen and readies the sheet for the
	next capture; "Add and open" goes to the new item (TASK-3590), unless the
	next capture was typed meanwhile: then it stays, as "Add" does (BUG-5522).
	Deliberately does NOT reuse the Sidebar's
	quickAdd overlay (uiStore.requestQuickAdd) — that path only works while the Sidebar is
	mounted and renders a desktop-ish overlay (PLAN-1694). The
	create logic mirrors Sidebar.svelte's submitQuickAdd so behaviour (default
	status, content template, add vs add-and-open) stays consistent.

	Presents as a DockedSheet (anchored above the bottom nav) like the
	Workspace/You sheets, so the nav stays visible/tappable, the ＋ slot stays
	lit, and BottomNav's mutual-exclusion toggles work symmetrically. It was
	previously a full-screen common/BottomSheet that covered the nav and
	stacked on top of an open Search/Workspace/You surface (BUG-1765).

	Accepts an optional `preselect` prop (`{ workspace, collection }`): on each
	closed-to-open transition, sets the target workspace when not bound to a
	route workspace and selects that collection once its editable list is loaded
	(ignoring preselect if `wsSlug` is bound to a different workspace). Without
	a preselect it keeps the pick from the last open, re-defaulting to tasks or
	the first collection only when that pick is missing or stale. User changes
	stick while the sheet stays open.
-->
<script lang="ts">
	import { untrack } from 'svelte';
	import { lastWorkspace } from '#lib/stores/lastWorkspace.svelte.ts';
	import { pickShellWorkspace } from '#lib/stores/shellWorkspace.ts';
	import { tabsStore } from '#lib/stores/tabs.svelte.ts';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import { canEditCollection } from '#lib/utils/permissions.ts';
	import type { Collection, WorkspaceMembership } from '#lib/types/index.ts';
	import { goto } from '$app/navigation';
	import { api, isPlanLimitError } from '#lib/api/client.ts';
	import { showPlanLimitToast } from '#lib/billing/planLimitToast.ts';
	import { collectionStore } from '#lib/stores/collections.svelte.ts';
	import { workspaceStore } from '#lib/stores/workspace.svelte.ts';
	import { toastStore } from '#lib/stores/toast.svelte.ts';
	import { titleLimitError } from '#lib/items/titleLimit.ts';
	import { announceCaptured, capturedLabel } from '#lib/items/quickCapture.ts';
	import { workspaceHomePath } from '#lib/utils/workspace-route.ts';
	import PlanLimitPrompt from '#lib/components/billing/PlanLimitPrompt.svelte';
	import { parseSettings, itemUrlId, isAgentCollection } from '#lib/types/index.ts';
	import { createDefaultFields } from '#lib/collections/createDefaults.ts';
	import DockedSheet from '#lib/components/layout/DockedSheet.svelte';

	let {
		open,
		onclose,
		wsSlug,
		wsPrefix,
		preselect = null
	}: {
		open: boolean;
		onclose: () => void;
		wsSlug: string | undefined;
		wsPrefix: string;
		preselect?: { workspace: string; collection: string } | null;
	} = $props();

	// Agent/system collections (conventions, playbooks) are structured forms,
	// not quick-capture targets — mirror the Sidebar's regularCollections split.
	// Grouped by the bootstrap_include trait, not a slug list. TASK-2657.
	// Only collections the caller may create in (BUG-3258); the server refuses
	// the rest.
	let chosenWorkspace = $state('');
	let targetCollections = $state<Collection[]>([]);
	let targetMembership = $state<WorkspaceMembership | null>(null);
	let loadingWorkspace = $state(false);
	let workspaceError = $state('');
	const selectedWorkspace = $derived(workspaceStore.workspaces?.find(w => w.slug === chosenWorkspace) ?? pickShellWorkspace(workspaceStore.workspaces, lastWorkspace.current, tabsStore.tabs));
	const targetSlug = $derived(wsSlug || selectedWorkspace?.slug);
	// '' when no link can be built (BUG-4802): the capture is confirmed without one.
	const targetPrefix = $derived(wsSlug ? wsPrefix : selectedWorkspace ? (workspaceHomePath(selectedWorkspace) ?? '') : '');
	// With a wsSlug, only that workspace's list: the store holds the last one's
	// until the next load lands (TASK-5434).
	const routeWorkspaceId = $derived(wsSlug ? [workspaceStore.current, ...(workspaceStore.workspaces ?? [])].find(w => w?.slug === wsSlug)?.id : undefined);
	const routeStatus = $derived(wsSlug ? collectionStore.collectionsStatusFor(wsSlug, routeWorkspaceId) : 'ready');
	const listLoading = $derived(wsSlug ? routeStatus === 'loading' : loadingWorkspace);
	const listError = $derived(wsSlug ? (routeStatus === 'failed' ? "Couldn't load collections." : '') : workspaceError);
	const collections = $derived((wsSlug ? collectionStore.collectionsFor(wsSlug, routeWorkspaceId) : targetCollections).filter(c => !isAgentCollection(c) && (wsSlug ? workspaceStore.canEditCollection(c.id) : canEditCollection(targetMembership, c.id))));

	// Apply a workspace preselect on the closed-to-open edge before the
	// target-loading effect runs, so off-route opens load the preselected
	// workspace rather than a stale dropdown pick. Plain let edge tracker so
	// writing chosenWorkspace never self-invalidates.
	let wasOpenForWorkspace = false;
	$effect(() => {
		if (!open) {
			wasOpenForWorkspace = false;
			return;
		}
		if (!wasOpenForWorkspace) {
			wasOpenForWorkspace = true;
			const pre = untrack(() => preselect);
			if (!untrack(() => wsSlug) && pre) {
				chosenWorkspace = pre.workspace;
			}
		}
	});

	let request = 0;
	async function loadTarget(slug: string) {
		const ticket = ++request;
		const sameIdentity = authStore.identityFence();
		loadingWorkspace = true; workspaceError = ''; targetCollections = []; targetMembership = null;
		try {
			const [rows, membership] = await Promise.all([api.collections.list(slug), api.workspaces.me(slug)]);
			if (ticket !== request || !sameIdentity()) return;
			targetCollections = rows; targetMembership = membership;
		} catch { if (ticket === request && sameIdentity()) workspaceError = 'Could not load this workspace. Try again.'; }
		finally { if (ticket === request && sameIdentity()) loadingWorkspace = false; }
	}
	$effect(() => {
		if (open && !wsSlug && targetSlug) { const slug = targetSlug; untrack(() => { void loadTarget(slug); }); }
		return () => { request++; };
	});

	function retryList() {
		if (wsSlug) void collectionStore.loadCollections(wsSlug).catch(() => {});
		else if (targetSlug) void loadTarget(targetSlug);
	}

	let selectedSlug = $state('');
	let title = $state('');
	let submitting = $state(false);
	let titleEl: HTMLTextAreaElement | undefined = $state();
	// Bumped by every keystroke: a submission clears the title only if nothing
	// was typed since it was sent, even text identical to what it sent
	// (TASK-3599, retro of #2067). Not $state: only submit reads it.
	let inputVersion = 0;

	// Track the closed-to-open edge with plain lets (not $state) so writing
	// selectedSlug never re-triggers this effect. On each open, select
	// preselect.collection once the matching workspace's collections are ready
	// (ignoring preselect when targetSlug differs). Without a preselect the
	// remembered pick from the last open is kept. Only a missing or stale slug
	// re-defaults to tasks (or the first), e.g. when the workspace changed
	// since last open, so submit() never silently no-ops (PLAN-1694).
	let wasOpen = false;
	let needsInitialSelection = false;
	$effect(() => {
		if (!open) {
			wasOpen = false;
			needsInitialSelection = false;
			return;
		}
		if (!wasOpen) {
			wasOpen = true;
			needsInitialSelection = true;
		}
		if (!wsSlug && loadingWorkspace) return;
		if (!collections.length) return;
		const fallback = (collections.find((c) => c.slug === 'tasks') ?? collections[0]).slug;
		if (needsInitialSelection) {
			needsInitialSelection = false;
			const pre = untrack(() => preselect);
			const slug = untrack(() => targetSlug);
			if (pre && pre.workspace === slug && collections.some((c) => c.slug === pre.collection)) {
				selectedSlug = pre.collection;
				return;
			}
		}
		const selected = untrack(() => selectedSlug);
		if (!selected || !collections.some((c) => c.slug === selected)) {
			selectedSlug = fallback;
		}
	});

	function close() {
		title = '';
		onclose();
	}

	async function submit(openAfter = false) {
		if (!targetSlug || !selectedSlug || !title.trim() || submitting) return;
		const coll = collections.find((c) => c.slug === selectedSlug);
		if (!coll) return;
		// BUG-3115: refuse a too-long title before sending; the sheet keeps it.
		const limitError = titleLimitError(title.trim());
		if (limitError) {
			toastStore.show(limitError, 'error');
			return;
		}
		submitting = true;
		const t = title.trim();
		const sentVersion = inputVersion;
		// The workspace the item is created in, prefix and all: a switch while
		// the create is in flight must not point the link elsewhere (TASK-3599).
		const ws = targetSlug;
		const prefix = targetPrefix;
		try {
			const settings = parseSettings(coll);
			// BUG-3078: the status default goes through the declared type.
			const defaultFields: Record<string, any> = createDefaultFields(coll);
			const item = await api.items.create(ws, coll.slug, {
				title: t,
				content: settings.content_template || '',
				fields: JSON.stringify(defaultFields),
				source: 'web'
			});
			const url = prefix ? `${prefix}/${coll.slug}/${itemUrlId(item)}?new=1` : '';
			if (!openAfter || !url || inputVersion !== sentVersion) {
				if (url) announceCaptured(item, url);
				else toastStore.show(`Added ${capturedLabel(item)}`, 'success');
				// Clear only what was sent: text typed while the request was
				// in flight is the next capture, not this one.
				if (inputVersion === sentVersion) title = '';
				if (open) requestAnimationFrame(() => titleEl?.focus());
				return;
			}
			title = '';
			onclose();
			goto(url);
		} catch (err: any) {
			if (isPlanLimitError(err)) {
				showPlanLimitToast(err, { scope: 'new-item-sheet', blocked: 'add an item' });
			} else {
				toastStore.show(err?.message || 'Failed to create item', 'error');
			}
		} finally {
			submitting = false;
		}
	}

	function autofocus(node: HTMLElement) {
		requestAnimationFrame(() => node.focus());
	}

	function onkeydown(e: KeyboardEvent) {
		if (e.key === 'Enter' && !e.shiftKey) {
			e.preventDefault();
			submit(e.metaKey || e.ctrlKey);
		}
	}
</script>

<DockedSheet {open} onclose={close} label="Quick capture">
	<div class="capture">
		<h2 class="capture-heading">Quick capture</h2>
		{#if !wsSlug}
			<select class="capture-collection" aria-label="Workspace" value={targetSlug} onchange={event => chosenWorkspace = event.currentTarget.value}>
				{#each workspaceStore.workspaces ?? [] as workspace}<option value={workspace.slug}>{workspace.name}</option>{/each}
			</select>
		{/if}
		{#if listLoading}<p role="status">Loading collections…</p>{/if}
		{#if listError}
			<p role="alert">{listError}</p>
			<div class="capture-actions"><button class="capture-cancel" type="button" onclick={retryList}>Retry</button></div>
		{/if}
		{#if listLoading || listError}
			<!-- Loading or failed: the status above stands in for the empty state. -->
		{:else if collections.length === 0}
			<p class="capture-empty">You can't add items in this workspace.</p>
			<div class="capture-actions">
				<button class="capture-cancel" type="button" onclick={close}>Close</button>
			</div>
		{:else}
		<select class="capture-collection" bind:value={selectedSlug} aria-label="Collection">
			{#each collections as c (c.id)}
				<option value={c.slug}>{c.icon} {c.name}</option>
			{/each}
		</select>
		<textarea aria-label="New item title"
			class="capture-title"
			bind:value={title}
			oninput={() => inputVersion++}
			bind:this={titleEl}
			use:autofocus
			{onkeydown}
			placeholder="What needs doing?"
			rows="3"
		></textarea>
		<PlanLimitPrompt scope="new-item-sheet" />
		<div class="capture-actions">
			<button class="capture-cancel" type="button" onclick={close}>Close</button>
			<button
				class="capture-open"
				type="button"
				onclick={() => submit(true)}
				disabled={!title.trim() || submitting}
			>Add and open</button>
			<button
				class="capture-submit"
				type="button"
				onclick={() => submit()}
				disabled={!title.trim() || submitting}
			>
				{submitting ? 'Adding…' : 'Add'}
			</button>
		</div>
		{/if}
	</div>
</DockedSheet>

<style>
	.capture-empty {
		margin: 0;
		color: var(--text-secondary);
	}
	.capture {
		display: flex;
		flex-direction: column;
		gap: var(--space-3);
		padding: 0 var(--space-5) var(--space-4);
	}
	.capture-heading {
		margin: 0;
		font-size: 1.05em;
		font-weight: 600;
		color: var(--text-primary);
	}
	.capture-collection {
		appearance: none;
		background: var(--bg-primary);
		color: var(--text-primary);
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		padding: var(--space-2) var(--space-3);
		font-size: 0.95em;
		font-family: var(--font-ui);
	}
	.capture-title {
		background: var(--bg-primary);
		color: var(--text-primary);
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		padding: var(--space-3);
		font-size: 1em;
		font-family: var(--font-ui);
		resize: none;
		line-height: 1.4;
	}
	.capture-title:focus,
	.capture-collection:focus {
		border-color: var(--accent-blue);
	}
	.capture-actions {
		display: flex;
		justify-content: flex-end;
		gap: var(--space-2);
	}
	.capture-cancel,
	.capture-open,
	.capture-submit {
		padding: var(--space-2) var(--space-4);
		border-radius: var(--radius-sm);
		font-size: 0.95em;
		font-weight: 600;
		cursor: pointer;
		border: 1px solid var(--border);
	}
	.capture-cancel {
		background: var(--bg-primary);
		color: var(--text-secondary);
	}
	.capture-submit {
		background: var(--accent-blue);
		color: #fff;
		border-color: var(--accent-blue);
	}
	/* TASK-3590: the secondary "Add and open". */
	.capture-open {
		background: var(--bg-primary);
		color: var(--text-primary);
	}
	.capture-open:disabled,
	.capture-submit:disabled {
		opacity: 0.5;
		cursor: not-allowed;
	}
</style>
