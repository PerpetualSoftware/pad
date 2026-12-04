<script lang="ts">
	import { browser } from '$app/env';
	import { page } from '$app/state';
	import { onDestroy, onMount } from 'svelte';
	import { authStore } from '$lib/stores/auth.svelte';
	import {
		APP_STORE_URL, androidIntentHref, appleItunesMetaContent, detectPlatform,
		dismissOpenInApp, isOpenInAppDismissed, openViaSchemeThenStore, schemeHref,
		type Platform,
	} from '$lib/openInApp';

	let platform = $state<Platform>('other');
	let dismissed = $state(true);
	let cancelOpen: (() => void) | undefined;

	const eligible = $derived(
		browser && page.route.id === '/[username]/[workspace]/[collection]/[slug]' && !authStore.nativeShell,
	);
	// page.url supplies the reactive pathname when navigating between items.
	const origin = browser ? window.location.origin : '';
	const pathname = $derived(page.url.pathname);
	const visible = $derived(eligible && !dismissed && (platform === 'android' || platform === 'ios-other'));

	onMount(() => {
		if (!browser) return;
		platform = detectPlatform(navigator.userAgent, navigator.maxTouchPoints);
		try {
			dismissed = isOpenInAppDismissed(window.localStorage, Date.now());
		} catch {
			dismissed = false;
		}
	});
	onDestroy(() => cancelOpen?.());

	function dismiss() {
		dismissed = true;
		if (!browser) return;
		try {
			dismissOpenInApp(window.localStorage, Date.now());
		} catch {
			// Accessing localStorage itself can throw in private browsing.
		}
	}

	function open() {
		if (!browser) return;
		cancelOpen?.();
		cancelOpen = openViaSchemeThenStore(window, document, schemeHref(origin, pathname), APP_STORE_URL, 1500);
	}
</script>

<svelte:head>
	{#if eligible}
		<meta name="apple-itunes-app" content={appleItunesMetaContent(origin, pathname)} />
	{/if}
</svelte:head>

{#if visible}
	<div class="banner">
		<span class="banner-text">Open this item in the Pad app</span>
		{#if platform === 'android'}
			<a class="banner-cta" href={androidIntentHref(origin, pathname)}>Open</a>
		{:else}
			<button class="banner-cta" type="button" onclick={open}>Open</button>
		{/if}
		<button class="dismiss-btn" type="button" aria-label="Dismiss" onclick={dismiss}>&#10005;</button>
	</div>
{/if}

<style>
	.banner {
		display: flex;
		align-items: center;
		gap: var(--space-1);
		width: 100%;
		min-width: 0;
		box-sizing: border-box;
		padding: var(--space-2) var(--space-3);
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		color: var(--text-secondary);
		font-size: 0.85em;
	}
	.banner-text {
		flex: 1;
		min-width: 0;
		white-space: nowrap;
		overflow: hidden;
		text-overflow: ellipsis;
	}
	.banner-cta, .dismiss-btn {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		flex-shrink: 0;
		min-width: 44px;
		min-height: 44px;
		padding: 0;
		border: none;
		border-radius: var(--radius);
		background: transparent;
		font: inherit;
		cursor: pointer;
	}
	.banner-cta {
		color: var(--accent-blue);
		font-weight: 600;
		text-decoration: none;
	}
	.dismiss-btn {
		color: var(--text-muted);
	}
	.banner-cta:hover, .dismiss-btn:hover {
		background: var(--bg-tertiary);
	}
	.dismiss-btn:hover {
		color: var(--text-primary);
	}
	.banner-cta:focus-visible, .dismiss-btn:focus-visible {
		outline: 2px solid var(--accent-blue);
		outline-offset: 2px;
	}
</style>
