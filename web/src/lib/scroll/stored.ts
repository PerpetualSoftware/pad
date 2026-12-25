// Checks for values read back from session storage, which can hold an older shape.

export const isRecord = (value: unknown): value is Record<string, unknown> =>
	typeof value === 'object' && value !== null && !Array.isArray(value);

/** The strings in a stored list, each once; none for anything that is not a list. */
export const readKeys = (value: unknown): string[] =>
	Array.isArray(value) ? [...new Set(value.filter((key): key is string => typeof key === 'string' && key !== ''))] : [];

/** A stored scroll offset, or 0 for anything that cannot be one. */
export const readOffset = (value: unknown): number =>
	typeof value === 'number' && Number.isFinite(value) && value > 0 ? value : 0;

/** An offset, and where the content started inside its scroller when it was read. */
export interface OffsetFrom {
	y: number;
	start?: number;
}

/** A stored `OffsetFrom`. An older value is the offset alone. */
export function readOffsetFrom(value: unknown): OffsetFrom {
	if (!isRecord(value)) return { y: readOffset(value) };
	const { y, start } = value;
	return typeof start === 'number' && Number.isFinite(start) ? { y: readOffset(y), start } : { y: readOffset(y) };
}
