<!--
	WorkspaceSheet — the mobile "Workspace" slot surface (PLAN-1694, TASK-1701).

	A docked sheet (DockedSheet, anchored above the nav): the current workspace
	with a Switch button (WorkspaceSwitcher in card mode, TASK-4546), then a
	Navigate tile grid (Dashboard/Activity/Insights/Roles/Starred/Tags/Settings)
	and the Collections list with item counts and per-collection "+" quick
	capture into the current workspace for editable regular collections.
-->
<script lang="ts">
	import { singularCollectionName } from '#lib/collections/singularName.ts';
	import { page } from '$app/state';
	import { goto, afterNavigate } from '$app/navigation';
	import { workspaceStore } from '#lib/stores/workspace.svelte.ts';
	import { collectionStore } from '#lib/stores/collections.svelte.ts';
	import { isAgentCollection } from '#lib/types/index.ts';
	import { getPrimaryDestinations, getActiveKey } from '#lib/nav/destinations.ts';
	import WorkspaceRecents from './WorkspaceRecents.svelte';
	import { itemHistorySetting } from '#lib/stores/itemHistorySetting.svelte.ts';
	import WorkspaceSwitcher from './WorkspaceSwitcher.svelte';
	import DockedSheet from '#lib/components/layout/DockedSheet.svelte';
	import { workspacePrefix } from '#lib/utils/workspace-route.ts';
	import { paneOverlay } from '#lib/stores/paneOverlay.svelte.ts';

	let {
		open,
		onclose,
		oncapture
	}: {
		open: boolean;
		onclose: () => void;
		oncapture?: (workspaceSlug: string, collectionSlug: string) => void;
	} = $props();

	// '' when no link can be built (BUG-4802): no tiles or collections render then.
	let wsPrefix = $derived(workspacePrefix(workspaceStore.current, page.params));
	let isGuest = $derived(workspaceStore.current?.is_guest ?? false);
	let activeKey = $derived(getActiveKey(page.url.pathname, wsPrefix));

	// Navigate tiles: every static destination (Activity has no bottom-bar slot of
	// its own); Settings dropped for guests.
	let navDestinations = $derived(
		getPrimaryDestinations(wsPrefix)
			.filter((d) => !(d.guestHidden && isGuest))
	);

	// Only this workspace's list: the store holds the last one's until the next
	// load lands (TASK-5434).
	let wsSlug = $derived(workspaceStore.current?.slug ?? '');
	let wsId = $derived(workspaceStore.current?.id);
	let collections = $derived(collectionStore.collectionsFor(wsSlug, wsId));
	let collectionsStatus = $derived(collectionStore.collectionsStatusFor(wsSlug, wsId));

	// Grouped by the bootstrap_include trait, not a slug list. TASK-2657.
	let regularCollections = $derived(collections.filter((c) => !isAgentCollection(c)));
	let agentCollections = $derived(collections.filter((c) => isAgentCollection(c)));

	function retryCollections() {
		void collectionStore.loadCollections(wsSlug).catch(() => {});
	}

	// Close on navigation (the tiles/collections navigate on select).
	afterNavigate((nav) => {
		if (nav.shallow) return;
		if (nav.type !== 'enter' && open) onclose();
	});

	function navigate(href: string) {
		onclose();
		// The page asked for is behind the open item: closing the item shows it
		// with its filters, which a bare address would drop.
		if (paneOverlay.top && href === page.url.pathname) return paneOverlay.top.close();
		goto(href);
	}
</script>

<DockedSheet {open} {onclose} label="Workspace">
	<div class="ws">
		<WorkspaceSwitcher mobile card />
		{#if wsPrefix}
		{#if open && itemHistorySetting.enabled && workspaceStore.current}
			<WorkspaceRecents mobile workspace={workspaceStore.current} onselect={navigate} />
		{/if}
		<!-- Navigate -->
		<div class="ws-label">Navigate</div>
		<div class="ws-grid">
			{#each navDestinations as dest (dest.key)}
				<button
					class="tile"
					class:active={activeKey === dest.key}
					type="button"
					onclick={() => navigate(dest.href)}
				>
					<span class="tile-icon" aria-hidden="true">{dest.icon}</span>
					<span class="tile-label">{dest.label}</span>
				</button>
			{/each}
		</div>

		<!-- Collections -->
		{#if collectionsStatus !== 'ready'}
			<div class="ws-label">Collections</div>
			{#if collectionsStatus === 'loading'}
				<p class="ws-status" role="status">Loading collections…</p>
			{:else}
				<p class="ws-status" role="alert">Couldn't load collections.</p>
				<div class="coll-row">
					<button class="coll" type="button" onclick={retryCollections}>Retry</button>
				</div>
			{/if}
		{:else if regularCollections.length || agentCollections.length}
			<div class="ws-label">Collections</div>
			<div class="ws-collections">
				{#each regularCollections as coll (coll.id)}
					{@const singular = singularCollectionName(coll.name)}
					<div class="coll-row">
						<button
							class="coll"
							class:active={activeKey === `collection:${coll.slug}`}
							type="button"
							onclick={() => navigate(`${wsPrefix}/${coll.slug}`)}
						>
							<span class="coll-icon" aria-hidden="true">{coll.icon}</span>
							<span class="coll-name">{coll.name}</span>
							{#if coll.item_count != null && coll.item_count > 0 && coll.active_item_count != null}
								<span class="coll-count">{coll.active_item_count}</span>
							{/if}
						</button>
						{#if oncapture && workspaceStore.current && workspaceStore.canEditCollection(coll.id)}
							{@const currentWorkspaceSlug = workspaceStore.current.slug}
							<button
								class="coll-add"
								type="button"
								title="New {singular}"
								aria-label="New {singular}"
								onclick={() => oncapture(currentWorkspaceSlug, coll.slug)}
							>+</button>
						{/if}
					</div>
				{/each}
				{#each agentCollections as coll (coll.id)}
					<div class="coll-row">
						<button
							class="coll"
							class:active={activeKey === `collection:${coll.slug}`}
							type="button"
							onclick={() => navigate(`${wsPrefix}/${coll.slug}`)}
						>
							<span class="coll-icon" aria-hidden="true">{coll.icon}</span>
							<span class="coll-name">{coll.name}</span>
							{#if coll.item_count != null}
								<span class="coll-count">{coll.item_count}</span>
							{/if}
						</button>
					</div>
				{/each}
			</div>
		{/if}
		{/if}
	</div>
</DockedSheet>

<style>
	.ws {
		display: flex;
		flex-direction: column;
		padding: 0 var(--space-4);
	}

	.ws-label {
		padding: var(--space-4) var(--space-1) var(--space-2);
		font-size: 0.7em;
		font-weight: 700;
		text-transform: uppercase;
		letter-spacing: 0.05em;
		color: var(--text-muted);
	}

	/* Navigate tile grid */
	.ws-grid {
		display: grid;
		grid-template-columns: repeat(3, 1fr);
		gap: var(--space-2);
	}
	.tile {
		display: flex;
		flex-direction: column;
		align-items: center;
		justify-content: center;
		gap: var(--space-1);
		padding: var(--space-3) var(--space-1);
		background: var(--bg-primary);
		border: 1px solid var(--border);
		border-radius: var(--radius-md, 6px);
		cursor: pointer;
		color: var(--text-secondary);
	}
	.tile:hover {
		background: var(--bg-hover);
	}
	.tile.active {
		border-color: var(--accent-blue);
		color: var(--text-primary);
		background: color-mix(in srgb, var(--accent-blue) 12%, var(--bg-primary));
	}
	.tile-icon {
		font-size: 1.3em;
		line-height: 1;
	}
	.tile-label {
		font-size: 0.78em;
		font-weight: 500;
	}

	/* Collections */
	.ws-status {
		margin: 0;
		padding: var(--space-2) var(--space-3);
		font-size: 0.95em;
		color: var(--text-muted);
	}
	.ws-collections {
		display: flex;
		flex-direction: column;
		gap: 2px;
	}
	.coll-row {
		display: flex;
		align-items: center;
		gap: var(--space-1);
		min-width: 0;
	}
	.coll {
		flex: 1;
		min-width: 0;
		display: flex;
		align-items: center;
		gap: var(--space-3);
		min-height: 44px;
		padding: var(--space-2) var(--space-3);
		background: none;
		border: none;
		border-radius: var(--radius-sm);
		cursor: pointer;
		text-align: left;
		color: var(--text-secondary);
		font-size: 0.95em;
	}
	.coll:hover {
		background: var(--bg-hover);
	}
	.coll.active {
		background: var(--bg-hover);
		color: var(--text-primary);
		font-weight: 600;
	}
	.coll-icon {
		font-size: 1.05em;
		width: 1.4em;
		text-align: center;
		flex-shrink: 0;
	}
	.coll-name {
		flex: 1;
		min-width: 0;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.coll-count {
		flex-shrink: 0;
		font-size: 0.8em;
		color: var(--text-muted);
		background: var(--bg-tertiary);
		padding: 1px 6px;
		border-radius: 10px;
		min-width: 1.5em;
		text-align: center;
	}
	.coll.active .coll-count {
		background: color-mix(in srgb, var(--accent-blue) 15%, transparent);
		color: var(--accent-blue);
	}
	.coll-add {
		flex-shrink: 0;
		min-width: 44px;
		min-height: 44px;
		display: flex;
		align-items: center;
		justify-content: center;
		background: none;
		border: none;
		border-radius: var(--radius-sm);
		cursor: pointer;
		color: var(--text-muted);
		font-size: 1.2em;
		line-height: 1;
		padding: 0;
	}
	.coll-add:hover,
	.coll-add:active {
		background: var(--bg-hover);
		color: var(--text-primary);
	}
</style>
