import { describe, it, expect, vi, afterEach, beforeEach } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import type { ItemEvent } from '#lib/services/sse.svelte.ts';
import type { ItemVerification, ItemVerificationsResponse } from '#lib/types/index.ts';

// AcceptanceVerdictFeed (TASK-5074): the renderless source of the verdict
// chips. It reads verifications only for a body with an Acceptance criteria
// heading (AC-5), re-reads on this item's item_updated (AC-6) and on an SSE
// resync, debounced, and a failed read leaves no chips and raises nothing.

const h = vi.hoisted(() => {
	let epoch = 0;
	return {
		verifications: null as unknown as ReturnType<typeof vi.fn>,
		itemListeners: new Set<(e: ItemEvent) => void>(),
		syncListeners: new Set<() => void>(),
		auth: {
			identityFence() {
				const captured = epoch;
				return () => epoch === captured;
			},
			changeIdentity() {
				epoch++;
			},
			get identityEpoch() {
				return epoch;
			}
		}
	};
});
vi.mock('#lib/api/client.ts', () => {
	h.verifications = vi.fn();
	return { api: { items: { verifications: h.verifications } } };
});
vi.mock('#lib/stores/auth.svelte.ts', () => ({ authStore: h.auth }));
vi.mock('#lib/services/sse.svelte.ts', () => ({
	sseService: {
		onItemEvent(cb: (e: ItemEvent) => void) {
			h.itemListeners.add(cb);
			return () => h.itemListeners.delete(cb);
		},
		onSyncRequired(cb: () => void) {
			h.syncListeners.add(cb);
			return () => h.syncListeners.delete(cb);
		}
	}
}));

import AcceptanceVerdictFeed from './AcceptanceVerdictFeed.svelte';

const AC_BODY = '## Acceptance criteria\n\n- AC-1: works';

function row(criterion: string, verdict = 'pass'): ItemVerification {
	return {
		id: `v-${criterion}-${verdict}`, item_id: 'A', criterion, criterion_hash: 'h', spec_seq: 1, verdict,
		run_id: 'r', created_at: '2026-12-01T00:00:00Z', state: 'current'
	};
}

function response(rows: ItemVerification[]): ItemVerificationsResponse {
	return { ref: 'TASK-1', criteria: ['AC-1'], verifications: rows };
}

function event(type: string, itemId: string): ItemEvent {
	return { type, item_id: itemId, workspace_id: 'w', title: '', collection: 'tasks', actor: 'u', source: 'web', timestamp: 0 };
}

async function settle() {
	for (let i = 0; i < 4; i++) await Promise.resolve();
	flushSync();
}

let cmp: ReturnType<typeof mount> | null = null;
let props: { wsSlug: string; itemRef: string; itemId: string; content: string; verdicts: ItemVerification[] };

function mountFeed(content: string) {
	const p = $state({ wsSlug: 'ws', itemRef: 'A', itemId: 'A', content, verdicts: [] as ItemVerification[] });
	props = p;
	cmp = mount(AcceptanceVerdictFeed, { target: document.body, props });
	flushSync();
}

beforeEach(() => {
	vi.useFakeTimers();
	h.verifications.mockReset();
});
afterEach(() => {
	if (cmp) unmount(cmp);
	cmp = null;
	h.itemListeners.clear();
	h.syncListeners.clear();
	vi.useRealTimers();
	document.body.innerHTML = '';
});

describe('AcceptanceVerdictFeed', () => {
	it('AC-5: a body with no Acceptance criteria heading makes no request, even on item_updated', async () => {
		mountFeed('## Scope\n\n- AC-1: looks like one but is not in the section');
		await settle();
		expect(h.itemListeners.size).toBe(0);
		expect(h.syncListeners.size).toBe(0);
		for (const cb of h.itemListeners) cb(event('item_updated', 'A'));
		for (const cb of h.syncListeners) cb();
		await vi.advanceTimersByTimeAsync(1000);
		expect(h.verifications).not.toHaveBeenCalled();
		expect(props.verdicts).toEqual([]);
	});

	it('reads the rows for a body with the heading', async () => {
		h.verifications.mockResolvedValue(response([row('AC-1')]));
		mountFeed(AC_BODY);
		await settle();
		expect(h.verifications).toHaveBeenCalledWith('ws', 'A');
		expect(props.verdicts.map((r) => r.criterion)).toEqual(['AC-1']);
	});

	it('AC-6: this item_updated re-reads after a debounce; another item does not', async () => {
		h.verifications.mockResolvedValue(response([]));
		mountFeed(AC_BODY);
		await settle();
		expect(h.verifications).toHaveBeenCalledTimes(1);

		h.verifications.mockResolvedValue(response([row('AC-1', 'fail')]));
		for (const cb of h.itemListeners) cb(event('item_updated', 'OTHER'));
		for (const cb of h.itemListeners) cb(event('comment_created', 'A'));
		await vi.advanceTimersByTimeAsync(1000);
		expect(h.verifications).toHaveBeenCalledTimes(1);

		for (const cb of h.itemListeners) cb(event('item_updated', 'A'));
		for (const cb of h.itemListeners) cb(event('item_updated', 'A'));
		await vi.advanceTimersByTimeAsync(100);
		expect(h.verifications).toHaveBeenCalledTimes(1);
		await vi.advanceTimersByTimeAsync(400);
		await settle();
		expect(h.verifications).toHaveBeenCalledTimes(2);
		expect(props.verdicts.map((r) => r.verdict)).toEqual(['fail']);
	});

	it('an SSE resync re-reads', async () => {
		h.verifications.mockResolvedValue(response([]));
		mountFeed(AC_BODY);
		await settle();
		for (const cb of h.syncListeners) cb();
		await vi.advanceTimersByTimeAsync(500);
		await settle();
		expect(h.verifications).toHaveBeenCalledTimes(2);
	});

	it('a failed read leaves no chips and raises nothing', async () => {
		h.verifications.mockResolvedValueOnce(response([row('AC-1')]));
		mountFeed(AC_BODY);
		await settle();
		expect(props.verdicts).toHaveLength(1);
		const warn = vi.spyOn(console, 'warn').mockImplementation(() => {});
		h.verifications.mockRejectedValueOnce(new Error('boom'));
		for (const cb of h.itemListeners) cb(event('item_updated', 'A'));
		await vi.advanceTimersByTimeAsync(500);
		await settle();
		expect(props.verdicts).toEqual([]);
		warn.mockRestore();
	});

	it('a response that lands after an identity change does not paint', async () => {
		let resolve!: (r: ItemVerificationsResponse) => void;
		h.verifications.mockReturnValue(new Promise<ItemVerificationsResponse>((r) => (resolve = r)));
		mountFeed(AC_BODY);
		await settle();
		h.auth.changeIdentity();
		resolve(response([row('AC-1')]));
		await settle();
		expect(props.verdicts).toEqual([]);
	});

	it('losing the heading clears the rows; switching item re-reads the new one', async () => {
		h.verifications.mockResolvedValue(response([row('AC-1')]));
		mountFeed(AC_BODY);
		await settle();
		expect(props.verdicts).toHaveLength(1);
		props.content = 'no heading now';
		flushSync();
		expect(props.verdicts).toEqual([]);
		props.content = AC_BODY;
		props.itemId = 'B';
		props.itemRef = 'B';
		flushSync();
		await settle();
		expect(h.verifications).toHaveBeenLastCalledWith('ws', 'B');
	});
});
