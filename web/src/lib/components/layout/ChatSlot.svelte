<!--
	ChatSlot — the Chat slot shared by the phone bottom bars (TASK-4315 PR 4):
	BottomNav inside a workspace and GlobalBottomBar outside one. A button, not a
	link: it opens the Chat sheet (a dialog above the bar) through chatSurface, lit
	while that sheet is open, and carries the unread badge. Like the bar's other
	slots it is a toggle: a tap with the sheet open closes it (BUG-4386); the sheet
	has its own Back from a thread to the list.
-->
<script lang="ts">
	import UnreadBadge from '$lib/components/chat/UnreadBadge.svelte';
	import { chatStore } from '$lib/stores/chat.svelte';
	import { chatSetting } from '$lib/stores/chatSetting.svelte';
	import { chatSurface } from '$lib/stores/chatSurface.svelte';

	// `onopen` runs first when opening: the bar closes its own sheets so only one surface is up.
	let { onopen }: { onopen?: () => void } = $props();

	// A user who turned Chat off sees no count anywhere (TASK-4315).
	let unread = $derived(chatSetting.enabled ? chatStore.unreadTotal : 0);
</script>

<button
	class="bn-item"
	class:active={chatSurface.isOpen}
	type="button"
	data-chat-slot
	aria-haspopup="dialog"
	aria-expanded={chatSurface.isOpen}
	aria-label={unread > 0 ? `Chat, ${unread} unread` : 'Chat'}
	onclick={() => {
		if (chatSurface.isOpen) {
			chatSurface.close();
			return;
		}
		onopen?.();
		void chatSurface.open('/messages');
	}}
>
	<span class="bn-icon bn-chat-icon" aria-hidden="true">
		<svg width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
			<path d="M8.2 19.6A8.5 8.5 0 1 0 4.4 15.8L3.5 20.5Z" />
		</svg>
		<span class="bn-badge"><UnreadBadge count={unread} /></span>
	</span>
	<span class="bn-label" aria-hidden="true">Chat</span>
</button>

<style>
	.bn-item {
		flex: 1;
		display: flex;
		flex-direction: column;
		align-items: center;
		justify-content: center;
		gap: 3px;
		background: none;
		border: none;
		cursor: pointer;
		padding: 0;
		color: var(--text-muted);
		font-family: var(--font-ui);
		min-width: 0;
	}
	.bn-item.active {
		color: var(--accent-primary);
	}
	.bn-icon {
		width: 24px;
		height: 24px;
		display: flex;
		align-items: center;
		justify-content: center;
		flex-shrink: 0;
		line-height: 1;
	}
	.bn-icon svg {
		display: block;
		flex-shrink: 0;
	}
	/* The icon anchors the unread badge (TASK-4186). */
	.bn-chat-icon {
		position: relative;
	}
	.bn-badge {
		position: absolute;
		top: -6px;
		left: 55%;
		font-size: 1rem;
		pointer-events: none;
	}
	.bn-label {
		font-size: clamp(11px, calc(10px * var(--text-scale, 1)), 12.5px);
		font-weight: 500;
		line-height: 1.2;
		max-width: 100%;
		overflow: hidden;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
</style>
