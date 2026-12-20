import { describe, it, expect } from 'vitest';
import {
	MoveHistory,
	checkStep,
	moveUndoChord,
	snapshotEquals,
	snapshotField,
	snapshotWriteValue,
	stepTargets,
	type MoveScope,
	type MoveUndoRow,
} from './moveUndo';

function makeScope(overrides: Partial<MoveScope> = {}): MoveScope {
	return { ws: 'ws-1', collectionId: 'col-1', epoch: 1, ...overrides };
}

function makeRow(overrides: Partial<MoveUndoRow> = {}): MoveUndoRow {
	return {
		id: 'item-1',
		collection_id: 'col-1',
		deleted_at: null,
		seq: 10,
		sort_order: 1024,
		fields: JSON.stringify({ status: 'in_progress' }),
		...overrides,
	};
}

function keyEvent(opts: Partial<KeyboardEvent> = {}): KeyboardEvent {
	return {
		key: 'z',
		metaKey: false,
		ctrlKey: false,
		shiftKey: false,
		altKey: false,
		...opts,
	} as KeyboardEvent;
}

describe('MoveHistory', () => {
	it('joins the same item before defer runs, and starts a new record after defer runs', () => {
		const queue: Array<() => void> = [];
		const history = new MoveHistory((fn) => queue.push(fn));
		const scope = makeScope();

		const r1 = history.begin(scope, 'item-1');
		const r2 = history.begin(scope, 'item-1');
		expect(r2).toBe(r1);
		expect(r1.inFlight).toBe(2);

		// Flush deferred callbacks; the joinable window closes.
		while (queue.length > 0) queue.shift()!();

		const r3 = history.begin(scope, 'item-1');
		expect(r3).not.toBe(r1);
		expect(r3.inFlight).toBe(1);
		expect(history.last).toBe(r3);
	});

	it('does not join when itemId, workspace, collection, or epoch differs', () => {
		const history = new MoveHistory(() => {});
		const r1 = history.begin(makeScope(), 'item-1');

		expect(history.begin(makeScope(), 'item-2')).not.toBe(r1);
		const r2 = history.last!;
		expect(history.begin(makeScope({ ws: 'ws-2' }), 'item-2')).not.toBe(r2);
		const r3 = history.last!;
		expect(history.begin(makeScope({ collectionId: 'col-2' }), 'item-2')).not.toBe(r3);
		const r4 = history.last!;
		expect(history.begin(makeScope({ epoch: 2 }), 'item-2')).not.toBe(r4);
	});

	it('reopens the joinable window via holdOpen so a chained reorder can join', () => {
		const queue: Array<() => void> = [];
		const history = new MoveHistory((fn) => queue.push(fn));
		const scope = makeScope();

		const r1 = history.begin(scope, 'item-1');
		history.setField(r1, 'status', { present: true, value: 'todo' }, { present: true, value: 'done' });
		// Simulate the original macrotask firing while the field write was in flight.
		while (queue.length > 0) queue.shift()!();

		history.holdOpen(r1);
		history.end(r1);
		expect(r1.inFlight).toBe(0);

		const joined = history.begin(scope, 'item-1');
		expect(joined).toBe(r1);
		expect(joined.inFlight).toBe(1);
	});

	it('restores prevLast and prevRedo on fail only when last === r', () => {
		const queue: Array<() => void> = [];
		const history = new MoveHistory((fn) => queue.push(fn));
		const flush = () => {
			while (queue.length > 0) queue.shift()!();
		};
		const scope = makeScope();

		const r1 = history.begin(scope, 'item-1');
		history.setField(r1, 'status', { present: true, value: 'todo' }, { present: true, value: 'done' });
		history.end(r1);
		history.stepped(r1, 'undo');
		expect(history.last).toBeNull();
		expect(history.redo).toBe(r1);
		flush();

		// Starting r2 clears redo, saving prevLast=null, prevRedo=r1.
		const r2 = history.begin(scope, 'item-2');
		expect(history.last).toBe(r2);
		expect(history.redo).toBeNull();
		flush();

		// Starting r3 supersedes r2.
		const r3 = history.begin(scope, 'item-3');
		history.setField(r3, 'status', { present: true, value: 'todo' }, { present: true, value: 'done' });
		history.end(r3);

		// Failing r2 must NOT clobber r3 because last !== r2.
		history.fail(r2);
		expect(history.last).toBe(r3);
		expect(history.redo).toBeNull();

		// Failing r3 restores r3's prevLast (r2) and prevRedo (null).
		history.fail(r3);
		expect(history.last).toBe(r2);
		expect(history.redo).toBeNull();

		// Now last === r2, so failing r2 restores prevLast=null and prevRedo=r1.
		history.fail(r2);
		expect(history.last).toBeNull();
		expect(history.redo).toBe(r1);
	});

	it('fails the record when end reaches inFlight 0 with no field and no orders', () => {
		const queue: Array<() => void> = [];
		const history = new MoveHistory((fn) => queue.push(fn));
		const scope = makeScope();

		const r1 = history.begin(scope, 'item-1');
		history.setField(r1, 'status', { present: true, value: 'todo' }, { present: true, value: 'done' });
		history.end(r1);
		while (queue.length > 0) queue.shift()!();

		const r2 = history.begin(scope, 'item-2');
		expect(history.last).toBe(r2);
		history.end(r2);
		expect(history.last).toBe(r1);
	});

	it('clears redo on a new begin', () => {
		const history = new MoveHistory(() => {});
		const scope = makeScope();

		const r1 = history.begin(scope, 'item-1');
		history.setField(r1, 'status', { present: true, value: 'todo' }, { present: true, value: 'done' });
		history.end(r1);
		history.stepped(r1, 'undo');
		expect(history.redo).toBe(r1);

		const r2 = history.begin(scope, 'item-2');
		expect(history.last).toBe(r2);
		expect(history.redo).toBeNull();
	});

	it('swaps slots in stepped only when the slot still holds r', () => {
		const history = new MoveHistory(() => {});
		const scope = makeScope();

		const r1 = history.begin(scope, 'item-1');
		history.setField(r1, 'status', { present: true, value: 'todo' }, { present: true, value: 'done' });
		history.end(r1);

		const r2 = history.begin(scope, 'item-2');
		history.setField(r2, 'status', { present: true, value: 'todo' }, { present: true, value: 'done' });
		history.end(r2);

		// r1 is no longer in last, so stepped(r1, 'undo') is a no-op.
		history.stepped(r1, 'undo');
		expect(history.last).toBe(r2);
		expect(history.redo).toBeNull();

		// Stepping r2 moves it to redo.
		history.stepped(r2, 'undo');
		expect(history.last).toBeNull();
		expect(history.redo).toBe(r2);

		// Redo with wrong record is a no-op.
		history.stepped(r1, 'redo');
		expect(history.last).toBeNull();
		expect(history.redo).toBe(r2);

		// Redo with r2 moves it back to last.
		history.stepped(r2, 'redo');
		expect(history.last).toBe(r2);
		expect(history.redo).toBeNull();
	});

	it('keeps the first before and the latest after in addOrders', () => {
		const history = new MoveHistory(() => {});
		const r = history.begin(makeScope(), 'item-1');

		history.addOrders(r, [
			{ id: 'item-1', before: 100, after: 200 },
			{ id: 'item-2', before: 300, after: 400 },
		]);
		history.addOrders(r, [
			{ id: 'item-1', before: 200, after: 500 },
			{ id: 'item-3', before: 600, after: 700 },
		]);

		expect(r.orders).toEqual([
			{ id: 'item-1', before: 100, after: 500 },
			{ id: 'item-2', before: 300, after: 400 },
			{ id: 'item-3', before: 600, after: 700 },
		]);
	});
});

describe('checkStep', () => {
	function makeRecord() {
		const history = new MoveHistory(() => {});
		const r = history.begin(makeScope(), 'item-1');
		history.setField(
			r,
			'status',
			{ present: true, value: 'todo' },
			{ present: true, value: 'in_progress' }
		);
		history.addOrders(r, [{ id: 'item-1', before: 0, after: 1024 }]);
		history.end(r);
		return r;
	}

	it('returns ok for undo and for redo when rows match expected state', () => {
		const r = makeRecord();
		const afterRow = makeRow({
			id: 'item-1',
			sort_order: 1024,
			fields: JSON.stringify({ status: 'in_progress' }),
		});
		const beforeRow = makeRow({
			id: 'item-1',
			sort_order: 0,
			fields: JSON.stringify({ status: 'todo' }),
		});

		expect(
			checkStep(
				r,
				'undo',
				(id) => (id === 'item-1' ? afterRow : undefined),
				() => true,
				() => false
			)
		).toEqual({ ok: true });

		expect(
			checkStep(
				r,
				'redo',
				(id) => (id === 'item-1' ? beforeRow : undefined),
				() => true,
				() => false
			)
		).toEqual({ ok: true });
	});

	it('returns gone when a touched row is missing, in another collection, or deleted', () => {
		const r = makeRecord();

		// Missing
		expect(
			checkStep(
				r,
				'undo',
				() => undefined,
				() => true,
				() => false
			)
		).toEqual({ ok: false, reason: 'gone' });

		// Other collection
		const otherCol = makeRow({ collection_id: 'col-other' });
		expect(
			checkStep(
				r,
				'undo',
				() => otherCol,
				() => true,
				() => false
			)
		).toEqual({ ok: false, reason: 'gone' });

		// Deleted
		const deleted = makeRow({ deleted_at: '2026-12-20T00:00:00Z' });
		expect(
			checkStep(
				r,
				'undo',
				() => deleted,
				() => true,
				() => false
			)
		).toEqual({ ok: false, reason: 'gone' });
	});

	it('returns forbidden when the caller cannot edit a touched row', () => {
		const r = makeRecord();
		const row = makeRow();
		expect(
			checkStep(
				r,
				'undo',
				() => row,
				() => false,
				() => false
			)
		).toEqual({ ok: false, reason: 'forbidden' });
	});

	it('returns busy when seq is undefined or busy(id) is true', () => {
		const r = makeRecord();
		const unstamped = makeRow({ seq: undefined });
		expect(
			checkStep(
				r,
				'undo',
				() => unstamped,
				() => true,
				() => false
			)
		).toEqual({ ok: false, reason: 'busy' });

		const stamped = makeRow({ seq: 12 });
		expect(
			checkStep(
				r,
				'undo',
				() => stamped,
				() => true,
				(id) => id === 'item-1'
			)
		).toEqual({ ok: false, reason: 'busy' });
	});

	it('returns changed when the item field or a touched row sort_order differs', () => {
		const r = makeRecord();

		const fieldChanged = makeRow({ fields: JSON.stringify({ status: 'done' }), sort_order: 1024 });
		expect(
			checkStep(
				r,
				'undo',
				() => fieldChanged,
				() => true,
				() => false
			)
		).toEqual({ ok: false, reason: 'changed' });

		const orderChanged = makeRow({
			fields: JSON.stringify({ status: 'in_progress' }),
			sort_order: 2048,
		});
		expect(
			checkStep(
				r,
				'undo',
				() => orderChanged,
				() => true,
				() => false
			)
		).toEqual({ ok: false, reason: 'changed' });
	});
});

describe('snapshot helpers and stepTargets', () => {
	it('returns null from snapshotWriteValue for an absent snapshot', () => {
		expect(snapshotWriteValue({ present: false })).toBeNull();
		expect(snapshotWriteValue({ present: true, value: 'todo' })).toBe('todo');
		expect(snapshotField({}, 'status')).toEqual({ present: false });
		expect(snapshotField({ status: 'todo' }, 'status')).toEqual({ present: true, value: 'todo' });
	});

	it('ignores object key order and respects array order in snapshotEquals', () => {
		expect(
			snapshotEquals(
				{ present: true, value: { b: 1, a: { y: 2, x: 3 } } },
				{ present: true, value: { a: { x: 3, y: 2 }, b: 1 } }
			)
		).toBe(true);

		expect(
			snapshotEquals(
				{ present: true, value: ['a', 'b'] },
				{ present: true, value: ['b', 'a'] }
			)
		).toBe(false);

		expect(snapshotEquals({ present: false }, { present: false })).toBe(true);
		expect(snapshotEquals({ present: false }, { present: true, value: null })).toBe(false);
	});

	it('builds opposite-side targets in stepTargets', () => {
		const history = new MoveHistory(() => {});
		const r = history.begin(makeScope(), 'item-1');
		history.setField(r, 'status', { present: false }, { present: true, value: 'done' });
		history.addOrders(r, [{ id: 'item-1', before: 10, after: 20 }]);

		expect(stepTargets(r, 'undo')).toEqual({
			field: { key: 'status', value: null },
			writes: [{ id: 'item-1', sort_order: 10 }],
		});
		expect(stepTargets(r, 'redo')).toEqual({
			field: { key: 'status', value: 'done' },
			writes: [{ id: 'item-1', sort_order: 20 }],
		});
	});
});

describe('moveUndoChord', () => {
	it('recognizes Cmd-Z and Ctrl-Z as undo', () => {
		expect(moveUndoChord(keyEvent({ metaKey: true, key: 'z' }))).toBe('undo');
		expect(moveUndoChord(keyEvent({ ctrlKey: true, key: 'z' }))).toBe('undo');
	});

	it('recognizes Shift+Mod-Z (including uppercase Z) as redo', () => {
		expect(moveUndoChord(keyEvent({ metaKey: true, shiftKey: true, key: 'z' }))).toBe('redo');
		expect(moveUndoChord(keyEvent({ ctrlKey: true, shiftKey: true, key: 'Z' }))).toBe('redo');
		expect(moveUndoChord(keyEvent({ metaKey: true, shiftKey: true, key: 'Z' }))).toBe('redo');
	});

	it('returns null when Alt is held, no modifier is held, or another key is pressed', () => {
		expect(moveUndoChord(keyEvent({ metaKey: true, altKey: true, key: 'z' }))).toBeNull();
		expect(moveUndoChord(keyEvent({ ctrlKey: true, altKey: true, key: 'z' }))).toBeNull();
		expect(moveUndoChord(keyEvent({ key: 'z' }))).toBeNull();
		expect(moveUndoChord(keyEvent({ shiftKey: true, key: 'Z' }))).toBeNull();
		expect(moveUndoChord(keyEvent({ ctrlKey: true, key: 'y' }))).toBeNull();
	});
});
