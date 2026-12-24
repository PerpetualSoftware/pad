import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import type { Editor as TiptapEditor } from '@tiptap/core';
import { editorHasHeldFocus, type BodyInsertPort } from '#lib/attachments/bodyInsert.ts';
import { page } from '$app/state';
import Editor from './Editor.svelte';

const { upload, toast } = vi.hoisted(() => ({
	upload: vi.fn(() => new Promise(() => {})), toast: vi.fn()
}));
vi.mock('#lib/api/client.ts', () => ({
	api: {
		server: { capabilities: () => new Promise(() => {}) },
		attachments: { upload, downloadUrl: () => '/attachment' },
		items: { list: async () => [] }
	}
}));
vi.mock('#lib/stores/toast.svelte.ts', () => ({ toastStore: { show: toast } }));
vi.mock('./attachment-metadata', () => ({
	fetchAttachmentMetadata: async () => ({ status: 'ok', mime: 'application/pdf', size: 100 })
}));

const mime = 'application/x-pad-attachment+json';
const payload = {
	v: 1, attachmentId: 'abcdef12-3456-4789-abcd-123456789abc', filename: 'other.png',
	mimeType: 'image/png', workspaceSlug: 'ws', itemId: 'item', hostToken: 'host'
};
let editor: TiptapEditor;
let target: HTMLElement;
let app: ReturnType<typeof mount>;
const candidate = vi.fn<BodyInsertPort['candidate']>();
const insert = vi.fn<BodyInsertPort['insert']>();

function mountEditor(editable = true) {
	app = mount(Editor, { target, props: {
		content: 'text', itemId: payload.itemId, hostToken: payload.hostToken, editable,
		bodyInsert: { candidate, insert }, onEditor: (instance) => { editor = instance; }
	} });
	flushSync();
	vi.spyOn(editor.view, 'posAtCoords').mockReturnValue({ pos: 3, inside: 0 });
	vi.spyOn(editor.view, 'coordsAtPos').mockReturnValue({ left: 15, right: 15, top: 25, bottom: 45 });
	Object.defineProperty(editor.view.dom, 'offsetParent', { value: target });
	editor.view.setProps({ handleScrollToSelection: () => true });
}

function drag(raw = JSON.stringify(payload), files: File[] = [], type = 'drop') {
	const event = new MouseEvent(type, { bubbles: true, cancelable: true, clientX: 15, clientY: 25 });
	const dataTransfer = {
		types: files.length ? [mime, 'Files'] : [mime], files, dropEffect: 'none',
		getData: (key: string) => key === mime ? raw : ''
	};
	Object.defineProperty(event, 'dataTransfer', { value: dataTransfer });
	editor.view.dom.dispatchEvent(event);
	return { event, dataTransfer };
}

beforeEach(() => {
	vi.clearAllMocks();
	(page as { params: Record<string, string> }).params = { workspace: payload.workspaceSlug };
	target = document.body.appendChild(document.createElement('div'));
});
afterEach(async () => {
	await unmount(app);
	target.remove();
});

describe('attachment insert drop', () => {
	it('allows a copy and inserts at the pointer through the addressed port without uploading', () => {
		mountEditor();
		insert.mockImplementationOnce((uuid, at) => {
			if (at.kind !== 'at') return 'unavailable';
			editor.chain().setTextSelection(at.pos).setAttachmentChip({ uuid, filename: 'local.pdf' }).run();
			return 'inserted';
		});
		const over = drag('', [], 'dragover');
		expect(over.event.defaultPrevented).toBe(true);
		expect(over.dataTransfer.dropEffect).toBe('copy');
		expect(drag().event.defaultPrevented).toBe(true);
		expect(editor.view.posAtCoords).toHaveBeenCalledWith({ left: 15, top: 25 });
		expect(insert).toHaveBeenCalledWith(payload.attachmentId, { kind: 'at', pos: 3 });
		expect(editor.getJSON().content![0].content).toMatchObject([
			{ text: 'te' }, { type: 'attachmentChip', attrs: { filename: 'local.pdf' } }, { text: 'xt' }
		]);
		expect(editor.view.hasFocus()).toBe(true);
		expect(editorHasHeldFocus(editor)).toBe(true);
		expect(upload).not.toHaveBeenCalled();
	});

	it.each([
		['another host', { hostToken: 'other' }],
		['another item', { itemId: 'other' }],
		['another workspace', { workspaceSlug: 'other' }],
		['read-only', {}],
		['invalid JSON', null]
	] as const)('consumes a drop without editing for %s', (reason, overrides) => {
		mountEditor(reason !== 'read-only');
		const before = editor.getJSON();
		expect(drag(overrides ? JSON.stringify({ ...payload, ...overrides }) : '{').event.defaultPrevented).toBe(true);
		expect(editor.getJSON()).toEqual(before);
		expect(insert).not.toHaveBeenCalled();
	});

	it('leaves mixed Files drags to the upload handler', () => {
		mountEditor();
		const file = new File(['contents'], 'file.txt', { type: 'text/plain' });
		drag(undefined, [file]);
		expect(upload).toHaveBeenCalledWith('ws', file, payload.itemId);
		expect(candidate).not.toHaveBeenCalled();
		expect(insert).not.toHaveBeenCalled();
	});

	it.each([
		['referenced', 'Already in the body'],
		['not-member', 'That attachment is no longer on this item']
	] as const)('explains a %s refusal', (reason, message) => {
		mountEditor();
		insert.mockReturnValueOnce(reason);
		drag();
		expect(toast).toHaveBeenCalledWith(message, 'info');
	});
});
