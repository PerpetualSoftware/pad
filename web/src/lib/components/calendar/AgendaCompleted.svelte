<script lang="ts">
	import { untrack } from 'svelte';
	import type { AudienceView } from '#lib/calendar/audience.ts';
	import AgendaRow from './AgendaRow.svelte';
	import { entryKey, type AgendaAction } from '#lib/calendar/presentation.ts';
	import type { HomePaneTarget } from '#lib/components/home/homePane.ts';
	import type { AgendaEntry } from '#lib/types/index.ts';

	/** The line that ends a day's list: "N completed ›", folded until asked for. */
	let { audience = 'mine', isAgent = false, completed = [], partial = false, total, load, zone, now, compact = false, onaction, onopenitem }: {
		audience?: AudienceView;
		isAgent?: boolean;
		/** The day's completed entries. With none, nothing is drawn. */
		completed?: AgendaEntry[];
		/** `completed` may be missing some of the day, so the line shows no number. */
		partial?: boolean;
		/** The day's exact total, counted apart from its rows, which `load` reads when the line opens. Null: unknown, so nothing is drawn. */
		total?: number | null;
		load?: () => Promise<AgendaEntry[]>;
		zone: string; now?: Date; compact?: boolean;
		onaction: (entry: AgendaEntry, action: AgendaAction) => void;
		/** Desktop home: forwarded to the rows, so a title opens in the docked pane (TASK-4904). */
		onopenitem?: (target: HomePaneTarget) => void;
	} = $props();

	const uid = $props.id();
	let open = $state(false);
	let loaded = $state.raw<AgendaEntry[]>([]);
	let status = $state<'loading' | 'ready' | 'failed'>('loading');
	// Plain: the effect below reads and moves them.
	let ticket = 0;
	let loadedFor: number | null = null;
	const counted = $derived(total !== undefined);
	// A completed row is never an agent's (see classify), so the Agents view has none.
	const count = $derived(!counted ? completed.length : audience === 'agents' ? 0 : total ?? 0);
	const rows = $derived(counted ? loaded : completed);

	async function read() {
		if (!load) return;
		const mine = ++ticket;
		loadedFor = total ?? null;
		status = 'loading';
		try {
			const entries = await load();
			if (mine === ticket) { loaded = entries; status = 'ready'; }
		} catch {
			if (mine === ticket) { loaded = []; status = 'failed'; }
		}
	}
	function toggle() {
		open = !open;
		if (open) void read();
	}
	// The rows follow the total. With no total (another person, another day, a cut read) they are dropped.
	$effect(() => {
		const now = total;
		untrack(() => {
			if (!now) { ticket++; loadedFor = null; loaded = []; }
			else if (open && now !== loadedFor) void read();
		});
	});
</script>

{#if count}
	<li class="completed">
		<button type="button" class="line" aria-expanded={open} aria-controls={`${uid}-completed`} onclick={toggle}>
			{partial ? 'Completed' : `${count} completed`}
			<svg class:open width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M9 6l6 6-6 6" /></svg>
		</button>
		<ul id={`${uid}-completed`} hidden={!open}>
			{#if open}
				{#each rows as entry (entryKey(entry))}<AgendaRow {audience} {isAgent} {entry} {zone} {now} {compact} {onaction} {onopenitem} />{/each}
				{#if counted && status === 'failed'}
					<li class="note"><span role="alert">Could not load these. Try again.</span> <button type="button" onclick={read}>Retry</button></li>
				{:else if counted && status === 'loading' && !rows.length}
					<li class="note"><span role="status">Loading…</span></li>
				{:else if counted && status === 'ready' && count > rows.length}
					<li class="note">Showing the latest {rows.length}.</li>
				{/if}
			{/if}
		</ul>
	</li>
{/if}

<style>
	ul { list-style: none; margin: 0; padding: 0; }
	ul > :global(*) { border-top: 1px solid var(--border-subtle); }
	.line { display: flex; align-items: center; gap: var(--space-1); width: 100%; padding: 7px var(--space-4); border: 0; background: transparent; color: var(--text-muted); font: inherit; font-size: calc(12px * var(--text-scale, 1)); text-align: left; cursor: pointer; }
	.line:hover { background: var(--bg-hover); }
	button:focus-visible { outline: 2px solid var(--accent-primary); outline-offset: -2px; }
	svg { transition: transform 0.12s; }
	svg.open { transform: rotate(90deg); }
	@media (prefers-reduced-motion: reduce) { svg { transition: none; } }
	.note { padding: 7px var(--space-4); color: var(--text-muted); font-size: calc(12px * var(--text-scale, 1)); }
	.note button { padding: 0; border: 0; background: none; color: var(--accent-blue); font: inherit; cursor: pointer; }
	@media (pointer: coarse) { button { min-height: 44px; } }
</style>
