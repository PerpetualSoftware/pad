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

vi.mock('$lib/stores/auth.svelte', () => ({
	authStore: {
		authenticated: true,
		userId: 'user-a',
		user: { timezone: 'UTC' },
		identityFence: () => () => true,
		onIdentityChange: () => () => {},
	},
}));
vi.mock('$lib/api/client', () => ({
	api: {
		needs: { list: vi.fn(async () => ({ rows: [], total: 0, hidden: 0, workspaces: [] })) },
		getMyAgenda: vi.fn(async () => ({ entries: [], priority_list: [] })),
	},
	isPlanLimitError: () => false,
}));
vi.mock('$app/state', async () => await import('./youNavPage.fixture.svelte'));
vi.mock('$app/navigation', () => ({ goto: vi.fn(), afterNavigate: vi.fn() }));
vi.mock('$lib/stores/workspace.svelte', () => ({
	workspaceStore: {
		workspaces: [{ id: 'ws-1', slug: 'ws', owner_username: 'u', name: 'WS', is_guest: false }],
		current: { id: 'ws-1', slug: 'ws', owner_username: 'u', name: 'WS', is_guest: false },
		currentMembership: null,
		canEditCollection: () => true,
	},
}));
vi.mock('$lib/stores/collections.svelte', async () => await import('./workspaceSheet.fixture.svelte'));
vi.mock('$lib/stores/ui.svelte', () => ({
	uiStore: {
		isMobile: true,
		keyboardVisible: false,
		searchOpen: false,
		closeSearch: vi.fn(),
		openSearch: vi.fn(),
		onNavigate: vi.fn(),
	},
}));
vi.mock('$lib/stores/chatSurface.svelte', async () => ({
	chatSurface: (await import('./chatSurfaceMock.fixture.svelte')).chatSurfaceMock,
}));
vi.mock('$lib/stores/chatSetting.svelte', () => ({
	chatSetting: { enabled: false },
}));

import BottomNav from './BottomNav.svelte';
import { page } from '$app/state';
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
	it('tapping New Idea in WorkspaceSheet opens QuickCaptureSheet on ideas with textarea focused, and center "+" resets to tasks', async () => {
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

		// Close quick capture, then open via the center "+" slot: defaults back to tasks.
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
		expect(reopenedSelect.value).toBe('tasks');
	});
});
