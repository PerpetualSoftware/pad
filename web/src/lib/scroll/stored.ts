// Checks for values read back from session storage, which can hold an older shape.

export const isRecord = (value: unknown): value is Record<string, unknown> =>
	typeof value === 'object' && value !== null && !Array.isArray(value);

/** A stored scroll offset, or 0 for anything that cannot be one. */
export const readOffset = (value: unknown): number =>
	typeof value === 'number' && Number.isFinite(value) && value > 0 ? value : 0;
