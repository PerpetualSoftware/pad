<script lang="ts">
	import { onDestroy } from 'svelte';
	import { api } from '#lib/api/client.ts';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import { workspaceStore } from '#lib/stores/workspace.svelte.ts';
	import Button from './common/Button.svelte';

	let { slug, expires, onstopped }: { slug: string; expires: string; onstopped: () => void } = $props();
	let stopping = $state(false);
	let failed = $state(false);
	let mounted = true;
	onDestroy(() => { mounted = false; });

	async function stop() {
		const same = authStore.identityFence();
		const ws = slug;
		const end = expires;
		const current = () => mounted && same() && slug === ws && expires === end;
		stopping = true;
		failed = false;
		try {
			await api.workspaces.supportAccess.stop(ws);
		} catch {
			if (current()) {
				failed = true;
				stopping = false;
			}
			return;
		}
		if (!current()) return;
		onstopped();
		workspaceStore.setSupportExpiry(ws, undefined);
		void workspaceStore.refreshCurrentMembership();
	}
</script>

<Button size="sm" touch onclick={stop} disabled={stopping}>{stopping ? 'Stopping…' : 'Stop now'}</Button>
{#if failed}
	<span role="alert">Couldn’t stop support access. Try again.</span>
{/if}

<style>
	span { color: var(--accent-red); }
</style>
