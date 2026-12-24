<script lang="ts">
	import { onDestroy, untrack } from 'svelte';
	import { SvelteSet } from 'svelte/reactivity';
	import { api } from '#lib/api/client.ts';
	import { isolateText } from '#lib/attachments/display.ts';
	import { loadFailure } from '#lib/api/loadFailure.ts';
	import { reloadFailedOnRecovery } from '#lib/services/connectivity.svelte.ts';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import { confirmDialog } from '#lib/stores/confirmDialog.svelte.ts';
	import { workspaceStore } from '#lib/stores/workspace.svelte.ts';
	import { supportClock, supportName, supportTime, timeLeft } from '#lib/supportAccess.svelte.ts';
	import type { SupportAccessDuration, SupportAccessGrant, SupportAccessWorkspaceResponse } from '#lib/types/index.ts';
	import Button from '../common/Button.svelte';
	import ContentError from '../common/ContentError.svelte';
	import SegmentedControl from '../common/SegmentedControl.svelte';
	import StopSupportAccess from '../StopSupportAccess.svelte';

	let { slug, name, targeted = false }: { slug: string; name: string; targeted?: boolean } = $props();
	const lengths: { value: SupportAccessDuration; label: string }[] = [
		{ value: '1h', label: '1 hour' }, { value: '24h', label: '24 hours' },
		{ value: '3d', label: '3 days' }, { value: '7d', label: '7 days' }
	];
	let duration = $state<SupportAccessDuration>('24h');
	let note = $state('');
	const count = $derived(Array.from(note).length);
	let data = $state.raw<SupportAccessWorkspaceResponse>();
	let error = $state<unknown>();
	let giving = $state(false);
	let failed = $state(false);
	let section: HTMLElement;
	const ready = $derived(!!data || !!error);
	$effect(() => {
		if (!targeted || !ready) return;
		section.focus({ preventScroll: true });
		section.scrollIntoView?.({ block: 'start' });
	});

	let seq = 0;
	let mounted = true;
	onDestroy(() => { mounted = false; });

	function fence() {
		const same = authStore.identityFence();
		const ws = slug;
		return () => mounted && same() && slug === ws;
	}

	async function load() {
		const current = fence();
		const request = ++seq;
		error = undefined;
		try {
			const result = await api.workspaces.supportAccess.get(slug);
			if (!current() || request !== seq) return;
			data = result;
		} catch (e) {
			if (current() && request === seq) error = e;
		}
	}

	onDestroy(reloadFailedOnRecovery({
		key: () => slug,
		loading: () => !data && !error,
		failed: () => !!error && loadFailure('', error).retryable,
		load
	}));

	// Other tabs and other owners change the window through the access stream.
	const membershipExpiry = $derived(workspaceStore.currentMembership?.support_access?.expires_at);
	$effect(() => {
		const expires = membershipExpiry;
		untrack(() => {
			if (!data || data.open?.expires_at !== expires) void load();
		});
	});

	function stopped() {
		data = undefined;
		// Clearing a published window triggers the effect above. If the grant
		// arrived ahead of membership, fetch its history here instead.
		if (!membershipExpiry) void load();
	}

	const clock = supportClock(() => data?.open ? [data.open.expires_at] : []);
	const expired = $derived(data?.open && Date.parse(data.open.expires_at) <= clock.now ? data.open : null);
	const expanded = new SvelteSet<string>();
	const history = $derived(expired ? [expired, ...(data?.history ?? [])] : data?.history ?? []);

	async function give() {
		const current = fence();
		const length = lengths.find(option => option.value === duration)!.label;
		const input = { duration, note: note.trim() };
		giving = true;
		failed = false;
		try {
			const ok = await confirmDialog.request({
				title: 'Give support access?',
				message: supportName() + ' will have view-only access to everything in “' + isolateText(name) +
					'”, including restricted collections, for ' + length + '. You can stop access at any time.',
				confirmLabel: 'Give support access'
			});
			if (!ok || !current()) return;
			const grant = await api.workspaces.supportAccess.create(slug, input);
			if (!current()) return;
			seq++;
			data = { open: grant, history };
			note = '';
			duration = '24h';
			workspaceStore.setSupportExpiry(slug, grant.expires_at);
			void workspaceStore.refreshCurrentMembership();
		} catch (e) {
			if (!current()) return;
			if ((e as { code?: string })?.code === 'support_access_open') {
				await load();
				if (current()) void workspaceStore.refreshCurrentMembership();
			} else failed = true;
		} finally {
			if (current()) giving = false;
		}
	}
</script>

{#snippet activity(grant: SupportAccessGrant)}
	{#if grant.note}<p>Note:</p><p class="note" dir="auto">{grant.note}</p>{/if}
	{#if grant.uses.length}
		<p>Similar visits within an hour are grouped together.</p>
		<ul>
			{#each grant.uses as use}
				<li>
					<bdi>{use.admin_name || 'a deleted account'}</bdi>
					{#if use.kind === 'item'}opened {use.item_ref || 'an item'}
					{:else if use.kind === 'attachment'}opened an attachment
					{:else if use.kind === 'search'}searched
					{:else}viewed lists{/if}
					<span>{supportTime(use.at, clock.now, true)}</span>
				</li>
			{/each}
		</ul>
		{#if grant.use_count > grant.uses.length}
			<p>Showing the newest {grant.uses.length} of {grant.use_count}</p>
		{/if}
	{:else}
		<p>No visits recorded.</p>
	{/if}
{/snippet}

<section bind:this={section} id="support-access" aria-labelledby="support-heading" tabindex="-1">
	<h2 id="support-heading">Support access</h2>
	{#if error}
		{@const failure = loadFailure('support access', error)}
		<ContentError showIcon={false} title={failure.title} detail={failure.detail} onRetry={failure.retryable ? load : undefined} />
	{:else if !data}
		<p>Loading support access…</p>
	{:else}
		{#if data.open && !expired}
			{@const grant = data.open}
			<strong>{supportName()} can view this workspace until {supportTime(grant.expires_at, clock.now)}.</strong>
			<p>{timeLeft(grant.expires_at, clock.now)} left. Given by <bdi>{grant.granted_by_name || 'a deleted account'}</bdi>.</p>
			{#key grant.id}
				<StopSupportAccess {slug} expires={grant.expires_at} onstopped={stopped} />
			{/key}
			{@render activity(grant)}
		{:else}
			<p>{authStore.cloudMode
				? 'Nobody at Pad can open this workspace in Pad unless they are a member, it is shared with them, or you give access here.'
				: supportName() + " can't open this workspace in Pad unless they are members, it is shared with them, or you give access here."}
				Access is view-only, covers everything in the workspace, including restricted collections, and ends on its own.</p>
			<p>You can stop access at any time. Each visit is recorded here for workspace owners.</p>
			<div class="length">
				<SegmentedControl options={lengths} value={duration} label="Access length" fill onchange={value => duration = value} />
			</div>
			<label for="support-note">What do you need help with? <span>(optional)</span></label>
			<textarea id="support-note" rows="3" value={note} disabled={giving}
				oninput={event => {
					const field = event.currentTarget;
					note = field.value = Array.from(field.value).slice(0, 500).join('');
				}}></textarea>
			{#if count >= 450}<span role="status">{count} / 500</span>{/if}
			{#if failed}<p role="alert">Couldn’t give support access. Try again.</p>{/if}
			<Button variant="primary" touch disabled={giving} onclick={give}>Give support access</Button>
		{/if}
		<h3>History</h3>
		{#each history as grant (grant.id)}
			<details ontoggle={event => {
				if (event.currentTarget.open) expanded.add(grant.id);
				else expanded.delete(grant.id);
			}}>
				<summary>
					Given by <bdi>{grant.granted_by_name || 'a deleted account'}</bdi> {supportTime(grant.created_at, clock.now)},
					{#if grant.end_reason === 'revoked'}stopped by <bdi>{grant.ended_by_name || 'a deleted account'}</bdi>
					{:else}expired{/if}
					{supportTime(grant.end_reason === 'revoked' && grant.ended_at ? grant.ended_at : grant.expires_at, clock.now)}
				</summary>
				{#if expanded.has(grant.id)}{@render activity(grant)}{/if}
			</details>
		{:else}
			<p>{data.open ? 'No past grants.' : 'Nobody has been given access.'}</p>
		{/each}
	{/if}
</section>

<style>
	section {
		display: flex;
		flex-direction: column;
		align-items: flex-start;
		gap: var(--space-3);
		margin-top: var(--space-6);
		padding-block: var(--space-5);
		border-top: 1px solid var(--border);
		font-size: 0.9rem;
		line-height: 1.5;
		overflow-wrap: anywhere;
	}
	/* Focused only to move the reader here from a link; it is not a control. */
	section:focus { outline: none; }
	h2, h3, p, ul { margin: 0; }
	h2 { font-size: 1.1rem; }
	h3 { font-size: 1rem; margin-top: var(--space-3); }
	p, span { color: var(--text-secondary); }
	[role="alert"] { color: var(--accent-red); }
	.length { max-width: 100%; }
	.length :global(.seg) { flex-wrap: wrap; }
	textarea {
		width: 100%;
		box-sizing: border-box;
		resize: vertical;
		padding: var(--space-3);
		font: inherit;
		color: var(--text-primary);
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
	}
	.note { white-space: pre-wrap; color: var(--text-primary); }
	details { width: 100%; border-top: 1px solid var(--border); }
	summary { cursor: pointer; padding-block: var(--space-2); }
	ul { padding-inline-start: var(--space-5); }
</style>
