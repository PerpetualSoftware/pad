/**
 * Built-in XLSX date and time number formats for the spreadsheet preview
 * (TASK-4076, lead ruling 10-26 Q4). Ids 14-22 and 45-47 render as fixed
 * ISO-style strings in UTC, whatever `<numFmts>` says about them; every other
 * format shows the stored value. No locale, no time zone: the same file shows
 * the same text everywhere.
 *
 *   14-17  YYYY-MM-DD           (m/d/yyyy, d-mmm-yy, d-mmm, mmm-yy)
 *   18, 20 HH:MM                (h:mm AM/PM, h:mm)
 *   19, 21 HH:MM:SS             (h:mm:ss AM/PM, h:mm:ss)
 *   22     YYYY-MM-DD HH:MM     (m/d/yyyy h:mm)
 *   45     MM:SS                (mm:ss, minutes within the hour)
 *   46     H:MM:SS              ([h]:mm:ss, elapsed hours)
 *   47     MM:SS.T              (mm:ss.0)
 *
 * Serials: in the 1900 system serial 1 is 1900-01-01 and serial 60 is the
 * fictional 1900-02-29 that Excel keeps for Lotus compatibility; in the 1904
 * system serial 0 is 1904-01-01. A serial outside 1900/1904-01-01 ..
 * 9999-12-31, negative, or not finite returns null and the caller shows the
 * raw value.
 */

export const BUILTIN_DATE_FORMAT_IDS: ReadonlySet<number> = new Set([14, 15, 16, 17, 18, 19, 20, 21, 22, 45, 46, 47]);

export function isBuiltinDateFormat(id: number): boolean {
	return BUILTIN_DATE_FORMAT_IDS.has(id);
}

const DAY_SECONDS = 86400;
const DAY_MS = DAY_SECONDS * 1000;
/** Last serial day that is 9999-12-31, per system. */
const MAX_DAY_1900 = 2958465;
const MAX_DAY_1904 = 2957003;
/** Serial day 0 in each system, so day N is base + N days (1900 corrected for serial 60 below). */
const BASE_1900_BEFORE_LEAP = Date.UTC(1899, 11, 31);
const BASE_1900_AFTER_LEAP = Date.UTC(1899, 11, 30);
const BASE_1904 = Date.UTC(1904, 0, 1);

const pad = (n: number, width = 2) => String(n).padStart(width, '0');

function isoDate(day: number, date1904: boolean): string {
	if (!date1904 && day === 60) return '1900-02-29';
	const ms = date1904 ? BASE_1904 + day * DAY_MS : (day < 60 ? BASE_1900_BEFORE_LEAP : BASE_1900_AFTER_LEAP) + day * DAY_MS;
	const d = new Date(ms);
	return `${pad(d.getUTCFullYear(), 4)}-${pad(d.getUTCMonth() + 1)}-${pad(d.getUTCDate())}`;
}

/**
 * The text a built-in date id shows for `serial`, or null when `id` is not a
 * built-in date id or the serial is out of range (the caller shows the raw value).
 */
export function formatBuiltinDate(serial: number, id: number, date1904: boolean): string | null {
	if (!isBuiltinDateFormat(id) || !Number.isFinite(serial) || serial < 0) return null;
	const maxDay = date1904 ? MAX_DAY_1904 : MAX_DAY_1900;
	if (serial >= maxDay + 1) return null;

	if (id === 47) {
		const tenths = Math.round(serial * DAY_SECONDS * 10);
		const seconds = Math.floor(tenths / 10);
		return `${pad(Math.floor(seconds / 60) % 60)}:${pad(seconds % 60)}.${tenths % 10}`;
	}

	// Round to the second once, so a carry moves minutes, hours and the day together.
	const total = Math.round(serial * DAY_SECONDS);
	const day = Math.floor(total / DAY_SECONDS);
	const ofDay = total - day * DAY_SECONDS;
	const hh = pad(Math.floor(ofDay / 3600));
	const mm = pad(Math.floor(ofDay / 60) % 60);
	const ss = pad(ofDay % 60);

	switch (id) {
		case 18:
		case 20:
			return `${hh}:${mm}`;
		case 19:
		case 21:
			return `${hh}:${mm}:${ss}`;
		case 45:
			return `${pad(Math.floor(total / 60) % 60)}:${pad(total % 60)}`;
		case 46:
			return `${Math.floor(total / 3600)}:${pad(Math.floor(total / 60) % 60)}:${pad(total % 60)}`;
	}

	// 14-17 and 22 carry a date: the day must name a real calendar day.
	if (day < (date1904 ? 0 : 1) || day > maxDay) return null;
	const date = isoDate(day, date1904);
	return id === 22 ? `${date} ${hh}:${mm}` : date;
}
