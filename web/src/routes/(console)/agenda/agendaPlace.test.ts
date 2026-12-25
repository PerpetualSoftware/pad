import { describe, expect, it } from 'vitest';
import { calendarDate, readAgendaPlace, type AgendaPlace } from './agendaPlace';

const place: AgendaPlace = { mode: 'day', day: '2026-11-12', stripAnchor: '2026-11-09', surface: 'list', surfaceScroll: { agenda: 80, list: 300.5 }, rest: true, tab: 'none', all: true, top: 300.5 };

describe('readAgendaPlace', () => {
	it('keeps a place as it was stored', () => expect(readAgendaPlace(place)).toEqual(place));

	it("keeps '' for no chosen day", () => expect(readAgendaPlace({ ...place, day: '' })?.day).toBe(''));

	it('uses the default for each part that does not hold up', () => {
		const none = { mode: 'week', day: '', stripAnchor: '', surface: 'agenda', surfaceScroll: { agenda: 0, list: 0 }, rest: false, tab: 'priority', all: false, top: 0 };
		expect(readAgendaPlace({ mode: 'week' })).toEqual(none);
		expect(readAgendaPlace({ mode: 'week', day: '2026-02-30', stripAnchor: 20261109, surface: 'grid', surfaceScroll: 4, rest: 1, tab: 'done', all: 'true', top: Infinity })).toEqual(none);
		expect(readAgendaPlace({ mode: 'week', surfaceScroll: { agenda: '80', list: -1 } })).toEqual(none);
	});

	it.each([null, undefined, 'week', [], {}, { mode: 'year', day: '2026-11-12' }])('is null for %j', (stored) => expect(readAgendaPlace(stored)).toBeNull());
});

it.each([['2024-02-29', true], ['2026-02-29', false], ['2026-13-01', false], ['2026-1-1', false], ['', false], [null, false]])(
	'calendarDate(%j) is a real date: %s',
	(value, real) => expect(calendarDate(value)).toBe(real ? value : '')
);
