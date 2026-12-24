import { isMod } from '#lib/utils/keyboard.ts';
import { isTextEntryTarget } from '#lib/a11y/textEntryTarget.ts';

export type FieldSnapshot = { present: false } | { present: true; value: unknown };

export interface OrderChange {
	id: string;
	before: number;
	after: number;
}

export interface MoveScope {
	ws: string;
	collectionId: string;
	epoch: number;
}

export type MoveStepDir = 'undo' | 'redo';

export interface MoveRecord {
	ws: string;
	collectionId: string;
	epoch: number;
	itemId: string;
	field?: { key: string; before: FieldSnapshot; after: FieldSnapshot };
	orders: OrderChange[];
	inFlight: number;
	prevLast: MoveRecord | null;
	prevRedo: MoveRecord | null;
}

export interface MoveUndoRow {
	id: string;
	collection_id: string;
	deleted_at?: string | null;
	seq?: number;
	sort_order: number;
	fields?: string;
}

export type CheckStepResult =
	| { ok: true }
	| { ok: false; reason: 'gone' | 'forbidden' | 'busy' | 'changed' };

export interface StepTargets {
	field?: { key: string; value: unknown };
	writes: { id: string; sort_order: number }[];
}

export function snapshotField(fields: Record<string, unknown>, key: string): FieldSnapshot {
	if (Object.prototype.hasOwnProperty.call(fields, key) && fields[key] !== undefined) {
		return { present: true, value: fields[key] };
	}
	return { present: false };
}

function canonicalize(value: unknown): unknown {
	if (Array.isArray(value)) {
		return value.map((item) => canonicalize(item));
	}
	if (value !== null && typeof value === 'object') {
		const out: Record<string, unknown> = {};
		const record = value as Record<string, unknown>;
		for (const key of Object.keys(record).sort()) {
			if (record[key] !== undefined) {
				out[key] = canonicalize(record[key]);
			}
		}
		return out;
	}
	return value;
}

export function snapshotEquals(a: FieldSnapshot, b: FieldSnapshot): boolean {
	if (a.present !== b.present) return false;
	if (!a.present && !b.present) return true;
	return JSON.stringify(canonicalize((a as { present: true; value: unknown }).value)) ===
		JSON.stringify(canonicalize((b as { present: true; value: unknown }).value));
}

export function snapshotWriteValue(s: FieldSnapshot): unknown {
	return s.present ? s.value : null;
}

function defaultFieldsOf(row: MoveUndoRow): Record<string, unknown> {
	if (!row.fields) return {};
	try {
		const parsed = JSON.parse(row.fields);
		return parsed && typeof parsed === 'object' && !Array.isArray(parsed)
			? (parsed as Record<string, unknown>)
			: {};
	} catch {
		return {};
	}
}

export function checkStep<Row extends MoveUndoRow>(
	r: MoveRecord,
	dir: MoveStepDir,
	lookup: (id: string) => Row | null | undefined,
	canEdit: (row: Row) => boolean,
	busy: (id: string) => boolean,
	fieldsOf: (row: Row) => Record<string, unknown> = defaultFieldsOf
): CheckStepResult {
	const touchedIds: string[] = [];
	const seen = new Set<string>();
	const addId = (id: string) => {
		if (!seen.has(id)) {
			seen.add(id);
			touchedIds.push(id);
		}
	};
	addId(r.itemId);
	for (const o of r.orders) addId(o.id);

	const rows = new Map<string, Row>();
	for (const id of touchedIds) {
		const row = lookup(id);
		if (!row || row.collection_id !== r.collectionId || Boolean(row.deleted_at)) {
			return { ok: false, reason: 'gone' };
		}
		rows.set(id, row);
	}

	for (const id of touchedIds) {
		const row = rows.get(id)!;
		if (!canEdit(row)) return { ok: false, reason: 'forbidden' };
	}

	for (const id of touchedIds) {
		const row = rows.get(id)!;
		if (row.seq === undefined || busy(id)) return { ok: false, reason: 'busy' };
	}

	if (r.field) {
		const itemRow = rows.get(r.itemId)!;
		const expected = dir === 'undo' ? r.field.after : r.field.before;
		const actual = snapshotField(fieldsOf(itemRow), r.field.key);
		if (!snapshotEquals(actual, expected)) {
			return { ok: false, reason: 'changed' };
		}
	}

	for (const o of r.orders) {
		const row = rows.get(o.id)!;
		const expectedOrder = dir === 'undo' ? o.after : o.before;
		if (row.sort_order !== expectedOrder) {
			return { ok: false, reason: 'changed' };
		}
	}

	return { ok: true };
}

export function stepTargets(r: MoveRecord, dir: MoveStepDir): StepTargets {
	const field = r.field
		? {
				key: r.field.key,
				value: snapshotWriteValue(dir === 'undo' ? r.field.before : r.field.after),
			}
		: undefined;
	const writes = r.orders.map((o) => ({
		id: o.id,
		sort_order: dir === 'undo' ? o.before : o.after,
	}));
	return field ? { field, writes } : { writes };
}

export function moveUndoChord(e: KeyboardEvent): MoveStepDir | null {
	if (!(isMod(e) && !e.altKey && e.key.toLowerCase() === 'z')) return null;
	return e.shiftKey ? 'redo' : 'undo';
}

const UNDO_BLOCKED_CLOSEST =
	'[contenteditable="true"], .item-pane, .pane-divider, [role="menu"], [role="dialog"], dialog, [data-chat-host]';

export function undoKeyTargetAllowed(target: EventTarget | null): boolean {
	if (!target) return true;
	if (isTextEntryTarget(target as HTMLElement)) return false;
	const el = target as { closest?: (selector: string) => Element | null };
	if (typeof el.closest === 'function' && el.closest(UNDO_BLOCKED_CLOSEST)) return false;
	return true;
}

export class MoveHistory {
	last: MoveRecord | null = null;
	redo: MoveRecord | null = null;
	stepping = false;
	private joinable: MoveRecord | null = null;
	private joinToken: symbol | null = null;
	private readonly defer: (fn: () => void) => void;

	constructor(defer: (fn: () => void) => void = (fn) => setTimeout(fn, 0)) {
		this.defer = defer;
	}

	begin(scope: MoveScope, itemId: string): MoveRecord {
		if (
			this.joinable &&
			this.joinable.itemId === itemId &&
			this.joinable.ws === scope.ws &&
			this.joinable.collectionId === scope.collectionId &&
			this.joinable.epoch === scope.epoch
		) {
			this.joinable.inFlight++;
			return this.joinable;
		}
		const r: MoveRecord = {
			ws: scope.ws,
			collectionId: scope.collectionId,
			epoch: scope.epoch,
			itemId,
			orders: [],
			inFlight: 1,
			prevLast: this.last,
			prevRedo: this.redo,
		};
		this.last = r;
		this.redo = null;
		this.holdOpen(r);
		return r;
	}

	holdOpen(r: MoveRecord): void {
		this.joinable = r;
		const token = Symbol('move-join');
		this.joinToken = token;
		this.defer(() => {
			if (this.joinable === r && this.joinToken === token) {
				this.joinable = null;
				this.joinToken = null;
			}
		});
	}

	setField(r: MoveRecord, key: string, before: FieldSnapshot, after: FieldSnapshot): void {
		r.field = { key, before, after };
	}

	addOrders(r: MoveRecord, changes: readonly OrderChange[]): void {
		for (const change of changes) {
			const existing = r.orders.find((o) => o.id === change.id);
			if (existing) {
				existing.after = change.after;
			} else {
				r.orders.push({ id: change.id, before: change.before, after: change.after });
			}
		}
	}

	end(r: MoveRecord): void {
		if (r.inFlight > 0) r.inFlight--;
		if (r.inFlight === 0 && !r.field && r.orders.length === 0) {
			this.fail(r);
		}
	}

	fail(r: MoveRecord): void {
		if (this.last === r) {
			this.last = r.prevLast;
			this.redo = r.prevRedo;
		}
		if (this.joinable === r) {
			this.joinable = null;
			this.joinToken = null;
		}
	}

	stepped(r: MoveRecord, dir: MoveStepDir): void {
		if (dir === 'undo') {
			if (this.last === r) {
				this.last = null;
				this.redo = r;
				if (this.joinable === r) {
					this.joinable = null;
					this.joinToken = null;
				}
			}
		} else {
			if (this.redo === r) {
				this.last = r;
				this.redo = null;
				if (this.joinable === r) {
					this.joinable = null;
					this.joinToken = null;
				}
			}
		}
	}

	drop(r: MoveRecord): void {
		if (this.last === r) this.last = null;
		if (this.redo === r) this.redo = null;
		if (this.joinable === r) {
			this.joinable = null;
			this.joinToken = null;
		}
	}

	clear(): void {
		this.last = null;
		this.redo = null;
		this.joinable = null;
		this.joinToken = null;
	}
}
