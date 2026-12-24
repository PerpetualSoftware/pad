// Escape closes each desktop popup wherever focus is, one layer for each press.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render, screen } from '@testing-library/svelte';
import { createRawSnippet, flushSync, tick } from 'svelte';
import { Editor } from '@tiptap/core';
import StarterKit from '@tiptap/starter-kit';

vi.mock('$app/navigation', () => ({ goto: vi.fn(), afterNavigate: vi.fn(), beforeNavigate: vi.fn() }));
vi.mock('#lib/api/client.ts', () => ({
	PadApiError: class extends Error {},
	api: { workspaces: { tabs: { list: vi.fn() }, listDeleted: vi.fn(async () => []) }, collections: {}, sessions: { list: vi.fn(async () => []) } }
}));
vi.mock('#lib/stores/pendingInvitations.svelte.ts', () => ({ pendingInvitations: { count: 0, invitations: [], refresh: vi.fn(async () => {}) } }));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: { workspaces: [], current: null, loadAll: vi.fn(async () => {}), canEditCollection: () => true }
}));

import EmojiPickerButton from './EmojiPickerButton.svelte';
import Menu from './Menu.svelte';
import QuickActionsMenu from './QuickActionsMenu.svelte';
import ReactionPicker from '#lib/components/timeline/ReactionPicker.svelte';
import FieldEditor from '#lib/components/fields/FieldEditor.svelte';
import WorkspaceSwitcher from '#lib/components/layout/WorkspaceSwitcher.svelte';
import { BlockDragHandle } from '#lib/components/editor/block-drag-handle.ts';
import { hasForeignEscapeOwner, __resetViewerBackdropForTests } from '#lib/a11y/viewerBackdrop.ts';
import { isTextEntryTarget } from '#lib/a11y/textEntryTarget.ts';
import { ESCAPE_PRIORITY, pushEscapeHandler, runTopEscape, topEscapePriority, _resetEscapeStackForTests } from '#lib/stores/escapeStack.ts';
import type { Collection } from '#lib/types/index.ts';

// jsdom has no layout to scroll.
Element.prototype.scrollIntoView ??= () => {};

const pane = vi.fn(() => true);
const windowEscape = vi.fn();
let editor: Editor | undefined;

/** A route's driver: skips text fields and foreign owners, then runs the stack. */
function route(e: KeyboardEvent) {
	if (e.key !== 'Escape' || isTextEntryTarget(e.target as HTMLElement) || hasForeignEscapeOwner() || e.repeat) return;
	if (runTopEscape(e)) e.preventDefault();
}
const listen = (e: KeyboardEvent) => { if (e.key === 'Escape') windowEscape(); };

function escape(target: Element = document.body, repeat = false) {
	const event = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true, repeat });
	target.dispatchEvent(event);
	flushSync();
	return event;
}

const find = (selector: string) => document.querySelector<HTMLElement>(selector);
const blur = () => (document.activeElement as HTMLElement | null)?.blur();

beforeEach(() => {
	pane.mockClear();
	windowEscape.mockClear();
	_resetEscapeStackForTests();
	pushEscapeHandler(pane, ESCAPE_PRIORITY.pane);
	window.addEventListener('keydown', listen);
});
afterEach(() => {
	window.removeEventListener('keydown', listen);
	window.removeEventListener('keydown', route);
	editor?.destroy();
	editor = undefined;
	cleanup();
	__resetViewerBackdropForTests();
	document.body.innerHTML = '';
});

const field = (type: 'select' | 'multi_select') => ({
	field: { key: 'size', label: 'Size', type, options: ['small', 'large'] },
	value: type === 'select' ? 'small' : ['small'],
	onchange: vi.fn()
});

const item = createRawSnippet(() => ({ render: () => '<button role="menuitem">Rename</button>' }));

function mountMenu(props: { mode: 'anchored' | 'portal'; hover?: boolean; children?: typeof item }) {
	const trigger = document.body.appendChild(document.createElement('button'));
	trigger.className = 'menu-trigger';
	const onclose = vi.fn(() => void view.rerender({ open: false }));
	const view = render(Menu, { props: { open: false, onclose, trigger, children: item, ...props } });
	trigger.addEventListener('click', () => void view.rerender({ open: true }));
	return onclose;
}

function mountEditor() {
	const wrapper = document.body.appendChild(document.createElement('div'));
	editor = new Editor({ element: wrapper, extensions: [StarterKit, BlockDragHandle], content: '<p>alpha</p><p>bravo</p>' });
	// jsdom has no hover hit testing, so the selection shows the handle.
	wrapper.click();
	editor.commands.setTextSelection(3);
}

const blockMenu = () => {
	const menu = find('.block-context-menu');
	return menu && menu.style.display !== 'none' ? menu : null;
};

function pressHandle() {
	find('.block-drag-handle')!.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }));
	window.dispatchEvent(new MouseEvent('mouseup'));
}

interface Popup {
	name: string;
	mount(): void;
	trigger: string;
	panel: () => HTMLElement | null;
	open?: () => void;
	/** Where focus goes on close; the trigger unless set. */
	keepsFocus?: boolean;
}

const popups: Popup[] = [
	{ name: 'the emoji dropdown', mount: () => render(EmojiPickerButton, { props: { value: '' } }), trigger: '.emoji-picker-button .trigger', panel: () => find('.epb-dropdown') },
	{ name: 'the reaction popover', mount: () => render(ReactionPicker, { props: { onSelect: vi.fn() } }), trigger: '.reaction-picker .trigger', panel: () => find('.popover') },
	{ name: 'a select dropdown', mount: () => render(FieldEditor, { props: field('select') }), trigger: '.select-trigger', panel: () => find('.select-dropdown') },
	{ name: 'a multi-select dropdown', mount: () => render(FieldEditor, { props: field('multi_select') }), trigger: '.select-trigger', panel: () => find('.select-dropdown') },
	{ name: 'the workspace switcher', mount: () => render(WorkspaceSwitcher, { props: { mobile: false } }), trigger: '.switcher .current', panel: () => find('.desktop-dropdown') },
	{ name: 'an anchored menu', mount: () => mountMenu({ mode: 'anchored' }), trigger: '.menu-trigger', panel: () => find('.menu-panel') },
	{ name: 'a portaled menu', mount: () => mountMenu({ mode: 'portal' }), trigger: '.menu-trigger', panel: () => find('.menu-panel') },
	{ name: 'a hover menu', mount: () => mountMenu({ mode: 'portal', hover: true }), trigger: '.menu-trigger', panel: () => find('.menu-panel'), keepsFocus: true },
	{ name: 'the block menu', mount: mountEditor, trigger: '.block-drag-handle', panel: blockMenu, open: pressHandle, keepsFocus: true }
];

describe.each(popups)('$name', ({ mount, trigger, panel, open, keepsFocus }) => {
	const button = () => find(trigger)!;
	async function show() {
		if (open) open();
		else button().click();
		await tick();
		await tick();
		flushSync();
		expect(panel()).not.toBeNull();
	}

	describe.each([[true], [false]])('with a route that runs the stack: %s', (driven) => {
		beforeEach(async () => {
			if (driven) window.addEventListener('keydown', route);
			mount();
			flushSync();
			await show();
		});

		it('closes with focus on the page body, and only it', async () => {
			blur();
			expect(document.activeElement).toBe(document.body);
			expect(escape().defaultPrevented).toBe(true);
			await tick();
			expect(panel()).toBeNull();
			expect(pane).not.toHaveBeenCalled();
			expect(windowEscape).not.toHaveBeenCalled();
			expect(document.activeElement).toBe(keepsFocus ? document.body : button());
			escape();
			expect(pane).toHaveBeenCalledTimes(driven ? 1 : 0);
			expect(windowEscape).toHaveBeenCalledTimes(1);
		});

		it('closes with focus on its trigger, and only it', async () => {
			button().focus();
			escape(button());
			await tick();
			expect(panel()).toBeNull();
			expect(pane).not.toHaveBeenCalled();
			expect(windowEscape).not.toHaveBeenCalled();
		});

		it('ignores a held key, which closes nothing under it either', async () => {
			blur();
			escape(document.body, true);
			await tick();
			expect(panel()).not.toBeNull();
			expect(pane).not.toHaveBeenCalled();
			expect(windowEscape).not.toHaveBeenCalled();
		});
	});

	it('leaves Escape alone once it is closed another way', async () => {
		mount();
		flushSync();
		await show();
		cleanup();
		editor?.destroy();
		editor = undefined;
		expect(topEscapePriority()).toBe(ESCAPE_PRIORITY.pane);
		expect(escape().defaultPrevented).toBe(false);
	});
});

describe('the block menu', () => {
	it('keeps one registration across show, hide and destroy', () => {
		mountEditor();
		const only = () => topEscapePriority() === ESCAPE_PRIORITY.pane;
		for (let i = 0; i < 3; i++) {
			pressHandle();
			expect(blockMenu()).not.toBeNull();
			expect(only()).toBe(false);
			pressHandle();
			expect(blockMenu()).toBeNull();
			expect(only()).toBe(true);
		}
		pressHandle();
		find('.block-menu-backdrop')!.click();
		expect(only()).toBe(true);
		pressHandle();
		editor!.destroy();
		expect(only()).toBe(true);
	});

	it('does not put focus back in the editor', () => {
		mountEditor();
		editor!.view.dom.focus();
		const focus = vi.spyOn(editor!.view.dom, 'focus');
		pressHandle();
		escape();
		expect(blockMenu()).toBeNull();
		expect(focus).not.toHaveBeenCalled();
		expect(document.activeElement).toBe(document.body);
	});
});

describe('a menu that holds a text field', () => {
	const withInput = createRawSnippet(() => ({ render: () => '<div><input class="own" /><button role="menuitem">Rename</button></div>' }));
	let onclose: ReturnType<typeof mountMenu>;
	beforeEach(async () => {
		window.addEventListener('keydown', route);
		onclose = mountMenu({ mode: 'portal', children: withInput });
		find('.menu-trigger')!.click();
		await tick();
		await tick();
		find('.own')!.focus();
	});

	it('leaves Escape to the field that uses it', () => {
		const used = vi.fn((e: KeyboardEvent) => e.stopPropagation());
		find('.own')!.addEventListener('keydown', used);
		escape(find('.own')!);
		expect(used).toHaveBeenCalledTimes(1);
		expect(onclose).not.toHaveBeenCalled();
		expect(pane).not.toHaveBeenCalled();
	});

	it('closes from a field that does not', () => {
		escape(find('.own')!);
		expect(onclose).toHaveBeenCalledTimes(1);
		expect(pane).not.toHaveBeenCalled();
		expect(windowEscape).not.toHaveBeenCalled();
		expect(document.activeElement).toBe(find('.menu-trigger'));
	});
});

it.each([
	['the page body', () => document.body],
	['the emoji button', () => find('.emoji-picker-button .trigger')!],
	['the label field beside it', () => find('.qa-label-input')!]
])('the emoji dropdown closes before the quick actions menu around it, with focus on %s', async (_, from) => {
	window.addEventListener('keydown', route);
	const collection = { id: 'c1', slug: 'tasks', name: 'Tasks', settings: '{}', schema: '{"fields":[]}' } as unknown as Collection;
	render(QuickActionsMenu, { props: { actions: [], collection, scope: 'collection', wsSlug: 'ws', canEdit: true } });
	find('.trigger-btn')!.click();
	await tick();
	screen.getByRole('menuitem', { name: /New quick action/ }).click();
	await tick();
	await tick();
	find('.emoji-picker-button .trigger')!.click();
	await tick();
	const target = from();
	if (target === document.body) blur();
	else target.focus();
	escape(target);
	await tick();
	expect(find('.epb-dropdown')).toBeNull();
	expect(find('.menu-panel')).not.toBeNull();
	expect(document.activeElement).toBe(find('.emoji-picker-button .trigger'));
	escape(document.activeElement!);
	await tick();
	expect(find('.menu-panel')).toBeNull();
	expect(document.activeElement).toBe(find('.trigger-btn'));
	expect(pane).not.toHaveBeenCalled();
	escape();
	expect(pane).toHaveBeenCalledTimes(1);
});
