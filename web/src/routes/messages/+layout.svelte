<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { onMount } from 'svelte';
	import ChatOff from '#lib/components/chat/ChatOff.svelte';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import { loginHref } from '#lib/auth/redirect.ts';
	import { chatSetting } from '#lib/stores/chatSetting.svelte.ts';
	import { viewport } from '#lib/stores/breakpoint.svelte.ts';
	import { useViewportFit } from '#lib/chat/viewportOwner.svelte.ts';

	let { children } = $props();
	let ready = $state(false);
	// A thread owns its scroll container, so it gets a viewport-height column
	// (dvh follows the phone's browser chrome) instead of a growing document.
	let isThread = $derived(page.route?.id === '/messages/[n]');

	// The root layout owns <main> on both phone and desktop. Standalone phone
	// threads still size themselves to the viewport instead of the desktop shell.
	let standalone = $derived(viewport.isMobile);

	// Phone and in-shell threads own their fit above the soft keyboard.
	const fit = useViewportFit();
	let fitted = $derived(isThread && chatSetting.enabled ? fit.box : null);
	let mainEl = $state<HTMLDivElement>();
	let shellEdges = $state<{ left: number; right: number } | null>(null);
	let shellFit = $derived(fitted !== null && !standalone);

	// Keep the shell's horizontal bounds while the in-shell thread is fitted: measured
	// when the keyboard opens and again on a window resize (a rotation), not on the
	// visual viewport's own resizes.
	$effect(() => {
		const parent = mainEl?.parentElement;
		if (!shellFit || !parent) return;
		const measure = () => {
			const rect = parent.getBoundingClientRect();
			shellEdges = { left: rect.left, right: window.innerWidth - rect.right };
		};
		measure();
		window.addEventListener('resize', measure);
		return () => {
			window.removeEventListener('resize', measure);
			shellEdges = null;
		};
	});

	// A sign-out, or a swap to a signed-out identity, while /messages is open sends
	// the visitor to a bare /login, because the next person to sign in may be someone
	// else (TASK-4044 2b-ii, row J). Read-only on authStore.
	onMount(() =>
		authStore.onIdentityChange(() => {
			if (!authStore.authenticated) goto('/login', { replaceState: true });
		})
	);

	// The root layout gives a phone /messages no app shell, so signed-out visitors
	// are sent to /login here, as the console layout does. A guest is not redirected:
	// the API is owner-scoped and the page leaks nothing.
	onMount(async () => {
		try {
			const session = await authStore.ensureLoaded();
			if (!session?.authenticated) {
				goto(loginHref(page.url), { replaceState: true });
				return;
			}
		} catch {
			// Without a session the page would say Chat is off, so go to login.
			goto(loginHref(page.url), { replaceState: true });
			return;
		}
		ready = true;
	});
</script>

{#if ready}
	<div
		bind:this={mainEl}
		class="messages-main"
		class:standalone
		class:thread={isThread && chatSetting.enabled}
		style:position={fitted ? 'fixed' : undefined}
		style:top={fitted ? `${fitted.top}px` : undefined}
		style:left={fitted ? (standalone ? '0' : shellEdges && `${shellEdges.left}px`) : undefined}
		style:right={fitted ? (standalone ? '0' : shellEdges && `${shellEdges.right}px`) : undefined}
		style:height={fitted ? `${fitted.height}px` : undefined}
	>
		<!-- Off is a display preference (TASK-4315): the URL still answers, and says why. -->
		{#if chatSetting.enabled}
			{@render children()}
		{:else}
			<ChatOff />
		{/if}
	</div>
{/if}

<style>
	.messages-main {
		/* A reading measure (TASK-4515). */
		max-width: 760px;
		margin: 0 auto;
		padding: var(--space-8) var(--space-6);
		min-height: 100vh;
		background: var(--bg-primary);
	}

	/* Standalone, it starts at the top of the screen, under the clock in the phone app. */
	.messages-main.standalone:not(.thread) {
		padding-top: calc(var(--space-8) + var(--safe-top));
	}

	/* Under the shell the page scrolls inside the shell's own main. */
	.messages-main:not(.standalone) {
		min-height: 100%;
	}

	.messages-main.thread {
		display: flex;
		flex-direction: column;
		height: 100%;
		min-height: 0;
		box-sizing: border-box;
		padding: var(--space-4) var(--space-6) calc(var(--space-4) + env(safe-area-inset-bottom));
	}

	/* A standalone phone thread is edge to edge: its header, scroller and composer pad themselves. */
	.messages-main.thread.standalone {
		padding: var(--safe-top) 0 env(safe-area-inset-bottom);
	}

	/* The bar below (GlobalBottomBar) reserves space in the root main-content
	   while it is shown; with the keyboard up the bar is gone. */
	.messages-main.thread.standalone {
		height: 100dvh;
	}
	:global(body.has-bottom-nav) .messages-main.thread.standalone {
		height: calc(100dvh - var(--bottom-nav-height) - env(safe-area-inset-bottom, 0px));
	}

	@media (max-width: 640px) {
		.messages-main {
			padding: var(--space-6) var(--space-4);
		}
		.messages-main.standalone:not(.thread) {
			padding-top: calc(var(--space-6) + var(--safe-top));
		}
	}
</style>
