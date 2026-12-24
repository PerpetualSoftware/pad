<script lang="ts">
	import type { HomePaneTarget } from '#lib/components/home/homePane.ts';
	import type { AudienceView } from '#lib/calendar/audience.ts';
	import type { AgendaEntry } from '#lib/types/index.ts';
	import { dayLabel, entryCount } from '#lib/calendar/monthGrid.ts';
	import { daySummary, entryKey, type AgendaAction } from '#lib/calendar/presentation.ts';
	import { tick } from 'svelte';
	import DialogShell from '../common/DialogShell.svelte';
	import AgendaCompleted from './AgendaCompleted.svelte';
	import AgendaRow from './AgendaRow.svelte';
	let { audience = 'mine', isAgent = false, day, today, entries, completed = [], completedPartial = false, zone, now, mobile, incomplete, error = '', pending, saved, onclose, onaction, onopenitem }: {
		audience?: AudienceView;
		isAgent?: boolean;
		day: string | null; today: string;
		/** The day's commitment rows in display order: what needs attention first. */
		entries: AgendaEntry[];
		/** The day's completed entries, folded into one line under the rows and left out of the count. */
		completed?: AgendaEntry[];
		/** Some completed entries may not have loaded, so their line shows no number. */
		completedPartial?: boolean;
		zone: string; now?: Date; mobile: boolean; incomplete: boolean; error?: string;
		pending: Record<string, boolean>; saved: Record<string, boolean>;
		onopenitem?: (target: HomePaneTarget) => void;
		onclose: () => void; onaction: (entry: AgendaEntry, action: AgendaAction) => void;
	} = $props();
	const title = $derived(day ? `${dayLabel(day, true)}${day === today ? ', Today' : ''}` : '');
	const subject = $derived(entries.length ? [entryCount(entries.length), daySummary(entries)].filter(Boolean).join(' · ') : '');
	// Let the modal restore focus before the pane captures its return target.
	async function openFromDay(target: HomePaneTarget) {
		onclose();
		await tick();
		onopenitem?.(target);
	}
</script>

<DialogShell open={!!day} {mobile} {title} {subject} maxWidth="800px" {onclose}>
	{#if error}<p class="notice bad" role="alert">{error}</p>{/if}
	{#if incomplete}<p class="notice">Not fully loaded</p>{/if}
	{#if !incomplete && entries.length + completed.length === 0}<p class="none">No entries on this day.</p>{/if}
	{#if day && entries.length + completed.length}
		<ul>
			{#each entries as entry (entryKey(entry))}
				<AgendaRow {audience} {isAgent} {entry} {zone} {now} compact={mobile} pending={pending[entryKey(entry)]} saved={saved[entryKey(entry)]} {onaction} onopenitem={onopenitem && openFromDay} />
			{/each}
			<AgendaCompleted {audience} {isAgent} {completed} partial={completedPartial} {zone} {now} compact={mobile} {onaction} onopenitem={onopenitem && openFromDay} />
		</ul>
	{/if}
</DialogShell>

<style>
	p { margin: 0; font-size: calc(13px * var(--text-scale, 1)); }
	.none { color: var(--text-secondary); }
	/* The week's notice: amber for what did not load, red for what failed. */
	.notice { padding: 10px var(--space-4); border: 1px solid color-mix(in srgb, var(--accent-amber) 45%, transparent); border-radius: var(--radius); background: color-mix(in srgb, var(--accent-amber) 10%, transparent); }
	.notice.bad { border-color: color-mix(in srgb, var(--accent-red) 35%, transparent); background: color-mix(in srgb, var(--accent-red) 10%, transparent); }
	ul { list-style: none; margin: 0; padding: 0; overflow: hidden; border: 1px solid var(--card-border); border-radius: var(--radius-lg); background: var(--card-bg); }
	ul > :global(* + *) { border-top: 1px solid var(--border-subtle); }
</style>
