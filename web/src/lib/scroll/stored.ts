// Checks for values read back from the browser's storage, which can hold an older shape.

export const isRecord = (value: unknown): value is Record<string, unknown> =>
	typeof value === 'object' && value !== null && !Array.isArray(value);

/** The strings in a stored list, each once; none for anything that is not a list. */
export const readKeys = (value: unknown): string[] =>
	Array.isArray(value) ? [...new Set(value.filter((key): key is string => typeof key === 'string' && key !== ''))] : [];

/** A stored scroll offset, or 0 for anything that cannot be one. */
export const readOffset = (value: unknown): number =>
	typeof value === 'number' && Number.isFinite(value) && value > 0 ? value : 0;

/** A row, and how far its top was from its scroller's top edge: negative when it was cut off there. */
export interface RowPlace {
	key: string;
	top: number;
}

/** An offset, with where the content started inside its scroller and a row that showed when it was read. */
export interface OffsetFrom {
	y: number;
	start?: number;
	row?: RowPlace;
}

const isFiniteNumber = (value: unknown): value is number => typeof value === 'number' && Number.isFinite(value);

/** A stored `OffsetFrom`. An older value is the offset alone. */
export function readOffsetFrom(value: unknown): OffsetFrom {
	if (!isRecord(value)) return { y: readOffset(value) };
	const { y, start, row } = value;
	const from: OffsetFrom = { y: readOffset(y) };
	if (isFiniteNumber(start)) from.start = start;
	if (isRecord(row) && typeof row.key === 'string' && row.key !== '' && isFiniteNumber(row.top)) {
		from.row = { key: row.key, top: row.top };
	}
	return from;
}
