// TASK-4988, lead condition: while the body is held read-only (the collab
// editor's `editable` is false), NOTHING a finger or a keyboard can do reaches
// the document. Typing, paste, an image drop, the slash menu, the bubble menu
// and the link popover all leave the doc, and the Y.Doc behind it, byte for
// byte as it was; Done (editable true -> false) leaves no transaction behind.
//
// Driven through the REAL Editor.svelte with a REAL Yjs binding (the
// Collaboration extension, as ItemDetail mounts it), so "unchanged" is asserted
// on what is persisted and relayed, not only on the ProseMirror doc. The
// bubble menu and link popover are mounted for real against that editor under
// ItemDetail's gate, `mutationsEnabled && !bodyReadMode`, written out here as
// the same expression.
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { mount, unmount, flushSync } from 'svelte';
import * as Y from 'yjs';
import type { Editor as TiptapEditor } from '@tiptap/core';

vi.mock('#lib/stores/auth.svelte.ts', () => ({
	authStore: {
		userId: 'user-1',
		user: { id: 'user-1', role: 'member' },
		identityEpoch: 0,
		identityFence: () => () => true,
		onIdentityChange: () => () => {},
	},
}));
const uploadSpy = vi.hoisted(() => vi.fn());
vi.mock('#lib/api/client.ts', () => ({
	api: {
		server: { capabilities: () => new Promise(() => {}) },
		attachments: { downloadUrl: () => '', transform: vi.fn(), upload: uploadSpy },
		items: { list: vi.fn(async () => []), create: vi.fn() },
	},
	isPlanLimitError: () => false,
	planLimitMessage: () => '',
}));
vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: { canEditCollection: () => true },
}));
vi.mock('#lib/stores/localIndex.svelte.ts', () => ({
	localIndex: { scopeEpochFor: () => 0, upsert: vi.fn(), getAll: () => [] },
}));

const { default: BodyEditor } = await import('./Editor.svelte');
const { default: EditorBubbleMenu } = await import('./EditorBubbleMenu.svelte');
const { default: EditorLinkPopover } = await import('./EditorLinkPopover.svelte');
const { page } = await import('$app/state');
const { computeBodyReadMode } = await import('../items/touchEditMode');

const CONTENT = 'First paragraph with [a link](https://example.com/a) in it.\n\nSecond paragraph here.';

let target: HTMLElement;
let host: HTMLElement;
let ydoc: Y.Doc;
let tiptap: TiptapEditor;
let apps: Record<string, unknown>[] = [];
const props = $state({ editable: true });
let onUpdate: ReturnType<typeof vi.fn>;
let onDirty: ReturnType<typeof vi.fn>;

async function settle(ms = 0): Promise<void> {
	for (let i = 0; i < 4; i++) await new Promise((r) => setTimeout(r, ms));
	flushSync();
}

const stateBytes = () => Y.encodeStateAsUpdate(ydoc);
const same = (a: Uint8Array, b: Uint8Array) => a.length === b.length && a.every((v, i) => v === b[i]);

/** ItemDetail's gate for the bubble menu and the link popover. */
function gate(mutationsEnabled: boolean, bodyReadMode: boolean) {
	return mutationsEnabled && !bodyReadMode;
}

function mountPopovers() {
	for (const C of [EditorBubbleMenu, EditorLinkPopover]) {
		apps.push(
			mount(C as never, {
				target: host,
				props: { editor: tiptap, wsSlug: 'ws', collections: [], onComment: () => true, collectionPrefixes: new Map() },
			}) as Record<string, unknown>
		);
	}
	flushSync();
}

beforeEach(async () => {
	(page as { params: Record<string, string> }).params = { workspace: 'ws' };
	uploadSpy.mockReset();
	document.body.innerHTML = '';
	target = document.body.appendChild(document.createElement('div'));
	host = document.body.appendChild(document.createElement('div'));
	ydoc = new Y.Doc();
	onUpdate = vi.fn();
	onDirty = vi.fn();
	props.editable = true;
	apps = [
		mount(BodyEditor, {
			target,
			props: {
				content: '',
				itemId: 'item-4988',
				ydoc,
				get editable() {
					return props.editable;
				},
				onUpdate,
				onDirty,
				onEditor: (e: TiptapEditor) => {
					tiptap = e;
				},
			},
		}) as Record<string, unknown>,
	];
	flushSync();
	// Seed through the editor, as ItemDetail's lazy seed does, and let the
	// coalesced serialization deliver it, so what follows starts from a body
	// the host has already been handed.
	tiptap.commands.setContent(CONTENT);
	// jsdom has no layout, and without a caret rect the slash menu cannot open
	// at all, which would make "it did not open" below vacuous.
	vi.spyOn(tiptap.view, 'coordsAtPos').mockReturnValue({ top: 10, bottom: 20, left: 10, right: 20 });
	await settle(60);
	expect(onUpdate).toHaveBeenCalled();
	onUpdate.mockClear();
	onDirty.mockClear();
});

afterEach(() => {
	for (const a of apps) unmount(a as never);
	apps = [];
	document.body.innerHTML = '';
	vi.restoreAllMocks();
});

/** Freeze exactly as ItemDetail does when bodyReadMode turns on. */
async function freeze() {
	const readMode = computeBodyReadMode({ pref: true, coarse: true, canEdit: true, rawMode: false, unlocked: false });
	expect(readMode).toBe(true);
	props.editable = !readMode;
	flushSync();
	expect(tiptap.isEditable).toBe(false);
	await settle();
}

function dom() {
	return tiptap.view.dom as HTMLElement;
}

function typeLikeAUser(text: string) {
	const d = dom();
	for (const ch of text) {
		d.dispatchEvent(new KeyboardEvent('keydown', { key: ch, bubbles: true, cancelable: true }));
		d.dispatchEvent(new KeyboardEvent('keypress', { key: ch, charCode: ch.charCodeAt(0), bubbles: true, cancelable: true }));
		d.dispatchEvent(new InputEvent('beforeinput', { inputType: 'insertText', data: ch, bubbles: true, cancelable: true }));
		d.dispatchEvent(new InputEvent('input', { inputType: 'insertText', data: ch, bubbles: true }));
		d.dispatchEvent(new KeyboardEvent('keyup', { key: ch, bubbles: true }));
	}
}

/** What a soft keyboard does: it rewrites the text node, and the DOM observer reads it back. */
function mutateTextNode() {
	const text = dom().querySelector('p')!.firstChild as Text;
	text.data = 'MUTATED' + text.data;
	(tiptap.view as unknown as { domObserver: { flush(): void } }).domObserver.flush();
}

/** `/` on an editable body: the keydown arms the menu, and the typed character keeps it open. */
async function openSlashMenu() {
	tiptap.commands.setTextSelection(3);
	dom().dispatchEvent(new KeyboardEvent('keydown', { key: '/', bubbles: true, cancelable: true }));
	tiptap.commands.insertContent('/');
	await settle(20);
}

function withData(type: string, data: Record<string, unknown>) {
	const e = new Event(type, { bubbles: true, cancelable: true });
	for (const [k, v] of Object.entries(data)) Object.defineProperty(e, k, { value: v });
	return e;
}

describe('read-only body: nothing reaches the document (TASK-4988)', () => {
	it('CONTROL: the same inputs DO change an editable body', async () => {
		const before = JSON.stringify(tiptap.getJSON());
		tiptap.commands.setTextSelection(3);
		dom().dispatchEvent(
			withData('paste', {
				clipboardData: { types: ['text/plain'], files: [], items: [], getData: (t: string) => (t === 'text/plain' ? 'PASTED' : '') },
			})
		);
		await settle();
		expect(JSON.stringify(tiptap.getJSON())).not.toBe(before);
		expect(JSON.stringify(tiptap.getJSON())).toContain('PASTED');
	});


	it('CONTROL: typing as a soft keyboard does DOES change an editable body', async () => {
		const json = JSON.stringify(tiptap.getJSON());
		tiptap.commands.setTextSelection(3);
		mutateTextNode();
		await settle(60);
		expect(JSON.stringify(tiptap.getJSON())).not.toBe(json);
		expect(JSON.stringify(tiptap.getJSON())).toContain('MUTATED');
	});

	it('CONTROL: the slash key opens the menu on an editable body (so its absence below is the freeze)', async () => {
		await openSlashMenu();
		expect(document.querySelector('.slash-menu')).not.toBeNull();
	});

	it('CONTROL: a dropped image DOES start an upload on an editable body', async () => {
		uploadSpy.mockResolvedValue({ id: '11111111-1111-4111-8111-111111111111', url: '/x', mime: 'image/png', size: 4, filename: 'drop.png', category: 'image' });
		const png = new File([new Uint8Array([137, 80, 78, 71])], 'drop.png', { type: 'image/png' });
		expect(tiptap.commands.uploadAttachments([png])).toBe(true);
		expect(uploadSpy).toHaveBeenCalledTimes(1);
	});

	it('typing leaves the doc and the Y.Doc untouched', async () => {
		await freeze();
		const json = JSON.stringify(tiptap.getJSON());
		const bytes = stateBytes();
		tiptap.commands.setTextSelection(3);
		typeLikeAUser('hello');
		mutateTextNode();
		tiptap.view.dom.dispatchEvent(new Event('compositionstart', { bubbles: true }));
		tiptap.view.dom.dispatchEvent(new InputEvent('compositionend', { data: 'x', bubbles: true }));
		await settle(60);
		expect(JSON.stringify(tiptap.getJSON())).toBe(json);
		expect(same(stateBytes(), bytes)).toBe(true);
		expect(onUpdate).not.toHaveBeenCalled();
		expect(onDirty).not.toHaveBeenCalled();
	});

	it('paste leaves the doc and the Y.Doc untouched', async () => {
		await freeze();
		const json = JSON.stringify(tiptap.getJSON());
		const bytes = stateBytes();
		tiptap.commands.setTextSelection(3);
		for (const [type, body] of [
			['text/plain', 'PASTED TEXT'],
			['text/html', '<h1>PASTED HTML</h1>'],
		]) {
			dom().dispatchEvent(
				withData('paste', {
					clipboardData: { types: [type], files: [], items: [], getData: (t: string) => (t === type ? body : '') },
				})
			);
		}
		// A file on the clipboard: an image paste is an upload.
		const png = new File([new Uint8Array([137, 80, 78, 71])], 'shot.png', { type: 'image/png' });
		dom().dispatchEvent(
			withData('paste', {
				clipboardData: {
					types: ['Files'],
					files: [png],
					items: [{ kind: 'file', type: 'image/png', getAsFile: () => png }],
					getData: () => '',
				},
			})
		);
		dom().dispatchEvent(withData('cut', { clipboardData: { setData() {}, getData: () => '' } }));
		await settle(60);
		expect(JSON.stringify(tiptap.getJSON())).toBe(json);
		expect(same(stateBytes(), bytes)).toBe(true);
		expect(uploadSpy).not.toHaveBeenCalled();
		expect(onUpdate).not.toHaveBeenCalled();
	});

	it('an image dropped on the body is neither inserted nor uploaded', async () => {
		await freeze();
		const json = JSON.stringify(tiptap.getJSON());
		const bytes = stateBytes();
		const png = new File([new Uint8Array([137, 80, 78, 71])], 'drop.png', { type: 'image/png' });
		const dataTransfer = {
			types: ['Files'],
			files: [png],
			items: [{ kind: 'file', type: 'image/png', getAsFile: () => png }],
			getData: () => '',
			dropEffect: 'copy',
		};
		const e = withData('drop', { dataTransfer, clientX: 12, clientY: 12 });
		dom().dispatchEvent(withData('dragover', { dataTransfer, clientX: 12, clientY: 12 }));
		dom().dispatchEvent(e);
		await settle(60);
		expect(JSON.stringify(tiptap.getJSON())).toBe(json);
		expect(same(stateBytes(), bytes)).toBe(true);
		expect(uploadSpy).not.toHaveBeenCalled();
		expect(dom().querySelector('img, .attachment-chip, [data-attachment-id]')).toBeNull();
		// Nor does the programmatic upload command, the toolbar's route in.
		expect(tiptap.commands.uploadAttachments([png])).toBe(false);
		await settle();
		expect(uploadSpy).not.toHaveBeenCalled();
		expect(JSON.stringify(tiptap.getJSON())).toBe(json);
	});

	it('the slash menu does not open, and the keystroke that asks for it changes nothing', async () => {
		await freeze();
		const json = JSON.stringify(tiptap.getJSON());
		const bytes = stateBytes();
		tiptap.commands.setTextSelection(3);
		dom().dispatchEvent(new KeyboardEvent('keydown', { key: '/', bubbles: true, cancelable: true }));
		typeLikeAUser('/');
		await settle(20);
		expect(document.querySelector('.slash-menu')).toBeNull();
		expect(document.querySelector('.slash-item')).toBeNull();
		// The Enter that would run the highlighted entry.
		dom().dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }));
		await settle(20);
		expect(document.querySelector('.slash-menu')).toBeNull();
		expect(JSON.stringify(tiptap.getJSON())).toBe(json);
		expect(same(stateBytes(), bytes)).toBe(true);
	});

	it('a slash menu left open when the body freezes closes and runs nothing', async () => {
		await openSlashMenu();
		expect(document.querySelector('.slash-menu')).not.toBeNull();
		const json = JSON.stringify(tiptap.getJSON());
		await freeze();
		expect(document.querySelector('.slash-menu')).toBeNull();
		expect(JSON.stringify(tiptap.getJSON())).toBe(json);
	});

	it('the bubble menu and link popover are not rendered, and a selection does not raise them', async () => {
		// Read mode: ItemDetail does not mount them.
		await freeze();
		expect(gate(true, true)).toBe(false);
		const json = JSON.stringify(tiptap.getJSON());
		const bytes = stateBytes();
		tiptap.commands.setTextSelection({ from: 1, to: 20 });
		tiptap.commands.setTextSelection(25);
		flushSync();
		expect(document.querySelector('.bubble-menu, .link-popover')).toBeNull();
		expect(JSON.stringify(tiptap.getJSON())).toBe(json);
		expect(same(stateBytes(), bytes)).toBe(true);
	});

	it('CONTROL: mounted for an editable body, the same selection DOES raise them', async () => {
		expect(gate(true, false)).toBe(true);
		mountPopovers();
		tiptap.commands.setTextSelection({ from: 1, to: 20 });
		flushSync();
		await settle();
		expect(host.querySelector('.bubble-menu, .bubble-toolbar, button')).not.toBeNull();
		tiptap.commands.setTextSelection(25);
		flushSync();
		await settle();
		expect(host.querySelector('.link-popover')).not.toBeNull();
	});

	it('freezing dismisses a popover that was open, and a link edit through it changes nothing', async () => {
		mountPopovers();
		tiptap.commands.setTextSelection(25);
		flushSync();
		await settle();
		expect(host.querySelector('.link-popover')).not.toBeNull();
		// Read mode on: ItemDetail unmounts both, so no control is left to act.
		for (const a of apps.splice(1)) unmount(a as never);
		await freeze();
		expect(host.querySelector('.link-popover')).toBeNull();
		expect(host.querySelector('.bubble-menu')).toBeNull();
		const json = JSON.stringify(tiptap.getJSON());
		// And a command that reaches the editor through any other door is refused by the view.
		dom().dispatchEvent(new KeyboardEvent('keydown', { key: 'b', ctrlKey: true, bubbles: true, cancelable: true }));
		dom().dispatchEvent(new KeyboardEvent('keydown', { key: 'Backspace', bubbles: true, cancelable: true }));
		dom().dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }));
		dom().dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true }));
		await settle(60);
		expect(JSON.stringify(tiptap.getJSON())).toBe(json);
	});

	it('Done (editable true then false) leaves no transaction pending', async () => {
		// An edit made while unlocked is delivered as usual.
		tiptap.commands.setTextSelection(3);
		dom().dispatchEvent(
			withData('paste', {
				clipboardData: { types: ['text/plain'], files: [], items: [], getData: (t: string) => (t === 'text/plain' ? 'EDIT' : '') },
			})
		);
		await settle(70);
		expect(onUpdate).toHaveBeenCalled();
		onUpdate.mockClear();
		onDirty.mockClear();

		const json = JSON.stringify(tiptap.getJSON());
		const bytes = stateBytes();
		const dispatched = vi.spyOn(tiptap.view, 'dispatch');
		// Done: the body locks again.
		props.editable = false;
		flushSync();
		// ItemDetail's Done also blurs the editor, through the same command surface.
		tiptap.commands.blur();
		await settle(70);
		// Locking the view dispatches nothing that touches the doc, and nothing is queued.
		for (const call of dispatched.mock.calls) {
			expect((call[0] as { docChanged: boolean }).docChanged).toBe(false);
		}
		expect(onDirty).not.toHaveBeenCalled();
		expect(onUpdate).not.toHaveBeenCalled();
		expect(JSON.stringify(tiptap.getJSON())).toBe(json);
		expect(same(stateBytes(), bytes)).toBe(true);

		// And Edit again makes the body editable once more.
		props.editable = true;
		flushSync();
		expect(tiptap.isEditable).toBe(true);
	});
});
