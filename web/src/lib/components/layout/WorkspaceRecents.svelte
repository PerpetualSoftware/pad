<script lang="ts">
	import { untrack } from 'svelte';
	import MenuItem from '#lib/components/common/MenuItem.svelte';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import { itemHistory, recentItemPath } from '#lib/stores/itemHistory.svelte.ts';
	import { recentItems, type RecentItem } from '#lib/stores/recentItems.svelte.ts';

	let { workspace, mobile = false, onselect }: {
		workspace: { slug: string; owner_username?: string };
		mobile?: boolean;
		onselect: (href: string) => void;
	} = $props();

	let rows = $state.raw<RecentItem[]>([]);
	$effect(() => {
		const { slug, owner_username } = workspace;
		const limit = mobile ? 5 : 8;
		authStore.identityEpoch;
		let active = true;
		untrack(() => {
			const snapshot = () => itemHistory.workspaceRecents(slug, owner_username ?? '', limit);
			rows = snapshot();
			void recentItems.refresh().then((updated) => {
				if (active && updated) rows = snapshot();
			});
		});
		return () => { active = false; };
	});
</script>

{#if mobile && rows.length}
	<div class="ws-label">Recent</div>
{/if}
{#each rows as row (row.item_id)}
	{#if mobile}
		<button class="recent" type="button" onclick={() => onselect(recentItemPath(row))}>
			<span class="ref">{row.ref}</span>
			<span class="title">{row.title}</span>
		</button>
	{:else}
		<MenuItem title={row.title} onclick={() => onselect(recentItemPath(row))}>
			<span class="ref">{row.ref}</span> {row.title}
		</MenuItem>
	{/if}
{:else}
	{#if !mobile}<div class="empty">No recent items</div>{/if}
{/each}

<style>
	.ws-label {
		padding: var(--space-4) var(--space-1) var(--space-2);
		font-size: 0.7em;
		font-weight: 700;
		text-transform: uppercase;
		letter-spacing: 0.05em;
		color: var(--text-muted);
	}
	.recent {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		min-height: 44px;
		padding: var(--space-2) var(--space-3);
		border: none;
		border-radius: var(--radius-sm);
		background: none;
		color: var(--text-secondary);
		font: inherit;
		font-size: 0.95em;
		text-align: left;
		cursor: pointer;
	}
	.recent:hover { background: var(--bg-hover); }
	.title { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
	.ref { color: var(--text-muted); font-size: 0.9em; flex: none; }
	.empty { color: var(--text-muted); font-size: calc(13px * var(--text-scale, 1)); padding: var(--space-3) var(--space-2); }
</style>
