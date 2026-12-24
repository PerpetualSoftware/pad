<script lang="ts">
	import { page } from '$app/state';
	import { onDestroy, untrack } from 'svelte';
	import { api } from '#lib/api/client.ts';
	import { loadFailure } from '#lib/api/loadFailure.ts';
	import { reloadFailedOnRecovery } from '#lib/services/connectivity.svelte.ts';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import { localIndex } from '#lib/stores/localIndex.svelte.ts';
	import { supportClock, timeLeft } from '#lib/supportAccess.svelte.ts';
	import type { AdminOpenSupportGrant } from '#lib/types/index.ts';
	import Chip from '#lib/components/common/Chip.svelte';
	import EmptyState from '#lib/components/common/EmptyState.svelte';
	import ContentError from '#lib/components/common/ContentError.svelte';

	const ended = $derived(page.url.searchParams.get('ended'));
	let grants = $state<AdminOpenSupportGrant[]>();
	let error = $state<unknown>();
	let request = 0;
	// The latest read is in flight. Plain: only the recovery check below reads it.
	let loading = false;
	const clock = supportClock(() => grants?.map(g => g.expires_at) ?? []);
	const open = $derived(grants?.filter(g => Date.parse(g.expires_at) > clock.now));

	async function load() {
		const seq = ++request;
		const same = authStore.identityFence();
		error = undefined;
		loading = true;
		try {
			const result = await api.admin.listSupportAccess();
			if (same() && seq === request) grants = result.grants;
		} catch (e) {
			if (same() && seq === request) error = e;
		} finally {
			if (seq === request) loading = false;
		}
	}

	onDestroy(reloadFailedOnRecovery({
		key: () => String(authStore.identityEpoch),
		loading: () => loading,
		failed: () => !!error && loadFailure('', error).retryable,
		load
	}));

	$effect(() => {
		authStore.identityEpoch;
		grants = undefined;
		untrack(load);
		return () => { request++; };
	});
</script>

<svelte:window onfocus={load} />

{#if ended}
	<p role="status">Support access to <bdi>{ended}</bdi> has ended.</p>
{/if}
{#if error}
	{@const failure = loadFailure('support access', error)}
	<ContentError showIcon={false} title={failure.title} detail={failure.detail} onRetry={failure.retryable ? load : undefined} />
{:else if !open}
	<p>Loading support access…</p>
{:else if !open.length}
	<EmptyState title="No workspace has support access open."
		message="A workspace owner gives it in the workspace's settings, under Members." />
{:else}
	<ul>
		{#each open as grant (grant.id)}
			<li>
				<div>
					<strong><bdi>{grant.workspace_name}</bdi></strong>
					{#if grant.owner_username}<p>Owner <bdi>{grant.owner_username}</bdi></p>{/if}
					<p>Given by <bdi>{grant.granted_by_name || 'a deleted account'}</bdi></p>
				</div>
				<p class="note" dir="auto">{grant.note}</p>
				<Chip size="sm">{timeLeft(grant.expires_at, clock.now)} left</Chip>
				{#if grant.owner_username}
					<a href="/{encodeURIComponent(grant.owner_username)}/{encodeURIComponent(grant.workspace_slug)}"
						aria-label="Open {grant.workspace_name}"
						onclick={(event) => {
							if (!event.metaKey && !event.ctrlKey && !event.shiftKey && !event.altKey && event.button === 0) {
								localIndex.retrySupportView(grant.workspace_slug, authStore.userId);
							}
						}}>Open</a>
				{/if}
			</li>
		{/each}
	</ul>
{/if}

<style>
	ul { list-style: none; margin: 0; padding: 0; }
	li {
		display: grid;
		grid-template-columns: minmax(0, 1fr) minmax(0, 2fr) auto 4rem;
		align-items: center;
		gap: var(--space-4);
		padding: var(--space-4) 0;
		border-bottom: 1px solid var(--border);
		font-size: 0.875rem;
	}
	p, div { margin: 0; overflow-wrap: anywhere; }
	div p { color: var(--text-secondary); font-size: 0.85em; }
	.note { white-space: pre-wrap; }
	a { color: var(--accent-blue); font-weight: 600; }
	@media (max-width: 768px) {
		li { grid-template-columns: minmax(0, 1fr) auto; gap: var(--space-2); justify-items: start; }
		div, .note { grid-column: 1 / -1; }
		.note:empty { display: none; }
	}
</style>
