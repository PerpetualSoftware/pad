<script lang="ts">
	import { page } from '$app/state';
	import type { WorkspaceMembership } from '#lib/types/index.ts';
	import { supportClock, supportName, supportTime, timeLeft } from '#lib/supportAccess.svelte.ts';
	import StopSupportAccess from './StopSupportAccess.svelte';

	let { slug, username, membership }: {
		slug: string; username: string; membership: WorkspaceMembership | null;
	} = $props();
	const settingsPath = $derived('/' + username + '/' + slug + '/settings');
	const view = $derived(membership?.support_view);
	const expires = $derived(view?.expires_at ?? (membership?.role === 'owner' ? membership.support_access?.expires_at : undefined));
	const clock = supportClock(() => expires ? [expires] : []);
	let stopped = $state('');
</script>

{#if expires && Date.parse(expires) > clock.now && stopped !== expires}
	<div role="status">
		{#if view}
			<span>Support view, read only. Ends {supportTime(expires, clock.now)}, in {timeLeft(expires, clock.now)}. Each visit is recorded and shown to the workspace's owners.</span>
		{:else}
			<span>{supportName()} can view this workspace until {supportTime(expires, clock.now)}.</span>
			<!-- Settings tabs update the browser hash directly. On that page,
			     let the browser follow the fragment even if the router still has it. -->
			<a href="{settingsPath}#support-access" rel={page.url.pathname === settingsPath ? 'external' : undefined}>Support access settings</a>
			{#key expires}
				<StopSupportAccess {slug} {expires} onstopped={() => stopped = expires ?? ''} />
			{/key}
		{/if}
	</div>
{/if}

<style>
	div {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: var(--space-2) var(--space-3);
		padding: var(--space-2) var(--space-4);
		background: color-mix(in srgb, var(--accent-blue) 8%, var(--bg-secondary));
		border: 1px solid color-mix(in srgb, var(--accent-blue) 40%, var(--border));
		border-radius: var(--radius);
		color: var(--text-primary);
		font-size: 0.85em;
	}
	span { flex: 1 1 18rem; }
	a { color: var(--accent-blue); }
	@media (min-width: 769px) {
		div { margin-top: var(--space-2); }
	}
</style>
