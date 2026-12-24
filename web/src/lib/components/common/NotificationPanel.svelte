<script lang="ts">
	import { prefersReducedMotion } from 'svelte/motion';
	import { fly, fade } from 'svelte/transition';
	import { toastStore } from '#lib/stores/toast.svelte.ts';
	import type { HistoryEntry } from '#lib/stores/toast.svelte.ts';
	import EmptyState from '#lib/components/common/EmptyState.svelte';
	import { createFocusReturn } from '#lib/a11y/focusReturn.ts';
	import { coveredPage } from '#lib/stores/coveredPage.svelte.ts';
	import { tick } from 'svelte';
	import { paneFocusables, nextTrapTarget } from '#lib/collections/paneFocus.ts';
	import { isBlockedByModal } from '#lib/a11y/viewerBackdrop.ts';

	let { visible, onclose }: { visible: boolean; onclose: () => void } = $props();

	function formatRelativeTime(timestamp: number): string {
		const seconds = Math.floor((Date.now() - timestamp) / 1000);
		if (seconds < 5) return 'just now';
		if (seconds < 60) return `${seconds}s ago`;
		const minutes = Math.floor(seconds / 60);
		if (minutes < 60) return `${minutes}m ago`;
		const hours = Math.floor(minutes / 60);
		if (hours < 24) return `${hours}h ago`;
		const days = Math.floor(hours / 24);
		return `${days}d ago`;
	}

	function dotColor(type: HistoryEntry['type']): string {
		switch (type) {
			case 'success': return 'var(--accent-green)';
			case 'error': return 'var(--accent-red)';
			case 'info': return 'var(--status-blue)';
		}
	}

	function handleClearAll() {
		toastStore.clearHistory();
	}

	$effect(() => {
		if (visible) {
			toastStore.markAllRead();
		}
	});

	// TASK-2235: the panel is modal (its backdrop covers the page), so it takes
	// focus on open, returns it on close, keeps Tab inside and closes on
	// Escape, the way BottomSheet does. `panelEl` is $state so the effect
	// re-runs once `{#if visible}` mounts it; the effect writes no $state.
	const uid = $props.id();
	const headingId = `notification-panel-heading-${uid}`;
	let panelEl = $state<HTMLElement>();
	const focusReturn = createFocusReturn();

	$effect(() => {
		const el = panelEl;
		if (visible && el) {
			focusReturn.save();
			if (!el.contains(document.activeElement)) el.focus({ preventScroll: true });
		} else if (!visible) {
			// After a tick (TASK-3520): the trigger may sit in a region this overlay
	// made inert, and focus() on an inert element silently does nothing.
			void tick().then(() => focusReturn.restore());
		}
	});
	$effect(() => () => void tick().then(() => focusReturn.restore()));

	// The page behind leaves the screen-reader tree while the panel is open
	// (TASK-3520); Tab is already trapped above.
	$effect(() => {
		if (!visible) return;
		return coveredPage.enter({ keepBottomNav: false });
	});

	function handleKeydown(e: KeyboardEvent) {
		if (!visible || !panelEl) return;
		// One physical press acts; a viewer or native modal in front owns the
		// key (the same arbitration BottomSheet and DockedSheet use).
		if (e.key === 'Escape' && e.repeat) return;
		if (isBlockedByModal(panelEl, e)) return;
		if (e.key === 'Escape') {
			e.preventDefault();
			onclose();
			return;
		}
		if (e.key === 'Tab') {
			const target = nextTrapTarget(paneFocusables(panelEl), document.activeElement, e.shiftKey, panelEl);
			if (target) {
				e.preventDefault();
				target.focus({ preventScroll: true });
			}
		}
	}
</script>

<svelte:window onkeydown={handleKeydown} />

{#if visible}
	<!-- svelte-ignore a11y_click_events_have_key_events -->
	<!-- svelte-ignore a11y_no_static_element_interactions -->
	<div class="panel-backdrop" transition:fade={{ duration: prefersReducedMotion.current ? 0 : 150 }} onclick={onclose}></div>

	<div
		bind:this={panelEl}
		class="panel"
		role="dialog"
		aria-modal="true"
		aria-labelledby={headingId}
		tabindex="-1"
		transition:fly={{ x: 320, duration: prefersReducedMotion.current ? 0 : 200 }}
	>
		<div class="panel-header">
			<h3 class="panel-title" id={headingId}>Notifications</h3>
			<button class="panel-close" onclick={onclose} aria-label="Close notifications">&times;</button>
		</div>

		<div class="panel-body">
			{#if toastStore.history.length === 0}
				<EmptyState icon="🔔" message="No notifications yet" />
			{:else}
				{#each toastStore.history as entry (entry.id)}
					{#if entry.link}
						<a href={entry.link} class="notification-row clickable" onclick={(e: MouseEvent) => { e.stopPropagation(); }}>
							<span class="notification-dot" style="background: {dotColor(entry.type)}"></span>
							<span class="notification-message">{entry.message}</span>
							<span class="notification-time">{formatRelativeTime(entry.timestamp)}</span>
						</a>
					{:else}
						<div class="notification-row">
							<span class="notification-dot" style="background: {dotColor(entry.type)}"></span>
							<span class="notification-message">{entry.message}</span>
							<span class="notification-time">{formatRelativeTime(entry.timestamp)}</span>
						</div>
					{/if}
				{/each}
			{/if}
		</div>

		{#if toastStore.history.length > 0}
			<div class="panel-footer">
				<button class="clear-btn" onclick={handleClearAll}>Clear all</button>
			</div>
		{/if}
	</div>
{/if}

<style>
	.panel-backdrop {
		position: fixed;
		inset: 0;
		background: rgba(0, 0, 0, 0.3);
		z-index: 99;
	}

	.panel {
		position: fixed;
		right: 0;
		top: 0;
		width: 320px;
		height: 100vh;
		height: 100dvh;
		box-sizing: border-box;
		padding-top: var(--safe-top);
		background: var(--bg-secondary);
		border-left: 1px solid var(--border);
		z-index: 100;
		display: flex;
		flex-direction: column;
	}

	/* Focused programmatically on open (tabindex=-1) so a screen reader
	   announces the dialog; Tab then moves to its controls. */
	.panel:focus {
		outline: none;
	}

	.panel-header {
		display: flex;
		align-items: center;
		justify-content: space-between;
		padding: var(--space-4);
		border-bottom: 1px solid var(--border);
		flex-shrink: 0;
	}

	.panel-title {
		margin: 0;
		font-size: 0.95em;
		font-weight: 600;
		color: var(--text-primary);
	}

	.panel-close {
		background: none;
		border: none;
		color: var(--text-muted);
		font-size: 1.3em;
		cursor: pointer;
		padding: 0;
		width: 24px;
		height: 24px;
		display: flex;
		align-items: center;
		justify-content: center;
		border-radius: var(--radius-sm);
	}
	.panel-close:hover {
		background: var(--bg-hover);
		color: var(--text-primary);
	}

	.panel-body {
		flex: 1;
		overflow-y: auto;
		min-height: 0;
	}

	.notification-row {
		display: flex;
		align-items: flex-start;
		gap: var(--space-3);
		padding: var(--space-3) var(--space-4);
		border-bottom: 1px solid var(--border);
		width: 100%;
		text-align: left;
		background: none;
		border-top: none;
		border-left: none;
		border-right: none;
		font-family: inherit;
		font-size: inherit;
		color: inherit;
	}
	.notification-row:last-child {
		border-bottom: none;
	}
	.notification-row.clickable {
		cursor: pointer;
		transition: background 0.15s;
		text-decoration: none;
		color: inherit;
	}
	.notification-row.clickable:hover {
		background: var(--bg-hover);
		text-decoration: none;
	}

	.notification-dot {
		flex-shrink: 0;
		width: 8px;
		height: 8px;
		border-radius: 50%;
		margin-top: 5px;
	}

	.notification-message {
		flex: 1;
		font-size: 0.85em;
		color: var(--text-secondary);
		line-height: 1.4;
		min-width: 0;
		word-break: break-word;
	}

	.notification-time {
		flex-shrink: 0;
		font-size: 0.75em;
		color: var(--text-muted);
		white-space: nowrap;
		margin-top: 1px;
	}

	.panel-footer {
		flex-shrink: 0;
		border-top: 1px solid var(--border);
		padding: var(--space-3) var(--space-4);
	}

	.clear-btn {
		width: 100%;
		padding: var(--space-2);
		background: var(--bg-tertiary);
		border: none;
		border-radius: var(--radius);
		color: var(--text-muted);
		font-size: 0.82em;
		cursor: pointer;
	}
	.clear-btn:hover {
		background: var(--bg-hover);
		color: var(--text-secondary);
	}

	@media (max-width: 480px) {
		.panel {
			width: 100vw;
		}
	}
</style>
