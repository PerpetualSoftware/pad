// One open chat thread (TASK-4044 PR 3a, rulings 4cf4d4b9 and 2de240d9): a
// per-mount store, not a singleton. It holds the window of messages the page
// shows and never decides what the server's unread count is.
//
// Open: GET the conversation, then one page. With nothing unread that is the
// newest page; with unread it is the page AFTER read_seq (up to the server
// max of 200), so the "N new" divider is always inside the window. Seqs are
// contiguous per conversation (a tombstone keeps its row), so "older rows
// exist" is oldest_seq > 1 and "newer rows exist" is newest < last_seq.
//
// Realtime: the thread reloads from chatStore.version, which every hint,
// resync and focus shares through one coalesced unread fetch, so it never
// subscribes to hints and never reads a notice field (carry-forward 2.7).
//
// WINDOW OPS (TASK-4044 3b S1, rulings 3293b1c6 and 5c95ef40). Every op that
// fetches and then writes the window (a load, an own row's placement, a delete's
// tombstone) runs through ONE promise chain, fetch and apply in the same step,
// so none interleave. The published window is always contiguous: an own row past
// unfetched peer rows is reached by paging from the window's newest (#fill); if
// that fails or hits REFRESH_MAX_PAGES the row is DETACHED: `detached` holds it,
// `hasNewer` is true, the page shows it after "Show newer messages", and
// newestSeq, mark-read, the divider and loadNewer's cursor ignore it. Send and
// delete POSTs stay concurrent; only their apply is queued.
//
// REFRESH. Without a gap, step 1 fetches up to REFRESH_MAX_PAGES pages after
// the window's newest row. Step 2 checks the newest 200 rows for retractions.
// With hasNewer already true, refresh skips step 1. Step 2 pages forward from
// the window's oldest row through its newest, up to REFRESH_MAX_PAGES pages.
// Step 2 only merges rows inside the window. At most one refresh is queued.
// A refresh waits for sends to settle because list responses omit op_key and
// a committed row could appear beside its pending bubble.
// RESIDUAL. A retraction may only show on reopen if the row is older than the
// newest 200 without a gap or past the page limit with a gap. If a send times
// out after the server commits it, a refresh shows the row beside the failed
// bubble until Retry.
//
// REFS (TASK-4044 3c, ruling 687eb810). `refs` collects the verdicts every page and
// every send response carried, so the body renderer can link them. Refs past the
// server's 200 cap (refs_truncated) are not surfaced: they stay literal text,
// which fails safe. Verdicts merge in arrival order (a send's refs land outside
// the op chain), so a link stays until a later response re-judges its ref, up to
// a re-fetch of its page; /-/r re-checks access on every click (3c r1 H1/H2,
// ruling 83cb9a50).
//
// Identity: every answer is fenced by a seq and authStore.identityFence().
import { untrack } from 'svelte';
import { api, isNotFoundError, isReplyTargetDeletedError, isReplyTargetNotFoundError } from '#lib/api/client.ts';
import { isRequestTooLargeError, validateDraft, type SendBlock } from '#lib/chat/compose.ts';
import { ChatWindow, mergeBySeq, unreadDividerIndex, type WindowItem } from '#lib/chat/model.ts';
import { authStore } from '#lib/stores/auth.svelte.ts';
import { chatStore } from '#lib/stores/chat.svelte.ts';
import { refKey } from '#lib/chat/refs.ts';
import { getDraft, setDraft, savePending, removePending, listPending } from '#lib/chat/chatRecords.ts';
import {
	beginSend, deliverRefusal, endSend, isSending, notifyUnconfirmed, registerThreadView, type LateOutcome
} from '#lib/chat/composerRegistry.ts';
import { newOpKey } from '#lib/opKey.ts';
import type { ChatConversationSummary, ChatMessage, ChatMessagesResponse, ChatRef } from '#lib/types/index.ts';

/** Rows in the first page when nothing is unread, and in a load-earlier page. */
export const THREAD_PAGE = 50;
/** The server's page maximum (store/conversations.go maxConversationPage). */
export const THREAD_MAX_PAGE = 200;
/** Pages one refresh will follow from the newest end before it sets hasNewer. */
export const REFRESH_MAX_PAGES = 5;

type ListOpts = Parameters<typeof api.chat.listMessages>[1];

export type ThreadStatus = 'loading' | 'ready' | 'notFound' | 'failed';

/**
 * How a send ended. `sent`: confirmed. `failed`: the bubble stays for Retry.
 * `stale`: the thread moved on (reopened, disposed, another identity); nothing
 * is left to show. `not_started`: the thread was not ready, so nothing was sent
 * and nothing was shown (BUG-4312). The rest are definite refusals with no
 * bubble: the caller gets its text back.
 */
export type SendOutcome = 'sent' | 'failed' | 'stale' | 'not_started' | SendBlock | 'reply_deleted' | 'reply_missing';

export class ChatThread {
	conversation = $state<ChatConversationSummary | null>(null);
	/** The confirmed window, ascending by seq; REPLACED on change. */
	messages = $state.raw<ChatMessage[]>([]);
	/** The window as rendered: confirmed rows, then this reader's pending sends. */
	items = $state.raw<WindowItem[]>([]);
	/** Bumped when an own send is shown or confirmed; the page scrolls to the end. */
	ownSendTick = $state(0);
	/** read_seq as of open, frozen for the mount: the divider never moves. */
	openReadSeq = $state(0);
	status = $state<ThreadStatus>('loading');
	refreshFailed = $state(false);
	olderFailed = $state(false);
	newerFailed = $state(false);
	loadingOlder = $state(false);
	loadingNewer = $state(false);
	hasOlder = $state(false);
	hasNewer = $state(false);
	/** Own rows confirmed past the window's contiguous end, shown after the "Show newer" marker. */
	detached = $state.raw<ChatMessage[]>([]);
	/** Set by the page from its bottom sentinel. */
	atBottom = $state(false);
	/**
	 * False while the view is hidden or covered (a drawer under another overlay):
	 * what the reader cannot see is not read. Set by the view; a closed surface
	 * has no thread at all.
	 */
	active = $state(true);
	/**
	 * The ref verdicts this reader has been shown, by refKey (workspace, REF).
	 * Verdicts are per reader, so #reset clears them (TASK-4044 3c M32).
	 */
	refs = $state.raw<ReadonlyMap<string, ChatRef>>(new Map());

	#win = new ChatWindow();
	#n: number | null = null;
	#seq = 0;
	#lastSeq = 0;
	#readSeq = 0;
	/** The window-op chain (see WINDOW OPS above). */
	#ops: Promise<void> = Promise.resolve();
	#refreshQueued: Promise<void> | null = null;
	#refreshDeferred = false;
	#marking = false;
	#stopRoot: () => void;
	#stopIdentity: () => void;
	#stopView: () => void = () => {};

	constructor() {
		let first = true;
		this.#stopRoot = $effect.root(() => {
			$effect(() => {
				void chatStore.version;
				if (first) {
					first = false;
					return;
				}
				untrack(() => void this.refresh());
			});
		});
		this.#stopIdentity = authStore.onIdentityChange(() => {
			this.#seq++;
			this.#reset();
		});
	}

	/** The newest confirmed seq in the window, 0 when empty. */
	get newestSeq(): number {
		return this.messages.length ? this.messages[this.messages.length - 1].seq : 0;
	}

	/** Rows the "N new" divider counts: the unreadDividerIndex predicate. */
	get unreadCount(): number {
		return this.messages.filter((m) => m.seq > this.openReadSeq && !m.mine && !m.deleted).length;
	}

	get dividerIndex(): number {
		return unreadDividerIndex(this.messages, this.openReadSeq);
	}

	// Also closes the thread: with no #n and status 'loading', a version bump after
	// an identity change fetches nothing until the page opens it again (TASK-4044
	// r1 H1, ruling on triage ba47338c). open() sets both straight after.
	#reset() {
		this.#stopView();
		this.#stopView = () => {};
		this.#n = null;
		this.status = 'loading';
		this.conversation = null;
		this.messages = [];
		this.items = [];
		this.#win = new ChatWindow();
		this.openReadSeq = 0;
		this.refreshFailed = this.olderFailed = this.newerFailed = false;
		this.loadingOlder = this.loadingNewer = false;
		this.hasOlder = this.hasNewer = false;
		this.atBottom = false;
		this.#lastSeq = 0;
		this.#readSeq = 0;
		this.detached = [];
		this.refs = new Map();
		this.#ops = Promise.resolve();
		this.#refreshQueued = null;
		this.#refreshDeferred = false;
		this.#marking = false;
	}

	// `beyond` is the server's last_seq when the answer left rows beyond the
	// window, or null when it reached the end: the window's own newest then stands
	// for last_seq. last_seq is read apart from the page rows, so a message landing
	// between the two would otherwise read as a gap and make the next refresh skip
	// its append.
	#publish(beyond: number | null) {
		this.messages = this.#win.messages;
		this.items = this.#win.items();
		if (this.detached.length) this.detached = this.detached.filter((m) => m.seq > this.newestSeq);
		this.#lastSeq = Math.max(beyond ?? this.newestSeq, this.detached.at(-1)?.seq ?? 0);
		const oldest = this.messages.length ? this.messages[0].seq : 0;
		this.hasOlder = oldest > 1;
		this.hasNewer = this.newestSeq < this.#lastSeq;
	}

	/** A guard for one async step: false once the thread was reopened, disposed or re-fenced. */
	#guard(): () => boolean {
		const mine = this.#seq;
		const same = authStore.identityFence();
		return () => mine === this.#seq && same();
	}

	/**
	 * Every list read goes through here. The page's refs are absorbed only while
	 * `current` holds, so a page that resolves after a reopen, a dispose or an
	 * identity change leaves no verdict behind (TASK-4044 3c, M32 and M33).
	 */
	async #list(n: number, opts: ListOpts, current: () => boolean): Promise<ChatMessagesResponse> {
		const page = await api.chat.listMessages(n, opts);
		if (current()) this.#absorbRefs(page.refs);
		return page;
	}

	/**
	 * Merge a response's refs (Q-h, ruling 687eb810). A `visible` or `restricted`
	 * entry is a verdict and REPLACES the held one, so a later page can upgrade or
	 * downgrade a link. `unresolved` is the server not looking (its 50-lookup
	 * cap), not a verdict: it only fills an empty key.
	 */
	#absorbRefs(incoming: ChatRef[] | undefined) {
		if (!incoming?.length) return;
		let next: Map<string, ChatRef> | null = null;
		for (const r of incoming) {
			const key = refKey(r.workspace, r.ref);
			const held = (next ?? this.refs).get(key);
			if (r.state === 'unresolved' && held) continue;
			(next ??= new Map(this.refs)).set(key, r);
		}
		if (next) this.refs = next;
	}

	async open(n: number | null): Promise<void> {
		this.#seq++;
		this.#reset();
		this.#n = n;
		if (n === null) {
			this.status = 'notFound';
			return;
		}
		const userId = authStore.userId;
		if (userId) this.#stopView = registerThreadView(userId, n, (opKey) => this.#surfaceUnconfirmed(n, opKey));
		this.status = 'loading';
		const current = this.#guard();
		await this.#enqueue(current, async () => {
			try {
				const conv = await api.chat.getConversation(n);
				if (!current()) return;
				this.conversation = conv;
				const page =
					conv.unread > 0
						? await this.#list(n, { after_seq: conv.read_seq, limit: THREAD_MAX_PAGE }, current)
						: await this.#list(n, { limit: THREAD_PAGE }, current);
				if (!current()) return;
				// The marker that chose this window. The page's own read_seq is a later read:
				// another tab or device may have marked the conversation read in between,
				// and the divider would be lost (BUG-5276).
				this.openReadSeq = conv.read_seq;
				this.#readSeq = page.read_seq;
				this.#win.merge(page.messages);
				this.#win.pending = listPending(authStore.userId, n)
					.filter((record) => !isSending(record.op_key)) // its POST is still running, in another view
					.map((record) => ({
						op_key: record.op_key, body: record.body, status: 'unconfirmed',
						...(record.reply_seq !== null ? { reply_to_seq: record.reply_seq } : {})
					}));
				this.#publish(conv.unread > 0 && page.has_more ? page.last_seq : null);
				this.status = 'ready';
			} catch (err) {
				if (current()) this.status = isNotFoundError(err) ? 'notFound' : 'failed';
			}
		});
	}

	/**
	 * A send that was in flight when this thread opened has ended with no answer.
	 * open() left its stored attempt out while it ran; show it as unconfirmed now.
	 * (Still loading: open() lists it itself, the in-flight mark being gone.)
	 */
	#surfaceUnconfirmed(n: number, opKey: string) {
		if (this.#n !== n || this.status !== 'ready') return;
		if (this.#win.pending.some((p) => p.op_key === opKey)) return;
		const record = listPending(authStore.userId, n).find((r) => r.op_key === opKey);
		if (!record) return;
		this.#win.pending = [
			...this.#win.pending,
			{
				op_key: record.op_key, body: record.body, status: 'unconfirmed',
				...(record.reply_seq !== null ? { reply_to_seq: record.reply_seq } : {})
			}
		];
		this.#publishAfterWrite();
	}

	#enqueue(current: () => boolean, run: () => Promise<void>): Promise<void> {
		this.#ops = this.#ops.then(() => (current() ? run() : undefined)).catch(() => {});
		return this.#ops;
	}

	/** Fetch the page before the window's oldest row. A failure keeps the window. */
	async loadOlder(): Promise<void> {
		const n = this.#n;
		if (n === null || this.status !== 'ready' || this.loadingOlder || !this.hasOlder) return;
		const current = this.#guard();
		this.loadingOlder = true;
		this.olderFailed = false;
		await this.#enqueue(current, async () => {
			try {
				const page = await this.#list(n, { before_seq: this.messages[0].seq, limit: THREAD_PAGE }, current);
				if (!current()) return;
				this.#win.merge(page.messages);
				this.#publish(this.#lastSeq);
			} catch {
				if (current()) this.olderFailed = true;
			} finally {
				if (current()) this.loadingOlder = false;
			}
		});
	}

	/** Fetch one page after the window's newest row. */
	async loadNewer(): Promise<void> {
		const n = this.#n;
		if (n === null || this.status !== 'ready' || this.loadingNewer || !this.hasNewer) return;
		const current = this.#guard();
		this.loadingNewer = true;
		this.newerFailed = false;
		await this.#enqueue(current, async () => {
			try {
				if (!this.hasNewer || this.#win.hasInFlight()) return;
				const page = await this.#list(n, { after_seq: this.newestSeq, limit: THREAD_MAX_PAGE }, current);
				// A send in flight: its committed row may be in this page beside its bubble.
				if (!current() || this.#win.hasInFlight()) return;
				this.#win.merge(page.messages);
				this.#publish(page.has_more ? page.last_seq : null);
			} catch {
				if (current()) this.newerFailed = true;
			} finally {
				if (current()) this.loadingNewer = false;
			}
		});
	}

	/** Bring new rows and tombstones into the window (see the REFRESH note on top). */
	async refresh(): Promise<void> {
		const n = this.#n;
		if (n === null || this.#held()) return;
		if (this.#refreshQueued) return this.#refreshQueued;
		const current = this.#guard();
		return (this.#refreshQueued = this.#enqueue(current, () => this.#refresh(n, current)));
	}

	#held(): boolean {
		if (!this.#win.hasInFlight()) return false;
		this.#refreshDeferred = true;
		return true;
	}

	async #refresh(n: number, current: () => boolean): Promise<void> {
		this.#refreshQueued = null;
		if (this.status !== 'ready' || this.#held()) return;
		this.refreshFailed = false;
		try {
			const gap = this.hasNewer;
			if (!gap) {
				let cursor = this.newestSeq;
				for (let pages = 0; pages < REFRESH_MAX_PAGES; pages++) {
					const page = await this.#list(n, { after_seq: cursor, limit: THREAD_MAX_PAGE }, current);
					if (!current() || this.#held()) return;
					this.#win.merge(page.messages);
					this.#publish(page.has_more ? page.last_seq : null);
					if (!page.has_more || page.messages.length === 0) break;
					cursor = page.newest_seq;
				}
			}
			if (this.messages.length > 0) {
				const lo = this.messages[0].seq;
				const hi = this.newestSeq;
				let cursor = lo - 1;
				for (let pages = 0; pages < REFRESH_MAX_PAGES; pages++) {
					const page = gap
						? await this.#list(n, { after_seq: cursor, limit: THREAD_MAX_PAGE }, current)
						: await this.#list(n, { limit: THREAD_MAX_PAGE }, current);
					if (!current() || this.#held()) return;
					this.#win.merge(page.messages.filter((m) => m.seq >= lo && m.seq <= hi));
					this.#publish(this.#lastSeq);
					if (!gap || page.messages.length === 0 || page.newest_seq >= hi || !page.has_more) break;
					cursor = page.newest_seq;
				}
			}
			this.tryMarkRead();
		} catch {
			if (current()) this.refreshFailed = true;
		}
	}

	/** After a send settles: run the refresh that was deferred while it was in flight. */
	#settled() {
		if (this.#refreshDeferred && !this.#win.hasInFlight()) {
			this.#refreshDeferred = false;
			void this.refresh();
		}
	}

	/** Publish after a pending change; the window beyond stays beyond. */
	#publishAfterWrite() {
		this.#publish(this.hasNewer ? this.#lastSeq : null);
	}

	/**
	 * Send `body`. The bubble is shown at once; the outcome says what the caller
	 * should do (see SendOutcome). Nothing is sent for a draft the server would
	 * refuse (validateDraft), and a 400 for an over-size request or a 409/422 for
	 * a reply target maps to our own outcome, with no bubble left behind.
	 */
	async send(body: string, replyToSeq?: number): Promise<SendOutcome> {
		const n = this.#n;
		if (n === null || this.status !== 'ready') return 'not_started';
		const opKey = newOpKey();
		const block = validateDraft(body, replyToSeq, opKey);
		if (block) return block;
		savePending(authStore.userId, n, opKey, body, replyToSeq);
		this.#win.addPending(opKey, body, replyToSeq);
		this.#publishAfterWrite();
		this.ownSendTick++;
		return this.#post(n, opKey, body, replyToSeq);
	}

	/** Send a failed bubble again with the SAME op_key. */
	async retry(opKey: string): Promise<SendOutcome> {
		const n = this.#n;
		if (n === null || this.status !== 'ready') return 'stale';
		const p = this.#win.retryPending(opKey);
		if (!p) return 'stale';
		this.#publishAfterWrite();
		return this.#post(n, opKey, p.body, p.reply_to_seq);
	}

	/** Give up on a failed send. */
	discard(opKey: string): void {
		if (this.#n !== null) removePending(authStore.userId, this.#n, opKey);
		this.#win.discardPending(opKey);
		this.#publishAfterWrite();
		this.#settled();
	}

	/**
	 * A replay already in the window resolves in place so the reader keeps their
	 * position. Prefer a held row because it may already be a tombstone.
	 * If placement needs a fetch, detach while another send is in flight to avoid
	 * showing its row beside its bubble. Otherwise move to the newest page when
	 * hasNewer is true or fill the missing rows before the answer.
	 */
	async #applyOwn(n: number, opKey: string, answer: ChatMessage, current: () => boolean): Promise<void> {
		const win = this.#win;
		const inWindow = win.messages.find((m) => m.seq === answer.seq);
		const sent = inWindow ?? this.detached.find((m) => m.seq === answer.seq) ?? answer;
		const others = () => win.pending.some((p) => p.status === 'sending' && p.op_key !== opKey);
		let at: 'resolve' | 'moved' | 'detach' = 'resolve';
		if (!inWindow && (this.hasNewer || sent.seq > this.newestSeq + 1)) {
			at = 'detach';
			if (!others() && this.hasNewer) {
				let rows: ChatMessage[] | null = null;
				try {
					rows = (await this.#list(n, { limit: THREAD_PAGE }, current)).messages;
				} catch {} // a failed fetch keeps the window; the row detaches (ruling ec6bbe31)
				if (!current()) return;
				if (rows && !others()) {
					win.messages = mergeBySeq([], rows.length && sent.seq < rows[0].seq ? rows : [sent, ...rows]);
					at = 'moved';
				}
			} else if (!others() && !this.hasNewer && (await this.#fill(n, sent.seq, current, others))) {
				at = 'resolve';
			}
		}
		if (!current()) return;
		if (at === 'resolve' && !(win.messages.length && sent.seq < win.messages[0].seq)) win.resolvePending(opKey, sent); // below the window is history (R1)
		else win.discardPending(opKey);
		if (at === 'detach') this.detached = [...this.detached.filter((m) => m.seq !== sent.seq), sent].sort((a, b) => a.seq - b.seq);
		if (at === 'moved') this.#publish(null); else this.#publishAfterWrite(); // a detach keeps the window beyond (r6 A-L1)
	}

	/** Page after_seq from the newest up to the row before `upTo` (bounded), publishing each page. */
	async #fill(n: number, upTo: number, current: () => boolean, others: () => boolean): Promise<boolean> {
		try {
			for (let pages = 0; pages < REFRESH_MAX_PAGES && this.newestSeq < upTo - 1; pages++) {
				const page = await this.#list(n, { after_seq: this.newestSeq, limit: THREAD_MAX_PAGE }, current);
				if (!current() || page.messages.length === 0 || others()) return false; // a send began: its row could ride this page
				this.#win.merge(page.messages.filter((m) => m.seq < upTo));
				this.#publish(null);
			}
		} catch {
			return false;
		}
		return this.newestSeq >= upTo - 1;
	}

	async #post(n: number, opKey: string, body: string, replyToSeq?: number): Promise<SendOutcome> {
		beginSend(opKey);
		const userId = authStore.userId;
		const ended = { unanswered: false };
		try {
			return await this.#postOnce(n, opKey, body, replyToSeq, ended);
		} finally {
			endSend(opKey);
			// After the mark is gone, so a thread still loading lists the attempt itself.
			if (ended.unanswered && userId) notifyUnconfirmed(userId, n, opKey);
		}
	}

	async #postOnce(n: number, opKey: string, body: string, replyToSeq: number | undefined, ended: { unanswered: boolean }): Promise<SendOutcome> {
		const current = this.#guard();
		const win = this.#win;
		const userId = authStore.userId;
		const sameIdentity = authStore.identityFence();
		const refused = (outcome: SendOutcome): SendOutcome => {
			if (!sameIdentity()) return 'stale';
			removePending(userId, n, opKey);
			// The sending composer can only take the text back while this thread still shows
			// the conversation. Otherwise (closed, reopened, left, or the conversation was
			// found missing, which unmounts the composer) it goes to the composer on screen
			// now, or to the draft.
			if (!current() || this.status !== 'ready') {
				const reply = outcome === 'too_large' ? (replyToSeq ?? null) : null;
				if (outcome !== 'not_started' && deliverRefusal(userId, n, body, outcome as LateOutcome, reply)) return 'stale';
				const draft = getDraft(userId, n);
				setDraft(userId, n, draft?.text ? `${body}\n${draft.text}` : body, draft ? draft.replySeq : reply);
				return 'stale';
			}
			win.discardPending(opKey);
			this.#publishAfterWrite();
			this.#settled();
			return outcome;
		};
		try {
			const res = await api.chat.sendMessage(n, {
				body,
				op_key: opKey,
				...(replyToSeq !== undefined ? { reply_to_seq: replyToSeq } : {})
			});
			if (!sameIdentity()) return 'stale';
			// A definite result settles storage even if the view or queued placement
			// has moved on. Only the visible window uses the stricter thread guard.
			removePending(userId, n, opKey);
			if (!current()) return 'stale';
			this.#absorbRefs(res.refs);
			await this.#enqueue(current, () => this.#applyOwn(n, opKey, res.message, current));
			if (!current()) return 'stale';
			this.ownSendTick++;
			this.#settled();
			return 'sent';
		} catch (err) {
			if (!sameIdentity()) return 'stale';
			if (isReplyTargetDeletedError(err)) return refused('reply_deleted');
			if (isReplyTargetNotFoundError(err)) return refused('reply_missing');
			if (isRequestTooLargeError(err)) return refused('too_large');
			if (!current()) {
				ended.unanswered = true; // the attempt stays stored; a thread open now has not shown it
				return 'stale';
			}
			win.failPending(opKey);
			this.#publishAfterWrite();
			this.#settled();
			return 'failed';
		}
	}

	/**
	 * Delete a message (V6, V7: idempotent, a repeat answers 200 with the same
	 * tombstone) and merge the tombstone in place only after server success.
	 */
	async remove(seq: number): Promise<{ ok: true } | { ok: false; message: string }> {
		const fallback = "Couldn't delete that message. Try again.";
		const n = this.#n;
		if (n === null || this.status !== 'ready') return { ok: false, message: fallback };
		const current = this.#guard();
		try {
			const res = await api.chat.deleteMessage(n, seq);
			if (!current()) return { ok: false, message: fallback };
			await this.#enqueue(current, async () => {
				// Only a row the window or the detached list holds: a re-anchor meanwhile may have moved it (r2 H3).
				if (this.#win.messages.some((m) => m.seq === seq)) this.#win.merge([res.message]);
				else this.detached = this.detached.map((m) => (m.seq === seq ? res.message : m));
				this.#publish(this.#lastSeq);
			});
			return current() ? { ok: true } : { ok: false, message: fallback };
		} catch (err) {
			if (current() && isNotFoundError(err)) this.status = 'notFound';
			return { ok: false, message: err instanceof Error && 'code' in err && err.message ? err.message : fallback };
		}
	}

	/**
	 * Tell the server what was DISPLAYED: the newest confirmed seq in the window,
	 * and only while the bottom sentinel is in view on a visible tab and the view is active. Never marks
	 * locally on a failure; the next refresh or visibility change retries.
	 */
	tryMarkRead(): void {
		const n = this.#n;
		if (n === null || this.status !== 'ready' || !this.atBottom || !this.active || this.#marking) return;
		if (typeof document !== 'undefined' && document.visibilityState !== 'visible') return;
		const seq = this.newestSeq;
		if (seq <= this.#readSeq) return;
		const current = this.#guard();
		this.#marking = true;
		let marked = false;
		api.chat
			.markRead(n, seq)
			.then(() => {
				if (!current()) return;
				marked = true;
				this.#readSeq = Math.max(this.#readSeq, seq);
				// POST /read publishes no notice, so the badge is stale until this.
				chatStore.resync();
			})
			.catch(() => {})
			.finally(() => {
				if (!current()) return;
				this.#marking = false;
				// Rows that landed while this was in flight. Only after a success, so a
				// failing mark cannot loop, and only when the window grew past `seq`
				// (TASK-4044 r2, ruling on the r2 triage).
				if (marked && this.newestSeq > seq) this.tryMarkRead();
			});
	}

	dispose(): void {
		this.#seq++;
		this.#stopView();
		this.#stopRoot();
		this.#stopIdentity();
	}
}
