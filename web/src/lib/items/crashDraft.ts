// A crash-safe recovery draft (TASK-3606). The unload prompt and the teardown
// flush never run when the tab dies outright (a mobile process kill, a browser
// crash), so while an open item holds edits the server may not have, its
// markdown is kept every couple of seconds in the kept-draft store
// (refusedRawDraft), under the user and item. The next open of that item offers
// it back through the existing offer and its expected_seq restore.
//
// Cleared only on positive confirmation: the SAME item reports nothing at risk
// any more (the barrier ack), and the kept text is still the one written here.
// Losing edit permission clears nothing either: the edits are then no longer
// tracked, not confirmed (BUG-5524). Switching items clears nothing; a draft
// whose edits did land reads as the stored body on the next open and is cleared
// there silently ('clear' arm).

import { keepRefusedRawDraft, clearRefusedRawDraft, readRefusedRawDraft, flagHeldDraftStale, clearHeldDraftIfConfirmed } from './refusedRawDraft';

/** How often the keeper looks while it is registered. */
export const CRASH_DRAFT_INTERVAL_MS = 2000;
/** Bodies above this are not kept (6x the largest measured; design note). */
export const CRASH_DRAFT_MAX_CHARS = 1_000_000;

// What each live keeper last kept (BUG-3863). The pane holds a
// kept draft it shows unless it is one of these: a live keeper's own draft
// stays where the keeper's stale rewrite and confirm-clear can reach it.
const tracked = new Map<symbol, { userId: string; itemId: string; markdown: string; live: () => boolean }>();

/** Whether a live keeper in this tab last kept exactly `markdown` for this user and item. */
export function keeperOwnsDraft(userId: string, itemId: string, markdown: string): boolean {
	for (const t of tracked.values()) {
		if (t.userId === userId && t.itemId === itemId && t.markdown === markdown && t.live()) return true;
	}
	return false;
}

export interface CrashDraftSource {
	/** The signed-in user the text belongs to; '' means do nothing. */
	userId: () => string;
	/** The item shown now, or null. */
	itemId: () => string | null;
	/** Whether that item holds edits the server may not have. */
	atRisk: () => boolean;
	/**
	 * Whether the item can be edited now; absent means it can. While it cannot,
	 * nothing at risk says only that no editor is connected, not that the edits
	 * were stored (BUG-5524).
	 */
	writable?: () => boolean;
	/** Its markdown and the seq/body it was edited from, or null if unavailable. */
	snapshot: () => { markdown: string; baseSeq: number; baseBody: string; baseStale?: boolean; patchOnly?: boolean } | null;
	/** Called on every tick before anything else (BUG-3850: the confirmed base). */
	observe?: () => void;
	/** True while a confirmed sign-out is discarding: keep nothing then. */
	discarding?: () => boolean;
	/**
	 * A value that changes when the editor is reloaded without the text it
	 * held. A draft kept before that stays stored, and the keeper forgets it:
	 * nothing at risk afterwards does not mean it was saved (BUG-5601).
	 */
	load?: () => unknown;
	/**
	 * A cheap value that changes whenever the text may have: the
	 * keeper serializes only when it differs from the last write's, so an
	 * unchanged large document is not re-serialized every tick.
	 */
	version?: () => unknown;
	/**
	 * Subscribe to "a local update is about to be sent" (BUG-3850).
	 * The server may hold it from then on, so the draft kept here is rewritten
	 * flagged stale at once: the next tick may never come, and on a reconnect's
	 * catch-up it would clear the draft rather than flag it.
	 */
	onSent?: (fn: () => void) => () => void;
}

/**
 * Start keeping crash drafts for `source`; the returned function stops it.
 * `schedule` is injectable for tests (defaults to setInterval).
 */
export function registerCrashDraftKeeper(
	source: CrashDraftSource,
	schedule: (fn: () => void, ms: number) => () => void = (fn, ms) => {
		const t = setInterval(fn, ms);
		return () => clearInterval(t);
	},
): () => void {
	type Last = { userId: string; itemId: string; markdown: string; load: unknown; version: unknown; base: string; baseSeq: number; baseBody: string; stale: boolean; patchOnly: boolean };
	let last: Last | null = null;
	const token = Symbol('crash-draft-keeper');
	// Stamped on every draft this keeper writes (BUG-3863 two-tab rule).
	const id = `k-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
	const setLast = (next: Last | null) => {
		last = next;
		if (next) tracked.set(token, { userId: next.userId, itemId: next.itemId, markdown: next.markdown, live: () => source.load?.() === next.load });
		else tracked.delete(token);
	};

	const tick = () => {
		const userId = source.userId();
		const itemId = source.itemId();
		source.observe?.();
		if (!userId || !itemId || source.discarding?.()) return;
		// Another item, or this one reloaded: the draft stays stored but is
		// forgotten here (BUG-5601, see `load`).
		const load = source.load?.();
		if (last && (last.itemId !== itemId || last.load !== load)) setLast(null);
		if (source.atRisk()) {
			const version = source.version?.();
			if (version !== undefined && last && last.userId === userId && last.itemId === itemId && last.version === version) return;
			const snap = source.snapshot();
			if (!snap || snap.markdown.length > CRASH_DRAFT_MAX_CHARS) return;
			// The base is part of what was kept: the same text over a base that
			// has since moved, or turned stale, is a different draft (BUG-3850:
			// a remote ' C' the user deleted again within one tick leaves the
			// markdown as it was and the base stale).
			const base = JSON.stringify([snap.baseSeq, snap.baseBody, snap.baseStale === true, snap.patchOnly === true]);
			if (last && last.userId === userId && last.itemId === itemId && last.markdown === snap.markdown && last.base === base) return;
			if (keepRefusedRawDraft(userId, itemId, snap.markdown, Date.now(), { seq: snap.baseSeq, body: snap.baseBody, stale: snap.baseStale, patchOnly: snap.patchOnly, keeper: id })) {
				setLast({ userId, itemId, markdown: snap.markdown, load, version, base, baseSeq: snap.baseSeq, baseBody: snap.baseBody, stale: snap.baseStale === true, patchOnly: snap.patchOnly === true });
			}
			return;
		}
		// Not writable: nothing confirmed the edits, so the draft stays stored.
		// It is forgotten here, so that a later tick, once the item is writable
		// again, does not clear it either (BUG-5524).
		if (source.writable && !source.writable()) {
			setLast(null);
			return;
		}
		// Nothing at risk on the SAME item this keeper wrote for: the edits are
		// confirmed, so the draft goes, unless something newer replaced it.
		if (last && last.userId === userId && last.itemId === itemId) {
			clearRefusedRawDraft(userId, itemId, last.markdown);
			// Another tab may hold a draft of ours; it goes only when it is
			// exactly what is now confirmed.
			const confirmed = source.snapshot()?.markdown;
			if (confirmed !== undefined) clearHeldDraftIfConfirmed(userId, itemId, id, confirmed);
			setLast(null);
		}
	};

	const unsubscribe = source.onSent?.(() => {
		if (!last || last.stale || last.userId !== source.userId() || last.itemId !== source.itemId()) return;
		// A held copy of a draft this keeper kept, whatever its text now (the
		// user may have typed on since another tab held it), is stale too.
		flagHeldDraftStale(last.userId, last.itemId, id);
		// Only the draft this keeper wrote: a newer keep by another
		// producer (keepAtRiskText) is left as it is; this one is done.
		if (readRefusedRawDraft(last.userId, last.itemId)?.markdown !== last.markdown) {
			setLast({ ...last, stale: true });
			return;
		}
		if (keepRefusedRawDraft(last.userId, last.itemId, last.markdown, Date.now(), { seq: last.baseSeq, body: last.baseBody, stale: true, patchOnly: last.patchOnly, keeper: id })) {
			setLast({ ...last, stale: true, base: JSON.stringify([last.baseSeq, last.baseBody, true, last.patchOnly]) });
		}
	});
	const stop = schedule(tick, CRASH_DRAFT_INTERVAL_MS);
	return () => {
		stop();
		unsubscribe?.();
		tracked.delete(token);
	};
}
