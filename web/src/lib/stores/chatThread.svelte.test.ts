// TASK-4044 PR 3a: the open-thread store. The API is a small fake of the real
// server's list semantics (store/conversations.go ListConversationMessages: ASC
// for after_seq, DESC-then-reversed otherwise, limit default 50 and max 200,
// has_more = more rows exist in the direction of travel), so a paging bug in the
// store is visible here rather than only in a browser.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync } from 'svelte';
import type { ChatMessage, ChatRef } from '#lib/types/index.ts';
import { refKey } from '#lib/chat/refs.ts';

const h = vi.hoisted(() => ({
	getConversation: vi.fn(),
	listMessages: vi.fn(),
	markRead: vi.fn(),
	unread: vi.fn(),
	sendMessage: vi.fn(),
	deleteMessage: vi.fn(),
	state: { authenticated: true, epoch: 0, listeners: [] as Array<(prev: string) => void> }
}));

class NotFound extends Error {
	code = 'not_found';
}

vi.mock('#lib/api/client.ts', () => ({
	api: {
		chat: {
			getConversation: h.getConversation,
			listMessages: h.listMessages,
			markRead: h.markRead,
			unread: h.unread,
			sendMessage: h.sendMessage,
			deleteMessage: h.deleteMessage
		}
	},
	isNotFoundError: (e: unknown) => e instanceof NotFound,
	isReplyTargetDeletedError: (e: unknown) => (e as { code?: string })?.code === 'reply_target_deleted',
	isReplyTargetNotFoundError: (e: unknown) => (e as { code?: string })?.code === 'reply_target_not_found'
}));
vi.mock('#lib/stores/auth.svelte.ts', () => ({
	authStore: {
		get userId() { return h.state.authenticated ? 'u1' : ''; },
		get authenticated() {
			return h.state.authenticated;
		},
		identityFence() {
			const at = h.state.epoch;
			return () => h.state.epoch === at;
		},
		onIdentityChange(fn: (prev: string) => void) {
			h.state.listeners.push(fn);
			return () => {
				const i = h.state.listeners.indexOf(fn);
				if (i >= 0) h.state.listeners.splice(i, 1);
			};
		}
	}
}));

import { getDraft, setDraft, savePending, listPending, purgeAll, unsealChatRecords } from '#lib/chat/chatRecords.ts';
import { chatStore } from './chat.svelte';
import { ChatThread, REFRESH_MAX_PAGES } from './chatThread.svelte';

let visible = true;
Object.defineProperty(document, 'visibilityState', {
	configurable: true,
	get: () => (visible ? 'visible' : 'hidden')
});

/** The shape the real server sends. A human's own message has agent_key "" and mine true. */
function msg(seq: number, over: Partial<ChatMessage> = {}): ChatMessage {
	return {
		id: `m${seq}`,
		conversation_id: 'c1',
		seq,
		author_agent_key: 'agent-1',
		author_is_human: false,
		mine: false,
		source: 'cli',
		body: `body ${seq}`,
		created_at: new Date(Date.UTC(2026, 9, 26, 12, 0, seq)).toISOString(),
		deleted: false,
		...over
	};
}

class FakeServer {
	rows: ChatMessage[] = [];
	readSeq = 0;
	fill(count: number) {
		this.rows = Array.from({ length: count }, (_, i) => msg(i + 1));
	}
	add(m: ChatMessage) {
		this.rows.push(m);
	}
	tombstone(seq: number) {
		this.rows = this.rows.map((m) => (m.seq === seq ? { ...m, body: '', deleted: true } : m));
	}
	get lastSeq() {
		return this.rows.length;
	}
	summary() {
		const unread = this.rows.filter((m) => m.seq > this.readSeq && !m.mine && !m.deleted).length;
		return {
			id: 'c1',
			number: 1,
			kind: 'direct',
			title: '',
			agent_key: 'agent-1',
			last_seq: this.lastSeq,
			created_at: '',
			updated_at: '',
			read_seq: this.readSeq,
			unread
		};
	}
	list(opts: { before_seq?: number; after_seq?: number; limit?: number } = {}) {
		const limit = Math.min(opts.limit ?? 50, 200);
		let rows: ChatMessage[];
		let more: boolean;
		if (opts.after_seq !== undefined) {
			const all = this.rows.filter((m) => m.seq > opts.after_seq!);
			rows = all.slice(0, limit);
			more = all.length > limit;
		} else {
			const all = this.rows.filter((m) => opts.before_seq === undefined || m.seq < opts.before_seq);
			rows = all.slice(Math.max(0, all.length - limit));
			more = all.length > limit;
		}
		return {
			messages: rows.map((m) => ({ ...m })),
			oldest_seq: rows.length ? rows[0].seq : 0,
			newest_seq: rows.length ? rows[rows.length - 1].seq : 0,
			last_seq: this.lastSeq,
			read_seq: this.readSeq,
			has_more: more,
			refs: [],
			refs_truncated: false
		};
	}
}

let server: FakeServer;
let resync: ReturnType<typeof vi.spyOn>;
let thread: ChatThread;

async function flush() {
	for (let i = 0; i < 12; i++) {
		await Promise.resolve();
		flushSync();
	}
}

/** What chatStore does after each applied unread fetch. */
async function bump() {
	chatStore.version++;
	flushSync();
	await flush();
}

const seqs = () => thread.messages.map((m) => m.seq);

beforeEach(() => {
	visible = true;
	h.getConversation.mockReset();
	h.listMessages.mockReset();
	h.markRead.mockReset();
	h.markRead.mockResolvedValue({ read_seq: 0 });
	h.sendMessage.mockReset();
	h.deleteMessage.mockReset();
	Object.assign(h.state, { authenticated: true, epoch: 0 });
	purgeAll();
	unsealChatRecords();
	sessionStorage.clear();
	server = new FakeServer();
	h.getConversation.mockImplementation(async () => server.summary());
	h.listMessages.mockImplementation(async (_n: number, o: object) => server.list(o));
	resync = vi.spyOn(chatStore, 'resync').mockImplementation(() => {});
	thread = new ChatThread();
});

afterEach(() => {
	thread.dispose();
	resync.mockRestore();
});

describe('open', () => {
	// U4
	it('orders by seq, not by created_at', async () => {
		server.rows = [
			msg(1, { created_at: '2026-10-26T12:00:09.000Z' }),
			msg(2, { created_at: '2026-10-26T12:00:05.000Z' }),
			msg(3, { created_at: '2026-10-26T12:00:01.000Z' })
		];
		server.list = ((o: object) => {
			const page = FakeServer.prototype.list.call(server, o);
			page.messages = [...page.messages].reverse();
			return page;
		}) as typeof server.list;
		await thread.open(1);
		expect(seqs()).toEqual([1, 2, 3]);
	});

	// U5: the count is the predicate, not the number of rows after the marker.
	it('counts the divider like the server: not mine, not deleted, after the open marker', async () => {
		server.rows = [
			msg(1),
			msg(2, { mine: true, author_agent_key: '', author_is_human: true }),
			msg(3, { deleted: true, body: '' }),
			msg(4),
			msg(5)
		];
		server.readSeq = 1;
		await thread.open(1);
		expect(thread.dividerIndex).toBe(2); // the window starts at seq 2
		expect(thread.unreadCount).toBe(2);
		expect(thread.unreadCount).toBe(server.summary().unread);
	});

	// U6
	it('freezes the divider for the mount when the marker advances', async () => {
		server.fill(4);
		server.readSeq = 1;
		await thread.open(1);
		const at = thread.dividerIndex;
		server.readSeq = 4;
		server.add(msg(5));
		await bump();
		expect(thread.openReadSeq).toBe(1);
		expect(thread.dividerIndex).toBe(at);
	});

	// U7
	it('opens after read_seq when there is unread, so the divider is inside the window', async () => {
		server.fill(120);
		server.readSeq = 60;
		await thread.open(1);
		expect(h.listMessages).toHaveBeenCalledWith(1, { after_seq: 60, limit: 200 });
		expect(thread.messages[0].seq).toBe(61);
		expect(thread.dividerIndex).toBe(0);
		expect(thread.hasOlder).toBe(true);
		expect(thread.hasNewer).toBe(false);
	});

	// BUG-5276: the marker can advance between the two reads (the same conversation
	// open in another tab or on another device).
	it('keeps the divider when another reader marks it read between the two open reads', async () => {
		server.fill(4);
		server.readSeq = 2;
		h.listMessages.mockImplementationOnce(async (_n: number, o: object) => {
			server.readSeq = 4;
			return server.list(o);
		});
		await thread.open(1);
		expect(seqs()).toEqual([3, 4]);
		expect(thread.openReadSeq).toBe(2);
		expect(thread.dividerIndex).toBe(0);
		expect(thread.unreadCount).toBe(2);
	});

	it('opens on the newest page when nothing is unread', async () => {
		server.fill(120);
		server.readSeq = 120;
		await thread.open(1);
		expect(h.listMessages).toHaveBeenCalledWith(1, { limit: 50 });
		expect(thread.messages).toHaveLength(50);
		expect(thread.newestSeq).toBe(120);
		expect(thread.dividerIndex).toBe(-1);
	});

	it('an unread run longer than a page opens with hasNewer', async () => {
		server.fill(300);
		server.readSeq = 10;
		await thread.open(1);
		expect(thread.messages).toHaveLength(200);
		expect(thread.hasNewer).toBe(true);
	});
});

describe('refresh', () => {
	// U12: one bump costs the newest-anchored page and the tombstone page, no more.
	it('a bump is two reads; five bumps during one refresh give one more run', async () => {
		server.fill(10);
		server.readSeq = 10;
		await thread.open(1);
		h.listMessages.mockClear();
		let release!: () => void;
		h.listMessages.mockImplementationOnce(
			(_n: number, o: object) => new Promise((res) => (release = () => res(server.list(o))))
		);
		await bump();
		await bump();
		await bump();
		await bump();
		await bump();
		expect(h.listMessages).toHaveBeenCalledTimes(1);
		release();
		await flush();
		// first run: after_seq page + tombstone page; the dirty re-run: the same two.
		expect(h.listMessages).toHaveBeenCalledTimes(4);
	});

	it('a bump with nothing in flight reads after the newest row, then the newest 200', async () => {
		server.fill(10);
		server.readSeq = 10;
		await thread.open(1);
		h.listMessages.mockClear();
		await bump();
		expect(h.listMessages.mock.calls).toEqual([
			[1, { after_seq: 10, limit: 200 }],
			[1, { limit: 200 }]
		]);
	});

	// U12b: red under the oldest-anchored query (M7b), which returns rows 1..200 only.
	it('a window of 250 rows still receives a new message', async () => {
		server.fill(250);
		server.readSeq = 250;
		await thread.open(1);
		// grow the window to 250 rows through load-earlier pages
		while (thread.hasOlder) await thread.loadOlder();
		expect(thread.messages).toHaveLength(250);
		server.add(msg(251, { body: 'the new one' }));
		await bump();
		expect(thread.newestSeq).toBe(251);
		expect(thread.messages.at(-1)?.body).toBe('the new one');
		expect(thread.messages).toHaveLength(251);
	});

	it('pages the new rows while has_more, in order and without duplicates', async () => {
		server.fill(10);
		server.readSeq = 10;
		await thread.open(1);
		for (let i = 11; i <= 460; i++) server.add(msg(i));
		await bump();
		expect(thread.newestSeq).toBe(460);
		expect(new Set(seqs()).size).toBe(thread.messages.length);
		expect(thread.hasNewer).toBe(false);
	});

	it('past the page bound it stops, sets hasNewer, and Show newer continues', async () => {
		server.fill(10);
		server.readSeq = 10;
		await thread.open(1);
		const total = 10 + 200 * REFRESH_MAX_PAGES + 50;
		for (let i = 11; i <= total; i++) server.add(msg(i));
		await bump();
		expect(thread.newestSeq).toBe(10 + 200 * REFRESH_MAX_PAGES);
		expect(thread.hasNewer).toBe(true);
		await thread.loadNewer();
		expect(thread.newestSeq).toBe(total);
		expect(thread.hasNewer).toBe(false);
	});

	// The gap: opened with unread > 200.
	it('does not append past a gap, but still shows a tombstone inside the window', async () => {
		server.fill(300);
		server.readSeq = 10;
		await thread.open(1);
		expect(thread.hasNewer).toBe(true);
		const newest = thread.newestSeq;
		server.add(msg(301));
		server.tombstone(20);
		h.listMessages.mockClear();
		await bump();
		expect(thread.newestSeq).toBe(newest);
		expect(thread.hasNewer).toBe(true);
		expect(thread.messages.find((m) => m.seq === 20)?.deleted).toBe(true);
		expect(h.listMessages).toHaveBeenCalledTimes(1);
		expect(h.listMessages).toHaveBeenCalledWith(1, { after_seq: 10, limit: 200 });
	});

	it('refreshes retractions on both pages of a gapped window', async () => {
		server.fill(500);
		server.readSeq = 0;
		await thread.open(1);
		await thread.loadNewer();
		server.tombstone(350);
		server.tombstone(20);
		h.listMessages.mockClear();
		await bump();
		expect(thread.messages[19]).toMatchObject({ seq: 20, deleted: true, body: '' });
		expect(thread.messages[349]).toMatchObject({ seq: 350, deleted: true, body: '' });
		expect(seqs()).toEqual(Array.from({ length: 400 }, (_, i) => i + 1));
		expect(thread.hasNewer).toBe(true);
		expect(h.listMessages.mock.calls).toEqual([
			[1, { after_seq: 0, limit: 200 }],
			[1, { after_seq: 200, limit: 200 }]
		]);
	});

	it('defers refresh when a send starts while the second gap page is in flight', async () => {
		server.fill(500);
		await thread.open(1);
		await thread.loadNewer();
		server.tombstone(350);
		let release!: () => void;
		h.listMessages.mockClear();
		h.listMessages.mockImplementationOnce(h.listMessages.getMockImplementation()!);
		h.listMessages.mockImplementationOnce((_n: number, o: object) => {
			const page = server.list(o);
			return new Promise((res) => (release = () => res(page)));
		});
		await bump();
		expect(h.listMessages).toHaveBeenCalledTimes(2);
		let failSend!: () => void;
		h.sendMessage.mockImplementationOnce(() => new Promise((_res, rej) => (failSend = () => rej(new Error('offline')))));
		const done = thread.send('hello');
		release();
		await flush();
		expect(thread.messages[349]).toMatchObject({ seq: 350, deleted: false, body: 'body 350' });
		expect(h.listMessages).toHaveBeenCalledTimes(2);
		failSend();
		expect(await done).toBe('failed');
		await flush();
		expect(h.listMessages).toHaveBeenCalledTimes(4);
		expect(thread.messages[349]).toMatchObject({ seq: 350, deleted: true, body: '' });
	});

	// U9
	it('a tombstone replaces the body in place', async () => {
		server.fill(5);
		server.readSeq = 5;
		await thread.open(1);
		server.tombstone(3);
		await bump();
		const row = thread.messages.find((m) => m.seq === 3)!;
		expect(row.deleted).toBe(true);
		expect(row.body).toBe('');
		expect(seqs()).toEqual([1, 2, 3, 4, 5]);
	});

	it('does not prepend rows older than the window from the tombstone page', async () => {
		server.fill(100);
		server.readSeq = 60;
		await thread.open(1); // window 61..100
		server.add(msg(101));
		await bump();
		expect(thread.messages[0].seq).toBe(61);
		expect(thread.newestSeq).toBe(101);
	});

	it('a bump that arrives while the open is loading refreshes once after it', async () => {
		server.fill(5);
		server.readSeq = 5;
		let release!: () => void;
		h.getConversation.mockImplementationOnce(
			() => new Promise((res) => (release = () => res(server.summary())))
		);
		const opening = thread.open(1);
		await flush();
		await bump();
		expect(h.listMessages).not.toHaveBeenCalled();
		server.add(msg(6));
		release();
		await opening;
		await flush();
		expect(thread.newestSeq).toBe(6);
	});

	// U13
	it('never subscribes to hints and survives a garbage notice', async () => {
		const sub = vi.spyOn(chatStore, 'subscribe');
		server.fill(3);
		server.readSeq = 3;
		const t = new ChatThread();
		await t.open(1);
		h.unread.mockResolvedValue({ conversations: [], total: 0 });
		h.listMessages.mockClear();
		chatStore.onHint({ kind: 'chat', conversation: 'x' } as never);
		expect(sub).not.toHaveBeenCalled();
		t.dispose();
		sub.mockRestore();
	});
});

describe('fences', () => {
	// U14
	it('drops an answer that resolves after an identity change', async () => {
		server.fill(3);
		let release!: () => void;
		h.listMessages.mockImplementationOnce(
			(_n: number, o: object) => new Promise((res) => (release = () => res(server.list(o))))
		);
		const opening = thread.open(1);
		await flush();
		h.state.epoch++;
		for (const fn of [...h.state.listeners]) fn('previous');
		release();
		await opening;
		await flush();
		expect(thread.messages).toEqual([]);
		expect(thread.status).toBe('loading');
	});

	// U14b: an identity change closes the thread, so the next bump reads nothing
	// as the new identity. Red with #reset() not clearing #n and the status.
	it('fetches nothing on a bump after an identity change', async () => {
		server.fill(3);
		server.readSeq = 3;
		await thread.open(1);
		expect(thread.status).toBe('ready');
		h.state.epoch++;
		for (const fn of [...h.state.listeners]) fn('previous');
		h.listMessages.mockClear();
		h.getConversation.mockClear();
		await bump();
		thread.atBottom = true;
		thread.tryMarkRead();
		await thread.loadOlder();
		await thread.loadNewer();
		await flush();
		expect(h.listMessages).not.toHaveBeenCalled();
		expect(h.getConversation).not.toHaveBeenCalled();
		expect(h.markRead).not.toHaveBeenCalled();
		expect(thread.messages).toEqual([]);
		expect(thread.status).toBe('loading');
	});

	it('drops an answer that resolves after dispose()', async () => {
		server.fill(3);
		let release!: () => void;
		h.listMessages.mockImplementationOnce(
			(_n: number, o: object) => new Promise((res) => (release = () => res(server.list(o))))
		);
		const opening = thread.open(1);
		await flush();
		thread.dispose();
		release();
		await opening;
		await flush();
		expect(thread.messages).toEqual([]);
		expect(thread.status).toBe('loading');
	});
});

describe('load earlier (U15) and failures (U16)', () => {
	it('prepends the page before the oldest row and ends hasOlder at seq 1', async () => {
		server.fill(120);
		server.readSeq = 120;
		await thread.open(1);
		h.listMessages.mockClear();
		await thread.loadOlder();
		expect(h.listMessages).toHaveBeenCalledWith(1, { before_seq: 71, limit: 50 });
		expect(thread.messages[0].seq).toBe(21);
		await thread.loadOlder();
		await thread.loadOlder();
		expect(thread.messages[0].seq).toBe(1);
		expect(thread.hasOlder).toBe(false);
	});

	it('a failed load-earlier keeps the window and flags it', async () => {
		server.fill(120);
		server.readSeq = 120;
		await thread.open(1);
		h.listMessages.mockRejectedValueOnce(new Error('500'));
		await thread.loadOlder();
		expect(thread.messages).toHaveLength(50);
		expect(thread.olderFailed).toBe(true);
		await thread.loadOlder();
		expect(thread.olderFailed).toBe(false);
		expect(thread.messages).toHaveLength(100);
	});

	it('a failed refresh keeps the window and flags it; a retry clears it', async () => {
		server.fill(5);
		server.readSeq = 5;
		await thread.open(1);
		h.listMessages.mockRejectedValueOnce(new Error('500'));
		await bump();
		expect(thread.refreshFailed).toBe(true);
		expect(seqs()).toEqual([1, 2, 3, 4, 5]);
		server.add(msg(6));
		await thread.refresh();
		expect(thread.refreshFailed).toBe(false);
		expect(seqs()).toEqual([1, 2, 3, 4, 5, 6]);
	});

	it('an initial failure is failed, a 404 is notFound, and reopening does not duplicate', async () => {
		server.fill(3);
		h.getConversation.mockRejectedValueOnce(new Error('500'));
		await thread.open(1);
		expect(thread.status).toBe('failed');
		await thread.open(1);
		expect(thread.status).toBe('ready');
		expect(seqs()).toEqual([1, 2, 3]);
		h.getConversation.mockRejectedValueOnce(new NotFound('nope'));
		await thread.open(2);
		expect(thread.status).toBe('notFound');
	});

	it('a null conversation number is notFound with no request', async () => {
		await thread.open(null);
		expect(thread.status).toBe('notFound');
		expect(h.getConversation).not.toHaveBeenCalled();
	});
});

// U17
describe('mark read', () => {
	async function opened(unread = 3) {
		server.fill(unread);
		server.readSeq = 0;
		await thread.open(1);
		thread.atBottom = true;
	}

	it('sends the newest confirmed seq when the end is in view on a visible tab, then resyncs the badge', async () => {
		await opened();
		thread.tryMarkRead();
		await flush();
		expect(h.markRead).toHaveBeenCalledWith(1, 3);
		expect(resync).toHaveBeenCalledTimes(1);
	});

	it('sends nothing until the end is in view', async () => {
		await opened();
		thread.atBottom = false;
		thread.tryMarkRead();
		await flush();
		expect(h.markRead).not.toHaveBeenCalled();
	});

	it('sends nothing on a hidden tab', async () => {
		await opened();
		visible = false;
		thread.tryMarkRead();
		await flush();
		expect(h.markRead).not.toHaveBeenCalled();
	});

	it('sends nothing while the thread is covered (active is false), and marks once it is shown again', async () => {
		await opened();
		thread.active = false;
		thread.tryMarkRead();
		await flush();
		expect(h.markRead).not.toHaveBeenCalled();
		thread.active = true;
		thread.tryMarkRead();
		await flush();
		expect(h.markRead).toHaveBeenCalledWith(1, 3);
	});

	it('sends the displayed seq, not last_seq, when a gap hides newer rows', async () => {
		server.fill(300);
		server.readSeq = 10;
		await thread.open(1);
		thread.atBottom = true;
		thread.tryMarkRead();
		await flush();
		expect(h.markRead).toHaveBeenCalledWith(1, 210);
	});

	// Pins the behaviour: after an own send
	// re-anchors the window, the reader has seen the NEW newest row, so markRead names it,
	// which also covers the peer rows the re-anchor skipped. Changing that is a decision.
	it('after a re-anchor marks the new newest seq', async () => {
		server.fill(400);
		server.readSeq = 0;
		await thread.open(1);
		thread.atBottom = true;
		thread.tryMarkRead();
		await flush();
		expect(h.markRead).toHaveBeenLastCalledWith(1, 200);
		wireSend();
		expect(await thread.send('hello')).toBe('sent');
		await flush();
		expect(thread.newestSeq).toBe(401);
		thread.tryMarkRead(); // the page's effect, on the newestSeq change
		await flush();
		expect(h.markRead).toHaveBeenLastCalledWith(1, 401);
	});

	it('marks nothing locally on a failure and retries on the next call', async () => {
		await opened();
		h.markRead.mockRejectedValueOnce(new Error('500'));
		thread.tryMarkRead();
		await flush();
		expect(resync).not.toHaveBeenCalled();
		thread.tryMarkRead();
		await flush();
		expect(h.markRead).toHaveBeenCalledTimes(2);
		expect(resync).toHaveBeenCalledTimes(1);
	});

	// U17b: rows that land while a mark is in flight are marked when it settles.
	it('marks rows that arrived while a mark was in flight', async () => {
		await opened();
		let release!: () => void;
		h.markRead.mockImplementationOnce(() => new Promise((res) => (release = () => res({ read_seq: 3 }))));
		thread.tryMarkRead();
		await flush();
		server.add(msg(4));
		await bump();
		expect(thread.newestSeq).toBe(4);
		expect(h.markRead).toHaveBeenCalledTimes(1);
		release();
		await flush();
		expect(h.markRead).toHaveBeenCalledTimes(2);
		expect(h.markRead).toHaveBeenLastCalledWith(1, 4);
	});

	// U17c: red when the retry is not gated on success.
	it('a failed mark does not retry by itself, even when rows arrived', async () => {
		await opened();
		let fail!: () => void;
		h.markRead.mockImplementationOnce(() => new Promise((_res, rej) => (fail = () => rej(new Error('500')))));
		thread.tryMarkRead();
		await flush();
		server.add(msg(4));
		await bump();
		fail();
		await flush();
		expect(h.markRead).toHaveBeenCalledTimes(1);
	});

	// U17d: red when the retry is not gated on the window having grown past the marked seq.
	it('a successful mark with nothing new does not try again', async () => {
		await opened();
		const again = vi.spyOn(thread, 'tryMarkRead');
		thread.tryMarkRead();
		await flush();
		expect(h.markRead).toHaveBeenCalledTimes(1);
		expect(again).toHaveBeenCalledTimes(1);
	});

	it('does not repeat a seq the server already has', async () => {
		await opened();
		thread.tryMarkRead();
		await flush();
		thread.tryMarkRead();
		await flush();
		expect(h.markRead).toHaveBeenCalledTimes(1);
	});
});

// ── PR 3b: the write path ────────────────────────────────────────────────────

/** A server that stores a send under its op_key, like the real one (V10: a replay returns the stored row). */
function wireSend() {
	const byKey = new Map<string, ChatMessage>();
	h.sendMessage.mockImplementation(async (_n: number, body: { body: string; op_key: string; reply_to_seq?: number }) => {
		const seen = byKey.get(body.op_key);
		if (seen) return { message: { ...seen }, replayed: true, refs: [], refs_truncated: false };
		const m = msg(server.lastSeq + 1, {
			mine: true,
			author_agent_key: '',
			author_is_human: true,
			source: 'web',
			body: body.body
		});
		server.add(m);
		byKey.set(body.op_key, m);
		return { message: { ...m }, replayed: false, refs: [], refs_truncated: false };
	});
	return byKey;
}

const apiError = (code: string, message = code) => Object.assign(new Error(message), { code });
const pendingOf = () => thread.items.filter((i) => i.kind === 'pending');

async function readyThread(rows = 3) {
	server.fill(rows);
	await thread.open(1);
}

describe('send without a secure context (BUG-4312)', () => {
	// Plain http on a LAN address is not a secure context: crypto.randomUUID is absent.
	function withoutRandomUUID() {
		Object.defineProperty(crypto, 'randomUUID', { value: undefined, configurable: true });
	}
	afterEach(() => {
		Reflect.deleteProperty(crypto, 'randomUUID');
	});

	// Red before the fix: send() threw "crypto.randomUUID is not a function"; nothing was posted.
	it('sends, with a usable op_key, when crypto.randomUUID does not exist', async () => {
		await readyThread();
		wireSend();
		withoutRandomUUID();
		expect(await thread.send('hello over http')).toBe('sent');
		expect(h.sendMessage).toHaveBeenCalledTimes(1);
		const { op_key } = h.sendMessage.mock.calls[0][1] as { op_key: string };
		expect(op_key.length).toBeGreaterThan(8);
		expect(op_key.length).toBeLessThanOrEqual(128);
		expect(thread.messages.at(-1)).toMatchObject({ body: 'hello over http', mine: true });
	});

	// Red before the fix: an unready thread answered 'stale', which the composer treats as "gone", not "kept".
	it('says the send never started when the thread is not ready, so the text comes back', async () => {
		wireSend();
		expect(await thread.send('too early')).toBe('not_started');
		expect(h.sendMessage).not.toHaveBeenCalled();
	});
});

describe('send', () => {
	// U21: red if resolvePending appends instead of merging by seq (B2).
	it('shows a sending bubble at once and replaces it with the confirmed row', async () => {
		await readyThread();
		wireSend();
		let release!: () => void;
		const real = h.sendMessage.getMockImplementation()!;
		h.sendMessage.mockImplementationOnce(
			(n: number, b: never) => new Promise((res) => (release = () => res(real(n, b))))
		);
		const done = thread.send('hello');
		expect(pendingOf()).toHaveLength(1);
		expect(thread.items.at(-1)).toMatchObject({ kind: 'pending', pending: { body: 'hello', status: 'sending' } });
		release();
		expect(await done).toBe('sent');
		expect(pendingOf()).toHaveLength(0);
		expect(seqs()).toEqual([1, 2, 3, 4]);
		expect(thread.messages.at(-1)).toMatchObject({ body: 'hello', mine: true, source: 'web', author_agent_key: '' });
	});

	it('never sends a context_workspace (Q6)', async () => {
		await readyThread();
		wireSend();
		await thread.send('hi');
		expect(Object.keys(h.sendMessage.mock.calls[0][1]).sort()).toEqual(['body', 'op_key']);
	});

	it('leaves one row when a refresh got the message first (replayed)', async () => {
		await readyThread();
		wireSend();
		const real = h.sendMessage.getMockImplementation()!;
		let release!: () => void;
		h.sendMessage.mockImplementationOnce(
			(n: number, b: never) => new Promise((res) => (release = () => res(real(n, b))))
		);
		const done = thread.send('hello');
		await flush();
		release();
		await done;
		await thread.refresh();
		expect(seqs()).toEqual([1, 2, 3, 4]);
	});

	// U22: red if a retry makes a new key (B1).
	it('keeps a failed bubble and retries with the SAME op_key', async () => {
		await readyThread();
		wireSend();
		h.sendMessage.mockRejectedValueOnce(new Error('network'));
		expect(await thread.send('hello')).toBe('failed');
		expect(pendingOf()).toMatchObject([{ pending: { status: 'failed', body: 'hello' } }]);
		const key = (pendingOf()[0] as { pending: { op_key: string } }).pending.op_key;
		expect(await thread.retry(key)).toBe('sent');
		expect(h.sendMessage.mock.calls[1][1].op_key).toBe(h.sendMessage.mock.calls[0][1].op_key);
		expect(pendingOf()).toHaveLength(0);
		expect(seqs()).toEqual([1, 2, 3, 4]);
	});

	// N4: the write committed, the answer was lost, a refresh shows the row beside the failed bubble.
	it('collapses to one row when Retry replays a send whose answer was lost', async () => {
		await readyThread();
		const byKey = wireSend();
		const real = h.sendMessage.getMockImplementation()!;
		h.sendMessage.mockImplementationOnce(async (n: number, b: never) => {
			await real(n, b); // committed on the server
			throw new Error('timeout');
		});
		expect(await thread.send('hello')).toBe('failed');
		await thread.refresh();
		expect(seqs()).toEqual([1, 2, 3, 4]);
		expect(pendingOf()).toHaveLength(1); // the disclosed duplicate
		const key = (pendingOf()[0] as { pending: { op_key: string } }).pending.op_key;
		expect(await thread.retry(key)).toBe('sent');
		expect((await h.sendMessage.mock.results[1].value).replayed).toBe(true);
		expect(byKey.size).toBe(1);
		expect(seqs()).toEqual([1, 2, 3, 4]);
		expect(pendingOf()).toHaveLength(0);
	});

	// The tombstone wins: red with the replayed live row written over the
	// held tombstone.
	it('a replayed send does not resurrect a row deleted meanwhile (window)', async () => {
		await readyThread();
		wireSend();
		const real = h.sendMessage.getMockImplementation()!;
		h.sendMessage.mockImplementationOnce(async (n: number, b: never) => {
			await real(n, b); // committed, the answer is lost
			throw new Error('timeout');
		});
		expect(await thread.send('hello')).toBe('failed');
		await thread.refresh();
		server.tombstone(4); // deleted elsewhere meanwhile
		await thread.refresh();
		expect(thread.messages.find((m) => m.seq === 4)).toMatchObject({ deleted: true, body: '' });
		const key = (pendingOf()[0] as { pending: { op_key: string } }).pending.op_key;
		expect(await thread.retry(key)).toBe('sent'); // the replay answers the live row
		expect(thread.messages.find((m) => m.seq === 4)).toMatchObject({ deleted: true, body: '' });
	});

	it('a send answered after its row was deleted does not resurrect it in the re-anchored page', async () => {
		server.fill(400);
		server.readSeq = 0;
		await thread.open(1); // hasNewer: the own row re-anchors at the newest page
		wireSend();
		const real = h.sendMessage.getMockImplementation()!;
		h.sendMessage.mockImplementationOnce(async (n: number, b: never) => {
			const res = await real(n, b);
			server.tombstone(res.message.seq); // deleted before the answer is applied
			return res;
		});
		expect(await thread.send('hello')).toBe('sent');
		expect(thread.messages.at(-1)).toMatchObject({ seq: 401, deleted: true, body: '' });
	});

	// Red with the replayed row merged across the hole below the moved window.
	it('a replayed send below the re-anchored window is history: bubble dropped, row not merged', async () => {
		server.fill(400);
		server.readSeq = 0;
		await thread.open(1); // window 1..200, hasNewer
		wireSend();
		const real = h.sendMessage.getMockImplementation()!;
		h.sendMessage.mockImplementationOnce(async (n: number, b: never) => {
			await real(n, b); // A commits as 401, the answer is lost
			throw new Error('timeout');
		});
		expect(await thread.send('A')).toBe('failed');
		for (let i = 0; i < 60; i++) server.add(msg(server.lastSeq + 1)); // peers land: 402..461
		expect(await thread.send('B')).toBe('sent'); // re-anchors to the newest 50
		expect(thread.messages[0].seq).toBeGreaterThan(401);
		const key = (pendingOf()[0] as { pending: { op_key: string } }).pending.op_key;
		expect(await thread.retry(key)).toBe('sent'); // the replay answers seq 401
		const all = seqs();
		for (let i = 1; i < all.length; i++) expect(all[i]).toBe(all[i - 1] + 1);
		expect(all).not.toContain(401);
		expect(pendingOf()).toHaveLength(0);
	});

	it('keeps the gapped window when a retry replays a row already in it', async () => {
		server.fill(400);
		server.readSeq = 0;
		const own = msg(150, { mine: true, author_agent_key: '', author_is_human: true, source: 'web', body: 'A' });
		server.rows[149] = { ...own, body: 'held' };
		await thread.open(1);
		h.sendMessage.mockRejectedValueOnce(new Error('timeout'));
		expect(await thread.send('A')).toBe('failed');
		const key = (pendingOf()[0] as { pending: { op_key: string } }).pending.op_key;
		h.sendMessage.mockResolvedValueOnce({ message: own, replayed: true, refs: [], refs_truncated: false });
		h.listMessages.mockClear();
		expect(await thread.retry(key)).toBe('sent');
		expect(h.listMessages).not.toHaveBeenCalled();
		expect(seqs()).toEqual(Array.from({ length: 200 }, (_, i) => i + 1));
		expect(pendingOf()).toHaveLength(0);
		expect(thread.hasNewer).toBe(true);
		expect(thread.messages[149]).toMatchObject({ seq: 150, body: 'held' });
	});

	// Only a row above the window stays detached. A row below it leaves the
	// server's last sequence as the only sign that newer messages exist.
	it.each([350, 50])('keeps hasNewer after a failed re-anchor for a replay outside the window at seq %i', async (seq) => {
		server.fill(400);
		server.readSeq = 100;
		const own = msg(seq, { mine: true, author_agent_key: '', author_is_human: true, source: 'web', body: 'A' });
		server.rows[seq - 1] = own;
		await thread.open(1); // Window 101..300.
		expect(thread.hasNewer).toBe(true);
		h.sendMessage.mockRejectedValueOnce(new Error('timeout'));
		expect(await thread.send('A')).toBe('failed');
		const key = (pendingOf()[0] as { pending: { op_key: string } }).pending.op_key;
		h.sendMessage.mockResolvedValueOnce({ message: own, replayed: true, refs: [], refs_truncated: false });
		h.listMessages.mockClear();
		h.listMessages.mockRejectedValueOnce(new Error('offline'));
		expect(await thread.retry(key)).toBe('sent');
		expect(h.listMessages).toHaveBeenCalledWith(1, { limit: 50 });
		expect(pendingOf()).toHaveLength(0);
		expect(thread.hasNewer).toBe(true);
		expect(thread.newestSeq).toBe(300);
		expect(thread.detached.map((m) => m.seq)).toEqual(seq > 300 ? [seq] : []);
	});

	// Red with the held-row lookup at #applyOwn reading the window only. The
	// detached row is the reader's tombstone; a replayed answer for its seq
	// carries the live text and must not win (I5).
	it('a held DETACHED tombstone beats a replayed answer for the same seq', async () => {
		server.fill(400);
		server.readSeq = 0;
		await thread.open(1); // window 1..200, hasNewer
		wireSend();
		const real = h.sendMessage.getMockImplementation()!;
		let releaseB!: () => void;
		h.sendMessage.mockImplementationOnce((n: number, b: never) => {
			return new Promise((res) => (releaseB = () => res(real(n, b)))); // B stays 'sending': nothing re-anchors
		});
		h.sendMessage.mockImplementationOnce(real);
		const sendingB = thread.send('B');
		await flush();
		expect(await thread.send('X')).toBe('sent'); // commits as 401 and detaches beside B
		expect(thread.detached.map((m) => m.seq)).toEqual([401]);
		h.deleteMessage.mockResolvedValueOnce({ message: { ...server.rows[400], body: '', deleted: true }, deleted: true });
		expect(await thread.remove(401)).toEqual({ ok: true });
		expect(thread.detached).toMatchObject([{ seq: 401, deleted: true, body: '' }]);
		const live = msg(401, { mine: true, author_agent_key: '', author_is_human: true, source: 'web', body: 'live again' });
		h.sendMessage.mockResolvedValueOnce({ message: live, replayed: true, refs: [], refs_truncated: false });
		expect(await thread.send('Y')).toBe('sent');
		expect(thread.detached).toMatchObject([{ seq: 401, deleted: true, body: '' }]);
		releaseB();
		await sendingB;
	});

	it('discards a failed bubble', async () => {
		await readyThread();
		h.sendMessage.mockRejectedValueOnce(new Error('network'));
		await thread.send('hello');
		thread.discard((pendingOf()[0] as { pending: { op_key: string } }).pending.op_key);
		expect(pendingOf()).toHaveLength(0);
	});

	// U23
	it('sends reply_to_seq, and a deleted or missing target leaves no bubble', async () => {
		await readyThread();
		wireSend();
		await thread.send('re', 2);
		expect(h.sendMessage.mock.calls[0][1].reply_to_seq).toBe(2);
		h.sendMessage.mockRejectedValueOnce(apiError('reply_target_deleted', 'Reply target was deleted'));
		expect(await thread.send('again', 3)).toBe('reply_deleted');
		h.sendMessage.mockRejectedValueOnce(apiError('reply_target_not_found'));
		expect(await thread.send('again', 3)).toBe('reply_missing');
		expect(pendingOf()).toHaveLength(0);
	});

	// N1, N2, N3: refused before the network, so the call count is the assertion.
	it.each([
		['\u0085', 'empty'],
		['😀'.repeat(20_000), 'too_long'],
		['"'.repeat(65_536), 'too_large'],
		['\u0001'.repeat(22_000), 'too_large']
	] as const)('does not send a draft the server would refuse (%#)', async (body, outcome) => {
		await readyThread();
		expect(await thread.send(body)).toBe(outcome);
		expect(h.sendMessage).not.toHaveBeenCalled();
		expect(pendingOf()).toHaveLength(0);
	});

	it('sends a body of only U+FEFF, which the server does not trim', async () => {
		await readyThread();
		wireSend();
		expect(await thread.send('﻿')).toBe('sent');
	});

	// N3, defence in depth: the server's own 400 maps to the same outcome.
	it('maps the server 400 for an over-size request to too_large, with no bubble', async () => {
		await readyThread();
		h.sendMessage.mockRejectedValueOnce(apiError('validation_error', 'Invalid JSON body (maximum 128 KiB)'));
		expect(await thread.send('x')).toBe('too_large');
		expect(pendingOf()).toHaveLength(0);
	});

	// U-gap (B15): red if the confirmed row is discarded when a gap is open. The
	// window moves to the newest page, so the sender sees the row and no row of
	// the old window sits beside it as if contiguous.
	it('re-anchors at the newest page after a send beyond a gap, so the sender sees it', async () => {
		server.fill(400);
		server.readSeq = 0;
		await thread.open(1); // unread 400 > 200: the window ends at 200, hasNewer
		expect(thread.hasNewer).toBe(true);
		const scrollBefore = thread.ownSendTick;
		wireSend();
		expect(await thread.send('hello')).toBe('sent');
		const seqs = thread.messages.map((m) => m.seq);
		const sent = thread.messages.find((m) => m.body === 'hello');
		expect(sent).toBeDefined();
		expect(thread.newestSeq).toBe(sent!.seq);
		for (let i = 1; i < seqs.length; i++) expect(seqs[i]).toBe(seqs[i - 1] + 1);
		expect(seqs).not.toContain(200);
		expect(thread.hasNewer).toBe(false);
		expect(thread.hasOlder).toBe(true);
		expect(pendingOf()).toHaveLength(0);
		expect(thread.ownSendTick).toBeGreaterThan(scrollBefore);
	});

	// N15: red with the window replaced by the confirmed row alone.
	it('keeps the window and detaches the row when the newest page cannot be fetched', async () => {
		server.fill(400);
		server.readSeq = 0;
		await thread.open(1);
		const before = seqs();
		wireSend();
		h.listMessages.mockRejectedValueOnce(new Error('offline'));
		expect(await thread.send('hello')).toBe('sent');
		expect(seqs()).toEqual(before);
		expect(thread.hasNewer).toBe(true);
		expect(thread.detached.map((m) => m.body)).toEqual(['hello']);
		expect(pendingOf()).toHaveLength(0);
	});

	// Both own rows end up in the window.
	// Rewritten for the sequential queue: B's apply waits behind A's held fetch, so
	// awaiting B's send before releasing A's fetch would never settle.
	it('keeps both own rows when two sends land during a held re-anchor', async () => {
		server.fill(400);
		server.readSeq = 0;
		await thread.open(1);
		expect(thread.hasNewer).toBe(true);
		wireSend();
		let releaseA!: () => void;
		h.listMessages.mockImplementationOnce((_n: number, o: object) => {
			const page = server.list(o);
			return new Promise((res) => (releaseA = () => res(page)));
		});
		const a = thread.send('A');
		await flush();
		expect(typeof releaseA).toBe('function');
		const b = thread.send('B');
		await flush();
		releaseA();
		expect(await a).toBe('sent');
		expect(await b).toBe('sent');
		await flush();
		const bodies = thread.messages.map((m) => m.body);
		expect(bodies.slice(-2)).toEqual(['A', 'B']);
		const s = seqs();
		for (let i = 1; i < s.length; i++) expect(s[i]).toBe(s[i - 1] + 1);
		expect(pendingOf()).toHaveLength(0);
	});

	it('is stale after an identity change, with nothing of the old bubble left', async () => {
		await readyThread();
		wireSend();
		let release!: () => void;
		const real = h.sendMessage.getMockImplementation()!;
		h.sendMessage.mockImplementationOnce((n: number, b: never) => new Promise((res) => (release = () => res(real(n, b)))));
		const done = thread.send('hello');
		h.state.epoch++;
		for (const fn of [...h.state.listeners]) fn('old');
		release();
		expect(await done).toBe('stale');
		expect(thread.items).toEqual([]);
	});
});

describe('refresh during a send', () => {
	// U-defer: red if the in-flight deferral is removed (B12).
	it('defers a realtime refresh until the send settles, then refreshes once', async () => {
		await readyThread();
		wireSend();
		const real = h.sendMessage.getMockImplementation()!;
		let release!: () => void;
		h.sendMessage.mockImplementationOnce((n: number, b: never) => new Promise((res) => (release = () => res(real(n, b)))));
		const done = thread.send('hello');
		h.listMessages.mockClear();
		await bump();
		await bump();
		expect(h.listMessages).not.toHaveBeenCalled();
		release();
		await done;
		await flush();
		const calls = h.listMessages.mock.calls.length;
		expect(calls).toBeGreaterThan(0);
		await flush();
		expect(h.listMessages.mock.calls.length).toBe(calls);
		expect(seqs()).toEqual([1, 2, 3, 4]);
	});

	// The deferred refresh's cursor starts past a
	// peer row committed during the send, and the sweep leg brings it in.
	it('does not skip a peer row committed while a send was in flight', async () => {
		await readyThread();
		wireSend();
		const real = h.sendMessage.getMockImplementation()!;
		let release!: () => void;
		h.sendMessage.mockImplementationOnce((n: number, b: never) => new Promise((res) => (release = () => res(real(n, b)))));
		const done = thread.send('hello');
		server.add(msg(4));
		await bump();
		release();
		await done;
		await flush();
		expect(seqs()).toEqual([1, 2, 3, 4, 5]);
	});

	// Red if the one-shot cursor floor is dropped (B18).
	// More than the sweep's 200: only step 1 from below the own row can fetch them.
	it('does not skip any of 201 peer rows committed while a send was in flight', async () => {
		await readyThread();
		wireSend();
		const real = h.sendMessage.getMockImplementation()!;
		let release!: () => void;
		h.sendMessage.mockImplementationOnce((n: number, b: never) => new Promise((res) => (release = () => res(real(n, b)))));
		const done = thread.send('hello');
		for (let seq = 4; seq <= 204; seq++) server.add(msg(seq));
		await bump();
		release();
		await done;
		await flush();
		await flush();
		expect(seqs()).toEqual(Array.from({ length: 205 }, (_, i) => i + 1));
		expect(thread.hasNewer).toBe(false);
	});
});

describe('deferred refresh release', () => {
	/** A send held in flight, a bump deferred behind it, and a peer row the deferred refresh must fetch. */
	async function deferredBehindSend() {
		await readyThread();
		wireSend();
		let settle!: (v: 'ok' | Error) => void;
		const real = h.sendMessage.getMockImplementation()!;
		h.sendMessage.mockImplementationOnce(
			(n: number, b: never) => new Promise((res, rej) => (settle = (v) => (v === 'ok' ? res(real(n, b)) : rej(v))))
		);
		const done = thread.send('mine');
		await flush();
		server.add(msg(4, { body: 'peer' }));
		h.listMessages.mockClear();
		await bump();
		expect(h.listMessages).not.toHaveBeenCalled();
		return { done, settle };
	}

	// N17: red with the call in discard() deleted.
	it('runs after Discard of the send it waited for', async () => {
		const { done, settle } = await deferredBehindSend();
		thread.discard((pendingOf()[0] as { pending: { op_key: string } }).pending.op_key);
		await flush();
		expect(h.listMessages).toHaveBeenCalled();
		expect(seqs()).toContain(4);
		settle(new Error('late'));
		await done;
	});

	// N18: red with the call after a successful send deleted.
	it('runs after the send is confirmed', async () => {
		const { done, settle } = await deferredBehindSend();
		settle('ok');
		expect(await done).toBe('sent');
		await flush();
		expect(seqs()).toContain(4);
	});

	// N19: red with the call after a refusal deleted.
	it('runs after the send is refused', async () => {
		const { done, settle } = await deferredBehindSend();
		settle(apiError('reply_target_deleted'));
		expect(await done).toBe('reply_deleted');
		await flush();
		expect(seqs()).toEqual([1, 2, 3, 4]);
	});

	// N20: red with the call after a failed send deleted.
	it('runs after the send fails', async () => {
		const { done, settle } = await deferredBehindSend();
		settle(new Error('network'));
		expect(await done).toBe('failed');
		await flush();
		expect(seqs()).toEqual([1, 2, 3, 4]);
	});
});

describe('remove', () => {
	// U24, N6: red if the tombstone is not merged (B5).
	it('replaces the row with the tombstone in place', async () => {
		await readyThread();
		server.tombstone(2);
		h.deleteMessage.mockResolvedValue({ message: { ...server.rows[1] }, deleted: true });
		expect(await thread.remove(2)).toEqual({ ok: true });
		expect(h.deleteMessage).toHaveBeenCalledWith(1, 2);
		expect(thread.messages[1]).toMatchObject({ seq: 2, deleted: true, body: '' });
	});

	it('treats deleted:false with the tombstone as success', async () => {
		await readyThread();
		server.tombstone(2);
		h.deleteMessage.mockResolvedValue({ message: { ...server.rows[1] }, deleted: false });
		expect(await thread.remove(2)).toEqual({ ok: true });
		expect(thread.messages[1].deleted).toBe(true);
	});

	it('keeps the live row until the server confirms success', async () => {
		await readyThread();
		let finish!: (value: unknown) => void;
		h.deleteMessage.mockImplementation(() => new Promise(resolve => { finish = resolve; }));
		const pending = thread.remove(2);
		expect(thread.messages[1].deleted).toBe(false);
		finish({ message: { ...server.rows[1], deleted: true, body: '' }, deleted: true });
		expect(await pending).toEqual({ ok: true });
		expect(thread.messages[1].deleted).toBe(true);
	});

	it.each([{}, new Error('Failed to fetch')])('returns the fallback without server error text (%s)', async (error) => {
		await readyThread();
		h.deleteMessage.mockRejectedValue(error);
		expect(await thread.remove(2)).toEqual({ ok: false, message: "Couldn't delete that message. Try again." });
	});

	it('keeps the row when the delete fails', async () => {
		await readyThread();
		h.deleteMessage.mockRejectedValue(apiError('forbidden', 'Only the author may delete this message'));
		expect(await thread.remove(2)).toEqual({ ok: false, message: 'Only the author may delete this message' });
		expect(thread.messages[1]).toMatchObject({ seq: 2, deleted: false, body: 'body 2' });
		expect(thread.status).toBe('ready');
	});

	it('says not found when the conversation is gone', async () => {
		await readyThread();
		h.deleteMessage.mockRejectedValue(new NotFound());
		expect(await thread.remove(2)).toEqual({ ok: false, message: "Couldn't delete that message. Try again." });
		expect(thread.status).toBe('notFound');
	});
});

describe('ordering', () => {
	const contiguous = () => {
		const s = seqs();
		for (let i = 1; i < s.length; i++) if (s[i] !== s[i - 1] + 1) return `break at ${s[i - 1]}->${s[i]}`;
		return 'ok';
	};

	// 201 peer rows skipped by an own row are still
	// filled when a refresh is in flight. The send's apply queues behind the held
	// refresh, so the send is awaited only after the refresh is released.
	it('fills 201 skipped peer rows when the send lands during a held refresh', async () => {
		await readyThread();
		wireSend();
		let release!: () => void;
		h.listMessages.mockImplementationOnce((_n: number, o: object) => {
			const page = server.list(o);
			return new Promise((res) => (release = () => res(page)));
		});
		await bump();
		for (let seq = 4; seq <= 204; seq++) server.add(msg(seq));
		const sent = thread.send('hello');
		await flush();
		release();
		expect(await sent).toBe('sent');
		await flush();
		await flush();
		expect(contiguous()).toBe('ok');
		expect(thread.newestSeq).toBe(205);
	});

	// Two sends around a peer row all land
	// contiguous. Rewritten: window fetches are sequential now, so the holds are
	// released one at a time instead of two fetches being outstanding together.
	it('fills the peer row between two own rows sent around it', async () => {
		server.fill(400);
		server.readSeq = 0;
		await thread.open(1);
		wireSend();
		const holds: Array<() => void> = [];
		h.listMessages.mockImplementation((_n: number, o: object) => {
			const page = server.list(o);
			return new Promise((res) => holds.push(() => res(page)));
		});
		const b = thread.send('B');
		await flush();
		server.add(msg(402));
		const a = thread.send('A');
		await flush();
		expect(holds).toHaveLength(1);
		h.listMessages.mockImplementation(async (_n: number, o: object) => server.list(o));
		holds[0]();
		expect(await b).toBe('sent');
		expect(await a).toBe('sent');
		await flush();
		await flush();
		expect(contiguous()).toBe('ok');
		expect(thread.messages.slice(-3).map((m) => m.seq)).toEqual([401, 402, 403]);
		expect(pendingOf()).toHaveLength(0);
		expect(thread.detached).toEqual([]);
	});

	// Red if a delete answer merges a row the window no longer holds (B21).
	it('does not insert a tombstone below a window that a re-anchor moved', async () => {
		server.fill(400);
		server.readSeq = 0;
		await thread.open(1);
		wireSend();
		server.tombstone(5);
		let release!: () => void;
		h.deleteMessage.mockImplementation(
			() => new Promise((res) => (release = () => res({ message: { ...server.rows[4] }, deleted: true })))
		);
		const d = thread.remove(5);
		expect(await thread.send('hello')).toBe('sent');
		release();
		expect(await d).toEqual({ ok: true });
		await flush();
		expect(contiguous()).toBe('ok');
		expect(seqs()).not.toContain(5);
	});
});

// ── S1: serialized window ops and a contiguous window ──
describe('S1 serialized window', () => {
	const contiguous = () => seqs().every((q, i, all) => i === 0 || q === all[i - 1] + 1);

	/** Window [1,2,3], a send held while peers 4-6 commit, then the own row 7 with the fill failing: it detaches. */
	async function detachedThread() {
		await readyThread(3);
		thread.atBottom = true;
		wireSend();
		const real = h.sendMessage.getMockImplementation()!;
		let release!: () => void;
		h.sendMessage.mockImplementationOnce((n: number, b: never) => new Promise((res) => (release = () => res(real(n, b)))));
		const done = thread.send('mine');
		for (let seq = 4; seq <= 6; seq++) server.add(msg(seq));
		h.listMessages.mockRejectedValue(new Error('offline'));
		release();
		expect(await done).toBe('sent');
		h.listMessages.mockImplementation(async (_n: number, o: object) => server.list(o));
		await flush();
	}

	// Mark-read never passes a hole. Red with the fill skipped (N4).
	it('marks only a contiguous window and fills the skipped peer rows before the own row', async () => {
		await readyThread(3);
		thread.atBottom = true;
		wireSend();
		const marks: Array<{ seq: number; newest: number; ok: boolean }> = [];
		h.markRead.mockImplementation(async (_n: number, seq: number) => {
			marks.push({ seq, newest: thread.newestSeq, ok: contiguous() });
			return { read_seq: seq };
		});
		const real = h.sendMessage.getMockImplementation()!;
		let release!: () => void;
		h.sendMessage.mockImplementationOnce((n: number, b: never) => new Promise((res) => (release = () => res(real(n, b)))));
		const done = thread.send('mine');
		for (let seq = 4; seq <= 6; seq++) server.add(msg(seq));
		release();
		expect(await done).toBe('sent');
		await flush();
		await flush();
		expect(seqs()).toEqual([1, 2, 3, 4, 5, 6, 7]);
		thread.tryMarkRead(); // the page's effect keys on newestSeq
		await flush();
		expect(marks.length).toBeGreaterThan(0);
		for (const m of marks) expect(m).toMatchObject({ seq: m.newest, ok: true });
		expect(marks.at(-1)?.seq).toBe(7);
	});

	// A stale page cannot un-delete a row. Red with the delete applied
	// outside the queue (N3).
	it('applies a delete after the refresh page that was fetched before it', async () => {
		await readyThread(5);
		let release!: () => void;
		let calls = 0;
		h.listMessages.mockImplementation((_n: number, o: object) => {
			const page = server.list(o);
			if (++calls !== 2) return Promise.resolve(page);
			return new Promise((res) => (release = () => res(page)));
		});
		await bump();
		expect(typeof release).toBe('function');
		server.tombstone(2);
		h.deleteMessage.mockResolvedValue({ message: { ...server.rows[1] }, deleted: true });
		const d = thread.remove(2);
		await flush();
		release();
		expect(await d).toEqual({ ok: true });
		await flush();
		expect(thread.messages[1]).toMatchObject({ seq: 2, deleted: true });
	});

	// More skipped rows than the fill bound detach the own row. Red with the
	// bound removed (N6) or the row published inside the window (N7).
	it('detaches an own row 1,200 peer rows away, then Show newer reaches it once', async () => {
		await readyThread(3);
		wireSend();
		const real = h.sendMessage.getMockImplementation()!;
		let release!: () => void;
		h.sendMessage.mockImplementationOnce((n: number, b: never) => new Promise((res) => (release = () => res(real(n, b)))));
		const done = thread.send('mine');
		for (let seq = 4; seq <= 1203; seq++) server.add(msg(seq));
		release();
		expect(await done).toBe('sent');
		await flush();
		expect(contiguous()).toBe(true);
		expect(thread.newestSeq).toBe(3 + 200 * REFRESH_MAX_PAGES);
		expect(thread.detached.map((m) => m.seq)).toEqual([1204]);
		expect(thread.hasNewer).toBe(true);
		expect(pendingOf()).toHaveLength(0);
		expect(thread.refreshFailed).toBe(false);
		for (let i = 0; i < 5 && thread.hasNewer; i++) await thread.loadNewer();
		expect(thread.hasNewer).toBe(false);
		expect(thread.detached).toEqual([]);
		expect(seqs()).toEqual(Array.from({ length: 1204 }, (_, i) => i + 1));
	});

	// Q2 pin: a detached row is outside the window for every reader.
	it('keeps a detached row out of newestSeq, mark-read, the divider and the loadNewer cursor', async () => {
		await detachedThread();
		expect(seqs()).toEqual([1, 2, 3]);
		expect(thread.detached.map((m) => m.seq)).toEqual([7]);
		expect(thread.newestSeq).toBe(3);
		expect(thread.unreadCount).toBe(3);
		expect(thread.dividerIndex).toBe(0);
		h.markRead.mockClear();
		thread.tryMarkRead();
		await flush();
		expect(h.markRead.mock.calls).toEqual([[1, 3]]);
		h.listMessages.mockClear();
		await thread.loadNewer();
		expect(h.listMessages.mock.calls[0]).toEqual([1, { after_seq: 3, limit: 200 }]);
	});

	// A failed fill keeps the send a success and the row reachable.
	it('detaches the own row when the fill fails, with the outcome sent and no refresh error', async () => {
		await detachedThread();
		expect(thread.hasNewer).toBe(true);
		expect(pendingOf()).toHaveLength(0);
		expect(thread.refreshFailed).toBe(false);
	});

	it('tombstones a detached row in the detached list', async () => {
		await detachedThread();
		server.tombstone(7);
		h.deleteMessage.mockResolvedValue({ message: { ...server.rows[6] }, deleted: true });
		expect(await thread.remove(7)).toEqual({ ok: true });
		expect(thread.detached).toMatchObject([{ seq: 7, deleted: true }]);
		expect(seqs()).toEqual([1, 2, 3]);
	});

	// Red with loadNewer merging a page that landed during a send (N13): the server
	// answers late, after the own row committed, so the page carries it beside its bubble.
	it('does not merge a Show-newer page that carries the row of a send still in flight', async () => {
		server.fill(250);
		server.readSeq = 0;
		await thread.open(1); // window 1..200, hasNewer
		expect(thread.hasNewer).toBe(true);
		wireSend();
		let page!: () => void;
		h.listMessages.mockImplementationOnce((_n: number, o: object) => new Promise((res) => (page = () => res(server.list(o)))));
		const newer = thread.loadNewer();
		await flush();
		const real = h.sendMessage.getMockImplementation()!;
		let answer!: () => void;
		h.sendMessage.mockImplementationOnce((n: number, b: never) => {
			const committed = real(n, b); // committed now, answered later
			return new Promise((res) => (answer = () => res(committed)));
		});
		const sending = thread.send('mine');
		await flush();
		page();
		await newer;
		await flush();
		expect(seqs()).not.toContain(251);
		expect(pendingOf()).toHaveLength(1);
		answer();
		expect(await sending).toBe('sent');
	});

	// Red with the window ops not chained (N1): at most one window fetch at a time.
	it('never has two window fetches outstanding', async () => {
		server.fill(400);
		server.readSeq = 100;
		await thread.open(1);
		wireSend();
		h.deleteMessage.mockImplementation(async () => ({ message: { ...server.rows[149] }, deleted: true }));
		let live = 0;
		let max = 0;
		h.listMessages.mockImplementation(async (_n: number, o: object) => {
			live++;
			max = Math.max(max, live);
			await Promise.resolve();
			await Promise.resolve();
			const page = server.list(o);
			live--;
			return page;
		});
		await Promise.all([thread.loadOlder(), thread.loadNewer(), thread.refresh(), thread.send('x'), thread.remove(150)]);
		await flush();
		expect(max).toBe(1);
	});

	// Red with the own apply outside the queue (N2): the bubble stays until the held refresh lets go.
	it('applies an own row after a refresh that is already running', async () => {
		await readyThread(3);
		wireSend();
		let release!: () => void;
		h.listMessages.mockImplementationOnce((_n: number, o: object) => {
			const page = server.list(o);
			return new Promise((res) => (release = () => res(page)));
		});
		await bump();
		const done = thread.send('mine');
		await flush();
		expect(pendingOf()).toHaveLength(1);
		expect(seqs()).toEqual([1, 2, 3]);
		release();
		expect(await done).toBe('sent');
		await flush();
		expect(seqs()).toEqual([1, 2, 3, 4]);
		expect(pendingOf()).toHaveLength(0);
	});

	/** A send that commits at once and answers when `answer()` is called. */
	function heldCommittedSend() {
		const real = h.sendMessage.getMockImplementation()!;
		let answer!: () => void;
		h.sendMessage.mockImplementationOnce((n: number, b: never) => {
			const committed = real(n, b);
			return new Promise((res) => (answer = () => res(committed)));
		});
		return () => answer;
	}

	/** Invariant I9: no own row is visible both as a row (window or detached) and as a sending bubble. */
	function expectNoRowBesideItsBubble() {
		const sending = pendingOf().length;
		const own = [...thread.messages, ...thread.detached].filter((m) => m.mine).length;
		return { sending, own };
	}

	// TASK-4044, N12: red with the own apply fetching while another send is
	// in flight.
	it('detaches the first own row without fetching while a second send is in flight (I9, N12)', async () => {
		server.fill(400);
		server.readSeq = 0;
		await thread.open(1);
		expect(thread.hasNewer).toBe(true);
		wireSend();
		const aGet = heldCommittedSend();
		const a = thread.send('A');
		await flush();
		const answerA = aGet();
		const bGet = heldCommittedSend();
		const b = thread.send('B'); // commits as 402 while its answer is held
		await flush();
		const answerB = bGet();
		expect(server.lastSeq).toBe(402);
		answerA();
		expect(await a).toBe('sent');
		await flush();
		// B's committed row 402 must not be in the window while B's bubble still shows.
		expect(seqs()).not.toContain(402);
		expect(thread.detached.map((m) => m.seq)).toEqual([401]);
		expect(expectNoRowBesideItsBubble()).toEqual({ sending: 1, own: 1 });
		answerB();
		expect(await b).toBe('sent');
		await flush();
		expect(pendingOf()).toHaveLength(0);
		const all = [...thread.messages, ...thread.detached].filter((m) => m.mine).map((m) => m.seq);
		expect(all.sort()).toEqual([401, 402]);
	});

	// TASK-4044, N14: red with the refresh merging a page that landed during
	// a send.
	it('drops a refresh page that lands while a send is in flight rather than show its row twice (I9, N14)', async () => {
		await readyThread(3);
		wireSend();
		let land!: () => void;
		h.listMessages.mockImplementationOnce((_n: number, o: object) => new Promise((res) => (land = () => res(server.list(o)))));
		await bump();
		const answer = heldCommittedSend();
		const sending = thread.send('mine'); // commits as 4 while the refresh page is still out
		await flush();
		expect(server.lastSeq).toBe(4);
		land(); // the page now carries row 4
		await flush();
		expect(seqs()).toEqual([1, 2, 3]);
		expect(pendingOf()).toHaveLength(1);
		expect(expectNoRowBesideItsBubble()).toEqual({ sending: 1, own: 0 });
		answer()();
		expect(await sending).toBe('sent');
		await flush();
		expect(seqs()).toEqual([1, 2, 3, 4]);
		expect(pendingOf()).toHaveLength(0);
	});

	// N16: red with #fill not rechecking for a send in flight after its await.
	it('detaches rather than fill a page that carries the row of a send retried meanwhile (I9, N16)', async () => {
		await readyThread(3);
		wireSend();
		const real = h.sendMessage.getMockImplementation()!;
		h.sendMessage.mockImplementationOnce(async (n: number, b: never) => {
			await real(n, b); // F commits as 4, the answer is lost
			throw new Error('timeout');
		});
		expect(await thread.send('F')).toBe('failed');
		const keyF = (pendingOf()[0] as { pending: { op_key: string } }).pending.op_key;
		let land!: () => void;
		h.listMessages.mockImplementationOnce((_n: number, o: object) => new Promise((res) => (land = () => res(server.list(o)))));
		const a = thread.send('A'); // commits as 5: past the end, so the fill page after 3 is held
		await flush();
		expect(typeof land).toBe('function');
		const answerF = heldCommittedSend();
		const f = thread.retry(keyF);
		await flush();
		land(); // the page carries F's row 4 while F's bubble is sending
		await flush();
		expect(seqs()).toEqual([1, 2, 3]);
		expect(expectNoRowBesideItsBubble()).toEqual({ sending: 1, own: 1 });
		answerF()();
		expect(await f).toBe('sent');
		expect(await a).toBe('sent');
		await flush();
		expect(pendingOf()).toHaveLength(0);
		const own = [...thread.messages, ...thread.detached].filter((m) => m.mine).map((m) => m.seq);
		expect(own.sort()).toEqual([4, 5]);
	});

	// Red with the chain kept across a reset (N10): the reopen would wait for the old fetch.
	it('does not wait for, or apply, a fetch that began under the previous identity', async () => {
		await readyThread(3);
		server.add(msg(4, { body: 'stale' }));
		let release!: () => void;
		h.listMessages.mockImplementationOnce((_n: number, o: object) => {
			const page = server.list(o);
			return new Promise((res) => (release = () => res(page)));
		});
		await bump();
		h.state.epoch++;
		for (const fn of [...h.state.listeners]) fn('previous');
		server.rows = [msg(1, { body: 'new1' })];
		await thread.open(1);
		release();
		await flush();
		expect(thread.status).toBe('ready');
		expect(thread.messages.map((m) => m.body)).toEqual(['new1']);
	});
});

// TASK-4044 3c: the ref verdicts the thread collects.
describe('refs (3c)', () => {
	const key = (ref: string, workspace = 'w') => refKey(workspace, ref);
	const vis = (ref: string, workspace = 'w'): ChatRef => ({ workspace, ref, state: 'visible', title: `t ${ref}` });
	const restricted = (ref: string): ChatRef => ({ workspace: 'w', ref, state: 'restricted' });
	const unresolved = (ref: string): ChatRef => ({ workspace: 'w', ref, state: 'unresolved' });

	/** Every list read answers one ref of its own: T-<call index>. */
	function tagEachCall() {
		let i = 0;
		h.listMessages.mockClear();
		h.listMessages.mockImplementation(async (_n: number, o: object) => ({
			...server.list(o),
			refs: [vis(`T-${++i}`)]
		}));
	}
	const tagged = () => Array.from({ length: h.listMessages.mock.calls.length }, (_, i) => key(`T-${i + 1}`));
	function expectEveryCallAbsorbed() {
		expect(h.listMessages.mock.calls.length).toBeGreaterThan(0);
		for (const k of tagged()) expect(thread.refs.has(k), k).toBe(true);
	}

	// U33: one row per list site; a site that skips the absorb leaves its call's ref out (M33a-g).
	describe('every list site absorbs the page refs (U33)', () => {
		it('a: open with unread (after_seq)', async () => {
			tagEachCall();
			server.fill(5);
			server.readSeq = 2;
			await thread.open(1);
			expect(h.listMessages.mock.calls[0][1]).toMatchObject({ after_seq: 2 });
			expectEveryCallAbsorbed();
		});

		it('a: open with nothing unread (newest page)', async () => {
			tagEachCall();
			server.fill(3);
			server.readSeq = 3;
			await thread.open(1);
			expect(h.listMessages.mock.calls[0][1]).toMatchObject({ limit: 50 });
			expectEveryCallAbsorbed();
		});

		it('b: loadOlder', async () => {
			tagEachCall();
			server.fill(120);
			server.readSeq = 120;
			await thread.open(1);
			await thread.loadOlder();
			expect(h.listMessages.mock.calls[1][1]).toHaveProperty('before_seq');
			expectEveryCallAbsorbed();
			expect(h.listMessages.mock.calls).toHaveLength(2);
		});

		it('c: loadNewer', async () => {
			tagEachCall();
			server.fill(400);
			server.readSeq = 0;
			await thread.open(1);
			expect(thread.hasNewer).toBe(true);
			await thread.loadNewer();
			expect(h.listMessages.mock.calls).toHaveLength(2);
			expectEveryCallAbsorbed();
		});

		it('d: refresh, the rows after the newest', async () => {
			server.fill(3);
			server.readSeq = 3;
			await thread.open(1);
			tagEachCall();
			server.add(msg(4));
			await bump();
			expect(h.listMessages.mock.calls[0][1]).toMatchObject({ after_seq: 3 });
			expect(thread.refs.has(key('T-1'))).toBe(true);
		});

		it('e: refresh, the tombstone page', async () => {
			server.fill(3);
			server.readSeq = 3;
			await thread.open(1);
			tagEachCall();
			await bump();
			expect(h.listMessages.mock.calls).toHaveLength(2);
			expect(thread.refs.has(key('T-2'))).toBe(true);
		});

		it('e: refresh, the tombstone page with a gap (after_seq = oldest - 1)', async () => {
			server.fill(400);
			server.readSeq = 0;
			await thread.open(1);
			expect(thread.hasNewer).toBe(true);
			tagEachCall();
			await bump();
			expect(h.listMessages.mock.calls).toHaveLength(1);
			expect(h.listMessages.mock.calls[0][1]).toMatchObject({ after_seq: 0 });
			expectEveryCallAbsorbed();
		});

		it('f: applyOwn re-anchor at the newest page', async () => {
			server.fill(400);
			server.readSeq = 0;
			await thread.open(1);
			wireSend();
			tagEachCall();
			expect(await thread.send('hello')).toBe('sent');
			expect(h.listMessages.mock.calls).toHaveLength(1);
			expectEveryCallAbsorbed();
		});

		it('g: fill of the skipped peer rows', async () => {
			server.fill(3);
			server.readSeq = 3;
			await thread.open(1);
			wireSend();
			for (const seq of [4, 5, 6]) server.add(msg(seq));
			tagEachCall();
			expect(await thread.send('hello')).toBe('sent');
			expect(h.listMessages.mock.calls.length).toBeGreaterThan(0);
			expectEveryCallAbsorbed();
		});
	});

	it('the send response refs are absorbed (M33h)', async () => {
		await readyThread();
		wireSend();
		const real = h.sendMessage.getMockImplementation()!;
		h.sendMessage.mockImplementation(async (n: number, b: never) => ({
			...(await real(n, b)),
			refs: [vis('S-1')]
		}));
		expect(await thread.send('see [[w::S-1]]')).toBe('sent');
		expect(thread.refs.get(key('S-1'))).toMatchObject({ state: 'visible' });
	});

	it('a ref first seen on an older page still links after a refresh', async () => {
		server.fill(120);
		server.readSeq = 120;
		await thread.open(1);
		h.listMessages.mockImplementation(async (_n: number, o: { before_seq?: number }) => ({
			...server.list(o),
			refs: o.before_seq !== undefined ? [vis('OLD-1')] : []
		}));
		await thread.loadOlder();
		expect(thread.refs.has(key('OLD-1'))).toBe(true);
		server.add(msg(121));
		await bump();
		expect(thread.refs.get(key('OLD-1'))).toMatchObject({ state: 'visible' });
	});

	// U34: verdicts are per reader (M32).
	describe('identity (U34)', () => {
		const change = () => {
			h.state.epoch++;
			for (const fn of [...h.state.listeners]) fn('previous');
		};

		it('an identity change clears refs', async () => {
			tagEachCall();
			await readyThread();
			expect(thread.refs.size).toBeGreaterThan(0);
			change();
			expect(thread.refs.size).toBe(0);
		});

		it('a reopen clears refs', async () => {
			tagEachCall();
			await readyThread();
			h.listMessages.mockImplementation(async (_n: number, o: object) => ({ ...server.list(o), refs: [] }));
			await thread.open(1);
			expect(thread.refs.size).toBe(0);
		});

		it('a page that resolves after the reset absorbs nothing', async () => {
			await readyThread();
			let release!: () => void;
			h.listMessages.mockImplementationOnce((_n: number, o: object) => {
				const page = { ...server.list(o), refs: [vis('LATE-1')] };
				return new Promise((res) => (release = () => res(page)));
			});
			server.add(msg(4));
			await bump();
			change();
			release();
			await flush();
			expect(thread.refs.size).toBe(0);
		});

		it('a send answered after the reset absorbs nothing', async () => {
			await readyThread();
			wireSend();
			const real = h.sendMessage.getMockImplementation()!;
			let release!: () => void;
			h.sendMessage.mockImplementationOnce(
				(n: number, b: never) =>
					new Promise((res) => (release = () => res(real(n, b).then((r: object) => ({ ...r, refs: [vis('LATE-2')] })))))
			);
			const done = thread.send('x');
			change();
			release();
			expect(await done).toBe('stale');
			expect(thread.refs.size).toBe(0);
		});
	});

	// U35: the merge rule (Q-h, M34).
	describe('merge rule (U35)', () => {
		async function serve(refs: ChatRef[]) {
			h.listMessages.mockImplementation(async (_n: number, o: object) => ({ ...server.list(o), refs }));
			await bump();
		}
		const state = (ref: string) => thread.refs.get(key(ref))?.state;

		it('visible then restricted gives restricted', async () => {
			await readyThread();
			await serve([vis('A-1')]);
			expect(state('A-1')).toBe('visible');
			await serve([restricted('A-1')]);
			expect(state('A-1')).toBe('restricted');
			expect(thread.refs.get(key('A-1'))?.title).toBeUndefined();
		});

		it('restricted then visible gives visible', async () => {
			await readyThread();
			await serve([restricted('A-1')]);
			await serve([vis('A-1')]);
			expect(thread.refs.get(key('A-1'))).toMatchObject({ state: 'visible', title: 't A-1' });
		});

		it('visible then unresolved stays visible', async () => {
			await readyThread();
			await serve([vis('A-1')]);
			await serve([unresolved('A-1')]);
			expect(state('A-1')).toBe('visible');
		});

		it('restricted then unresolved stays restricted', async () => {
			await readyThread();
			await serve([restricted('A-1')]);
			await serve([unresolved('A-1')]);
			expect(state('A-1')).toBe('restricted');
		});

		it('empty then unresolved gives unresolved', async () => {
			await readyThread();
			await serve([unresolved('A-1')]);
			expect(state('A-1')).toBe('unresolved');
		});

		it('keys by workspace as well as ref', async () => {
			await readyThread();
			await serve([vis('A-1', 'w'), restricted('A-1')].map((r, i) => (i ? { ...r, workspace: 'other' } : r)));
			expect(thread.refs.get(key('A-1', 'w'))?.state).toBe('visible');
			expect(thread.refs.get(key('A-1', 'other'))?.state).toBe('restricted');
		});
	});
});

describe('pending records (TASK-4315)', () => {
	it('saves the attempt before POST, then removes it on success', async () => {
		await thread.open(1);
		h.sendMessage.mockImplementation(async (_n, payload) => {
			expect(listPending('u1', 1)).toEqual([{ userId: 'u1', n: 1, op_key: payload.op_key, body: 'original', reply_seq: 4 }]);
			return { message: msg(1, { mine: true }), replayed: false };
		});
		expect(await thread.send('original', 4)).toBe('sent');
		expect(listPending('u1', 1)).toEqual([]);
	});
	it('loads an interrupted attempt as unconfirmed without POST or blocking refresh', async () => {
		savePending('u1', 1, 'original-key', 'original', 4);
		thread.dispose(); thread = new ChatThread();
		await thread.open(1);
		expect(thread.items).toEqual([{ kind: 'pending', pending: { op_key: 'original-key', body: 'original', reply_to_seq: 4, status: 'unconfirmed' } }]);
		expect(h.sendMessage).not.toHaveBeenCalled();
		h.listMessages.mockClear(); await thread.refresh();
		expect(h.listMessages).toHaveBeenCalled();
		expect(h.sendMessage).not.toHaveBeenCalled();
	});
	it('Retry sends the original body, reply sequence and operation key, and clears the record', async () => {
		savePending('u1', 1, 'original-key', 'original body', 4);
		await thread.open(1);
		let answer!: (res: object) => void;
		h.sendMessage.mockReturnValue(new Promise((resolve) => { answer = resolve; }));
		const sending = thread.retry('original-key');
		expect(h.sendMessage).toHaveBeenCalledWith(1, { body: 'original body', reply_to_seq: 4, op_key: 'original-key' });
		expect(thread.items.at(-1)).toMatchObject({ pending: { status: 'sending' } });
		answer({ message: msg(1, { mine: true }), replayed: true });
		expect(await sending).toBe('sent'); expect(listPending('u1', 1)).toEqual([]);
	});
	it('Discard removes only the local attempt', async () => {
		savePending('u1', 1, 'op', 'uncertain'); await thread.open(1);
		thread.discard('op');
		expect(listPending('u1', 1)).toEqual([]); expect(thread.items).toEqual([]);
		expect(h.sendMessage).not.toHaveBeenCalled(); expect(h.deleteMessage).not.toHaveBeenCalled();
	});
	it.each([1, 2])('late success after opening conversation %s settles its own record', async (next) => {
		await thread.open(1);
		let answer!: (res: object) => void;
		h.sendMessage.mockReturnValue(new Promise((resolve) => { answer = resolve; }));
		const sending = thread.send('late success');
		expect(listPending('u1', 1)).toHaveLength(1);
		await thread.open(next);
		answer({ message: msg(1, { mine: true }), replayed: false });
		expect(await sending).toBe('stale'); expect(listPending('u1', 1)).toEqual([]);
	});
	it('late refusal restores only the ORIGINAL draft and leaves the open draft untouched', async () => {
		await thread.open(1);
		let reject!: (reason: unknown) => void;
		h.sendMessage.mockReturnValue(new Promise((_, no) => { reject = no; }));
		const sending = thread.send('refused body', 4);
		setDraft('u1', 1, 'A next'); setDraft('u1', 2, 'B private draft', 8);
		await thread.open(2);
		reject({ code: 'reply_target_deleted' });
		expect(await sending).toBe('stale');
		expect(getDraft('u1', 1)).toEqual({ userId: 'u1', n: 1, text: 'refused body\nA next', replySeq: null });
		expect(getDraft('u1', 2)).toEqual({ userId: 'u1', n: 2, text: 'B private draft', replySeq: 8 });
		expect(listPending('u1', 1)).toEqual([]); expect(thread.items).toEqual([]);
	});
	it('a definite refusal in the open thread removes its pending record', async () => {
		await thread.open(1);
		let stored = false;
		h.sendMessage.mockImplementation(async () => {
			stored = listPending('u1', 1).length === 1;
			throw { code: 'reply_target_not_found' };
		});
		expect(await thread.send('refused', 4)).toBe('reply_missing');
		expect(stored).toBe(true);
		expect(listPending('u1', 1)).toEqual([]);
	});
	it.each(['success', 'refusal'])('a late %s cannot settle a record from a later identity epoch', async (result) => {
		await thread.open(1);
		let answer!: (res: object) => void; let reject!: (reason: unknown) => void;
		h.sendMessage.mockReturnValue(new Promise((yes, no) => { answer = yes; reject = no; }));
		const sending = thread.send('old identity', 4);
		const opKey = h.sendMessage.mock.calls[0][1].op_key;
		h.state.epoch++; // another session, even when its user ID happens to match again
		for (const fn of [...h.state.listeners]) fn('u1');
		savePending('u1', 1, opKey, 'later session');
		setDraft('u1', 1, 'later draft');
		if (result === 'success') answer({ message: msg(1), replayed: false });
		else reject({ code: 'reply_target_deleted' });
		expect(await sending).toBe('stale');
		expect(listPending('u1', 1)[0]?.body).toBe('later session');
		expect(getDraft('u1', 1)?.text).toBe('later draft');
	});
});
