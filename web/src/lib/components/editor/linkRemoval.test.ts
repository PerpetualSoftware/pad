// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest';
import { Editor } from '@tiptap/core';
import StarterKit from '@tiptap/starter-kit';
import Collaboration from '@tiptap/extension-collaboration';
import { yUndoPluginKey } from '@tiptap/y-tiptap';
import * as Y from 'yjs';
import { SafeLink, SAFE_LINK_OPTIONS } from './extensions/safeLink';
import { removeLink } from './linkRemoval';

const changed = "Couldn't restore the link: the text has changed.";
const closed = "Couldn't restore the link: the editor is closed or read-only.";
const link = '<a href="https://example.org" title="Example" rel="author" target="_self" class="sample">link</a>';
const content = `<p>See ${link} here</p>`; // "link" spans [5, 9).
const editors: Editor[] = [];
const docs: Y.Doc[] = [];

function createEditor(doc?: Y.Doc) {
	const editor = new Editor({
		element: document.createElement('div'),
		extensions: [
			StarterKit.configure({ link: false, undoRedo: doc ? false : {} }),
			SafeLink.configure(SAFE_LINK_OPTIONS),
			...(doc ? [Collaboration.configure({ document: doc })] : []),
		],
	});
	editors.push(editor);
	return editor;
}

function setup(html = content, doc?: Y.Doc) {
	const editor = createEditor(doc);
	editor.commands.setContent(html);
	editor.commands.setTextSelection(6);
	return editor;
}

afterEach(() => {
	for (const editor of editors.splice(0)) editor.destroy();
	for (const doc of docs.splice(0)) doc.destroy();
	vi.restoreAllMocks();
});

it('restores every link attribute without moving the selection or focusing the editor', () => {
	const editor = setup();
	const original = editor.getJSON();
	const removal = removeLink(editor)!;
	expect(editor.getHTML()).toBe('<p>See link here</p>');
	editor.commands.setTextSelection({ from: 10, to: 12 });
	const selection = editor.state.selection;
	const focus = vi.spyOn(editor.view, 'focus');
	expect(removal.undo()).toBeUndefined();
	expect(editor.getJSON()).toEqual(original);
	expect(editor.state.selection.eq(selection)).toBe(true);
	expect(focus).not.toHaveBeenCalled();
});

it('spans mixed bold text and leaves an adjacent link alone', () => {
	const editor = setup(`<p>See ${link.replace('link', 'li<strong>nk</strong>')}<a href="/other">next</a></p>`);
	const original = editor.getJSON();
	const removal = removeLink(editor)!;
	expect(editor.state.doc.rangeHasMark(5, 9, editor.schema.marks.link)).toBe(false);
	expect(editor.state.doc.rangeHasMark(9, 13, editor.schema.marks.link)).toBe(true);
	expect(removal.undo()).toBeUndefined();
	expect(editor.getJSON()).toEqual(original);
});

it.each([2, 5, 9])('excludes text inserted outside the link at %i', pos => {
	const editor = setup();
	const removal = removeLink(editor)!;
	editor.view.dispatch(editor.state.tr.insertText('!', pos));
	expect(removal.undo()).toBeUndefined();
	expect(editor.view.dom.querySelector('a')?.textContent).toBe('link');
});

it.each(['insertion', 'deletion', 'different link', 'inline code'])('refuses a conflicting %s without partial changes', change => {
	const editor = setup();
	const removal = removeLink(editor)!;
	const tr = editor.state.tr;
	if (change === 'insertion') tr.insertText('!', 7);
	if (change === 'deletion') tr.delete(5, 9);
	if (change === 'different link') tr.addMark(7, 8, editor.schema.marks.link.create({ href: '/other' }));
	if (change === 'inline code') tr.addMark(7, 8, editor.schema.marks.code.create());
	editor.view.dispatch(tr);
	const before = editor.state;
	expect(removal.undo()).toBe(changed);
	expect(editor.state).toBe(before);
});

it.each(['local', 'Yjs'])('does nothing if %s undo already restored the link', mode => {
	const doc = mode === 'Yjs' ? new Y.Doc() : undefined;
	if (doc) docs.push(doc);
	const editor = setup(content, doc);
	yUndoPluginKey.getState(editor.state)?.undoManager.stopCapturing();
	const original = editor.getJSON();
	const removal = removeLink(editor)!;
	editor.commands.undo();
	expect(editor.getJSON()).toEqual(original);
	const before = editor.state;
	expect(removal.undo()).toBeUndefined();
	expect(editor.state).toBe(before);
});

it('refuses a read-only editor', () => {
	const editor = setup();
	const removal = removeLink(editor)!;
	editor.setEditable(false);
	expect(removal.undo()).toBe(closed);
	expect(editor.getHTML()).toBe('<p>See link here</p>');
});

it.each(['undo', 'dispose', 'destroy'] as const)('detaches the transaction listener on %s', action => {
	const editor = setup();
	const on = vi.spyOn(editor, 'on');
	const off = vi.spyOn(editor, 'off');
	const removal = removeLink(editor)!;
	const listener = on.mock.calls.find(([event]) => event === 'transaction')![1];
	if (action === 'destroy') editor.destroy();
	else removal[action]();
	expect(off).toHaveBeenCalledWith('transaction', listener);
	if (action === 'destroy') expect(removal.undo()).toBe(closed);
});

it.each([2, 5, 9, 7])('resolves the removed link after a peer inserts at %i', pos => {
	const local = new Y.Doc();
	const peer = new Y.Doc();
	docs.push(local, peer);
	const editor = setup(content, local);
	Y.applyUpdate(peer, Y.encodeStateAsUpdate(local));
	const other = createEditor(peer);
	const removal = removeLink(editor)!;
	Y.applyUpdate(peer, Y.encodeStateAsUpdate(local));
	expect(other.getHTML()).toBe('<p>See link here</p>');
	other.view.dispatch(other.state.tr.insertText('!', pos));
	Y.applyUpdate(local, Y.encodeStateAsUpdate(peer));
	expect(editor.getText()).toBe(other.getText());
	if (pos === 7) {
		expect(removal.undo()).toBe(changed);
		expect(editor.getHTML()).toBe('<p>See li!nk here</p>');
	} else {
		expect(removal.undo()).toBeUndefined();
		expect(editor.view.dom.querySelector('a')?.textContent).toBe('link');
	}
});

it('does not relink a matching neighbor when a one-character link disappears in Yjs', () => {
	const doc = new Y.Doc();
	docs.push(doc);
	const editor = setup('<p>See xx<a href="/other">x</a> here</p>', doc);
	editor.commands.setTextSelection(7);
	const removal = removeLink(editor)!;
	editor.view.dispatch(editor.state.tr.delete(7, 8));
	expect(removal.undo()).toBe(changed);
	expect(editor.getHTML()).toBe('<p>See xx here</p>');
});
