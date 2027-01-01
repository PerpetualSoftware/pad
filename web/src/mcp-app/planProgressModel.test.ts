import { describe, expect, it } from 'vitest';
import { statusColor } from '../lib/utils/fieldColors';
import { nextDelay } from './boardModel';
import { barModel, groupWaves, parsePlanProgress, PLAN_POLL_MS, type PlanCount } from './planProgressModel';

const child = (id: string, wave: number, over: Record<string, unknown> = {}) => ({
	id, ref: `TASK-${id}`, title: `Title ${id}`, status: 'open', terminal: false, abandoned: false, assignee: '', wave, blockers: [], ...over
});
const count = (status: string, n: number, over: Partial<PlanCount> = {}): PlanCount => ({ status, terminal: false, abandoned: false, count: n, ...over });
const answer = (over: Record<string, unknown> = {}) => ({
	workspace: 'demo', plan: { ref: 'PLAN-1', title: 'Offline sync', status: 'active', terminal: false, archived: false },
	progress: { done: 1, total: 3 }, counts: [count('open', 2), count('done', 1, { terminal: true })],
	children: [child('1', 1)], references: [], has_cycle: false, truncated: false, ...over
});

describe('parsePlanProgress', () => {
	it('accepts a tool answer', () => {
		const parsed = parsePlanProgress(answer({ references: [{ id: 'd', ref: 'DOC-1', title: 'Protocol', status: 'draft' }] }));
		expect(parsed).toMatchObject({ workspace: 'demo', plan: { ref: 'PLAN-1', archived: false }, progress: { done: 1, total: 3 } });
		expect(parsed?.children).toHaveLength(1);
		// An item can lack a ref.
		for (const plan of [{ title: 'x' }, { title: 'x', ref: '' }]) expect(parsePlanProgress(answer({ plan }))?.plan).toMatchObject({ ref: '', title: 'x' });
		expect(parsed?.references).toEqual([{ id: 'd', ref: 'DOC-1', title: 'Protocol', status: 'draft' }]);
	});

	it('refuses other shapes', () => {
		for (const bad of [null, 'x', [], {}, answer({ workspace: 3 }), answer({ plan: null }),
			answer({ progress: null }), answer({ progress: { done: '1', total: 3 } }), answer({ children: null }),
			answer({ counts: {} }), answer({ references: undefined })]) {
			expect(parsePlanProgress(bad), JSON.stringify(bad)).toBeNull();
		}
	});

	it('keeps good rows, drops malformed ones and repeated ids', () => {
		const parsed = parsePlanProgress(answer({
			children: [child('1', 1), null, 'x', child('', 1), child('2', 0), { ...child('3', 1), wave: 'two' }, child('1', 2), child('4', 2, {
				blockers: [null, { ref: 'TASK-9', title: 'T', status: 'open', terminal: false, in_plan: false }, { ref: 'TASK-9' }, { title: 'no ref' }]
			})],
			references: [{ id: 'd', ref: 'DOC-1' }, { id: 'd', ref: 'DOC-2' }, { ref: 'DOC-3' }],
			counts: [count('open', 2), count('open', 9), count('open', 1, { terminal: true }), { status: 'x' }, null]
		}))!;
		expect(parsed.children.map(c => c.id)).toEqual(['1', '4']);
		expect(parsed.children[1].blockers).toEqual([{ ref: 'TASK-9', title: 'T', status: 'open', terminal: false, in_plan: false }]);
		expect(parsed.references.map(r => r.ref)).toEqual(['DOC-1']);
		expect(parsed.counts).toEqual([count('open', 2), count('open', 1, { terminal: true })]);
	});

	it('reads archived, and defaults the flags to false', () => {
		expect(parsePlanProgress(answer({ plan: { ref: 'PLAN-1', archived: true } }))?.plan.archived).toBe(true);
		const bare = parsePlanProgress(answer({ plan: { ref: 'PLAN-1' }, has_cycle: undefined, truncated: undefined }))!;
		expect(bare.plan).toEqual({ ref: 'PLAN-1', title: '', status: '', terminal: false, archived: false });
		expect([bare.has_cycle, bare.truncated]).toEqual([false, false]);
	});
});

describe('groupWaves', () => {
	it('orders the waves and keeps the server order inside one', () => {
		const rows = parsePlanProgress(answer({ children: [child('c', 3), child('b', 1), child('a', 1)] }))!.children;
		expect(groupWaves(rows).map(w => [w.wave, w.children.map(c => c.id)])).toEqual([[1, ['b', 'a']], [3, ['c']]]);
	});
});

describe('barModel', () => {
	const of = (progress: { done: number; total: number }, counts: PlanCount[]) => barModel(parsePlanProgress(answer({ progress, counts }))!);

	it('draws one segment per counted entry and leaves abandoned ones to the legend', () => {
		const model = of({ done: 1, total: 3 }, [count('open', 2), count('done', 1, { terminal: true }), count('cancelled', 1, { terminal: true, abandoned: true })]);
		expect(model.segments.map(s => [s.label, s.count, s.tone])).toEqual([['open', 2, 'open'], ['done', 1, 'done']]);
		expect(model.legend.map(s => [s.label, s.count, s.tone])).toEqual([['open', 2, 'open'], ['done', 1, 'done'], ['cancelled', 1, 'abandoned']]);
	});

	const colors = (entries: { label: string; color?: string }[]) => entries.map(s => [s.label, s.color]);

	it("gives each open entry pad's color for its status name, and no other entry one", () => {
		const model = of({ done: 1, total: 6 }, [
			count('open', 1), count('in-progress', 1), count('review', 1), count('blocked', 1), count('waiting', 1),
			count('done', 1, { terminal: true }), count('cancelled', 1, { terminal: true, abandoned: true })
		]);
		const open = ['open', 'in-progress', 'review', 'blocked', 'waiting'].map(name => [name, statusColor(name)]);
		expect(colors(model.segments)).toEqual([...open, ['done', undefined]]);
		expect(colors(model.legend)).toEqual([...open, ['done', undefined], ['cancelled', undefined]]);
		expect(statusColor('open')).not.toBe(statusColor('in-progress'));
	});

	it('keeps the color of a status when another open status empties', () => {
		const color = (model: ReturnType<typeof of>) => model.segments.find(s => s.label === 'in-progress')?.color;
		const both = of({ done: 0, total: 2 }, [count('open', 1), count('in-progress', 1)]);
		const alone = of({ done: 0, total: 1 }, [count('in-progress', 1)]);
		expect(color(both)).toBe('var(--accent-amber)');
		expect(color(alone)).toBe('var(--accent-amber)');
	});

	it("draws an open status that pad colors green, or does not know, in the muted color", () => {
		const names = ['active', 'approved', 'Done', 'waiting', '', '__proto__'];
		expect(['active', 'approved', 'Done'].map(statusColor)).toEqual(Array(3).fill('var(--accent-green)'));
		const model = of({ done: 0, total: names.length }, names.map(name => count(name, 1)));
		expect(model.segments.map(s => s.color)).toEqual(names.map(() => 'var(--text-muted)'));
	});

	it('leaves a finished entry to the done tone whatever its name', () => {
		const model = of({ done: 3, total: 3 }, ['blocked', 'active', 'in-progress'].map(name => count(name, 1, { terminal: true })));
		expect(model.segments.map(s => [s.tone, s.color])).toEqual(Array(3).fill(['done', undefined]));
	});

	it('leaves the progress fallback uncolored', () => {
		const model = of({ done: 1, total: 3 }, [count('open', 5), count('review', 1)]);
		expect(colors(model.segments)).toEqual([['done', undefined], ['remaining', undefined]]);
	});

	it('falls back to progress when counts do not add up, in total or in done', () => {
		for (const counts of [[count('open', 2)], [count('open', 3)]]) {
			const model = of({ done: 1, total: 3 }, [...counts, count('cancelled', 1, { terminal: true, abandoned: true })]);
			expect(model.segments.map(s => [s.label, s.count, s.tone])).toEqual([['done', 1, 'done'], ['remaining', 2, 'open']]);
			expect(model.legend.map(s => s.label)).toEqual(['done', 'remaining', 'cancelled']);
		}
	});

	it('draws no bar when there is no work', () => {
		const model = of({ done: 0, total: 0 }, [count('cancelled', 2, { terminal: true, abandoned: true })]);
		expect(model.segments).toEqual([]);
		expect(model.legend.map(s => s.label)).toEqual(['cancelled']);
	});

	it('tells a closed entry apart from an open one with the same status, under distinct keys', () => {
		const model = of({ done: 1, total: 2 }, [count('open', 1), count('open', 1, { terminal: true })]);
		expect(model.legend.map(s => s.label)).toEqual(['open', 'open (closed)']);
		expect(new Set(model.legend.map(s => s.key)).size).toBe(2);
	});

	it('names an empty status', () => {
		expect(of({ done: 0, total: 1 }, [count('', 1)]).legend.map(s => s.label)).toEqual(['no status']);
	});
});

describe('poll pace', () => {
	it('runs every 60 seconds and backs off to 120', () => {
		expect(PLAN_POLL_MS).toBe(60_000);
		expect(nextDelay(0, false, PLAN_POLL_MS)).toBe(60_000);
		expect(nextDelay(60_000, true, PLAN_POLL_MS)).toBe(120_000);
		expect(nextDelay(120_000, true, PLAN_POLL_MS)).toBe(120_000);
		expect(nextDelay(120_000, false, PLAN_POLL_MS)).toBe(60_000);
		expect(nextDelay(0, true, PLAN_POLL_MS)).toBe(120_000);
	});
});
