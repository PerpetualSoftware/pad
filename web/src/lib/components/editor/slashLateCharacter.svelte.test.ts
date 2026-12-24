import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { mount, unmount, flushSync } from 'svelte';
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

function mountEditor(initialContent = 'Hello world', caretCoords = { top: 100, bottom: 120 }) {
	instance = mount(Editor, {
		target: host,
		props: {
			content: initialContent,
			itemId: 'item-1',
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

describe('slash menu and [[ picker with late character arrival', () => {
	it('opens the slash menu when the "/" character arrives 240 ms after keydown', () => {
		mountEditor();
		dispatchKeyDown('/');
		vi.advanceTimersByTime(0);
		flushSync();
		expect(document.querySelector('.slash-menu')).toBeNull();

		vi.advanceTimersByTime(240);
		tiptap.commands.insertContent('/');
		flushSync();

		expect(document.querySelector('.slash-menu')).not.toBeNull();
	});

	it('opens the slash menu when "/" is inserted immediately on keydown', () => {
		mountEditor();
		dispatchKeyDown('/');
		tiptap.commands.insertContent('/');
		vi.advanceTimersByTime(0);
		flushSync();

		expect(document.querySelector('.slash-menu')).not.toBeNull();
	});

	it('filters to the matching entry when "/link" is inserted before the deferred open runs', () => {
		mountEditor();
		dispatchKeyDown('/');
		tiptap.commands.insertContent('/link');
		vi.advanceTimersByTime(0);
		flushSync();

		const menu = document.querySelector('.slash-menu');
		expect(menu).not.toBeNull();
		const titles = Array.from(menu!.querySelectorAll('.slash-title')).map((el) => el.textContent);
		expect(titles).toEqual(['Link to item']);
	});

	it('does not open when "/" is never inserted and other text is typed instead', () => {
		mountEditor();
		dispatchKeyDown('/');
		vi.advanceTimersByTime(0);
		tiptap.commands.insertContent('abc');
		flushSync();
		expect(document.querySelector('.slash-menu')).toBeNull();

		vi.advanceTimersByTime(1000);
		flushSync();
		expect(document.querySelector('.slash-menu')).toBeNull();
	});

	it('drops a pending slash open after 1000 ms if no character arrives', () => {
		mountEditor();
		dispatchKeyDown('/');
		vi.advanceTimersByTime(1000);
		flushSync();

		tiptap.commands.insertContent('/');
		flushSync();
		expect(document.querySelector('.slash-menu')).toBeNull();
	});

	it('drops a pending slash open if the editor blurs before "/" arrives', () => {
		mountEditor();
		expect(document.activeElement).toBe(editorDom());
		dispatchKeyDown('/');
		vi.advanceTimersByTime(0);
		editorDom().blur();
		flushSync();
		expect(document.activeElement).not.toBe(editorDom());

		tiptap.commands.insertContent('/');
		flushSync();
		expect(document.querySelector('.slash-menu')).toBeNull();
	});

	it('drops a pending slash open if editable becomes false before "/" arrives', () => {
		mountEditor();
		dispatchKeyDown('/');
		vi.advanceTimersByTime(0);

		props.editable = false;
		flushSync();

		// Even if editable turns back on and "/" is inserted, the stale pending open is gone.
		props.editable = true;
		flushSync();
		tiptap.commands.insertContent('/');
		flushSync();
		expect(document.querySelector('.slash-menu')).toBeNull();
	});

	it('opens the [[ picker when the second "[" arrives 240 ms after keydown', () => {
		mountEditor('See [');
		dispatchKeyDown('[');
		vi.advanceTimersByTime(0);
		flushSync();
		expect(document.querySelector('.slash-menu')).toBeNull();

		vi.advanceTimersByTime(240);
		tiptap.commands.insertContent('[');
		flushSync();

		const menu = document.querySelector('.slash-menu');
		expect(menu).not.toBeNull();
		expect(menu!.textContent).toContain('Project Plan');
	});

	it('still opens the [[ picker from the slash menu Link to item command', () => {
		mountEditor();
		dispatchKeyDown('/');
		tiptap.commands.insertContent('/link');
		vi.advanceTimersByTime(0);
		flushSync();

		const linkBtn = document.querySelector('.slash-menu .slash-item') as HTMLButtonElement;
		expect(linkBtn).not.toBeNull();
		linkBtn.click();
		vi.advanceTimersByTime(0);
		flushSync();

		const menu = document.querySelector('.slash-menu');
		expect(menu).not.toBeNull();
		expect(menu!.textContent).toContain('Project Plan');
	});

	it('places the toolbar + slash menu above the caret and respects the toolbar limit under an overlaying keyboard', () => {
		visualViewport.height = 489;
		mountEditor('Hello world', { top: 400, bottom: 420 });
		visualViewport.dispatchEvent(new Event('resize'));
		vi.advanceTimersByTime(20);
		flushSync();

		const toolbar = document.querySelector('.mobile-toolbar');
		expect(toolbar).not.toBeNull();
		const addBtn = toolbar!.querySelector('.mt-btn-add') as HTMLButtonElement;
		expect(addBtn).not.toBeNull();

		addBtn.click();
		flushSync();

		const menu = document.querySelector('.slash-menu') as HTMLElement;
		expect(menu).not.toBeNull();
		expect(menu.style.top).toBe('');
		expect(menu.style.bottom).toBe(`${839 - 396}px`);

		// Close and reopen at a higher caret where visualViewport.height (489) alone
		// would allow 327px below, while the toolbar limit (444) caps maxHeight to 282px.
		dispatchKeyDown('Escape');
		flushSync();
		expect(document.querySelector('.slash-menu')).toBeNull();

		coordsMock.mockReturnValue({ left: 20, right: 20, top: 130, bottom: 150 });
		addBtn.click();
		flushSync();

		const highMenu = document.querySelector('.slash-menu') as HTMLElement;
		expect(highMenu).not.toBeNull();
		expect(highMenu.style.top).toBe('154px');
		expect(highMenu.style.maxHeight).toBe(`${444 - 8 - 154}px`);
	});
});
