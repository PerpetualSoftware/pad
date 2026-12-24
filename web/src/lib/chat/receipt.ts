// TASK-4317: the delivery receipt shown under the sender's newest own message.
//
// A receipt means a monitor printed the message into an agent session: never
// read, seen, accepted or acted on. No receipt means unconfirmed, never "not
// received". `at` is when Pad recorded the acknowledgement (server time),
// shown in the viewer's local time. `sessions` is a lower bound: sessions
// without a worker id count as one.

import type { ChatMessage, ChatReceipt } from '#lib/types/index.ts';

/**
 * The seq of the newest own live message, when that message has a receipt;
 * otherwise null. An older message's receipt is never carried forward.
 */
export function receiptSeq(messages: readonly ChatMessage[]): number | null {
	for (let i = messages.length - 1; i >= 0; i--) {
		const m = messages[i];
		if (!m.mine || m.deleted) continue;
		return m.received ? m.seq : null;
	}
	return null;
}

/** The receipt time in the viewer's local time, like a message's own time. */
export function receiptTime(at: string): string {
	return new Date(at).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' });
}

/** 'Received by @rook session · 2:14 PM', plus ' · N sessions' when N > 1. */
export function receiptLabel(agentKey: string, received: ChatReceipt): string {
	const base = `Received by @${agentKey} session · ${receiptTime(received.at)}`;
	return received.sessions > 1 ? `${base} · ${received.sessions} sessions` : base;
}
