import { expect, it } from 'vitest';
import { analyticsHistory } from './history';

const days = [
	{ date: '2026-06-01', count: 0 },
	{ date: '2026-06-02', count: 0 },
	{ date: '2026-06-03', count: 4 },
	{ date: '2026-06-04', count: 0 }
];

it('marks only DAU days before the first positive count as unrecorded', () => {
	const { dau } = analyticsHistory(days);
	expect(dau.map(day => day.recorded)).toEqual([false, false, true, true]);
});

it('dates the refusal note from the first recorded DAU day', () => {
	expect(analyticsHistory(days).refusalNote).toBe('Refusal counts start on 2026-06-03.');
	expect(analyticsHistory(days.map(day => ({ ...day, count: 0 }))).refusalNote)
		.toBe('Refusal counts start on the first recorded day.');
	expect(analyticsHistory(days.map(day => ({ ...day, count: 1 }))).refusalNote).toBe('');
});
