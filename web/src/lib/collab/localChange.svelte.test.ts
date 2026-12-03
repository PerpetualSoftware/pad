import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import * as Y from 'yjs';
import { Editor, Extension } from '@tiptap/core';
import { Plugin, PluginKey } from '@tiptap/pm/state';
import Collaboration from '@tiptap/extension-collaboration';
import { headlessExtensions } from './materializer/headless';
import { isLocalDocChange } from './localChange';

describe('BUG-5006: local editor document changes', () => {
	let doc: Y.Doc;
	let editor: Editor;
	let changed: ReturnType<typeof vi.fn>;
	beforeEach(() => {
		doc = new Y.Doc();
		changed = vi.fn();
		editor = new Editor({
			element: document.createElement('div'),
			extensions: [...headlessExtensions(), Collaboration.configure({ document: doc, field: 'default' })],
			onUpdate: ({ transaction }) => changed(isLocalDocChange(transaction)),
		});
		changed.mockClear();
	});
	afterEach(() => { editor.destroy(); doc.destroy(); });

	it('insertContent counts as local', () => {
		editor.commands.insertContent('typing');
		expect(changed).toHaveBeenCalledExactlyOnceWith(true);
	});

	it('applyUpdate from another doc does not count as local', () => {
		const peer = new Y.Doc();
		Y.applyUpdate(peer, Y.encodeStateAsUpdate(doc));
		const peerEditor = new Editor({
			element: document.createElement('div'),
			extensions: [...headlessExtensions(), Collaboration.configure({ document: peer, field: 'default' })],
		});
		peerEditor.commands.insertContent('remote');
		Y.applyUpdate(doc, Y.encodeStateAsUpdate(peer));
		expect(editor.getText()).toBe('remote');
		expect(changed).toHaveBeenCalledExactlyOnceWith(false);
		peerEditor.destroy();
		peer.destroy();
	});

	it('undo counts as local', () => {
		editor.commands.insertContent('typing');
		changed.mockClear();
		expect(editor.commands.undo()).toBe(true);
		expect(editor.getText()).toBe('');
		expect(changed).toHaveBeenCalledExactlyOnceWith(true);
	});

	it('setContent counts as local', () => {
		editor.commands.setContent('replacement');
		expect(changed).toHaveBeenCalledExactlyOnceWith(true);
	});

	// A transaction that changes nothing itself (a selection, focus or plugin
	// refresh) can carry an appended normalisation that does change the doc.
	// The editor reports that as an update with the empty root transaction,
	// which is not an edit.
	it('a doc change appended to an empty root transaction does not count as local', () => {
		const normalizeKey = new PluginKey('bug5006-normalize');
		const normalize = Extension.create({
			name: 'bug5006Normalize',
			addProseMirrorPlugins() {
				return [
					new Plugin({
						key: normalizeKey,
						appendTransaction: (trs, _old, state) =>
							trs.some((tr) => tr.getMeta(normalizeKey)) ? state.tr.insertText('normalized', 1) : null,
					}),
				];
			},
		});
		const normDoc = new Y.Doc();
		const seen = vi.fn();
		const normEditor = new Editor({
			element: document.createElement('div'),
			extensions: [...headlessExtensions(), Collaboration.configure({ document: normDoc, field: 'default' }), normalize],
			onUpdate: ({ transaction }) => seen(transaction.docChanged, isLocalDocChange(transaction)),
		});
		seen.mockClear();
		normEditor.view.dispatch(normEditor.state.tr.setMeta(normalizeKey, true));
		expect(normEditor.getText()).toBe('normalized');
		expect(seen).toHaveBeenCalledExactlyOnceWith(false, false);
		normEditor.destroy();
		normDoc.destroy();
	});
});
