// Escape closes the lane menu and the relation filter picker wherever focus is,
// one layer for each press.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render } from '@testing-library/svelte';
import { flushSync, tick } from 'svelte';
import type { Collection, Item } from '#lib/types/index.ts';

vi.mock('#lib/stores/localIndex.svelte.ts', () => ({
	localIndex: {
		findByIdOrSlug: () => null,
		getByCollection: () => [],
		bootstrapStateFor: () => 'ready',
		pendingResyncFor: () => false
	}
}));
vi.mock('#lib/stores/collections.svelte.ts', () => ({ collectionStore: { collections: [{ slug: 'colors', name: 'Colors' }] } }));

import LaneActionsMenu from './LaneActionsMenu.svelte';
import FilterBar from './FilterBar.svelte';
import { acquire, hasForeignEscapeOwner, __resetViewerBackdropForTests } from '#lib/a11y/viewerBackdrop.ts';
import { isTextEntryTarget } from '#lib/a11y/textEntryTarget.ts';
import { ESCAPE_PRIORITY, pushEscapeHandler, runTopEscape, _resetEscapeStackForTests } from '#lib/stores/escapeStack.ts';

const collection = {
	id: 'c1', slug: 'tasks', name: 'Tasks', settings: '{}',
	schema: JSON.stringify({ fields: [{ key: 'color', label: 'Color', type: 'relation', collection: 'colors' }] })
} as unknown as Collection;

const pane = vi.fn(() => true);
const windowEscape = vi.fn();

/** A route's driver: skips text fields and foreign owners, then runs the stack. */
function route(e: KeyboardEvent) {
	if (e.key !== 'Escape') return;
	windowEscape();
	if (isTextEntryTarget(e.target as HTMLElement) || hasForeignEscapeOwner() || e.repeat) return;
	if (runTopEscape(e)) e.preventDefault();
}

function escape(target: Element = document.body, repeat = false) {
	target.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true, repeat }));
	flushSync();
}

beforeEach(() => {
	pane.mockClear();
	windowEscape.mockClear();
	_resetEscapeStackForTests();
	pushEscapeHandler(pane, ESCAPE_PRIORITY.pane);
});
afterEach(() => {
	window.removeEventListener('keydown', route);
	cleanup();
	__resetViewerBackdropForTests();
	document.body.innerHTML = '';
});

describe.each([[true], [false]])('the lane menu, with a route that runs the stack: %s', (driven) => {
	let onClose: ReturnType<typeof vi.fn<() => void>>;
	let trigger: HTMLButtonElement;
	let unmount: () => void;

	beforeEach(() => {
		if (driven) window.addEventListener('keydown', route);
		// The host's markup: a wrapper around the trigger and the menu.
		const wrap = document.body.appendChild(document.createElement('div'));
		trigger = wrap.appendChild(document.createElement('button'));
		trigger.setAttribute('aria-haspopup', 'menu');
		onClose = vi.fn(() => unmount());
		({ unmount } = render(LaneActionsMenu, {
			target: wrap,
			props: {
				items: [{ id: 'i1', fields: '{}', tags: '[]' } as unknown as Item],
				groupValue: 'open', groupField: 'status', collection, filtered: false, members: [], tagSuggestions: [],
				onClose, onTag: () => {}
			}
		}));
		flushSync();
	});

	it('closes with focus on the page body, and only it', () => {
		escape();
		expect(onClose).toHaveBeenCalledTimes(1);
		expect(pane).not.toHaveBeenCalled();
		expect(windowEscape).not.toHaveBeenCalled();
		expect(document.activeElement).toBe(trigger);
		window.addEventListener('keydown', route);
		escape();
		expect(onClose).toHaveBeenCalledTimes(1);
		expect(pane).toHaveBeenCalledTimes(1);
	});

	it('closes with focus on the trigger', () => {
		trigger.focus();
		escape(trigger);
		expect(onClose).toHaveBeenCalledTimes(1);
	});

	it('closes from the tag box, and nothing else closes', async () => {
		[...document.querySelectorAll<HTMLElement>('[role="menuitem"]')].find((el) => el.textContent?.includes('Tag all'))!.click();
		await tick();
		const input = document.querySelector('input')!;
		input.focus();
		escape(input);
		expect(onClose).toHaveBeenCalledTimes(1);
		expect(pane).not.toHaveBeenCalled();
		expect(windowEscape).not.toHaveBeenCalled();
	});

	it('ignores a held key, which closes nothing under it either', () => {
		escape(document.body, true);
		expect(onClose).not.toHaveBeenCalled();
		expect(pane).not.toHaveBeenCalled();
	});

	it('stands down for a native modal and for the attachment viewer', () => {
		const modal = document.body.appendChild(document.createElement('dialog'));
		// jsdom has no top layer, so no element matches :modal by itself.
		const query = document.querySelector.bind(document);
		const spy = vi.spyOn(document, 'querySelector').mockImplementation((s: string) => (s === 'dialog:modal' ? modal : query(s)));
		escape();
		expect(onClose).not.toHaveBeenCalled();
		spy.mockRestore();
		modal.remove();

		const viewer = document.body.appendChild(document.createElement('div'));
		viewer.className = 'attachment-viewer';
		viewer.setAttribute('role', 'dialog');
		const release = acquire(viewer);
		const closeViewer = vi.fn(() => true);
		const drop = pushEscapeHandler(closeViewer, ESCAPE_PRIORITY.viewer);
		escape();
		expect(onClose).not.toHaveBeenCalled();
		expect(closeViewer).toHaveBeenCalledTimes(driven ? 1 : 0);
		drop();
		void release;
	});
});

describe('the relation filter picker', () => {
	const picker = () => document.querySelector('.relation-filter-picker');
	const box = () => picker()!.querySelector('input')!;
	const trigger = () => document.querySelector<HTMLElement>('.relation-filter-trigger')!;

	beforeEach(async () => {
		window.addEventListener('keydown', route);
		render(FilterBar, {
			props: { collection, activeFilters: {}, searchQuery: '', onFilterChange: vi.fn(), onSearchChange: vi.fn(), wsSlug: 'ws' }
		});
		trigger().click();
		await tick();
		expect(picker()).not.toBeNull();
	});

	it('closes from its empty search box and returns focus to the trigger', () => {
		escape(box());
		expect(picker()).toBeNull();
		expect(document.activeElement).toBe(trigger());
		expect(pane).not.toHaveBeenCalled();
	});

	it('clears a typed search first, then closes', async () => {
		const input = box();
		input.value = 'red';
		input.dispatchEvent(new Event('input', { bubbles: true }));
		flushSync();
		escape(input);
		expect(picker()).not.toBeNull();
		expect(input.value).toBe('');
		escape(input, true);
		expect(picker(), 'a held key stops at the first layer').not.toBeNull();
		escape(input);
		expect(picker()).toBeNull();
	});

	it.each([
		['its trigger', () => trigger()],
		['the page body', () => document.body],
		['another text field', () => document.querySelector('.search-input')!]
	])('closes with focus on %s, one layer for one press', (_, from) => {
		escape(from());
		expect(picker()).toBeNull();
		expect(pane).not.toHaveBeenCalled();
		escape();
		expect(pane).toHaveBeenCalledTimes(1);
	});

	it('leaves Escape to a sheet opened over it', () => {
		const sheet = document.body.appendChild(document.createElement('div'));
		sheet.setAttribute('role', 'dialog');
		escape();
		expect(picker()).not.toBeNull();
	});
});
