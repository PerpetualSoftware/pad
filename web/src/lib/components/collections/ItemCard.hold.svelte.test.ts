// Holding a card on a phone opens the card's own menu, the one its ⋯ opens.
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import { tick } from 'svelte';
import type { Collection, Item } from '#lib/types/index.ts';

vi.mock('$app/state', () => ({ page: { params: { username: 'u', workspace: 'ws' }, url: new URL('http://x/') } }));
vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({ workspaceStore: { canEditItem: () => true, currentMembership: null } }));
const view = vi.hoisted(() => ({ isMobile: true }));
vi.mock('#lib/stores/breakpoint.svelte.ts', () => ({ viewport: view }));
const app = vi.hoisted(() => ({ canHold: true, hold: vi.fn() }));
vi.mock('#lib/stores/padApp.svelte.ts', () => ({ padApp: app }));
const copy = vi.hoisted(() => vi.fn(async (_: string) => true));
vi.mock('#lib/utils/clipboard.ts', () => ({ copyToClipboard: copy }));

import ItemCard from './ItemCard.svelte';

const collection = { id: 'c1', name: 'Tasks', slug: 'tasks', schema: '{"fields":[]}', settings: '{}', prefix: 'TASK' } as unknown as Collection;
const item = {
	id: 'i1', slug: 'paint', title: 'Paint', content: '', fields: '{}', tags: '[]',
	collection_prefix: 'TASK', item_number: 7, created_at: '2026-01-01T00:00:00Z',
} as unknown as Item;

const touch = (type: string, el: Element, x = 0) =>
	el.dispatchEvent(new PointerEvent(type, { bubbles: true, pointerType: 'touch', clientX: x }));
const title = () => screen.getByRole('link', { name: 'Paint' });
async function hold(el: Element) {
	touch('pointerdown', el);
	vi.advanceTimersByTime(500);
	await tick();
}

beforeEach(() => {
	vi.useFakeTimers();
	view.isMobile = true;
	app.canHold = true;
	vi.clearAllMocks();
});
afterEach(() => {
	cleanup();
	vi.useRealTimers();
	delete (navigator as { share?: unknown }).share;
});

it('opens the menu, tells the app at once, and does not open the item as the finger lifts', async () => {
	const onItemOpen = vi.fn();
	render(ItemCard, { item, collection, onItemOpen });
	touch('pointerdown', title());
	expect(app.hold).toHaveBeenCalledTimes(1);
	vi.advanceTimersByTime(500);
	await tick();
	expect(screen.getByRole('menu', { name: 'Actions for Paint' })).toBeInTheDocument();
	touch('pointerup', title());
	await fireEvent.click(title(), { detail: 1 });
	expect(onItemOpen).not.toHaveBeenCalled();
	expect(screen.getByRole('menu')).toBeInTheDocument();
});

it('opens from any part of the card, and the control under the finger does not act', async () => {
	const openStatus = { ...collection, schema: '{"fields":[{"key":"status","label":"Status","type":"select","options":["open","done"]}]}' };
	render(ItemCard, { item: { ...item, fields: '{"status":"open"}' }, collection: openStatus, statusOptions: ['open', 'done'], onStatusClick: vi.fn() });
	const chip = screen.getByTitle(/status/i);
	await hold(chip);
	touch('pointerup', chip);
	await fireEvent.click(chip, { detail: 1 });
	expect(screen.getByRole('menu', { name: 'Actions for Paint' })).toBeInTheDocument();
	expect(chip).toHaveAttribute('aria-expanded', 'false');
});

it('leaves a tap and a scroll as they were', async () => {
	const onItemOpen = vi.fn();
	render(ItemCard, { item, collection, onItemOpen });
	touch('pointerdown', title());
	touch('pointermove', title(), 20);
	vi.advanceTimersByTime(600);
	await tick();
	expect(screen.queryByRole('menu')).toBeNull();
	touch('pointerdown', title());
	touch('pointerup', title());
	await fireEvent.click(title(), { detail: 1 });
	expect(onItemOpen).toHaveBeenCalledTimes(1);
});

it.each([
	['at desktop width', () => (view.isMobile = false)],
	['in an app that opens a menu of its own', () => (app.canHold = false)],
])('does nothing %s', async (_, set) => {
	set();
	render(ItemCard, { item, collection });
	await hold(title());
	expect(app.hold).not.toHaveBeenCalled();
	expect(screen.queryByRole('menu')).toBeNull();
});

it('copies the link, and shares it where the phone can', async () => {
	render(ItemCard, { item, collection });
	await hold(title());
	expect(screen.queryByRole('menuitem', { name: /Share link/ })).toBeNull();
	await fireEvent.click(screen.getByRole('menuitem', { name: /Copy link/ }));
	expect(copy).toHaveBeenCalledWith(`${location.origin}/u/ws/tasks/TASK-7`);
	cleanup();
	const share = vi.fn(async () => {});
	Object.defineProperty(navigator, 'share', { configurable: true, value: share });
	render(ItemCard, { item, collection });
	await hold(title());
	await fireEvent.click(screen.getByRole('menuitem', { name: /Share link/ }));
	expect(share).toHaveBeenCalledWith({ title: 'Paint', url: `${location.origin}/u/ws/tasks/TASK-7` });
});
