import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import { goto } from '$app/navigation';
import { authStore } from '#lib/stores/auth.svelte.ts';
import { recentItems } from '#lib/stores/recentItems.svelte.ts';
import WorkspaceSheet from './WorkspaceSheet.svelte';

vi.mock('$app/navigation', () => ({ goto: vi.fn(), afterNavigate: vi.fn() }));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: { workspaces: [], current: { slug: 'ws', name: 'Work', owner_username: 'a' } }
}));
vi.mock('#lib/stores/collections.svelte.ts', () => ({
	collectionStore: { collections: [], collectionsFor: () => [], collectionsStatusFor: () => 'ready' }
}));
vi.mock('#lib/api/client.ts', () => ({ api: { auth: { session: async () => ({
	item_history_available: true, user: { id: 'u', item_history: true }
}) } } }));
afterEach(() => {
	cleanup();
	authStore.clear();
});
it('places five recent items above Navigate and closes on selection', async () => {
	await authStore.load();
	for (let i = 1; i <= 7; i++) {
		recentItems.recordView({ ws: 'ws', owner_username: i === 7 ? 'b' : 'a', ws_name: 'Work', item_id: String(i),
			ref: 'TASK-' + i, title: 'Title ' + i, collection_slug: 'tasks', collection_name: 'Tasks', icon: '' });
	}
	const onclose = vi.fn();
	render(WorkspaceSheet, { open: true, onclose });
	expect(screen.getByText('Recent').compareDocumentPosition(screen.getByText('Navigate')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
	const rows = screen.getAllByRole('button', { name: /TASK-/ });
	expect(rows).toHaveLength(5);
	await fireEvent.click(rows[0]);
	expect(onclose).toHaveBeenCalled();
	expect(goto).toHaveBeenCalledWith('/a/ws/tasks/TASK-6');
});
it('omits Recent for an empty workspace', async () => {
	await authStore.load();
	render(WorkspaceSheet, { open: true, onclose: vi.fn() });
	expect(screen.queryByText('Recent')).toBeNull();
});
