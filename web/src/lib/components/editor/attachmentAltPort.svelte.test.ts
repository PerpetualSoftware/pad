// The port an image in the body hands to the viewer: it reads and writes the alt text
// of that one image, and answers why when it does not write.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import * as Y from 'yjs';
import { Awareness } from 'y-protocols/awareness';
import type { Editor as TiptapEditor } from '@tiptap/core';
import {
	notifyAttachmentDeleted,
	notifyAttachmentRestored,
	registerAttachmentSurfaceListener,
	type AltTextPort,
	type AttachmentSurfaceOpenEvent
} from '#lib/attachments/events.ts';

vi.mock('#lib/api/client.ts', () => ({
	api: {
		server: { capabilities: () => new Promise(() => {}) },
		attachments: { downloadUrl: (ws: string, id: string) => `/${ws}/${id}`, transform: vi.fn(), upload: vi.fn() },
		items: { list: vi.fn(async () => []) }
	}
}));
vi.mock('./attachment-metadata', async (importOriginal) => {
	const ok = { status: 'ok' as const, mime: 'image/png', size: 4096 };
	return {
		...(await importOriginal<typeof import('./attachment-metadata')>()),
		fetchAttachmentMetadata: async () => ok,
		revalidateAttachmentMetadata: async () => ok,
		invalidateAttachmentMetadata: () => {}
	};
});

const { default: BodyEditor } = await import('./Editor.svelte');
const { page } = await import('$app/state');

const A = '11111111-1111-4111-8111-111111111111';
const B = '22222222-2222-4222-8222-222222222222';
const TWICE = `Intro\n\n![one](pad-attachment:${A})\n\n![two](pad-attachment:${A})`;

let editable: boolean;
let events: AttachmentSurfaceOpenEvent[];
let cleanup: Array<() => void>;

beforeEach(() => {
	page.params.workspace = 'ws';
	editable = true;
	events = [];
	cleanup = [registerAttachmentSurfaceListener((e) => events.push(e))];
});
afterEach(() => {
	for (const fn of cleanup.reverse()) fn();
});

async function settle() {
	for (let i = 0; i < 5; i++) await new Promise((r) => setTimeout(r, 0));
	flushSync();
}
function open(props: Record<string, unknown> = {}): TiptapEditor {
	let editor!: TiptapEditor;
	const target = document.body.appendChild(document.createElement('div'));
	const instance = mount(BodyEditor, {
		target,
		props: { content: '', itemId: 'item', hostToken: 'host', bodyEditable: () => editable, onEditor: (e: TiptapEditor) => (editor = e), ...props }
	});
	flushSync();
	let up = true;
	const close = () => { if (up) { up = false; unmount(instance); target.remove(); } };
	cleanup.push(close);
	(editor as any).closeForTest = close;
	return editor;
}
function openCollab(ydoc = new Y.Doc()): TiptapEditor {
	return open({ ydoc, awareness: new Awareness(ydoc), collabUser: { name: 'T', color: '#123456' } });
}
async function portOf(editor: TiptapEditor, nth: number): Promise<AltTextPort> {
	events.length = 0;
	editor.view.dom.querySelectorAll<HTMLImageElement>('img.attachment-image')[nth].click();
	await settle();
	expect(events).toHaveLength(1);
	return events[0].altText!;
}
function images(editor: TiptapEditor): Array<{ pos: number; uuid: string; alt: string }> {
	const found: Array<{ pos: number; uuid: string; alt: string }> = [];
	editor.state.doc.descendants((node, pos) => {
		if (node.type.name === 'attachmentImage') found.push({ pos, uuid: node.attrs.uuid, alt: node.attrs.alt });
	});
	return found;
}
const alts = (editor: TiptapEditor) => images(editor).map((i) => i.alt);
const remove = (editor: TiptapEditor, nth: number) => {
	const { pos } = images(editor)[nth];
	editor.view.dispatch(editor.state.tr.delete(pos, pos + 1));
};

describe('the alt text port', () => {
	it.each([['without', open], ['with', openCollab]])('writes only its own copy of an image used twice, %s collaboration', async (_n, start) => {
		const editor = start();
		editor.commands.setContent(TWICE);
		const second = await portOf(editor, 1);
		expect(second.read()).toBe('two');
		expect(second.write('three', 'two')).toBe('saved');
		expect(alts(editor)).toEqual(['one', 'three']);
		expect(second.read()).toBe('three');
		const first = await portOf(editor, 0);
		expect(first.write('', 'one')).toBe('saved');
		expect(alts(editor)).toEqual(['', 'three']);
		expect(first.read()).toBe('');
	});

	it('finds its image after text above it changed', async () => {
		const editor = open({ content: TWICE });
		const port = await portOf(editor, 1);
		editor.commands.insertContentAt(0, '<p>new</p><p>lines</p>');
		expect(port.write('three', 'two')).toBe('saved');
		expect(alts(editor)).toEqual(['one', 'three']);
	});

	/** The port must answer `answer` and leave the document exactly as it is. */
	function refuses(editor: TiptapEditor, port: AltTextPort, answer: string, expected = 'two') {
		const before = editor.state.doc;
		const dispatched = vi.fn();
		editor.on('transaction', dispatched);
		expect(port.write('three', expected)).toBe(answer);
		expect(dispatched).not.toHaveBeenCalled();
		expect(editor.state.doc).toBe(before);
	}

	it('answers gone when its image was deleted, and spares the other copy', async () => {
		const editor = open({ content: TWICE });
		const port = await portOf(editor, 1);
		remove(editor, 1);
		expect(port.read()).toBeNull();
		refuses(editor, port, 'gone');
		expect(alts(editor)).toEqual(['one']);
	});

	it('answers gone when undo removed its image', async () => {
		const editor = openCollab();
		editor.commands.setContent('text');
		await new Promise((r) => setTimeout(r, 600)); // past the undo manager's capture window
		editor.commands.insertContentAt(editor.state.doc.content.size, { type: 'paragraph', content: [{ type: 'attachmentImage', attrs: { uuid: A, alt: 'two' } }] });
		const port = await portOf(editor, 0);
		editor.commands.undo();
		expect(images(editor)).toEqual([]);
		expect(port.read()).toBeNull();
		refuses(editor, port, 'gone');
	});

	it('answers gone when its image became another file', async () => {
		const editor = open({ content: TWICE });
		const port = await portOf(editor, 1);
		const { pos } = images(editor)[1];
		editor.view.dispatch(editor.state.tr.setNodeAttribute(pos, 'uuid', B));
		expect(port.read()).toBeNull();
		refuses(editor, port, 'gone');
	});

	it('answers gone when the editor is closed', async () => {
		const editor = open({ content: TWICE });
		const port = await portOf(editor, 1);
		(editor as any).closeForTest();
		expect(port.read()).toBeNull();
		expect(port.write('three', 'two')).toBe('gone');
	});

	it('answers changed when the alt text is not the expected one, then takes the live one', async () => {
		const editor = open({ content: TWICE });
		const port = await portOf(editor, 1);
		editor.view.dispatch(editor.state.tr.setNodeAttribute(images(editor)[1].pos, 'alt', 'theirs'));
		refuses(editor, port, 'changed');
		expect(port.write('three', port.read()!)).toBe('saved');
		expect(alts(editor)).toEqual(['one', 'three']);
	});

	it('answers gone, then changed, for what another person did', async () => {
		const [mine, theirs] = [new Y.Doc(), new Y.Doc()];
		mine.on('update', (u: Uint8Array, origin: unknown) => { if (origin !== 'peer') Y.applyUpdate(theirs, u, 'peer'); });
		theirs.on('update', (u: Uint8Array, origin: unknown) => { if (origin !== 'peer') Y.applyUpdate(mine, u, 'peer'); });
		const editor = openCollab(mine);
		const peer = openCollab(theirs);
		editor.commands.setContent(TWICE);
		await settle();
		const [first, second] = [await portOf(editor, 0), await portOf(editor, 1)];
		peer.view.dispatch(peer.state.tr.setNodeAttribute(images(peer)[1].pos, 'alt', 'theirs'));
		remove(peer, 0);
		await settle();
		refuses(editor, first, 'gone', 'one');
		refuses(editor, second, 'changed');
		expect(second.write('three', 'theirs')).toBe('saved');
		expect(alts(peer)).toEqual(['three']);
	});

	it('answers frozen while the body may not be edited, whatever the live text is', async () => {
		const editor = open({ content: TWICE });
		const port = await portOf(editor, 1);
		editable = false;
		refuses(editor, port, 'frozen');
		refuses(editor, port, 'frozen', 'not the live one');
		editable = true;
		editor.setEditable(false);
		refuses(editor, port, 'frozen');
		editor.setEditable(true);
		expect(port.write('three', 'two')).toBe('saved');
	});

	it('is one undo step of its own, apart from the typing around it', async () => {
		const editor = openCollab();
		editor.commands.setContent(TWICE);
		await new Promise((r) => setTimeout(r, 600));
		const port = await portOf(editor, 1);
		editor.commands.insertContentAt(1, 'x');
		port.write('three', 'two');
		editor.commands.insertContentAt(1, 'y');
		expect(editor.state.doc.textContent).toBe('yxIntro');
		editor.commands.undo();
		expect([editor.state.doc.textContent, ...alts(editor)]).toEqual(['xIntro', 'one', 'three']);
		editor.commands.undo();
		expect([editor.state.doc.textContent, ...alts(editor)]).toEqual(['xIntro', 'one', 'two']);
		editor.commands.undo();
		expect([editor.state.doc.textContent, ...alts(editor)]).toEqual(['Intro', 'one', 'two']);
	});

	it('is one undo step without collaboration', async () => {
		const editor = open({ content: TWICE });
		const port = await portOf(editor, 1);
		editor.commands.insertContentAt(1, 'x');
		port.write('three', 'two');
		editor.commands.undo();
		expect([editor.state.doc.textContent, ...alts(editor)]).toEqual(['xIntro', 'one', 'two']);
	});

	it('is not offered by an editor that cannot say whether the body may be edited', async () => {
		const editor = open({ content: TWICE, bodyEditable: undefined });
		expect(await portOf(editor, 0)).toBeUndefined();
		expect(events[0]).not.toHaveProperty('altText');
	});
});

describe('the Alt button of the image toolbar', () => {
	async function select(editor: TiptapEditor, nth = 0) {
		editor.commands.setNodeSelection(images(editor)[nth].pos);
		await settle();
	}
	const altButton = (editor: TiptapEditor) => editor.view.dom.querySelector<HTMLButtonElement>('[data-action="alt"]');

	it('opens the viewer on its own image with the form up, also when the server cannot edit images', async () => {
		const editor = open({ content: TWICE });
		await select(editor, 1);
		const button = altButton(editor)!;
		expect([button.textContent, button.disabled]).toEqual(['Alt', false]);
		expect(editor.view.dom.querySelector<HTMLButtonElement>('[data-action="crop"]')!.disabled).toBe(true);
		button.click();
		await settle();
		expect(events).toHaveLength(1);
		expect(events[0]).toMatchObject({ attachmentId: A, openAltText: true });
		expect(events[0].altText!.read()).toBe('two');
		expect(events[0].invoker).toBe(editor.view.dom.querySelectorAll('img.attachment-image')[1]);
	});

	it('a click on the image itself opens the viewer without the form', async () => {
		const editor = open({ content: TWICE });
		await portOf(editor, 0);
		expect(events[0]).not.toHaveProperty('openAltText');
	});

	it('does nothing while the body may not be edited', async () => {
		const editor = open({ content: TWICE });
		await select(editor);
		editable = false;
		altButton(editor)!.click();
		await settle();
		expect(events).toEqual([]);
	});

	it('is absent where alt text cannot be edited', async () => {
		const editor = open({ content: TWICE, bodyEditable: undefined });
		await select(editor);
		expect(editor.view.dom.querySelector('[data-action="crop"]')).not.toBeNull();
		expect(altButton(editor)).toBeNull();
	});

	it('is disabled once the image is deleted, and works again when it is restored', async () => {
		const editor = open({ content: TWICE });
		await select(editor);
		notifyAttachmentDeleted(A);
		expect(altButton(editor)!.disabled).toBe(true);
		expect(altButton(editor)!.title).toBe('This attachment has been deleted');
		notifyAttachmentRestored('ws', A);
		await settle();
		// The image is openable again once its bytes load.
		editor.view.dom.querySelector('img.attachment-image')!.dispatchEvent(new Event('load'));
		expect(altButton(editor)!.disabled).toBe(false);
		expect(altButton(editor)!.title).toBe('Edit alt text');
	});
});
