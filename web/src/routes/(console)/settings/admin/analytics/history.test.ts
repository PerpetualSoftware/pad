import { expect, it } from 'vitest';
import { analyticsHistory } from './history';

const days = [
	{ date: '2026-06-01', count: 0 },
	{ date: '2026-06-02', count: 0 },
	{ date: '2026-06-03', count: 4 },
	{ date: '2026-06-04', count: 0 }
];

it('marks DAU days before recording began as unrecorded, and recorded zero days as recorded', () => {
	expect(analyticsHistory(days, '2026-06-02').dau.map(day => day.recorded)).toEqual([false, true, true, true]);
	expect(analyticsHistory(days, '2026-05-01').dau.every(day => day.recorded)).toBe(true);
	expect(analyticsHistory(days, null).dau.some(day => day.recorded)).toBe(false);
});

it('notes when refusal counts start only when recording began inside the window', () => {
	expect(analyticsHistory(days, '2026-06-02').refusalNote).toBe('Refusal counts start on 2026-06-02.');
	expect(analyticsHistory(days, '2026-06-01').refusalNote).toBe('');
	expect(analyticsHistory(days, '2026-05-31').refusalNote).toBe('');
	expect(analyticsHistory(days, null).refusalNote).toBe('Refusal counts have not been recorded yet.');
});
