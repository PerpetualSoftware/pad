import type { CalendarRow } from './monthGrid';
import type { AcknowledgedBy, AgendaForecast, AgendaEntry, AgendaWorkEntry, CommitmentForecastSummary, CommitmentRoles } from '#lib/types/index.ts';

const DAY = 86_400_000;
export const completedPreferencePrefix = 'pad-agenda-completed:';

function wallFormatter(zone: string) {
	return new Intl.DateTimeFormat('en-CA', { timeZone: zone, year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23' });
}

function wallText(format: Intl.DateTimeFormat, instant: number): string {
	const parts = Object.fromEntries(format.formatToParts(instant).map(p => [p.type, p.value]));
	return `${parts.year}-${parts.month}-${parts.day}T${parts.hour}:${parts.minute}:${parts.second}`;
}

export function todayIn(zone: string, now = new Date(Date.now())): string {
	return wallText(wallFormatter(zone), now.getTime()).slice(0, 10);
}

export function shiftDay(dateISO: string, days: number): string {
	const date = new Date(`${dateISO}T00:00:00Z`);
	date.setUTCDate(date.getUTCDate() + days);
	return date.toISOString().slice(0, 10);
}

/** Resolve a wall using nearby zone offsets: earlier on a fold, forward on a gap. */
export function wallToInstant(wall: string, zone: string): string {
	if (!/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(:\d{2})?$/.test(wall)) throw new RangeError('Invalid wall time');
	const normalized = wall.length === 16 ? `${wall}:00` : wall;
	const target = Date.parse(`${normalized}Z`);
	if (!Number.isFinite(target) || new Date(target).toISOString().slice(0, 19) !== normalized) throw new RangeError('Invalid wall time');
	const format = wallFormatter(zone);
	const offsets = new Set<number>();
	for (let hours = -48; hours <= 48; hours += 12) {
		const sample = target + hours * 3_600_000;
		offsets.add(Date.parse(`${wallText(format, sample)}Z`) - sample);
	}
	const candidates = [...offsets].map(offset => target - offset).sort((a, b) => a - b);
	const exact = candidates.find(candidate => wallText(format, candidate) === normalized);
	if (exact !== undefined) return new Date(exact).toISOString();
	const forward = candidates.map(instant => ({ instant, wall: wallText(format, instant) }))
		.filter(candidate => candidate.wall > normalized).sort((a, b) => a.wall.localeCompare(b.wall) || a.instant - b.instant)[0];
	if (!forward) throw new RangeError('Invalid wall time');
	return new Date(forward.instant).toISOString();
}

function startOfDay(day: string, zone: string): string {
	const format = wallFormatter(zone);
	const candidate = Date.parse(wallToInstant(`${day}T00:00`, zone));
	if (wallText(format, candidate) === `${day}T00:00:00`) return new Date(candidate).toISOString();
	// A midnight gap starts the day at its first valid instant, even if the gap began yesterday.
	let lo = candidate - 2 * DAY;
	let hi = candidate;
	while (hi - lo > 1) {
		const mid = Math.floor((hi + lo) / 2);
		if (wallText(format, mid).slice(0, 10) < day) lo = mid;
		else hi = mid;
	}
	return new Date(hi).toISOString();
}

export function dayWindow(dateISO: string, zone: string): { from: string; to: string } {
	return { from: startOfDay(dateISO, zone), to: startOfDay(shiftDay(dateISO, 1), zone) };
}

export function localTime(at: string, zone: string): string {
	return new Intl.DateTimeFormat('en-GB', { timeZone: zone, hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }).format(new Date(at));
}

export function localDate(at: string, zone: string): string {
	return new Intl.DateTimeFormat('en-US', { timeZone: zone, year: 'numeric', month: 'long', day: 'numeric' }).format(new Date(at));
}

export function dayLabel(day: string): string {
	return localDate(`${day}T12:00:00Z`, 'UTC');
}

/** A day as a heading: "Thursday 12 November", or "Thu 12 Nov" with both parts short. It never carries the year. */
export function longDay(day: string, weekday: 'long' | 'short' = 'long', month: 'long' | 'short' = 'long'): string {
	const parts = new Intl.DateTimeFormat('en-GB', { timeZone: 'UTC', weekday, day: 'numeric', month }).formatToParts(new Date(`${day}T12:00:00Z`));
	const part = (type: string) => parts.find(p => p.type === type)?.value;
	return `${part('weekday')} ${part('day')} ${part('month')}`;
}

export function instantPreview(at: string, zone: string): string {
	const offset = new Intl.DateTimeFormat('en-US', { timeZone: zone, timeZoneName: 'longOffset' }).formatToParts(new Date(at)).find(p => p.type === 'timeZoneName')?.value;
	return `Will be ${localDate(at, zone)}, ${localTime(at, zone)} (${offset})`;
}

export function isAllDay(entry: AgendaEntry): boolean {
	return entry.type === 'schedule' ? entry.all_day === true : entry.type === 'date' && /^\d{4}-\d{2}-\d{2}$/.test(entry.date ?? '');
}

/** A completed entry: a record of work finished, never a commitment row. */
export function isCompleted(entry: AgendaEntry): boolean {
	return entry.type === 'completed';
}

/** What the agenda shows of a response: never its created entries, and its completed ones only when asked for. */
export function filterEntries(entries: AgendaEntry[], showCompleted: boolean): AgendaEntry[] {
	return entries.filter(entry => entry.type !== 'created' && (showCompleted || !isCompleted(entry)));
}

export function groupEntries(entries: AgendaEntry[]): { day: string; entries: AgendaEntry[] }[] {
	const groups = new Map<string, AgendaEntry[]>();
	for (const entry of entries) {
		const group = groups.get(entry.day) ?? [];
		group.push(entry);
		groups.set(entry.day, group);
	}
	return [...groups].sort(([a], [b]) => a.localeCompare(b)).map(([day, rows]) => ({
		day, entries: [...rows.filter(isAllDay), ...rows.filter(row => !isAllDay(row))]
	}));
}

export function entryKey(entry: AgendaEntry): string {
	return `${entry.type}|${entry.workspace}|${entry.owner_username}|${entry.item_ref}|${entry.schedule_id ?? entry.field ?? ''}|${entry.at}`;
}

/**
 * Whether the schedule's outstanding occurrence is the one this entry shows, so
 * resolving `next.at` acts on the occurrence the user clicked. A pinned
 * occurrence's key carries the instant it is read at, so two occurrences that
 * share a wall time (a DST fall-back hour) stay distinct.
 */
export function outstandingMatches(
	entry: Pick<AgendaEntry, 'wall' | 'occurrence_key'>,
	view: { ended_at?: string | null; next_occurrence?: { at: string; wall?: string } | null }
): boolean {
	const next = view.next_occurrence;
	if (view.ended_at || !next || !entry.wall || next.wall !== entry.wall) return false;
	const keyAt = entry.occurrence_key?.includes('|') ? entry.occurrence_key.split('|')[0] : '';
	return !keyAt || Date.parse(keyAt) === Date.parse(next.at);
}

export function entryHref(entry: AgendaEntry): string | null {
	const parts = [entry.owner_username, entry.workspace, entry.collection, entry.item_ref];
	return parts.every(Boolean) ? `/${parts.map(part => encodeURIComponent(part!)).join('/')}` : null;
}

/**
 * An open occurrence: still owed work. Acknowledged is open too: it was seen and no longer
 * alerts, but nothing about it is done.
 */
export function isOpenState(state: string | null | undefined): state is 'outstanding' | 'acknowledged' {
	return state === 'outstanding' || state === 'acknowledged';
}

export function canResolve(entry: AgendaEntry): boolean {
	return entry.type === 'schedule' && isOpenState(entry.state);
}

/** Only an occurrence whose reminder has fired has an alert to acknowledge. */
export function canAcknowledge(entry: AgendaEntry): boolean {
	return entry.type === 'schedule' && entry.state === 'outstanding' && entry.fired === true;
}

/** Help text for the Acknowledge action. */
export const ACKNOWLEDGE_HELP = 'Silences this occurrence for everyone. The work stays owed.';

/** "Acknowledged by Alex (builder, agent) · Thu 5, 09:15": who acknowledged it and when. */
export function acknowledgedText(at: string | undefined, by: AcknowledgedBy | undefined, zone: string, now = new Date(Date.now())): string {
	const name = by?.name || 'unknown user';
	const agent = by?.actor === 'agent' ? ` (${by.agent_name ? `${by.agent_name}, ` : ''}agent)` : '';
	return `Acknowledged by ${name}${agent}${at ? ` · ${shortRoleDate(at, zone, now)}` : ''}`;
}

/** A series move refused with validation_error {field:"to",code:"range"}: the server's message as a sentence, else our own. */
export function seriesRangeCopy(error: unknown): string {
	const message = (error as { message?: unknown })?.message;
	const text = typeof message === 'string' ? message.trim() : '';
	if (!text) return 'This and future occurrences cannot move past the hard deadline.';
	const sentence = text[0].toUpperCase() + text.slice(1);
	return /[.!?]$/.test(sentence) ? sentence : `${sentence}.`;
}

export function canMove(entry: AgendaEntry): boolean {
	return canResolve(entry) && !(entry.roles?.deadline != null && entry.roles_origin !== 'native');
}

export type OccurrenceState = NonNullable<AgendaEntry['state']>;

/** The shape StateMark draws for a state. Colour follows the shape, not the chip tone. */
export type StateMarkShape = 'ring' | 'ring-thin' | 'ring-dashed' | 'check' | 'dash' | 'arrow' | 'cross';

export interface OccurrenceStateRow {
	/** Text for chips and the accessible name of the mark. */
	label: string;
	/** Chip colour, as an app.css custom property name. */
	tone: `--${string}`;
	mark: StateMarkShape;
}

/** The one table of occurrence states. Every chip, mark and label reads it. */
export const OCCURRENCE_STATES = {
	outstanding: { label: 'Outstanding', tone: '--accent-amber', mark: 'ring' },
	// Still owed, so the same open ring; the chip names it in its own tone, apart from plain outstanding.
	acknowledged: { label: 'Acknowledged', tone: '--accent-cyan', mark: 'ring' },
	scheduled: { label: 'Scheduled', tone: '--status-blue', mark: 'ring-thin' },
	done: { label: 'Done', tone: '--accent-green', mark: 'check' },
	skipped: { label: 'Skipped', tone: '--accent-gray', mark: 'dash' },
	moved: { label: 'Moved', tone: '--accent-purple', mark: 'arrow' },
	missed: { label: 'Missed', tone: '--accent-red', mark: 'cross' },
	lapsed: { label: 'Lapsed', tone: '--accent-red', mark: 'cross' },
	unrecorded: { label: 'Not recorded', tone: '--accent-gray', mark: 'ring-dashed' }
} as const satisfies Record<OccurrenceState, OccurrenceStateRow>;

/** The table row for a loosely typed state value, or undefined when it is not a known state. */
export function occurrenceState(state: string | null | undefined): OccurrenceStateRow | undefined {
	return state != null && Object.hasOwn(OCCURRENCE_STATES, state) ? OCCURRENCE_STATES[state as OccurrenceState] : undefined;
}

/** Snoozing changes reminder timing, never the occurrence's due facts. */
export function isSnoozed(entry: { snoozed_until?: string }, now = new Date(Date.now())): boolean {
 return !!entry.snoozed_until && Date.parse(entry.snoozed_until) > now.getTime();
}

export function snoozeLabel(entry: { snoozed_until?: string }, zone: string, now = new Date(Date.now())): string | null {
 if (!isSnoozed(entry, now)) return null;
 const instant = new Intl.DateTimeFormat('en-US', { timeZone: zone, month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' }).format(new Date(entry.snoozed_until!));
 return `Snoozed until ${instant}`;
}

export function isOverdue(entry: { overdue?: boolean; snoozed_until?: string }, now = new Date(Date.now())): boolean {
 return !!entry.overdue && !isSnoozed(entry, now);
}

export function entryChips(entry: AgendaEntry, now = new Date(Date.now())): { text: string; color: string }[] {
	const chip = (text: string, color = '--accent-gray') => ({ text, color: `var(${color})` });
	if (entry.type === 'created') return [chip('Created')];
	if (entry.type === 'completed') return [chip('Completed')];
	if (entry.type === 'date') {
		const label = entry.field === 'due_date' ? 'Due' : entry.field === 'end_date' ? 'Ends' : entry.field ?? '';
		return [chip(label), ...(isOverdue(entry, now) ? [chip('Overdue', '--accent-amber')] : [])];
	}
	const state = occurrenceState(entry.state);
	const chips = entry.state ? [state ? chip(state.label, state.tone) : chip('Unknown')] : [];
	if (isOpenState(entry.state)) {
		if (isOverdue(entry, now)) chips.push(chip('Overdue', '--accent-amber'));
		if (entry.missed_count && entry.missed_count > 0) chips.push(chip(`${entry.missed_count} missed occurrence${entry.missed_count === 1 ? '' : 's'}`, '--accent-amber'));
		if (entry.stale) chips.push(chip('Stale', '--accent-amber'));
	}
	return chips;
}

/** The lists of the Outstanding panel. */
export type OutstandingTab = 'priority' | 'waiting' | 'none';

export type AgendaAction = 'done' | 'skip' | 'snooze' | 'move' | 'today' | 'forecast' | 'ack';

export function weekWindow(start: string, zone: string): { from: string; to: string } {
	return { from: dayWindow(start, zone).from, to: dayWindow(shiftDay(start, 7), zone).from };
}

/** The week from `start`. `short` abbreviates the months and leaves the year out, for narrow screens. */
export function weekLabel(start: string, short = false): string {
	const end = shiftDay(start, 6);
	const [year, month, date] = start.split('-');
	const [endYear, endMonth, endDate] = end.split('-');
	const monthName = (day: string) => new Intl.DateTimeFormat('en-GB', { month: short ? 'short' : 'long', timeZone: 'UTC' }).format(new Date(`${day}T12:00Z`));
	if (short) return month === endMonth ? `${+date}–${+endDate} ${monthName(end)}` : `${+date} ${monthName(start)} – ${+endDate} ${monthName(end)}`;
	if (year !== endYear) return `${+date} ${monthName(start)} ${year} – ${+endDate} ${monthName(end)} ${endYear}`;
	if (month !== endMonth) return `${+date} ${monthName(start)} – ${+endDate} ${monthName(end)} ${year}`;
	return `${+date}–${+endDate} ${monthName(end)} ${year}`;
}

export function dateTime(at: string, zone: string, allDay = false): string {
	return `${localDate(at, zone)}${allDay ? '' : `, ${localTime(at, zone)}`}`;
}

export function targetOnDay(entry: AgendaEntry, day: string, zone: string): string {
	return wallToInstant(`${day}T${isAllDay(entry) ? '00:00' : localTime(entry.at, zone)}`, zone);
}

/** A date-only role value (`YYYY-MM-DD`) is a calendar date, never a UTC instant. */
export function isDateOnly(value: string): boolean {
	return /^\d{4}-\d{2}-\d{2}$/.test(value);
}

/** The viewer-local day a role value falls on. */
export function roleDay(value: string, zone: string): string {
	return isDateOnly(value) ? value : todayIn(zone, new Date(value));
}

/** A role value as text: a date-only value shows its date alone. */
export function roleText(value: string, zone: string): string {
	return isDateOnly(value) ? dayLabel(value) : dateTime(value, zone);
}

/** Whether instant names the current target. A date-only target matches local midnight of its date in zone. */
export function sameTarget(current: string, instant: string, zone: string): boolean {
	const at = Date.parse(instant);
	if (!Number.isFinite(at)) return false;
	if (isDateOnly(current)) return at === Date.parse(wallToInstant(`${current}T00:00`, zone));
	return at === Date.parse(current);
}

export function forecastSetter(f: CommitmentForecastSummary): string {
 return f.set_by_name ? `${f.set_by_name}${f.set_by_kind === 'agent' ? ' (agent)' : ''}` : f.set_by_kind === 'agent' ? 'an agent' : 'a member';
}
export function forecastText(f: CommitmentForecastSummary, zone: string): string {
 return `Forecast ${roleText(f.value, zone)} · set by ${forecastSetter(f)}`;
}

/** Preserve authoritative placement and server order within all-day/timed groups. */
export function agendaRows(entries: AgendaEntry[]): CalendarRow[] {
 return groupEntries(entries).flatMap(group => group.entries.map(entry => ({
  key: entryKey(entry), day: entry.day, ref: entry.item_ref, target: entry.item_ref, title: entry.item_title,
  href: entryHref(entry), workspaceName: entry.workspace_name, allDay: isAllDay(entry), at: entry.at,
  ...(entry.type === 'schedule'
   ? { state: entry.state, overdue: entry.overdue, snoozed_until: entry.snoozed_until, missedCount: entry.missed_count, stale: entry.stale, forecast: entry.forecast,
    ...(entry.state === 'acknowledged' ? { acknowledgedAt: entry.acknowledged_at, acknowledgedBy: entry.acknowledged_by } : {}) }
   : { label: entryChips(entry)[0]?.text, overdue: entry.overdue })
 })));
}

export type AttentionReason = 'deadline_still_owed' | 'target_passed' | 'lapsed' | 'missed';

export interface AttentionEntry {
	key: string;
	reason: AttentionReason;
	/** The window entry when the occurrence is in the window, else the priority-list row. */
	entry: AgendaEntry | AgendaWorkEntry;
	inWindow: boolean;
}

const ATTENTION_ORDER: AttentionReason[] = ['deadline_still_owed', 'target_passed', 'lapsed', 'missed'];

/** One schedule has at most one outstanding occurrence, so that occurrence is keyed by its schedule. */
function attentionKey(entry: AgendaEntry | AgendaWorkEntry): string {
	const occurrence = isOpenState(entry.state) ? 'outstanding' : entry.occurrence_key ?? entry.at ?? '';
	return `${entry.workspace ?? ''}|${entry.owner_username ?? ''}|${entry.item_ref}|${entry.schedule_id ?? ''}|${occurrence}`;
}

/**
 * What needs attention: priority-list rows whose target has passed (unless snoozed) or whose
 * deadline passed while still owed, plus window occurrences that lapsed, were missed or carry missed occurrences.
 * Each occurrence is listed once, under its most severe reason.
 */
export function attentionEntries(entries: AgendaEntry[], priorityList: AgendaWorkEntry[]): AttentionEntry[] {
	const found = new Map<string, AttentionEntry>();
	const add = (reason: AttentionReason, entry: AgendaEntry | AgendaWorkEntry, inWindow: boolean) => {
		const key = attentionKey(entry);
		const seen = found.get(key);
		if (!seen) { found.set(key, { key, reason, entry, inWindow }); return; }
		if (ATTENTION_ORDER.indexOf(reason) < ATTENTION_ORDER.indexOf(seen.reason)) seen.reason = reason;
		if (inWindow && !seen.inWindow) { seen.entry = entry; seen.inWindow = true; }
	};
	for (const row of priorityList) {
		if (row.type !== 'schedule') continue;
		if (row.reason === 'deadline_still_owed') add(row.reason, row, false);
		// A snoozed occurrence was deliberately deferred: its passed target is not attention until the
		// snooze ends. A passed deadline still is, since a snooze does not move it.
		else if (row.reason === 'target_passed' && !isSnoozed(row)) add(row.reason, row, false);
	}
	for (const entry of entries) {
		if (entry.type !== 'schedule') continue;
		if (entry.state === 'lapsed') add('lapsed', entry, true);
		else if (entry.state === 'missed') add('missed', entry, true);
		else if (entry.missed_count && entry.missed_count > 0) add('missed', entry, true);
		else if (found.has(attentionKey(entry))) add(found.get(attentionKey(entry))!.reason, entry, true);
	}
	return [...found.values()].sort((a, b) => ATTENTION_ORDER.indexOf(a.reason) - ATTENTION_ORDER.indexOf(b.reason));
}

/**
 * A day's schedule occurrences by what they ask of the owner. Owed: outstanding, acknowledged and
 * lapsed, because a lapsed occurrence (deadline passed, unresolved) still accepts a late done.
 * Done: done. Missed: missed, which is final. Entries that are not schedule occurrences are ignored.
 */
export function dayCounts(entries: AgendaEntry[]): { owed: number; done: number; missed: number } {
	const counts = { owed: 0, done: 0, missed: 0 };
	for (const entry of entries) {
		if (entry.type !== 'schedule') continue;
		if (isOpenState(entry.state) || entry.state === 'lapsed') counts.owed++;
		else if (entry.state === 'done') counts.done++;
		else if (entry.state === 'missed') counts.missed++;
	}
	return counts;
}

/** One line for a day heading: "2 owed · 1 done". Empty when the day has nothing owed, done or missed. */
export function daySummary(entries: AgendaEntry[]): string {
	const { owed, done, missed } = dayCounts(entries);
	return ([[owed, 'owed'], [done, 'done'], [missed, 'missed']] as const)
		.filter(([n]) => n > 0).map(([n, word]) => `${n} ${word}`).join(' · ');
}

function dayNumber(day: string): number {
	return Date.parse(`${day}T00:00:00Z`) / DAY;
}

/** Options of the short date forms. `month` prints the month even within a week of today. */
export interface ShortDateOptions { month?: boolean }

/**
 * A calendar day in the fewest words that stay unambiguous from `today`:
 * "Mon 16" within a week either side, "Fri 20 Nov" in the same year, else "Wed 20 Jan 2027".
 * With `month`, a near day reads "Mon 16 Nov": for a list that spans any month. The year rule is unchanged.
 */
export function shortDay(day: string, today: string, options: ShortDateOptions = {}): string {
	const near = Math.abs(dayNumber(day) - dayNumber(today)) <= 7;
	const parts = new Intl.DateTimeFormat('en-GB', {
		timeZone: 'UTC', weekday: 'short', day: 'numeric',
		...(near && !options.month ? {} : { month: 'short' }), ...(near || day.slice(0, 4) === today.slice(0, 4) ? {} : { year: 'numeric' })
	}).formatToParts(new Date(`${day}T12:00:00Z`));
	const part = (type: string) => parts.find(p => p.type === type)?.value;
	return [part('weekday'), part('day'), part('month'), part('year')].filter(Boolean).join(' ');
}

/** A role value in short form: a date-only value is its own date, an instant is read in the viewer zone. */
export function shortRoleDate(value: string, zone: string, now = new Date(Date.now()), options: ShortDateOptions = {}): string {
	const day = shortDay(roleDay(value, zone), todayIn(zone, now), options);
	return isDateOnly(value) ? day : `${day}, ${localTime(value, zone)}`;
}

export type DeadlineTone = 'far' | 'soon' | 'passed';

const SOON = 2 * DAY;

/** The instant a deadline passes. A date-only deadline holds through its whole local day. */
function deadlineInstant(deadline: string, zone: string): number {
	return Date.parse(isDateOnly(deadline) ? startOfDay(shiftDay(deadline, 1), zone) : deadline);
}

export function deadlineTone(deadline: string, zone: string, now = new Date(Date.now())): DeadlineTone {
	const left = deadlineInstant(deadline, zone) - now.getTime();
	return left <= 0 ? 'passed' : left <= SOON ? 'soon' : 'far';
}

function elapsedText(ms: number): string {
	if (ms < 3_600_000) return `${Math.max(1, Math.floor(ms / 60_000))} min`;
	if (ms < DAY) return `${Math.floor(ms / 3_600_000)} h`;
	const days = Math.floor(ms / DAY);
	return `${days} day${days === 1 ? '' : 's'}`;
}

/** Tone and wording of the deadline pill. The behaviour is appended only once it matters. */
export function deadlinePill(deadline: string, behavior: CommitmentRoles['deadline_behavior'], zone: string, now = new Date(Date.now()), options: ShortDateOptions = {}): { tone: DeadlineTone; text: string } {
	const tone = deadlineTone(deadline, zone, now);
	if (tone === 'passed') {
		return { tone, text: `Deadline passed ${elapsedText(now.getTime() - deadlineInstant(deadline, zone))} ago${behavior === 'stays_owed' ? ' · still owed' : ''}` };
	}
	const suffix = tone === 'soon' ? (behavior === 'lapses' ? ' · lapses' : behavior === 'stays_owed' ? ' · still owed after' : '') : '';
	return { tone, text: `${shortRoleDate(deadline, zone, now, options)}${suffix}` };
}

/**
 * How many viewer-local days a forecast lands after its deadline, or null when it is not late.
 * Two instants compare exactly, so 0 means later on the deadline day. A date-only side compares whole days.
 */
export function forecastLate(forecast: string, deadline: string | null | undefined, zone: string): number | null {
	if (!deadline) return null;
	const days = dayNumber(roleDay(forecast, zone)) - dayNumber(roleDay(deadline, zone));
	if (isDateOnly(forecast) || isDateOnly(deadline)) return days > 0 ? days : null;
	return Date.parse(forecast) > Date.parse(deadline) ? Math.max(0, days) : null;
}

/** Wording of the forecast pill, and whether it lands after the deadline. */
export function forecastPill(forecast: string, deadline: string | null | undefined, zone: string, now = new Date(Date.now()), options: ShortDateOptions = {}): { late: boolean; text: string } {
	const days = forecastLate(forecast, deadline, zone);
	const text = shortRoleDate(forecast, zone, now, options);
	if (days === null) return { late: false, text };
	return { late: true, text: `${text} · ${days === 0 ? 'late' : `${days} day${days === 1 ? '' : 's'} late`}` };
}

/** The open state a rail row stands for: its own when it says acknowledged, else outstanding. */
export function workState(row: AgendaWorkEntry): 'outstanding' | 'acknowledged' {
	return row.state === 'acknowledged' ? 'acknowledged' : 'outstanding';
}

/** The pending key of a schedule_ended Outstanding row's Dismiss (TASK-4537). */
export function endedKey(row: AgendaWorkEntry): string {
	return `ended:${row.workspace ?? ''}:${row.item_ref}`;
}

/** A rail row as the open occurrence it stands for, or null when it has no target to act on. */
export function workOccurrence(row: AgendaWorkEntry, zone: string): AgendaEntry | null {
	if (row.type !== 'schedule' || !row.roles?.target) return null;
	const target = row.roles.target;
	const at = isDateOnly(target) ? wallToInstant(`${target}T00:00`, zone) : target;
	return { ...row, type: 'schedule', state: workState(row), at, day: roleDay(target, zone), all_day: row.all_day ?? isDateOnly(target) };
}

export interface RoleMarkers { deadlines: AgendaEntry[]; forecasts: AgendaEntry[] }

/**
 * Deadlines and forecasts that land on a different day from their target, keyed by the day they land on.
 * Deadlines come from live occurrences only; a schedule's forecast is marked once.
 */
export function roleMarkers(entries: AgendaEntry[], zone: string, forecasts: AgendaForecast[] = [], nextFrom?: string): Map<string, RoleMarkers> {
	const markers = new Map<string, RoleMarkers>();
	const on = (day: string) => markers.get(day) ?? markers.set(day, { deadlines: [], forecasts: [] }).get(day)!;
	const forecast = new Set<string>();
	for (const entry of entries) {
		const deadline = entry.type === 'schedule' && (isOpenState(entry.state) || entry.state === 'scheduled') ? entry.roles?.deadline : null;
		if (deadline && roleDay(deadline, zone) !== entry.day) on(roleDay(deadline, zone)).deadlines.push(entry);
		if (!entry.forecast || roleDay(entry.forecast.value, zone) === entry.day) continue;
		const schedule = JSON.stringify([entry.workspace, entry.owner_username, entry.schedule_id]);
		if (forecast.has(schedule)) continue;
		forecast.add(schedule); on(roleDay(entry.forecast.value, zone)).forecasts.push(entry);
	}
	for (const row of forecasts) {
		const key = JSON.stringify([row.workspace, row.owner_username, row.schedule_id]);
		if (forecast.has(key) || entries.some(entry => isOpenState(entry.state) && entry.day === row.day && JSON.stringify([entry.workspace, entry.owner_username, entry.schedule_id]) === key)) continue;
		if (nextFrom && row.day >= roleDay(nextFrom, zone)) continue;
		forecast.add(key);
		on(row.day).forecasts.push({ type: 'schedule', state: 'outstanding', at: row.forecast.value, day: row.day, all_day: row.all_day,
			item_ref: row.item_ref, item_title: row.item_title, collection: row.collection, schedule_id: row.schedule_id,
			audience: row.audience, agent_role_name: row.agent_role_name, agent_role_slug: row.agent_role_slug,
			workspace: row.workspace, workspace_name: row.workspace_name, owner_username: row.owner_username, forecast: row.forecast });
	}

	return markers;
}
