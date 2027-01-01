import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import * as Y from 'yjs';
import * as decoding from 'lib0/decoding';
import { BARRIER_IDLE_MS, CollabProvider } from './wsProvider.svelte';
import { CRASH_DRAFT_INTERVAL_MS, registerCrashDraftKeeper } from '../items/crashDraft';
import { readRefusedRawDraft } from '../items/refusedRawDraft';

/**
 * BUG-3556: closing or leaving the page asks first when typing may not have
 * reached the server. The prompts read `editsAtRiskOnClose`, which covers two
 * cases the old `unsentLocalEdits` read missed: typing sent on a socket that
 * closed before the server confirmed it, and a resend after the server
 * reported a failed op-log append. An ordinary send awaiting its barrier is
 * not at risk (asking then would fire on every keystroke).
 */

class FakeSocket extends EventTarget {
	static readonly CONNECTING = 0;
	static readonly OPEN = 1;
	static readonly CLOSING = 2;
	static readonly CLOSED = 3;
	static all: FakeSocket[] = [];
	binaryType = 'arraybuffer';
	readyState = 1;
	sent: (Uint8Array | string)[] = [];
	constructor(public url: string) {
		super();
		FakeSocket.all.push(this);
	}
	send(data: Uint8Array | string) {
		this.sent.push(data);
	}
	close() {
		this.readyState = 3;
	}
	control(msg: object) {
		this.dispatchEvent(new MessageEvent('message', { data: JSON.stringify(msg) }));
	}
	/** The connection dropped: closed, and the close event fired. */
	drop() {
		this.readyState = 3;
		this.dispatchEvent(new CloseEvent('close'));
	}
}

/** Sync frames this socket sent, by y-protocols subtype (0 step1, 1 step2, 2 update). */
function syncSubtypes(sock: FakeSocket): number[] {
	return sock.sent.flatMap((frame) => {
		if (typeof frame === 'string') return [];
		const d = decoding.createDecoder(frame);
		if (decoding.readVarUint(d) !== 0) return [];
		return [decoding.readVarUint(d)];
	});
}
const catchUps = (sock: FakeSocket) => syncSubtypes(sock).filter((t) => t === 2).length;
/** The `barrier` control frames this socket sent, by n. */
function barriers(sock: FakeSocket): number[] {
	return sock.sent.flatMap((frame) => {
		if (typeof frame !== 'string') return [];
		const msg = JSON.parse(frame);
		return msg.type === 'barrier' ? [msg.n] : [];
	});
}

let provider: CollabProvider;
let doc: Y.Doc;

function connect() {
	doc = new Y.Doc();
	provider = new CollabProvider('item-3523', doc, {
		url: 'ws://test.invalid/api/v1/collab/item-3523',
		WebSocketImpl: FakeSocket as unknown as typeof WebSocket,
	});
	const sock = FakeSocket.all.at(-1)!;
	sock.dispatchEvent(new Event('open'));
	sock.control({ type: 'op_log_cursor', op_log_id: 1 }); // anchored
	return sock;
}

/** Drop the socket and let the provider reconnect; the new socket is open. */
async function reconnect(prev: FakeSocket): Promise<FakeSocket> {
	const before = FakeSocket.all.length;
	prev.drop();
	await vi.advanceTimersByTimeAsync(60_000);
	const next = FakeSocket.all.at(-1)!;
	expect(FakeSocket.all.length, 'the provider reconnected').toBeGreaterThan(before);
	next.dispatchEvent(new Event('open'));
	return next;
}

beforeEach(() => {
	vi.useFakeTimers();
	FakeSocket.all = [];
});
afterEach(() => {
	provider?.destroy();
	vi.useRealTimers();
});


/** The barrier the provider sent last on this socket. */
function lastBarrier(sock: FakeSocket): number {
	const ns = barriers(sock);
	return ns[ns.length - 1];
}

describe('BUG-3556: what closing the page would lose', () => {
	it('an ordinary send awaiting its barrier is not at risk, and the barrier clears it', async () => {
		const sock = connect();
		doc.getText('t').insert(0, 'typed');
		expect(provider.editsMayBeMissing, 'unconfirmed, as always for a moment').toBe(true);
		expect(provider.editsAtRiskOnClose, 'but not worth a prompt').toBe(false);
		await vi.advanceTimersByTimeAsync(BARRIER_IDLE_MS);
		sock.control({ type: 'barrier_ack', n: lastBarrier(sock), ok: true });
		expect(provider.editsMayBeMissing).toBe(false);
		expect(provider.editsAtRiskOnClose).toBe(false);
	});

	it('typing sent on a socket that closed before the server confirmed it is at risk', async () => {
		const sock = connect();
		doc.getText('t').insert(0, 'typed, then the socket died');
		sock.drop();
		expect(provider.unsentLocalEdits, 'the old prompt read missed it').toBe(false);
		expect(provider.editsAtRiskOnClose).toBe(true);
	});

	it('a failed op-log append is at risk until the resend is confirmed', async () => {
		const sock = connect();
		doc.getText('t').insert(0, 'typed');
		await vi.advanceTimersByTimeAsync(BARRIER_IDLE_MS);
		sock.control({ type: 'barrier_ack', n: lastBarrier(sock), ok: false });
		expect(provider.unsentLocalEdits, 'the resend cleared the old flag').toBe(false);
		expect(provider.editsAtRiskOnClose, 'the resend is not confirmed').toBe(true);
		await vi.advanceTimersByTimeAsync(BARRIER_IDLE_MS);
		sock.control({ type: 'barrier_ack', n: lastBarrier(sock), ok: true });
		expect(provider.editsAtRiskOnClose, 'confirmed').toBe(false);
	});

	it('typing while no socket was open is at risk, as before', () => {
		const sock = connect();
		sock.readyState = 3;
		doc.getText('t').insert(0, 'typed offline');
		expect(provider.editsAtRiskOnClose).toBe(true);
	});
});

describe('BUG-5367: a reconnect catch-up is at risk until a barrier confirms it', () => {
	it('offline typing stays at risk after the catch-up is sent, until the ack', async () => {
		const first = connect();
		first.drop();
		doc.getText('t').insert(0, 'typed offline');
		const second = await reconnect(first);
		expect(catchUps(second), 'premise: the catch-up went out').toBe(1);
		expect(provider.unsentLocalEdits, 'premise: sending cleared the old flag').toBe(false);
		expect(provider.editsAtRiskOnClose, 'sent, not confirmed').toBe(true);
		await vi.advanceTimersByTimeAsync(BARRIER_IDLE_MS);
		expect(provider.editsAtRiskOnClose, 'the barrier is out, not answered').toBe(true);
		second.control({ type: 'barrier_ack', n: lastBarrier(second), ok: true });
		expect(provider.editsAtRiskOnClose, 'confirmed').toBe(false);
	});

	it('so is typing resent because its first socket died unconfirmed', async () => {
		const first = connect();
		doc.getText('t').insert(0, 'typed, then the socket died');
		const second = await reconnect(first);
		expect(catchUps(second)).toBe(1);
		expect(provider.editsAtRiskOnClose).toBe(true);
	});

	it('typing from before the first cursor frame is at risk until the ack too', async () => {
		doc = new Y.Doc();
		provider = new CollabProvider('item-3523', doc, {
			url: 'ws://test.invalid/api/v1/collab/item-3523',
			WebSocketImpl: FakeSocket as unknown as typeof WebSocket,
		});
		const sock = FakeSocket.all.at(-1)!;
		sock.dispatchEvent(new Event('open'));
		doc.getText('t').insert(0, 'typed early');
		expect(provider.editsAtRiskOnClose, 'premise: buffered, not sent').toBe(true);
		sock.control({ type: 'op_log_cursor', op_log_id: 0 });
		expect(provider.unsentLocalEdits, 'premise: the buffer went out').toBe(false);
		expect(provider.editsAtRiskOnClose, 'sent, not confirmed').toBe(true);
		await vi.advanceTimersByTimeAsync(BARRIER_IDLE_MS);
		sock.control({ type: 'barrier_ack', n: lastBarrier(sock), ok: true });
		expect(provider.editsAtRiskOnClose, 'confirmed').toBe(false);
	});

	it('an ack that a later local send outran does not clear it', async () => {
		const first = connect();
		first.drop();
		doc.getText('t').insert(0, 'typed offline');
		const second = await reconnect(first);
		await vi.advanceTimersByTimeAsync(BARRIER_IDLE_MS);
		const n = lastBarrier(second);
		doc.getText('t').insert(0, 'more ');
		second.control({ type: 'barrier_ack', n, ok: true });
		expect(provider.editsAtRiskOnClose, 'the later send is not covered').toBe(true);
		await vi.advanceTimersByTimeAsync(BARRIER_IDLE_MS);
		second.control({ type: 'barrier_ack', n: lastBarrier(second), ok: true });
		expect(provider.editsAtRiskOnClose).toBe(false);
	});

	it('the crash draft written offline is kept until the ack, then cleared', async () => {
		localStorage.clear();
		const first = connect();
		const stop = registerCrashDraftKeeper({
			userId: () => 'u1',
			itemId: () => 'item-3523',
			atRisk: () => provider.editsAtRiskOnClose,
			snapshot: () => ({ markdown: doc.getText('t').toString(), baseSeq: 1, baseBody: '' }),
			version: () => provider.docVersion,
		});
		const kept = () => readRefusedRawDraft('u1', 'item-3523')?.markdown;
		try {
			first.drop();
			doc.getText('t').insert(0, 'typed offline');
			await vi.advanceTimersByTimeAsync(CRASH_DRAFT_INTERVAL_MS);
			expect(kept(), 'premise: kept while offline').toBe('typed offline');
			const second = await reconnect(first);
			await vi.advanceTimersByTimeAsync(CRASH_DRAFT_INTERVAL_MS * 2);
			expect(kept(), 'the server has not confirmed it').toBe('typed offline');
			second.control({ type: 'barrier_ack', n: lastBarrier(second), ok: true });
			await vi.advanceTimersByTimeAsync(CRASH_DRAFT_INTERVAL_MS);
			expect(kept(), 'confirmed').toBeUndefined();
		} finally {
			stop();
			localStorage.clear();
		}
	});
});

describe('BUG-5364: a barrier the server does not answer', () => {
	it('is at risk once it has waited 10 s, and only an ok ack for the latest send clears it', async () => {
		const sock = connect();
		doc.getText('t').insert(0, 'typed');
		await vi.advanceTimersByTimeAsync(BARRIER_IDLE_MS);
		await vi.advanceTimersByTimeAsync(9_900);
		expect(provider.editsAtRiskOnClose, 'not yet').toBe(false);
		await vi.advanceTimersByTimeAsync(100);
		expect(provider.editsAtRiskOnClose, 'ten seconds without an answer').toBe(true);
		const n = lastBarrier(sock);
		doc.getText('t').insert(0, 'more ');
		sock.control({ type: 'barrier_ack', n, ok: true });
		expect(provider.editsAtRiskOnClose, 'the later send is not covered').toBe(true);
		await vi.advanceTimersByTimeAsync(BARRIER_IDLE_MS);
		sock.control({ type: 'barrier_ack', n: lastBarrier(sock), ok: true });
		expect(provider.editsAtRiskOnClose).toBe(false);
	});

	it('typing on does not restart the wait: the oldest unanswered barrier counts', async () => {
		const sock = connect();
		for (let i = 0; i < 4; i++) {
			doc.getText('t').insert(0, String(i));
			await vi.advanceTimersByTimeAsync(3_000);
		}
		expect(barriers(sock), 'premise: each pause sent a barrier').toHaveLength(4);
		expect(provider.editsAtRiskOnClose).toBe(true);
	});

	it('typing that never pauses still sends barriers, and is at risk when none is answered', async () => {
		const sock = connect();
		for (let i = 0; i < 30; i++) {
			doc.getText('t').insert(0, 'a');
			await vi.advanceTimersByTimeAsync(1_000);
		}
		expect(barriers(sock).length).toBeGreaterThan(1);
		expect(provider.editsAtRiskOnClose).toBe(true);
	});

	it('steady typing over answered barriers is never at risk', async () => {
		const sock = connect();
		for (let i = 0; i < 8; i++) {
			doc.getText('t').insert(0, 'a');
			await vi.advanceTimersByTimeAsync(BARRIER_IDLE_MS);
			const n = lastBarrier(sock);
			doc.getText('t').insert(0, 'b'); // typed before the answer lands
			sock.control({ type: 'barrier_ack', n, ok: true });
			await vi.advanceTimersByTimeAsync(BARRIER_IDLE_MS / 2);
			expect(provider.editsAtRiskOnClose, `round ${i}`).toBe(false);
		}
	});

	it('a late ok=false for the barrier before the latest one still resends the document', async () => {
		const warn = vi.spyOn(console, 'warn').mockImplementation(() => {});
		const sock = connect();
		doc.getText('t').insert(0, 'dropped');
		await vi.advanceTimersByTimeAsync(BARRIER_IDLE_MS);
		const held = lastBarrier(sock);
		doc.getText('t').insert(0, 'stored ');
		await vi.advanceTimersByTimeAsync(BARRIER_IDLE_MS);
		const latest = lastBarrier(sock);
		expect(latest, 'premise: a second barrier is out').toBeGreaterThan(held);
		const before = catchUps(sock);
		// The two crossed on the wire: the held one is answered first.
		sock.control({ type: 'barrier_ack', n: held, ok: false });
		expect(catchUps(sock)).toBe(before + 1);
		sock.control({ type: 'barrier_ack', n: latest, ok: true });
		expect(provider.editsMayBeMissing, 'the resend is not confirmed').toBe(true);
		expect(provider.editsAtRiskOnClose).toBe(true);
		await vi.advanceTimersByTimeAsync(BARRIER_IDLE_MS);
		sock.control({ type: 'barrier_ack', n: lastBarrier(sock), ok: true });
		expect(provider.editsMayBeMissing).toBe(false);
		warn.mockRestore();
	});
});
