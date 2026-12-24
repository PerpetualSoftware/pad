import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest';
import { cleanup, render, screen } from '@testing-library/svelte';
import { tick } from 'svelte';

const h = vi.hoisted(() => ({ mobile: false }));
vi.mock('#lib/stores/breakpoint.svelte.ts', () => ({ MOBILE_MEDIA_QUERY: '(max-width: 768px)', viewport: { get isMobile() { return h.mobile; } } }));

import NeedsRow from './NeedsRow.svelte';
import { _resetEscapeStackForTests } from '#lib/stores/escapeStack.ts';
import type { NeedsRow as Row } from '#lib/types/index.ts';

const row: Row = {
	workspace: { slug: 'northwind', name: 'Northwind', owner_username: 'dave' },
	item: { ref: 'TASK-7', title: 'Fix the thing', collection: 'Tasks', collection_slug: 'tasks', created_at: '2026-11-01T10:00:00Z', updated_at: '2026-11-01T10:00:00Z', path: '/dave/northwind/tasks/fix-the-thing', seq: 3 },
	why: { rule: 'asked', text: 'Asked you' },
	because: [],
	waiting_on: { kind: 'person', rule: 'asked' },
	waiting_since: '2026-11-12T10:00:00Z'
};

/** The Escapes that reach window with nothing having handled them. Listens before the row mounts. */
function unhandledEscapes() {
	const seen = { count: 0 };
	const listen = (e: KeyboardEvent) => { if (e.key === 'Escape' && !e.defaultPrevented) seen.count++; };
	window.addEventListener('keydown', listen);
	onTestFinished(() => window.removeEventListener('keydown', listen));
	return seen;
}

/** A row whose menu state is held here, as the page holds it. */
function mount(props: Record<string, unknown> = {}) {
	const onmenu = vi.fn((menuOpen: boolean) => void view.rerender({ menuOpen }));
	const view = render(NeedsRow, { row, view: 'active', ondismiss: vi.fn(), ondefer: vi.fn(), onrestore: vi.fn(), onmenu, ...props });
	return onmenu;
}

async function settle() {
	for (let i = 0; i < 3; i++) await tick();
}
async function press(el: HTMLElement) {
	el.focus();
	el.click();
	await settle();
}
async function escape() {
	(document.activeElement ?? document.body).dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }));
	await settle();
}
const menu = () => screen.queryByRole('group', { name: 'Defer until' });

beforeEach(() => {
	h.mobile = false;
	_resetEscapeStackForTests();
});
afterEach(cleanup);

describe('DeferMenu', () => {
	it.each(['the first choice', 'the date field'])('Escape from %s closes once, is consumed, and returns focus to the Defer button', async (from) => {
		const unhandled = unhandledEscapes();
		const onmenu = mount();
		const defer = screen.getByRole('button', { name: 'Defer' });
		await press(defer);
		if (from === 'the date field') screen.getByLabelText('Defer until date').focus();
		expect(menu()?.contains(document.activeElement)).toBe(true);
		onmenu.mockClear();

		await escape();
		expect(onmenu.mock.calls).toEqual([[false]]);
		expect(menu()).toBeNull();
		expect(unhandled.count).toBe(0);
		expect(document.activeElement).toBe(defer);

		await escape();
		expect(unhandled.count, 'with the menu closed the key is free again').toBe(1);
	});

	it('an outside press closes without moving focus', async () => {
		const onmenu = mount();
		const defer = screen.getByRole('button', { name: 'Defer' });
		await press(defer);
		onmenu.mockClear();
		const focus = vi.spyOn(defer, 'focus');
		const title = screen.getByRole('link', { name: 'Fix the thing' });
		title.focus();
		title.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }));
		await settle();
		expect(onmenu.mock.calls).toEqual([[false]]);
		expect(menu()).toBeNull();
		expect(focus).not.toHaveBeenCalled();
		expect(document.activeElement).toBe(title);
	});

	it('in the phone sheet, Escape closes the sheet once and the sheet returns focus', async () => {
		h.mobile = true;
		const unhandled = unhandledEscapes();
		const onmenu = mount({ compact: true });
		const more = screen.getByRole('button', { name: 'Actions TASK-7' });
		await press(more);
		await press(screen.getByRole('button', { name: 'Defer' }));
		expect(menu()).not.toBeNull();
		onmenu.mockClear();

		await escape();
		expect(onmenu.mock.calls).toEqual([[false]]);
		expect(screen.queryByRole('dialog')).toBeNull();
		expect(unhandled.count).toBe(0);
		expect(document.activeElement).toBe(more);
	});
});
