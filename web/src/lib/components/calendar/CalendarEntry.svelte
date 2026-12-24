<script lang="ts">
 import SnoozeLabel from './SnoozeLabel.svelte';
 import AudienceChip from './AudienceChip.svelte';
 import AgentOwner from './AgentOwner.svelte';
 import { classify, type AudienceView } from '#lib/calendar/audience.ts';
 import type { AgendaEntry } from '#lib/types/index.ts';
 import { dayLabel, timeLabel, type CalendarRow } from '#lib/calendar/monthGrid.ts';
 import { shouldOpenInPane } from '../collections/itemCardClick';
 import { canonicalValueColor, formatFieldLabel } from '#lib/utils/fieldColors.ts';
 import { isOverdue, snoozeLabel, acknowledgedText, forecastText, occurrenceState, type OccurrenceState } from '#lib/calendar/presentation.ts';
 import Chip from '../common/Chip.svelte';
 import StateMark from './StateMark.svelte';
 let {audienceEntry, audience = 'mine', isAgent = false, row, zone, basePath = '', onopen, preview = false, keyboard = true}: {audienceEntry?: AgendaEntry; audience?: AudienceView; isAgent?: boolean; row:CalendarRow;zone:string;basePath?:string;onopen?:(row:CalendarRow)=>void;preview?:boolean;keyboard?:boolean} = $props();
 const snooze = $derived(snoozeLabel(row, zone));
 const overdue = $derived(isOverdue(row));
 const attention = $derived(!!row.attention);
 const owner = $derived(audienceEntry && classify(audienceEntry) === 'agents' && audienceEntry.agent_role_name ? audienceEntry : null);
 let state = $derived(occurrenceState(row.state));
 let done = $derived((!!row.terminal && !row.abandoned) || row.state === 'done');
 let closed = $derived(done || !!row.abandoned);
 // The mark: the occurrence state, a closed item's check or dash under its own status name, else the dated-field square.
 let mark = $derived<{state?:OccurrenceState;label?:string}>(state ? {state: row.state as OccurrenceState}
  : row.terminal ? {state: row.abandoned ? 'skipped' : 'done', label: formatFieldLabel(row.terminal)}
  : {label: row.kind === 'forecast' ? 'Forecast' : row.label ?? 'Date'});
 let bad = $derived(state?.tone === '--accent-red');
 let acknowledged = $derived(row.state === 'acknowledged' ? acknowledgedText(row.acknowledgedAt, row.acknowledgedBy, zone) : '');
 let time = $derived(row.allDay || !row.at ? '' : timeLabel(row.at, zone));
 let name = $derived(row.continues && preview ? 'Continues' : row.title);
 // Everything the one-line preview leaves out, for its tooltip and accessible name.
 // A forecast marker is an estimate, not the entry itself: it says so first.
 let tip = $derived([row.kind === 'forecast' ? 'Forecast' : '', row.title, time || 'All day', row.label, state?.label ?? (row.terminal ? formatFieldLabel(row.terminal) : ''),
  overdue ? 'Overdue' : '', acknowledged, snooze, row.workspaceName, owner?.agent_role_name].filter(Boolean).join(' · '));
 let href = $derived(row.href === undefined ? `${basePath}/${encodeURIComponent(row.target)}` : row.href ?? undefined);
 function click(e: MouseEvent) { if (onopen && shouldOpenInPane(e,true)) {e.preventDefault();onopen(row);} }
</script>
{#if preview}
 <a class="line" class:with-owner={!!owner || !!snooze} class:forecast-marker={row.kind === 'forecast'} data-role={row.kind === 'forecast' ? 'forecast' : undefined} class:attention class:closed class:struck={row.abandoned} {href} title={tip} aria-label={tip} tabindex={keyboard ? 0 : -1} onclick={click}>
  <StateMark {...mark} overdue={overdue || attention} />{#if time}<time>{time}</time>{/if}{#if row.kind === 'forecast'}<span class="kind" aria-hidden="true">Forecast</span>{/if}<span class="t">{name}</span>{#if audienceEntry}<AudienceChip entry={audienceEntry} view={audience} {isAgent} />{/if}
  {#if snooze}<span class="snooze-line"><SnoozeLabel label={snooze} /></span>{/if}
  {#if owner}<span class="owner-meta"><span class="ref">{owner.item_ref}</span><AgentOwner entry={owner} /></span>{/if}
 </a>
{:else}
<a class="entry" class:forecast-marker={row.kind === 'forecast'} data-role={row.kind === 'forecast' ? 'forecast' : undefined} class:closed class:struck={row.abandoned} class:bad {href} tabindex={keyboard ? 0 : -1} onclick={click}>
 <span class="title"><StateMark {...mark} {overdue} /> {#if row.kind === 'forecast'}<span class="kind" aria-hidden="true">Forecast</span> {/if}<span class="ref">{row.ref}</span>{#if audienceEntry}<AgentOwner entry={audienceEntry} />{/if} <span class="name">{name}</span></span>
 <span class="meta">
  {#if audienceEntry}<AudienceChip entry={audienceEntry} view={audience} {isAgent} />{/if}
  {#if row.allDay}<span>All day</span>{:else if time}<span>{time}</span>{/if}
  {#if row.workspaceName}<span>{row.workspaceName}</span>{/if}
  {#if row.label}<span>{row.label}</span>{/if}
  {#if row.terminal}<Chip size="sm" color={row.abandoned ? 'var(--accent-gray)' : (canonicalValueColor(row.terminal) ?? 'var(--accent-green)')}>{formatFieldLabel(row.terminal)}</Chip>{/if}
  {#if state}<Chip size="sm" color={`var(${state.tone})`}>{state.label}</Chip>{/if}
  <SnoozeLabel label={snooze} />
  {#if acknowledged}<span>{acknowledged}</span>{/if}
  {#if overdue}<Chip size="sm" color="var(--accent-red)">Overdue</Chip>{/if}
  {#if row.stale}<Chip size="sm" color="var(--accent-amber)">Stale</Chip>{/if}
 </span>
 {#if row.start && row.end}<span class="range">{row.continues ? '‹ ' : ''}{dayLabel(row.start)} – {dayLabel(row.end)}{row.day < row.end ? ' ›' : ''}</span>{/if}

 {#if row.forecast}<span class="forecast" data-role={row.kind === 'forecast' ? undefined : 'forecast'}>{forecastText(row.forecast, zone)}</span>{/if}
 {#if row.missedCount}<span class="range">{row.missedCount} missed occurrences</span>{/if}
</a>
{/if}
<style>
 .snooze-line { flex-basis: 100%; min-width: 0; }
 .with-owner { flex-wrap: wrap; }
 .owner-meta { display: flex; align-items: center; flex-basis: 100%; padding-left: 14px; font-size: calc(11px * var(--text-scale, 1)); }
 .forecast, .forecast-marker { border: 1px dashed var(--border-strong); }
 .forecast { display: block; padding: var(--space-1); font-size: 0.85rem; }
 .forecast-marker .forecast { border: 0; }
 .entry { display:block; padding:var(--space-2); border-radius:var(--radius-sm); color:var(--text-primary); text-decoration:none; min-width:0; overflow-wrap:anywhere; }
 .entry:hover, .line:hover { background:var(--bg-hover); }
 .entry:focus-visible, .line:focus-visible { outline:2px solid var(--accent-primary); outline-offset:-2px; }
 .title { display:block; }
 .ref { font-family:var(--font-mono); color:var(--text-secondary); }
 /* Done reads as finished, abandoned as withdrawn: only the second is struck through. */
 .closed .name, .closed .t { color:var(--text-muted); }
 .struck .name, .struck .t { text-decoration:line-through; text-decoration-thickness:1px; }
 .bad .name { color:var(--accent-red); }
 .meta { display:flex; align-items:center; flex-wrap:wrap; gap:var(--space-1); color:var(--text-secondary); }
 .range { display:block; color:var(--text-secondary); font-size:calc(12px * var(--text-scale, 1)); }
 /* The month cell line: mark, time, title. */
 .line { --state-mark-size:9px; display:flex; align-items:center; gap:5px; min-width:0; padding:1px 4px; border-radius:4px; font-size:calc(12px * var(--text-scale, 1)); line-height:1.55; color:var(--text-primary); text-decoration:none; }
 .line time { flex:0 0 auto; color:var(--text-muted); font-size:calc(11px * var(--text-scale, 1)); font-variant-numeric:tabular-nums; }
 /* The forecast label, as the agenda row's: small and muted. It keeps its width; the title truncates. */
 .kind { flex:0 0 auto; font-size:calc(11px * var(--text-scale, 1)); font-weight:500; color:var(--text-muted); white-space:nowrap; }
 .t { overflow:hidden; text-overflow:ellipsis; white-space:nowrap; }
 .attention .t { color:var(--accent-red); font-weight:600; }
 @media (pointer:coarse) { .entry, .line { min-height:44px; } }
 @media (max-width:768px) { .line { font-size:calc(14px * var(--text-scale, 1)); } .line time { font-size:calc(13px * var(--text-scale, 1)); } }
</style>
