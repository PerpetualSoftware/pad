<script lang="ts">
	import { getContext } from 'svelte';
	import { agendaUndoContext, hasUndoMenu, type AgendaUndo } from '#lib/calendar/undo.ts';
	import type { AudienceView } from '#lib/calendar/audience.ts';
	import AudienceChip from './AudienceChip.svelte';
	import AgentOwner from './AgentOwner.svelte';
	import SnoozeLabel from './SnoozeLabel.svelte';
	import Chip from '#lib/components/common/Chip.svelte';
	import OccurrenceActions from './OccurrenceActions.svelte';
	import RolePill from './RolePill.svelte';
	import StateMark from './StateMark.svelte';
	import WorkspaceTile from './WorkspaceTile.svelte';
	import { OCCURRENCE_STATES, isOverdue, snoozeLabel, acknowledgedText, canMove, canResolve, isOpenState, deadlineTone, entryChips, entryHref, forecastSetter, forecastText, isAllDay, isDateOnly, localTime, roleDay, roleText, shortDay, shortRoleDate, todayIn, type AgendaAction } from '#lib/calendar/presentation.ts';
	import { shouldOpenInPane } from '#lib/components/collections/itemCardClick.ts';
	import { homePaneKey, type HomePaneTarget } from '#lib/components/home/homePane.ts';
	import type { AgendaEntry } from '#lib/types/index.ts';

	interface Props {
		audience?: AudienceView;
		isAgent?: boolean;
		entry: AgendaEntry;
		/** The zone dates are read in. Entries carry no zone of their own, so this is the viewer's. */
		zone: string;
		/** The moment pill tones are judged from. The page passes one shared clock. */
		now?: Date;
		pending?: boolean;
		saved?: boolean;
		/** Phone layout: the time and the pills move into the meta line. */
		compact?: boolean;
		/** The row may be dragged to another day, when its occurrence can move at all. */
		movable?: boolean;
		/** This row is the one being dragged. */
		dragging?: boolean;
		/** Lead with the day, for a list that is not grouped by day. */
		showDay?: boolean;
		/** A one-line row for a deadline or forecast that lands on another day than its target. */
		marker?: 'deadline' | 'forecast';
		onaction: (entry: AgendaEntry, action: AgendaAction) => void;
		ondragstart?: (entry: AgendaEntry, event: DragEvent) => void;
		ondragend?: () => void;
		/** Desktop home: a plain click on the title opens the item in the docked pane (TASK-4904). */
		onopenitem?: (target: HomePaneTarget) => void;
	}

	let { audience = 'mine', isAgent = false, entry, zone, now = new Date(Date.now()), pending = false, saved = false, compact = false, movable = false, dragging = false, showDay = false, marker, onaction, ondragstart, ondragend, onopenitem }: Props = $props();

	const snooze = $derived(snoozeLabel(entry, zone, now));
	const href = $derived(entryHref(entry));
	// The title links only when entryHref has an owner, workspace, collection and ref to build from.
	const paneKey = $derived(homePaneKey(entry.owner_username ?? '', entry.workspace ?? '', entry.item_ref));
	function openTitle(e: MouseEvent) {
		if (compact || !onopenitem || !shouldOpenInPane(e, true)) return;
		e.preventDefault();
		onopenitem({ owner: entry.owner_username ?? '', workspace: entry.workspace ?? '', collection: entry.collection, ref: entry.item_ref });
	}
	const schedule = $derived(entry.type === 'schedule');
	const live = $derived(schedule && (isOpenState(entry.state) || entry.state === 'scheduled'));
	const getUndo = getContext<AgendaUndo | undefined>(agendaUndoContext);
	const undoMenu = $derived(!!getUndo && hasUndoMenu(entry));
	const actionable = $derived(canResolve(entry) || (schedule && entry.state === 'lapsed'));
	const density = $derived(marker ? 'marker' : actionable || entry.type === 'date' || (schedule && entry.state === 'missed') ? 'full' : 'quiet');
	const deadline = $derived(live ? entry.roles?.deadline ?? null : null);
	const forecast = $derived(live ? entry.forecast : undefined);
	const deadlinePassed = $derived(!!deadline && deadlineTone(deadline, zone, now) === 'passed');
	// The mark already says outstanding or scheduled, and a passed-deadline pill already says overdue.
	const chips = $derived(entryChips(entry, now).filter(chip =>
		!(schedule && (chip.text === OCCURRENCE_STATES.outstanding.label || chip.text === OCCURRENCE_STATES.scheduled.label)) && !(deadlinePassed && chip.text === 'Overdue')));
	const draggable = $derived(movable && !marker && canMove(entry) && !pending && !saved);
	const clock = $derived(isAllDay(entry) ? 'All day' : localTime(entry.at, zone));
	const today = $derived(todayIn(zone, now));
	/** A role beside the time: the time alone on the row's own day, else its short date. */
	const beside = (value: string) => !isDateOnly(value) && roleDay(value, zone) === entry.day ? localTime(value, zone) : shortRoleDate(value, zone, now);
	const times = $derived([
		...(showDay ? [shortDay(entry.day, today)] : []), clock,
		...(schedule && entry.roles?.earliest ? [`from ${beside(entry.roles.earliest)}`] : []),
		...(schedule && entry.roles?.occupied_until ? [`until ${beside(entry.roles.occupied_until)}`] : [])
	]);
	const acknowledged = $derived(schedule && entry.state === 'acknowledged' ? acknowledgedText(entry.acknowledged_at, entry.acknowledged_by, zone, now) : '');
	const deadlineTitle = $derived(deadline ? `Deadline ${roleText(deadline, zone)}${entry.roles?.deadline_behavior === 'stays_owed' ? ' · Still owed' : entry.roles?.deadline_behavior === 'lapses' ? ' · Lapses' : ''}` : '');
</script>

{#snippet title()}
	{#if href}<a {href} data-pane-key={paneKey} onclick={openTitle}>{entry.item_title}</a>{:else}<span class="untitled">{entry.item_title}</span>{/if}
{/snippet}
{#snippet pills()}
	<AudienceChip {entry} view={audience} {isAgent} />
	{#if deadline}<RolePill kind="deadline" value={deadline} behavior={entry.roles?.deadline_behavior} {zone} {now} title={deadlineTitle} />{/if}
	{#if forecast}<RolePill kind="forecast" value={forecast.value} deadline={entry.roles?.deadline} {zone} {now} title={forecastText(forecast, zone)} />{/if}
	<span class="chips">{#each chips as chip, index (index)}<Chip size="sm" color={chip.color}>{chip.text}</Chip>{/each}</span>
{/snippet}

<li class="agenda-row" class:compact class:dragging class:closed={schedule && !live} class:done={schedule && entry.state === 'done'} class:outlined={marker === 'forecast'}
	data-ref={entry.item_ref} data-density={density} data-role={marker} {draggable}
	ondragstart={event => ondragstart?.(entry, event)} ondragend={ondragend}>
	{#if marker}
		<span class="flag" aria-hidden="true">
			<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
				{#if marker === 'deadline'}<path d="M5 21V4h11l-2 4 2 4H5" />{:else}<path d="M4 9c3-3 5 3 8 0s5 3 8 0" /><path d="M4 15c3-3 5 3 8 0s5 3 8 0" />{/if}
			</svg>
		</span>
		<div class="body">
			<div class="title">
				<span class="kind">{marker === 'deadline' ? 'Deadline' : 'Forecast'}</span>{@render title()}
				<span class="inline-meta">{entry.workspace_name} · {entry.item_ref}<AgentOwner {entry} />{#if marker === 'forecast' && entry.forecast}{' '}· set by {forecastSetter(entry.forecast)}{/if}</span>
				<AudienceChip {entry} view={audience} {isAgent} />
				<SnoozeLabel label={snooze} />
			</div>
		</div>
	{:else}
		{#if !compact}<div class="time">{#each times as line, index (index)}{#if index === 0}{line}{:else}<small>{line}</small>{/if}{/each}</div>{/if}
		<span class="mark">
			{#if schedule}<StateMark state={entry.state} overdue={isOverdue(entry, now) || deadlinePassed} />
			{:else if entry.type === 'date'}<StateMark overdue={!!entry.overdue} label={entryChips(entry)[0]?.text || 'Date'} />{/if}
		</span>
		<div class="body">
			<div class="title">
				{@render title()}
				{#if density === 'quiet' && !compact}<span class="inline-meta">{entry.workspace_name} · {entry.item_ref}<AgentOwner {entry} /></span>{/if}
			</div>
			{#if density === 'full' || compact}
				<div class="meta">
					{#if compact}<span class="ptime">{times.join(' ')}</span>{/if}
					{#if entry.workspace_name}<WorkspaceTile name={entry.workspace_name} />{/if}
					<span class="ref">{entry.item_ref}</span>
					<AgentOwner {entry} />
					<SnoozeLabel label={snooze} />
					{#if acknowledged}<span class="ack">{#if !compact}<span aria-hidden="true">·</span>{/if}<span>{acknowledged}</span></span>{/if}
					{#if compact}{@render pills()}{/if}
				</div>
			{/if}
			{#if entry.moves_summary}<p class="moves">{entry.moves_summary}</p>{/if}
		</div>
		<div class="row-end">
			{#if !compact}<div class="row-pills">{@render pills()}</div>{/if}
			<div class="trail">
				{#if draggable && !compact}
					<span class="grip" title="Drag to another day" aria-hidden="true">
						<svg width="14" height="14" viewBox="0 0 24 24" fill="currentColor"><circle cx="9" cy="6" r="1.6" /><circle cx="15" cy="6" r="1.6" /><circle cx="9" cy="12" r="1.6" /><circle cx="15" cy="12" r="1.6" /><circle cx="9" cy="18" r="1.6" /><circle cx="15" cy="18" r="1.6" /></svg>
					</span>
				{/if}
				{#if actionable || undoMenu}<OccurrenceActions {entry} {zone} {pending} {compact} disabled={saved} {onaction} />{/if}
			</div>
		</div>
	{/if}
</li>

<style>
	/* Query the list so rows adapt to a sidebar-sized column as well as a full page. */
	:global(ul):has(> .agenda-row:not(.compact)) { container: agenda-list / inline-size; }
	.agenda-row { display: grid; grid-template-columns: 64px 20px minmax(0, 1fr) auto; align-items: center; column-gap: var(--space-3); padding: 9px var(--space-4); min-height: 52px; list-style: none; }
	.agenda-row[draggable='true'] { cursor: grab; }
	.agenda-row.dragging { opacity: 0.45; }
	.time { font-size: calc(12.5px * var(--text-scale, 1)); color: var(--text-secondary); font-variant-numeric: tabular-nums; white-space: nowrap; }
	.time small { display: block; font-size: calc(11px * var(--text-scale, 1)); color: var(--text-muted); }
	.mark, .flag { display: grid; place-items: center; }
	.body { min-width: 0; }
	.title { display: flex; align-items: center; gap: 6px; min-width: 0; font-weight: 600; color: var(--text-primary); }
	.title a, .untitled { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: inherit; text-decoration: none; }
	.title a:hover { text-decoration: underline; }
	.title a:focus-visible { outline: 2px solid var(--accent-primary); outline-offset: 2px; border-radius: var(--radius-sm); }
	.meta { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; font-size: calc(12px * var(--text-scale, 1)); color: var(--text-muted); margin-top: 1px; }
	/* Its own flex item, so the dot keeps its space and a wrap never strands it at the end of a line. */
	.ack { display: inline-flex; gap: 6px; min-width: 0; color: var(--text-secondary); }
	/* One quiet line of plain text that wraps; a typed reason can hold a long unbroken word. */
	.moves { margin: 2px 0 0; font-size: calc(12px * var(--text-scale, 1)); line-height: 1.4; color: var(--text-muted); overflow-wrap: anywhere; }
	.ref { font-family: var(--font-mono); font-size: calc(11.5px * var(--text-scale, 1)); }
	.inline-meta { flex: 0 0 auto; font-size: calc(12px * var(--text-scale, 1)); font-weight: 400; color: var(--text-muted); white-space: nowrap; }
	.row-end { display: flex; align-items: center; justify-content: flex-end; gap: var(--space-2); min-width: 0; }
	.row-pills, .trail { display: contents; }
	.chips { display: contents; }
	.grip { color: var(--text-muted); opacity: 0; }
	.agenda-row:hover .grip, .agenda-row.dragging .grip { opacity: 1; }

	/* Quiet rows: future recurrences and history do not compete with what is owed. */
	[data-density='quiet'] { min-height: 36px; padding-top: 6px; padding-bottom: 6px; }
	[data-density='quiet'] .title { font-weight: 500; color: var(--text-secondary); }
	.closed .title { color: var(--text-muted); }
	.done .title a, .done .untitled { text-decoration: line-through; text-decoration-thickness: 1px; }

	[data-density='marker'] { min-height: 34px; padding-top: 5px; padding-bottom: 5px; background: color-mix(in srgb, var(--bg-tertiary) 55%, transparent); }
	[data-density='marker'] .title { font-weight: 500; font-size: calc(13px * var(--text-scale, 1)); color: var(--text-secondary); }
	[data-role='deadline'] .flag { color: var(--accent-red); }
	[data-role='forecast'] .flag { color: var(--text-muted); }
	/* A marker row has no time of its own: the flag leads, with no empty time column before it. */
	.agenda-row[data-density='marker']:not(.compact) { grid-template-columns: 20px minmax(0, 1fr); }
	/* A forecast is an estimate: outlined dashed all round and unfilled, as its calendar chip is, with no list rule showing through. */
	.agenda-row.outlined { border: 1px dashed var(--border-strong); border-radius: var(--radius-sm); background: transparent; }
	.agenda-row.outlined + :global(.agenda-row) { border-top-color: transparent; }

	@container agenda-list (max-width: 720px) {
		.agenda-row:not(.compact) { row-gap: var(--space-2); }
		.agenda-row:not(.compact):not([data-density='marker']) .body { grid-column: 3; grid-row: 1; }
		.agenda-row:not(.compact) .row-end { display: contents; }
		/* Pills get their own line in the body column, without a second copy in the DOM. */
		.agenda-row:not(.compact) .row-pills { display: flex; flex-wrap: wrap; gap: var(--space-2); grid-column: 3 / -1; grid-row: 2; min-width: 0; }
		.agenda-row:not(.compact) .row-pills:has(> .chips:only-child:empty) { display: none; }
		.agenda-row:not(.compact) .trail { display: flex; align-items: center; justify-content: flex-end; gap: var(--space-2); grid-column: 4; grid-row: 1; }
		.agenda-row:not(.compact) .ref { white-space: nowrap; }
		.agenda-row:not(.compact) .inline-meta { white-space: normal; }
	}
	@container agenda-list (max-width: 480px) {
		.agenda-row:not(.compact):not([data-density='marker']) .body { grid-column: 3 / -1; }
		.agenda-row:not(.compact) .trail { grid-column: 3 / -1; grid-row: 3; flex-wrap: wrap; }
		.row-pills :global(.pill), .row-pills :global(.chip) { max-width: 100%; white-space: normal; }
	}
	/* Too narrow for a time column: the time leads as a line of its own, and the title wraps. */
	@container agenda-list (max-width: 360px) {
		.agenda-row:not(.compact):not([data-density='marker']) { grid-template-columns: 20px minmax(0, 1fr); row-gap: var(--space-1); }
		.agenda-row:not(.compact) .mark { grid-column: 1; grid-row: 1; }
		.agenda-row:not(.compact) .time { grid-column: 2; grid-row: 1; display: flex; flex-wrap: wrap; align-items: baseline; column-gap: 6px; }
		.agenda-row:not(.compact):not([data-density='marker']) .body { grid-column: 2; grid-row: 2; }
		.agenda-row:not(.compact) .title { flex-wrap: wrap; }
		.agenda-row:not(.compact) .title a, .agenda-row:not(.compact) .untitled { white-space: normal; display: -webkit-box; -webkit-box-orient: vertical; -webkit-line-clamp: 2; line-clamp: 2; }
		.agenda-row:not(.compact) .row-pills { grid-column: 2; grid-row: 3; }
		.agenda-row:not(.compact) .trail { grid-column: 1 / -1; grid-row: 4; }
	}

	.compact { grid-template-columns: 18px minmax(0, 1fr) auto; column-gap: 10px; padding: 10px 12px; min-height: 60px; }
	.compact[data-density='quiet'], .compact[data-density='marker'] { min-height: 44px; }
	.compact .title { flex-wrap: wrap; }
	.compact .title a, .compact .untitled { white-space: normal; display: -webkit-box; -webkit-box-orient: vertical; -webkit-line-clamp: 2; line-clamp: 2; }
	.compact .inline-meta { white-space: normal; }
	.compact .row-end { gap: 2px; }
	/* On a phone the attribution is a line of its own, with no separator to strand. */
	.compact .ack { flex-basis: 100%; }
	.ptime { color: var(--text-secondary); font-variant-numeric: tabular-nums; font-weight: 600; }
</style>
