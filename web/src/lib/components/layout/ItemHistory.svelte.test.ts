import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import { goto } from '$app/navigation';
import { page } from '$app/state';
import { authStore } from '$lib/stores/auth.svelte';
import { itemHistory } from '$lib/stores/itemHistory.svelte';
import { recentItems } from '$lib/stores/recentItems.svelte';
import ItemHistory from './ItemHistory.svelte';

vi.mock('$lib/stores/workspace.svelte', () => ({
	workspaceStore: { workspaces: [
		{ slug: 'ws', owner_username: 'other', name: 'Other Workspace' },
		{ slug: 'ws', owner_username: 'u', name: 'Acme App' }
	] }
}));
vi.mock('$app/navigation', () => ({ goto: vi.fn(async (href) => { page.url = new URL(href, page.url); }) }));
vi.mock('$lib/api/client', () => ({ api: { auth: { session: async () => ({
	item_history_available: true, user: { id: 'u', item_history: true }
}) } } }));

beforeEach(async () => {
	await authStore.load();
	page.url = new URL('http://localhost/u/ws/tasks/TASK-3');
});
afterEach(() => {
	cleanup();
	authStore.clear();
	vi.useRealTimers();
});

function mount() {
	for (const id of [1, 2, 3]) {
		const row = { item_id: String(id), ref: 'TASK-' + id, title: 'Fix ' + id, collection_slug: 'tasks',
			collection_name: 'Tasks', ws: 'ws', ws_name: 'WS', owner_username: 'u', icon: '' };
		recentItems.recordView(row);
		itemHistory.viewed(Symbol(), row);
	}
	render(ItemHistory);
	return screen.getByRole('button', { name: 'Back to TASK-2 Fix 2' });
}

it('labels targets and disables the ends of the stack', async () => {
	const back = mount();
	expect(screen.getByRole('group', { name: 'Item history' })).toContainElement(back);
	expect(screen.getByRole('button', { name: /^Forward/ })).toBeDisabled();
	await fireEvent.click(back);
	await fireEvent.click(screen.getByRole('button', { name: 'Back to TASK-1 Fix 1' }));
	expect(back).toBeDisabled();
	await fireEvent.click(screen.getByRole('button', { name: 'Forward to TASK-2 Fix 2' }));
	expect(goto).toHaveBeenLastCalledWith('/u/ws/tasks/TASK-2');
});

it('opens the back menu with ArrowDown and jumps to an older item', async () => {
	await fireEvent.keyDown(mount(), { key: 'ArrowDown' });
	await fireEvent.click(screen.getByRole('menuitem', { name: /TASK-1/ }));
	expect(goto).toHaveBeenLastCalledWith('/u/ws/tasks/TASK-1');
	expect(screen.queryByRole('menu')).toBeNull();
});

it.each([['hover', 350], ['long press', 500]] as const)('opens on %s without stepping back', async (action, delay) => {
	vi.useFakeTimers();
	const back = mount();
	vi.mocked(goto).mockClear();
	if (action === 'hover') await fireEvent.mouseEnter(back);
	else await fireEvent.pointerDown(back, { pointerType: 'touch', button: 0 });
	await vi.advanceTimersByTimeAsync(delay - 1);
	expect(screen.queryByRole('menu')).toBeNull();
	await vi.advanceTimersByTimeAsync(1);
	expect(screen.getByRole('menu')).toBeInTheDocument();
	if (action === 'long press') {
		await fireEvent.pointerUp(back);
		await fireEvent.click(back);
	}
	expect(goto).not.toHaveBeenCalled();
});

it('uses the workspace name for the matching owner when a local view has no name', async () => {
	const back = mount();
	recentItems.recordView({ ...itemHistory.back!, ws_name: '' });
	await fireEvent.keyDown(back, { key: 'ArrowDown' });
	expect(screen.getByRole('menuitem', { name: /TASK-2/ })).toHaveTextContent('Acme App');
	expect(screen.getByRole('menuitem', { name: /TASK-1/ })).toHaveTextContent('WS');
});
