<script lang="ts">
	import BottomSheet from '#lib/components/common/BottomSheet.svelte';
	import { viewport } from '#lib/stores/breakpoint.svelte.ts';
	import { clickOutside } from '#lib/utils/clickOutside.ts';
	import { escapeLayer } from '#lib/a11y/escapeLayer.ts';

	interface Props {
		onSelect: (emoji: string) => void;
	}

	const EMOJIS = ['👍', '👎', '❤️', '🎉', '🚀', '👀', '💯', '🤔', '✅', '❌', '🔥', '💡'];

	let { onSelect }: Props = $props();

	let open = $state(false);
	let pickerEl: HTMLDivElement | undefined = $state();
	let triggerEl: HTMLButtonElement | undefined = $state();

	// Mobile viewport swaps the absolute-positioned popover for a BottomSheet
	// that never clips off-screen at the edge of narrow comment cards. Uses the
	// shared breakpoint store (TASK-2028).

	function toggle() {
		open = !open;
	}

	function closeToTrigger() {
		open = false;
		triggerEl?.focus();
	}

	function select(emoji: string) {
		open = false;
		onSelect(emoji);
	}

	// Outside dismissal is `clickOutside` on the root, which dismisses only on a press that STARTS outside (BUG-3231): a drag begun inside and released outside is not an outside click.
	// On mobile the BottomSheet owns dismissal, so it is off there.
</script>

{#snippet emojiGrid()}
	<div class="emoji-grid">
		{#each EMOJIS as emoji (emoji)}
			<button
				class="emoji-btn"
				type="button"
				onclick={() => select(emoji)}
			>
				{emoji}
			</button>
		{/each}
	</div>
{/snippet}

<div
	class="reaction-picker"
	bind:this={pickerEl}
	use:clickOutside={{ enabled: open && !viewport.isMobile, onOutside: () => (open = false) }}
>
	<button bind:this={triggerEl} class="trigger" type="button" onclick={toggle} title="Add reaction" aria-label="Add reaction">
		<svg width="16" height="16" viewBox="0 0 16 16" fill="none" aria-hidden="true">
			<circle cx="8" cy="8" r="7" stroke="currentColor" stroke-width="1.5" />
			<circle cx="5.5" cy="6.5" r="1" fill="currentColor" />
			<circle cx="10.5" cy="6.5" r="1" fill="currentColor" />
			<path d="M5 10c.5 1.5 2 2.5 3 2.5s2.5-1 3-2.5" stroke="currentColor" stroke-width="1.2" stroke-linecap="round" />
		</svg>
		<span class="plus">+</span>
	</button>

	{#if viewport.isMobile && open}
		<!--
			Gate the mobile sheet on `open` so the component (and its global
			`<svelte:window onkeydown>` listener inside BottomSheet) isn't
			mounted for every closed picker on comment-heavy timelines.
		-->
		<BottomSheet {open} onclose={() => (open = false)} title="React">
			<div class="sheet-body">
				{@render emojiGrid()}
			</div>
		</BottomSheet>
	{:else if open}
		<div class="popover" use:escapeLayer={{ close: closeToTrigger }}>
			{@render emojiGrid()}
		</div>
	{/if}
</div>

<style>
	.reaction-picker {
		position: relative;
		display: inline-block;
	}

	.trigger {
		display: flex;
		align-items: center;
		gap: 2px;
		padding: var(--space-1);
		border: 1px solid var(--border);
		border-radius: var(--radius-sm);
		background: var(--bg-secondary);
		color: var(--text-muted);
		cursor: pointer;
		line-height: 1;
	}

	.trigger:hover {
		color: var(--text-primary);
		border-color: var(--accent-blue);
	}

	.plus {
		font-size: 0.75em;
		font-weight: 600;
	}

	.popover {
		position: absolute;
		bottom: 100%;
		left: 0;
		margin-bottom: var(--space-1);
		background: var(--bg-secondary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		padding: var(--space-2);
		box-shadow: 0 4px 12px rgba(0, 0, 0, 0.15);
		z-index: 50;
	}

	.emoji-grid {
		display: grid;
		grid-template-columns: repeat(4, 1fr);
		gap: var(--space-1);
	}

	.emoji-btn {
		width: 36px;
		height: 36px;
		display: flex;
		align-items: center;
		justify-content: center;
		border: none;
		background: none;
		border-radius: var(--radius-sm);
		cursor: pointer;
		font-size: 1.2em;
		line-height: 1;
		padding: 0;
	}

	.emoji-btn:hover {
		background: var(--bg-tertiary);
	}

	/* In the mobile sheet, let the grid breathe full-width and enlarge
	   tap targets a bit since we have the real estate. */
	.sheet-body {
		padding: var(--space-2) var(--space-4) var(--space-4);
	}

	.sheet-body .emoji-grid {
		grid-template-columns: repeat(6, 1fr);
		gap: var(--space-2);
	}

	.sheet-body .emoji-btn {
		width: 100%;
		height: 48px;
		font-size: 1.5em;
	}

	/* Touch: a 44x44 area through an extender. The margin reserves its height,
	   so it never covers a reaction on the line above. */
	@media (pointer: coarse) {
		.reaction-picker {
			margin-block: 9px;
		}
		.trigger {
			position: relative;
			justify-content: center;
			min-width: 44px;
		}
		.trigger::after {
			content: '';
			position: absolute;
			left: 50%;
			top: 50%;
			width: max(100%, 44px);
			height: 44px;
			transform: translate(-50%, -50%);
		}
		.emoji-btn {
			width: 44px;
			height: 44px;
		}
		/* Six 44px choices fit a 320px sheet only with the small gap. */
		.sheet-body .emoji-grid {
			gap: var(--space-1);
		}
	}
</style>
