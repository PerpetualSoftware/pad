import { describe, expect, it } from 'vitest';
import { BUILTIN_DATE_FORMAT_IDS, formatBuiltinDate, isBuiltinDateFormat } from './dates';

// TASK-4076: built-in XLSX date number formats (ids 14-22, 45-47) rendered as
// fixed ISO-style strings in UTC; anything else is the caller's raw value.

describe('isBuiltinDateFormat', () => {
	it('is exactly ids 14-22 and 45-47', () => {
		const ids = Array.from({ length: 200 }, (_, i) => i).filter(isBuiltinDateFormat);
		expect(ids).toEqual([14, 15, 16, 17, 18, 19, 20, 21, 22, 45, 46, 47]);
		expect([...BUILTIN_DATE_FORMAT_IDS].sort((a, b) => a - b)).toEqual(ids);
	});
});

describe('formatBuiltinDate', () => {
	// [serial, id, date1904, expected]
	const cases: [number, number, boolean, string | null][] = [
		// 1900 system dates, including the fictional 1900-02-29 (serial 60).
		[1, 14, false, '1900-01-01'],
		[59, 14, false, '1900-02-28'],
		[60, 14, false, '1900-02-29'],
		[61, 14, false, '1900-03-01'],
		[45292, 14, false, '2024-01-01'],
		[45306, 15, false, '2024-01-15'],
		[45306, 16, false, '2024-01-15'],
		[45306, 17, false, '2024-01-15'],
		[45306.75, 14, false, '2024-01-15'],
		[2958465, 14, false, '9999-12-31'],
		// 1904 system.
		[0, 14, true, '1904-01-01'],
		[43844, 14, true, '2024-01-15'],
		[43844.5, 22, true, '2024-01-15 12:00'],
		// Date and time.
		[45306.5, 22, false, '2024-01-15 12:00'],
		[60.5, 22, false, '1900-02-29 12:00'],
		[45306.99999999, 22, false, '2024-01-16 00:00'],
		// Time of day.
		[0.75, 18, false, '18:00'],
		[0.75, 20, false, '18:00'],
		[0.5 + 5 / 86400, 19, false, '12:00:05'],
		[0.5 + 5 / 86400, 21, false, '12:00:05'],
		[45306.25, 20, false, '06:00'],
		[0, 20, false, '00:00'],
		[0.99999999, 21, false, '00:00:00'],
		[(10 * 3600 + 30 * 60 + 59) / 86400, 20, false, '10:30'],
		// Elapsed and minute formats.
		[3725 / 86400, 45, false, '02:05'],
		[1.5, 46, false, '36:00:00'],
		[1 / 24, 46, false, '1:00:00'],
		[62.3 / 86400, 47, false, '01:02.3'],
		// Out of range, or not a built-in date id: the caller shows the raw value.
		[-1, 14, false, null],
		[-0.5, 20, false, null],
		[0, 14, false, null],
		[0.5, 22, false, null],
		[2958466, 14, false, null],
		[-1, 14, true, null],
		[Number.NaN, 14, false, null],
		[Number.POSITIVE_INFINITY, 46, false, null],
		[45306, 0, false, null],
		[45306, 13, false, null],
		[45306, 23, false, null],
		[45306, 164, false, null]
	];

	it.each(cases)('serial %s, id %s, date1904 %s -> %s', (serial, id, date1904, expected) => {
		expect(formatBuiltinDate(serial, id, date1904)).toBe(expected);
	});
});
