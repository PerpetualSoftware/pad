// The phone header stays on screen while the keyboard is up (BUG-5318). jsdom does not
// scroll or lay out: this pins the CSS top computed from geometry recorded on iOS.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render } from '@testing-library/svelte';
import { flushSync } from 'svelte';
import { kb } from '#lib/chat/uiKeyboard.fixture.svelte.ts';

vi.mock('$app/navigation', () => ({ goto: vi.fn(), afterNavigate: vi.fn() }));
vi.mock('$app/state', () => ({
	page: { url: new URL('http://localhost/u/ws/tasks'), params: { username: 'u', workspace: 'ws' }, state: {} }
}));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: { workspaces: [], current: { slug: 'ws', owner_username: 'u', name: 'WS' } }
}));
vi.mock('#lib/stores/ui.svelte.ts', () => ({
	uiStore: {
		isMobile: true,
		get keyboardVisible() {
			return kb.visible;
		}
	}
}));

import { goto, type AfterNavigate } from '$app/navigation';
import MobileContextBar from './MobileContextBar.svelte';
import { recordNavigation, __resetInAppHistoryForTests } from '#lib/nav/inAppHistory.ts';
import { coveredPage, __resetCoveredPageForTests } from '#lib/stores/coveredPage.svelte.ts';

type Geometry = { height: number; offsetTop: number; pageTop: number; scale?: number };
let rafQueue: Array<{ id: number; cb: FrameRequestCallback }> = [];
let rafId = 0;

function stubViewport(geometry: Geometry, scrollY: number) {
	vi.stubGlobal('innerHeight', 452);
	vi.stubGlobal('scrollY', scrollY);
	const vv = Object.assign(new EventTarget(), { width: 390, offsetLeft: 0, pageLeft: 0, scale: 1, ...geometry });
	vi.stubGlobal('visualViewport', vv);
	return vv;
}
const ios = () => stubViewport({ height: 364, offsetTop: 308, pageTop: 308 }, 308);

function setKeyboard(up: boolean) {
	kb.visible = up;
	flushSync();
}
function frame() {
	const queue = rafQueue;
	rafQueue = [];
	for (const f of queue) f.cb(0);
	flushSync();
}
const overPane = () => document.querySelector('.context-bar')!.classList.contains('over-pane');
const inlineTop = () => document.querySelector<HTMLElement>('.context-bar')!.style.top;

beforeEach(() => {
	kb.visible = false;
	rafQueue = [];
	vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => {
		rafQueue.push({ id: ++rafId, cb });
		return rafId;
	});
	vi.stubGlobal('cancelAnimationFrame', (id: number) => {
		rafQueue = rafQueue.filter((f) => f.id !== id);
	});
});
afterEach(() => {
	cleanup();
	__resetCoveredPageForTests();
	vi.restoreAllMocks();
	vi.unstubAllGlobals();
});

describe('MobileContextBar with the on-screen keyboard up', () => {
	it('sits at the top of the visible area when iOS has scrolled the window', () => {
		ios();
		render(MobileContextBar);
		expect(inlineTop()).toBe('');
		setKeyboard(true);
		expect(inlineTop()).toBe('308px');
	});

	it('goes over the item pane only while moved, and not over an overlay that covers the page', () => {
		ios();
		render(MobileContextBar);
		expect(overPane()).toBe(false);
		setKeyboard(true);
		expect(overPane()).toBe(true);
		const leave = coveredPage.enter({ keepBottomNav: false });
		flushSync();
		expect(overPane()).toBe(false);
		leave();
		flushSync();
		expect(overPane()).toBe(true);
		setKeyboard(false);
		expect(overPane()).toBe(false);
	});

	it('follows viewport and window scrolls, at most once per frame', () => {
		const vv = ios();
		render(MobileContextBar);
		setKeyboard(true);

		vi.stubGlobal('scrollY', 120);
		Object.assign(vv, { offsetTop: 120, pageTop: 120 });
		vv.dispatchEvent(new Event('scroll'));
		vv.dispatchEvent(new Event('resize'));
		window.dispatchEvent(new Event('scroll'));
		expect(rafQueue).toHaveLength(1);
		expect(inlineTop()).toBe('308px');
		frame();
		expect(inlineTop()).toBe('120px');

		vi.stubGlobal('scrollY', 200);
		Object.assign(vv, { offsetTop: 200, pageTop: 200 });
		window.dispatchEvent(new Event('scroll'));
		frame();
		expect(inlineTop()).toBe('200px');
	});

	it('goes back to the stylesheet and drops a pending frame when the keyboard closes', () => {
		const vv = ios();
		render(MobileContextBar);
		setKeyboard(true);
		expect(inlineTop()).toBe('308px');
		vv.dispatchEvent(new Event('scroll'));
		expect(rafQueue).toHaveLength(1);
		setKeyboard(false);
		expect(inlineTop()).toBe('');
		expect(rafQueue).toHaveLength(0);
	});

	it('is not moved while the page is zoomed, and tolerates a scale just off 1', () => {
		const vv = stubViewport({ height: 200, offsetTop: 90, pageTop: 90, scale: 2 }, 0);
		render(MobileContextBar);
		setKeyboard(true);
		expect(inlineTop()).toBe('');
		vv.scale = 1.001;
		vv.dispatchEvent(new Event('resize'));
		frame();
		expect(inlineTop()).toBe('90px');
	});

	it('sets no inline top when nothing is scrolled, as on Android', () => {
		stubViewport({ height: 364, offsetTop: 0, pageTop: 0 }, 0);
		render(MobileContextBar);
		setKeyboard(true);
		expect(inlineTop()).toBe('');
	});

	it('sets no inline top without a visualViewport', () => {
		vi.stubGlobal('scrollY', 308);
		vi.stubGlobal('visualViewport', undefined);
		render(MobileContextBar);
		setKeyboard(true);
		expect(inlineTop()).toBe('');
	});

	it('removes its listeners and cancels a pending frame on unmount', () => {
		const vv = ios();
		const add = vi.spyOn(vv, 'addEventListener');
		const remove = vi.spyOn(vv, 'removeEventListener');
		const removeWindow = vi.spyOn(window, 'removeEventListener');
		const { unmount } = render(MobileContextBar);
		expect(add).not.toHaveBeenCalled();
		setKeyboard(true);
		const added = add.mock.calls.map(([type, fn]) => [type, fn]);
		expect(added.map(([type]) => type).sort()).toEqual(['resize', 'scroll']);
		vv.dispatchEvent(new Event('scroll'));
		expect(rafQueue).toHaveLength(1);
		unmount();
		expect(remove.mock.calls.map(([type, fn]) => [type, fn])).toEqual(added);
		expect(removeWindow.mock.calls.some(([type, fn]) => type === 'scroll' && fn === added[0][1])).toBe(true);
		expect(rafQueue).toHaveLength(0);
	});
});

describe('MobileContextBar Back', () => {
	const savedState: unknown = history.state;
	afterEach(() => {
		history.replaceState(savedState, '');
		__resetInAppHistoryForTests();
	});

	it('Back goes to the parent page after returning to the page Pad was entered on', () => {
		const visit = (type: AfterNavigate['type'], pathname: string, historyIndex: number) => {
			history.replaceState({ 'sveltekit:metadata': { historyIndex } }, '');
			const to = { url: new URL(pathname, 'http://localhost') };
			recordNavigation({ type, to } as AfterNavigate);
		};
		visit('enter', '/u/ws/tasks', 100);
		visit('link', '/u/ws/docs', 101);
		visit('popstate', '/u/ws/tasks', 100);
		const back = vi.spyOn(history, 'back').mockImplementation(() => {});

		render(MobileContextBar);
		document.querySelector<HTMLButtonElement>('.cb-back')!.click();

		expect(back).not.toHaveBeenCalled();
		expect(goto).toHaveBeenCalledExactlyOnceWith('/u/ws', { replaceState: true });
	});
});
