// BUG-5560: a dashboard link opens its own item, not one whose ref matches its slug.
import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, render, waitFor } from '@testing-library/svelte';

vi.mock('$app/state', async () => ({ page: (await import('../../../test/mocks/reactivePage.svelte')).page }));
vi.mock('#lib/stores/auth.svelte.ts', () => ({
	authStore: {
		identityEpoch: 0,
		userId: 'u1',
		user: { id: 'u1', name: 'A', email: 'a@example.com' },
		mcpPublicUrl: '',
		identityFence: () => () => true,
		onIdentityChange: () => () => {},
	},
}));
vi.mock('#lib/api/client.ts', () => ({
	api: {
		dashboard: { get: vi.fn(async () => board()) },
		collections: { list: vi.fn(async () => []) },
		workspaces: { claimCode: vi.fn(async () => ({ code: 'x', expires_at: '' })) },
	},
	PadApiError: class PadApiError extends Error {},
}));
vi.mock('#lib/services/sse.svelte.ts', () => ({ sseService: { onItemEvent: () => () => {} } }));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: {
		setCurrent: vi.fn(async () => {}),
		current: { id: 'w1', slug: 'ws', name: 'WS' },
		isOwner: true,
		membershipKnown: true,
		currentRole: 'owner',
		workspaces: [],
		loadAll: vi.fn(async () => {}),
	},
}));
vi.mock('#lib/services/sync.svelte.ts', () => ({
	syncService: { onSync: () => () => {}, start: () => {}, stop: () => {} },
}));
vi.mock('#lib/stores/ui.svelte.ts', () => ({
	uiStore: { connectAfterNavigateSlug: null, consumeConnectAfterNavigate() {}, requestQuickAdd() {} },
}));
vi.mock('#lib/stores/collections.svelte.ts', () => ({ collectionStore: { loadCollections: vi.fn() } }));
vi.mock('#lib/stores/title.svelte.ts', () => ({ titleStore: { setPageTitle() {} } }));
vi.mock('#lib/scroll/restore.svelte.ts', () => ({
	createScrollRestoration: () => ({ snapshot: { capture: () => null, restore: () => {} } }),
}));

import { page } from '$app/state';
import DashboardPage from './+page.svelte';

const at = '2026-12-29T00:00:00Z';

/** Every item is titled "Task 1", so its slug reads as TASK-1, a different item. */
function board() {
	const card = { slug: 'task-1', title: 'Task 1', collection_slug: 'docs', collection_icon: '', status: 'open', updated_at: at };
	const row = { item_slug: 'task-1', item_title: 'Task 1', collection: 'docs', reason: 'r' };
	return {
		summary: { total_items: 6, by_collection: {} },
		active_items: [{ ...card, item_ref: 'DOC-11' }],
		starred_items: [{ ...card, item_ref: 'DOC-12' }],
		active_plans: [{ slug: 'task-1', ref: 'PLAN-13', title: 'Task 1', progress: 0, task_count: 1, done_count: 0 }],
		attention: [{ ...row, type: 'stalled', item_ref: 'DOC-14' }],
		recent_activity: [{ action: 'updated', actor: 'user', source: 'web', created_at: at, item_title: 'Task 1', item_slug: 'task-1', item_ref: 'DOC-15', collection_slug: 'docs' }],
		suggested_next: [{ ...row, item_ref: 'DOC-16' }],
		has_agent_activity: true,
		needs_onboarding: false,
		degraded: false,
		degraded_sections: [],
	};
}

afterEach(cleanup);

it('every dashboard item link is built from the ref, not the slug (BUG-5560)', async () => {
	page.params = { username: 'dave', workspace: 'ws' };
	page.url = new URL('http://localhost/dave/ws');
	const { container } = render(DashboardPage);
	await waitFor(() => expect(container.querySelector('.active-card')).not.toBeNull());
	const hrefs = Array.from(container.querySelectorAll('a'), (a) => a.getAttribute('href') ?? '');
	const items = hrefs.filter((h) => /^\/dave\/ws\/(docs|plans)\/./.test(h));
	expect([...new Set(items)].sort()).toEqual([
		'/dave/ws/docs/DOC-11',
		'/dave/ws/docs/DOC-12',
		'/dave/ws/docs/DOC-14',
		'/dave/ws/docs/DOC-15',
		'/dave/ws/docs/DOC-16',
		'/dave/ws/plans/PLAN-13',
	]);
});
