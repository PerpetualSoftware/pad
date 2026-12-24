import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { mount, unmount, flushSync } from 'svelte';
import type { Editor as TiptapEditor } from '@tiptap/core';
import { TextSelection } from '@tiptap/pm/state';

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

const keyboard = vi.hoisted(() => ({ visible: false }));
vi.mock('#lib/stores/ui.svelte.ts', () => ({
	uiStore: { get keyboardVisible() { return keyboard.visible; } },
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
	height = 775;
	width = 390;
	offsetTop = 0;
	pageTop = 0;
	pageLeft = 0;
}

const TOOLBAR_HEIGHT = 45;

let scroller: HTMLDivElement;
let instance: ReturnType<typeof mount> | undefined;
let tiptap: TiptapEditor;
let visualViewport: VisualViewportStub;
let originalOffsetHeight: PropertyDescriptor | undefined;

function createScroller(opts: { clientHeight: number; contentHeight: number; inlinePaddingBottom?: string }) {
	const el = document.createElement('div');
	el.style.overflowY = 'auto';
	if (opts.inlinePaddingBottom !== undefined) el.style.paddingBottom = opts.inlinePaddingBottom;
	const currentPadding = () => {
		const inline = parseFloat(el.style.paddingBottom);
		return Number.isFinite(inline) ? inline : 0;
	};
	let scrollTop = 0;
	Object.defineProperties(el, {
		clientHeight: { configurable: true, get: () => opts.clientHeight },
		scrollHeight: {
			configurable: true,
			get: () => Math.max(opts.clientHeight, opts.contentHeight + currentPadding()),
		},
		scrollTop: {
			configurable: true,
			get: () => scrollTop,
			set: (value: number) => {
				const max = Math.max(0, el.scrollHeight - opts.clientHeight);
				scrollTop = Math.max(0, Math.min(value, max));
			},
		},
	});
	el.getBoundingClientRect = () =>
		({
			top: 0,
			bottom: opts.clientHeight,
			left: 0,
			right: 390,
			width: 390,
			height: opts.clientHeight,
			x: 0,
			y: 0,
			toJSON: () => ({}),
		}) as DOMRect;
	return el;
}

beforeEach(() => {
	vi.useFakeTimers();
	keyboard.visible = false;
	(page as { params: Record<string, string> }).params = { workspace: 'ws' };
	visualViewport = new VisualViewportStub();
	vi.stubGlobal('visualViewport', visualViewport);
	vi.stubGlobal('innerHeight', 775);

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

	scroller = document.body.appendChild(createScroller({ clientHeight: 775, contentHeight: 2000 }));
});

afterEach(async () => {
	if (instance) await unmount(instance);
	instance = undefined;
	scroller.remove();
	if (originalOffsetHeight) {
		Object.defineProperty(HTMLElement.prototype, 'offsetHeight', originalOffsetHeight);
	} else {
		delete (HTMLElement.prototype as { offsetHeight?: unknown }).offsetHeight;
	}
	vi.unstubAllGlobals();
	vi.useRealTimers();
});

function mountEditor(caretCoords: { top: number; bottom: number }, vvHeight = 463) {
	visualViewport.height = vvHeight;
	instance = mount(Editor, {
		target: scroller,
		props: {
			content: 'A paragraph.',
			itemId: 'item-caret',
			editable: true,
			onEditor: (editor: TiptapEditor) => {
				tiptap = editor;
			},
		},
	});
	flushSync();
	const coords = vi.fn(() => ({ left: 10, right: 10, top: caretCoords.top, bottom: caretCoords.bottom }));
	tiptap.view.coordsAtPos = coords;
	visualViewport.dispatchEvent(new Event('resize'));
	tiptap.commands.focus(undefined, { scrollIntoView: false });
	vi.advanceTimersByTime(20);
	flushSync();
	expect(document.querySelector('.mobile-toolbar')).toBeInTheDocument();
	return coords;
}

describe('mobile toolbar caret reveal', () => {
	it('scrolls on a scrolledIntoView transaction', () => {
		const coords = mountEditor({ top: 200, bottom: 220 }, 463);
		expect(scroller.scrollTop).toBe(0);

		// Caret moves behind the toolbar: limit = 463 - 45 = 418; overlap = 450 + 8 - 418 = 40.
		coords.mockReturnValue({ left: 10, right: 10, top: 430, bottom: 450 });
		tiptap.view.dispatch(tiptap.state.tr.scrollIntoView());
		expect(scroller.scrollTop).toBe(40);
	});

	it('does not scroll on a transaction without scrollIntoView', () => {
		const coords = mountEditor({ top: 200, bottom: 220 }, 463);
		expect(scroller.scrollTop).toBe(0);

		coords.mockReturnValue({ left: 10, right: 10, top: 430, bottom: 450 });
		tiptap.view.dispatch(tiptap.state.tr.setMeta('remote-peer', true));
		expect(scroller.scrollTop).toBe(0);
	});

	it('does not reveal on a visualViewport scroll event', () => {
		const coords = mountEditor({ top: 200, bottom: 220 }, 463);
		expect(scroller.scrollTop).toBe(0);

		coords.mockReturnValue({ left: 10, right: 10, top: 430, bottom: 450 });
		visualViewport.dispatchEvent(new Event('scroll'));
		expect(scroller.scrollTop).toBe(0);
	});

	it('reveals a visible caret when a resize shrinks the viewport', () => {
		// Start with toolbar visible at height 600 (limit = 555). Caret at 500..520 is visible above 555.
		mountEditor({ top: 500, bottom: 520 }, 600);
		expect(scroller.scrollTop).toBe(0);

		// Keyboard shrinks further to 463 (limit = 418): overlap = 520 + 8 - 418 = 110.
		visualViewport.height = 463;
		visualViewport.dispatchEvent(new Event('resize'));
		expect(scroller.scrollTop).toBe(110);
	});

	it('reveals the caret when the keyboard grows by less than the toolbar height', () => {
		// Limit 418, then a suggestion strip takes 33px more: limit 385, overlap = 410 + 8 - 385 = 33.
		mountEditor({ top: 390, bottom: 410 }, 463);
		expect(scroller.scrollTop).toBe(0);

		visualViewport.height = 430;
		visualViewport.dispatchEvent(new Event('resize'));
		expect(scroller.scrollTop).toBe(33);
	});

	it('does not pull a caret that was already below the fold on resize', () => {
		// Start with toolbar visible at height 600 (limit = 555). Caret initially visible so lastVisibleBottom = 555.
		const coords = mountEditor({ top: 200, bottom: 220 }, 600);
		expect(scroller.scrollTop).toBe(0);

		// Reader scrolls the caret below the fold (top 600 >= lastVisibleBottom 555).
		coords.mockReturnValue({ left: 10, right: 10, top: 600, bottom: 620 });
		visualViewport.height = 463;
		visualViewport.dispatchEvent(new Event('resize'));
		expect(scroller.scrollTop).toBe(0);
	});

	describe('the tapped position arriving after the toolbar opened', () => {
		// The previous selection is off screen, so the toolbar opening reveals nothing.
		function focusWithStaleSelection() {
			const coords = mountEditor({ top: 1600, bottom: 1620 }, 463);
			expect(scroller.scrollTop).toBe(0);
			coords.mockReturnValue({ left: 10, right: 10, top: 430, bottom: 450 });
			return coords;
		}
		const select = (pos: number) =>
			tiptap.view.dispatch(tiptap.state.tr.setSelection(TextSelection.create(tiptap.state.doc, pos)));

		it('reveals the tapped line', () => {
			focusWithStaleSelection();
			select(3);
			expect(scroller.scrollTop).toBe(40);
		});

		it('reveals once per focus, so a later selection does not move the page', () => {
			focusWithStaleSelection();
			select(3);
			scroller.scrollTop = 0;
			select(5);
			expect(scroller.scrollTop).toBe(0);
		});

		it('ignores a change to the document, and still reveals the tap after it', () => {
			focusWithStaleSelection();
			const remote = tiptap.state.tr.insertText('x', 1);
			tiptap.view.dispatch(remote.setSelection(TextSelection.create(remote.doc, 2)));
			expect(scroller.scrollTop).toBe(0);
			select(4);
			expect(scroller.scrollTop).toBe(40);
		});

		it('does not treat a selection set long after focus as the tap', () => {
			focusWithStaleSelection();
			vi.advanceTimersByTime(1001);
			select(3);
			expect(scroller.scrollTop).toBe(0);
		});
	});

	it('keeps the added room on blur until the keyboard closes, so a tap does not move the page', () => {
		scroller.remove();
		scroller = document.body.appendChild(createScroller({ clientHeight: 775, contentHeight: 775 }));
		const coords = mountEditor({ top: 200, bottom: 220 }, 463);
		coords.mockReturnValue({ left: 10, right: 10, top: 430, bottom: 450 });
		tiptap.view.dispatch(tiptap.state.tr.scrollIntoView());
		expect(scroller.scrollTop).toBe(40);

		tiptap.view.dom.blur();
		flushSync();
		expect(document.querySelector('.mobile-toolbar')).not.toBeInTheDocument();
		expect(scroller.scrollTop).toBe(40);
		expect(scroller.style.paddingBottom).toBe('40px');

		visualViewport.height = 775;
		visualViewport.dispatchEvent(new Event('resize'));
		flushSync();
		expect(scroller.style.paddingBottom).toBe('');
	});

	it('restores the scroller inline padding on unmount', async () => {
		scroller.remove();
		scroller = document.body.appendChild(
			createScroller({ clientHeight: 775, contentHeight: 775, inlinePaddingBottom: '10px' }),
		);

		const coords = mountEditor({ top: 200, bottom: 220 }, 463);
		expect(scroller.style.paddingBottom).toBe('10px');

		// Trigger shortfall padding: limit = 418, overlap = 450 + 8 - 418 = 40; max scroll is 10, shortfall = 30.
		coords.mockReturnValue({ left: 10, right: 10, top: 430, bottom: 450 });
		tiptap.view.dispatch(tiptap.state.tr.scrollIntoView());
		expect(scroller.style.paddingBottom).toBe('40px');

		await unmount(instance!);
		instance = undefined;
		expect(scroller.style.paddingBottom).toBe('10px');
	});
});
