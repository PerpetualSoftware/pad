// $state-backed collectionStore double for WorkspaceSheet, QuickCaptureSheet
// and BottomNav tests. Keeps collections in $state so proxy identity matches
// the real store.
import type { Collection } from '#lib/types/index.ts';

export function defaultWorkspaceSheetCollections(): Collection[] {
	return [
		{
			id: 'c-tasks',
			workspace_id: 'ws-1',
			slug: 'tasks',
			name: 'Tasks',
			icon: '✅',
			description: '',
			prefix: 'TASK',
			schema: '{"fields":[]}',
			settings: '{}',
			sort_order: 0,
			is_default: true,
			is_system: false,
			created_at: '2026-01-01T00:00:00Z',
			updated_at: '2026-01-01T00:00:00Z',
			item_count: 5,
			active_item_count: 3,
		},
		{
			id: 'c-ideas',
			workspace_id: 'ws-1',
			slug: 'ideas',
			name: 'Ideas',
			icon: '💡',
			description: '',
			prefix: 'IDEA',
			schema: '{"fields":[]}',
			settings: '{}',
			sort_order: 1,
			is_default: false,
			is_system: false,
			created_at: '2026-01-01T00:00:00Z',
			updated_at: '2026-01-01T00:00:00Z',
			item_count: 0,
			active_item_count: 0,
		},
		{
			id: 'c-docs',
			workspace_id: 'ws-1',
			slug: 'docs',
			name: 'Docs',
			icon: '📄',
			description: '',
			prefix: 'DOC',
			schema: '{"fields":[]}',
			settings: '{}',
			sort_order: 2,
			is_default: false,
			is_system: false,
			created_at: '2026-01-01T00:00:00Z',
			updated_at: '2026-01-01T00:00:00Z',
			item_count: 2,
			active_item_count: 2,
		},
		{
			id: 'c-conventions',
			workspace_id: 'ws-1',
			slug: 'conventions',
			name: 'Conventions',
			icon: '📜',
			description: '',
			prefix: 'CONVE',
			schema: '{"fields":[]}',
			settings: '{}',
			traits: JSON.stringify({
				bootstrap_include: [{ mode: 'bodies', key: 'conventions' }],
			}),
			sort_order: 3,
			is_default: false,
			is_system: true,
			created_at: '2026-01-01T00:00:00Z',
			updated_at: '2026-01-01T00:00:00Z',
			item_count: 4,
		},
	];
}

const state = $state({
	collections: defaultWorkspaceSheetCollections(),
});

export function setWorkspaceSheetCollections(next: Collection[]) {
	state.collections = next;
}

export function resetWorkspaceSheetCollections() {
	state.collections = defaultWorkspaceSheetCollections();
}

export const collectionStore = {
	get collections() {
		return state.collections;
	},
	collectionsFor: () => state.collections,
	collectionsStatusFor: () => 'ready',
	loadCollections: () => Promise.resolve(),
};
