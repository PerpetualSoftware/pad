<script lang="ts">
	import { onDestroy, onMount, tick, untrack, setContext } from 'svelte';
	import { afterNavigate, goto, replaceState } from '$app/navigation';
	import { page } from '$app/state';
	import { chatSurface } from '#lib/stores/chatSurface.svelte.ts';
	import { currentHref, currentSearch } from '#lib/utils/pageLocation.ts';
	import { audienceCounts, defaultAudience, filterAudience, parseAudience, splitAudience, type AudienceView } from '#lib/calendar/audience.ts';
	import { api } from '#lib/api/client.ts';
	import { authStore } from '#lib/stores/auth.svelte.ts';
	import { homeOverview } from '#lib/stores/homeOverview.svelte.ts';
	import { homeLive } from '#lib/services/homeLive.ts';
	import { reloadFailedOnRecovery } from '#lib/services/connectivity.svelte.ts';
	import { loadFailure } from '#lib/api/loadFailure.ts';
	import { agendaUndoContext, resolutionLabel, type AgendaUndo } from '#lib/calendar/undo.ts';
	import { toastStore, type ToastAction } from '#lib/stores/toast.svelte.ts';
	import { browserZone } from '#lib/timezone.ts';
	import { completedPreferencePrefix, agendaRows, attentionEntries, endedKey, roleDay, roleMarkers, canAcknowledge, canMove, canResolve, isOpenState, outstandingMatches, workState, dateTime, dayLabel, daySummary, dayCounts, dayWindow, longDay, weekLabel, weekWindow, targetOnDay, isAllDay, sameTarget, seriesRangeCopy, entryKey, filterEntries, groupEntries, isCompleted, localTime, shiftDay, shortDay, shortRoleDate, todayIn, workOccurrence, type AgendaAction, type OutstandingTab } from '#lib/calendar/presentation.ts';
	import Button from '#lib/components/common/Button.svelte';
	import SegmentedControl from '#lib/components/common/SegmentedControl.svelte';
	import EmptyState from '#lib/components/common/EmptyState.svelte';
	import WorkspaceGroupsDialog from '#lib/components/calendar/WorkspaceGroupsDialog.svelte';
	import { attentionFirst, dayLabel as calendarDayLabel, entryCount, monthLabel, monthWindow, moveMonth } from '#lib/calendar/monthGrid.ts';
	import HomePaneHost from '#lib/components/home/HomePaneHost.svelte';
	import type { HomePaneTarget } from '#lib/components/home/homePane.ts';
	import { createBackPlace, pageScroller } from '#lib/scroll/backPlace.svelte.ts';
	import { createScrollRestoration } from '#lib/scroll/restore.svelte.ts';
	import { calendarDate, readAgendaPlace, type AgendaMode, type AgendaPlace, type AgendaSurface } from './agendaPlace';
	import { paneOverlay } from '#lib/stores/paneOverlay.svelte.ts';
	import MonthGrid from '#lib/components/calendar/MonthGrid.svelte';
	import CalendarEntry from '#lib/components/calendar/CalendarEntry.svelte';
	import AgendaAttention from '#lib/components/calendar/AgendaAttention.svelte';
	import AgendaDayDialog from '#lib/components/calendar/AgendaDayDialog.svelte';
	import AgendaCompleted from '#lib/components/calendar/AgendaCompleted.svelte';
	import AgendaDayGroup from '#lib/components/calendar/AgendaDayGroup.svelte';
	import AgendaRow from '#lib/components/calendar/AgendaRow.svelte';
	import AgendaToolbar from '#lib/components/calendar/AgendaToolbar.svelte';
	import AgendaWeekStrip from '#lib/components/calendar/AgendaWeekStrip.svelte';
	import ForecastDialog from '#lib/components/calendar/ForecastDialog.svelte';
	import MoveImpactDialog from '#lib/components/calendar/MoveImpactDialog.svelte';
	import OutstandingPanel from '#lib/components/calendar/OutstandingPanel.svelte';
	import ResolveOccurrenceDialog from '#lib/components/calendar/ResolveOccurrenceDialog.svelte';
	import ScheduleEndDialog, { type ScheduleEndChoice } from '#lib/components/calendar/ScheduleEndDialog.svelte';
	import WeekSummary from '#lib/components/calendar/WeekSummary.svelte';
	import type { AgendaEntry, AgendaForecast, AgendaResponse, AgendaCountsResponse, AgendaWorkspaceSelection, AgendaWorkEntry, ItemStillOpenDetails, ScheduleResolveState, CommitmentMoveResult, WorkspaceGroup, Workspace } from '#lib/types/index.ts';

	const staleCopy = 'This occurrence changed. Review the updated entry and try again.';
	const permissionCopy = 'You can no longer change this item.';
	const genericCopy = 'Could not update this occurrence. Try again.';
	const notFiredCopy = 'This occurrence has not fired yet, so there is nothing to acknowledge.';
	const zone = $derived(authStore.user?.timezone || browserZone() || 'UTC');
	let selectedDay = $state('');
	const day = $derived(selectedDay || todayIn(zone));
	const isAgent = false;
	let audience = $state<AudienceView>(defaultAudience(isAgent));
	function readAudience() {
		const value = new URLSearchParams(currentSearch()).get('audience');
		const parsed = parseAudience(value, isAgent);
		if (value === parsed) { audience = parsed; return; }
		const userId = authStore.user?.id;
		let stored: string | null = null;
		if (userId) {
			try { stored = localStorage.getItem(`pad-agenda-audience:${userId}`); } catch { /* Storage is optional. */ }
		}
		audience = parseAudience(stored, isAgent);
	}
	onMount(readAudience);
	afterNavigate(navigation => { if (!navigation.shallow) readAudience(); });
	function setAudience(value: AudienceView) {
		if (chatSurface.closeThen(() => setAudience(value))) return;
		audience = value;
		const url = new URL(currentHref());
		if (value === defaultAudience(isAgent)) url.searchParams.delete('audience');
		else url.searchParams.set('audience', value);
		void goto(url, { replace: true, reset: false });
		const userId = authStore.user?.id;
		if (!userId || userId !== preferenceUser) return;
		try { localStorage.setItem(`pad-agenda-audience:${userId}`, value); } catch { /* Keep the in-memory choice. */ }
	}
	let mode = $state<AgendaMode>('week');
	const month = $derived(day.slice(0, 7));
	let mobile = $state(false);
	let paneHost = $state<HomePaneHost>();
	const openInPane = $derived(mobile ? undefined : (target: HomePaneTarget) => paneHost?.open(target));

	function monthOpener(entry?: AgendaEntry) {
		if (!openInPane || !entry?.owner_username || !entry.workspace) return;
		const { owner_username: owner, workspace, collection, item_ref: ref } = entry;
		return () => openInPane?.({ owner, workspace, collection, ref });
	}

	const periodLabel = $derived(mode === 'month' ? monthLabel(month) : mode === 'week' ? weekLabel(day, mobile) : mobile ? longDay(day, 'short', 'short') : dayLabel(day));
	// One clock for every deadline and forecast pill, so an open page moves them from soon to passed.
	let now = $state(new Date(Date.now()));
	const today = $derived(todayIn(zone, now));
	// The strip holds still while Day range steps through it; it follows the selected day otherwise.
	let stripAnchor = $state('');
	// Past either end of the anchored week it pages by whole weeks, so it never creeps a day at a time.
	const stripStart = $derived(mode === 'day' && stripAnchor
		? shiftDay(stripAnchor, 7 * Math.floor((Date.parse(`${day}T00:00:00Z`) - Date.parse(`${stripAnchor}T00:00:00Z`)) / 604_800_000))
		: day);
	const stripDays = $derived(Array.from({ length: 7 }, (_, index) => shiftDay(stripStart, index)));
	// A link names the day to open on (`?day=YYYY-MM-DD`, Home's week strip). Only a real calendar date counts.
	// Mode only is restored from storage, so the linked day holds in whichever range is current.
	function readDay() {
		const linked = calendarDate(new URLSearchParams(currentSearch()).get('day'));
		if (!linked) return;
		selectedDay = linked; stripAnchor = linked;
		void dropDayFromUrl();
	}
	// The day is applied; drop it from the address so a reload or later step is not pinned to it.
	// Replacing, not pushing; other params stay. Held while Chat is open, then run against the live URL.
	function dropDayFromUrl(): Promise<unknown> | undefined {
		const href = currentHref();
		if (!href || !new URL(href).searchParams.has('day')) return;
		if (chatSurface.deferPageWrite('/agenda#drop-day', () => dropDayFromUrl())) return;
		const url = new URL(href);
		url.searchParams.delete('day');
		return goto(url, { replace: true, reset: false }).catch(() => {
			try {
				replaceState(url, page.state);
			} catch {
				// The router is not up; nothing else can carry the clear.
			}
		});
	}
	onMount(readDay);
	afterNavigate(navigation => { if (!navigation.shallow) readDay(); });
	let openedDay = $state<string | null>(null);
	let monthGrid = $state<{ cancelFocus: () => void }>();
	let lastFocusScope = '';
	let lastAnnouncedMonth = '';
	let surface = $state<AgendaSurface>('agenda');
	// Where each phone surface was scrolled to when it was last left. Plain storage: nothing renders from it.
	const surfaceScroll = { agenda: 0, list: 0 };
	const surfaceId = $props.id();
	let periodHeading = $state<HTMLHeadingElement>();
	let loadingRest = $state(false);
	// Whether "Load the rest" was asked for in the window on screen; a quiet reload of that window then pages on too.
	let wantRest = false;
	let outstandingTab = $state<OutstandingTab>('priority');
	let outstandingAll = $state(false);
	const REST_PAGES = 10;
	let showCompleted = $state(true);
	let data = $state<AgendaResponse | null>(null);
	let countsState = $state<Pick<AgendaCountsResponse, 'counts' | 'counts_truncated'> & { status: 'loading' | 'ready' | 'error' }>({ status: 'loading' });
	let loading = $state(true);
	let updating = $state(false);
	let loadError = $state(false);
	// The failure behind `loadError` is a refusal, which a retry cannot fix. Not rendered.
	let loadRefused = false;
	let savedRefreshError = $state(false);
	let actionError = $state('');
	let announcement = $state('');
	let pending = $state<Record<string, boolean>>({});
	let saved = $state<Record<string, boolean>>({});
	let forecastEntry = $state<AgendaEntry | null>(null);
	let dialogEntry = $state<AgendaEntry | null>(null);
	let dialogMode = $state<'snooze' | 'move'>('snooze');
	// A done or skip the server refused because it would end an open item's schedule (TASK-4537).
	let endChoice = $state<{ entry: AgendaEntry; details: ItemStillOpenDetails; comment?: string } | null>(null);
	let endError = $state('');
	let dragging = $state<AgendaEntry | null>(null);
	let dragImpact = $state<CommitmentMoveResult | null>(null);
	let linkedTitles = $state<Record<string, string>>({});
	let review = $state<{ entry: AgendaEntry; to: string; preview: CommitmentMoveResult; reason?: string; sameIdentity: () => boolean; scope?: 'series' } | null>(null);
	// Whether the move dialog's schedule recurs, read once per open (TASK-4494). Unknown means no scope choice.
	let recurrence = $state<{ key: string; recurring: boolean } | null>(null);
	let recurrenceSerial = 0;
	const dialogRecurring = $derived(!!dialogEntry && dialogMode === 'move' && recurrence?.key === entryKey(dialogEntry) && recurrence.recurring);
	let committing = $state(false);
	let workspaceGroups = $state<WorkspaceGroup[] | null>(null);
	let workspaces = $state<Workspace[] | null>(null);
	let groupsReady = $state(false);
	let selection = $state<AgendaWorkspaceSelection>({ kind: 'group', id: 'all' });
	let selectionSerial = 0;
	let workspacesLoading = $state(false);
	let workspacesError = $state(false);
	let refusedWorkspace = $state<string | null>(null);
	let availabilityAnnouncement = $state('');
	const listedWorkspaces = $derived(workspaces?.filter(workspace => workspace.id !== refusedWorkspace) ?? null);
	// The groups dialog, and the group whose edit step it opens at.
	let manageGroups = $state<{ edit?: string } | null>(null);
	let groupsTicket = 0;
	let workspacesTicket = 0;
	let ticket = 0;
	// Agenda scope depends on the selection and, for groups, its members.
	// A primitive, so a refetched groups array that changes neither (e.g. renaming another group) does not reload.
	const selectionKey = $derived(selection.kind === 'workspace' ? `workspace:${selection.id}`
		: `group:${selection.id}:${workspaceGroups?.find(group => group.id === selection.id)?.workspace_ids.join(',') ?? ''}`);
	const emptyGroup = $derived(selection.kind === 'group' && workspaces !== null && !!workspaceGroups?.some(group =>
		group.id === selection.id && group.kind === 'named' && !group.workspace_ids.some(id => workspaces!.some(workspace => workspace.id === id))));
	let loadedUser: string | undefined;
	// Plain let: the loader reads and writes it. Once per mount and identity: the navs leave the /agenda arrival to this page.
	let overviewArrived = false;
	let preferenceUser: string | undefined;
	let dragSerial = 0;
	let hoverDay = $state('');
	let toastedError = '';
	const dragCache = new Map<string, { to: string; promise: Promise<CommitmentMoveResult> }>();
	// Created entries never reach the page: creation is intake, not a commitment.
	const unfiltered = $derived(filterEntries(data?.entries ?? [], showCompleted));
	const audienceData = $derived(splitAudience(unfiltered, data?.priority_list ?? [], audience));
	const entries = $derived(audienceData.entries);
	const counts = $derived(audienceCounts(data?.entries ?? []));
	const groups = $derived(groupEntries(entries));
	const incomplete = $derived(!!(data?.window_complete === false || data?.truncated || data?.unavailable?.length || data?.unexpanded?.length || data?.next_from));
	const status = $derived(loading ? 'Loading agenda…' : updating ? 'Updating agenda…' : availabilityAnnouncement || announcement);
	function workspaceLabel(workspace: Workspace): string {
		const duplicate = workspaces?.some(other => other.id !== workspace.id && (other.name === workspace.name || other.slug === workspace.slug));
		if (!duplicate) return workspace.name;
		const sameOwner = workspaces?.some(other => other.id !== workspace.id && other.name === workspace.name && (other.owner_username || '') === (workspace.owner_username || ''));
		if (sameOwner) return `${workspace.name} · ${workspace.owner_username ? `@${workspace.owner_username}/` : ''}${workspace.slug}`;
		if (workspace.owner_username) return `${workspace.name} · @${workspace.owner_username}`;
		let length = 6;
		while (length < workspace.id.length && workspaces?.some(other => other.id !== workspace.id && other.id.endsWith(workspace.id.slice(-length)))) length++;
		return `${workspace.name} · ${workspace.id.slice(-length)}`;
	}
	const selectedScopeName = $derived.by(() => {
		if (selection.kind === 'workspace') {
			const workspace = workspaces?.find(candidate => candidate.id === selection.id);
			return workspace ? workspaceLabel(workspace) : 'Selected workspace';
		}
		const group = workspaceGroups?.find(candidate => candidate.id === selection.id);
		return !group || group.kind === 'all' ? '' : group.kind === 'mine' ? 'My workspaces' : group.name;
	});

	// What needs attention is listed once, above the days, and left out of its own day's rows.
	const attention = $derived.by(() => {
		if (!data || mode === 'month') return [];
		return audienceData.attention.flatMap(item => {
			const row = item.entry as AgendaWorkEntry;
			const entry = item.inWindow ? item.entry as AgendaEntry
				: workOccurrence(row, zone) ?? (row.at && row.day ? { ...row, type: 'schedule' as const, state: workState(row), at: row.at, day: row.day } : null);
			return entry ? [{ key: item.key, entry, inWindow: item.inWindow }] : [];
		});
	});
	const lifted = $derived(new Set(attention.filter(item => item.inWindow).map(item => entryKey(item.entry))));
	const markers = $derived(new Map([...roleMarkers(unfiltered, zone, data?.forecasts ?? [], data?.next_from)].map(([date, roles]) => [date, { deadlines: filterAudience(roles.deadlines, audience), forecasts: filterAudience(roles.forecasts, audience) }])));
	const markerCounts = $derived(new Map([...markers].map(([date, roles]) => [date, { forecasts: roles.forecasts.length, deadlines: roles.deadlines.length }])));
	// Day range: the window also holds occurrences whose target is on another day. Those shown nowhere else on
	// the page (neither under Needs attention nor as a marker on the selected day) keep a group on their own day.
	const offDateGroups = $derived.by(() => {
		if (mode !== 'day') return [];
		const selected = markers.get(day);
		const marked = new Set([...(selected?.deadlines ?? []), ...(selected?.forecasts ?? [])].map(entryKey));
		return groups.filter(group => group.day !== day)
			.map(group => ({ day: group.day, entries: group.entries.filter(entry => !lifted.has(entryKey(entry)) && !marked.has(entryKey(entry))) }))
			.filter(group => group.entries.length > 0);
	});
	const offDate = (date: string) => offDateGroups.find(group => group.day === date);
	const dayRows = (date: string) => (offDate(date) ?? groups.find(group => group.day === date))?.entries ?? [];
	// An off-date group lists its rows only.
	const dayMarkers = (date: string) => offDate(date) ? undefined : markers.get(date);
	function summary(date: string) {
		const deadlines = dayMarkers(date)?.deadlines.length ?? 0;
		return [daySummary(dayRows(date)), ...(deadlines ? [`${deadlines} deadline${deadlines === 1 ? '' : 's'}`] : [])].filter(Boolean).join(' · ');
	}
	const listDays = $derived(mode === 'week' ? stripDays : [day, ...offDateGroups.map(group => group.day)]);
	const hasMarkers = $derived(listDays.some(date => !!(markers.get(date)?.deadlines.length || markers.get(date)?.forecasts.length)));
	// A cut read may have left completed entries out, so their line shows no number.
	const completedPartial = $derived(!!(data?.truncated || data?.events_truncated));
	const hiddenCompleted = $derived(!showCompleted && !!data && entries.length === 0 && filterAudience(data.entries, audience).some(isCompleted));
	const nothing = $derived(!!data && !loading && !loadError && !incomplete && !hiddenCompleted && entries.length === 0 && attention.length === 0 && !hasMarkers);
	// What a drag over a day would do, in words.
	const dragNote = $derived.by(() => {
		if (!dragging || !hoverDay || unchanged(dragging, targetOnDay(dragging, hoverDay, zone))) return null;
		const linked = dragImpact?.changes.filter(change => !change.root).length ?? 0;
		const deadline = dragging.roles?.deadline;
		return {
			headline: `Moving “${dragging.item_title}” to ${shortDay(hoverDay, today)}${isAllDay(dragging) ? '' : `, ${localTime(dragging.at, zone)}`}.`,
			review: !!dragImpact?.renegotiates_deadline,
			detail: !dragImpact ? '' : [
				...(linked ? [`${linked} linked item${linked === 1 ? ' follows' : 's follow'}`] : []),
				...(deadline && !dragImpact.renegotiates_deadline ? [`deadline ${shortRoleDate(deadline, zone, now)} unchanged`] : [])
			].join(' · ')
		};
	});

	const windowOf = (viewMode: AgendaMode, date: string, timeZone: string) =>
		viewMode === 'month' ? monthWindow(date.slice(0, 7), timeZone) : viewMode === 'week' ? weekWindow(date, timeZone) : dayWindow(date, timeZone);
	// next_from is a place to continue from only while it is before the window's end; at the end, the window was read through.
	const cursorIn = (next: string | undefined, to: string) => next && Date.parse(next) < Date.parse(to) ? next : null;
	const cursor = $derived(cursorIn(data?.next_from, windowOf(mode, day, zone).to));
	const nextDay = $derived(cursor ? roleDay(cursor, zone) : null);
	const monthEntries = $derived(entries.filter(entry => !nextDay || entry.day <= nextDay));
	// What needs attention in the month, by the derivation the week's band uses.
	const monthAttention = $derived(new Set(data ? attentionEntries(unfiltered.filter(entry => !nextDay || entry.day <= nextDay), data.priority_list).filter(item => item.inWindow).map(item => entryKey(item.entry as AgendaEntry)) : []));
	const monthAttentionCounts = $derived(new Map(groupEntries(unfiltered.filter(entry => monthAttention.has(entryKey(entry)))).map(group => [group.day, group.entries.length])));
	// Each day's commitments, what needs attention first, so it is never behind "+N more".
	// Completed entries are never rows or counted: each day's fold into one line that ends its list.
	const monthCompleted = $derived(new Map(groupEntries(monthEntries.filter(isCompleted)).map(group => [group.day, group.entries])));
	const monthDays = $derived(new Map(groupEntries(monthEntries.filter(entry => !isCompleted(entry))).map(group => [group.day, attentionFirst(group.entries, entry => monthAttention.has(entryKey(entry)))])));
	// agendaRows leads with all-day rows, so the attention order is applied to its result.
	const monthRows = $derived(new Map([...monthDays].map(([date, rows]) => [date, attentionFirst(agendaRows(rows).map(row => ({ ...row, attention: monthAttention.has(row.key) })), row => row.attention)])));
	function monthCount(date: string) {
		const rows = monthDays.get(date) ?? [];
		const { owed } = dayCounts(rows);
		return rows.length ? `${rows.length}${owed ? ` · ${owed} owed` : ''}` : '';
	}
	function dayIncomplete(date: string) {
		return incomplete && (!nextDay || date >= nextDay || !!data?.unavailable?.length || !!data?.unexpanded?.length);
	}
	// How much of a strip day is on screen. Day range loads the selected day alone; a cut window stops on the next_from day.
	function stripLoad(date: string): 'full' | 'partial' | 'none' {
		if (!data || (mode === 'day' && date !== day)) return 'none';
		if (!dayIncomplete(date)) return 'full';
		return nextDay && date > nextDay ? 'none' : 'partial';
	}
	function monthCellLabel(date: string) {
		return `${calendarDayLabel(date, true)}${date === todayIn(zone) ? ', Today' : ''}, ${entryCount(monthRows.get(date)?.length ?? 0)}${monthAttentionCounts.get(date) ? `, ${monthAttentionLabel(monthAttentionCounts.get(date)!)}` : ''}${dayIncomplete(date) ? ', Incomplete' : ''}`;
	}
	function monthAttentionLabel(count: number) {
		return `${count} ${count === 1 ? 'needs' : 'need'} attention`;
	}
	async function setSurface(value: AgendaSurface) {
		if (value === surface) return;
		dropPlace();
		surfaceScroll[surface] = window.scrollY;
		surface = value;
		await tick();
		window.scrollTo(0, surfaceScroll[value]);
	}
	function openDay(date: string) { selectedDay = date; openedDay = date; }
	function movePeriod(delta: number) {
		clearDrag();
		if (mode === 'day') stripAnchor = stripStart;
		selectedDay = mode === 'month' ? moveMonth(day, delta) : shiftDay(day, delta * (mode === 'week' ? 7 : 1));
	}
	function swipeWeek(delta: 1 | -1) {
		if (mode !== 'day') { movePeriod(delta); return; }
		clearDrag();
		stripAnchor = shiftDay(stripStart, 7 * delta);
		selectedDay = shiftDay(day, 7 * delta);
	}
	async function dayAction(entry: AgendaEntry, state: AgendaAction) {
		const sameIdentity = authStore.identityFence();
		if (state === 'snooze' || state === 'move' || state === 'forecast') {
			openedDay = null; await tick();
		}
		if (sameIdentity()) action(entry, state);
	}

	onMount(() => {
		const query = window.matchMedia('(max-width: 768px)');
		mobile = query.matches;
		const update = (event: MediaQueryListEvent) => { mobile = event.matches; };
		query.addEventListener('change', update);
		const clock = setInterval(() => { now = new Date(Date.now()); }, 60_000);
		// A home_changed hint refetches quietly; one arriving mid-drag waits for the drag to end.
		const offLive = homeLive.register(() => {
			if (dragging) { liveOwed = true; return; }
			if (!place.arrived) return;
			void load(day, zone, true);
		});
		return () => { query.removeEventListener('change', update); clearInterval(clock); offLive(); };
	});
	let liveOwed = false;
	// An action error with no dialog open to show it goes to the toast container, once.
	$effect(() => {
		const message = actionError;
		// A dialog shows the error itself, and that counts as shown: closing the dialog does not repeat it.
		const shown = !!(dialogEntry || review || openedDay);
		untrack(() => {
			if (message && !shown && message !== toastedError) toastStore.show(message, 'error');
			toastedError = message;
		});
	});
	// The toast's polite live region announces success without duplicating it in the page status.
	// Resolve and move still toast alongside refresh or close-item failure messages because the write succeeded and the toast carries any Undo.
	function succeed(message: string, action?: ToastAction) {
		toastStore.show(message, 'success', undefined, undefined, action);
	}
	// One attempt per captured checkpoint, shared by toast and entry menus. A refusal
	// consumes the offer too: another GET must never silently substitute a newer ID.
	const attemptedReopens = new Set<string>();
	setContext<AgendaUndo>(agendaUndoContext, entry => readUndo(entry, authStore.identityFence()));
	async function readUndo(entry: AgendaEntry, sameIdentity: () => boolean, state?: string): Promise<ToastAction | undefined> {
		const workspace = entry.workspace;
		const ref = entry.item_ref;
		if (!workspace || !sameIdentity()) return;
		try {
			const view = await api.getCommitment(workspace, ref);
			if (!sameIdentity()) return;
			const last = view.last_resolution;
			if (last?.can_reopen !== true || !entry.occurrence_key || last.occurrence_key !== entry.occurrence_key || !last.resolution_id) return;
			if (state !== undefined && last.state !== state) return;
			const operation = last.state ?? '';
			const label = resolutionLabel(operation);
			if (!label) return;
			const resolutionId = last.resolution_id;
			const attempt = JSON.stringify([workspace, ref, resolutionId]);
			if (attemptedReopens.has(attempt)) return;
			const key = entryKey(entry);
			return { label: `Undo ${label}`, onAction: () => reopen(workspace, ref, resolutionId, operation, key, attempt, sameIdentity) };
		} catch { /* Eligibility is optional; the successful write stays successful. */ }
	}
	async function reopen(workspace: string, ref: string, resolutionId: string, operation: string, key: string, attempt: string, sameIdentity: () => boolean) {
		if (!sameIdentity() || attemptedReopens.has(attempt)) return;
		attemptedReopens.add(attempt);
		pending = { ...pending, [key]: true };
		try {
			await api.reopenCommitment(workspace, ref, { resolution_id: resolutionId });
			if (!sameIdentity()) return;
			saved = { ...saved, [key]: true };
			const refreshed = await load(day, zone, true);
			if (!sameIdentity()) return;
			if (refreshed === false) { savedRefreshError = true; loadError = false; }
			succeed(operation === 'snooze' || operation === 'move' ? 'Undone. The occurrence is back where it was.'
				: operation === 'history_done' ? 'Undone. The occurrence is lapsed again.' : 'Undone. The occurrence is open again.');
		} catch (error) {
			if (!sameIdentity()) return;
			const message = (error as { message?: unknown })?.message;
			toastStore.show(typeof message === 'string' && message ? message : 'Could not undo this occurrence.', 'error');
			await load(day, zone, true);
		} finally {
			if (sameIdentity()) pending = { ...pending, [key]: false };
		}
	}
	$effect(() => {
		const userId = authStore.user?.id;
		untrack(() => {
			preferenceUser = userId;
			readAudience();
			let value = true;
			let savedMode: AgendaMode = 'week';
			if (userId) {
				try {
					value = localStorage.getItem(`${completedPreferencePrefix}${userId}`) !== '0';
					const stored = localStorage.getItem(`pad-agenda-mode:${userId}`);
					savedMode = stored === 'day' || stored === 'month' ? stored : 'week';
				} catch { /* Storage is optional. */ }
			}
			showCompleted = value; mode = savedMode;
		});
	});
	// Back returns to the range, the day, the surface, the Outstanding tab and the scroll offset the page was
	// left with. After the preference effect above, so the range that was on screen wins.
	const scroll = createScrollRestoration({ ready: () => !loading && !loadError && !!data, scrollTarget: pageScroller });
	// The place Back returned to, until the load for it lands, and the scope that load is for. Plain: no effect reads them.
	let returning: AgendaPlace | null = null;
	let returningScope = '';
	function dropPlace() { returning = null; scroll.snapshot.restore(0); }
	const place = createBackPlace<AgendaPlace>({
		id: 'agenda-place',
		capture: () => returning ?? { mode, day: selectedDay, stripAnchor, surface, surfaceScroll: { ...surfaceScroll }, rest: wantRest, tab: outstandingTab, all: outstandingAll, top: scroll.snapshot.capture() },
		read: readAgendaPlace,
		restore: to => {
			returning = to; returningScope = '';
			mode = to.mode; selectedDay = to.day; stripAnchor = to.stripAnchor;
			surface = to.surface; Object.assign(surfaceScroll, to.surfaceScroll);
			outstandingTab = to.tab; outstandingAll = to.all;
			scroll.snapshot.restore(to.top);
		},
		forget: () => {
			dropPlace();
			selectedDay = ''; stripAnchor = ''; surface = 'agenda'; Object.assign(surfaceScroll, { agenda: 0, list: 0 });
			outstandingTab = 'priority'; outstandingAll = false;
		}
	});
	function setMode(value: AgendaMode) {
		clearDrag();
		if (value === 'day') stripAnchor = stripStart;
		mode = value;
		if (value !== 'month') lastAnnouncedMonth = '';
		const userId = authStore.user?.id;
		if (!userId || userId !== preferenceUser) return;
		try { localStorage.setItem(`pad-agenda-mode:${userId}`, value); } catch { /* Keep the in-memory choice. */ }
	}
	function setShowCompleted(value: boolean) {
		showCompleted = value;
		const userId = authStore.user?.id;
		if (!userId || userId !== preferenceUser) return;
		try { localStorage.setItem(`${completedPreferencePrefix}${userId}`, value ? '1' : '0'); } catch { /* Keep the in-memory choice. */ }
	}
	async function pickDay(date: string) {
		if (mode === 'day') { clearDrag(); stripAnchor = stripStart; selectedDay = date; return; }
		await tick();
		const heading = document.querySelector<HTMLElement>(`[data-day-heading="${date}"]`);
		heading?.focus({ preventScroll: true });
		heading?.scrollIntoView?.({ block: 'start' });
	}
	function setSelection(value: AgendaWorkspaceSelection, persist = true) {
		if (!persist || value.kind !== selection.kind || value.id !== selection.id) {
			ticket++; selectionSerial++;
			selection = value;
			data = null; wantRest = false; loadingRest = false; updating = false; loadError = false;
			savedRefreshError = false; actionError = ''; announcement = ''; availabilityAnnouncement = '';
			openedDay = null; clearDrag();
		}
		const userId = authStore.user?.id;
		if (!persist || !userId || userId !== preferenceUser) return;
		const stored = value.kind === 'workspace' ? `workspace:${value.id}` : value.id;
		try { localStorage.setItem(`pad-agenda-group:${userId}`, stored); } catch { /* Keep the in-memory choice. */ }
	}
	function setGroup(id: string) { setSelection({ kind: 'group', id }); }
	function setWorkspace(id: string) { setSelection({ kind: 'workspace', id }); }
	function workspaceUnavailable(refresh = true) {
		if (selection.kind !== 'workspace') return;
		const refused = selection.id;
		setGroup('all');
		refusedWorkspace = refused;
		availabilityAnnouncement = 'That workspace is no longer available. Showing all workspaces.';
		if (refresh) void loadWorkspaces();
	}
	function refusedSelection(error: unknown, requested: AgendaWorkspaceSelection): boolean {
		if (requested.kind !== 'workspace' || (error as { code?: string })?.code !== 'not_found') return false;
		workspaceUnavailable();
		return true;
	}
	async function loadGroupContext() {
		const mine = ++groupsTicket;
		const sameIdentity = authStore.identityFence();
		const userId = authStore.user?.id;
		const current = () => mine === groupsTicket && sameIdentity();
		workspacesTicket++;
		workspaceGroups = null; workspaces = null; groupsReady = false; manageGroups = null;
		refusedWorkspace = null; workspacesLoading = false; workspacesError = false;
		setSelection({ kind: 'group', id: 'all' }, false);
		pending = {}; saved = {}; dialogEntry = null; forecastEntry = null; endChoice = null; endError = '';
		review = null; committing = false; linkedTitles = {}; lastAnnouncedMonth = ''; loadedUser = userId; overviewArrived = false;
		if (!userId) { groupsReady = true; return; }
		let remembered = 'all';
		try { remembered = localStorage.getItem(`pad-agenda-group:${userId}`) || 'all'; } catch { /* Storage is optional. */ }
		const workspacePreference = remembered.startsWith('workspace:');
		if (workspacePreference) {
			const id = remembered.slice('workspace:'.length);
			if (/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i.test(id)) {
				setWorkspace(id.toLowerCase());
				groupsReady = true;
			} else setGroup('all');
		}
		const restoring = selectionSerial;
		// Both lists load independently; a remembered workspace can be read immediately.
		void loadWorkspaces();
		try {
			const response = await api.workspaceGroups.list();
			if (!current()) return;
			// Keep the list even if the selection changed meanwhile; only the remembered-choice override below waits on it.
			workspaceGroups = response.groups;
			if (!workspacePreference && restoring === selectionSerial) {
				setSelection({ kind: 'group', id: workspaceGroups.some(group => group.id === remembered) ? remembered : 'all' }, false);
			}
		} catch { /* A remembered workspace stays scoped even when groups fail. */ }
		if (current()) groupsReady = true;
	}
	async function loadWorkspaces() {
		const mine = ++workspacesTicket;
		const sameIdentity = authStore.identityFence();
		const requested = selectionSerial;
		const current = () => mine === workspacesTicket && sameIdentity();
		workspacesLoading = true; workspacesError = false;
		try {
			const response = await api.workspaces.list();
			if (!current()) return;
			workspaces = response; refusedWorkspace = null;
			if (requested === selectionSerial && selection.kind === 'workspace' && !response.some(workspace => workspace.id === selection.id)) workspaceUnavailable(false);
		} catch {
			if (current()) workspacesError = true;
		} finally {
			if (current()) workspacesLoading = false;
		}
	}
	async function refreshGroups(resetGroup?: string) {
		const mine = ++groupsTicket;
		const sameIdentity = authStore.identityFence();
		const requested = selectionSerial;
		const current = () => mine === groupsTicket && sameIdentity();
		// Group management also refreshes workspace membership; a group-list retry does not.
		if (workspaceGroups) void loadWorkspaces();
		try {
			const response = await api.workspaceGroups.list();
			if (!current()) return;
			if (requested === selectionSerial && selection.kind === 'group' && (selection.id === resetGroup || !response.groups.some(group => group.id === selection.id))) setGroup('all');
			workspaceGroups = response.groups;
		} catch {
			if (current() && requested === selectionSerial && selection.kind === 'group' && selection.id === resetGroup) setGroup('all');
		}
	}
	$effect(() => {
		authStore.user?.id; authStore.identityEpoch;
		untrack(() => { void loadGroupContext(); });
	});

	async function load(date: string, timeZone: string, quiet = false): Promise<boolean | undefined> {
		const mine = ++ticket;
		const viewMode = mode;
		const requestedSelection = { ...selection };
		const requestScope = requestedSelection.kind === 'workspace' || requestedSelection.id !== 'all' || workspaceGroups ? requestedSelection : undefined;
		const sameIdentity = authStore.identityFence();
		const userId = authStore.user?.id;
		const current = () => mine === ticket && sameIdentity();
		if (!quiet) wantRest = !!returning?.rest;
		const resume = wantRest;
		await Promise.resolve();
		if (!current()) return;
		if (loadedUser !== userId) {
			data = null; openedDay = null; lastAnnouncedMonth = ''; pending = {}; saved = {}; dialogEntry = null; forecastEntry = null; endChoice = null; endError = ''; actionError = ''; announcement = '';
			review = null; committing = false; linkedTitles = {}; clearDrag(); loadedUser = userId;
		}
		if (!userId) { data = null; loading = false; updating = false; return; }
		loading = !quiet; updating = quiet; loadError = false; loadingRest = false;
		if (!quiet) { countsState = { status: 'loading' }; data = null; savedRefreshError = false; announcement = ''; }
		else if (announcement === lastAnnouncedMonth) announcement = '';
		try {
			const { from, to } = windowOf(viewMode, date, timeZone);
			const read = (start: string) => api.getMyAgenda(start, to, timeZone, requestScope, ['completed'], 'omit');
			void api.getMyAgendaCounts(from, to, timeZone, requestScope).then(result => {
				if (current()) countsState = { status: 'ready', counts: result.counts, counts_truncated: result.counts_truncated };
			}, () => {
				if (current()) countsState = { status: 'error' };
			});
			let response = await read(from);
			if (!current()) return;
			// The rest was on screen before this reload: page on before publishing, so its rows never drop out.
			for (let page = 0, next = resume && cursorIn(response.next_from, to); next && page < REST_PAGES; page++, next = cursorIn(response.next_from, to)) {
				let rest: AgendaResponse;
				// A page that fails leaves what was joined so far, and its next_from offers the rest again.
				try { rest = await read(next); } catch (error) {
					if (!current() || refusedSelection(error, requestedSelection)) return;
					break;
				}
				if (!current()) return;
				response = joinRest(response, rest);
			}
			data = response; saved = {}; savedRefreshError = false; returning = null;
			if (!quiet && viewMode === 'month' && lastAnnouncedMonth !== monthLabel(date.slice(0, 7))) {
				lastAnnouncedMonth = monthLabel(date.slice(0, 7)); announcement = lastAnnouncedMonth;
			}
			return true;
		} catch (error) {
			if (!current()) return;
			if (refusedSelection(error, requestedSelection)) return;
			if (requestedSelection.kind === 'group' && (error as { code?: string })?.code === 'not_found' && workspaceGroups?.some(group => group.id === requestedSelection.id && group.kind === 'named')) {
				await refreshGroups(requestedSelection.id);
				return;
			}
			if (emptyGroup) { data = null; savedRefreshError = false; return true; }
			monthGrid?.cancelFocus(); loadError = true; loadRefused = !loadFailure('', error).retryable; return false;
		} finally {
			if (current()) {
				loading = false; updating = false;
				if (!overviewArrived) {
					overviewArrived = true;
					void homeOverview.arrive('/agenda');
				}
			}
		}
	}
	$effect(() => {
		const date = mode === 'month' ? `${month}-01` : day;
		const timeZone = zone;
		mode; authStore.user?.id; authStore.identityEpoch; selectionKey;
		const ready = place.arrived && (groupsReady || selection.kind === 'workspace');
		const focusScope = JSON.stringify([mode, timeZone, authStore.user?.id, authStore.identityEpoch, selectionKey]);
		untrack(() => {
			if (focusScope !== lastFocusScope) { monthGrid?.cancelFocus(); lastFocusScope = focusScope; }
			openedDay = null;
			clearDrag();
			if (ready) {
				// Another window than the one returned to starts at its own place.
				const scope = `${focusScope} ${date}`;
				if (!returning || returning.mode !== mode || returning.day !== selectedDay || (returningScope && returningScope !== scope)) dropPlace();
				returningScope = scope;
				void load(date, timeZone);
			}
			else { ticket++; wantRest = false; data = null; loading = true; updating = false; loadError = false; }
		});
	});
	const retryLoad = () => load(mode === 'month' ? `${month}-01` : day, zone, !!data);
	// Only the failed card reloads. A drag in progress is left alone and asked about again.
	onDestroy(reloadFailedOnRecovery({
		key: () => [mode, mode === 'month' ? month : day, zone, selectionKey].join('/'),
		loading: () => loading || updating || !!dragging,
		failed: () => loadError && !loadRefused && !savedRefreshError && !emptyGroup,
		load: retryLoad
	}));
	$effect(() => () => { ticket++; groupsTicket++; workspacesTicket++; dragSerial++; });
	// The window stopped at next_from: ask for the remainder and join it to what is shown.
	function joinRest(shown: AgendaResponse, rest: AgendaResponse): AgendaResponse {
		const seen = new Set(shown.entries.map(entryKey));
		const forecastKey = (row: AgendaForecast) => JSON.stringify([row.workspace, row.owner_username, row.schedule_id]);
		const forecastSeen = new Set((shown.forecasts ?? []).map(forecastKey));
		return {
			...shown, entries: [...shown.entries, ...rest.entries.filter(entry => !seen.has(entryKey(entry)))],
			window_complete: rest.window_complete, truncated: rest.truncated, next_from: rest.next_from, events_truncated: shown.events_truncated || rest.events_truncated,
			unavailable: [...(shown.unavailable ?? []), ...(rest.unavailable ?? [])], unexpanded: [...(shown.unexpanded ?? []), ...(rest.unexpanded ?? [])],
			forecasts: [...(shown.forecasts ?? []), ...(rest.forecasts ?? []).filter(row => !forecastSeen.has(forecastKey(row)))]
		};
	}
	async function loadRest() {
		const from = cursor;
		if (!from || loadingRest) return;
		wantRest = true;
		const mine = ticket;
		const sameIdentity = authStore.identityFence();
		const current = () => mine === ticket && sameIdentity();
		const { to } = windowOf(mode, day, zone);
		const requestedSelection = { ...selection };
		const requestScope = requestedSelection.kind === 'workspace' || requestedSelection.id !== 'all' || workspaceGroups ? requestedSelection : undefined;
		loadingRest = true; actionError = '';
		try {
			const rest = await api.getMyAgenda(from, to, zone, requestScope, ['completed'], 'omit');
			if (!current() || !data) return;
			data = joinRest(data, rest);
		} catch (error) {
			if (!current() || refusedSelection(error, requestedSelection)) return;
			actionError = 'Could not load the rest. Try again.';
		} finally {
			if (current()) loadingRest = false;
		}
	}
	function goToday() {
		clearDrag();
		const next = todayIn(zone);
		if (day === next) void load(day, zone);
		else selectedDay = next;
	}
	// A lapsed occurrence is history, and the one thing it still takes is being recorded as done.
	const lapsed = (entry: AgendaEntry) => entry.type === 'schedule' && entry.state === 'lapsed';
	function action(entry: AgendaEntry, state: AgendaAction) {
		if (pending[entryKey(entry)] || saved[entryKey(entry)] || !(canResolve(entry) || (lapsed(entry) && state === 'done'))) return;
		actionError = '';
		if (state === 'forecast') { forecastEntry = entry; return; }
		if (state === 'today') { if (canMove(entry)) void moveTarget(entry, targetOnDay(entry, todayIn(zone), zone)); return; }
		if (state === 'move' && !canMove(entry)) return;
		if (state === 'ack' && !canAcknowledge(entry)) return;
		if (state === 'move' || state === 'snooze') { dialogMode = state; dialogEntry = entry; if (state === 'move') void readRecurrence(entry); }
		else void resolve(entry, state);
	}
	// The agenda entry carries no recurrence, so the move dialog reads the schedule. A legacy row never offers series.
	async function readRecurrence(entry: AgendaEntry) {
		const serial = ++recurrenceSerial;
		recurrence = null;
		if (entry.roles_origin !== 'native' || !entry.workspace) return;
		const key = entryKey(entry);
		const sameIdentity = authStore.identityFence();
		try {
			const view = await api.getCommitment(entry.workspace, entry.item_ref);
			if (serial !== recurrenceSerial || !sameIdentity() || dialogMode !== 'move' || !dialogEntry || entryKey(dialogEntry) !== key) return;
			recurrence = { key, recurring: !!view.rrule?.trim() && view.roles?.roles_origin === 'native' };
		} catch { /* Unknown recurrence offers only this occurrence. */ }
	}
	// end: the caller confirmed ending the schedule of an open item. closeAs then closes the item with that value; dismiss ends and dismisses it from Outstanding in one write.
	async function resolve(entry: AgendaEntry, state: Exclude<ScheduleResolveState, 'move'>, until?: string, comment?: string, end?: { closeAs?: string; dismiss?: boolean }): Promise<boolean> {
		const key = entryKey(entry);
		const history = lapsed(entry) && state === 'done';
		if (pending[key] || saved[key] || !(canResolve(entry) || history)) return false;
		const sameIdentity = authStore.identityFence();
		pending = { ...pending, [key]: true };
		actionError = ''; announcement = '';
		let viewing = !history;
		try {
			// The outstanding occurrence is named by the instant the schedule holds now; a lapsed one by its own.
			let occurrenceAt = entry.at;
			let occurrenceKey = entry.occurrence_key;
			if (!history) {
				const view = await api.getCommitment(entry.workspace!, entry.item_ref);
				if (!sameIdentity()) return false;
				if (!outstandingMatches(entry, view) || !view.next_occurrence) {
					actionError = staleCopy;
					await load(day, zone, true);
					return false;
				}
				occurrenceAt = view.next_occurrence.at;
				occurrenceKey = view.occurrence_key ?? occurrenceKey;
			}
			viewing = false;
			const resolved = await api.resolveCommitment(entry.workspace!, entry.item_ref, {
				occurrence_at: occurrenceAt, state,
				...(until !== undefined ? { until } : {}),
				...(comment !== undefined ? { comment } : {}),
				...(end?.dismiss ? { dismiss_ended: true } : end ? { end_schedule: true } : {})
			});
			if (!sameIdentity()) return false;
			saved = { ...saved, [key]: true };
			if (dialogEntry && entryKey(dialogEntry) === key) dialogEntry = null;
			// end_schedule has no effect when a concurrent edit gave the schedule another
			// occurrence: only a resolution that ended it with the item open closes the item.
			const ended = resolved?.resolution?.item_still_open === true;
			// The schedule has ended; closing the item is a second write that can be refused on its own.
			let closeError = '';
			let itemClosed = false;
			if (ended && end?.closeAs !== undefined && endChoice) {
				try {
					await api.items.update(entry.workspace!, entry.item_ref, { fields_patch: { [endChoice.details.done_field]: end.closeAs } });
					itemClosed = true;
				} catch (error) {
					const message = (error as { message?: unknown })?.message;
					closeError = `The schedule has ended, but closing the item failed: ${typeof message === 'string' && message ? message : 'try again'}. It stays open in Outstanding.`;
				}
				if (!sameIdentity()) return false;
			}
			const [undo, refreshed] = await Promise.all([
				state !== 'ack' && !itemClosed
					? readUndo({ ...entry, occurrence_key: occurrenceKey }, sameIdentity, history ? 'history_done' : state) : undefined,
				load(day, zone, true)
			]);
			if (!sameIdentity()) return false;
			const success = (message: string) => succeed(message, undo ? { ...undo, label: 'Undo' } : undefined);
			if (closeError) actionError = closeError;
			if (refreshed === false) { savedRefreshError = true; loadError = false; }
			if (end && !ended && !resolved?.commitment?.ended_at) {
				const verb = state === 'skip' ? 'Occurrence skipped' : 'Occurrence marked done';
				success(end.closeAs !== undefined ? `${verb}. The schedule continues, so the item was not closed.` : `${verb}. The schedule continues.`);
			} else if (end && !ended) {
				// The schedule ended, but not with the item open: it was closed concurrently,
				// or its collection can no longer close it.
				success(`${state === 'skip' ? 'Occurrence skipped' : 'Occurrence marked done'}; the schedule has ended.`);
			} else if (end) {
				const verb = state === 'skip' ? 'Occurrence skipped' : 'Occurrence marked done';
				const dismissed = resolved?.resolution?.ended_dismissed === true;
				success(itemClosed ? `${verb}; the schedule has ended and the item is closed.` : dismissed ? `${verb}; the schedule has ended and was dismissed. The item stays open.` : `${verb}; the schedule has ended. The item stays open in Outstanding.`);
			} else {
				success({ done: 'Occurrence marked done.', skip: 'Occurrence skipped.', snooze: 'Occurrence snoozed.', ack: 'Acknowledged. The work stays outstanding.' }[state]);
			}
			return true;
		} catch (error) {
			if (!sameIdentity()) return false;
			const code = (error as { code?: string })?.code;
			// The last occurrence of an open item: nothing was written. Ask how to end it.
			if (code === 'item_still_open' && (state === 'done' || state === 'skip') && !end) {
				const details = (error as { details?: Partial<ItemStillOpenDetails> })?.details ?? {};
				endError = '';
				endChoice = { entry, comment, details: { state, occurrence_at: details.occurrence_at ?? '', done_field: details.done_field || 'status', item_status: details.item_status ?? '', close_options: details.close_options ?? [], ack_available: !!details.ack_available } };
				return false;
			}
			const stale = code === 'stale' || (viewing && code === 'not_found');
			// The alert this ack named was re-armed (snoozed or moved) before it landed: show the agenda as it is now.
			const notFired = state === 'ack' && code === 'not_fired';
			const forbidden = code === 'forbidden' || code === 'permission_denied';
			const message = (error as { message?: unknown })?.message;
			// The server's own sentence says who may skip before a hard deadline; the entry is unchanged, so no reload.
			const ownerRequired = code === 'deadline_owner_required' && typeof message === 'string' && message !== '';
			actionError = ownerRequired ? message : stale ? staleCopy : notFired ? notFiredCopy : forbidden ? permissionCopy : genericCopy;
			if (stale || notFired || forbidden) await load(day, zone, true);
			return false;
		} finally {
			if (sameIdentity()) pending = { ...pending, [key]: false };
		}
	}
	async function chooseEnd(choice: ScheduleEndChoice) {
		const asked = endChoice;
		if (!asked) return;
		const { entry, details, comment } = asked;
		endError = '';
		const done = choice.kind === 'ack'
			? await resolve(entry, 'ack')
			: await resolve(entry, details.state, undefined, comment, choice.kind === 'close' ? { closeAs: choice.value } : choice.kind === 'dismiss' ? { dismiss: true } : {});
		if (endChoice !== asked) return;
		if (done || actionError === staleCopy) endChoice = null;
		else { endError = actionError || genericCopy; actionError = ''; }
	}
	async function dismissEnded(row: AgendaWorkEntry) {
		const key = endedKey(row);
		if (pending[key] || !row.workspace) return;
		const sameIdentity = authStore.identityFence();
		pending = { ...pending, [key]: true };
		actionError = '';
		try {
			await api.dismissEndedCommitment(row.workspace, row.item_ref);
			if (!sameIdentity()) return;
			await load(day, zone, true);
			if (sameIdentity()) succeed(`Dismissed. ${row.item_ref} stays open.`);
		} catch (error) {
			if (!sameIdentity()) return;
			const code = (error as { code?: string })?.code;
			// It is live again (a timing edit revived it): show the agenda as it is now.
			if (code === 'not_ended' || code === 'not_found') { await load(day, zone, true); return; }
			actionError = code === 'forbidden' || code === 'permission_denied' ? permissionCopy : 'Could not dismiss this. Try again.';
		} finally {
			if (sameIdentity()) pending = { ...pending, [key]: false };
		}
	}
	// A move to the date the target already has changes nothing: the server returns no root change for it.
	const unchanged = (entry: AgendaEntry, to: string) => sameTarget(entry.roles?.target ?? entry.at, to, zone);
	function clearDrag() {
		dragSerial++; dragging = null; dragImpact = null; hoverDay = ''; dragCache.clear();
	}
	// A drag that ends (drop or dragend) runs the refetch a hint left owed; a drag start does not.
	function endDrag() {
		clearDrag();
		if (liveOwed) { liveOwed = false; void load(day, zone, true); }
	}
	function startDrag(entry: AgendaEntry, event: DragEvent) {
		if (!canMove(entry) || pending[entryKey(entry)] || saved[entryKey(entry)]) { event.preventDefault(); return; }
		clearDrag(); dragging = entry;
		if (event.dataTransfer) { event.dataTransfer.effectAllowed = 'move'; event.dataTransfer.setData('text/plain', entry.item_ref); }
	}
	async function loadTitles(entry: AgendaEntry, preview: CommitmentMoveResult) {
		const sameIdentity = authStore.identityFence();
		const ids = [...new Set([...preview.changes, ...(preview.violations ?? []), ...(preview.left_in_place ?? [])].filter(change => !change.root && !(change.item_id in linkedTitles)).map(change => change.item_id))];
		if (!ids.length) return;
		const titles = await Promise.all(ids.map(async id => {
			try { const item = await api.items.get(entry.workspace!, id); return [id, item.title || 'Linked item'] as const; }
			catch { return [id, 'Linked item'] as const; }
		}));
		if (sameIdentity()) linkedTitles = { ...linkedTitles, ...Object.fromEntries(titles) };
	}
	async function enterDay(date: string) {
		const entry = dragging;
		if (!entry) return;
		if (date === hoverDay) return; // dragenter also fires on children inside the same day
		if (unchanged(entry, targetOnDay(entry, date, zone))) { hoverDay = date; dragImpact = null; return; }
		const serial = dragSerial;
		const sameIdentity = authStore.identityFence();
		hoverDay = date; dragImpact = null;
		let cached = dragCache.get(date);
		if (!cached) {
			const to = targetOnDay(entry, date, zone);
			cached = { to, promise: api.previewCommitmentMove(entry.workspace!, entry.item_ref, { role: 'target', to }) };
			dragCache.set(date, cached);
		}
		try {
			const preview = await cached.promise;
			if (serial !== dragSerial || !sameIdentity() || hoverDay !== date) return;
			dragImpact = preview; void loadTitles(entry, preview);
		} catch { /* The drop flow reports preview errors without retrying this request. */ }
	}
	function dropDay(date: string) {
		const entry = dragging;
		if (!entry) return;
		hoverDay = date;
		const to = targetOnDay(entry, date, zone);
		if (!unchanged(entry, to)) void moveTarget(entry, to);
		endDrag();
	}
	async function moveError(error: unknown, series?: boolean) {
		const code = (error as { code?: string })?.code;
		const details = (error as { details?: { field?: unknown; code?: unknown } })?.details;
		if (series && code === 'validation_error' && details?.field === 'to' && details?.code === 'range') { actionError = seriesRangeCopy(error); return; }
		const stale = code === 'commitment_changed' || code === 'stale';
		const forbidden = code === 'forbidden' || code === 'permission_denied' || code === 'link_edit_required';
		const message = (error as { message?: unknown })?.message;
		const serverMessage = ['deadline_approval_required', 'deadline_owner_required', 'schedule_linked', 'target_after_deadline'].includes(code ?? '') && typeof message === 'string' && message.trim();
		actionError = stale ? staleCopy : forbidden ? permissionCopy : serverMessage ? message as string : genericCopy;
		if (stale || forbidden) { dialogEntry = null; review = null; await load(day, zone, true); }
	}
	async function focusMoved(entry: AgendaEntry) {
		await tick();
		const button = [...document.querySelectorAll<HTMLButtonElement>('button[data-agenda-actions]')].find(button => button.dataset.agendaActions === entry.item_ref && button.dataset.workspace === entry.workspace && button.dataset.owner === entry.owner_username);
		(button && !button.disabled ? button : periodHeading)?.focus();
	}
	async function commitTarget(entry: AgendaEntry, to: string, preview: CommitmentMoveResult, sameIdentity: () => boolean, reason?: string, acknowledge?: boolean, confirmPastDeadline?: boolean, scope?: 'series') {
		if (!sameIdentity()) return;
		const key = entryKey(entry);
		const series = scope === 'series';
		const reviewed = review && entryKey(review.entry) === key;
		if (reviewed) committing = true;
		try {
			const moved = await api.moveCommitment(entry.workspace!, entry.item_ref, { role: 'target', to, revision: preview.revision, ...(reason ? { reason } : {}), ...(acknowledge ? { acknowledge_violations: true } : {}), ...(preview.past_deadline && confirmPastDeadline ? { confirm_past_deadline: true } : {}), ...(series ? { scope: 'series' as const } : {}) });
			if (!sameIdentity()) return;
			saved = { ...saved, [key]: true };
			if (dialogEntry && entryKey(dialogEntry) === key) dialogEntry = null;
			if (review && entryKey(review.entry) === key) review = null;
			const [undo, refreshed] = await Promise.all([
				// A series move has no undo: it records no reopen checkpoint.
				!series && moved.changes.some(change => change.root) ? readUndo(entry, sameIdentity, 'move') : undefined,
				load(day, zone, true)
			]);
			if (!sameIdentity()) return;
			if (refreshed === false) { savedRefreshError = true; loadError = false; }
			succeed(series ? `This and future occurrences moved to ${dateTime(to, zone, isAllDay(entry))}. Their reminders follow the target.` : `Occurrence moved to ${dateTime(to, zone, isAllDay(entry))}. Its reminder follows the target.`, undo ? { ...undo, label: 'Undo' } : undefined);
			pending = { ...pending, [key]: false };
			await focusMoved(entry);
		} catch (error) {
			if (sameIdentity()) {
				await moveError(error, series);
				if ((error as { code?: string })?.code === 'target_after_deadline') {
					try {
						const fresh = await api.previewCommitmentMove(entry.workspace!, entry.item_ref, { role: 'target', to, ...(reason ? { reason } : {}), ...(series ? { scope: 'series' as const } : {}) });
						if (!sameIdentity()) return;
						dialogEntry = null;
						review = { entry, to, preview: fresh, reason, sameIdentity, scope };
						void loadTitles(entry, fresh);
					} catch (previewError) { if (sameIdentity()) await moveError(previewError, series); }
				}
			}
		} finally {
			if (sameIdentity()) { if (reviewed) committing = false; pending = { ...pending, [key]: false }; }
		}
	}
	// scope 'series' moves this and future occurrences; only the move dialog passes it. Drag and Bring to today never do.
	async function moveTarget(entry: AgendaEntry, to: string, reason?: string, scope?: 'series') {
		const key = entryKey(entry);
		if (!canMove(entry) || pending[key] || saved[key] || review) return;
		if (unchanged(entry, to)) { if (dialogEntry && entryKey(dialogEntry) === key) dialogEntry = null; return; }
		const sameIdentity = authStore.identityFence();
		const series = scope === 'series';
		// The drag cache holds occurrence previews, whose revision a series apply refuses.
		const cached = !series && dragging && entryKey(dragging) === key ? dragCache.get(hoverDay) : undefined;
		pending = { ...pending, [key]: true }; actionError = ''; announcement = '';
		let reviewing = false;
		try {
			const preview = await (cached?.to === to ? cached.promise : api.previewCommitmentMove(entry.workspace!, entry.item_ref, { role: 'target', to, ...(reason ? { reason } : {}), ...(series ? { scope: 'series' as const } : {}) }));
			if (!sameIdentity()) return;
			const root = preview.changes.find(change => change.root);
			if (!root?.from || !unchanged(entry, root.from)) {
				actionError = staleCopy; dialogEntry = null; await load(day, zone, true); return;
			}
			if (preview.renegotiates_deadline || preview.violations?.length || preview.past_deadline) {
				if (openedDay) { openedDay = null; await tick(); if (!sameIdentity()) return; }
				dialogEntry = null;
				review = { entry, to, preview, reason, sameIdentity, scope }; reviewing = true;
				void loadTitles(entry, preview);
			} else await commitTarget(entry, to, preview, sameIdentity, reason, undefined, undefined, scope);
		} catch (error) {
			if (sameIdentity()) await moveError(error, series);
		} finally {
			if (sameIdentity() && !reviewing) pending = { ...pending, [key]: false };
		}
	}
	function cancelReview() {
		if (!review || committing) return;
		pending = { ...pending, [entryKey(review.entry)]: false }; review = null; actionError = '';
	}
</script>

<svelte:head><title>Agenda</title></svelte:head>
<svelte:window onkeydown={event => { if (dragging && event.key === 'Escape') clearDrag(); }} />

<div class="console-row">
<!-- svelte-ignore a11y_no_static_element_interactions -->
<!-- svelte-ignore a11y_click_events_have_key_events -->
<div class="console-column" inert={paneOverlay.mobileOverlayActive}
	onclick={(e) => { if (!(e.target as Element).closest('dialog')) paneHost?.dismissOnBackgroundClick(e); }}>
<div class="console-content">
{#if place.arrived}
{#key `${authStore.user?.id}:${authStore.identityEpoch}`}
<AgendaToolbar {audience} {counts} onaudience={setAudience} {mode} period={periodLabel} {zone} {mobile} groups={workspaceGroups} {selection} workspaces={listedWorkspaces} {workspaceLabel} {workspacesLoading} {workspacesError} onretryworkspaces={loadWorkspaces} onretrygroups={() => refreshGroups()} onworkspace={setWorkspace} {showCompleted} bind:heading={periodHeading}
	onmode={setMode} onmove={movePeriod} ontoday={goToday} ongroup={setGroup} onmanage={() => manageGroups = {}} onshowcompleted={setShowCompleted} />
{/key}

<div class="sr-only" role="status" aria-live="polite" aria-atomic="true">{status}</div>
<div class="progress" class:busy={updating || loadingRest} aria-hidden="true"></div>

{#snippet failed()}
	<div class="card state" role="alert">
		<h3>Could not load this {mode}</h3>
		<p>The server did not answer.</p>
		<div class="acts">
			<Button variant="primary" onclick={retryLoad}>Try again</Button>
			{#if mode === 'month' ? month !== today.slice(0, 7) : day !== today}<Button variant="ghost" onclick={goToday}>Back to this {mode}</Button>{/if}
		</div>
	</div>
{/snippet}

{#if !emptyGroup}
	{#if savedRefreshError}
		<div class="notice info">
			<span>Saved. Could not refresh the view.</span><span class="spacer"></span>
			<Button size="sm" onclick={() => load(day, zone, true)}>Try again</Button>
		</div>
	{/if}
	{#if incomplete}
		<div class="notice">
			{#if cursor && nextDay}
				<span><b>Showing entries up to {longDay(nextDay, 'short')}.</b> This {mode} has more than the agenda can load at once.</span><span class="spacer"></span>
				<Button size="sm" disabled={loadingRest} onclick={loadRest}>Load the rest</Button>
			{:else if data?.window_complete === false || data?.truncated}
				<span>Too much to load at once. Choose a smaller range, a workspace, or a workspace group.</span>
			{:else}
				<span>Some schedules could not be shown.</span>
			{/if}
		</div>
	{/if}
	{#if showCompleted && data?.events_truncated}
		<div class="notice info">
			<span>Some completed items in this {mode} aren't shown.</span>
		</div>
	{/if}
	{#if hiddenCompleted}
		<div class="notice info">
			<span>Completed work is hidden.</span><span class="spacer"></span>
			<Button size="sm" variant="ghost" onclick={() => setShowCompleted(true)}>Show it</Button>
		</div>
	{/if}
{/if}

{#if emptyGroup}
	<EmptyState title="No workspaces in this group." message="Add a workspace to see its commitments here.">
		{#snippet actions()}<Button variant="primary" onclick={() => manageGroups = { edit: selection.id }}>Add workspaces</Button>{/snippet}
	</EmptyState>
{:else if mode === 'month'}
	{#if loadError && !savedRefreshError}{@render failed()}{/if}
	<div class="month-scroll">
	<MonthGrid bind:this={monthGrid} {month} today={todayIn(zone)} selected={day} {mobile} loaded={data}
		cellLabel={monthCellLabel} heading={longDay} summary={(date) => dayIncomplete(date) ? 'Not fully loaded' : daySummary(monthDays.get(date) ?? [])}
		count={monthCount} empty={(date) => !dayIncomplete(date) && !monthDays.get(date)?.length && !monthCompleted.get(date)?.length && !monthAttentionCounts.get(date)}
		onopen={openDay} onchoose={(date) => selectedDay = date}>
		{#snippet cell(date: string, phone: boolean)}
			{#if monthAttentionCounts.get(date)}<span class="month-attention">{monthAttentionLabel(monthAttentionCounts.get(date)!)}</span>{/if}
			{#if phone}
				<!-- The phone month is the week's list: every entry of the day, with its actions. -->
				{#if monthDays.get(date)?.length || monthCompleted.get(date)?.length}
					<ul class="card month-day">
						{#each monthDays.get(date) ?? [] as entry (entryKey(entry))}
							<AgendaRow {audience} {isAgent} {entry} {zone} {now} compact pending={pending[entryKey(entry)]} saved={saved[entryKey(entry)]} onaction={action} onopenitem={openInPane} />
						{/each}
						<AgendaCompleted {audience} {isAgent} completed={monthCompleted.get(date) ?? []} partial={completedPartial} {zone} {now} compact onaction={action} onopenitem={openInPane} />
					</ul>
				{/if}
			{:else}
				{#each (monthRows.get(date) ?? []).slice(0, 3) as row (row.key)}
					{@const audienceEntry = monthEntries.find(entry => entryKey(entry) === row.key)}
					<CalendarEntry {audience} {isAgent} {audienceEntry} {row} {zone} preview keyboard={false} onopen={monthOpener(audienceEntry)} />
				{/each}
				{#if (monthRows.get(date)?.length ?? 0) > 3}<button class="more" tabindex="-1" onclick={() => openDay(date)}>+{monthRows.get(date)!.length - 3} more</button>{/if}
			{/if}
			{#if dayIncomplete(date)}<p class="incomplete-day">Not fully loaded</p>{/if}
		{/snippet}
	</MonthGrid>
	</div>
	{#if nothing}
		{#if selection.kind === 'workspace'}
			<p class="quiet-note">No commitments or dated items in “{selectedScopeName}” this month.</p>
			<Button onclick={() => setGroup('all')}>Show all workspaces</Button>
		{:else}<p class="quiet-note">No entries this month.</p>{/if}
	{/if}
	<AgendaDayDialog {audience} {isAgent} day={openedDay} today={todayIn(zone)} entries={openedDay ? monthDays.get(openedDay) ?? [] : []} completed={openedDay ? monthCompleted.get(openedDay) ?? [] : []} {completedPartial} {zone} {now} {mobile}
		incomplete={!!openedDay && dayIncomplete(openedDay)} error={actionError} {pending} {saved} onclose={() => openedDay = null} onaction={dayAction} onopenitem={openInPane} />
	{#if data && !(loadError && !savedRefreshError)}<div class="card below"><WeekSummary range="month" {data} {today} counts={countsState} /></div>{/if}
{:else}
	{@const switching = mobile && mode === 'week'}
	{@const schedule = !switching || surface === 'agenda'}
	{#if switching}
		<div class="surface-switch">
			<SegmentedControl mode="tablist" label="Show" fill value={surface} onchange={setSurface}
				options={[
					{ value: 'agenda', label: 'Schedule', id: `${surfaceId}-tab-agenda`, controls: `${surfaceId}-surface` },
					{ value: 'list', label: 'Outstanding', count: data ? `${data.priority_list.length}${data.priority_list_complete ? '' : '+'}` : undefined, id: `${surfaceId}-tab-list`, controls: `${surfaceId}-surface` }
				]} />
		</div>
	{/if}
	<!-- On a phone in Week range this is the one panel the two tabs show; elsewhere it is a plain wrapper. -->
	<div id={`${surfaceId}-surface`} role={switching ? 'tabpanel' : undefined} aria-labelledby={switching ? `${surfaceId}-tab-${surface}` : undefined}>
		{#if schedule}
			<AgendaWeekStrip days={stripDays} {today} selected={mode === 'day' ? day : undefined} {entries} loadState={stripLoad} markers={markerCounts} {zone} {now} compact={mobile}
				{dragging} {hoverDay} onselect={pickDay} onswipe={swipeWeek} onenter={enterDay} ondrop={dropDay} />
		{/if}
		<div class="layout">
			{#if schedule}
				<div class="main" aria-busy={loading ? 'true' : undefined}>
					{#if loading}
						{#each [[62, 48, 55], [70, 44, 58, 50], [52, 66]] as rows, index (index)}
							<div class="skeleton" aria-hidden="true">
								<i class="bar head"></i>
								<div class="card">{#each rows as width, at (at)}<div class="sk"><i class="bar"></i><i class="dot"></i><i class="bar" style:width={`${width}%`}></i><i class="bar"></i></div>{/each}</div>
							</div>
						{/each}
					{:else if loadError && !savedRefreshError}
						{@render failed()}
					{:else if nothing}
						<div class="card">
							<EmptyState icon="📅" title={`Nothing scheduled for ${mode === 'week' ? weekLabel(day) : longDay(day)}`}
								message={`No commitments or dated items${selectedScopeName ? ` in “${selectedScopeName}”` : ''} this ${mode}.`}>
								{#snippet actions()}
									{#if selectedScopeName}<Button onclick={() => setGroup('all')}>Show all workspaces</Button>{/if}
								{/snippet}
							</EmptyState>
						</div>
					{:else if data && (entries.length > 0 || attention.length > 0 || hasMarkers)}
						{#if attention.length}<AgendaAttention {audience} {isAgent} items={attention} {zone} {now} {pending} {saved} compact={mobile} onaction={action} onopenitem={openInPane} />{/if}
						{#each listDays as date (date)}
							<AgendaDayGroup {audience} {isAgent} {completedPartial} day={date} {today} entries={dayRows(date).filter(entry => !lifted.has(entryKey(entry)))} lifted={dayRows(date).filter(entry => lifted.has(entryKey(entry))).length} summary={summary(date)}
								deadlines={dayMarkers(date)?.deadlines} forecasts={dayMarkers(date)?.forecasts} {zone} {now} complete={!dayIncomplete(date)}
								{pending} {saved} compact={mobile} movable={mode === 'week' && !mobile} {dragging} hover={hoverDay === date} impact={dragImpact} titles={linkedTitles}
								onaction={action} onopenitem={openInPane} ondragstart={startDrag} ondragend={endDrag} onenter={enterDay} ondrop={dropDay} />
						{/each}
					{/if}
					{#if dragNote && !mobile}
						<div class="dragbar">
							<span class="what"><b>{dragNote.headline}</b>{#if dragNote.detail}{' '}{dragNote.detail}{/if}</span>
							{#if dragNote.review}<span class="review">Review needed: this move changes a hard deadline.</span>{/if}
							<span class="esc"><kbd>Esc</kbd> to cancel</span>
						</div>
					{/if}
				</div>
			{/if}
			<!-- On a phone in Week range the rail is the Outstanding surface; the schedule surface is the schedule alone. -->
			{#if !switching || surface === 'list'}
				<aside class="rail" class:single={mode === 'day'}>
					{#if loading}
						{#each (mode === 'week' ? [[70, 52], [64, 80, 58, 72]] : [[70, 52]]) as rows, index (index)}
							<div class="card rail-skeleton" aria-hidden="true">
								<i class="bar head"></i>
								{#each rows as width, at (at)}<i class="bar" style:width={`${width}%`}></i>{/each}
							</div>
						{/each}
					{:else if loadError && !savedRefreshError}
						<div class="card rail-note">Not loaded.</div>
					{:else if data}
						<div class="card"><WeekSummary range={mode} {data} {today} counts={countsState} /></div>
						{#if mode === 'week'}<div class="card"><OutstandingPanel {data} {zone} {now} {pending} {saved} compact={mobile} onaction={action} onopenitem={openInPane} ondismiss={dismissEnded} bind:tab={outstandingTab} bind:all={outstandingAll} /></div>{/if}
					{/if}
				</aside>
			{/if}
		</div>
	</div>
{/if}
{/if}
</div>
</div>
<HomePaneHost bind:this={paneHost} fallbackFocus={() => periodHeading ?? null} />
</div>

{#if manageGroups && workspaceGroups}
	<WorkspaceGroupsDialog groups={workspaceGroups} {workspaces} {mobile} initialEdit={manageGroups.edit} onclose={() => manageGroups = null} onchanged={refreshGroups} />
{/if}
<ForecastDialog open={!!forecastEntry} entry={forecastEntry} {zone} {mobile} {permissionCopy}
	onclose={() => forecastEntry = null}
	onsaved={() => { forecastEntry = null; void load(day, zone, true); }} />
<ResolveOccurrenceDialog open={!!dialogEntry} mode={dialogMode} entry={dialogEntry} {zone} {mobile} recurring={dialogRecurring}
	pending={dialogEntry ? !!pending[entryKey(dialogEntry)] : false} error={actionError}
	onclose={() => dialogEntry = null}
	onsubmit={(until, comment, scope) => { if (dialogEntry) { if (dialogMode === 'move') void moveTarget(dialogEntry, until, comment || undefined, scope); else void resolve(dialogEntry, 'snooze', until, comment); } }} />
<ScheduleEndDialog open={!!endChoice} entry={endChoice?.entry ?? null} details={endChoice?.details ?? null} {mobile}
	pending={endChoice ? !!pending[entryKey(endChoice.entry)] : false} error={endError}
	onclose={() => { endChoice = null; endError = ''; }}
	onchoose={choice => void chooseEnd(choice)} />
{#if review}
	<MoveImpactDialog entry={review.entry} preview={review.preview} {zone} {mobile} titles={linkedTitles} initialReason={review.reason}
		pending={committing} error={actionError} onclose={cancelReview}
		onsubmit={(reason, acknowledge, confirmPastDeadline) => { if (review && !committing) void commitTarget(review.entry, review.to, review.preview, review.sameIdentity, reason, acknowledge, confirmPastDeadline, review.scope); }} />
{/if}

<style>
	.month-attention { display: block; font-size: calc(11px * var(--text-scale, 1)); color: var(--accent-red); padding: 0 4px; }
	.more { font: inherit; color: var(--text-secondary); border: 0; background: transparent; cursor: pointer; border-radius: 4px; text-align: left; font-size: calc(11.5px * var(--text-scale, 1)); font-weight: 600; padding: 1px 4px; }
	.month-day { list-style: none; margin: 0; padding: 0; overflow: hidden; }
	.month-day > :global(* + *) { border-top: 1px solid var(--border-subtle); }
	.more:hover { background: var(--bg-hover); }
	.more:focus-visible { outline: 2px solid var(--accent-primary); outline-offset: -2px; }
	.incomplete-day { color: var(--text-secondary); font-size: calc(11px * var(--text-scale, 1)); margin: 0; padding: 0 4px; }
	@media (pointer: coarse) { .more { min-height: 44px; min-width: 44px; } }

	/* A quiet reload keeps the content and runs a thin line under the toolbar. */
	.progress { height: 2px; margin-top: calc(-1 * var(--space-4)); border-radius: 1px; overflow: hidden; }
	.progress.busy { background: linear-gradient(90deg, transparent, var(--accent-primary), transparent) 0 0 / 40% 100% no-repeat; animation: slide 1.2s linear infinite; }
	@keyframes slide { from { background-position: -40% 0; } to { background-position: 140% 0; } }
	@media (prefers-reduced-motion: reduce) { .progress.busy { animation: none; background: var(--accent-primary); opacity: 0.5; } }

	.layout { display: grid; grid-template-columns: minmax(0, 1fr) 340px; gap: var(--space-6); margin-top: var(--space-5); align-items: start; }
	.main { min-width: 0; }
	/* Sticky, so a rail taller than the window scrolls inside itself; otherwise its lower rows are reachable only at the page end. */
	.rail { display: flex; flex-direction: column; gap: var(--space-4); min-width: 0; position: sticky; top: var(--space-4); max-height: calc(100vh - 2 * var(--space-4)); overflow-y: auto; overscroll-behavior: contain; }
	.card { background: var(--card-bg); border: 1px solid var(--card-border); border-radius: var(--radius-lg); box-shadow: var(--shadow-card); }
	.card.below { margin-top: var(--space-5); max-width: 420px; }
	.rail .card { min-width: 0; }
	.rail-note { padding: var(--space-4); color: var(--text-muted); font-size: calc(13px * var(--text-scale, 1)); }
	.rail-skeleton { display: grid; gap: 12px; padding: var(--space-4); }
	.rail-skeleton .bar.head { margin: 0 0 2px; width: 90px; }
	.surface-switch { margin-top: var(--space-2); }
	.quiet-note { color: var(--text-secondary); font-size: calc(13px * var(--text-scale, 1)); margin: var(--space-3) 0; }

	.notice { display: flex; align-items: center; flex-wrap: wrap; gap: var(--space-2) var(--space-3); margin-top: var(--space-4); padding: 10px var(--space-4); border: 1px solid color-mix(in srgb, var(--accent-amber) 45%, transparent); border-radius: var(--radius); background: color-mix(in srgb, var(--accent-amber) 10%, transparent); font-size: calc(13px * var(--text-scale, 1)); }
	.notice.info { border-color: var(--border); background: var(--bg-secondary); }
	.spacer { flex: 1; }

	.state { padding: var(--space-10) var(--space-6); text-align: center; color: var(--text-secondary); }
	.state h3 { margin: 0 0 4px; font-size: calc(15px * var(--text-scale, 1)); color: var(--text-primary); }
	.state p { margin: 0; }
	.acts { display: flex; flex-wrap: wrap; justify-content: center; gap: var(--space-2); margin-top: var(--space-4); }

	.skeleton { margin-bottom: var(--space-5); }
	.bar, .dot { display: block; height: 10px; border-radius: 5px; background: var(--bg-tertiary); }
	.bar.head { width: 120px; height: 12px; margin: 0 0 12px 4px; }
	.dot { width: 16px; height: 16px; border-radius: 50%; }
	.sk { display: grid; grid-template-columns: 64px 20px 1fr 90px; align-items: center; column-gap: var(--space-3); padding: 14px var(--space-4); }
	.sk + .sk { border-top: 1px solid var(--border-subtle); }
	.sk .bar:first-child { width: 36px; }

	.dragbar { position: sticky; bottom: var(--space-4); z-index: 2; display: flex; align-items: center; gap: var(--space-3); margin-top: var(--space-4); padding: 10px var(--space-4); border: 1px solid var(--accent-primary); border-radius: var(--radius); background: var(--bg-raised); box-shadow: var(--shadow-lg); font-size: calc(13px * var(--text-scale, 1)); }
	.dragbar .what { flex: 1; min-width: 0; }
	.dragbar b { font-weight: 600; }
	.dragbar .review { color: var(--accent-red); font-weight: 600; }
	.dragbar .esc { color: var(--text-muted); white-space: nowrap; }
	kbd { font-family: var(--font-mono); font-size: calc(11px * var(--text-scale, 1)); padding: 1px 5px; border: 1px solid var(--border); border-radius: 4px; }

	/* The dock can leave less room than the viewport suggests. Keep all seven
	   days reachable without squeezing the titles out of the month chips. */
	:global(.console-main.split) .month-scroll { overflow-x: auto; }
	:global(.console-main.split) .month-scroll :global(.month-grid) { min-width: 49rem; }
	:global(.console-main.split) .layout { grid-template-columns: minmax(0, 1fr); gap: var(--space-4); }
	:global(.console-main.split) .rail {
		position: static; max-height: none; overflow: visible; display: grid;
		grid-template-columns: repeat(auto-fit, minmax(min(100%, 320px), 1fr)); align-items: start;
	}
	:global(.console-main.split) .rail.single { max-width: 420px; }
	@media (max-width: 1099px) {
		.layout { grid-template-columns: minmax(0, 1fr); gap: var(--space-4); }
		.rail { position: static; max-height: none; overflow: visible; display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); align-items: start; }
		.rail.single { grid-template-columns: minmax(0, 1fr); max-width: 420px; }
	}
	@media (max-width: 768px) {
		/* The rail is in normal flow at phone widths; .main-content reserves the
		   day list, rail and month view together. The drag bar is desktop-only. */
		.layout { margin-top: var(--space-4); }
		.rail, .rail.single { grid-template-columns: minmax(0, 1fr); max-width: none; }
		.card.below { max-width: none; }
		.sk { grid-template-columns: 18px 1fr 60px; }
		.sk .bar:first-child { display: none; }
	}
</style>
