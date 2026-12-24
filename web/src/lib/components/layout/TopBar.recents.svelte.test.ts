import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import { authStore } from '#lib/stores/auth.svelte.ts';
import { uiStore } from '#lib/stores/ui.svelte.ts';
import { tabsStore } from '#lib/stores/tabs.svelte.ts';
import { recentItems } from '#lib/stores/recentItems.svelte.ts';
import TopBar from './TopBar.svelte';

const session = vi.hoisted(() => vi.fn());
const listTabs = vi.hoisted(() => vi.fn(async () => ({
	revision: 1, tabs: [{ slug: 'ws', name: 'Work', owner_username: 'a' }]
})));
vi.mock('$app/navigation', () => ({ goto: vi.fn(), afterNavigate: vi.fn() }));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({ workspaceStore: { current: { slug: 'ws', owner_username: 'a' }, workspaces: [] } }));
vi.mock('#lib/stores/pendingInvitations.svelte.ts', () => ({ pendingInvitations: { count: 0, invitations: [], refresh: vi.fn() } }));
vi.mock('#lib/api/client.ts', () => ({
	PadApiError: class extends Error {},
	api: {
		auth: { session },
		workspaces: { tabs: { list: listTabs }, listDeleted: async () => [] }
	}
}));
afterEach(() => {
	cleanup();
	uiStore.closeSearch();
	authStore.clear();
	vi.restoreAllMocks();
});
async function mount(item_history = true) {
	session.mockResolvedValue({ item_history_available: true, user: { id: 'u', name: 'Tester', item_history } });
	await authStore.load();
	await tabsStore.load();
	render(TopBar);
}
it('shows eight newest items for the tab owner, excludes visible items and opens Search all', async () => {
	await mount();
	const { itemHistory } = await import('#lib/stores/itemHistory.svelte.ts');
	const refresh = vi.spyOn(recentItems, 'refresh');
	for (let i = 1; i <= 12; i++) {
		const row = { ws: 'ws', owner_username: i === 12 ? 'b' : 'a', ws_name: 'Work', item_id: String(i),
			ref: 'TASK-' + i, title: 'Title ' + i, collection_slug: 'tasks', collection_name: 'Tasks', icon: '' };
		recentItems.recordView(row);
		if (i === 10 || i === 11) itemHistory.viewed(Symbol(), row);
	}
	expect(screen.getByRole('group', { name: 'Item history' })).toBeInTheDocument();
	await fireEvent.click(screen.getByRole('button', { name: /Recent items.*Work/ }));
	expect(refresh).toHaveBeenCalledOnce();
	expect(screen.getAllByRole('menuitem', { name: /TASK-/ }).map(e => e.textContent?.match(/TASK-\d+/)?.[0]))
		.toEqual(['TASK-9','TASK-8','TASK-7','TASK-6','TASK-5','TASK-4','TASK-3','TASK-2']);
	await fireEvent.click(screen.getByRole('menuitem', { name: 'Search all' }));
	expect(uiStore.searchOpen).toBe(true);
	expect(screen.queryByRole('menu')).toBeNull();
});
it('expands only the selected owner’s chevron when tabs share a slug', async () => {
	listTabs.mockResolvedValueOnce({ revision: 1, tabs: [
		{ slug: 'ws', name: 'Work', owner_username: 'a' },
		{ slug: 'ws', name: 'Shared', owner_username: 'b' }
	] });
	await mount();
	const first = screen.getByRole('button', { name: 'Recent items in Work' });
	const second = screen.getByRole('button', { name: 'Recent items in Shared' });
	await fireEvent.click(first);
	expect(first).toHaveAttribute('aria-expanded', 'true');
	expect(second).toHaveAttribute('aria-expanded', 'false');
});
it('offers search when the tab has no recent items', async () => {
	await mount();
	await fireEvent.click(screen.getByRole('button', { name: /Recent items.*Work/ }));
	expect(screen.getByText(/No recent items/)).toBeInTheDocument();
	expect(screen.getByRole('menuitem', { name: 'Search all' })).toBeEnabled();
});
it('hides the arrows and chevron when disabled', async () => {
	await mount(false);
	expect(screen.queryByRole('group', { name: 'Item history' })).toBeNull();
	expect(screen.queryByRole('button', { name: /Recent items/ })).toBeNull();
});

it('closes recent items on Escape without errors and returns focus to the chevron', async () => {
	await mount();
	const chevron = screen.getByRole('button', { name: /Recent items.*Work/ });
	await fireEvent.click(chevron);
	const row = screen.getByRole('menuitem', { name: 'Search all' });
	expect(row).toHaveFocus();
	const errors: string[] = [];
	function capture(event: ErrorEvent) {
		errors.push(event.message);
		event.preventDefault();
	}
	window.addEventListener('error', capture);
	try {
		await fireEvent.keyDown(row, { key: 'Escape' });
	} finally {
		window.removeEventListener('error', capture);
	}
	expect(errors).toEqual([]);
	expect(screen.queryByRole('menu')).toBeNull();
	expect(chevron).toHaveFocus();
});
