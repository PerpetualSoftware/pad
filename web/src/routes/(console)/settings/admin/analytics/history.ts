import type { AdminDailyPoint } from '#lib/types/index.ts';

// Refusal counts and the DAU series exist only from recordingSince, the first
// day the live recorder ran. A zero DAU day on or after it is a recorded day
// with no activity; null means nothing has been recorded yet.
export function analyticsHistory(days: AdminDailyPoint[], recordingSince: string | null) {
	const dau = days.map(day => ({
		...day,
		recorded: recordingSince !== null && day.date >= recordingSince
	}));

	let refusalNote = '';
	if (recordingSince === null) refusalNote = 'Refusal counts have not been recorded yet.';
	else if (days.length > 0 && recordingSince > days[0].date) {
		refusalNote = `Refusal counts start on ${recordingSince}.`;
	}
	return { dau, refusalNote };
}
