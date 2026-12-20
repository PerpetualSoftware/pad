import type { AdminDailyPoint } from '$lib/types';

// Refusal counts and the DAU series both start on the day recording began,
// while history_since also covers backfilled signup days, so the first day
// with recorded activity marks where both series really start.
export function analyticsHistory(days: AdminDailyPoint[]) {
	const firstActiveDay = days.find(day => day.count > 0);
	const dau = days.map(day => ({
		...day,
		recorded: firstActiveDay !== undefined && day.date >= firstActiveDay.date
	}));

	const partial = firstActiveDay === undefined || firstActiveDay.date > days[0].date;
	const refusalNote = partial
		? `Refusal counts start on ${firstActiveDay?.date ?? 'the first recorded day'}.`
		: '';
	return { dau, refusalNote };
}
