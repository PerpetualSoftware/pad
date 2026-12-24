import { sseService, type ItemEvent } from '#lib/services/sse.svelte.ts';
import { authStore } from './auth.svelte';
import { titleStore } from './title.svelte';

// Plain module-level state (not $state) so setters/event handlers never create
// reactive read/write loops inside component effects.
let targetItemId: string | null = null;
let count = 0;
let countedEditors = new Set<string>();
let unsubscribeSSE: (() => void) | null = null;
let visibilityListener: (() => void) | null = null;

function resetCount() {
	count = 0;
	countedEditors.clear();
	titleStore.setUnreadCount(0);
}

function detachListeners() {
	if (unsubscribeSSE) {
		unsubscribeSSE();
		unsubscribeSSE = null;
	}
	if (visibilityListener) {
		if (typeof document !== 'undefined') {
			document.removeEventListener('visibilitychange', visibilityListener);
		}
		visibilityListener = null;
	}
}

function releaseCurrent() {
	targetItemId = null;
	resetCount();
	detachListeners();
}

function handleItemEvent(event: ItemEvent) {
	if (!targetItemId || event.item_id !== targetItemId) return;
	if (typeof document === 'undefined' || document.visibilityState !== 'hidden') return;

	// Count agent activity (including under the viewer's own account) and other
	// human users' activity; ignore the viewer's own user actions and system events.
	const qualifies =
		event.actor === 'agent' ||
		(event.actor === 'user' && event.actor_is_viewer !== true);
	if (!qualifies) return;

	if (event.type === 'comment_created') {
		count += 1;
		titleStore.setUnreadCount(count);
		return;
	}

	if (event.type === 'item_updated') {
		// Collaborative editing flushes frequent updates; count each editor at most
		// once per hidden period.
		const editorKey = `${event.actor}|${event.actor_name ?? ''}`;
		if (countedEditors.has(editorKey)) return;
		countedEditors.add(editorKey);
		count += 1;
		titleStore.setUnreadCount(count);
	}
}

function ensureListeners() {
	if (!unsubscribeSSE) {
		unsubscribeSSE = sseService.onItemEvent(handleItemEvent);
	}
	if (!visibilityListener && typeof document !== 'undefined') {
		visibilityListener = () => {
			if (document.visibilityState === 'visible') {
				resetCount();
			}
		};
		document.addEventListener('visibilitychange', visibilityListener);
	}
}

export const tabUnread = {
	/**
	 * Track unread background-tab activity for the given item ID, or clear the
	 * active target when passed null. Calling with the current target is a no-op.
	 */
	setTarget(itemId: string | null) {
		if (itemId === targetItemId) return;
		if (itemId === null) {
			releaseCurrent();
			return;
		}
		targetItemId = itemId;
		resetCount();
		ensureListeners();
	},

	/**
	 * Release unread tracking only if this item ID is still the active target,
	 * so an unmounting instance cannot clobber a newer owner.
	 */
	release(itemId: string | null) {
		if (itemId === null || itemId !== targetItemId) return;
		releaseCurrent();
	},
};

authStore.onIdentityChange(() => {
	releaseCurrent();
});
