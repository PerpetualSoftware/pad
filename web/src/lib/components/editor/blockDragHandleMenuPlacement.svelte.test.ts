import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { Editor } from '@tiptap/core';
import StarterKit from '@tiptap/starter-kit';
import { BlockDragHandle } from './block-drag-handle';

class TestViewport extends EventTarget {
	width = 402;
	height = 760;
	offsetTop = 0;
	pageTop = 0;
	pageLeft = 0;
}

describe('BUG-5173 — block menu placement', () => {
	let wrapper: HTMLElement;
	let editor: Editor;
	let handle: HTMLElement;
	let menu: HTMLElement;
	let viewport: TestViewport;
	let handleTop: number;

	beforeEach(() => {
		vi.useFakeTimers();
		viewport = new TestViewport();
		vi.stubGlobal('visualViewport', viewport);
		vi.stubGlobal('innerWidth', viewport.width);
		vi.stubGlobal('innerHeight', 760);
		vi.stubGlobal('scrollY', 0);

		wrapper = document.body.appendChild(document.createElement('div'));
		editor = new Editor({
			element: wrapper,
			extensions: [StarterKit, BlockDragHandle],
			content: '<p>alpha</p><p>bravo</p>',
		});
		// Arm the handle through selection since jsdom lacks hover hit testing.
		wrapper.click();
		editor.commands.setTextSelection(3);
		handle = wrapper.querySelector<HTMLElement>('.block-drag-handle')!;
		menu = document.querySelector<HTMLElement>('.block-context-menu')!;
		handleTop = 349;
		vi.spyOn(handle, 'getBoundingClientRect').mockImplementation(
			() => new DOMRect(28, handleTop, 44, 44),
		);
		vi.spyOn(menu, 'offsetWidth', 'get').mockReturnValue(180);
		vi.spyOn(menu, 'offsetHeight', 'get').mockImplementation(() => {
			if (menu.style.display === 'none') return 0;
			return menu.style.maxHeight ? Math.min(392, parseFloat(menu.style.maxHeight)) : 392;
		});
	});

	afterEach(() => {
		editor.destroy();
		wrapper.remove();
		vi.restoreAllMocks();
		vi.unstubAllGlobals();
		vi.useRealTimers();
	});

	function openMenu() {
		handle.dispatchEvent(new MouseEvent('mousedown', { bubbles: true }));
		window.dispatchEvent(new MouseEvent('mouseup'));
		expect(menu.style.display).toBe('block');
	}

	// jsdom has no layout. Resolve either fixed edge using the rendered height.
	function menuBottom() {
		return menu.style.bottom
			? window.innerHeight - parseFloat(menu.style.bottom)
			: parseFloat(menu.style.top) + menu.offsetHeight;
	}

	it('opens 4px below the handle when there is room', () => {
		handleTop = 154;
		openMenu();
		expect(menu.style.top).toBe('202px');
		expect(menu.style.left).toBe('20px');
	});

	it('keeps the menu above the keyboard even when the layout viewport is taller', () => {
		viewport.height = 432;
		openMenu();
		expect(menuBottom()).toBeLessThanOrEqual(432);
	});

	it('limits the menu height without overlapping the handle when neither side fits', () => {
		openMenu();
		const bottom = menuBottom();
		expect(bottom <= 349 || bottom - menu.offsetHeight >= 393).toBe(true);
		expect(parseFloat(menu.style.maxHeight)).toBeLessThanOrEqual(760 - 393);
		expect(menu.offsetHeight).toBeGreaterThan(0);
	});

	it('stays above the displayed bottom navigation', () => {
		const nav = wrapper.appendChild(document.createElement('nav'));
		nav.className = 'bottom-nav';
		vi.spyOn(nav, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 704, 402, 56));
		openMenu();
		expect(menuBottom()).toBeLessThanOrEqual(704);
	});

	it('follows the handle and restores full height when the keyboard closes', () => {
		handleTop = 154;
		viewport.height = 432;
		viewport.pageTop = viewport.offsetTop = 328;
		vi.stubGlobal('innerHeight', 432);
		vi.stubGlobal('scrollY', 328);
		openMenu();
		const initialTop = menu.style.top;

		handleTop = 482;
		viewport.height = 760;
		viewport.pageTop = viewport.offsetTop = 0;
		vi.stubGlobal('innerHeight', 760);
		vi.stubGlobal('scrollY', 0);
		viewport.dispatchEvent(new Event('resize'));
		vi.advanceTimersToNextFrame();

		expect(menuBottom()).toBe(482 - 4);
		expect(menu.style.top).toBe('');
		expect(menu.style.maxHeight).toBe('');
		expect(initialTop).toBe(`${198 + 4 + 328}px`);
	});

	it('cancels pending placement and ignores viewport changes after closing', () => {
		openMenu();
		window.dispatchEvent(new Event('resize'));
		viewport.dispatchEvent(new Event('scroll'));
		vi.advanceTimersToNextFrame();
		expect(handle.getBoundingClientRect).toHaveBeenCalledTimes(2);

		viewport.dispatchEvent(new Event('scroll'));
		document.querySelector<HTMLElement>('.block-menu-backdrop')!.click();
		expect(menu.style.display).toBe('none');
		const closedStyle = menu.style.cssText;
		handleTop = 154;
		viewport.dispatchEvent(new Event('resize'));
		vi.advanceTimersToNextFrame();
		expect(menu.style.cssText).toBe(closedStyle);
		expect(handle.getBoundingClientRect).toHaveBeenCalledTimes(2);
	});
});
