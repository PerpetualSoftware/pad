import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest';
import type { ItemEvent } from '#lib/services/sse.svelte.ts';

const sseMock = vi.hoisted(() => {
	let callback: ((event: ItemEvent) => void) | null = null;
	const unsubscribe = vi.fn(() => {
		callback = null;
	});
	const onItemEvent = vi.fn((cb: (event: ItemEvent) => void) => {
		callback = cb;
		return unsubscribe;
	});
	return {
		onItemEvent,
		unsubscribe,
		emit(event: ItemEvent) {
			callback?.(event);
		},
		hasSubscriber() {
			return callback !== null;
		},
		reset() {
			callback = null;
			onItemEvent.mockClear();
			unsubscribe.mockClear();
		},
	};
});

const titleMock = vi.hoisted(() => {
	let count = 0;
	const setUnreadCount = vi.fn((n: number) => {
		count = n;
	});
	return {
		setUnreadCount,
		get unreadCount() {
			return count;
		},
		reset() {
			count = 0;
			setUnreadCount.mockClear();
		},
	};
});

const authMock = vi.hoisted(() => {
	const listeners = new Set<() => void>();
	return {
		onIdentityChange(fn: () => void) {
			listeners.add(fn);
			return () => listeners.delete(fn);
		},
		fireIdentityChange() {
			for (const fn of listeners) fn();
		},
		reset() {
			listeners.clear();
		},
	};
});

vi.mock('#lib/services/sse.svelte.ts', () => ({
	sseService: {
		onItemEvent: sseMock.onItemEvent,
	},
}));

vi.mock('./title.svelte', () => ({
	titleStore: titleMock,
}));

vi.mock('./auth.svelte', () => ({
	authStore: authMock,
}));

function makeEvent(overrides: Partial<ItemEvent> = {}): ItemEvent {
	return {
		type: 'comment_created',
		workspace_id: 'ws-1',
		item_id: 'item-1',
		title: 'Item 1',
		collection: 'tasks',
		actor: 'user',
		actor_name: 'Bob',
		actor_is_viewer: false,
		source: 'web',
		timestamp: 1700000000,
		...overrides,
	};
}

let visibilityState: DocumentVisibilityState = 'hidden';

function setVisibility(next: DocumentVisibilityState, dispatch = false) {
	visibilityState = next;
	if (dispatch) {
		document.dispatchEvent(new Event('visibilitychange'));
	}
}

beforeEach(() => {
	vi.resetModules();
	sseMock.reset();
	titleMock.reset();
	authMock.reset();
	visibilityState = 'hidden';
	Object.defineProperty(document, 'visibilityState', {
		configurable: true,
		get: () => visibilityState,
	});
});

afterEach(() => {
	vi.restoreAllMocks();
});

async function loadTabUnread() {
	const mod = await import('./tabUnread.svelte');
	return mod.tabUnread;
}

describe('tabUnread', () => {
	it('counts comments from another user while hidden', async () => {
		const tabUnread = await loadTabUnread();
		tabUnread.setTarget('item-1');

		sseMock.emit(makeEvent({ type: 'comment_created', actor: 'user', actor_is_viewer: false }));
		expect(titleMock.unreadCount).toBe(1);
	});

	it('ignores the viewer own user actions', async () => {
		const tabUnread = await loadTabUnread();
		tabUnread.setTarget('item-1');

		sseMock.emit(makeEvent({ type: 'comment_created', actor: 'user', actor_is_viewer: true }));
		sseMock.emit(makeEvent({ type: 'item_updated', actor: 'user', actor_is_viewer: true }));
		expect(titleMock.unreadCount).toBe(0);
	});

	it('counts agent actions even when actor_is_viewer is true', async () => {
		const tabUnread = await loadTabUnread();
		tabUnread.setTarget('item-1');

		sseMock.emit(makeEvent({ type: 'comment_created', actor: 'agent', actor_name: 'Claude', actor_is_viewer: true }));
		sseMock.emit(makeEvent({ type: 'item_updated', actor: 'agent', actor_name: 'Claude', actor_is_viewer: true }));
		expect(titleMock.unreadCount).toBe(2);
	});

	it('ignores system and unknown actors', async () => {
		const tabUnread = await loadTabUnread();
		tabUnread.setTarget('item-1');

		sseMock.emit(makeEvent({ type: 'comment_created', actor: 'system' }));
		sseMock.emit(makeEvent({ type: 'item_updated', actor: 'system' }));
		sseMock.emit(makeEvent({ type: 'comment_created', actor: 'other' }));
		expect(titleMock.unreadCount).toBe(0);
	});

	it('ignores events for other items and non-counted event types', async () => {
		const tabUnread = await loadTabUnread();
		tabUnread.setTarget('item-1');

		sseMock.emit(makeEvent({ item_id: 'item-2', type: 'comment_created' }));
		for (const type of ['comment_updated', 'comment_deleted', 'reaction_added', 'reaction_removed', 'item_archived', 'item_restored', 'item_created', 'items_bulk_updated']) {
			sseMock.emit(makeEvent({ type }));
		}
		expect(titleMock.unreadCount).toBe(0);
	});

	it('does not count while the tab is visible', async () => {
		const tabUnread = await loadTabUnread();
		tabUnread.setTarget('item-1');
		setVisibility('visible');

		sseMock.emit(makeEvent({ type: 'comment_created' }));
		sseMock.emit(makeEvent({ type: 'item_updated' }));
		expect(titleMock.unreadCount).toBe(0);
	});

	it('deduplicates item_updated per editor per hidden period but counts distinct editors', async () => {
		const tabUnread = await loadTabUnread();
		tabUnread.setTarget('item-1');

		sseMock.emit(makeEvent({ type: 'item_updated', actor: 'user', actor_name: 'Bob' }));
		sseMock.emit(makeEvent({ type: 'item_updated', actor: 'user', actor_name: 'Bob' }));
		expect(titleMock.unreadCount).toBe(1);

		sseMock.emit(makeEvent({ type: 'item_updated', actor: 'user', actor_name: 'Carol' }));
		expect(titleMock.unreadCount).toBe(2);

		// Returning to visible resets the editor set so a later hidden period counts Bob again.
		setVisibility('visible', true);
		expect(titleMock.unreadCount).toBe(0);

		setVisibility('hidden', true);
		sseMock.emit(makeEvent({ type: 'item_updated', actor: 'user', actor_name: 'Bob' }));
		expect(titleMock.unreadCount).toBe(1);
	});

	it('does not deduplicate comment_created events from the same actor', async () => {
		const tabUnread = await loadTabUnread();
		tabUnread.setTarget('item-1');

		sseMock.emit(makeEvent({ type: 'comment_created', actor: 'user', actor_name: 'Bob' }));
		sseMock.emit(makeEvent({ type: 'comment_created', actor: 'user', actor_name: 'Bob' }));
		sseMock.emit(makeEvent({ type: 'comment_created', actor: 'user', actor_name: 'Bob' }));
		expect(titleMock.unreadCount).toBe(3);
	});

	it('resets count when visibilitychange transitions to visible', async () => {
		const tabUnread = await loadTabUnread();
		tabUnread.setTarget('item-1');

		sseMock.emit(makeEvent({ type: 'comment_created' }));
		expect(titleMock.unreadCount).toBe(1);

		setVisibility('visible', true);
		expect(titleMock.unreadCount).toBe(0);
	});

	it('resets count when setTarget switches to another item, and keeps count on same item', async () => {
		const tabUnread = await loadTabUnread();
		tabUnread.setTarget('item-1');
		expect(sseMock.onItemEvent).toHaveBeenCalledTimes(1);

		sseMock.emit(makeEvent({ type: 'comment_created' }));
		expect(titleMock.unreadCount).toBe(1);

		titleMock.setUnreadCount.mockClear();
		tabUnread.setTarget('item-1');
		expect(titleMock.setUnreadCount).not.toHaveBeenCalled();
		expect(titleMock.unreadCount).toBe(1);

		tabUnread.setTarget('item-2');
		expect(titleMock.unreadCount).toBe(0);
		expect(sseMock.onItemEvent).toHaveBeenCalledTimes(1);

		sseMock.emit(makeEvent({ item_id: 'item-2', type: 'comment_created' }));
		expect(titleMock.unreadCount).toBe(1);
	});

	it('release ignores non-matching ids and resets/detaches for the active target', async () => {
		const tabUnread = await loadTabUnread();
		tabUnread.setTarget('item-1');
		sseMock.emit(makeEvent({ type: 'comment_created' }));
		expect(titleMock.unreadCount).toBe(1);

		tabUnread.release('item-other');
		expect(titleMock.unreadCount).toBe(1);
		expect(sseMock.hasSubscriber()).toBe(true);

		tabUnread.release('item-1');
		expect(titleMock.unreadCount).toBe(0);
		expect(sseMock.hasSubscriber()).toBe(false);
		expect(sseMock.unsubscribe).toHaveBeenCalledTimes(1);
	});

	it('resets and detaches on identity change', async () => {
		const tabUnread = await loadTabUnread();
		tabUnread.setTarget('item-1');
		sseMock.emit(makeEvent({ type: 'comment_created' }));
		expect(titleMock.unreadCount).toBe(1);

		authMock.fireIdentityChange();
		expect(titleMock.unreadCount).toBe(0);
		expect(sseMock.hasSubscriber()).toBe(false);
	});
});
