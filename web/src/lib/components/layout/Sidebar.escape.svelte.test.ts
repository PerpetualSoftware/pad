// Escape closes the phone drawer wherever focus is, and a layer in front of it first.
import { afterAll, afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, render } from '@testing-library/svelte';
import { createRawSnippet, flushSync, tick } from 'svelte';

// The breakpoint is read when its module loads, so the phone width is set before any import.
const { realMatchMedia } = vi.hoisted(() => {
	const real = globalThis.matchMedia;
	globalThis.matchMedia = ((media: string) => ({
		matches: true, media, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false
	})) as unknown as typeof globalThis.matchMedia;
	return { realMatchMedia: real };
});
afterAll(() => {
	globalThis.matchMedia = realMatchMedia;
});

vi.mock('$lib/api/client', () => ({
	api: { health: vi.fn(async () => ({ version: 'dev', commit: 'abcdef0' })), collections: { list: vi.fn(async () => []) } },
	isPlanLimitError: () => false,
	planLimitMessage: () => ''
}));

import Sidebar from './Sidebar.svelte';
import DockedSheet from './DockedSheet.svelte';
import { uiStore } from '$lib/stores/ui.svelte';
import { coveredPage, __resetCoveredPageForTests } from '$lib/stores/coveredPage.svelte';
import { hasForeignEscapeOwner, __resetViewerBackdropForTests } from '$lib/a11y/viewerBackdrop';
import { ESCAPE_PRIORITY, pushEscapeHandler, runTopEscape, topEscapePriority, _resetEscapeStackForTests } from '$lib/stores/escapeStack';

// jsdom has no animations. The outro never ends, so a closed sheet is removed by hand.
Element.prototype.animate ??= () => ({ cancel() {}, onfinish: null, currentTime: 0, startTime: 0, finished: Promise.resolve() }) as unknown as Animation;

const pane = vi.fn(() => true);
function route(e: KeyboardEvent) {
	if (e.key !== 'Escape' || hasForeignEscapeOwner() || e.repeat) return;
	if (runTopEscape(e)) e.preventDefault();
}
function escape(target: Element = document.body, repeat = false) {
	target.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true, repeat }));
	flushSync();
}

const removeSheets = () => document.querySelectorAll('[role="dialog"]').forEach((el) => el.remove());

beforeEach(async () => {
	pane.mockClear();
	_resetEscapeStackForTests();
	pushEscapeHandler(pane, ESCAPE_PRIORITY.pane);
	uiStore.closeSidebar();
	render(Sidebar);
	uiStore.openSidebar();
	await tick();
	flushSync();
	expect(uiStore.isMobile).toBe(true);
});
afterEach(() => {
	window.removeEventListener('keydown', route);
	cleanup();
	__resetCoveredPageForTests();
	__resetViewerBackdropForTests();
	document.body.innerHTML = '';
});

describe.each([[true], [false]])('the phone drawer, with a route that runs the stack: %s', (driven) => {
	beforeEach(() => {
		if (driven) window.addEventListener('keydown', route);
	});

	it.each([
		['the page body', () => document.body],
		['a control in the drawer', () => document.querySelector<HTMLElement>('.search-btn')!]
	])('closes with focus on %s, and only it', (_, from) => {
		const target = from();
		target.focus();
		escape(target);
		expect(uiStore.sidebarOpen).toBe(false);
		expect(pane).not.toHaveBeenCalled();
		expect(topEscapePriority()).toBe(ESCAPE_PRIORITY.pane);
		escape();
		expect(pane).toHaveBeenCalledTimes(driven ? 1 : 0);
	});

	it('ignores a held key, which closes nothing under it either', () => {
		escape(document.body, true);
		expect(uiStore.sidebarOpen).toBe(true);
		expect(pane).not.toHaveBeenCalled();
	});
});

it('lets the notification panel opened from the drawer close first', async () => {
	document.querySelector<HTMLElement>('.bell-btn')!.click();
	flushSync();
	expect(coveredPage.active).toBe(true);
	escape();
	expect(coveredPage.active).toBe(false);
	expect(uiStore.sidebarOpen).toBe(true);
	removeSheets();
	escape();
	expect(uiStore.sidebarOpen).toBe(false);
});

it('leaves Escape to a sheet that covers it, even one that yields to an open menu', async () => {
	const onclose = vi.fn(() => void sheet.rerender({ open: false }));
	// The chat sheet passes this check.
	const escapeBlocked = () => (topEscapePriority() ?? 0) >= ESCAPE_PRIORITY.menu;
	const sheet = render(DockedSheet, {
		props: { open: true, onclose, label: 'Chat', escapeBlocked, children: createRawSnippet(() => ({ render: () => '<p>Hi</p>' })) }
	});
	flushSync();
	escape();
	expect(onclose).toHaveBeenCalledTimes(1);
	expect(uiStore.sidebarOpen).toBe(true);
	await tick();
	flushSync();
	removeSheets();
	escape();
	expect(uiStore.sidebarOpen).toBe(false);
});
