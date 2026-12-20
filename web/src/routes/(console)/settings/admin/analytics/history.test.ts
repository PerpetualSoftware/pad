import { expect, it } from 'vitest';
import { analyticsHistory } from './history';

const days = [
	{ date: '2026-06-01', count: 0 },
	{ date: '2026-06-02', count: 0 },
	{ date: '2026-06-03', count: 4 },
	{ date: '2026-06-04', count: 0 }
];

it('marks only DAU days before the first positive count as unrecorded', () => {
	const { dau } = analyticsHistory(days, '2026-05-01');
	expect(dau.map(day => day.recorded)).toEqual([false, false, true, true]);
});

it('shows a refusal note for missing or partial history only', () => {
	expect(analyticsHistory(days, null).refusalNote).toBe('Refusal counts start on the first recorded day.');
	expect(analyticsHistory(days, '2026-06-02').refusalNote).toBe('Refusal counts start on 2026-06-02.');
	expect(analyticsHistory(days, '2026-06-01').refusalNote).toBe('');
	expect(analyticsHistory(days, '2026-05-31').refusalNote).toBe('');
});
