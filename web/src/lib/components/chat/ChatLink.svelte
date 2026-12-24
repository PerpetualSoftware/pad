<script lang="ts">
	import type { Snippet } from 'svelte';
	import UnreadBadge from '#lib/components/chat/UnreadBadge.svelte';
	import { chatStore } from '#lib/stores/chat.svelte.ts';
	import { chatSetting } from '#lib/stores/chatSetting.svelte.ts';
	import { chatSurface } from '#lib/stores/chatSurface.svelte.ts';

	// The entry to /messages (TASK-4044 PR 2a-ii, 3c). Two placements share it:
	// the phone account sheet and the TopBar user menu's mobile rows; each passes
	// the class of its siblings. A parent's scoped styles do not reach into this
	// element, so the parent styles it with :global(.<class>), and the lead/trail
	// snippets carry the parent's own scope for its icon and chevron. Not the
	// Sidebar footer row: it overflows on desktop (TASK-4044, comment 89264cdd,
	// posted 04:36:46Z). With the user's Chat setting off it renders nothing
	// (TASK-4315): one gate for both placements.
	// `onclick` may return a promise (the caller closing its own sheet): a plain click
	// opens Chat once it settles.
	let {
		class: className = '',
		role,
		onclick,
		lead,
		trail
	}: {
		class?: string;
		role?: 'menuitem';
		onclick?: () => void | Promise<void>;
		lead?: Snippet;
		trail?: Snippet;
	} = $props();

	let count = $derived(chatStore.unreadTotal);
</script>

{#if chatSetting.enabled}
<!-- Capture, so the listener is on the link itself. A plain onclick is delegated, and in the
     portaled account sheet it would run after SvelteKit had already followed the href. -->
<a
	href="/messages"
	class={className}
	{role}
	onclickcapture={(e) => {
		const ready = onclick?.();
		chatSurface.handleLinkClick(e, '/messages', ready);
	}}
	aria-label={count > 0 ? `Chat, ${count} unread` : 'Chat'}
>
	{@render lead?.()}
	<span class="chat-label">Chat</span>
	<UnreadBadge {count} />
	{@render trail?.()}
</a>
{/if}

<style>
	.chat-label {
		flex: 1;
		min-width: 0;
	}
</style>
