import type { Editor } from '@tiptap/core';
import { attachmentRefsIn } from '#lib/utils/commentAttachments.ts';
import { canOpenInViewer } from './display';
import type { AttachmentHostAddress } from './hostAddress';

export const PAD_ATTACHMENT_DRAG_MIME = 'application/x-pad-attachment+json';

export interface Payload extends AttachmentHostAddress {
	v: 1;
	attachmentId: string;
	filename: string;
	mimeType: string;
}

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

export function encodeAttachmentDrag(payload: Payload): string {
	return JSON.stringify(payload);
}

export function decodeAttachmentDrag(raw: string | null | undefined): Payload | null {
	if (typeof raw !== 'string' || !raw || raw.length > 4096) return null;
	try {
		const p = JSON.parse(raw);
		if (p?.v !== 1 || typeof p.attachmentId !== 'string' || !UUID.test(p.attachmentId)) return null;
		if (typeof p.filename !== 'string' || typeof p.mimeType !== 'string') return null;
		for (const field of [p.workspaceSlug, p.itemId, p.hostToken]) {
			if (typeof field !== 'string' || !field) return null;
		}
		return p;
	} catch {
		return null;
	}
}

export interface BodyInsertSubject {
	id: string;
	filename: string;
	mime_type: string;
}

export type BodyInsertTarget = { kind: 'cursor' } | { kind: 'at'; pos: number };
export type BodyInsertRefusal = 'unavailable' | 'not-member' | 'referenced';
export type BodyInsertVerdict =
	| { ok: true; subject: BodyInsertSubject }
	| { ok: false; reason: BodyInsertRefusal };

export interface BodyInsertPort {
	candidate(id: string): BodyInsertVerdict;
	insert(id: string, target: BodyInsertTarget): 'inserted' | BodyInsertRefusal;
}

export function resolveBodyInsert(input: {
	mutationsEnabled: boolean;
	recoveryFrozen: boolean;
	rawMode: boolean;
	itemMatchesRef: boolean;
	editor: Editor | null | undefined;
	member: BodyInsertSubject | null;
	liveMarkdown: string | null;
}, id: string): BodyInsertVerdict {
	if (!input.mutationsEnabled || input.recoveryFrozen || input.rawMode ||
		!input.itemMatchesRef || !input.editor || input.editor.isDestroyed ||
		// Commands apply even to a read-only view, so follow the editor's own
		// lock (peeking, recovery and touch read mode all clear it).
		!input.editor.isEditable) {
		return { ok: false, reason: 'unavailable' };
	}
	if (!input.member) return { ok: false, reason: 'not-member' };
	const key = id.toLowerCase();
	if (attachmentRefsIn(input.liveMarkdown ?? '').some(ref => ref.toLowerCase() === key)) {
		return { ok: false, reason: 'referenced' };
	}
	return { ok: true, subject: input.member };
}

// A newly mounted editor has a selection even before the user places a caret.
const focused = new WeakSet<Editor>();

export function noteEditorFocused(editor: Editor): void {
	focused.add(editor);
}

export function editorHasHeldFocus(editor: Editor): boolean {
	return focused.has(editor);
}

export function insertAttachmentIntoEditor(
	editor: Editor,
	subject: BodyInsertSubject,
	target: BodyInsertTarget
): boolean {
	if (editor.isDestroyed) return false;
	const { doc, selection } = editor.state;
	const end = doc.content.size;
	const image = canOpenInViewer(subject.mime_type);
	const { id: uuid, filename } = subject;
	const chain = editor.chain();

	let pos: number;
	let wrap = false;
	if (target.kind === 'at' || editorHasHeldFocus(editor)) {
		// A drop position and a remembered caret get the same placement rules:
		// a code block only holds text, so the insert goes in a new paragraph
		// after it, and a block boundary gets a paragraph of its own.
		pos = Math.max(0, Math.min(target.kind === 'at' ? target.pos : selection.to, end));
		const $pos = doc.resolve(pos);
		if ($pos.parent.type.spec.code) {
			pos = $pos.after();
			wrap = true;
		} else {
			wrap = !$pos.parent.inlineContent;
		}
	} else {
		const last = doc.lastChild;
		wrap = last?.type.name !== 'paragraph' || last.content.size !== 0;
		pos = wrap ? end : end - 1;
	}

	if (wrap) {
		const node = image
			? { type: 'attachmentImage', attrs: { uuid, alt: filename } }
			: { type: 'attachmentChip', attrs: { uuid, filename } };
		chain.insertContentAt(pos, { type: 'paragraph', content: [node] });
	} else {
		chain.setTextSelection(pos);
		if (image) chain.setAttachmentImage({ uuid, alt: filename });
		else chain.setAttachmentChip({ uuid, filename });
	}
	return chain.scrollIntoView().run();
}
