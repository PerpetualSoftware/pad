<script lang="ts">
	import { onDestroy, untrack } from 'svelte';
	import { onWorkspaceWrite } from '#lib/api/workspaceWrites.ts';
	import Chip from '#lib/components/common/Chip.svelte';
	import PageHeader from '#lib/components/common/PageHeader.svelte';
	import { createBackPlace, pageScroller } from '#lib/scroll/backPlace.svelte.ts';
	import { createScrollRestoration } from '#lib/scroll/restore.svelte.ts';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import { recentItemPath } from '#lib/stores/itemHistory.svelte.ts';
	import { localIndex } from '#lib/stores/localIndex.svelte.ts';
	import { recentItems, type RecentItem } from '#lib/stores/recentItems.svelte.ts';
	import { recentVisit, type OpenItem } from '#lib/stores/recentVisit.svelte.ts';
	import { workspaceStore } from '#lib/stores/workspace.svelte.ts';
	import { parseFields, type Item } from '#lib/types/index.ts';
	import { readRecentPlace, type RecentPlace } from './recentPlace';

	// Recent (TASK-5323): the items this person viewed last, in every workspace.
	// The phone's bottom bar opens it. The rows are the recentItems store's; the
	// page keeps only their order, set once per visit and once more by the answer
	// to the refresh a visit asks for. Back keeps the order that was left.

	let order = $state.raw<string[]>([]);
	let asking = $state(false);
	// Plain: no effect or template reads them.
	let returned = false;
	let visits = 0;

	const scroll = createScrollRestoration({ ready: () => place.arrived, scrollTarget: pageScroller });
	const place = createBackPlace<RecentPlace>({
		id: 'recent-place',
		capture: () => ({ ids: order, top: scroll.snapshot.capture() }),
		read: readRecentPlace,
		restore: (to) => {
			returned = true;
			order = to.ids;
			scroll.snapshot.restore(to.top);
		},
		forget: () => {
			returned = false;
			order = [];
			scroll.snapshot.restore(0);
		}
	});

	// A visit starts on arrival, on a tap on the Recent slot while here, and for a new user.
	$effect(() => {
		void authStore.userId;
		void recentVisit.taps;
		if (place.arrived) untrack(visit);
	});

	function visit() {
		const mine = ++visits;
		const back = returned;
		returned = false;
		const open = recentVisit.take();
		const newest = () => recentItems.items.filter((row) => !open.some((item) => names(item, row))).map((row) => row.item_id);
		// First, since it also reads what other tabs have stored.
		const asked = recentItems.refresh(true);
		asking = true;
		if (!back) {
			order = newest();
			scroll.snapshot.restore(0);
			pageScroller().scrollTo({ top: 0 });
		}
		new Set(recentItems.items.map((row) => row.ws)).forEach(catchUp);
		void asked.then((updated) => {
			if (mine !== visits) return;
			if (updated && !back) order = newest();
			asking = false;
		});
	}

	function names({ ws, key }: OpenItem, row: RecentItem): boolean {
		if (row.ws !== ws) return false;
		return row.item_id === key || row.ref.toLowerCase() === key.toLowerCase() || localIndex.findByIdOrSlug(ws, key)?.id === row.item_id;
	}

	// A workspace loaded in this tab holds the live title and status, but nothing
	// updates it once its pages are left. Read its changes on arrival, and again
	// when a save that was still running then has landed.
	function catchUp(ws: string) {
		if (localIndex.bootstrapStateFor(ws) === 'ready') void localIndex.reconcile(ws).catch(() => {});
	}
	onDestroy(onWorkspaceWrite(catchUp));

	const rows = $derived.by(() => {
		const stored = new Map(recentItems.items.map((row) => [row.item_id, row]));
		return order.flatMap((id) => {
			const row = stored.get(id);
			if (!row?.owner_username || !row.ws || !row.collection_slug) return [];
			const live = localIndex.findByIdOrSlug(row.ws, id);
			if (live?.deleted_at) return [];
			const status: unknown = live ? parseFields(live as Item)?.status : row.status;
			return [{
				id,
				href: recentItemPath(row),
				ref: row.ref,
				title: live?.title ?? row.title,
				workspace: row.ws_name || workspaceStore.workspaces.find((ws) => ws.slug === row.ws)?.name || row.ws,
				status: typeof status === 'string' ? status : ''
			}];
		});
	});
</script>

<svelte:head><title>Recent · Pad</title></svelte:head>

{#if place.arrived}
	<PageHeader title="Recent" />
	{#if rows.length}
		<ul>
			{#each rows as row (row.id)}
				<li>
					<a href={row.href}>
						<span class="title">{row.title}</span>
						<span class="meta">
							{#if row.ref}<span class="ref">{row.ref}</span>{/if}
							<span class="workspace">{row.workspace}</span>
							{#if row.status}<Chip size="sm">{row.status}</Chip>{/if}
						</span>
					</a>
				</li>
			{/each}
		</ul>
	{:else if asking}
		<p class="note" role="status">Loading…</p>
	{:else}
		<p class="note">Items you open will show up here, from every workspace.</p>
	{/if}
{/if}

<style>
	ul {
		margin: 0;
		padding: 0;
		list-style: none;
		border: 1px solid var(--border);
		border-radius: var(--radius-lg);
		background: var(--bg-secondary);
		overflow: hidden;
	}
	li + li {
		border-top: 1px solid var(--border);
	}
	a {
		display: flex;
		flex-direction: column;
		justify-content: center;
		gap: var(--space-1);
		min-height: 44px;
		padding: var(--space-3) var(--space-4);
		color: var(--text-primary);
		text-decoration: none;
		overflow-wrap: anywhere;
	}
	a:hover {
		background: var(--bg-hover);
	}
	a:focus-visible {
		outline: 2px solid var(--accent-blue);
		outline-offset: -2px;
	}
	.title {
		display: -webkit-box;
		-webkit-box-orient: vertical;
		-webkit-line-clamp: 2;
		line-clamp: 2;
		overflow: hidden;
		font-weight: 600;
	}
	.meta {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-1) var(--space-2);
		color: var(--text-secondary);
		font-size: 0.85em;
	}
	.ref {
		white-space: nowrap;
	}
	.note {
		margin: 0;
		color: var(--text-muted);
	}
</style>
