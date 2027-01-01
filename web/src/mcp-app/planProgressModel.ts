// Pure plan progress state; the view owns polling, visibility and host communication.
// Wire shape: internal/mcp/dispatch_http_plan_progress.go.
import { statusColor } from '../lib/utils/fieldColors';
import { uniqueBy } from '../lib/utils/unique';

export const PLAN_POLL_MS = 60_000;

export interface PlanBlocker {
	ref: string;
	title: string;
	status: string;
	terminal: boolean;
	in_plan: boolean;
}
export interface PlanChild {
	id: string;
	ref: string;
	title: string;
	status: string;
	terminal: boolean;
	abandoned: boolean;
	assignee: string;
	wave: number;
	blockers: PlanBlocker[];
}
export interface PlanReference {
	id: string;
	ref: string;
	title: string;
	status: string;
}
export interface PlanCount {
	status: string;
	terminal: boolean;
	abandoned: boolean;
	count: number;
}
export interface PlanProgress {
	workspace: string;
	plan: { ref: string; title: string; status: string; terminal: boolean; archived: boolean };
	progress: { done: number; total: number };
	counts: PlanCount[];
	children: PlanChild[];
	references: PlanReference[];
	has_cycle: boolean;
	truncated: boolean;
}

const isObject = (x: unknown): x is Record<string, unknown> => x !== null && typeof x === 'object' && !Array.isArray(x);
const str = (x: unknown): string => typeof x === 'string' ? x : '';
const id = (x: unknown): x is string => typeof x === 'string' && x !== '';
const whole = (x: unknown): x is number => Number.isInteger(x) && (x as number) >= 0;
const rows = <T>(x: unknown[], parse: (row: Record<string, unknown>) => T | null): T[] =>
	x.filter(isObject).map(parse).filter((row): row is T => row !== null);
const countKey = (entry: { status: string; terminal: boolean; abandoned: boolean }): string =>
	JSON.stringify([entry.status, entry.terminal, entry.abandoned]);

const parseBlocker = (x: Record<string, unknown>): PlanBlocker | null => id(x.ref)
	? { ref: x.ref, title: str(x.title), status: str(x.status), terminal: x.terminal === true, in_plan: x.in_plan === true }
	: null;
const parseChild = (x: Record<string, unknown>): PlanChild | null => id(x.id) && whole(x.wave) && x.wave > 0
	? {
		id: x.id, ref: str(x.ref), title: str(x.title), status: str(x.status), terminal: x.terminal === true,
		abandoned: x.abandoned === true, assignee: str(x.assignee), wave: x.wave,
		blockers: uniqueBy(rows(Array.isArray(x.blockers) ? x.blockers : [], parseBlocker), b => b.ref)
	}
	: null;
const parseReference = (x: Record<string, unknown>): PlanReference | null =>
	id(x.id) ? { id: x.id, ref: str(x.ref), title: str(x.title), status: str(x.status) } : null;
const parseCount = (x: Record<string, unknown>): PlanCount | null => typeof x.status === 'string' && whole(x.count)
	? { status: x.status, terminal: x.terminal === true, abandoned: x.abandoned === true, count: x.count }
	: null;

// Tool results are untrusted input to the view: this keeps only well-formed
// rows, drops repeats of a list key, and returns null for any other shape.
export function parsePlanProgress(x: unknown): PlanProgress | null {
	if (!isObject(x) || typeof x.workspace !== 'string' || !isObject(x.plan)) return null;
	const { plan, progress } = x;
	if (!isObject(progress) || !whole(progress.done) || !whole(progress.total)) return null;
	if (!Array.isArray(x.counts) || !Array.isArray(x.children) || !Array.isArray(x.references)) return null;
	return {
		workspace: x.workspace,
		// Empty for an item that has no ref.
		plan: { ref: str(plan.ref), title: str(plan.title), status: str(plan.status), terminal: plan.terminal === true, archived: plan.archived === true },
		progress: { done: progress.done, total: progress.total },
		counts: uniqueBy(rows(x.counts, parseCount), countKey),
		children: uniqueBy(rows(x.children, parseChild), child => child.id),
		references: uniqueBy(rows(x.references, parseReference), reference => reference.id),
		has_cycle: x.has_cycle === true,
		truncated: x.truncated === true
	};
}

/** The children by wave, in wave order; inside a wave the server's order stands. */
export function groupWaves(children: PlanChild[]): { wave: number; children: PlanChild[] }[] {
	const waves = new Map<number, PlanChild[]>();
	for (const child of children) {
		const held = waves.get(child.wave);
		if (held) held.push(child); else waves.set(child.wave, [child]);
	}
	return [...waves].sort(([a], [b]) => a - b).map(([wave, list]) => ({ wave, children: list }));
}

export type BarTone = 'open' | 'done' | 'abandoned';
export interface BarEntry {
	key: string;
	label: string;
	count: number;
	tone: BarTone;
	/** An open entry's color, a CSS variable reference; see openColor. */
	color?: string;
}

/** pad's color for the status name. Its green is muted here: in this bar, green means finished. */
export function openColor(status: string): string {
	const color = statusColor(status);
	return color === statusColor('done') ? 'var(--text-muted)' : color;
}

/**
 * The bar's segments and its legend. The bar must never contradict done/total:
 * when the counted entries do not add up to progress, both are drawn from
 * progress instead. Abandoned entries are in the legend only.
 */
export function barModel({ progress, counts }: PlanProgress): { segments: BarEntry[]; legend: BarEntry[] } {
	const open = new Set(counts.filter(c => !c.terminal).map(c => c.status));
	const entry = (c: PlanCount): BarEntry => ({
		key: countKey(c),
		label: (c.status || 'no status') + (c.terminal && open.has(c.status) ? ' (closed)' : ''),
		count: c.count,
		tone: c.abandoned ? 'abandoned' : c.terminal ? 'done' : 'open'
	});
	const counted = counts.filter(c => !c.abandoned);
	const colored = (c: PlanCount): BarEntry => c.terminal ? entry(c) : { ...entry(c), color: openColor(c.status) };
	const abandoned = counts.filter(c => c.abandoned).map(entry);
	if (progress.total <= 0) return { segments: [], legend: abandoned };
	const sum = (list: PlanCount[]) => list.reduce((n, c) => n + c.count, 0);
	const addsUp = sum(counted) === progress.total && sum(counted.filter(c => c.terminal)) === progress.done;
	const shown: BarEntry[] = addsUp ? counted.map(colored) : [
		{ key: 'done', label: 'done', count: progress.done, tone: 'done' },
		{ key: 'remaining', label: 'remaining', count: Math.max(0, progress.total - progress.done), tone: 'open' }
	];
	return { segments: shown.filter(s => s.count > 0), legend: [...shown, ...abandoned] };
}
