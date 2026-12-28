// A caret move closes the slash menu and the [[ picker, and neither deletes
// text past its own query (BUG-5369). The toolbar's + menu keeps its place when
// someone else edits earlier in the document (BUG-5498).
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { mount, unmount, flushSync } from 'svelte';
import type { Editor as TiptapEditor } from '@tiptap/core';
import * as Y from 'yjs';

vi.mock('#lib/stores/auth.svelte.ts', () => ({
	authStore: {
		userId: 'user-1',
		user: { id: 'user-1', role: 'member' },
		identityEpoch: 0,
		identityFence: () => () => true,
		onIdentityChange: () => () => {},
	},
}));

vi.mock('#lib/api/client.ts', () => ({
	api: {
		server: { capabilities: () => new Promise(() => {}) },
		attachments: {
			downloadUrl: (ws: string, id: string) => `/api/v1/workspaces/${ws}/attachments/${id}`,
			transform: vi.fn(),
			upload: vi.fn(),
		},
		items: { list: vi.fn(async () => []) },
	},
}));

vi.mock('#lib/stores/localIndex.svelte.ts', () => ({
	localIndex: {
		scopeEpochFor: () => 0,
		upsert: vi.fn(),
		getAll: () => [
			{
				id: 'item-target',
				title: 'Project Plan',
				collection_slug: 'docs',
				collection_icon: '📄',
			},
		],
	},
}));

const keyboard = vi.hoisted(() => ({ visible: false }));
vi.mock('#lib/stores/ui.svelte.ts', () => ({
	uiStore: {
		get keyboardVisible() {
			return keyboard.visible;
		},
	},
}));

vi.mock('#lib/stores/breakpoint.svelte.ts', () => ({
	viewport: { isMobile: true, isCoarsePointer: true, dragDisabled: true },
	MOBILE_BREAKPOINT: 768,
	MOBILE_MEDIA_QUERY: '(max-width: 768px)',
	COARSE_POINTER_QUERY: '(pointer: coarse)',
}));

const { default: Editor } = await import('./Editor.svelte');
const { page } = await import('$app/state');

class VisualViewportStub extends EventTarget {
	height = 839;
	width = 390;
	offsetTop = 0;
	pageTop = 0;
	pageLeft = 0;
}

const TOOLBAR_HEIGHT = 45;

let host: HTMLDivElement;
let instance: ReturnType<typeof mount> | undefined;
let tiptap: TiptapEditor;
let visualViewport: VisualViewportStub;
let originalOffsetHeight: PropertyDescriptor | undefined;
let coordsMock: ReturnType<typeof vi.fn>;
const props = $state({ editable: true });

beforeEach(() => {
	vi.useFakeTimers();
	keyboard.visible = false;
	props.editable = true;
	(page as { params: Record<string, string> }).params = { workspace: 'ws' };

	visualViewport = new VisualViewportStub();
	vi.stubGlobal('visualViewport', visualViewport);
	vi.stubGlobal('innerWidth', 390);
	vi.stubGlobal('innerHeight', 839);
	vi.stubGlobal('scrollY', 0);
	vi.stubGlobal('scrollX', 0);

	originalOffsetHeight = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetHeight');
	Object.defineProperty(HTMLElement.prototype, 'offsetHeight', {
		configurable: true,
		get() {
			if (this instanceof HTMLElement && this.classList.contains('mobile-toolbar')) {
				return TOOLBAR_HEIGHT;
			}
			return originalOffsetHeight?.get ? originalOffsetHeight.get.call(this) : 0;
		},
	});

	document.body.innerHTML = '';
	const style = document.body.appendChild(document.createElement('style'));
	style.textContent = '.slash-menu { max-height: 320px; }';
	host = document.body.appendChild(document.createElement('div'));
});

afterEach(async () => {
	if (instance) await unmount(instance);
	instance = undefined;
	document.body.innerHTML = '';
	if (originalOffsetHeight) {
		Object.defineProperty(HTMLElement.prototype, 'offsetHeight', originalOffsetHeight);
	} else {
		delete (HTMLElement.prototype as { offsetHeight?: unknown }).offsetHeight;
	}
	vi.unstubAllGlobals();
	vi.useRealTimers();
});

function mountEditor(
	initialContent = 'Hello world',
	caretCoords = { top: 100, bottom: 120 },
	ydoc?: Y.Doc,
) {
	instance = mount(Editor, {
		target: host,
		props: {
			content: initialContent,
			itemId: 'item-1',
			ydoc,
			get editable() {
				return props.editable;
			},
			onEditor: (editor: TiptapEditor) => {
				tiptap = editor;
			},
		},
	});
	flushSync();
	coordsMock = vi.fn(() => ({
		left: 20,
		right: 20,
		top: caretCoords.top,
		bottom: caretCoords.bottom,
	}));
	tiptap.view.coordsAtPos = coordsMock;
	tiptap.commands.focus('end', { scrollIntoView: false });
	vi.advanceTimersByTime(20);
	flushSync();
}

function editorDom(): HTMLElement {
	return tiptap.view.dom as HTMLElement;
}

function dispatchKeyDown(key: string) {
	editorDom().dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }));
}

/** Type `text` one character at a time at the start of the paragraph. */
function typeAtStart(text: string) {
	mountEditor('Keep these words');
	tiptap.commands.setTextSelection(1);
	for (const char of text) {
		dispatchKeyDown(char);
		tiptap.commands.insertContent(char);
	}
	vi.advanceTimersByTime(0);
	flushSync();
	expect(document.querySelector('.slash-menu')).not.toBeNull();
}

function moveCaretToEndAndPressEnter() {
	tiptap.commands.setTextSelection(tiptap.state.doc.content.size - 1);
	flushSync();
	dispatchKeyDown('Enter');
	flushSync();
}

describe('a caret move while a picker is open', () => {
	it('keeps the words after "/" when Enter follows the move', () => {
		typeAtStart('/');
		moveCaretToEndAndPressEnter();
		expect(tiptap.getText()).toContain('Keep these words');
	});

	it('keeps the words after "[[" when Enter follows the move', () => {
		typeAtStart('[[');
		moveCaretToEndAndPressEnter();
		expect(tiptap.getText()).toContain('Keep these words');
	});
});

describe("the toolbar's + menu while someone else edits earlier", () => {
	it('deletes only its own query', () => {
		keyboard.visible = true;
		const ydoc = new Y.Doc();
		mountEditor('', undefined, ydoc);
		tiptap.commands.insertContent('Keep these t');
		flushSync();
		document.querySelector<HTMLButtonElement>('.mt-btn-add')!.click();
		tiptap.commands.insertContent('a');
		flushSync();

		const peer = new Y.Doc();
		Y.applyUpdate(peer, Y.encodeStateAsUpdate(ydoc));
		const paragraph = peer.getXmlFragment('default').get(0) as Y.XmlElement;
		(paragraph.get(0) as Y.XmlText).insert(0, 'x');
		Y.applyUpdate(ydoc, Y.encodeStateAsUpdate(peer), 'remote');
		flushSync();
		expect(tiptap.getText()).toBe('xKeep these ta');
		expect(document.querySelector('.slash-menu')).not.toBeNull();

		dispatchKeyDown('Enter');
		flushSync();
		expect(tiptap.getText().trimEnd()).toBe('xKeep these t');
	});
});
