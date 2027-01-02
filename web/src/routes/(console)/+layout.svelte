<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import { loginHref } from '#lib/auth/redirect.ts';
	import { onMount } from 'svelte';
	import { viewport } from '#lib/stores/breakpoint.svelte.ts';
	import { ITEM_IN_PARAM, parseItemIn } from '#lib/components/home/homePane.ts';
	let { children } = $props();
	let ready = $state(false);
	onMount(async () => {
		if (!viewport.isMobile) { ready = true; return; }
		try {
			const session = await authStore.ensureLoaded();
			if (!session?.authenticated) {
				goto(loginHref(page.url), { replaceState: true });
				return;
			}
		} catch {
			// A failed check is not a sign-out: show the page; an API 401 redirects through the client.
		}
		ready = true;
	});
	const wide = $derived(page.url.pathname === '/' || page.url.pathname === '/agenda' || page.url.pathname.startsWith('/agenda/'));
	const panePaths = ['/', '/needs', '/agenda'];
	const split = $derived(panePaths.includes(page.url.pathname) && !!page.url.searchParams.get('item') && !!parseItemIn(page.url.searchParams.get(ITEM_IN_PARAM)));
</script>
{#if ready}
	<div class="console-layout" class:desktop={!viewport.isMobile}>
		<div class="console-main" class:wide class:split>{@render children()}</div>
	</div>
{/if}
<style>
	/* Phone: fill the viewport below the in-flow You bar (border-box, so its border is inside
	   its min-height), and give back the bottom-bar reserve that pads <main>, so a short page
	   fills the screen without scrolling. */
	.console-layout { min-height: calc(100dvh - var(--topbar-height) - var(--safe-top)); background: var(--bg-primary); }
	:global(body.has-bottom-nav) .console-layout:not(.desktop) { min-height: calc(100dvh - var(--topbar-height) - var(--safe-top) - var(--bottom-nav-height) - env(safe-area-inset-bottom, 0px)); }
	.console-layout.desktop { min-height: 0; }
	.console-main { max-width: 960px; margin: 0 auto; padding: var(--space-8) var(--space-6); }
	.console-main.wide { max-width: 1240px; }
	.console-main.split { max-width: none; }

	/* Keep the docked pane in view as the content column scrolls. */
	.console-main :global(.console-row) { display: flex; align-items: flex-start; }
	.console-main :global(.console-row > .console-column) { flex: 1 1 0; min-width: 0; }
	@media (min-width: 769px) {
		/* A wide pane or an expanded sidebar can leave less than a row of
		   controls. Scroll only that column so the divider stays reachable. */
		.console-main.split :global(.console-column) { container: console-column / inline-size; }
		@container console-column (width < 400px) {
			.console-main :global(.console-content) { overflow-x: auto; }
			.console-main :global(.console-content > :not(dialog)) { min-width: 400px; }
		}
		.console-main :global(.console-row > .pane-divider) { margin-left: var(--space-4); }
		.console-main :global(.console-row > .item-pane-frame > .item-pane),
		.console-main :global(.console-row > .pane-divider) {
			position: sticky;
			top: 0;
			align-self: flex-start;
			height: calc(100dvh - var(--topbar-height));
		}
	}
	@media (max-width: 768px) { .console-main { padding: var(--space-5) var(--space-3); } }
</style>
