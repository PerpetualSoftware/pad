import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import * as Y from 'yjs';
import * as sync from 'y-protocols/sync';
import * as awareness from 'y-protocols/awareness';
import * as encoding from 'lib0/encoding';
import { CollabProvider } from './wsProvider.svelte';

class FakeSocket extends EventTarget {
	static OPEN = 1;
	static last: FakeSocket;
	binaryType = 'arraybuffer';
	readyState = 1;
	constructor(public url: string) { super(); FakeSocket.last = this; }
	send(_data: unknown) {}
	close() { this.readyState = 3; }
	control(msg: object) { this.message(JSON.stringify(msg)); }
	message(data: string | Uint8Array) {
		this.dispatchEvent(new MessageEvent('message', { data: typeof data === 'string' ? data : data.buffer }));
	}
}

function frame(type: number, write: (enc: encoding.Encoder) => void) {
	const enc = encoding.createEncoder();
	encoding.writeVarUint(enc, type);
	write(enc);
	return encoding.toUint8Array(enc);
}

describe('BUG-5006: remote content changes after first sync', () => {
	let doc: Y.Doc;
	let peer: Y.Doc;
	let provider: CollabProvider;
	let sock: FakeSocket;
	let onRemoteChange: ReturnType<typeof vi.fn>;
	beforeEach(() => {
		vi.useFakeTimers();
		doc = new Y.Doc();
		peer = new Y.Doc();
		onRemoteChange = vi.fn();
		provider = new CollabProvider('item-5006', doc, {
			url: 'ws://test.invalid/collab', WebSocketImpl: FakeSocket as unknown as typeof WebSocket,
			random: () => 1, onRemoteChange,
		});
		sock = FakeSocket.last;
		sock.dispatchEvent(new Event('open'));
	});
	afterEach(() => { provider.destroy(); doc.destroy(); peer.destroy(); vi.restoreAllMocks(); vi.useRealTimers(); });
	const complete = () => sock.control({ type: 'op_log_cursor', op_log_id: 1 });
	const sendContent = () => sock.message(frame(0, (enc) => sync.writeSyncStep2(enc, peer)));

	it('does not mark initial replay before the first op_log_cursor', () => {
		peer.getText('body').insert(0, 'initial');
		sendContent();
		expect(doc.getText('body').toString()).toBe('initial');
		expect(onRemoteChange).not.toHaveBeenCalled();
		complete();
		expect(onRemoteChange).not.toHaveBeenCalled();
	});

	it('marks a live content update once, but not its repeated frame', () => {
		complete();
		peer.getText('body').insert(0, 'live');
		const update = frame(0, (enc) => sync.writeUpdate(enc, Y.encodeStateAsUpdate(peer)));
		sock.message(update);
		sock.message(update);
		expect(doc.getText('body').toString()).toBe('live');
		expect(onRemoteChange).toHaveBeenCalledTimes(1);
	});

	it('ignores SyncStep1, awareness and local edits', () => {
		complete();
		sock.message(frame(0, (enc) => sync.writeSyncStep1(enc, peer)));
		const presence = new awareness.Awareness(peer);
		presence.setLocalState({ user: 'peer' });
		sock.message(frame(1, (enc) => encoding.writeVarUint8Array(enc, awareness.encodeAwarenessUpdate(presence, [peer.clientID]))));
		doc.getText('body').insert(0, 'local');
		expect(onRemoteChange).not.toHaveBeenCalled();
		presence.destroy();
	});

	it('marks new content in reconnect replay before its cursor, but not repeat SyncStep2', () => {
		peer.getText('body').insert(0, 'initial');
		sendContent();
		complete();
		sock.close();
		sock.dispatchEvent(new Event('close'));
		vi.advanceTimersByTime(1000);
		sock = FakeSocket.last;
		sock.dispatchEvent(new Event('open'));
		expect(provider.replayComplete).toBe(false);
		peer.getText('body').insert(7, ' replay');
		sendContent();
		sendContent();
		expect(doc.getText('body').toString()).toBe('initial replay');
		expect(onRemoteChange).toHaveBeenCalledTimes(1);
	});

	it('a throwing callback leaves later remote updates usable', () => {
		const warn = vi.spyOn(console, 'warn').mockImplementation(() => {});
		onRemoteChange.mockImplementation(() => { throw new Error('callback'); });
		complete();
		peer.getText('body').insert(0, 'a');
		sendContent();
		peer.getText('body').insert(1, 'b');
		sendContent();
		expect(doc.getText('body').toString()).toBe('ab');
		expect(onRemoteChange).toHaveBeenCalledTimes(2);
		expect(warn).toHaveBeenCalledTimes(2);
	});
});
