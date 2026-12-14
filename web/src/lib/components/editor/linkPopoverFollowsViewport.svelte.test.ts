// BUG-4986: EditorLinkPopover must clamp to the visual viewport and follow the
// link when the on-screen keyboard opens or a nested scroll container moves.
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { mount, unmount, flushSync } from 'svelte';
import { Editor } from '@tiptap/core';
import StarterKit from '@tiptap/starter-kit';
import { SafeLink, SAFE_LINK_OPTIONS } from './extensions/safeLink';

vi.mock('$app/navigation', () => ({
	goto: vi.fn(),
}));

const EditorLinkPopover = (await import('./EditorLinkPopover.svelte')).default;

const DOC = '<p>Read <a href="https://example.com">this link</a> here.</p>';
// Pos 1..5 is "Read ", pos 6..15 is "this link", pos 15..21 is " here."
const POS_INSIDE_LINK = 9;
const POS_OUTSIDE_LINK = 2;

class FakeVisualViewport extends EventTarget {
	width = 400;
	height = 800;
	offsetLeft = 0;
	offsetTop = 0;
	pageTop = 0;
	pageLeft = 0;
}

type Rect = { left: number; right: number; top: number; bottom: number };

let target: HTMLDivElement;
let editorHost: HTMLDivElement;
let editor: Editor;
let app: Record<string, unknown> | null = null;
let fakeVV: FakeVisualViewport;
let linkRect: Rect;

let origVisualViewport: PropertyDescriptor | undefined;
let origInnerWidth: PropertyDescriptor | undefined;
let origInnerHeight: PropertyDescriptor | undefined;

function mountPopover() {
	target = document.body.appendChild(document.createElement('div'));
	app = mount(EditorLinkPopover, {
		target,
		props: { editor },
	}) as Record<string, unknown>;
	flushSync();
}

function getPopover(): HTMLElement | null {
	return target.querySelector<HTMLElement>('.link-popover');
}

function showPopover() {
	editor.commands.setTextSelection(POS_INSIDE_LINK);
	flushSync();
}

function flushFrame() {
	vi.advanceTimersToNextFrame();
	flushSync();
}

beforeEach(() => {
	vi.useFakeTimers();

	origVisualViewport = Object.getOwnPropertyDescriptor(window, 'visualViewport');
	origInnerWidth = Object.getOwnPropertyDescriptor(window, 'innerWidth');
	origInnerHeight = Object.getOwnPropertyDescriptor(window, 'innerHeight');

	fakeVV = new FakeVisualViewport();
	Object.defineProperty(window, 'visualViewport', {
		configurable: true,
		value: fakeVV,
	});
	Object.defineProperty(window, 'innerWidth', {
		configurable: true,
		value: 400,
	});
	Object.defineProperty(window, 'innerHeight', {
		configurable: true,
		value: 800,
	});

	linkRect = { left: 160, right: 240, top: 680, bottom: 700 };

	document.body.innerHTML = '';
	editorHost = document.body.appendChild(document.createElement('div'));
	editor = new Editor({
		element: editorHost,
		content: DOC,
		extensions: [
			StarterKit.configure({ link: false }),
			SafeLink.configure(SAFE_LINK_OPTIONS),
		],
	});

	vi.spyOn(editor.view, 'coordsAtPos').mockImplementation(() => ({ ...linkRect }));
});

afterEach(() => {
	if (app) {
		unmount(app as never);
		app = null;
	}
	editor.destroy();

	vi.unstubAllGlobals();

	if (origVisualViewport) {
		Object.defineProperty(window, 'visualViewport', origVisualViewport);
	} else {
		delete (window as unknown as Record<string, unknown>).visualViewport;
	}
	if (origInnerWidth) {
		Object.defineProperty(window, 'innerWidth', origInnerWidth);
	}
	if (origInnerHeight) {
		Object.defineProperty(window, 'innerHeight', origInnerHeight);
	}

	vi.restoreAllMocks();
	vi.useRealTimers();
});

describe('EditorLinkPopover follows viewport and scroll (BUG-4986)', () => {
	it('repositions when the keyboard opens and shrinks visualViewport after showing', () => {
		mountPopover();
		showPopover();

		const popover = getPopover();
		expect(popover).not.toBeNull();
		expect(popover!.style.top).toBe('704px');
		expect(popover!.style.left).toBe('20px');

		// Keyboard opens: visualViewport shrinks to 450 and the link scrolls up & shifts horizontally.
		fakeVV.height = 450;
		linkRect = { left: 220, right: 300, top: 280, bottom: 300 };
		fakeVV.dispatchEvent(new Event('resize'));
		flushFrame();

		const updated = getPopover();
		expect(updated).not.toBeNull();
		expect(updated!.style.top).toBe('304px');
		expect(updated!.style.left).toBe('80px');
	});

	it('clamps to the visible area where offsetTop repeats the page scroll (iOS)', () => {
		vi.stubGlobal('scrollY', 301);
		fakeVV.height = 364;
		fakeVV.offsetTop = 301;
		fakeVV.pageTop = 301;
		linkRect = { left: 200, right: 260, top: 420, bottom: 440 };

		mountPopover();
		showPopover();

		// Clamped client y = height (364) - 60 - padding (8) = 296;
		// CSS top adds the 301px offset so the fixed popover renders at client y 296.
		expect(document.querySelector<HTMLElement>('.link-popover')!.style.top).toBe('597px');
	});

	it('offsets CSS top for a link in the visible area when iOS scrolls the window', () => {
		vi.stubGlobal('innerHeight', 452);
		vi.stubGlobal('scrollY', 308);
		fakeVV.height = 364;
		fakeVV.offsetTop = 308;
		fakeVV.pageTop = 308;
		linkRect = { left: 200, right: 260, top: 186, bottom: 206 };

		mountPopover();
		showPopover();

		// Client y = bottom (206) + 4 = 210; CSS top = 210 + 308 = 518.
		expect(getPopover()!.style.top).toBe('518px');
	});

	it('clamps vertical position to visualViewport rather than window.innerHeight', () => {
		fakeVV.height = 450;
		fakeVV.offsetTop = 0;
		linkRect = { left: 200, right: 260, top: 420, bottom: 440 };

		mountPopover();
		showPopover();

		const popover = getPopover();
		expect(popover).not.toBeNull();
		// Max y = offsetTop (0) + height (450) - 60 - padding (8) = 382
		expect(parseFloat(popover!.style.top)).toBeLessThanOrEqual(382);
		expect(popover!.style.top).toBe('382px');
	});

	it('updates position when a nested scroll container scrolls', () => {
		linkRect = { left: 200, right: 260, top: 480, bottom: 500 };

		mountPopover();
		showPopover();

		const popover = getPopover();
		expect(popover).not.toBeNull();
		expect(popover!.style.top).toBe('504px');

		const scrollPane = document.body.appendChild(document.createElement('div'));
		linkRect = { left: 200, right: 260, top: 200, bottom: 220 };
		// Real scroll events do not bubble; capture on document must catch them.
		scrollPane.dispatchEvent(new Event('scroll'));
		flushFrame();

		expect(getPopover()!.style.top).toBe('224px');
	});

	it('stays hidden after selection leaves the link and the viewport resizes', () => {
		mountPopover();
		showPopover();
		expect(getPopover()).not.toBeNull();

		editor.commands.setTextSelection(POS_OUTSIDE_LINK);
		flushSync();
		expect(getPopover()).toBeNull();

		fakeVV.height = 450;
		fakeVV.dispatchEvent(new Event('resize'));
		flushFrame();

		expect(getPopover()).toBeNull();
	});

	it('removes all resize and scroll listeners on hide and on unmount', () => {
		const vvAddSpy = vi.spyOn(fakeVV, 'addEventListener');
		const vvRemoveSpy = vi.spyOn(fakeVV, 'removeEventListener');
		const docAddSpy = vi.spyOn(document, 'addEventListener');
		const docRemoveSpy = vi.spyOn(document, 'removeEventListener');

		const isViewportEvent = (type: string) => type === 'resize' || type === 'scroll';

		mountPopover();
		showPopover();
		expect(getPopover()).not.toBeNull();

		const vvAddsOnFirstShow = vvAddSpy.mock.calls.filter(([type]) => isViewportEvent(type));
		const docAddsOnFirstShow = docAddSpy.mock.calls.filter(([type]) => isViewportEvent(type));
		expect(vvAddsOnFirstShow.length).toBeGreaterThan(0);
		expect(docAddsOnFirstShow.length).toBeGreaterThan(0);

		// Hiding via selection moving outside the link must remove every added listener.
		editor.commands.setTextSelection(POS_OUTSIDE_LINK);
		flushSync();
		expect(getPopover()).toBeNull();

		for (const [type, listener] of vvAddsOnFirstShow) {
			expect(
				vvRemoveSpy.mock.calls.some(([rType, rListener]) => rType === type && rListener === listener)
			).toBe(true);
		}
		for (const [type, listener] of docAddsOnFirstShow) {
			expect(
				docRemoveSpy.mock.calls.some(
					([rType, rListener, rOpts]) =>
						rType === type &&
						rListener === listener &&
						(rOpts === true || (typeof rOpts === 'object' && rOpts?.capture === true))
				)
			).toBe(true);
		}

		// Reset spies, show again, then unmount: every listener must be removed again.
		vvAddSpy.mockClear();
		vvRemoveSpy.mockClear();
		docAddSpy.mockClear();
		docRemoveSpy.mockClear();

		showPopover();
		expect(getPopover()).not.toBeNull();

		const vvAddsOnSecondShow = vvAddSpy.mock.calls.filter(([type]) => isViewportEvent(type));
		const docAddsOnSecondShow = docAddSpy.mock.calls.filter(([type]) => isViewportEvent(type));
		expect(vvAddsOnSecondShow.length).toBeGreaterThan(0);
		expect(docAddsOnSecondShow.length).toBeGreaterThan(0);

		unmount(app as never);
		app = null;
		flushSync();

		for (const [type, listener] of vvAddsOnSecondShow) {
			expect(
				vvRemoveSpy.mock.calls.some(([rType, rListener]) => rType === type && rListener === listener)
			).toBe(true);
		}
		for (const [type, listener] of docAddsOnSecondShow) {
			expect(
				docRemoveSpy.mock.calls.some(
					([rType, rListener, rOpts]) =>
						rType === type &&
						rListener === listener &&
						(rOpts === true || (typeof rOpts === 'object' && rOpts?.capture === true))
				)
			).toBe(true);
		}
	});
});
