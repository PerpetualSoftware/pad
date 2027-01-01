<script lang="ts">
	import type { SaveStatus } from '#lib/items/saveTracker.svelte.ts';
	import type { CollabConnectionState } from '#lib/collab/wsProvider.svelte.ts';

	/**
	 * TASK-2221 (C38): the item's save and sync state, in the sticky header so
	 * it stays visible once the meta line has scrolled away, plus a polite
	 * live region that tells a screen reader about the changes that matter.
	 *
	 * The chip shows only what needs attention or confirms a write: Saving…,
	 * Not saved, ✓ Saved, Reconnecting…, Offline. The steady states (synced,
	 * idle) and the first connect show nothing. Announced: Saved, Markdown not
	 * saved, Reconnecting, Offline, and Back online after either of those. Saving is not announced (it fires on
	 * every debounced keystroke burst).
	 *
	 * `bodyUnsaved` says a raw Markdown save failed and its text is still
	 * pending. `saveStatus` reports the newest write, so while it is true
	 * another write's "Saved" is neither shown nor announced. Retry stays
	 * rendered for as long, also while saving, so it keeps keyboard focus. The
	 * chip's label is short so a phone header shows it whole.
	 */
	let {
		saveStatus,
		collabState,
		bodyUnsaved = false,
		onRetryBody,
	}: {
		saveStatus: SaveStatus;
		collabState: CollabConnectionState | null;
		bodyUnsaved?: boolean;
		onRetryBody?: () => void;
	} = $props();

	const chip = $derived.by((): { kind: string; label: string } | null => {
		if (collabState === 'offline') return { kind: 'offline', label: 'Offline' };
		if (collabState === 'reconnecting') return { kind: 'reconnecting', label: 'Reconnecting…' };
		if (saveStatus === 'saving') return { kind: 'saving', label: 'Saving…' };
		if (bodyUnsaved) return { kind: 'unsaved', label: 'Not saved' };
		if (saveStatus === 'saved') return { kind: 'saved', label: '✓ Saved' };
		return null;
	});

	let message = $state('');
	// A repeated message (two saves in a row) must still be a CHANGE to the
	// region, or a screen reader stays silent; alternate a trailing NBSP.
	let flip = false;
	function announce(text: string) {
		flip = !flip;
		message = flip ? text : `${text} `;
	}

	let prevSave: SaveStatus = 'idle';
	let prevCollab: CollabConnectionState | null = null;
	let prevUnsaved = false;
	let wasDisconnected = false;
	$effect(() => {
		const s = saveStatus;
		const c = collabState;
		const u = bodyUnsaved;
		if (u) {
			if (!prevUnsaved) announce('Markdown not saved.');
		} else if (s === 'saved' && prevSave !== 'saved') announce('Saved');
		if (c !== prevCollab) {
			if (c === 'offline') {
				wasDisconnected = true;
				announce('Offline. Your edits are kept in this tab until the connection returns.');
			} else if (c === 'reconnecting') {
				wasDisconnected = true;
				announce('Connection lost. Reconnecting.');
			} else if (c === 'synced' && wasDisconnected) {
				wasDisconnected = false;
				announce('Back online. Changes are syncing.');
			}
		}
		prevSave = s;
		prevCollab = c;
		prevUnsaved = u;
	});

	function retry() {
		if (saveStatus === 'saving') return;
		onRetryBody?.();
	}
</script>

<span class="save-sync" class:has-retry={bodyUnsaved}>
	{#if chip}
		<span class="save-sync-chip save-sync-{chip.kind}" aria-hidden="true">{chip.label}</span>
	{/if}
	{#if bodyUnsaved}
		<button
			type="button"
			class="save-sync-retry"
			aria-label="Retry saving Markdown"
			aria-disabled={saveStatus === 'saving'}
			onclick={retry}>Retry</button
		>
	{/if}
	<span class="sr-only" role="status" aria-live="polite" aria-atomic="true">{message}</span>
</span>

<style>
	/* It may shrink and truncate, never the controls beside it: in a narrow
	   pane header the expand / pop-out / close buttons keep their size. */
	.save-sync {
		display: inline-flex;
		align-items: center;
		min-width: 0;
		flex-shrink: 1;
		margin-left: auto;
	}
	/* The chip's column gives way first, down to a stub; the button's never does. */
	.save-sync.has-retry {
		display: inline-grid;
		grid-template-columns: minmax(32px, max-content) max-content;
		gap: var(--space-1);
		min-width: min-content;
	}
	.save-sync-chip {
		font-size: 0.75em;
		padding: 1px 8px;
		border-radius: 999px;
		white-space: nowrap;
		overflow: hidden;
		text-overflow: ellipsis;
		min-width: 0;
		color: var(--text-muted);
		background: var(--bg-tertiary);
	}
	.save-sync-saved {
		color: var(--accent-green);
	}
	.save-sync-reconnecting {
		color: var(--accent-amber);
	}
	.save-sync-offline,
	.save-sync-unsaved {
		color: var(--accent-red);
	}
	.save-sync-retry {
		font: inherit;
		font-size: 0.75em;
		padding: 1px 8px;
		border: none;
		border-radius: 999px;
		white-space: nowrap;
		color: var(--text-primary);
		background: var(--bg-tertiary);
		cursor: pointer;
	}
	.save-sync-retry:hover {
		background: var(--bg-hover);
	}
	.save-sync-retry:focus-visible {
		outline: 2px solid var(--accent-primary-soft);
		outline-offset: 1px;
	}
	.save-sync-retry[aria-disabled='true'] {
		color: var(--text-muted);
		cursor: default;
	}
	/* 44x44 by an invisible extender, like the header buttons beside it. */
	@media (pointer: coarse) {
		.save-sync-retry {
			position: relative;
			min-width: 44px;
		}
		.save-sync-retry::after {
			content: '';
			position: absolute;
			left: 0;
			right: 0;
			top: 50%;
			height: 44px;
			transform: translateY(-50%);
		}
	}
</style>
