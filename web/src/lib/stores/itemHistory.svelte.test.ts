import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { goto } from '$app/navigation';
import { page } from '$app/state';
import { authStore } from './auth.svelte';
import { recentItems } from './recentItems.svelte';
import { itemHistory } from './itemHistory.svelte';
import { watch } from './recentItemsWatch.testhelper.svelte';
import { beginMembership, finishMembership, preventWorkspacePersistence } from './workspacePersistence';

const session = vi.hoisted(() => vi.fn());
vi.mock('#lib/api/client.ts', () => ({ api: { auth: { session } } }));
vi.mock('$app/navigation', () => ({ goto: vi.fn() }));

async function signIn(id = 'u', item_history = true, role = 'member') {
	session.mockResolvedValue({ item_history_available: true, user: id ? { id, item_history, role } : undefined });
	await authStore.load();
}
const key = 'pad-item-history:u';
const saved = () => JSON.parse(sessionStorage.getItem(key)!);
const token = Symbol();
function visit(id: number, source = token, pane = false, ws = 'home') {
	const row = {
		item_id: String(id), ws, owner_username: 'owner', title: 'Title ' + id, ref: 'TASK-' + id,
		collection_slug: 'tasks', collection_name: 'Tasks', ws_name: ws, icon: ''
	};
	recentItems.recordView(row);
	itemHistory.viewed(source, row, pane);
}
beforeEach(async () => {
	localStorage.clear();
	sessionStorage.clear();
	await signIn();
	page.url = new URL('http://localhost/owner/home/tasks/TASK-3');
	vi.mocked(goto).mockImplementation(async (href) => { page.url = new URL(href, page.url); });
});
afterEach(() => {
	authStore.clear();
	vi.useRealTimers();
});

it('drops the stack on refresh and keeps it empty when history is enabled again', async () => {
	visit(1);
	expect(saved().cursor).toBe(0);
	await signIn('u', false);
	expect(sessionStorage.getItem(key)).toBeNull();
	await signIn('u', true);
	expect(itemHistory.back).toBeNull();
	expect(sessionStorage.getItem(key)).toBeNull();
});

it('clears history on refresh and still records recents while disabled', async () => {
	visit(1);
	expect(saved().cursor).toBe(0);
	await signIn('u', false);
	expect(sessionStorage.getItem(key)).toBeNull();
	visit(2);
	expect(saved()).toBeNull();
	expect(itemHistory.back).toBeNull();
	expect(recentItems.items[0].item_id).toBe('2');
});

it('returns to the last item from a list without adding another entry', async () => {
	visit(1);
	visit(2);
	const before = saved();
	itemHistory.release(token);
	expect(itemHistory.back?.item_id).toBe('2');
	expect(itemHistory.backList.map(row => row.item_id)).toEqual(['2', '1']);
	expect(itemHistory.forward).toBeNull();
	await itemHistory.go(itemHistory.back!);
	expect(goto).toHaveBeenCalledWith('/owner/home/tasks/TASK-2');
	visit(2);
	expect(saved()).toEqual(before);
	expect(itemHistory.back?.item_id).toBe('1');
});

it('updates Back from the previous item to the current item when the last view closes', () => {
	visit(1);
	visit(2);
	const effect = watch(() => itemHistory.back?.item_id);
	try {
		expect(effect.values).toEqual(['1']);
		itemHistory.release(token);
		effect.flush();
		expect(effect.values).toEqual(['1', '2']);
	} finally { effect.stop(); }
});

it('moves across workspaces, preserves forward on arrival and truncates on a new view', async () => {
	visit(1);
	visit(2, token, false, 'work');
	visit(3);
	await itemHistory.go(itemHistory.back!);
	expect(goto).toHaveBeenCalledWith('/owner/work/tasks/TASK-2');
	visit(2, token, false, 'work');
	expect(itemHistory.forward?.item_id).toBe('3');
	await itemHistory.go(itemHistory.forward!);
	expect(saved().cursor).toBe(2);
	await itemHistory.go(itemHistory.back!);
	visit(4);
	expect(itemHistory.forward).toBeNull();
	expect(saved().entries.map((e: { item_id: string }) => e.item_id)).toEqual(['1','2','4']);
});

it('caps the stack at 50 identifiers and restores the cursor after reload', async () => {
	for (let i = 1; i <= 51; i++) visit(i);
	expect(saved()).toMatchObject({ v: 1, cursor: 49 });
	expect(saved().entries).toHaveLength(50);
	expect(saved().entries[0]).toEqual({ item_id: '2', ws: 'home', owner_username: 'owner' });
	await itemHistory.go(itemHistory.back!);
	vi.resetModules();
	const { authStore: auth } = await import('./auth.svelte');
	await auth.load();
	const { itemHistory: restored } = await import('./itemHistory.svelte');
	restored.viewed(token, { item_id: '50', ws: 'home', owner_username: 'owner' });
	expect(restored.back?.item_id).toBe('49');
	expect(restored.forward?.item_id).toBe('51');
});

it('coalesces rapid changes in one pane until 1500 ms or release', () => {
	vi.useFakeTimers();
	visit(1);
	const pane = Symbol();
	visit(2, pane, true);
	vi.advanceTimersByTime(1499);
	visit(3, pane, true);
	expect(itemHistory.back?.item_id).toBe('1');
	vi.advanceTimersByTime(1500);
	visit(4, pane, true);
	expect(itemHistory.back?.item_id).toBe('3');
	itemHistory.release(pane);
	visit(5, pane, true);
	expect(itemHistory.back?.item_id).toBe('4');
});

it.each(['canceled', 'rejected'])('restores the cursor after a %s goto', async (kind) => {
	visit(1);
	visit(3);
	if (kind === 'canceled') vi.mocked(goto).mockResolvedValueOnce(undefined);
	else vi.mocked(goto).mockRejectedValueOnce(new Error('failed'));
	await itemHistory.go(itemHistory.back!);
	expect(saved().cursor).toBe(1);
	expect(itemHistory.back?.item_id).toBe('1');
});

it('lists distinct previous targets nearest first and drops labels when recents clear', async () => {
	for (const id of [1, 2, 1, 3, 3]) visit(id);
	expect(itemHistory.backList.map((row) => row.item_id)).toEqual(['1', '2']);
	await itemHistory.go(itemHistory.backList[1]);
	expect(saved().cursor).toBe(1);
	await recentItems.clear();
	expect(itemHistory.backList).toEqual([]);
	expect(itemHistory.forward).toBeNull();
});

it('removes every history key on sign-out and preserves unrelated session data', () => {
	visit(1);
	sessionStorage.setItem('pad-item-history:other', 'old');
	sessionStorage.setItem('unrelated', 'keep');
	authStore.clear();
	expect(Object.keys(sessionStorage)).toEqual(['unrelated']);
});

it('removes the previous account stack when the identity changes in this tab', async () => {
	visit(1);
	visit(2);
	await signIn('next');
	expect(saved()).toBeNull();
	expect(itemHistory.back).toBeNull();
});

it('keeps anonymous views in memory', async () => {
	await signIn('');
	visit(1);
	visit(2);
	expect(itemHistory.back?.item_id).toBe('1');
	expect(sessionStorage.length).toBe(0);
});

it('keeps support views out of storage even after another workspace writes', async () => {
	await signIn('u', true, 'admin');
	preventWorkspacePersistence('support', 'support');
	visit(1, token, false, 'support');
	expect(saved()).toBeNull();
	finishMembership('home', beginMembership('home'), 'member');
	visit(2);
	expect(itemHistory.back?.item_id).toBe('1');
	expect(saved()).toEqual({ v: 1, cursor: 0, entries: [{ item_id: '2', ws: 'home', owner_username: 'owner' }] });
});

it('stores no forward entry as current when only support views are at or before the cursor', async () => {
	await signIn('u', true, 'admin');
	preventWorkspacePersistence('support', 'support');
	finishMembership('home', beginMembership('home'), 'member');
	visit(1, token, false, 'support');
	visit(2);
	visit(3);
	await itemHistory.go(itemHistory.backList[1]);
	expect(itemHistory.forward?.item_id).toBe('2');
	expect(saved()).toBeNull();
});

it('does not subscribe an effect that records views to stack mutations', () => {
	const effect = watch(() => itemHistory.viewed(token, { item_id: '1', ws: 'home', owner_username: 'owner' }));
	try {
		visit(2);
		effect.flush();
		expect(effect.values).toHaveLength(1);
	} finally { effect.stop(); }
});

it('stores an admin view made while membership of its workspace is still pending once it is confirmed', async () => {
	await signIn('u', true, 'admin');
	finishMembership('home', beginMembership('home'), 'member');
	visit(1);
	const asked = beginMembership('home');
	visit(2);
	expect(saved().entries.map((e: { item_id: string }) => e.item_id)).toEqual(['1']);
	finishMembership('home', asked, 'member');
	await vi.waitFor(() => expect(saved()).toEqual({
		v: 1, cursor: 1, entries: [
			{ item_id: '1', ws: 'home', owner_username: 'owner' },
			{ item_id: '2', ws: 'home', owner_username: 'owner' }
		]
	}));
});

it('keeps an admin view out of storage when its workspace turns out to be private', async () => {
	await signIn('u', true, 'admin');
	visit(1);
	finishMembership('home', beginMembership('home'), 'private');
	await new Promise(resolve => setTimeout(resolve, 0));
	expect(saved()).toBeNull();
});
