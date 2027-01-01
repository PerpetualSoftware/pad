// Component tests for the MCP Apps plan progress card. The host bridge is
// replaced by a fake `connect`, so no SDK and no host are involved.
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/svelte';
import PlanProgress from './PlanProgress.svelte';
import { statusColor } from '../lib/utils/fieldColors';
import type { Bridge, HostContext } from './bridge';
import type { ToolResultLike } from './model';

// The real function, wrapped so one test can tell that the card calls it.
vi.mock('../lib/utils/fieldColors', async (original) => {
	const actual = await original<typeof import('../lib/utils/fieldColors')>();
	return { ...actual, statusColor: vi.fn(actual.statusColor) };
});

type Handlers = {
	onToolInput(args: Record<string, unknown>): void;
	onToolResult(result: ToolResultLike): void;
	onHostContext?(ctx: HostContext): void;
};
type Responder = (tool: string, args: Record<string, unknown>) => ToolResultLike | Promise<ToolResultLike>;

const child = (id: string, wave: number, over: Record<string, unknown> = {}) => ({
	id, ref: `TASK-${id}`, title: `Title ${id}`, status: 'open', terminal: false, abandoned: false, assignee: '', wave, blockers: [], ...over
});
const blocker = (ref: string, over: Record<string, unknown> = {}) => ({ ref, title: `Blocker ${ref}`, status: 'open', terminal: false, in_plan: true, ...over });
const count = (status: string, n: number, over: Record<string, unknown> = {}) => ({ status, terminal: false, abandoned: false, count: n, ...over });
const PLAN = { ref: 'PLAN-1', title: 'Offline sync', status: 'active', terminal: false, archived: false };
const snapshot = (over: Record<string, unknown> = {}) => ({
	workspace: 'demo', plan: PLAN, progress: { done: 1, total: 3 },
	counts: [count('open', 2), count('done', 1, { terminal: true }), count('cancelled', 1, { terminal: true, abandoned: true })],
	children: [
		child('2', 1, { title: 'Schema', status: 'done', terminal: true }),
		child('5', 1, { title: 'Old cache', status: 'cancelled', terminal: true, abandoned: true }),
		child('3', 2, { title: 'Write queue', assignee: 'Ada Lovelace', blockers: [blocker('TASK-2', { status: 'done', terminal: true })] }),
		child('4', 3, { title: 'Retry logic', blockers: [blocker('TASK-3'), blocker('TASK-9', { in_plan: false })] })
	],
	references: [{ id: 'r', ref: 'DOC-6', title: 'Sync protocol', status: 'draft' }],
	has_cycle: false, truncated: false,
	...over
});
const ok = (structuredContent: unknown): ToolResultLike => ({ structuredContent });
const fail = (code: string, message: string): ToolResultLike => ({ isError: true, structuredContent: { error: { code, message } } });
const SHOW_ARGS = { action: 'show', workspace: 'demo', ref: 'PLAN-1' };
const FULL: HostContext = { displayMode: 'fullscreen' };

function setup(respond: Responder = () => ok(snapshot())) {
	let handlers!: Handlers;
	const call = vi.fn(async (tool: string, args: Record<string, unknown>) => respond(tool, args));
	const connect = async (h: Handlers): Promise<Bridge> => { handlers = h; return { call }; };
	const view = render(PlanProgress, { props: { connect } });
	return { ...view, call, handlers: () => handlers };
}
type Ctx = ReturnType<typeof setup>;

async function settle() {
	for (let i = 0; i < 8; i++) await Promise.resolve();
	if (vi.isFakeTimers()) await vi.advanceTimersByTimeAsync(0);
	for (let i = 0; i < 8; i++) await Promise.resolve();
}
async function show(ctx: Ctx, result: ToolResultLike = ok(snapshot()), args: Record<string, unknown> = SHOW_ARGS, host: HostContext = {}) {
	await settle();
	ctx.handlers().onHostContext?.(host);
	ctx.handlers().onToolInput(args);
	ctx.handlers().onToolResult(result);
	await settle();
}
const region = (name: string) => screen.getByRole('region', { name });
const rowsIn = (name: string) => within(region(name)).getAllByRole('listitem');
const titlesIn = (name: string) => rowsIn(name).map(li => li.querySelector('.item-title')?.textContent);
const legend = (ctx: Ctx) => Array.from(ctx.container.querySelectorAll('.legend li')).map(li => li.textContent?.replace(/\s+/g, ' ').trim());
const segments = (ctx: Ctx) => Array.from(ctx.container.querySelectorAll<HTMLElement>('.bar > span')).map(el => [el.dataset.tone, el.style.flexGrow]);
const advance = (ms: number) => vi.advanceTimersByTimeAsync(ms);
const clickRefresh = async () => { await fireEvent.click(screen.getByRole('button', { name: 'Refresh' })); await settle(); };

function setVisibility(state: 'visible' | 'hidden') {
	Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => state });
	document.dispatchEvent(new Event('visibilitychange'));
}

afterEach(() => {
	vi.useRealTimers();
	setVisibility('visible');
});

describe('PlanProgress', () => {
	it('renders nothing before any tool data', async () => {
		const ctx = setup();
		await settle();
		expect(ctx.container.querySelector('*')).toBeNull();
		expect(ctx.call).not.toHaveBeenCalled();
	});

	it('shows the plan, its progress, the bar and the legend', async () => {
		const ctx = setup();
		await show(ctx);
		expect(screen.getByRole('heading', { level: 2 })).toHaveTextContent('Offline sync');
		const header = ctx.container.querySelector('header')!;
		for (const text of ['demo', 'PLAN-1', 'active', '1/3 done']) expect(header).toHaveTextContent(text);
		expect(screen.queryByText('Archived')).toBeNull();
		expect(segments(ctx)).toEqual([['open', '2'], ['done', '1']]);
		expect(legend(ctx)).toEqual(['open 2', 'done 1', 'cancelled 1 not counted']);
		expect(screen.queryByText('No work to count')).toBeNull();
		expect(ctx.call).not.toHaveBeenCalled();
	});

	it('renders the waves in order, with status, ref, title, assignee and open blockers only', async () => {
		const ctx = setup();
		await show(ctx);
		expect(screen.getAllByRole('heading', { level: 3 }).map(h => h.textContent)).toEqual(['Wave 1', 'Wave 2', 'Wave 3', 'References (1)']);
		expect(titlesIn('Wave 1')).toEqual(['Schema', 'Old cache']);
		const queue = rowsIn('Wave 2')[0];
		for (const text of ['open', 'TASK-3', 'Write queue', 'Ada Lovelace']) expect(queue).toHaveTextContent(text);
		// TASK-2 is done, so it no longer blocks.
		expect(queue).not.toHaveTextContent('Blocked by');
		expect(rowsIn('Wave 3')[0]).toHaveTextContent('Blocked by TASK-3, TASK-9 (outside this plan)');
	});

	it('shows no blocker on a closed task, though the blocker is still open', async () => {
		const ctx = setup();
		await show(ctx, ok(snapshot({ children: [
			child('3', 1),
			child('2', 2, { status: 'done', terminal: true, blockers: [blocker('TASK-3')] }),
			child('5', 2, { status: 'cancelled', terminal: true, abandoned: true, blockers: [blocker('TASK-3')] }),
			child('4', 2, { blockers: [blocker('TASK-3')] })
		] })));
		const [done, dropped, open] = rowsIn('Wave 2');
		expect(done).not.toHaveTextContent('Blocked by');
		expect(dropped).not.toHaveTextContent('Blocked by');
		expect(open).toHaveTextContent('Blocked by TASK-3');
	});

	it('marks an abandoned row and does not style it as delivered', async () => {
		const ctx = setup();
		await show(ctx);
		const [done, dropped] = rowsIn('Wave 1');
		expect(done.classList.contains('done')).toBe(true);
		expect(done).not.toHaveTextContent('closed without delivering');
		expect(dropped.classList.contains('abandoned')).toBe(true);
		expect(dropped.classList.contains('done')).toBe(false);
		expect(dropped).toHaveTextContent('closed without delivering');
	});

	it('lists reference children in their own group, with no done styling', async () => {
		const ctx = setup();
		await show(ctx, ok(snapshot({ references: [{ id: 'r', ref: 'DOC-6', title: 'Sync protocol', status: 'done' }] })));
		const [row] = rowsIn('References');
		for (const text of ['DOC-6', 'Sync protocol', 'done']) expect(row).toHaveTextContent(text);
		expect(row.className).not.toMatch(/\b(done|abandoned)\b/);
		expect(rowsIn('Wave 1')).toHaveLength(2);
	});

	it('copes with an in-plan blocker that has no row, the plan as a blocker, and a ref that differs from the one asked for', async () => {
		const ctx = setup();
		const answer = snapshot({ children: [child('3', 1, { blockers: [blocker('DOC-6'), blocker('PLAN-1', { in_plan: false })] })] });
		await show(ctx, ok(answer), { ...SHOW_ARGS, ref: 'offline-sync' });
		expect(rowsIn('Wave 1')[0]).toHaveTextContent('Blocked by DOC-6, PLAN-1 (this plan)');
		expect(ctx.container.querySelector('header')).toHaveTextContent('PLAN-1');
		await clickRefresh();
		expect(ctx.call.mock.calls).toEqual([['pad_plan_progress', { action: 'show', workspace: 'demo', ref: 'offline-sync' }]]);
		expect(rowsIn('Wave 2')).toHaveLength(1);
	});

	it('renders both entries when two counts share a status', async () => {
		const ctx = setup();
		await show(ctx, ok(snapshot({ progress: { done: 1, total: 2 }, counts: [count('open', 1), count('open', 1, { terminal: true })] })));
		expect(legend(ctx)).toEqual(['open 1', 'open (closed) 1']);
		expect(segments(ctx)).toEqual([['open', '1'], ['done', '1']]);
	});

	const swatches = (ctx: Ctx, selector: string) => Array.from(ctx.container.querySelectorAll<HTMLElement>(selector))
		.map(el => el.style.getPropertyValue('--swatch'));
	const mixed = () => snapshot({
		progress: { done: 1, total: 6 },
		counts: [
			count('open', 1), count('in-progress', 1), count('blocked', 1), count('active', 1), count('waiting', 1),
			count('review', 1, { terminal: true }), count('cancelled', 1, { terminal: true, abandoned: true })
		]
	});

	it("gives each open status pad's color, the same on its bar segment and legend swatch", async () => {
		const ctx = setup();
		await show(ctx, ok(mixed()));
		const open = ['--status-blue', '--accent-amber', '--accent-orange', '--text-muted', '--text-muted'].map(name => `var(${name})`);
		expect(swatches(ctx, '.bar > span')).toEqual([...open, '']);
		expect(swatches(ctx, '.legend li')).toEqual([...open, '', '']);
		expect(segments(ctx).map(([tone]) => tone)).toEqual(['open', 'open', 'open', 'open', 'open', 'done']);
		expect(Array.from(ctx.container.querySelectorAll<HTMLElement>('.legend li'), li => li.dataset.tone).at(-1)).toBe('abandoned');
	});

	it('takes the colors from statusColor, not from a copy of its map', async () => {
		vi.mocked(statusColor).mockImplementation(status => `var(--from-${String(status)})`);
		try {
			const ctx = setup();
			await show(ctx, ok(snapshot()));
			expect(swatches(ctx, '.bar > span')).toEqual(['var(--from-open)', '']);
			expect(swatches(ctx, '.legend li')).toEqual(['var(--from-open)', '', '']);
		} finally {
			vi.mocked(statusColor).mockReset();
		}
	});

	it('draws the bar from progress when the counts do not add up', async () => {
		const ctx = setup();
		await show(ctx, ok(snapshot({ progress: { done: 1, total: 4 } })));
		expect(segments(ctx)).toEqual([['done', '1'], ['open', '3']]);
		expect(legend(ctx)).toEqual(['done 1', 'remaining 3', 'cancelled 1 not counted']);
	});

	it('shows no bar for a plan whose tasks are all cancelled', async () => {
		const ctx = setup();
		await show(ctx, ok(snapshot({
			progress: { done: 0, total: 0 }, counts: [count('cancelled', 1, { terminal: true, abandoned: true })],
			children: [child('5', 1, { status: 'cancelled', terminal: true, abandoned: true })], references: []
		})));
		expect(ctx.container.querySelector('.bar')).toBeNull();
		expect(screen.getByText('No work to count')).toBeInTheDocument();
		expect(screen.queryByText('0/0 done')).toBeNull();
		expect(legend(ctx)).toEqual(['cancelled 1 not counted']);
		expect(rowsIn('Wave 1')).toHaveLength(1);
	});

	it('renders the empty-plan state', async () => {
		const ctx = setup();
		await show(ctx, ok(snapshot({ progress: { done: 0, total: 0 }, counts: [], children: [], references: [] })));
		expect(screen.getByRole('heading', { level: 2 })).toHaveTextContent('Offline sync');
		expect(screen.getByText('No work to count')).toBeInTheDocument();
		expect(ctx.container.querySelector('.bar')).toBeNull();
		expect(ctx.container.querySelector('.legend')).toBeNull();
		expect(screen.queryAllByRole('heading', { level: 3 })).toEqual([]);
	});

	it('notes a cycle and a cut list', async () => {
		const ctx = setup();
		await show(ctx, ok(snapshot({ has_cycle: true, truncated: true })));
		expect(screen.getByText(/block each other/)).toBeInTheDocument();
		expect(screen.getByText(/Only 300 items .* open work first/)).toBeInTheDocument();
	});

	it('names a blocker that is not listed as cut, not as outside the plan, when the list was cut', async () => {
		const ctx = setup();
		await show(ctx, ok(snapshot({ truncated: true })));
		const [row] = rowsIn('Wave 3');
		expect(row).toHaveTextContent('Blocked by TASK-3, TASK-9 (not in the 300 listed)');
		expect(row).not.toHaveTextContent('outside this plan');
	});

	it('calls a blocker that is the plan itself "this plan", in a cut list too', async () => {
		const ctx = setup();
		const children = [child('3', 1, { blockers: [blocker('PLAN-1', { in_plan: false }), blocker('TASK-9', { in_plan: false })] })];
		await show(ctx, ok(snapshot({ children })));
		expect(rowsIn('Wave 1')[0]).toHaveTextContent('Blocked by PLAN-1 (this plan), TASK-9 (outside this plan)');
		await show(ctx, ok(snapshot({ children, truncated: true })));
		expect(rowsIn('Wave 1')[0]).toHaveTextContent('Blocked by PLAN-1 (this plan), TASK-9 (not in the 300 listed)');
	});

	it('names every status and its count in the legend, so color is never the only signal', async () => {
		const ctx = setup();
		const counts = [
			count('open', 2), count('in-progress', 3), count('waiting', 1), count('', 4),
			count('done', 5, { terminal: true }), count('cancelled', 6, { terminal: true, abandoned: true })
		];
		await show(ctx, ok(snapshot({ progress: { done: 5, total: 15 }, counts })));
		expect(legend(ctx)).toEqual(['open 2', 'in-progress 3', 'waiting 1', 'no status 4', 'done 5', 'cancelled 6 not counted']);
	});

	const pill = (row: HTMLElement) => row.querySelector<HTMLElement>('.state')!;

	it("tints each row's status pill with the color its status has in the bar", async () => {
		const ctx = setup();
		await show(ctx, ok(snapshot({
			children: [
				child('1', 1), child('2', 1, { status: 'in-progress' }), child('3', 1, { status: 'active' }),
				child('4', 1, { status: 'waiting' }), child('5', 1, { status: 'done', terminal: true }),
				child('6', 1, { status: 'cancelled', terminal: true, abandoned: true })
			],
			references: [{ id: 'r', ref: 'DOC-6', title: 'Sync protocol', status: 'draft' }]
		})));
		const pills = rowsIn('Wave 1').map(pill);
		expect(pills.map(el => el.style.getPropertyValue('--pill'))).toEqual([
			'var(--status-blue)', 'var(--accent-amber)', 'var(--text-muted)', 'var(--text-muted)', 'var(--live)', ''
		]);
		expect(pills.map(el => el.classList.contains('tinted'))).toEqual([true, true, true, true, true, false]);
		// The name stays on the pill, and a reference is not in the bar, so it takes no color.
		expect(pills[0]).toHaveTextContent('open');
		expect(pill(rowsIn('References')[0]).classList.contains('tinted')).toBe(false);
	});

	it('renders titles as text, never as markup, and survives repeated ids', async () => {
		const ctx = setup();
		const title = '<img src=x onerror=alert(1)>';
		await show(ctx, ok(snapshot({
			plan: { ...PLAN, title },
			children: [child('1', 1, { title, blockers: [blocker('TASK-7'), blocker('TASK-7')] }), child('1', 2)],
			references: [{ id: 'r', ref: 'DOC-1', title, status: 'draft' }, { id: 'r', ref: 'DOC-1', title, status: 'draft' }]
		})));
		expect(screen.getAllByText(title)).toHaveLength(3);
		expect(ctx.container.querySelector('img')).toBeNull();
		expect(rowsIn('Wave 1')).toHaveLength(1);
		expect(rowsIn('References')).toHaveLength(1);
	});

	it('does not poll inline; Refresh re-runs show', async () => {
		vi.useFakeTimers();
		const ctx = setup(() => ok(snapshot({ plan: { ...PLAN, title: 'Renamed' } })));
		await show(ctx, ok(snapshot()), SHOW_ARGS, { displayMode: 'inline' });
		await advance(300_000);
		expect(ctx.call).not.toHaveBeenCalled();
		expect(screen.getByRole('status')).toHaveTextContent('As of');
		await clickRefresh();
		expect(ctx.call.mock.calls).toEqual([['pad_plan_progress', SHOW_ARGS]]);
		expect(screen.getByRole('heading', { level: 2 })).toHaveTextContent('Renamed');
	});

	it('never calls show for a card that stays hidden, or stays inline', async () => {
		vi.useFakeTimers();
		const hidden = setup();
		setVisibility('hidden');
		await show(hidden, ok(snapshot()), SHOW_ARGS, FULL);
		await advance(600_000);
		expect(hidden.call).not.toHaveBeenCalled();
		expect(vi.getTimerCount()).toBe(0);
		hidden.unmount();

		setVisibility('visible');
		const inline = setup();
		await show(inline, ok(snapshot()), SHOW_ARGS, { displayMode: 'inline' });
		await advance(600_000);
		expect(inline.call).not.toHaveBeenCalled();
		expect(vi.getTimerCount()).toBe(0);
	});

	it('makes one call when a refresh starts while a poll is still out', async () => {
		vi.useFakeTimers();
		let release!: (result: ToolResultLike) => void;
		const ctx = setup(() => new Promise<ToolResultLike>(resolve => { release = resolve; }));
		await show(ctx, ok(snapshot()), SHOW_ARGS, FULL);
		await advance(60_000);
		expect(ctx.call).toHaveBeenCalledTimes(1);
		// Going inline brings the Refresh button back while the poll has no answer.
		ctx.handlers().onHostContext?.({ displayMode: 'inline' });
		await settle();
		await clickRefresh();
		expect(ctx.call).toHaveBeenCalledTimes(1);
		// Both callers get the one answer.
		release(ok(snapshot({ plan: { ...PLAN, title: 'Renamed' } })));
		await settle();
		expect(screen.getByRole('heading', { level: 2 })).toHaveTextContent('Renamed');
		expect(screen.getByRole('button', { name: 'Refresh' })).toBeEnabled();
	});

	it('polls every 60 seconds, only while fullscreen and visible', async () => {
		vi.useFakeTimers();
		const ctx = setup();
		await show(ctx, ok(snapshot()), SHOW_ARGS, { displayMode: 'inline' });
		expect(region('Progress of PLAN-1')).not.toHaveAttribute('tabindex');
		ctx.handlers().onHostContext?.(FULL);
		await advance(59_999);
		// Fullscreen the card itself scrolls, so the keyboard must reach it.
		expect(region('Progress of PLAN-1')).toHaveAttribute('tabindex', '0');
		expect(ctx.call).not.toHaveBeenCalled();
		await advance(1);
		expect(ctx.call.mock.calls).toEqual([['pad_plan_progress', SHOW_ARGS]]);
		expect(screen.queryByRole('button', { name: 'Refresh' })).toBeNull();
		await advance(60_000);
		expect(ctx.call).toHaveBeenCalledTimes(2);

		setVisibility('hidden');
		await advance(120_000);
		expect(ctx.call).toHaveBeenCalledTimes(2);
		setVisibility('visible');
		await advance(0);
		expect(ctx.call).toHaveBeenCalledTimes(3);

		ctx.handlers().onHostContext?.({ displayMode: 'inline' });
		await advance(120_000);
		expect(ctx.call).toHaveBeenCalledTimes(3);
		ctx.handlers().onHostContext?.(FULL);
		await advance(0);
		expect(ctx.call).toHaveBeenCalledTimes(4);
		ctx.unmount();
		await advance(120_000);
		expect(ctx.call).toHaveBeenCalledTimes(4);
		expect(vi.getTimerCount()).toBe(0);
	});

	it('backs off to 120 seconds when rate limited, and returns to 60', async () => {
		vi.useFakeTimers();
		let limited = true;
		const ctx = setup(() => limited ? fail('rate_limited', 'HTTP 429') : ok(snapshot()));
		await show(ctx, ok(snapshot()), SHOW_ARGS, FULL);
		await advance(60_000);
		expect(ctx.call).toHaveBeenCalledTimes(1);
		expect(screen.getByRole('status')).toHaveTextContent(/^As of .+, retrying$/);
		await advance(119_999);
		expect(ctx.call).toHaveBeenCalledTimes(1);
		await advance(1);
		expect(ctx.call).toHaveBeenCalledTimes(2);
		await advance(119_999);
		expect(ctx.call).toHaveBeenCalledTimes(2);
		limited = false;
		await advance(1);
		expect(ctx.call).toHaveBeenCalledTimes(3);
		expect(screen.getByRole('status')).toHaveTextContent(/^Live$/);
		await advance(59_999);
		expect(ctx.call).toHaveBeenCalledTimes(3);
		await advance(1);
		expect(ctx.call).toHaveBeenCalledTimes(4);
		expect(titlesIn('Wave 2')).toEqual(['Write queue']);
	});

	it('backs off when the host does not answer, keeping the card', async () => {
		vi.useFakeTimers();
		const ctx = setup(() => Promise.reject(new Error('Request timed out')));
		await show(ctx, ok(snapshot()), SHOW_ARGS, FULL);
		await advance(60_000);
		await advance(119_999);
		expect(ctx.call).toHaveBeenCalledTimes(1);
		await advance(1);
		expect(ctx.call).toHaveBeenCalledTimes(2);
		expect(screen.getByRole('status')).toHaveTextContent(/^As of .+, retrying$/);
		expect(screen.getByRole('heading', { level: 2 })).toHaveTextContent('Offline sync');
	});

	it('shows an error and keeps the last good data when a refresh fails, then clears it', async () => {
		let answer: () => Promise<ToolResultLike> | ToolResultLike = () => fail('server_error', 'pad plan progress: boom');
		const ctx = setup(() => answer());
		await show(ctx);
		await clickRefresh();
		expect(screen.getByRole('alert')).toHaveTextContent('pad plan progress: boom');
		expect(titlesIn('Wave 2')).toEqual(['Write queue']);

		answer = () => Promise.reject(new Error('Request timed out'));
		await clickRefresh();
		expect(screen.getByRole('alert')).toHaveTextContent('Request timed out');
		expect(titlesIn('Wave 2')).toEqual(['Write queue']);

		answer = () => fail('rate_limited', 'HTTP 429');
		await clickRefresh();
		expect(screen.getByRole('alert')).toHaveTextContent('Too many requests');

		answer = () => ok({ nonsense: true });
		await clickRefresh();
		expect(screen.getByRole('alert')).toHaveTextContent('could not be reloaded');
		expect(titlesIn('Wave 2')).toEqual(['Write queue']);

		answer = () => ok(snapshot());
		await clickRefresh();
		expect(screen.queryByRole('alert')).toBeNull();
	});

	it('shows an error from a failed poll and clears it on the next good one', async () => {
		vi.useFakeTimers();
		let broken = true;
		const ctx = setup(() => broken ? fail('server_error', 'boom') : ok(snapshot()));
		await show(ctx, ok(snapshot()), SHOW_ARGS, FULL);
		await advance(60_000);
		expect(screen.getByRole('alert')).toHaveTextContent('boom');
		expect(titlesIn('Wave 2')).toEqual(['Write queue']);
		broken = false;
		await advance(120_000);
		expect(screen.queryByRole('alert')).toBeNull();
	});

	it('slows down on any failed poll, says so and why, and keeps a dismissed reason away while it repeats', async () => {
		vi.useFakeTimers();
		vi.setSystemTime(new Date('2026-05-04T10:00:00Z'));
		const good = (): ToolResultLike => ok(snapshot());
		const tooLarge = (): ToolResultLike => fail('too_large', 'The answer is too large');
		let answer: () => ToolResultLike | Promise<ToolResultLike> = tooLarge;
		const ctx = setup(() => answer());
		await show(ctx, ok(snapshot()), SHOW_ARGS, { ...FULL, locale: 'en-GB', timeZone: 'UTC' });
		const dismiss = async () => { await fireEvent.click(screen.getByRole('button', { name: 'Dismiss notice' })); await settle(); };
		const calls = () => ctx.call.mock.calls.length;

		await advance(60_000);
		expect(calls()).toBe(1);
		expect(screen.getByRole('alert')).toHaveTextContent('The answer is too large');
		// The time of the last good answer, not of the failed try.
		expect(screen.getByRole('status')).toHaveTextContent(/^As of 10:00, retrying$/);
		expect(ctx.container.querySelector('.dot')).toHaveClass('slowed');
		expect(titlesIn('Wave 2')).toEqual(['Write queue']);
		await dismiss();
		await advance(119_999);
		expect(calls()).toBe(1);
		await advance(1);
		expect(calls()).toBe(2);
		expect(screen.queryByRole('alert')).toBeNull();

		// Another reason shows, whichever kind of failure it is.
		answer = () => fail('rate_limited', 'HTTP 429');
		await advance(120_000);
		expect(screen.getByRole('alert')).toHaveTextContent('Too many requests');
		answer = () => Promise.reject(new Error('Request timed out'));
		await advance(120_000);
		expect(screen.getByRole('alert')).toHaveTextContent('Request timed out');
		answer = () => ok({ nonsense: true });
		await advance(120_000);
		expect(screen.getByRole('alert')).toHaveTextContent('could not be reloaded');
		answer = tooLarge;
		await advance(120_000);
		await dismiss();

		// After a good answer the same reason is news again.
		answer = good;
		await advance(120_000);
		expect(screen.getByRole('status')).toHaveTextContent(/^Live$/);
		expect(ctx.container.querySelector('.dot')).not.toHaveClass('slowed');
		answer = tooLarge;
		await advance(60_000);
		expect(screen.getByRole('alert')).toHaveTextContent('The answer is too large');
	});

	it('shows a plan that has no ref by its title, and refreshes only with a ref the host sent', async () => {
		vi.useFakeTimers();
		const bare = ok(snapshot({ plan: { ...PLAN, ref: '' } }));
		const ctx = setup(() => bare);
		await show(ctx, bare, { ...SHOW_ARGS, ref: 'offline-sync' }, FULL);
		expect(region('Progress of Offline sync')).toBeInTheDocument();
		expect(ctx.container.querySelector('header .ref')).toBeNull();
		await advance(60_000);
		expect(ctx.call.mock.calls).toEqual([['pad_plan_progress', { ...SHOW_ARGS, ref: 'offline-sync' }]]);

		// No ref from the host either: nothing to ask for again.
		await show(ctx, bare, { action: 'show', workspace: 'demo' }, FULL);
		expect(vi.getTimerCount()).toBe(0);
		await advance(600_000);
		expect(screen.queryByRole('button', { name: 'Refresh' })).toBeNull();
		expect(screen.getByRole('status')).toHaveTextContent('As of');
		ctx.handlers().onHostContext?.({ displayMode: 'inline' });
		await settle();
		expect(screen.queryByRole('button', { name: 'Refresh' })).toBeNull();
		expect(ctx.call).toHaveBeenCalledTimes(1);
	});

	it('says so when an answer is not an error but cannot be read', async () => {
		const ctx = setup();
		for (const unreadable of [ok({ nonsense: true }), ok(undefined), { content: [{ type: 'text', text: 'hello' }] }]) {
			await show(ctx, unreadable);
			expect(screen.getByRole('alert')).toHaveTextContent('The plan could not be read');
			expect(screen.queryByRole('heading')).toBeNull();
		}
	});

	it('shows why "Try again" failed when the call is rate limited or times out', async () => {
		let answer: () => ToolResultLike | Promise<ToolResultLike> = () => fail('rate_limited', 'HTTP 429');
		const ctx = setup(() => answer());
		await show(ctx, fail('server_error', 'boom'));
		const retry = async () => { await fireEvent.click(screen.getByRole('button', { name: 'Try again' })); await settle(); };
		await retry();
		expect(screen.getByRole('alert')).toHaveTextContent('Too many requests');
		answer = () => Promise.reject(new Error('Request timed out'));
		await retry();
		expect(screen.getByRole('alert')).toHaveTextContent('Request timed out');
		answer = () => ok(snapshot());
		await retry();
		expect(screen.queryByRole('alert')).toBeNull();
		expect(screen.getByRole('heading', { level: 2 })).toHaveTextContent('Offline sync');
	});

	it('badges an archived plan and arms no poll', async () => {
		vi.useFakeTimers();
		const ctx = setup();
		await show(ctx, ok(snapshot({ plan: { ...PLAN, archived: true } })), SHOW_ARGS, FULL);
		expect(screen.getByText('Archived')).toBeInTheDocument();
		expect(vi.getTimerCount()).toBe(0);
		await advance(600_000);
		expect(ctx.call).not.toHaveBeenCalled();
		expect(screen.getByRole('button', { name: 'Refresh' })).toBeInTheDocument();
	});

	it('decides again on every answer: archived stops the poll, a refresh that is not archived starts it', async () => {
		vi.useFakeTimers();
		let archived = true;
		const ctx = setup(() => ok(snapshot({ plan: { ...PLAN, archived } })));
		await show(ctx, ok(snapshot()), SHOW_ARGS, FULL);
		// The poll itself brings the archived answer.
		await advance(60_000);
		expect(ctx.call).toHaveBeenCalledTimes(1);
		expect(screen.getByText('Archived')).toBeInTheDocument();
		await advance(600_000);
		expect(ctx.call).toHaveBeenCalledTimes(1);
		expect(vi.getTimerCount()).toBe(0);

		archived = false;
		await clickRefresh();
		expect(ctx.call).toHaveBeenCalledTimes(2);
		expect(screen.queryByText('Archived')).toBeNull();
		await advance(59_999);
		expect(ctx.call).toHaveBeenCalledTimes(2);
		await advance(1);
		expect(ctx.call).toHaveBeenCalledTimes(3);
	});

	it('says "Plan not found" for item_not_found and offers no card', async () => {
		vi.useFakeTimers();
		const ctx = setup();
		await show(ctx, fail('item_not_found', 'pad plan progress: 404'), SHOW_ARGS, FULL);
		expect(screen.getByRole('alert')).toHaveTextContent('Plan not found');
		expect(screen.queryByText(/404/)).toBeNull();
		expect(screen.queryByRole('heading')).toBeNull();
		await advance(600_000);
		expect(ctx.call).not.toHaveBeenCalled();
	});

	for (const code of ['item_not_found', 'not_found', 'unknown_workspace', 'permission_denied', 'auth_required']) {
		it(`clears the card and stops polling when a poll answers ${code}`, async () => {
			vi.useFakeTimers();
			const ctx = setup(() => fail(code, `message for ${code}`));
			await show(ctx, ok(snapshot()), SHOW_ARGS, FULL);
			await advance(60_000);
			expect(screen.getByRole('alert')).toHaveTextContent(code.endsWith('not_found') ? 'Plan not found' : `message for ${code}`);
			expect(screen.queryByRole('heading')).toBeNull();
			await advance(600_000);
			expect(ctx.call).toHaveBeenCalledTimes(1);
			expect(vi.getTimerCount()).toBe(0);
		});
	}

	it('ignores a late answer for an old plan, and keeps polling the new one', async () => {
		vi.useFakeTimers();
		let release!: (result: ToolResultLike) => void;
		const other = snapshot({ plan: { ...PLAN, ref: 'PLAN-2', title: 'Second plan' } });
		const ctx = setup((_tool, args) => args.ref === 'PLAN-1' ? new Promise<ToolResultLike>(resolve => { release = resolve; }) : ok(other));
		await show(ctx, ok(snapshot()), SHOW_ARGS, FULL);
		await advance(60_000);
		expect(ctx.call).toHaveBeenCalledTimes(1);
		await show(ctx, ok(other), { ...SHOW_ARGS, ref: 'PLAN-2' }, FULL);
		release(ok(snapshot({ plan: { ...PLAN, title: 'Stale' } })));
		await settle();
		expect(screen.getByRole('heading', { level: 2 })).toHaveTextContent('Second plan');
		await advance(60_000);
		expect(ctx.call).toHaveBeenCalledTimes(2);
		expect(ctx.call.mock.calls[1][1]).toMatchObject({ ref: 'PLAN-2' });
	});
});

describe('plan card status colors', () => {
	const source = (path: string) => readFileSync(resolve(__dirname, path), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '');
	const card = source('PlanProgress.svelte');
	const app = source('../app.css');
	const colors = source('../lib/utils/fieldColors.ts');
	/** Every variable statusColor answers, over each status its map lists and one it does not. */
	const returned = () => {
		const map = colors.slice(colors.indexOf('const STATUS_COLORS'), colors.indexOf('};', colors.indexOf('const STATUS_COLORS')));
		const statuses = [...map.matchAll(/^\s*([a-z_]+):/gm)].map(match => match[1]);
		expect(statuses.length).toBeGreaterThan(20);
		return [...new Set([...statuses, 'unlisted'].map(status => statusColor(status).slice(4, -1)))].sort();
	};
	/** The named variables' values in the first block that opens with `opener`. */
	const palette = (css: string, opener: string, names: string[]) => {
		const at = css.indexOf(opener);
		expect(at, `${opener} is in the file`).toBeGreaterThan(-1);
		const body = css.slice(at, css.indexOf('}', at));
		return Object.fromEntries(names.map(name => [name, body.match(new RegExp(`${name}:\\s*(#[0-9a-f]{6});`))?.[1]]));
	};

	it("defines every variable statusColor can answer, with app.css's light and dark values", () => {
		const all = returned();
		expect(all).toEqual(['--accent-amber', '--accent-gray', '--accent-green', '--accent-orange', '--status-blue', '--text-muted']);
		// The muted one follows the card's own muted text, so a host palette reaches it.
		expect(card).toMatch(/\.plan \{[^}]*--text-muted: var\(--muted\);/);
		const names = all.filter(name => name !== '--text-muted');
		const light = palette(app, '[data-theme="light"] {', names);
		const dark = palette(app, ':root {', names);
		for (const values of [light, dark]) expect(Object.values(values).filter(Boolean)).toHaveLength(names.length);
		expect(palette(card, ':global(:root) {', names)).toEqual(light);
		expect(palette(card, ":global(:root[data-theme='dark']) {", names)).toEqual(dark);
		expect(palette(card, ':global(:root:not([data-theme])) {', names)).toEqual(dark);
	});

	it('keeps pill text at 4.5:1 or more on the card, light and dark', () => {
		const rule = card.match(/\.state\.tinted \{[^}]*\}/)?.[0] ?? '';
		const tint = Number(rule.match(/background: color-mix\(in srgb, var\(--pill\) (\d+)%, transparent\);/)?.[1]) / 100;
		const ink = Number(rule.match(/[^-]color: color-mix\(in srgb, var\(--pill\) (\d+)%, var\(--text\)\);/)?.[1]) / 100;
		expect(tint).toBeGreaterThan(0);
		expect(ink).toBeGreaterThan(0);
		const rgb = (hex: string) => [1, 3, 5].map(at => parseInt(hex.slice(at, at + 2), 16));
		const mix = (a: number[], b: number[], share: number) => a.map((v, i) => share * v + (1 - share) * b[i]);
		const luminance = (c: number[]) => c.map(v => v / 255)
			.map(v => v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4)
			.reduce((sum, v, i) => sum + v * [0.2126, 0.7152, 0.0722][i], 0);
		const ratio = (a: number[], b: number[]) => {
			const [high, low] = [luminance(a), luminance(b)].sort((x, y) => y - x);
			return (high + 0.05) / (low + 0.05);
		};
		const names = ['--status-blue', '--accent-amber', '--accent-orange', '--accent-gray'];
		for (const opener of [':global(:root) {', ":global(:root[data-theme='dark']) {"]) {
			const own = palette(card, opener, ['--fallback-bg', '--fallback-text', '--fallback-muted', '--fallback-live', ...names]);
			const bg = rgb(own['--fallback-bg']!);
			for (const name of [...names, '--fallback-muted', '--fallback-live']) {
				const color = rgb(own[name]!);
				const found = ratio(mix(color, rgb(own['--fallback-text']!), ink), mix(color, bg, tint));
				expect(found, `${name} in ${opener}`).toBeGreaterThanOrEqual(4.5);
			}
		}
	});

	it('draws segments and swatches with the status color, and done with the live color', () => {
		expect(card).toMatch(/\.bar > span \{[^}]*background: var\(--swatch, var\(--border\)\);/);
		expect(card).toMatch(/\.legend i \{[^}]*background: var\(--swatch, var\(--border\)\);/);
		expect(card).toMatch(/\.bar > span\[data-tone='done'\] \{ background: var\(--live\); \}/);
		expect(card).toMatch(/\.legend li\[data-tone='done'\] i \{ background: var\(--live\); \}/);
		expect(card).toMatch(/\.legend li\[data-tone='abandoned'\] i \{[^}]*background: transparent;/);
		expect(card).not.toMatch(/--mix|--accent-cyan|--accent-purple/);
	});
});
