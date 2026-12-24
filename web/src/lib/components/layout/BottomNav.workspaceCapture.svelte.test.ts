// Integration test for BottomNav -> WorkspaceSheet "+" -> QuickCaptureSheet
// preselection and focus handoff.
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, cleanup, fireEvent, screen } from '@testing-library/svelte';
import { tick, flushSync } from 'svelte';
import { cs, parked, chatSurfaceMock } from './chatSurfaceMock.fixture.svelte';

// jsdom has no Web Animations API, which Svelte's fly/fade outros use.
if (!('animate' in Element.prototype)) {
	(Element.prototype as unknown as { animate: unknown }).animate = function () {
		const animation = {
			onfinish: null as null | (() => void),
			cancel() {},
			finish() {},
			currentTime: 0,
			addEventListener() {},
			finished: Promise.resolve(),
		};
		queueMicrotask(() => animation.onfinish?.());
		return animation;
	};
}

vi.mock('#lib/stores/auth.svelte.ts', () => ({
	authStore: {
		authenticated: true,
		userId: 'user-a',
		user: { timezone: 'UTC' },
		identityFence: () => () => true,
		onIdentityChange: () => () => {},
	},
}));
const otherWorkspaceCollections = vi.hoisted(() => [
	{
		id: 'c-other-tasks',
		workspace_id: 'ws-2',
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
	},
]);

vi.mock('#lib/api/client.ts', async () => {
	const { defaultWorkspaceSheetCollections } = await import('./workspaceSheet.fixture.svelte');
	return {
		api: {
			needs: { list: vi.fn(async () => ({ rows: [], total: 0, hidden: 0, workspaces: [] })) },
			getMyAgenda: vi.fn(async () => ({ entries: [], priority_list: [] })),
			workspaces: { me: vi.fn(async () => ({ role: 'owner' })) },
			collections: {
				list: vi.fn(async (slug: string) =>
					slug === 'ws' ? defaultWorkspaceSheetCollections() : otherWorkspaceCollections
				),
			},
			items: {
				create: vi.fn(async (_ws: string, _coll: string, body: { title: string }) => ({
					id: 'i1',
					slug: 's1',
					title: body.title,
					collection_prefix: 'IDEA',
					item_number: 1,
				})),
			},
		},
		isPlanLimitError: () => false,
	};
});
vi.mock('$app/state', async () => await import('./youNavPage.fixture.svelte'));
vi.mock('$app/navigation', () => ({ goto: vi.fn(), afterNavigate: vi.fn() }));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: {
		workspaces: [
			{ id: 'ws-1', slug: 'ws', owner_username: 'u', name: 'WS', is_guest: false },
			{ id: 'ws-2', slug: 'other', owner_username: 'u', name: 'Other', is_guest: false },
		],
		current: { id: 'ws-1', slug: 'ws', owner_username: 'u', name: 'WS', is_guest: false },
		currentMembership: null,
		canEditCollection: () => true,
	},
}));
vi.mock('#lib/stores/collections.svelte.ts', async () => await import('./workspaceSheet.fixture.svelte'));
vi.mock('#lib/stores/ui.svelte.ts', () => ({
	uiStore: {
		isMobile: true,
		keyboardVisible: false,
		searchOpen: false,
		closeSearch: vi.fn(),
		openSearch: vi.fn(),
	},
}));
vi.mock('#lib/stores/chatSurface.svelte.ts', async () => ({
	chatSurface: (await import('./chatSurfaceMock.fixture.svelte')).chatSurfaceMock,
}));
vi.mock('#lib/stores/chatSetting.svelte.ts', () => ({
	chatSetting: { enabled: false },
}));

import BottomNav from './BottomNav.svelte';
import { page } from '$app/state';
import { api } from '#lib/api/client.ts';
import { lastWorkspace } from '#lib/stores/lastWorkspace.svelte.ts';
import { phoneNav } from './phoneNav.svelte';
import { resetWorkspaceSheetCollections } from './workspaceSheet.fixture.svelte';

async function flushFrames() {
	for (let i = 0; i < 4; i++) await tick();
	await new Promise<void>((resolve) => requestAnimationFrame(() => resolve()));
	await new Promise<void>((resolve) => requestAnimationFrame(() => resolve()));
	for (let i = 0; i < 4; i++) await tick();
}

beforeEach(() => {
	cleanup();
	vi.clearAllMocks();
	lastWorkspace.clear();
	resetWorkspaceSheetCollections();
	phoneNav.sheet = null;
	page.url = new URL('http://localhost/u/ws/tasks');
	page.params = { username: 'u', workspace: 'ws' };
	cs.open = false;
	parked.length = 0;
});

afterEach(() => {
	cleanup();
	phoneNav.sheet = null;
});

describe('BottomNav Workspace quick capture handoff', () => {
	it('tapping New Idea in WorkspaceSheet opens QuickCaptureSheet on ideas with textarea focused, and center "+" keeps the last pick', async () => {
		render(BottomNav);
		await tick();

		const workspaceBtn = screen.getByRole('button', { name: /Workspace/ });
		workspaceBtn.focus();
		await fireEvent.click(workspaceBtn);
		flushSync();
		await flushFrames();

		expect(screen.getByRole('dialog', { name: 'Workspace' })).toBeTruthy();

		const newIdeaBtn = screen.getByRole('button', { name: 'New Idea' });
		newIdeaBtn.focus();
		await fireEvent.click(newIdeaBtn);
		flushSync();
		await flushFrames();

		expect(screen.queryByRole('dialog', { name: 'Workspace' })).toBeNull();
		expect(screen.getByRole('dialog', { name: 'Quick capture' })).toBeTruthy();

		const select = screen.getByRole('combobox', { name: 'Collection' }) as HTMLSelectElement;
		expect(select.value).toBe('ideas');

		const titleInput = screen.getByRole('textbox', { name: 'New item title' });
		expect(document.activeElement).toBe(titleInput);

		// Close quick capture, then open via the center "+" slot: the last pick is kept.
		await fireEvent.click(screen.getByRole('button', { name: 'Close' }));
		flushSync();
		await flushFrames();
		expect(screen.queryByRole('dialog', { name: 'Quick capture' })).toBeNull();

		const centerPlusBtn = screen.getByRole('button', { name: 'Quick capture' });
		centerPlusBtn.focus();
		await fireEvent.click(centerPlusBtn);
		flushSync();
		await flushFrames();

		expect(screen.getByRole('dialog', { name: 'Quick capture' })).toBeTruthy();
		const reopenedSelect = screen.getByRole('combobox', { name: 'Collection' }) as HTMLSelectElement;
		expect(reopenedSelect.value).toBe('ideas');
	});

	it('on route /, tapping New Idea in WorkspaceSheet targets the current workspace even after choosing another workspace in Quick capture', async () => {
		page.url = new URL('http://localhost/');
		page.params = {};

		render(BottomNav);
		await tick();

		// Open Quick capture via center "+" and switch its workspace dropdown to "other".
		await fireEvent.click(screen.getByRole('button', { name: 'Quick capture' }));
		flushSync();
		await flushFrames();

		const wsSelect = screen.getByRole('combobox', { name: 'Workspace' }) as HTMLSelectElement;
		await fireEvent.change(wsSelect, { target: { value: 'other' } });
		flushSync();
		await flushFrames();
		expect(wsSelect.value).toBe('other');

		await fireEvent.click(screen.getByRole('button', { name: 'Close' }));
		flushSync();
		await flushFrames();

		// Open WorkspaceSheet (which lists workspaceStore.current = "ws") and tap "New Idea".
		await fireEvent.click(screen.getByRole('button', { name: /Workspace/ }));
		flushSync();
		await flushFrames();

		await fireEvent.click(screen.getByRole('button', { name: 'New Idea' }));
		flushSync();
		await flushFrames();

		expect(screen.queryByRole('dialog', { name: 'Workspace' })).toBeNull();
		expect(screen.getByRole('dialog', { name: 'Quick capture' })).toBeTruthy();

		const targetWsSelect = screen.getByRole('combobox', { name: 'Workspace' }) as HTMLSelectElement;
		expect(targetWsSelect.value).toBe('ws');

		const collSelect = screen.getByRole('combobox', { name: 'Collection' }) as HTMLSelectElement;
		expect(collSelect.value).toBe('ideas');

		await fireEvent.input(screen.getByRole('textbox', { name: 'New item title' }), {
			target: { value: 'Off-route idea' },
		});
		await fireEvent.click(screen.getByRole('button', { name: 'Add' }));
		flushSync();
		await flushFrames();

		expect(api.items.create).toHaveBeenCalledTimes(1);
		expect(vi.mocked(api.items.create).mock.calls[0][0]).toBe('ws');
		expect(vi.mocked(api.items.create).mock.calls[0][1]).toBe('ideas');
	});
});
