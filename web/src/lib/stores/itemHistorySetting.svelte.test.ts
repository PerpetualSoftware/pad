import { afterEach, expect, it, vi } from 'vitest';
import { authStore } from './auth.svelte';
import { itemHistorySetting } from './itemHistorySetting.svelte';
import { itemHistory } from './itemHistory.svelte';

const auth = vi.hoisted(() => ({ session: vi.fn(), setItemHistory: vi.fn() }));
vi.mock('$lib/api/client', () => ({ api: { auth } }));

async function load(available?: boolean, enabled = true) {
	auth.session.mockResolvedValue({ item_history_available: available, user: { id: 'u', item_history: enabled } });
	await authStore.load();
}
afterEach(() => authStore.clear());

it('requires both availability and the account preference', async () => {
	await load();
	expect(itemHistorySetting.enabled).toBe(false);
	await load(false);
	expect(itemHistorySetting.enabled).toBe(false);
	await load(true, false);
	expect(itemHistorySetting.enabled).toBe(false);
	await load(true);
	expect(itemHistorySetting.enabled).toBe(true);
});

it('clears the stack only after the server saves off', async () => {
	await load(true);
	itemHistory.viewed(Symbol(), { ws: 'ws', owner_username: 'a', item_id: '1' });
	auth.setItemHistory.mockRejectedValueOnce(new Error('offline'));
	await expect(itemHistorySetting.set(false)).rejects.toThrow('offline');
	expect(sessionStorage.getItem('pad-item-history:u')).toBeTruthy();
	auth.setItemHistory.mockResolvedValueOnce({ item_history: false });
	await itemHistorySetting.set(false);
	expect(authStore.user?.item_history).toBe(false);
	expect(sessionStorage.getItem('pad-item-history:u')).toBeNull();
});

it('ignores an answer from an earlier sign-in to the same account', async () => {
	await load(true);
	const pending = Promise.withResolvers<{ item_history: boolean }>();
	auth.setItemHistory.mockReturnValueOnce(pending.promise);
	const save = itemHistorySetting.set(false);
	authStore.clear();
	await load(true);
	pending.resolve({ item_history: false });
	await save;
	expect(itemHistorySetting.enabled).toBe(true);
});
