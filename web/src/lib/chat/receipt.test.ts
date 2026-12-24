// TASK-4317: the delivery receipt line on the sender's newest own message.
import { describe, expect, it } from 'vitest';
import { receiptLabel, receiptSeq, receiptTime } from './receipt';
import type { ChatMessage } from '#lib/types/index.ts';

const at = '2026-12-09T14:05:00.000000000Z';
function msg(seq: number, over: Partial<ChatMessage> = {}): ChatMessage {
	return {
		id: `m${seq}`,
		conversation_id: 'c1',
		seq,
		author_agent_key: '',
		author_is_human: true,
		mine: true,
		source: 'web',
		body: `b${seq}`,
		created_at: at,
		deleted: false,
		...over
	};
}

describe('receiptSeq', () => {
	it('picks the newest own live message when it has a receipt', () => {
		const rows = [msg(1, { received: { at, sessions: 1 } }), msg(2, { mine: false, author_agent_key: 'rook', author_is_human: false }), msg(3, { received: { at, sessions: 2 } })];
		expect(receiptSeq(rows)).toBe(3);
	});
	it('shows nothing when the newest own message has no receipt, even if an older one has', () => {
		const rows = [msg(1, { received: { at, sessions: 1 } }), msg(2)];
		expect(receiptSeq(rows)).toBeNull();
	});
	it('skips a deleted own message and agent rows when finding the newest own', () => {
		const rows = [msg(1, { received: { at, sessions: 1 } }), msg(2, { deleted: true, body: '' }), msg(3, { mine: false, author_is_human: false, author_agent_key: 'rook', received: { at, sessions: 1 } })];
		expect(receiptSeq(rows)).toBe(1);
	});
	it('nothing at all: null', () => {
		expect(receiptSeq([])).toBeNull();
	});
});

describe('receiptLabel', () => {
	it('one session omits the session count', () => {
		expect(receiptLabel('rook', { at, sessions: 1 })).toBe(`Received by @rook session · ${receiptTime(at)}`);
	});
	it('several sessions add the count', () => {
		expect(receiptLabel('rook', { at, sessions: 3 })).toBe(`Received by @rook session · ${receiptTime(at)} · 3 sessions`);
	});
	it('uses no word stronger than received', () => {
		const text = receiptLabel('rook', { at, sessions: 2 });
		expect(text).not.toMatch(/\bread\b|seen|accepted|delivered|will execute/i);
	});
	it('shows the server time in the viewer local time', () => {
		expect(receiptTime(at)).toBe(new Date(at).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' }));
	});
});
