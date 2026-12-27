import { describe, it, expect } from 'vitest';
import type { ItemIndexRow } from '#lib/types/index.ts';
import { loadPersistence, rawItem, harnessDbName } from '../../test/idbHarness';

/**
 * PLAN-2636 unit 1 — end-to-end IDB coverage for the localIndex persistence
 * layer, which ran as a no-op under vitest until this project existed (no
 * IndexedDB in the node env; #1148). The sibling
 * `localIndexPersistence.test.ts` pins the PURE decision (`shouldWriteRow`)
 * and explicitly says it does NOT cover the interleaving outcome. This file
 * covers exactly that outcome through a real (fake-indexeddb) database.
 *
 * The decision on the PLAN-2636 trail: the family's races are SNAPSHOT-
 * staleness, not read-staleness — the stale thing is the RAM snapshot handed
 * to persistUpserts, never its `get`, which reads committed state. IDB
 * serializes overlapping readwrite transactions, so the race BUG-2609 fixed
 * reproduces with plain SEQUENTIAL calls: a newer delta commits its atomic
 * rows+cursor transaction, then the older fire-and-forget snapshot lands last.
 * No interleaving hook — none is needed, and an awaited barrier between a get
 * and a put would fail on a real browser (TransactionInactiveError) anyway.
 */

function row(id: string, seq: number | undefined, extra: Record<string, unknown> = {}): ItemIndexRow {
	return { id, seq, ...extra } as unknown as ItemIndexRow;
}

describe('BUG-2609 end-to-end: stale snapshot does not clobber a newer persisted row', () => {
	it('a delayed older-seq upsert landing after a newer delta is refused, and hydrate agrees', async () => {
		const { persistDelta, persistUpserts, hydrate } = await loadPersistence();
		const U = null;
		const WS = 'ws-2609';

		// 1) The SSE delta lands first — newer-seq row + cursor advance, atomic.
		await persistDelta(U, WS, [row('x', 7)], 'cursor-7', false, null);
		// 2) The stale RAM snapshot (older seq) lands LAST — the fire-and-forget
		//    upsert that BUG-2609's evidence run captured mid-flight.
		await persistUpserts(U, WS, [row('x', 5)], null);

		// The seq guard refused the stale write: IDB still holds seq 7...
		expect((await rawItem(U, WS, 'x'))?.seq).toBe(7);
		// ...and a warm hydrate reflects that, with the cursor still past the delta.
		const h = await hydrate(U, WS);
		expect(h.items.find((i) => i.id === 'x')?.seq).toBe(7);
		expect(h.cursor).toBe('cursor-7');
	});

	it('a seq-less optimistic snapshot does not overwrite a stamped persisted row', async () => {
		// The asymmetry leg, end-to-end: the optimistic-reorder path clears seq
		// (TASK-1357); persisting it must not strand the cache with an
		// unorderable row while the cursor sits past the correcting delta.
		const { persistDelta, persistUpserts, hydrate } = await loadPersistence();
		const U = null;
		const WS = 'ws-2609-asym';

		await persistDelta(U, WS, [row('x', 7)], 'cursor-7', false, null);
		await persistUpserts(U, WS, [row('x', undefined)], null); // seq-less snapshot lands last

		expect((await rawItem(U, WS, 'x'))?.seq).toBe(7);
		expect((await hydrate(U, WS)).items.find((i) => i.id === 'x')?.seq).toBe(7);
	});

	it('a genuinely newer upsert still wins (the guard refuses only STALE writes)', async () => {
		const { persistUpserts, hydrate } = await loadPersistence();
		const U = null;
		const WS = 'ws-2609-fwd';

		await persistUpserts(U, WS, [row('x', 5)], null);
		await persistUpserts(U, WS, [row('x', 8)], null); // newer — must land

		expect((await rawItem(U, WS, 'x'))?.seq).toBe(8);
		expect((await hydrate(U, WS)).items.find((i) => i.id === 'x')?.seq).toBe(8);
	});
});

describe('database naming', () => {
	it('the harness addresses the exact database the module writes to', async () => {
		// Guards the vacuous-test failure mode: if harnessDbName drifted from
		// the module's dbName, rawItem would read an empty sibling DB and every
		// assertion above would pass for the wrong reason. Persist through the
		// module, then read the raw store under the harness name directly.
		const { persistUpserts } = await loadPersistence();
		await persistUpserts('user-42', 'My WS', [row('y', 1)], null);

		const dbNameShouldBe = harnessDbName('user-42', 'My WS');
		expect(dbNameShouldBe).toBe(
			`pad-local-index-${encodeURIComponent('user-42')}-${encodeURIComponent('My WS')}`,
		);
		expect((await rawItem('user-42', 'My WS', 'y'))?.seq).toBe(1);
	});
});
