import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import { goto } from '$app/navigation';
import { page } from '$app/state';
import { authStore } from '#lib/stores/auth.svelte.ts';
import { viewport } from '#lib/stores/breakpoint.svelte.ts';
import { itemHistory } from '#lib/stores/itemHistory.svelte.ts';
import { recentItems } from '#lib/stores/recentItems.svelte.ts';
import ItemHistory from './ItemHistory.svelte';

vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: { workspaces: [
		{ slug: 'ws', owner_username: 'other', name: 'Other Workspace' },
		{ slug: 'ws', owner_username: 'u', name: 'Acme App' }
	] }
}));
vi.mock('$app/navigation', () => ({ goto: vi.fn(async (href) => { page.url = new URL(href, page.url); }) }));
vi.mock('#lib/api/client.ts', () => ({ api: { auth: { session: async () => ({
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
	vi.restoreAllMocks();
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

const mouse = { pointerType: 'mouse' };
const touch = { pointerType: 'touch', button: 0 };

it('navigates once on a tap and ignores compatibility mouse events after remount', async () => {
	vi.spyOn(viewport, 'isMobile', 'get').mockReturnValue(true);
	vi.useFakeTimers();
	const back = mount();
	vi.mocked(goto).mockClear();
	await fireEvent.pointerEnter(back, touch);
	await fireEvent.pointerDown(back, touch);
	await vi.advanceTimersByTimeAsync(100);
	await fireEvent.pointerUp(back, touch);
	await fireEvent.mouseEnter(back);
	await fireEvent.click(back);
	expect(goto).toHaveBeenCalledExactlyOnceWith('/u/ws/tasks/TASK-2');
	cleanup();
	render(ItemHistory);
	const next = screen.getByRole('button', { name: /Back to TASK-1/ });
	await fireEvent.pointerEnter(next, touch);
	await fireEvent.mouseEnter(next);
	await vi.advanceTimersByTimeAsync(500);
	expect(next).toHaveAttribute('aria-expanded', 'false');
	expect(screen.queryByRole('dialog')).toBeNull();
});

it.each([['mouse', 0], ['pen', 2]] as const)('ignores a held %s button %i', async (pointerType, button) => {
	vi.useFakeTimers();
	const back = mount();
	await fireEvent.pointerDown(back, { pointerType, button });
	await vi.advanceTimersByTimeAsync(500);
	expect(back).toHaveAttribute('aria-expanded', 'false');
});

it.each(['touch', 'pen'])('opens on a primary %s hold without navigating on release', async (pointerType) => {
	vi.useFakeTimers();
	const back = mount();
	vi.mocked(goto).mockClear();
	await fireEvent.pointerDown(back, { pointerType, button: 0 });
	await vi.advanceTimersByTimeAsync(499);
	expect(screen.queryByRole('menu')).toBeNull();
	await vi.advanceTimersByTimeAsync(1);
	await fireEvent.pointerUp(back, { pointerType });
	await fireEvent.click(back);
	expect(goto).not.toHaveBeenCalled();
	await fireEvent.pointerLeave(back, mouse);
	await vi.advanceTimersByTimeAsync(300);
	const first = screen.getByRole('menuitem', { name: /TASK-2/ });
	expect(first).toHaveFocus();
	await fireEvent.keyDown(first, { key: 'Escape' });
	expect(back).toHaveFocus();
});

async function hover(back: HTMLElement) {
	await fireEvent.pointerEnter(back, mouse);
	await fireEvent.mouseEnter(back);
	await vi.advanceTimersByTimeAsync(349);
	expect(screen.queryByRole('menu')).toBeNull();
	await vi.advanceTimersByTimeAsync(1);
	return screen.getByRole('menu');
}

it('preserves editor focus while hovering and when Escape dismisses the menu', async () => {
	vi.useFakeTimers();
	const back = mount();
	const editor = document.createElement('textarea');
	document.body.append(editor);
	try {
		editor.focus();
		await hover(back);
		expect(editor).toHaveFocus();
		await fireEvent.keyDown(editor, { key: 'Escape' });
		expect(screen.queryByRole('menu')).toBeNull();
		expect(editor).toHaveFocus();
	} finally {
		editor.remove();
	}
});

it('keeps the menu open across the gap and closes after leaving the panel', async () => {
	vi.useFakeTimers();
	const back = mount();
	const panel = await hover(back);
	await fireEvent.pointerLeave(back, mouse);
	await vi.advanceTimersByTimeAsync(150);
	await fireEvent.pointerEnter(panel, mouse);
	await vi.advanceTimersByTimeAsync(300);
	expect(panel).toBeInTheDocument();
	await fireEvent.pointerLeave(panel, mouse);
	await vi.advanceTimersByTimeAsync(249);
	expect(panel).toBeInTheDocument();
	await vi.advanceTimersByTimeAsync(1);
	expect(panel).not.toBeInTheDocument();
});

it('moves focus into a hovered menu on ArrowDown and keeps it open until Escape', async () => {
	vi.useFakeTimers();
	const back = mount();
	back.focus();
	await hover(back);
	expect(back).toHaveFocus();
	await fireEvent.keyDown(back, { key: 'ArrowDown' });
	await fireEvent.pointerLeave(back, mouse);
	await vi.advanceTimersByTimeAsync(300);
	const first = screen.getByRole('menuitem', { name: /TASK-2/ });
	expect(first).toHaveFocus();
	await fireEvent.keyDown(first, { key: 'Escape' });
	expect(screen.queryByRole('menu')).toBeNull();
	expect(back).toHaveFocus();
});

it('places the phone sheet outside the header and supports backdrop and last-row taps', async () => {
	vi.spyOn(viewport, 'isMobile', 'get').mockReturnValue(true);
	vi.useFakeTimers();
	const back = mount();
	await fireEvent.pointerDown(back, touch);
	await vi.advanceTimersByTimeAsync(500);
	await fireEvent.pointerUp(back, touch);
	await fireEvent.click(back);
	const sheet = screen.getByRole('dialog', { name: 'Previous items' });
	expect(back.closest('[role="group"]')).not.toContainElement(sheet);
	const overlay = sheet.parentElement!;
	await fireEvent.pointerDown(overlay, touch);
	await fireEvent.pointerUp(overlay, touch);
	await fireEvent.click(overlay);
	expect(sheet).not.toBeInTheDocument();
	expect(back).toHaveFocus();
	await fireEvent.keyDown(back, { key: 'ArrowDown' });
	await fireEvent.click(screen.getByRole('menuitem', { name: /TASK-1/ }));
	expect(goto).toHaveBeenLastCalledWith('/u/ws/tasks/TASK-1');
	expect(screen.queryByRole('dialog')).toBeNull();
});

it('uses the workspace name for the matching owner when a local view has no name', async () => {
	const back = mount();
	recentItems.recordView({ ...itemHistory.back!, ws_name: '' });
	await fireEvent.keyDown(back, { key: 'ArrowDown' });
	expect(screen.getByRole('menuitem', { name: /TASK-2/ })).toHaveTextContent('Acme App');
	expect(screen.getByRole('menuitem', { name: /TASK-1/ })).toHaveTextContent('WS');
});
