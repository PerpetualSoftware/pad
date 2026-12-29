import type { FieldDef, ItemCopyPreflight } from '#lib/types/index.ts';

/**
 * What a SAME-WORKSPACE move would lose, read from the copy preflight
 * (BUG-5520).
 *
 * The preflight is written for copies, so its `assignment` rows are ignored
 * here: a move inside a workspace keeps the assignee and the agent role.
 */
export type MoveLoss =
	| { kind: 'removed'; key: string; label: string }
	| { kind: 'replaced'; key: string; label: string; from: unknown; to: unknown };

function isPopulated(v: unknown): boolean {
	if (v === null || v === undefined || v === '') return false;
	return !(Array.isArray(v) && v.length === 0);
}

function parsed(v: unknown): unknown {
	if (typeof v !== 'string') return v;
	try {
		return JSON.parse(v);
	} catch {
		return v;
	}
}

/** Equal by value. A default may be stored as text ("5", "true"), so text is
 *  read as its typed form when the other side is not text. */
function sameValue(a: unknown, b: unknown): boolean {
	if (typeof a === 'string' && typeof b === 'string') return a === b;
	return JSON.stringify(parsed(a)) === JSON.stringify(parsed(b));
}

export function moveLosses(
	preflight: ItemCopyPreflight,
	sourceFields: Record<string, unknown>,
	sourceSchemaFields: FieldDef[]
): MoveLoss[] {
	const defs = new Map(sourceSchemaFields.map((f) => [f.key, f]));
	const labelOf = (row: { key: string; label?: string }) =>
		row.label || defs.get(row.key)?.label || row.key;
	// A value equal to the source field's own default was entered by nobody.
	const wasEntered = (key: string) => {
		const value = sourceFields[key];
		if (!isPopulated(value)) return false;
		const def = defs.get(key)?.default;
		return !isPopulated(def) || !sameValue(value, def);
	};

	const losses: MoveLoss[] = [];
	for (const row of preflight.fields.dropped) {
		if (row.kind !== 'field' || !wasEntered(row.key)) continue;
		losses.push({ kind: 'removed', key: row.key, label: labelOf(row) });
	}
	// The server leaves a key out of `dropped` when a destination default
	// filled it, so an overwritten value shows only here.
	for (const row of preflight.fields.carried) {
		if (row.from !== 'default' || !wasEntered(row.key)) continue;
		const from = sourceFields[row.key];
		if (sameValue(from, row.value)) continue;
		losses.push({ kind: 'replaced', key: row.key, label: labelOf(row), from, to: row.value });
	}
	return losses;
}

/** "A", "A and B", "A, B and C". */
function plainList(parts: string[]): string {
	if (parts.length < 2) return parts.join('');
	return `${parts.slice(0, -1).join(', ')} and ${parts[parts.length - 1]}`;
}

function valueText(v: unknown): string {
	if (Array.isArray(v)) return v.map(valueText).join(', ');
	if (typeof v === 'object' && v !== null) return JSON.stringify(v);
	return String(v);
}

export function moveLossLabels(losses: MoveLoss[]): string {
	return plainList(losses.map((l) => l.label));
}

/** The dialog's notice. Empty when nothing is lost. */
export function moveLossSentence(collectionName: string, losses: MoveLoss[]): string {
	const removed: string[] = [];
	const replaced: string[] = [];
	for (const l of losses) {
		if (l.kind === 'removed') removed.push(l.label);
		else replaced.push(`${l.label} from ${valueText(l.from)} to ${valueText(l.to)}`);
	}
	const change = `change ${plainList(replaced)}.`;
	if (removed.length === 0) {
		return replaced.length === 0 ? '' : `Moving to ${collectionName} will ${change}`;
	}
	const remove = `Moving to ${collectionName} will remove ${plainList(removed)}.`;
	return replaced.length === 0 ? remove : `${remove} It will also ${change}`;
}
