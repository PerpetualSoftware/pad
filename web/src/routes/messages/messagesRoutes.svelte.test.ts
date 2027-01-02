// Runs in the jsdom vitest project (filename ends `.svelte.test.ts`).
//
// TASK-4044: the /messages routes. The layout redirects the signed-out and does
// not redirect a guest; the list page renders the inbox; the /messages/[n]
// thread (PR 3a) says "not found" for a bad number or a 404, shows the window,
// the "N new" divider and the Row H states, and marks read only from its bottom
// sentinel.
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { NOTICE } from '#lib/chat/compose.ts';
import { render, cleanup } from '@testing-library/svelte';
import { createRawSnippet, tick, flushSync } from 'svelte';

const h = vi.hoisted(() => ({
	getConversation: vi.fn(),
	markRead: vi.fn(),
	listMessages: vi.fn(),
	sendMessage: vi.fn(),
	deleteMessage: vi.fn(),
	listConversations: vi.fn(),
	sessions: vi.fn(),
	ensure: vi.fn(),
	authenticated: true,
	listeners: [] as Array<(prev: string) => void>,
	load: vi.fn(),
	goto: vi.fn(),
	// Bumped by a test to stand for an identity change: fences taken earlier fail.
	identityGen: 0,
	chat: { unreadByNumber: {} as Record<number, number> },
	resync: vi.fn(),
	setChat: vi.fn(),
	coarse: false
}));

class NotFound extends Error {
	code = 'not_found';
}
class ReplyDeleted extends Error {
	code = 'reply_target_deleted';
}

// A fine pointer by default, so the thread focuses its composer on open (TASK-5030).
vi.mock('#lib/stores/breakpoint.svelte.ts', async (importOriginal) => ({
	...(await importOriginal<typeof import('#lib/stores/breakpoint.svelte.ts')>()),
	viewport: {
		get isMobile() { return false; },
		get isCoarsePointer() { return h.coarse; },
		get dragDisabled() { return h.coarse; }
	}
}));
vi.mock('#lib/api/client.ts', () => ({
	api: {
		chat: {
			getConversation: h.getConversation,
			markRead: h.markRead,
			listMessages: h.listMessages,
			listConversations: h.listConversations,
			ensureConversation: h.ensure,
			sendMessage: h.sendMessage,
			deleteMessage: h.deleteMessage
		},
		sessions: { list: h.sessions },
		auth: { setChatEnabled: h.setChat }
	},
	isNotFoundError: (e: unknown) => e instanceof NotFound,
	isReplyTargetDeletedError: (e: unknown) => e instanceof ReplyDeleted,
	isReplyTargetNotFoundError: () => false
}));
vi.mock('#lib/stores/auth.svelte.ts', () => ({
	authStore: {
		load: h.load,
		ensureLoaded: h.load,
		get user() {
			return { chat_enabled: live.chatOn };
		},
		userId: 'u1',
		emailVerified: true,
		setChatEnabled: (_id: string, on: boolean) => {
			live.chatOn = on;
		},
		get authenticated() {
			return h.authenticated;
		},
		identityFence: () => {
			const gen = h.identityGen;
			return () => h.identityGen === gen;
		},
		onIdentityChange: (fn: (prev: string) => void) => {
			h.listeners.push(fn);
			return () => {
				const i = h.listeners.indexOf(fn);
				if (i >= 0) h.listeners.splice(i, 1);
			};
		}
	}
}));
vi.mock('#lib/stores/chat.svelte.ts', () => ({
	chatStore: {
		get version() {
			return live.version;
		},
		resync: h.resync,
		get unreadByNumber() {
			return h.chat.unreadByNumber;
		}
	}
}));
// The confirmation dialog is mounted in the root layout, which these route tests do not render.
vi.mock('#lib/stores/confirmDialog.svelte.ts', () => ({ confirmDialog: { request: vi.fn(async () => true) } }));
vi.mock('$app/navigation', () => ({ goto: h.goto }));

// An IntersectionObserver double: the test fires the callback by hand. `lastIO`
// is the bottom sentinel's observer; `dividerIO` is the unread divider's.
type IOCallback = (e: Array<{ isIntersecting: boolean }>) => void;
let lastIO: { cb: IOCallback } | null = null;
let dividerIO: { cb: IOCallback } | null = null;
class FakeIO {
	cb: IOCallback;
	constructor(cb: IOCallback) {
		this.cb = cb;
	}
	observe(el: Element) {
		if (el.classList.contains('sentinel')) lastIO = { cb: this.cb };
		if (el.id === 'unread-divider') dividerIO = { cb: this.cb };
	}
	disconnect() {}
}

// chatStore.version as a rune, so a bump re-runs the thread's refresh effect.
// Read lazily by the mock above, after this line has run.
const live = $state({ version: 0, chatOn: true });

import MessagesLayout from './+layout.svelte';
import MessagesPage from './+page.svelte';
import ThreadPage from './[n]/+page.svelte';
import { page } from '$app/state';
import { lastWorkspace } from '#lib/stores/lastWorkspace.svelte.ts';
import { chatInbox } from '#lib/stores/chatInbox.svelte.ts';

// jsdom reports the document as not visible; the presence poll only runs while it is.
Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'visible' });

const child = createRawSnippet(() => ({ render: () => `<div data-testid="child">child</div>` }));

async function settle() {
	for (let i = 0; i < 10; i++) {
		await Promise.resolve();
		await tick();
		flushSync();
	}
}

// The shape the server sends; mine is false for an agent (X-Pad-Agent), true for the human.
const message = (seq: number, over: Record<string, unknown> = {}) => ({
	id: `m${seq}`,
	conversation_id: 'c3',
	seq,
	author_agent_key: 'agent-3',
	author_is_human: false,
	mine: false,
	source: 'cli',
	body: `body ${seq}`,
	created_at: '2026-10-26T12:00:00.000000000Z',
	deleted: false,
	...over
});
const pageOf = (messages: ReturnType<typeof message>[], over: Record<string, unknown> = {}) => ({
	messages,
	oldest_seq: messages[0]?.seq ?? 0,
	newest_seq: messages.at(-1)?.seq ?? 0,
	last_seq: messages.at(-1)?.seq ?? 0,
	read_seq: 0,
	has_more: false,
	refs: [],
	refs_truncated: false,
	...over
});

const conv = (n: number, over: Record<string, unknown> = {}) => ({
	id: `c${n}`,
	number: n,
	kind: 'direct',
	title: '',
	agent_key: `agent-${n}`,
	last_seq: 0,
	created_at: '',
	updated_at: '',
	read_seq: 0,
	unread: 0,
	...over
});

beforeEach(() => {
	for (const f of Object.values(h)) if (typeof f === 'function' && 'mockReset' in f) (f as ReturnType<typeof vi.fn>).mockReset();
	h.authenticated = true;
	h.coarse = false;
	live.chatOn = true;
	h.chat.unreadByNumber = {};
	h.load.mockResolvedValue({ authenticated: true });
	h.listConversations.mockResolvedValue({ conversations: [conv(3)], unread_total: 0 });
	h.getConversation.mockResolvedValue(conv(3));
	h.listMessages.mockResolvedValue(pageOf([]));
	h.sessions.mockResolvedValue({ sessions: [], count: 0 });
	page.params = {};
	// The route tests render the /messages route itself: Chat is in route mode.
	page.url = new URL('http://localhost/messages');
	lastWorkspace.clear();
	// The inbox is a singleton: start each test from a cold one.
	chatInbox.conversations = [];
	chatInbox.loaded = false;
	chatInbox.failed = false;
	chatInbox.sessions = null;
	chatInbox.checkedAt = null;
	chatInbox.ensuring = new Set();
	chatInbox.rateLimited = {};
	chatInbox.ensureFailed = {};
});

afterEach(() => {
	cleanup();
	// cleanup() unmounts every page, which releases its presence owner; an armed
	// poll after it is a leaked owner (fake timers only: real ones cannot be counted).
	if (vi.isFakeTimers()) expect(vi.getTimerCount(), 'a page left a presence owner started').toBe(0);
	chatInbox.stopPresence();
	vi.useRealTimers();
	page.params = {};
});

describe('/messages layout (TASK-4044)', () => {
	it('renders its children once signed in', async () => {
		const { queryByTestId } = render(MessagesLayout, { props: { children: child } });
		await settle();
		expect(queryByTestId('child')).not.toBeNull();
		expect(h.goto).not.toHaveBeenCalled();
	});

	it('sends a signed-out visitor to /login and renders nothing', async () => {
		h.load.mockResolvedValue({ authenticated: false });
		const { queryByTestId } = render(MessagesLayout, { props: { children: child } });
		await settle();
		expect(h.goto).toHaveBeenCalledWith('/login?redirect=%2Fmessages', { replaceState: true });
		expect(queryByTestId('child')).toBeNull();
	});

	it('sends the visitor to /login when the session probe fails', async () => {
		h.load.mockRejectedValue(new Error('down'));
		const { queryByTestId } = render(MessagesLayout, { props: { children: child } });
		await settle();
		expect(h.goto).toHaveBeenCalledWith('/login?redirect=%2Fmessages', { replaceState: true });
		expect(queryByTestId('child')).toBeNull();
	});

	it('does NOT redirect a guest: only the signed-out are sent away', async () => {
		h.load.mockResolvedValue({ authenticated: true, user: { is_guest: true } });
		const { queryByTestId } = render(MessagesLayout, { props: { children: child } });
		await settle();
		expect(h.goto).not.toHaveBeenCalled();
		expect(queryByTestId('child')).not.toBeNull();
	});
});

describe('/messages with the Chat setting off (TASK-4315)', () => {
	it('shows the Chat is off page, not the children, and starts no chat read', async () => {
		live.chatOn = false;
		const { queryByTestId, getByRole } = render(MessagesLayout, { props: { children: child } });
		await settle();
		expect(queryByTestId('child')).toBeNull();
		expect(getByRole('heading', { name: /chat is off/i })).toBeTruthy();
		expect(getByRole('button', { name: /turn on chat/i })).toBeTruthy();
		expect(h.goto).not.toHaveBeenCalled();
	});

	// TASK-4515: the off page is the shared centred state with a real primary Button.
	it('the off page is one h1 and a primary Turn on Chat button', async () => {
		live.chatOn = false;
		const { getByRole, container } = render(MessagesLayout, { props: { children: child } });
		await settle();
		expect(getByRole('heading', { level: 1, name: /chat is off/i })).toBeTruthy();
		expect(container.querySelectorAll('h1')).toHaveLength(1);
		expect(getByRole('button', { name: /turn on chat/i }).matches('.chat-state .btn.primary')).toBe(true);
	});

	it('turning it on saves the setting and then shows the page that was asked for, in place', async () => {
		live.chatOn = false;
		h.setChat.mockResolvedValue({ chat_enabled: true });
		const { queryByTestId, getByRole } = render(MessagesLayout, { props: { children: child } });
		await settle();
		getByRole('button', { name: /turn on chat/i }).click();
		await settle();
		expect(h.setChat).toHaveBeenCalledWith(true);
		expect(queryByTestId('child')).not.toBeNull();
		expect(h.goto).not.toHaveBeenCalled();
	});

	it('a failed save keeps the off page and says so', async () => {
		live.chatOn = false;
		h.setChat.mockRejectedValue(new Error('boom'));
		const { queryByTestId, getByRole, findByText } = render(MessagesLayout, { props: { children: child } });
		await settle();
		getByRole('button', { name: /turn on chat/i }).click();
		await settle();
		expect(queryByTestId('child')).toBeNull();
		expect(await findByText(/couldn.t turn chat on/i)).toBeTruthy();
	});

	it('a signed-out visitor still goes to /login, not to the off page', async () => {
		live.chatOn = false;
		h.load.mockResolvedValue({ authenticated: false });
		const { queryByRole } = render(MessagesLayout, { props: { children: child } });
		await settle();
		expect(h.goto).toHaveBeenCalledWith('/login?redirect=%2Fmessages', { replaceState: true });
		expect(queryByRole('heading', { name: /chat is off/i })).toBeNull();
	});
});

describe('/messages page (TASK-4044)', () => {
	// TASK-4186 PR B: the bare line is replaced by the help, but only on a known-empty inbox.
	it('renders the empty-state help when there are no agents and no conversations', async () => {
		h.listConversations.mockResolvedValue({ conversations: [], unread_total: 0 });
		const { container } = render(MessagesPage);
		await settle();
		expect(container.textContent).toContain('No one to message yet');
		expect(container.textContent).toContain('/pad:connect');
		expect(container.textContent).not.toContain('No conversations yet.');
	});

	it('does not say no one to message when the sessions read is unavailable', async () => {
		h.listConversations.mockResolvedValue({ conversations: [], unread_total: 0 });
		h.sessions.mockRejectedValue(Object.assign(new Error('503'), { code: 'unavailable' }));
		const { container } = render(MessagesPage);
		await settle();
		expect(container.textContent).not.toContain('No one to message yet');
	});

	it('lists the conversations', async () => {
		const { container, getByText } = render(MessagesPage);
		await settle();
		expect(getByText('Chat')).toBeTruthy();
		expect(container.querySelector('a[href="/messages/3"]')).not.toBeNull();
	});

	it('says so when the first load fails', async () => {
		h.listConversations.mockRejectedValue(new Error('boom'));
		const { getByText } = render(MessagesPage);
		await settle();
		expect(getByText('Could not load your conversations.')).toBeTruthy();
	});

	// Nothing else retries a failed list while the unread fetch is fine.
	it('Try again reloads the list once and shows it', async () => {
		h.listConversations.mockRejectedValueOnce(new Error('boom'));
		const { container, getByText } = render(MessagesPage);
		await settle();
		expect(h.listConversations).toHaveBeenCalledTimes(1);
		getByText('Try again').click();
		await settle();
		expect(h.listConversations).toHaveBeenCalledTimes(2);
		expect(container.querySelector('a[href="/messages/3"]')).not.toBeNull();
		expect(container.textContent).not.toContain('Could not load');
	});

	// A failed reload keeps the last list, and must say so.
	it('a failed reload keeps the list, says so, and Try again clears it', async () => {
		const { container, getByText } = render(MessagesPage);
		await settle();
		h.listConversations.mockRejectedValueOnce(new Error('boom'));
		await chatInbox.load();
		await settle();
		expect(container.querySelector('a[href="/messages/3"]')).not.toBeNull();
		expect(container.textContent).toContain("Couldn't refresh your conversations.");
		getByText('Try again').click();
		await settle();
		expect(container.querySelector('a[href="/messages/3"]')).not.toBeNull();
		expect(container.textContent).not.toContain("Couldn't refresh");
	});

	// TASK-4515: the inbox sits under the shared header; a failure is a notice strip with a Button.
	it('the inbox title is the header h1, with Back in the header on the route', async () => {
		const { container, getByText } = render(MessagesPage);
		await settle();
		const h1s = container.querySelectorAll('h1');
		expect(h1s).toHaveLength(1);
		expect(h1s[0].textContent).toBe('Chat');
		expect(h1s[0].closest('header.chat-header')).not.toBeNull();
		expect(getByText('Back').closest('header.chat-header')).not.toBeNull();
	});

	it('a load failure is a notice strip whose Try again is a Button', async () => {
		h.listConversations.mockRejectedValue(new Error('boom'));
		const { container, getByRole } = render(MessagesPage);
		await settle();
		const notice = container.querySelector('.notice')!;
		expect(notice.textContent).toContain('Could not load your conversations.');
		expect(getByRole('button', { name: 'Try again' }).matches('.notice .btn')).toBe(true);
	});

	it('the first load shows the inline skeleton, not a Loading line', async () => {
		h.listConversations.mockReturnValue(new Promise(() => {}));
		const { container, getByRole } = render(MessagesPage);
		await settle();
		expect(getByRole('status', { name: 'Loading content' })).toBeTruthy();
		expect(container.textContent).not.toContain('Loading...');
	});

	it('labels both sections when the roster and the conversations both show', async () => {
		h.sessions.mockResolvedValue({ sessions: [{ id: 's-g', agent: 'ghost', state: 'online', armed: true, connected_at: '' }], count: 1 });
		const { getByRole } = render(MessagesPage);
		await settle();
		expect(getByRole('heading', { level: 2, name: 'Start a conversation' })).toBeTruthy();
		expect(getByRole('heading', { level: 2, name: 'Conversations' })).toBeTruthy();
	});

	it('Back goes to / when no workspace is remembered', async () => {
		const { getByText } = render(MessagesPage);
		await settle();
		expect(getByText('Back').getAttribute('href')).toBe('/');
	});

	it('Back returns to the remembered workspace', async () => {
		lastWorkspace.note('alice', 'proj');
		const { getByText } = render(MessagesPage);
		await settle();
		const a = getByText('Back to proj');
		expect(a.getAttribute('href')).toBe('/alice/proj');
	});
});

// Row J (TASK-4044 2b-ii): an identity change to signed-out leaves the page.
describe('/messages layout identity change (TASK-4044 2b-ii)', () => {
	async function mountAndChange(authenticated: boolean) {
		render(MessagesLayout, { props: { children: child } });
		await settle();
		h.goto.mockClear();
		h.authenticated = authenticated;
		for (const fn of [...h.listeners]) fn('previous-user');
	}

	it('redirects to /login when the new identity is signed out', async () => {
		await mountAndChange(false);
		expect(h.goto).toHaveBeenCalledWith('/login', { replaceState: true });
	});

	it('does not redirect on a swap to another signed-in user', async () => {
		await mountAndChange(true);
		expect(h.goto).not.toHaveBeenCalled();
	});

	it('stops listening when the layout unmounts', async () => {
		const base = h.listeners.length;
		const { unmount } = render(MessagesLayout, { props: { children: child } });
		await settle();
		expect(h.listeners.length).toBe(base + 1);
		unmount();
		expect(h.listeners.length).toBe(base);
	});
});

describe('/messages roster (TASK-4044 2b-ii)', () => {
	const live = (agent: string) => ({ id: `s-${agent}`, agent, state: 'online', armed: true, connected_at: '' });
	const ghostButton = (c: HTMLElement) => [...c.querySelectorAll('button')].find((b) => b.textContent?.includes('ghost')) as HTMLButtonElement;

	beforeEach(() => {
		h.sessions.mockResolvedValue({ sessions: [live('ghost')], count: 1 });
	});

	// BUG-4321: an agent with a DM is ONE card in the conversation list, carrying both its
	// presence and its preview; the roster lists only agents with nobody to open yet.
	it('shows a DM agent once, with presence and preview, and a session-only agent once, in the roster', async () => {
		h.chat.unreadByNumber = { 3: 5 };
		h.listConversations.mockResolvedValue({
			conversations: [
				conv(3, {
					last_message: { seq: 1, author_agent_key: 'agent-3', author_is_human: false, excerpt: 'found an edge case', deleted: false, created_at: '' }
				})
			],
			unread_total: 5
		});
		h.sessions.mockResolvedValue({ sessions: [live('ghost'), live('agent-3')], count: 2 });
		const { container } = render(MessagesPage);
		await settle();
		const cards = container.querySelectorAll('a[href="/messages/3"]');
		expect(cards).toHaveLength(1);
		expect(cards[0].querySelector('.presence-label')?.textContent).toBe('Live · armed');
		expect(cards[0].textContent).toContain('found an edge case');
		expect(cards[0].querySelector('.unread-badge')!.textContent).toBe('5');
		const roster = container.querySelector('ul[aria-label="Agents to start a chat with"]')!;
		expect(roster.querySelector('a')).toBeNull();
		expect(roster.textContent).not.toContain('agent-3');
		expect(roster.querySelectorAll('li')).toHaveLength(1);
		const btn = ghostButton(container);
		expect(btn.textContent).toContain('Start chat');
		expect(btn.disabled).toBe(false);
		expect(container.textContent!.match(/ghost/g)).toHaveLength(1);
	});

	it('drops the roster section when every agent already has a conversation', async () => {
		h.sessions.mockResolvedValue({ sessions: [live('agent-3')], count: 1 });
		const { container } = render(MessagesPage);
		await settle();
		expect(container.querySelector('ul[aria-label="Agents to start a chat with"]')).toBeNull();
		expect(container.querySelectorAll('a[href="/messages/3"]')).toHaveLength(1);
	});

	it('goes to the new chat only after the POST resolves, and not on a failure', async () => {
		let resolve!: (v: unknown) => void;
		h.ensure.mockReturnValue(new Promise((r) => (resolve = r)));
		const { container } = render(MessagesPage);
		await settle();
		ghostButton(container).click();
		await settle();
		expect(h.goto).not.toHaveBeenCalled();
		resolve({ conversation: conv(7), created: true });
		await settle();
		expect(h.goto).toHaveBeenCalledWith('/messages/7');
	});

	it('does not navigate when the page was left before the POST resolved', async () => {
		let resolve!: (v: unknown) => void;
		h.ensure.mockReturnValue(new Promise((r) => (resolve = r)));
		const { container, unmount } = render(MessagesPage);
		await settle();
		ghostButton(container).click();
		await settle();
		unmount();
		resolve({ conversation: conv(7), created: true });
		await settle();
		expect(h.goto).not.toHaveBeenCalled();
	});

	it('does not navigate when the ensure fails', async () => {
		h.ensure.mockRejectedValue(new Error('500'));
		const { container } = render(MessagesPage);
		await settle();
		ghostButton(container).click();
		await settle();
		expect(h.goto).not.toHaveBeenCalled();
		expect(container.textContent).toContain("Couldn't start the chat. Try again.");
		expect(ghostButton(container).disabled).toBe(false);
	});

	it('a double click posts once and the button is disabled meanwhile', async () => {
		h.ensure.mockReturnValue(new Promise(() => {}));
		const { container } = render(MessagesPage);
		await settle();
		const btn = ghostButton(container);
		btn.click();
		await settle();
		expect(btn.disabled).toBe(true);
		btn.click();
		await settle();
		expect(h.ensure).toHaveBeenCalledTimes(1);
	});

	// K3: the button must come back in the DOM once the ensure settles.
	it('re-enables the button in the DOM after a settled ensure', async () => {
		let resolve!: (v: unknown) => void;
		h.ensure.mockReturnValue(new Promise((r) => (resolve = r)));
		const { container } = render(MessagesPage);
		await settle();
		ghostButton(container).click();
		await settle();
		expect(ghostButton(container).disabled).toBe(true);
		h.ensure.mockReset();
		resolve({ conversation: conv(7), created: true });
		await settle();
		expect(ghostButton(container).disabled).toBe(false);
	});

	it('a 429 shows the copy and keeps the button off until the cool-down ends', async () => {
		vi.useFakeTimers();
		h.ensure.mockRejectedValue(Object.assign(new Error('rl'), { code: 'rate_limited' }));
		const { container } = render(MessagesPage);
		await settle();
		ghostButton(container).click();
		await settle();
		expect(container.textContent).toContain('Too many new chats right now. Try again in a few seconds.');
		expect(ghostButton(container).disabled).toBe(true);
		await vi.advanceTimersByTimeAsync(5000);
		await settle();
		expect(ghostButton(container).disabled).toBe(false);
		expect(container.textContent).not.toContain('Too many new chats');
	});
});

describe('presence ref count across a navigation (TASK-4044 2b-ii)', () => {
	it.each([
		['start before stop', true],
		['stop before start', false]
	])('/messages to /messages/[n], %s: one timer, one poll per tick', async (_n, startFirst) => {
		// Counts the presence timer only: on a fine pointer the thread focuses its
		// composer, and a focus change arms jsdom's own rendering-update timer.
		h.coarse = true;
		vi.useFakeTimers();
		page.params = { n: '3' };
		const list = render(MessagesPage);
		await settle();
		expect(vi.getTimerCount()).toBe(1);
		let thread!: ReturnType<typeof render>;
		if (startFirst) {
			thread = render(ThreadPage);
			list.unmount();
		} else {
			list.unmount();
			thread = render(ThreadPage);
		}
		await settle();
		expect(vi.getTimerCount()).toBe(1);
		const before = h.sessions.mock.calls.length;
		await vi.advanceTimersByTimeAsync(10_000);
		expect(h.sessions.mock.calls.length - before).toBe(1);
		thread.unmount();
		expect(vi.getTimerCount()).toBe(0);
	});
});

describe('/messages/[n] thread (TASK-4044 PR 3a)', () => {
	it('names the agent and shows the window in seq order', async () => {
		page.params = { n: '3' };
		h.getConversation.mockResolvedValue({ ...conv(3), last_seq: 2, read_seq: 2, unread: 0 });
		h.listMessages.mockResolvedValue(
			pageOf([message(1), message(2, { mine: true, author_agent_key: '', author_is_human: true })], {
				read_seq: 2
			})
		);
		const { container } = render(ThreadPage);
		await settle();
		expect(h.getConversation).toHaveBeenCalledWith(3);
		expect(container.textContent).toContain('agent-3');
		const rows = [...container.querySelectorAll('article')];
		expect(rows.map((r) => r.getAttribute('data-seq'))).toEqual(['1', '2']);
		expect(rows[1].classList.contains('mine')).toBe(true);
		expect(rows[1].textContent).toContain('You');
		expect(container.querySelector('#unread-divider')).toBeNull();
		expect(container.textContent).not.toContain('Jump to unread');
	});

	// TASK-4515: one header row; the title is the only h1 and the agent is named once there.
	it('a thread has exactly one h1, in the header, with the back chevron to the inbox', async () => {
		page.params = { n: '3' };
		const { container, getByRole } = render(ThreadPage);
		await settle();
		const h1s = container.querySelectorAll('h1');
		expect(h1s).toHaveLength(1);
		expect(h1s[0].closest('header.chat-header')).not.toBeNull();
		expect(h1s[0].textContent).toBe('agent-3');
		expect(h1s[0].getAttribute('title')).toBe('agent-3');
		const back = getByRole('link', { name: 'All conversations' });
		expect(back.getAttribute('href')).toBe('/messages');
		expect(back.closest('header.chat-header')).not.toBeNull();
		// The route has no Close: the page is the destination.
		expect(container.querySelector('header.chat-header button')).toBeNull();
	});

	// TASK-4515: rows group by sender within a day; each local day opens with a separator.
	it('a window over two days has two day separators, and one meta line per group', async () => {
		page.params = { n: '3' };
		h.getConversation.mockResolvedValue({ ...conv(3), last_seq: 4, read_seq: 4, unread: 0 });
		const d1 = new Date(2026, 9, 25, 12, 0).toISOString();
		const d1b = new Date(2026, 9, 25, 12, 2).toISOString();
		const d2 = new Date(2026, 9, 26, 9, 0).toISOString();
		const d2b = new Date(2026, 9, 26, 9, 1).toISOString();
		h.listMessages.mockResolvedValue(
			pageOf([message(1, { created_at: d1 }), message(2, { created_at: d1b }), message(3, { created_at: d2 }), message(4, { created_at: d2b })], { read_seq: 4 })
		);
		const { container } = render(ThreadPage);
		await settle();
		const days = container.querySelectorAll('.scroller [role="separator"].day');
		expect(days).toHaveLength(2);
		// The separator sits right before the first row of its day.
		expect(days[1].nextElementSibling!.getAttribute('data-seq')).toBe('3');
		expect(container.querySelectorAll('.scroller .meta')).toHaveLength(2);
		expect([...container.querySelectorAll('article')].map((a) => a.classList.contains('head'))).toEqual([true, false, true, false]);
	});

	it('with unread, the day separator comes before the divider at the same row', async () => {
		page.params = { n: '3' };
		h.getConversation.mockResolvedValue({ ...conv(3), last_seq: 2, read_seq: 1, unread: 1 });
		h.listMessages.mockResolvedValue(
			pageOf([message(1, { created_at: new Date(2026, 9, 25, 12, 0).toISOString() }), message(2, { created_at: new Date(2026, 9, 26, 12, 0).toISOString() })], { read_seq: 1 })
		);
		const { container } = render(ThreadPage);
		await settle();
		const divider = container.querySelector('#unread-divider')!;
		expect(divider.previousElementSibling!.matches('.day')).toBe(true);
		expect(divider.nextElementSibling!.getAttribute('data-seq')).toBe('2');
	});

	it('the empty thread is the shared centred state and names the agent', async () => {
		page.params = { n: '3' };
		h.listMessages.mockResolvedValue(pageOf([], { read_seq: 0 }));
		const { container } = render(ThreadPage);
		await settle();
		const state = container.querySelector('.scroller .chat-state')!;
		expect(state.textContent).toContain('No messages yet');
		expect(state.textContent).toContain('Send agent-3 a message to start the conversation.');
	});

	it('not found keeps its h1 as the only heading level 1', async () => {
		page.params = { n: 'abc' };
		const { container, getByRole } = render(ThreadPage);
		await settle();
		expect(getByRole('heading', { level: 1, name: 'Conversation not found' }).closest('.chat-state')).not.toBeNull();
		expect(container.querySelectorAll('h1')).toHaveLength(1);
	});

	it('a failed load offers a primary Try again in the centred state', async () => {
		page.params = { n: '3' };
		h.getConversation.mockRejectedValue(new Error('500'));
		const { container, getByRole } = render(ThreadPage);
		await settle();
		expect(container.querySelectorAll('h1')).toHaveLength(1);
		expect(getByRole('button', { name: 'Try again' }).matches('.chat-state .btn.primary')).toBe(true);
	});

	it.each(['abc', '0', '-1', '1.5', '3x', ''])('"%s" is not a conversation number: not found, no request', async (raw) => {
		page.params = { n: raw };
		const { container } = render(ThreadPage);
		await settle();
		expect(container.textContent).toContain('Conversation not found');
		expect(h.getConversation).not.toHaveBeenCalled();
	});

	it('a 404 shows not found', async () => {
		page.params = { n: '99' };
		h.getConversation.mockRejectedValue(new NotFound('nope'));
		const { container } = render(ThreadPage);
		await settle();
		expect(container.textContent).toContain('Conversation not found');
		
	});

	it('another failure is not reported as not found', async () => {
		page.params = { n: '3' };
		h.getConversation.mockRejectedValue(new Error('500'));
		const { container } = render(ThreadPage);
		await settle();
		expect(container.textContent).toContain('Could not load this conversation');
		expect(container.textContent).not.toContain('Conversation not found');
		expect(container.textContent).toContain('Try again');
	});

	it('shows a presence dot for the agent in the header', async () => {
		page.params = { n: '3' };
		h.sessions.mockResolvedValue({
			sessions: [{ id: 's', agent: 'agent-3', state: 'online', armed: true, connected_at: '' }],
			count: 1
		});
		const { container } = render(ThreadPage);
		await settle();
		expect(container.querySelector('header .presence-dot')).not.toBeNull();
		expect(container.querySelector('header .presence-label')!.textContent).toBe('Live · armed');
	});

	it('the dot reads unknown until the first sessions read lands', async () => {
		page.params = { n: '3' };
		h.sessions.mockReturnValue(new Promise(() => {}));
		const { container } = render(ThreadPage);
		await settle();
		expect(container.querySelector('header .presence-label')!.textContent).toBe('Status unknown');
	});

	// Row H (TASK-4044 2b-i): a failed load needs a way back that is not a reload.
	it('Try again refetches once after a failure and shows the conversation', async () => {
		page.params = { n: '3' };
		h.getConversation.mockRejectedValueOnce(new Error('500'));
		const { container, getByText } = render(ThreadPage);
		await settle();
		expect(container.textContent).toContain('Could not load this conversation');
		expect(h.getConversation).toHaveBeenCalledTimes(1);
		getByText('Try again').click();
		await settle();
		expect(h.getConversation).toHaveBeenCalledTimes(2);
		expect(container.textContent).not.toContain('Could not load');
		expect(container.textContent).toContain('agent-3');
	});

	it('a Try again answer that outlives its identity is dropped', async () => {
		page.params = { n: '3' };
		h.getConversation.mockRejectedValueOnce(new Error('500'));
		const { container, getByText } = render(ThreadPage);
		await settle();
		let resolve!: (c: ReturnType<typeof conv>) => void;
		h.getConversation.mockReturnValue(new Promise((r) => (resolve = r)));
		getByText('Try again').click();
		await settle();
		h.identityGen++;
		resolve(conv(3));
		await settle();
		expect(container.textContent).not.toContain('agent-3');
	});

	it('leaving the page stops the presence poll', async () => {
		page.params = { n: '3' };
		const { unmount } = render(ThreadPage);
		await settle();
		expect(h.sessions).toHaveBeenCalledTimes(1);
		unmount();
		document.dispatchEvent(new Event('visibilitychange'));
		await settle();
		expect(h.sessions).toHaveBeenCalledTimes(1);
	});

	it('drops an answer that outlives its identity', async () => {
		page.params = { n: '3' };
		let resolve!: (c: ReturnType<typeof conv>) => void;
		h.getConversation.mockReturnValue(new Promise((r) => (resolve = r)));
		const { container } = render(ThreadPage);
		await settle();
		h.identityGen++;
		resolve(conv(3));
		await settle();
		expect(container.textContent).not.toContain('agent-3');
	});

	// U8: the divider is where the reader left off, and the chip scrolls to it.
	describe('with unread', () => {
		let scrolled: Element[];
		beforeEach(() => {
			scrolled = [];
			lastIO = null;
			dividerIO = null;
			Element.prototype.scrollIntoView = function (this: Element) {
				scrolled.push(this);
			};
			vi.stubGlobal('IntersectionObserver', FakeIO);
			page.params = { n: '3' };
			h.getConversation.mockResolvedValue({ ...conv(3), last_seq: 4, read_seq: 2, unread: 2 });
			h.listMessages.mockResolvedValue(pageOf([message(3), message(4)], { read_seq: 2 }));
			h.markRead.mockResolvedValue({ read_seq: 4 });
		});
		afterEach(() => {
			vi.unstubAllGlobals();
			delete (Element.prototype as { scrollIntoView?: unknown }).scrollIntoView;
		});

		it('shows "2 new" before the first unread row and scrolls to it on open and on Jump to unread', async () => {
			const { container, getByText } = render(ThreadPage);
			await settle();
			expect(h.listMessages).toHaveBeenCalledWith(3, { after_seq: 2, limit: 200 });
			const divider = container.querySelector('#unread-divider')!;
			expect(divider.textContent).toContain('2 new');
			expect(divider.nextElementSibling!.getAttribute('data-seq')).toBe('3');
			expect(scrolled).toContain(divider);
			scrolled.length = 0;
			// The pill shows only once the divider is reported out of view.
			dividerIO!.cb([{ isIntersecting: false }]);
			await settle();
			getByText('Jump to unread').click();
			expect(scrolled).toEqual([divider]);
		});

		it('marks read only once the bottom sentinel is in view, with the displayed seq', async () => {
			render(ThreadPage);
			await settle();
			expect(h.markRead).not.toHaveBeenCalled();
			lastIO!.cb([{ isIntersecting: true }]);
			await settle();
			expect(h.markRead).toHaveBeenCalledWith(3, 4);
			expect(h.resync).toHaveBeenCalledTimes(1);
		});

		it('keeps the divider after the read marker advances', async () => {
			const { container } = render(ThreadPage);
			await settle();
			lastIO!.cb([{ isIntersecting: true }]);
			await settle();
			expect(container.querySelector('#unread-divider')!.textContent).toContain('2 new');
		});
	});

	it('Load earlier appears when older rows exist and a failure keeps the window with a retry', async () => {
		page.params = { n: '3' };
		h.getConversation.mockResolvedValue({ ...conv(3), last_seq: 60, read_seq: 60, unread: 0 });
		h.listMessages.mockResolvedValueOnce(pageOf([message(59), message(60)], { read_seq: 60, last_seq: 60 }));
		const { container, getByText } = render(ThreadPage);
		await settle();
		h.listMessages.mockRejectedValueOnce(new Error('500'));
		getByText('Load earlier').click();
		await settle();
		expect(container.querySelectorAll('article')).toHaveLength(2);
		expect(container.textContent).toContain("Couldn't load earlier messages");
		h.listMessages.mockResolvedValueOnce(pageOf([message(58)], { read_seq: 60, last_seq: 60 }));
		getByText('Load earlier').click();
		await settle();
		expect(container.querySelectorAll('article')).toHaveLength(3);
		expect(container.textContent).not.toContain("Couldn't load earlier");
	});

	it('a failed refresh keeps the rows and shows Try again', async () => {
		page.params = { n: '3' };
		h.getConversation.mockResolvedValue({ ...conv(3), last_seq: 1, read_seq: 1, unread: 0 });
		h.listMessages.mockResolvedValueOnce(pageOf([message(1)], { read_seq: 1 }));
		const { container, getByText } = render(ThreadPage);
		await settle();
		h.listMessages.mockRejectedValueOnce(new Error('500'));
		live.version++;
		await settle();
		expect(container.textContent).toContain("Couldn't refresh this conversation");
		expect(container.querySelectorAll('article')).toHaveLength(1);
		h.listMessages.mockResolvedValue(pageOf([message(1)], { read_seq: 1 }));
		getByText('Try again').click();
		await settle();
		expect(container.textContent).not.toContain("Couldn't refresh");
	});

	it('a 404 offers no Try again', async () => {
		page.params = { n: '99' };
		h.getConversation.mockRejectedValue(new NotFound('nope'));
		const { container } = render(ThreadPage);
		await settle();
		expect(container.textContent).toContain('Conversation not found');
		expect([...container.querySelectorAll('button')].some((b) => b.textContent === 'Try again')).toBe(false);
	});

	it.each([
		[0, 'Live · armed', ''],
		[1, 'Active 40s ago · armed', ' · session active 40s ago'],
		[2, '2 sessions active · latest 40s ago', ' · 2 sessions active · latest 40s ago']
	] as const)('shows header and receipt activity for %i active sessions', async (count, label, suffix) => {
		h.coarse = true;
		vi.useFakeTimers();
		vi.setSystemTime(new Date('2026-10-26T12:00:40Z'));
		page.params = { n: '3' };
		const at = '2026-10-26T12:00:00Z';
		const earlier = '2026-10-26T11:59:30Z';
		const session = { agent: 'agent-3', state: 'busy', armed: true, connected_at: earlier };
		const activity = { state: 'busy', at, window_seconds: 300 };
		const sessions = [{ ...session, id: 's', activity: count ? activity : undefined }];
		if (count === 2) sessions.push({ ...session, id: 's2', activity: { ...activity, at: earlier } });
		h.sessions.mockResolvedValue({ sessions, count: sessions.length });
		const own = { mine: true, author_is_human: true, author_agent_key: '', received: { at, sessions: 1 } };
		h.listMessages.mockResolvedValue(pageOf([message(1, own), message(2, own)], { read_seq: 2 }));
		const { container } = render(ThreadPage);
		await settle();
		expect(container.querySelector('header .presence-label')!.textContent).toBe(label);
		expect(container.querySelectorAll('.receipt')).toHaveLength(1);
		const receipt = container.querySelector('.receipt')!;
		expect(receipt.textContent).toContain('Received by @agent-3 session');
		const base = receipt.querySelector('time')!.textContent;
		expect(receipt.textContent).toBe(base + suffix);
		if (count) {
			await vi.advanceTimersByTimeAsync(10_000);
			await settle();
			expect(receipt.textContent).toBe(base + suffix.replace('40s', '50s'));
		}
	});

	it('a busy session that is not armed reads "Connected · not accepting"', async () => {
		page.params = { n: '3' };
		h.sessions.mockResolvedValue({
			sessions: [{ id: 's', agent: 'agent-3', state: 'busy', armed: false, connected_at: '' }],
			count: 1
		});
		const { container } = render(ThreadPage);
		await settle();
		expect(container.querySelector('header .presence-label')!.textContent).toBe('Connected · not accepting');
	});
});

describe('/messages/[n] thread write path (TASK-4044 PR 3b)', () => {
	async function openThread() {
		page.params = { n: '3' };
		h.listMessages.mockResolvedValue(pageOf([message(1), message(2)], { read_seq: 2 }));
		const r = render(ThreadPage);
		await settle();
		return r;
	}
	const box = (c: HTMLElement) => c.querySelector('textarea')!;
	const sendBtn = (c: HTMLElement) => c.querySelector<HTMLButtonElement>('button.send')!;

	it('a typed message is a Sending bubble and then the confirmed row', async () => {
		const { container } = await openThread();
		let answer!: (v: unknown) => void;
		h.sendMessage.mockReturnValue(new Promise((r) => (answer = r)));
		box(container).value = 'hello there';
		box(container).dispatchEvent(new Event('input', { bubbles: true }));
		await settle();
		sendBtn(container).click();
		await settle();
		expect(container.querySelector('article.pending')!.textContent).toContain('hello there');
		expect(container.querySelector('article.pending')!.textContent).toContain('Sending…');
		expect(h.sendMessage).toHaveBeenCalledWith(3, { body: 'hello there', op_key: expect.any(String) });
		answer({
			message: message(3, { mine: true, author_agent_key: '', author_is_human: true, source: 'web', body: 'hello there' }),
			replayed: false,
			refs: [],
			refs_truncated: false
		});
		await settle();
		expect(container.querySelector('article.pending')).toBeNull();
		expect([...container.querySelectorAll('article')].map((a) => a.getAttribute('data-seq'))).toEqual(['1', '2', '3']);
	});

	it('Show newer messages is disabled and busy while a send is in flight, and works once it settles', async () => {
		page.params = { n: '3' };
		h.getConversation.mockResolvedValue({ ...conv(3), last_seq: 400, read_seq: 0, unread: 400 });
		h.listMessages.mockImplementation(async (_n: number, q: { after_seq?: number }) =>
			q.after_seq === 0
				? pageOf([message(199), message(200)], { read_seq: 0, has_more: true, last_seq: 400 })
				: pageOf([message(201)], { read_seq: 0, last_seq: 400 })
		);
		const { container } = render(ThreadPage);
		await settle();
		const newer = () => container.querySelector<HTMLButtonElement>('button.newer')!;
		expect(newer().disabled).toBe(false);
		expect(newer().hasAttribute('aria-busy')).toBe(false);
		let answer!: (v: unknown) => void;
		h.sendMessage.mockReturnValue(new Promise((r) => (answer = r)));
		box(container).value = 'hi';
		box(container).dispatchEvent(new Event('input', { bubbles: true }));
		await settle();
		sendBtn(container).click();
		await settle();
		expect(container.querySelector('article.pending')).not.toBeNull();
		expect(newer().disabled).toBe(true);
		expect(newer().getAttribute('aria-busy')).toBe('true');
		const before = h.listMessages.mock.calls.length;
		newer().click();
		await settle();
		expect(h.listMessages.mock.calls.length).toBe(before);
		// The send fails: it settles, and the control works again.
		answer(Promise.reject(new Error('500')));
		await settle();
		expect(newer().disabled).toBe(false);
		expect(newer().hasAttribute('aria-busy')).toBe(false);
		newer().click();
		await settle();
		expect(h.listMessages.mock.calls.length).toBeGreaterThan(before);
	});

	// B15: red if the confirmed row is discarded while a gap is open. The page
	// shows the sender's row and none of the old window beside it.
	it('an own send beyond a gap shows the sent row, with no gap row shown as contiguous', async () => {
		page.params = { n: '3' };
		h.getConversation.mockResolvedValue({ ...conv(3), last_seq: 400, read_seq: 0, unread: 400 });
		h.listMessages.mockImplementation(async (_n: number, q: { after_seq?: number; limit?: number }) =>
			q.after_seq === 0
				? pageOf([message(199), message(200)], { read_seq: 0, has_more: true, last_seq: 400 })
				: pageOf([message(400), message(401, { mine: true, body: 'hello' })], { read_seq: 0 })
		);
		const { container } = render(ThreadPage);
		await settle();
		expect(container.textContent).toContain('Show newer messages');
		h.sendMessage.mockResolvedValue({
			message: message(401, { mine: true, author_agent_key: '', author_is_human: true, source: 'web', body: 'hello' }),
			replayed: false,
			refs: [],
			refs_truncated: false
		});
		box(container).value = 'hello';
		box(container).dispatchEvent(new Event('input', { bubbles: true }));
		await settle();
		sendBtn(container).click();
		await settle();
		const seqs = [...container.querySelectorAll('article')].map((a) => a.getAttribute('data-seq'));
		expect(seqs).toContain('401');
		expect(seqs).not.toContain('200');
		expect(container.textContent).not.toContain('Show newer messages');
	});

	it('Reply from the menu quotes the row and sends its seq, then clears the bar', async () => {
		const { container } = await openThread();
		const row = container.querySelector('article[data-seq="2"]')!;
		row.dispatchEvent(new PointerEvent('pointerenter', { bubbles: true, pointerType: 'mouse' }));
		await settle();
		[...row.querySelectorAll('button')].find((b) => b.textContent === 'Reply')!.click();
		await settle();
		expect(container.querySelector('.reply')!.textContent).toContain('body 2');
		// Red if Reply leaves focus on the body: the reader types next.
		expect(document.activeElement).toBe(box(container));
		h.sendMessage.mockResolvedValue({
			message: message(3, { mine: true, body: 'answer' }),
			replayed: false,
			refs: [],
			refs_truncated: false
		});
		box(container).value = 'answer';
		box(container).dispatchEvent(new Event('input', { bubbles: true }));
		await settle();
		sendBtn(container).click();
		await settle();
		expect(h.sendMessage.mock.calls[0][1]).toMatchObject({ body: 'answer', reply_to_seq: 2 });
		expect(container.querySelector('.reply')).toBeNull();
	});

	it('Delete tombstones the row, and a failure toasts and keeps it', async () => {
		const { container } = await openThread();
		const del = async (seq: number) => {
			const row = container.querySelector(`article[data-seq="${seq}"]`)!;
			([...row.querySelectorAll('button')].find((b) => /More/.test(b.getAttribute('aria-label') ?? b.textContent ?? '')) as HTMLElement).click();
			await settle();
			([...document.querySelectorAll('[role="menuitem"]')].find((b) => b.textContent?.trim() === 'Delete') as HTMLElement).click();
			await settle();
		};
		h.deleteMessage.mockRejectedValueOnce(new Error('500'));
		await del(1);
		expect(container.querySelector('article[data-seq="1"]')!.textContent).toContain('body 1');
		h.deleteMessage.mockResolvedValueOnce({ message: message(1, { deleted: true, body: '' }), deleted: true });
		await del(1);
		expect(h.deleteMessage).toHaveBeenLastCalledWith(3, 1);
		expect(container.querySelector('article[data-seq="1"]')!.textContent).toContain('Message deleted');
	});

	// Red with replyTo cleared before the delete resolves.
	it('deleting the reply target clears the reply bar only when the delete succeeds', async () => {
		const { container } = await openThread();
		const menu = async (seq: number, label: string) => {
			const row = container.querySelector(`article[data-seq="${seq}"]`)!;
			([...row.querySelectorAll('button')].find((b) => /More/.test(b.getAttribute('aria-label') ?? b.textContent ?? '')) as HTMLElement).click();
			await settle();
			([...document.querySelectorAll('[role="menuitem"]')].find((b) => b.textContent?.trim() === label) as HTMLElement).click();
			await settle();
		};
		await menu(2, 'Reply');
		expect(container.querySelector('.reply')).not.toBeNull();
		h.deleteMessage.mockRejectedValueOnce(new Error('500'));
		await menu(2, 'Delete');
		expect(container.querySelector('.reply'), 'the delete failed: the reply bar stays').not.toBeNull();
		h.deleteMessage.mockResolvedValueOnce({ message: message(2, { deleted: true, body: '' }), deleted: true });
		await menu(2, 'Delete');
		expect(container.querySelector('.reply'), 'the delete succeeded: the bar goes').toBeNull();
	});

	// Red with focus left to fall to body when Retry/Discard unmount.
	it.each(['Retry', 'Discard'])('%s on a failed bubble puts focus in the composer', async (label) => {
		const { container } = await openThread();
		h.sendMessage.mockRejectedValueOnce(new Error('network'));
		box(container).value = 'will fail';
		box(container).dispatchEvent(new Event('input', { bubbles: true }));
		await settle();
		sendBtn(container).click();
		await settle();
		const btn = [...container.querySelectorAll('article.pending button')].find((b) => b.textContent === label) as HTMLButtonElement;
		h.sendMessage.mockReturnValue(new Promise(() => {}));
		btn.focus();
		btn.click();
		await settle();
		expect(document.activeElement).toBe(box(container));
	});

	// Red with the page dropping Retry's outcome. A refused Retry discards the bubble,
	// so without the restore its text was gone with no notice.
	it('a Retry refused because the quoted message was deleted puts the text back with its notice', async () => {
		const { container } = await openThread();
		h.sendMessage.mockRejectedValueOnce(new Error('network'));
		box(container).value = 'kept on refusal';
		box(container).dispatchEvent(new Event('input', { bubbles: true }));
		await settle();
		sendBtn(container).click();
		await settle();
		expect(box(container).value).toBe('');
		h.sendMessage.mockRejectedValueOnce(new ReplyDeleted('409'));
		([...container.querySelectorAll('article.pending button')].find((b) => b.textContent === 'Retry') as HTMLButtonElement).click();
		await settle();
		expect(container.querySelector('article.pending'), 'the refused bubble is discarded').toBeNull();
		expect(box(container).value).toBe('kept on refusal');
		expect(container.textContent).toContain(NOTICE.reply_deleted);
	});
});
