// TASK-4315 PR 4: the standalone phone thread fits the visual viewport while the
// keyboard is up, so its composer is never covered (the page owns the box, not the Composer).
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, cleanup } from '@testing-library/svelte';
import { createRawSnippet, tick, flushSync } from 'svelte';
import { kb } from '#lib/chat/uiKeyboard.fixture.svelte.ts';

const vp = vi.hoisted(() => ({ mobile: true, route: '/messages/[n]' }));
vi.mock('$app/state', () => ({
	page: {
		url: new URL('http://localhost/messages/3'),
		get route() {
			return { id: vp.route };
		}
	}
}));
vi.mock('$app/navigation', () => ({ goto: vi.fn() }));
vi.mock('#lib/stores/breakpoint.svelte.ts', () => ({
	viewport: {
		get isMobile() {
			return vp.mobile;
		}
	}
}));
vi.mock('#lib/stores/ui.svelte.ts', () => ({
	uiStore: {
		get keyboardVisible() {
			return kb.visible;
		}
	}
}));
vi.mock('#lib/stores/auth.svelte.ts', () => {
	const load = async () => ({ authenticated: true });
	return {
		authStore: {
			load,
			ensureLoaded: load,
			onIdentityChange: () => () => {},
			authenticated: true
		}
	};
});
vi.mock('#lib/stores/chatSetting.svelte.ts', () => ({ chatSetting: { enabled: true } }));

import Layout from './+layout.svelte';

const child = createRawSnippet(() => ({ render: () => `<div>child</div>` }));
const settle = async () => {
	for (let i = 0; i < 6; i++) {
		await Promise.resolve();
		await tick();
		flushSync();
	}
};
const main = () => document.querySelector<HTMLElement>('.messages-main')!;

beforeEach(() => {
	kb.visible = false;
	vp.mobile = true;
	vp.route = '/messages/[n]';
});
afterEach(() => {
	cleanup();
	kb.visible = false;
	Reflect.deleteProperty(window, 'visualViewport');
	vi.restoreAllMocks();
	vi.unstubAllGlobals();
});

describe('in-shell thread and the keyboard', () => {
	it('fits the thread within its parent edges and clears the fit when the keyboard closes', async () => {
		vp.mobile = false;
		vi.stubGlobal('innerWidth', 1024);
		const vv = Object.assign(new EventTarget(), { height: 430, offsetTop: 12 });
		Object.defineProperty(window, 'visualViewport', { configurable: true, value: vv });
		render(Layout, { props: { children: child } });
		await settle();
		const rect = vi.spyOn(main().parentElement!, 'getBoundingClientRect')
			.mockReturnValue(new DOMRect(260, 0, 740, 800));
		expect(main().style.position).toBe('');
		kb.visible = true;
		await settle();
		expect(main().style.position).toBe('fixed');
		expect(main().style.top).toBe('12px');
		expect(main().style.height).toBe('430px');
		expect(main().style.left).toBe('260px');
		expect(main().style.right).toBe('24px');
		expect(rect).toHaveBeenCalledTimes(1);

		vv.height = 400;
		vv.dispatchEvent(new Event('resize'));
		await vi.waitFor(() => expect(main().style.height).toBe('400px'));
		expect(rect).toHaveBeenCalledTimes(1);
		expect(main().style.left).toBe('260px');
		expect(main().style.right).toBe('24px');

		// A rotation resizes the window while the keyboard stays up: the edges follow.
		vi.stubGlobal('innerWidth', 1366);
		rect.mockReturnValue(new DOMRect(300, 0, 1000, 800));
		window.dispatchEvent(new Event('resize'));
		await settle();
		expect(rect).toHaveBeenCalledTimes(2);
		expect(main().style.position).toBe('fixed');
		expect(main().style.left).toBe('300px');
		expect(main().style.right).toBe('66px');
		vi.stubGlobal('innerWidth', 1024);

		kb.visible = false;
		await settle();
		for (const prop of ['position', 'top', 'height', 'left', 'right']) {
			expect(main().style.getPropertyValue(prop)).toBe('');
		}
		// Closed, a window resize measures nothing.
		window.dispatchEvent(new Event('resize'));
		expect(rect).toHaveBeenCalledTimes(2);
		rect.mockReturnValue(new DOMRect(280, 0, 720, 800));
		kb.visible = true;
		await settle();
		expect(main().style.left).toBe('280px');
		expect(main().style.right).toBe('24px');
		expect(rect).toHaveBeenCalledTimes(3);
	});

	it('the inbox is not fitted in the shell', async () => {
		vp.mobile = false;
		vp.route = '/messages';
		const vv = Object.assign(new EventTarget(), { height: 430, offsetTop: 12 });
		Object.defineProperty(window, 'visualViewport', { configurable: true, value: vv });
		kb.visible = true;
		render(Layout, { props: { children: child } });
		await settle();
		for (const prop of ['position', 'top', 'height', 'left', 'right']) {
			expect(main().style.getPropertyValue(prop)).toBe('');
		}
	});
});

describe('standalone thread and the keyboard', () => {
	it('keeps the CSS height with no keyboard, and fits the visual viewport box while it is up', async () => {
		const vv = Object.assign(new EventTarget(), { height: 800, offsetTop: 0 });
		Object.defineProperty(window, 'visualViewport', { configurable: true, value: vv });
		render(Layout, { props: { children: child } });
		await settle();
		expect(main().style.height).toBe('');
		vv.height = 430;
		vv.offsetTop = 12;
		kb.visible = true;
		await settle();
		expect(main().style.position).toBe('fixed');
		expect(main().style.top).toBe('12px');
		expect(main().style.height).toBe('430px');
		kb.visible = false;
		await settle();
		expect(main().style.height).toBe('');
		expect(main().style.position).toBe('');
	});

	it('the inbox (not a thread) is not fitted', async () => {
		vp.route = '/messages';
		const vv = Object.assign(new EventTarget(), { height: 430, offsetTop: 0 });
		Object.defineProperty(window, 'visualViewport', { configurable: true, value: vv });
		kb.visible = true;
		render(Layout, { props: { children: child } });
		await settle();
		expect(main().style.height).toBe('');
	});
});
