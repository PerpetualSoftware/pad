import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';

vi.mock('$app/navigation', () => ({ goto: vi.fn(async () => {}), afterNavigate: vi.fn() }));
vi.mock('#lib/stores/breakpoint.svelte.ts', () => ({ viewport: { isMobile: false } }));
vi.mock('#lib/stores/auth.svelte.ts', () => ({ authStore: { userId: 'u1' } }));

import { navigating, page } from '$app/state';
import { afterNavigate, goto, type AfterNavigate } from '$app/navigation';
import { __resetChatSurfaceForTests } from '#lib/stores/chatSurface.svelte.ts';
import { createPaneController, type PaneController } from './paneHostController';

const navigation = navigating as { type: typeof navigating.type };
let controller: PaneController;

beforeEach(() => {
	vi.useFakeTimers();
	vi.spyOn(history, 'go').mockImplementation(() => {});
	vi.mocked(afterNavigate).mockClear();
	vi.mocked(goto).mockClear();
	navigation.type = null;
	page.url = new URL('http://localhost/alice/ws/tasks?item=TASK-2');
	page.state = { paneDepth: 1, paneOwned: false };
	(page as { shallow: unknown }).shallow = null;
	__resetChatSurfaceForTests();
	controller = createPaneController({
		getOpenItemRef: () => page.url.searchParams.get('item'),
		cancelFollow: vi.fn(),
		focusPaneRegion: vi.fn(),
		captureReturnFocus: vi.fn(),
		setBypassNavGuard: vi.fn()
	});
});

afterEach(() => {
	controller.clearPaneGo();
	__resetChatSurfaceForTests();
	vi.restoreAllMocks();
	vi.useRealTimers();
});

function popstate() {
	window.dispatchEvent(new PopStateEvent('popstate'));
}

function slowNavigation() {
	vi.advanceTimersByTime(10);
	navigation.type = 'popstate';
	popstate();
	vi.advanceTimersByTime(1990);
}

function settleAtBase() {
	page.url = new URL('http://localhost/alice/ws/tasks?item=TASK-1');
	page.state = { paneDepth: 0, paneOwned: false };
	navigation.type = null;
	for (const [callback] of vi.mocked(afterNavigate).mock.calls) {
		callback({ type: 'popstate', shallow: false } as AfterNavigate);
	}
}

function expectColdClose() {
	expect(controller.paneNavInFlight()).toBe(true);
	expect(goto).not.toHaveBeenCalled();
	settleAtBase();
	expect(goto).toHaveBeenCalledTimes(1);
	expect(goto).toHaveBeenCalledWith('/alice/ws/tasks', expect.objectContaining({ replaceState: true }));
	expect(controller.paneNavInFlight()).toBe(false);
}

describe('pane history traversal', () => {
	it('closes the cold base when popstate navigation takes 2000 ms', () => {
		controller.closeItemPane();
		slowNavigation();
		expectColdClose();
	});

	it('closes the cold base when the first popstate arrives at 700 ms', () => {
		controller.closeItemPane();
		vi.advanceTimersByTime(700);
		popstate();
		expectColdClose();
	});

	it('resets a detached pane to the new ref after a slow navigation', () => {
		page.state = { paneDepth: 2, paneOwned: false };
		controller.openItemPaneByRef('TASK-9');
		expect(history.go).toHaveBeenCalledWith(-2);
		slowNavigation();
		expect(goto).not.toHaveBeenCalled();
		settleAtBase();
		expect(goto).toHaveBeenCalledTimes(1);
		expect(goto).toHaveBeenCalledWith(
			'/alice/ws/tasks?item=TASK-9',
			expect.objectContaining({ replaceState: true })
		);
		expect(controller.paneNavInFlight()).toBe(false);
	});

	it('gives up after 3000 ms without a popstate', () => {
		controller.closeItemPane();
		vi.advanceTimersByTime(2999);
		expect(controller.paneNavInFlight()).toBe(true);
		vi.advanceTimersByTime(1);
		expect(controller.paneNavInFlight()).toBe(false);
		expect(goto).not.toHaveBeenCalled();
	});

	it('releases the guard 500 ms after popstate when navigation is idle', () => {
		controller.closeItemPane();
		vi.advanceTimersByTime(10);
		popstate();
		vi.advanceTimersByTime(499);
		expect(controller.paneNavInFlight()).toBe(true);
		vi.advanceTimersByTime(1);
		expect(controller.paneNavInFlight()).toBe(false);
	});

	it('releases the guard at the next timer when a goto takes over', () => {
		controller.closeItemPane();
		slowNavigation();
		navigation.type = 'goto';
		vi.advanceTimersByTime(9);
		expect(controller.paneNavInFlight()).toBe(true);
		vi.advanceTimersByTime(1);
		expect(controller.paneNavInFlight()).toBe(false);
	});

	it('ignores a second close while the first is still resolving at 2000 ms', () => {
		controller.closeItemPane();
		slowNavigation();
		controller.closeItemPane();
		expect(history.go).toHaveBeenCalledTimes(1);
	});

	it('does not arm a timer for a popstate after clearPaneGo', () => {
		controller.closeItemPane();
		controller.clearPaneGo();
		popstate();
		expect(vi.getTimerCount()).toBe(0);
	});
});
