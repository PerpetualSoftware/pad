import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { cleanup, render } from '@testing-library/svelte';
import { flushSync } from 'svelte';
import { Editor } from '@tiptap/core';
import StarterKit from '@tiptap/starter-kit';
import { toastStore } from '#lib/stores/toast.svelte.ts';
import { SafeLink, SAFE_LINK_OPTIONS } from './extensions/safeLink';
import EditorLinkPopover from './EditorLinkPopover.svelte';

let editor: Editor;
let remove: HTMLElement;

beforeEach(() => {
	editor = new Editor({
		element: document.createElement('div'),
		content: '<p>See <a href="/docs" title="Docs">this</a> here</p>',
		extensions: [StarterKit.configure({ link: false }), SafeLink.configure(SAFE_LINK_OPTIONS)],
	});
	vi.spyOn(editor.view, 'coordsAtPos').mockReturnValue({ left: 20, top: 10, right: 60, bottom: 30 });
	const popover = render(EditorLinkPopover, { editor });
	flushSync(() => editor.commands.setTextSelection(6));
	remove = popover.getByRole('button', { name: 'Remove link' });
});

afterEach(() => {
	toastStore.clearAll();
	cleanup();
	editor.destroy();
	vi.restoreAllMocks();
});

it('offers Undo for ten seconds and restores the link through the toast action', () => {
	const original = editor.getJSON();
	remove.click();
	expect(editor.getHTML()).toBe('<p>See this here</p>');
	expect(toastStore.toasts).toMatchObject([{
		message: 'Link removed', type: 'success', duration: 10000, action: { label: 'Undo' },
	}]);
	toastStore.toasts[0].action!.onAction();
	expect(editor.getJSON()).toEqual(original);
});

it('returns focus to the editor after Remove', async () => {
	const focus = vi.spyOn(editor.view, 'focus');
	remove.click();
	await vi.waitFor(() => expect(focus).toHaveBeenCalled());
});

it('shows no toast when the link is already gone', () => {
	editor.commands.unsetLink();
	remove.click();
	expect(toastStore.toasts).toHaveLength(0);
});

it('reports a conflict through the toast store', () => {
	remove.click();
	editor.view.dispatch(editor.state.tr.delete(6, 7));
	toastStore.toasts[0].action!.onAction();
	expect(toastStore.toasts.at(-1)).toMatchObject({
		type: 'error', message: "Couldn't restore the link: the text has changed.",
	});
});

it('stops tracking when the toast is dismissed', () => {
	const on = vi.spyOn(editor, 'on');
	const off = vi.spyOn(editor, 'off');
	flushSync(() => remove.click());
	const listener = on.mock.calls.find(([event]) => event === 'transaction')![1];
	flushSync(() => toastStore.dismiss(toastStore.toasts[0].id));
	expect(off).toHaveBeenCalledWith('transaction', listener);
});
