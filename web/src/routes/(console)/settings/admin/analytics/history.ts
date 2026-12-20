import type { AdminDailyPoint } from '$lib/types';

export function analyticsHistory(days: AdminDailyPoint[], historySince: string | null) {
	const firstActiveDay = days.find(day => day.count > 0);
	const dau = days.map(day => ({
		...day,
		recorded: firstActiveDay !== undefined && day.date >= firstActiveDay.date
	}));

	const partial = historySince === null || historySince > days[0]?.date;
	const refusalNote = partial
		? `Refusal counts start on ${historySince ?? 'the first recorded day'}.`
		: '';
	return { dau, refusalNote };
}
