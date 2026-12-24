<script lang="ts">
	import { getContext, type Snippet } from 'svelte';
	import { agendaUndoContext, hasUndoMenu, type AgendaUndo } from '#lib/calendar/undo.ts';
	import type { ToastAction } from '#lib/stores/toast.svelte.ts';
	import Button from '#lib/components/common/Button.svelte';
	import MenuItem from '#lib/components/common/MenuItem.svelte';
	import { ACKNOWLEDGE_HELP, canAcknowledge, canMove, canResolve, entryKey, todayIn, type AgendaAction } from '#lib/calendar/presentation.ts';
	import type { AgendaEntry } from '#lib/types/index.ts';
	import RowMenu from './RowMenu.svelte';

	let { entry, zone, pending = false, disabled = false, compact = false, extra, onaction }: {
		entry: AgendaEntry; zone: string; pending?: boolean; disabled?: boolean;
		/** Phone layout: Acknowledge leads the menu rather than taking a second button. */
		compact?: boolean;
		extra?: Snippet;
		onaction: (entry: AgendaEntry, state: AgendaAction) => void;
	} = $props();
	// A lapsed occurrence can still be recorded as done; nothing else applies to it.
	const lapsed = $derived(entry.state === 'lapsed');
	const resolvable = $derived(canResolve(entry) || lapsed);
	const done = $derived(lapsed ? 'Mark done' : 'Done');
	// Only a fired alert can be acknowledged; an acknowledged one shows its status instead.
	const ack = $derived(canAcknowledge(entry));
	const getUndo = getContext<AgendaUndo | undefined>(agendaUndoContext);
	const undoMenu = $derived(!!getUndo && hasUndoMenu(entry));
	let undo = $state<ToastAction>();
	let checkingUndo = $state(false);
	let menuRead = 0;
	async function opened() {
		const mine = ++menuRead;
		const requested = entry;
		undo = undefined;
		checkingUndo = false;
		if (!undoMenu || !getUndo) return;
		checkingUndo = true;
		const action = await getUndo(requested);
		if (mine === menuRead) {
			if (entryKey(entry) === entryKey(requested)) undo = action;
			checkingUndo = false;
		}
	}
</script>

<div class="actions">
	{#if resolvable}
		{#if ack && !compact}
			<Button size="sm" variant="ghost" aria-label={`Acknowledge ${entry.item_ref}`} title={ACKNOWLEDGE_HELP} disabled={pending || disabled} onclick={() => onaction(entry, 'ack')}>Acknowledge</Button>
		{/if}
		<Button size="sm" class="done" aria-label={`${done} ${entry.item_ref}`} disabled={pending || disabled} onclick={() => onaction(entry, 'done')}>
			{#if pending}<span class="spinner" aria-hidden="true"></span>{/if}{done}
		</Button>
	{/if}
	{@render extra?.()}
	{#if (resolvable && !lapsed) || undoMenu}
		<RowMenu onopen={opened} focusKey={resolvable ? undefined : undo?.label} label={`Actions ${entry.item_ref}`} title={entry.item_title} disabled={pending || disabled} data-agenda-actions={entry.item_ref} data-workspace={entry.workspace} data-owner={entry.owner_username}>
			{#snippet children(pick)}
				{#if resolvable}
					{#if ack && compact}<MenuItem title={ACKNOWLEDGE_HELP} disabled={pending || disabled} onclick={() => pick(() => onaction(entry, 'ack'))}>Acknowledge</MenuItem>{/if}
					<MenuItem disabled={pending || disabled} onclick={() => pick(() => onaction(entry, 'forecast'))}>{entry.forecast ? 'Forecast…' : 'Set forecast…'}</MenuItem>
					<MenuItem disabled={pending || disabled} onclick={() => pick(() => onaction(entry, 'skip'))}>Skip</MenuItem>
					<MenuItem disabled={pending || disabled} onclick={() => pick(() => onaction(entry, 'snooze'))}>Snooze…</MenuItem>
					{#if canMove(entry)}
						<MenuItem disabled={pending || disabled} onclick={() => pick(() => onaction(entry, 'move'))}>Move target…</MenuItem>
						{#if entry.day !== todayIn(zone)}<MenuItem disabled={pending || disabled} onclick={() => pick(() => onaction(entry, 'today'))}>Bring to today</MenuItem>{/if}
					{:else}
						<MenuItem disabled><span class="hard-note">Legacy hard deadlines cannot be moved.</span></MenuItem>
					{/if}
				{/if}
				{#if undo}
					<MenuItem disabled={pending || disabled} onclick={() => pick(undo!.onAction)}>{undo.label}</MenuItem>
				{:else if !resolvable}
					<MenuItem disabled>{checkingUndo ? 'Checking…' : 'Nothing to undo'}</MenuItem>
				{/if}
			{/snippet}
		</RowMenu>
	{/if}
	{#if pending}<span class="sr-only">Saving…</span>{/if}
</div>

<style>
	.actions { display: flex; align-items: center; gap: var(--space-1); flex: 0 0 auto; }
	.spinner { width: 10px; height: 10px; border: 2px solid var(--border-strong); border-top-color: var(--text-primary); border-radius: 50%; animation: spin 0.8s linear infinite; }
	.hard-note { white-space: normal; }
	@keyframes spin { to { transform: rotate(360deg); } }
	@media (prefers-reduced-motion: reduce) { .spinner { animation: none; } }
	@media (pointer: coarse) {
		.actions :global(.btn) { min-height: 44px; }
	}
</style>
