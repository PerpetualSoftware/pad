import { api } from '$lib/api/client';
import { authStore } from './auth.svelte';
import { itemHistory } from './itemHistory.svelte';

// Share only the preference. Each tab owns its navigation stack.
const channel = typeof window !== 'undefined' && window.BroadcastChannel
	? new window.BroadcastChannel('pad-item-history-setting') : null;

if (channel) {
	channel.onmessage = ({ data }) => {
		if (typeof data?.enabled !== 'boolean' || data.userId !== authStore.userId) return;
		authStore.setItemHistory(data.userId, data.enabled);
		if (!data.enabled) itemHistory.clear();
	};
}

export const itemHistorySetting = {
	get available() {
		return authStore.session?.item_history_available === true;
	},
	get enabled() {
		return authStore.itemHistoryEnabled;
	},
	async set(next: boolean) {
		const userId = authStore.userId;
		const sameIdentity = authStore.identityFence();
		const updated = await api.auth.setItemHistory(next);
		const enabled = updated.item_history ?? next;
		if (sameIdentity() && userId === authStore.userId) {
			authStore.setItemHistory(userId, enabled);
			if (!enabled) itemHistory.clear();
			channel?.postMessage({ userId, enabled });
		}
		return enabled;
	}
};
