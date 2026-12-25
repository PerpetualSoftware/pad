import type { OutstandingTab } from '#lib/calendar/presentation.ts';
import { isRecord, readOffset } from '#lib/scroll/stored.ts';

export type AgendaMode = 'week' | 'day' | 'month';
export type AgendaSurface = 'agenda' | 'list';

/** Where the reader was on the Agenda, kept per history entry. */
export interface AgendaPlace {
	mode: AgendaMode;
	/** '' is no chosen day: today, whatever the date is by then. */
	day: string;
	stripAnchor: string;
	surface: AgendaSurface;
	surfaceScroll: Record<AgendaSurface, number>;
	/** "Load the rest" had been asked for. */
	rest: boolean;
	/** The open tab of the Outstanding panel. */
	tab: OutstandingTab;
	/** Its By priority list was shown whole. */
	all: boolean;
	top: number;
}

const MODES: readonly unknown[] = ['week', 'day', 'month'] satisfies AgendaMode[];
const TABS: readonly unknown[] = ['priority', 'waiting', 'none'] satisfies OutstandingTab[];

/** `value` when it is a real calendar date written YYYY-MM-DD, else ''. */
export function calendarDate(value: unknown): string {
	if (typeof value !== 'string' || !/^\d{4}-\d{2}-\d{2}$/.test(value)) return '';
	const date = new Date(`${value}T00:00:00Z`);
	return !Number.isNaN(date.getTime()) && date.toISOString().slice(0, 10) === value ? value : '';
}

/** A stored place, with the default for each part that does not hold up. */
export function readAgendaPlace(stored: unknown): AgendaPlace | null {
	// Without a known range there is no telling what the rest was about.
	if (!isRecord(stored) || !MODES.includes(stored.mode)) return null;
	const scroll = isRecord(stored.surfaceScroll) ? stored.surfaceScroll : {};
	return {
		mode: stored.mode as AgendaMode,
		day: calendarDate(stored.day),
		stripAnchor: calendarDate(stored.stripAnchor),
		surface: stored.surface === 'list' ? 'list' : 'agenda',
		surfaceScroll: { agenda: readOffset(scroll.agenda), list: readOffset(scroll.list) },
		rest: stored.rest === true,
		tab: TABS.includes(stored.tab) ? (stored.tab as OutstandingTab) : 'priority',
		all: stored.all === true,
		top: readOffset(stored.top)
	};
}
