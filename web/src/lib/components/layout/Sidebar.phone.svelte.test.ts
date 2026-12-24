// BUG-5292: a phone has no sidebar, but quick-add lives in the same component and
// works there, also across a change of width.
import { afterAll, afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render } from '@testing-library/svelte';
import { flushSync, tick } from 'svelte';

// The width is read when the breakpoint module loads, so the stub comes before any import.
const width = vi.hoisted(() => {
	const real = globalThis.matchMedia;
	const state = { real, phone: true, listeners: [] as ((e: { matches: boolean }) => void)[] };
	globalThis.matchMedia = ((media: string) => {
		const chrome = media === '(max-width: 768px)';
		return {
			get matches() { return chrome && state.phone; },
			media,
			onchange: null,
			addEventListener: (_: string, fn: (e: { matches: boolean }) => void) => { if (chrome) state.listeners.push(fn); },
			removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false
		};
	}) as unknown as typeof globalThis.matchMedia;
	return state;
});
afterAll(() => {
	globalThis.matchMedia = width.real;
});

const api = vi.hoisted(() => ({
	health: vi.fn(async () => ({ version: 'dev', commit: 'abcdef0' })),
	collections: { list: vi.fn(async () => []), update: vi.fn(async () => ({})) },
	items: { create: vi.fn(async (..._: unknown[]) => ({ id: 'i1', slug: 'a-title', item_number: 1 })) }
}));
vi.mock('#lib/api/client.ts', () => ({ api, isPlanLimitError: () => false, planLimitMessage: () => '' }));
vi.mock('$app/navigation', () => ({ goto: vi.fn(), afterNavigate: vi.fn(), beforeNavigate: vi.fn() }));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: {
		current: { slug: 'ws', owner_username: 'u', is_guest: false },
		canEditCollection: () => true,
		membershipKnown: true,
		isOwner: true
	}
}));
vi.mock('#lib/stores/collections.svelte.ts', async () => await import('./sidebarQuickAdd.fixture.svelte'));

import { page } from '$app/state';
import Sidebar from './Sidebar.svelte';
import { uiStore } from '#lib/stores/ui.svelte.ts';

const aside = () => document.querySelector<HTMLElement>('aside.sidebar');
const titleBox = () => document.querySelector<HTMLTextAreaElement>('textarea.quick-add-input');

async function settle() {
	for (let i = 0; i < 5; i++) await tick();
	flushSync();
}
/** Each listener runs in its own task in a browser, so effects run between them. */
async function setPhone(phone: boolean) {
	width.phone = phone;
	for (const fn of width.listeners) {
		fn({ matches: phone });
		await settle();
	}
}
function touch(type: string, clientX: number) {
	const e = new Event(type, { bubbles: true, cancelable: true });
	Object.defineProperty(e, 'touches', { value: [{ clientX, clientY: 300 }] });
	document.body.dispatchEvent(e);
}

beforeEach(async () => {
	page.params = { username: 'u', workspace: 'ws' };
	page.url = new URL('http://localhost/u/ws');
	api.health.mockClear();
	api.items.create.mockClear();
	await setPhone(true);
	render(Sidebar);
	await settle();
	expect(uiStore.isMobile).toBe(true);
});
afterEach(cleanup);

describe('on a phone', () => {
	it('renders no sidebar and does not ask for the version it would show', () => {
		expect(aside()).toBeNull();
		expect(document.querySelector('.backdrop')).toBeNull();
		expect(api.health).not.toHaveBeenCalled();
	});

	it('a swipe from the left edge opens nothing', async () => {
		touch('touchstart', 4);
		touch('touchmove', 40);
		touch('touchmove', 160);
		touch('touchend', 160);
		await settle();
		expect(uiStore.sidebarOpen).toBe(false);
		expect(aside()).toBeNull();
	});

	it('quick-add opens and creates the item', async () => {
		uiStore.requestQuickAdd('tasks');
		await settle();
		await fireEvent.input(titleBox()!, { target: { value: 'A title' } });
		await fireEvent.keyDown(titleBox()!, { key: 'Enter' });
		await settle();
		expect(api.items.create).toHaveBeenCalledTimes(1);
		expect(api.items.create.mock.calls[0]).toEqual(['ws', 'tasks', expect.objectContaining({ title: 'A title' })]);
		expect(titleBox()!.value).toBe('');
	});
});

describe('when the width crosses the phone breakpoint', () => {
	it('shows the sidebar open on a desktop, each time', async () => {
		for (let i = 0; i < 2; i++) {
			await setPhone(false);
			expect(aside()).not.toBeNull();
			expect(aside()!.classList.contains('collapsed')).toBe(false);
			expect(aside()!.textContent).toContain('Tasks');
			expect(aside()!.textContent).toContain('dev (abcdef0)');
			await setPhone(true);
			expect(aside()).toBeNull();
		}
	});

	it('keeps an open quick-add and its text', async () => {
		await setPhone(false);
		uiStore.requestQuickAdd('tasks');
		await settle();
		await fireEvent.input(titleBox()!, { target: { value: 'Half a title' } });
		const box = titleBox();
		await setPhone(true);
		expect(titleBox()).toBe(box);
		await setPhone(false);
		expect(titleBox()).toBe(box);
		expect(box!.value).toBe('Half a title');
	});

	it('keeps the list, out of sight, until a drag in progress ends', async () => {
		await setPhone(false);
		const list = document.querySelector<HTMLElement>('.nav-section')!;
		const items = [{ id: 'c1', slug: 'tasks', name: 'Tasks', icon: '✅', sort_order: 0 }];
		list.dispatchEvent(new CustomEvent('consider', { detail: { items, info: {} } }));
		await setPhone(true);
		expect(document.querySelector('.nav-section')).toBe(list);
		expect(aside()!.classList.contains('collapsed')).toBe(true);
		expect(aside()!.inert).toBe(true);
		list.dispatchEvent(new CustomEvent('finalize', { detail: { items, info: {} } }));
		await settle();
		expect(aside()).toBeNull();
	});
});
