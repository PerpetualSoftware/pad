// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { Editor } from '@tiptap/core';
import StarterKit from '@tiptap/starter-kit';
import { AttachmentImage } from '#lib/components/editor/attachment-image.ts';
import { AttachmentChip } from '#lib/components/editor/attachment-chip.ts';
import {
	decodeAttachmentDrag, encodeAttachmentDrag, insertAttachmentIntoEditor,
	noteEditorFocused, resolveBodyInsert
} from './bodyInsert';

vi.mock('#lib/api/client.ts', () => ({ api: {} }));
vi.mock('#lib/stores/auth.svelte.ts', () => ({ authStore: {} }));
vi.mock('#lib/billing/planLimitToast.ts', () => ({ showPlanLimitToast: vi.fn() }));

const id = 'abcdef12-3456-4789-abcd-123456789abc';
const subject = { id, filename: 'notes.pdf', mime_type: 'application/pdf' };
const payload = {
	v: 1, attachmentId: id, filename: subject.filename, mimeType: subject.mime_type,
	workspaceSlug: 'ws', itemId: 'item', hostToken: 'host'
} as const;

describe('attachment drag payload', () => {
	it('round trips through JSON and accepts uppercase UUIDs', () => {
		const p = { ...payload, attachmentId: id.toUpperCase() };
		expect(decodeAttachmentDrag(encodeAttachmentDrag(p))).toEqual(p);
	});

	it.each([null, undefined, '', '{', 'null', '42', JSON.stringify(payload) + ' '.repeat(4096)])(
		'rejects missing, malformed or oversized input %#', (raw) => {
			expect(decodeAttachmentDrag(raw)).toBeNull();
		}
	);

	it.each([
		{ v: 2 }, { attachmentId: 'invalid' }, { attachmentId: id + 'x' }, { attachmentId: 'x' + id },
		{ workspaceSlug: '' }, { workspaceSlug: 1 }, { itemId: '' }, { itemId: [] },
		{ hostToken: '' }, { hostToken: true }
	])('rejects invalid fields %j', (fields) => {
		expect(decodeAttachmentDrag(JSON.stringify({ ...payload, ...fields }))).toBeNull();
	});
});

let editor: Editor;
function setup(content = '<p>text</p>') {
	editor = new Editor({
		extensions: [StarterKit, AttachmentImage, AttachmentChip],
		content,
		editorProps: { handleScrollToSelection: () => true }
	});
	return editor;
}
afterEach(() => editor?.destroy());

describe('resolveBodyInsert', () => {
	const input = {
		mutationsEnabled: true, recoveryFrozen: false, rawMode: false, itemMatchesRef: true,
		member: subject, liveMarkdown: null
	};
	it.each([
		{ mutationsEnabled: false }, { recoveryFrozen: true }, { rawMode: true },
		{ itemMatchesRef: false }, { editor: null }, { editor: undefined }
	])('refuses an unavailable editor or item %j', (gate) => {
		expect(resolveBodyInsert({ ...input, editor: setup(), ...gate }, id))
			.toEqual({ ok: false, reason: 'unavailable' });
	});

	it('refuses a read-only editor (touch read mode, peeking, recovery)', () => {
		setup().setEditable(false);
		expect(resolveBodyInsert({ ...input, editor }, id)).toEqual({ ok: false, reason: 'unavailable' });
	});

	it('refuses a destroyed editor', () => {
		setup().destroy();
		expect(resolveBodyInsert({ ...input, editor }, id)).toEqual({ ok: false, reason: 'unavailable' });
		expect(insertAttachmentIntoEditor(editor, subject, { kind: 'cursor' })).toBe(false);
	});

	it('requires current membership and checks the live markdown case-insensitively', () => {
		const live = { ...input, editor: setup() };
		expect(resolveBodyInsert({ ...live, member: null }, id)).toEqual({ ok: false, reason: 'not-member' });
		for (const ref of [id, id.toUpperCase()]) {
			expect(resolveBodyInsert({ ...live, liveMarkdown: `[notes](pad-attachment:${ref})` }, id))
				.toEqual({ ok: false, reason: 'referenced' });
		}
		expect(resolveBodyInsert(live, id)).toEqual({ ok: true, subject });
	});
});

describe('insertAttachmentIntoEditor', () => {
	it.each([
		['image/png', 'attachmentImage', 'alt'],
		['application/pdf', 'attachmentChip', 'filename'],
		['image/svg+xml', 'attachmentChip', 'filename'],
		['image/heic', 'attachmentChip', 'filename']
	])('inserts %s as %s at the end of a previously focused selection', (mime_type, type, label) => {
		setup().commands.setTextSelection({ from: 1, to: 3 });
		noteEditorFocused(editor);
		expect(insertAttachmentIntoEditor(editor, { ...subject, mime_type }, { kind: 'cursor' })).toBe(true);
		expect(editor.getJSON().content![0].content).toMatchObject([
			{ text: 'te' }, { type, attrs: { uuid: id, [label]: subject.filename } }, { text: 'xt' }
		]);
	});

	it.each(['', '<p></p>'])('appends in a final paragraph before first focus (suffix %s)', (suffix) => {
		setup('<p>first</p>' + suffix);
		insertAttachmentIntoEditor(editor, subject, { kind: 'cursor' });
		expect(editor.getJSON().content).toMatchObject([
			{ content: [{ text: 'first' }] },
			{ type: 'paragraph', content: [{ type: 'attachmentChip', attrs: { uuid: id, filename: subject.filename } }] }
		]);
	});

	it('places an image after a code block without changing the code', () => {
		setup('<pre><code>code</code></pre><p>end</p>');
		insertAttachmentIntoEditor(editor, { ...subject, mime_type: 'image/png' }, { kind: 'at', pos: 2 });
		expect(editor.getJSON().content).toMatchObject([
			{ type: 'codeBlock', content: [{ text: 'code' }] },
			{ type: 'paragraph', content: [{ type: 'attachmentImage', attrs: { uuid: id, alt: subject.filename } }] },
			{ content: [{ text: 'end' }] }
		]);
	});

	it('places a cursor insert after a code block when the caret is inside it', () => {
		setup('<pre><code>code</code></pre><p>end</p>').commands.setTextSelection(3);
		noteEditorFocused(editor);
		expect(insertAttachmentIntoEditor(editor, subject, { kind: 'cursor' })).toBe(true);
		expect(editor.getJSON().content).toMatchObject([
			{ type: 'codeBlock', content: [{ text: 'code' }] },
			{ type: 'paragraph', content: [{ type: 'attachmentChip', attrs: { uuid: id, filename: subject.filename } }] },
			{ content: [{ text: 'end' }] }
		]);
		expect(editor.state.doc.childCount).toBe(3);
	});

	it.each([[-1, 0], [3, 1], [99, 2]])('wraps the node at a clamped block boundary %i', (pos, index) => {
		setup('<p>a</p><p>b</p>');
		insertAttachmentIntoEditor(editor, subject, { kind: 'at', pos });
		expect(editor.state.doc.childCount).toBe(3);
		expect(editor.getJSON().content![index]).toMatchObject({
			type: 'paragraph', content: [{ type: 'attachmentChip' }]
		});
	});
});
