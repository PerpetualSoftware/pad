<script lang="ts">
	import { onDestroy } from 'svelte';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import { uiStore } from '#lib/stores/ui.svelte.ts';
	import { chatStore } from '#lib/stores/chat.svelte.ts';
	import { chatSetting } from '#lib/stores/chatSetting.svelte.ts';
	import { chatSurface } from '#lib/stores/chatSurface.svelte.ts';
	import { avatarColor, avatarInitial } from '#lib/utils/avatar.ts';
	import { portal } from '#lib/utils/portalAction.ts';
	import UnreadBadge from '#lib/components/chat/UnreadBadge.svelte';
	import { phoneNav } from './phoneNav.svelte';
	import AccountSheet from './AccountSheet.svelte';
	import { padApp } from '#lib/stores/padApp.svelte.ts';
	import { themeStore } from '#lib/stores/theme.svelte.ts';
	const name = $derived(authStore.user?.name || authStore.user?.email || '');
	// The Chat row is inside the menu, so its count shows here too. Chat off: no count anywhere.
	const unread = $derived(chatSetting.enabled ? chatStore.unreadTotal : 0);
	const unreadId = $props.id();
	const shown = $derived(uiStore.isMobile && authStore.authenticated);
	// In the phone app, this button is what lets the app drop its own bar.
	$effect(() => padApp.theme(themeStore.chosen));
	$effect(() => { if (shown) return padApp.headerShown(); });
	function toggle() {
		const run = () => {
			uiStore.closeSearch();
			phoneNav.sheet = phoneNav.sheet === 'account' ? null : 'account';
		};
		if (!chatSurface.closeThen(run)) run();
	}
	onDestroy(() => { if (phoneNav.sheet === 'account') phoneNav.sheet = null; });
</script>

{#if shown}
	<!-- data-account-button: ChatHost returns focus here when Chat closes and its opener is gone. -->
	<button class="account-avatar" data-account-button style:background={avatarColor(name)} aria-label="Account" aria-describedby={unread > 0 ? unreadId : undefined} aria-haspopup="dialog" aria-expanded={phoneNav.sheet === 'account'} onclick={toggle}>
		{avatarInitial(name)}
		{#if unread > 0}
			<span class="unread" aria-hidden="true"><UnreadBadge count={unread} /></span>
			<span class="sr-only" id={unreadId}>{unread} unread chat {unread === 1 ? 'message' : 'messages'}</span>
		{/if}
	</button>
	<!-- The trigger's header becomes inert under the sheet; the sheet must stay live. -->
	<div use:portal>
		<AccountSheet open={phoneNav.sheet === 'account'} onclose={() => phoneNav.sheet = null} />
	</div>
{/if}
<style>
	.account-avatar { position: relative; display: flex; align-items: center; justify-content: center; flex-shrink: 0; width: 32px; height: 32px; border: 0; border-radius: 50%; color: var(--text-on-accent); font-weight: 700; cursor: pointer; }

	/* On the corner, out of flow: it moves nothing, and a long count grows over the picture.
	   The offsets stay inside the room every header leaves around the picture. A child of
	   the button, so a tap on it is a tap on the button. */
	.unread { position: absolute; top: -5px; right: -4px; display: flex; font-size: 1rem; }
	/* Smaller than the badge in a row, so it leaves your initial readable. */
	.unread :global(.unread-badge) { min-width: 16px; padding: 0 4px; line-height: 16px; }

	/* Touch: a 44x44 area around the same look. */
	@media (pointer: coarse) {
		.account-avatar::after {
			content: '';
			position: absolute;
			left: 50%;
			top: 50%;
			width: 44px;
			height: 44px;
			transform: translate(-50%, -50%);
		}
	}
</style>
