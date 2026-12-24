// Escape closes the slash menu and the link picker wherever focus is, and leaves focus there.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { mount, unmount, flushSync } from 'svelte';
import type { Editor as TiptapEditor } from '@tiptap/core';

vi.mock('#lib/stores/auth.svelte.ts', () => ({
	authStore: {
		userId: 'user-1',
		user: { id: 'user-1', role: 'member' },
		identityEpoch: 0,
		identityFence: () => () => true,
		onIdentityChange: () => () => {}
	}
}));
vi.mock('#lib/api/client.ts', () => ({
	api: {
		server: { capabilities: () => new Promise(() => {}) },
		attachments: { downloadUrl: () => '', transform: vi.fn(), upload: vi.fn() },
		items: { list: vi.fn(async () => []) }
	}
}));
vi.mock('#lib/stores/localIndex.svelte.ts', () => ({
	localIndex: {
		scopeEpochFor: () => 0,
		upsert: vi.fn(),
		getAll: () => [{ id: 'item-target', title: 'Project Plan', collection_slug: 'docs', collection_icon: '📄' }]
	}
}));

import Editor from './Editor.svelte';
import { page } from '$app/state';
import { ESCAPE_PRIORITY, pushEscapeHandler, topEscapePriority, _resetEscapeStackForTests } from '#lib/stores/escapeStack.ts';

let instance: ReturnType<typeof mount>;
let tiptap: TiptapEditor;
const windowEscape = vi.fn();
const onWindow = (e: KeyboardEvent) => { if (e.key === 'Escape') windowEscape(); };
const menu = () => document.querySelector('.slash-menu');

function key(name: string, target: Element, repeat = false) {
	target.dispatchEvent(new KeyboardEvent('keydown', { key: name, bubbles: true, cancelable: true, repeat }));
	flushSync();
}

beforeEach(() => {
	vi.useFakeTimers();
	_resetEscapeStackForTests();
	pushEscapeHandler(() => true, ESCAPE_PRIORITY.pane);
	windowEscape.mockClear();
	window.addEventListener('keydown', onWindow);
	(page as { params: Record<string, string> }).params = { workspace: 'ws' };
	const host = document.body.appendChild(document.createElement('div'));
	instance = mount(Editor, {
		target: host,
		props: { content: 'Hello', itemId: 'item-1', editable: true, onEditor: (e: TiptapEditor) => { tiptap = e; } }
	});
	flushSync();
	tiptap.view.coordsAtPos = () => ({ left: 20, right: 20, top: 100, bottom: 120 });
	tiptap.commands.focus('end', { scrollIntoView: false });
	vi.advanceTimersByTime(20);
	flushSync();
});
afterEach(async () => {
	window.removeEventListener('keydown', onWindow);
	await unmount(instance);
	document.body.innerHTML = '';
	vi.useRealTimers();
});

describe.each([
	['the slash menu', '/', '/'],
	['the link picker', '[', '[[']
])('%s', (_, typed, text) => {
	beforeEach(() => {
		if (text.length > 1) tiptap.commands.insertContent('[');
		key(typed, tiptap.view.dom);
		tiptap.commands.insertContent(typed);
		vi.advanceTimersByTime(20);
		flushSync();
		expect(menu()).not.toBeNull();
	});

	it('closes with focus on the page body, and leaves it there', () => {
		tiptap.view.dom.blur();
		expect(document.activeElement).toBe(document.body);
		key('Escape', document.body);
		expect(menu()).toBeNull();
		expect(windowEscape).not.toHaveBeenCalled();
		expect(document.activeElement).toBe(document.body);
		expect(topEscapePriority()).toBe(ESCAPE_PRIORITY.pane);
	});

	it('closes with focus in the editor, and only it', () => {
		key('Escape', tiptap.view.dom);
		expect(menu()).toBeNull();
		expect(windowEscape).not.toHaveBeenCalled();
		expect(document.activeElement).toBe(tiptap.view.dom);
	});

	it('ignores a held key, which closes nothing under it either', () => {
		key('Escape', document.body, true);
		expect(menu()).not.toBeNull();
		expect(windowEscape).not.toHaveBeenCalled();
	});
});
