// TASK-2202 — the toast live regions exist before any toast does, errors go to
// the assertive one, hover and focus hold a toast, and a link toast answers
// Space as well as Enter (but not keys pressed on its own buttons).
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render } from '@testing-library/svelte';
import { flushSync, tick } from 'svelte';

const nav = vi.hoisted(() => ({ goto: [] as string[] }));
vi.mock('$app/navigation', () => ({
	goto: vi.fn(async (url: string) => {
		nav.goto.push(url);
	})
}));

import ToastContainer from './ToastContainer.svelte';
import { toastStore } from '$lib/stores/toast.svelte';
import toastSource from './ToastContainer.svelte?raw';

const regions = (c: HTMLElement) => ({
	polite: c.querySelector('[aria-live="polite"]') as HTMLElement | null,
	assertive: c.querySelector('[aria-live="assertive"]') as HTMLElement | null
});

// jsdom has no Web Animations API, which Svelte's fly/fade transitions use.
// A stand-in that finishes at once: these tests are about announcements and
// timers, not motion.
if (!('animate' in Element.prototype)) {
	(Element.prototype as unknown as { animate: unknown }).animate = function () {
		const animation = {
			onfinish: null as null | (() => void),
			cancel() {},
			finish() {},
			currentTime: 0,
			addEventListener() {},
			finished: Promise.resolve()
		};
		queueMicrotask(() => animation.onfinish?.());
		return animation;
	};
}

beforeEach(() => {
	nav.goto.length = 0;
	toastStore.clearAll();
});
afterEach(() => {
	cleanup();
	toastStore.clearAll();
	vi.useRealTimers();
});

describe('ToastContainer announcements (TASK-2202)', () => {
	it('both live regions are mounted and empty before any toast exists', () => {
		const { container } = render(ToastContainer);
		const r = regions(container);
		expect(r.polite, 'polite region exists with no toasts').not.toBeNull();
		expect(r.assertive, 'assertive region exists with no toasts').not.toBeNull();
		expect(r.polite!.textContent?.trim()).toBe('');
		expect(r.assertive!.textContent?.trim()).toBe('');
	});

	it('an error is announced in the assertive region, a success in the polite one, each once', async () => {
		const { container } = render(ToastContainer);
		const r = regions(container);
		const politeBefore = r.polite;
		toastStore.show('Saved', 'success');
		await tick();
		toastStore.show('Could not save', 'error');
		await tick();
		expect(r.polite!.textContent).toContain('Saved');
		expect(r.polite!.textContent).not.toContain('Could not save');
		expect(r.assertive!.textContent).toContain('Could not save');
		// The SAME region element: content was added to a region that already
		// existed, which is what screen readers announce.
		expect(regions(container).polite).toBe(politeBefore);
		// The toast itself sits in its region, once: no hidden copy of the
		// text that a screen reader (or a test) would find twice.
		expect(r.assertive!.querySelector('.toast-error')).not.toBeNull();
		expect(r.polite!.querySelector('.toast-error')).toBeNull();
		expect(container.textContent!.split('Could not save').length - 1).toBe(1);
	});

	it('the same text twice in a row is a new node, so it is read again', async () => {
		const { container } = render(ToastContainer);
		toastStore.show('Saved', 'success');
		await tick();
		toastStore.show('Saved', 'success');
		await tick();
		expect(regions(container).polite!.querySelectorAll('.toast').length).toBe(2);
	});
});

describe('ToastContainer hold and keys (TASK-2202)', () => {
	it('hovering a toast holds it past its duration; leaving lets it go', async () => {
		vi.useFakeTimers();
		const { container } = render(ToastContainer);
		const id = toastStore.show('Saved', 'success', 3000);
		flushSync();
		const el = container.querySelector(`[data-toast-id="${id}"]`) as HTMLElement;
		await fireEvent.mouseEnter(el);
		vi.advanceTimersByTime(10_000);
		expect(toastStore.toasts.some((t) => t.id === id)).toBe(true);
		await fireEvent.mouseLeave(el);
		vi.advanceTimersByTime(3000);
		expect(toastStore.toasts.some((t) => t.id === id)).toBe(false);
	});

	it('focus inside a toast holds it, and moving focus between its own buttons keeps the hold', async () => {
		vi.useFakeTimers();
		const { container } = render(ToastContainer);
		const id = toastStore.show('Archived', 'success', 3000, undefined, { label: 'Undo', onAction: () => {} });
		flushSync();
		const el = container.querySelector(`[data-toast-id="${id}"]`) as HTMLElement;
		const undo = el.querySelector('.toast-action') as HTMLElement;
		const dismiss = el.querySelector('.toast-dismiss') as HTMLElement;
		await fireEvent.focusIn(undo, { relatedTarget: null });
		await fireEvent.focusOut(undo, { relatedTarget: dismiss });
		await fireEvent.focusIn(dismiss, { relatedTarget: undo });
		vi.advanceTimersByTime(10_000);
		expect(toastStore.toasts.some((t) => t.id === id), 'held while focus stays inside').toBe(true);
		await fireEvent.focusOut(dismiss, { relatedTarget: null });
		vi.advanceTimersByTime(3000);
		expect(toastStore.toasts.some((t) => t.id === id)).toBe(false);
	});

	it('a link toast navigates on Space as well as Enter', async () => {
		const { container } = render(ToastContainer);
		const id = toastStore.show('Open it', 'info', 3000, '/somewhere');
		flushSync();
		const el = container.querySelector(`[data-toast-id="${id}"]`) as HTMLElement;
		await fireEvent.keyDown(el, { key: ' ' });
		expect(nav.goto).toEqual(['/somewhere']);
	});

	it('Enter on the Dismiss button dismisses without navigating', async () => {
		const { container } = render(ToastContainer);
		const id = toastStore.show('Open it', 'info', 3000, '/somewhere');
		flushSync();
		const dismiss = container.querySelector(`[data-toast-id="${id}"] .toast-dismiss`) as HTMLElement;
		await fireEvent.keyDown(dismiss, { key: 'Enter' });
		expect(nav.goto).toEqual([]);
	});
});

// TASK-4581 — on a phone the bottom tab bar showed through a new toast. The
// toast slid in with Svelte's `fly`, whose default fades opacity up from 0,
// so for the whole intro the toast was translucent over whatever lay under
// it. The slide stays; the toast is opaque from its first frame.
describe('ToastContainer opacity and phone placement (TASK-4581)', () => {
	it('a toast is fully opaque on every frame of its entrance', async () => {
		const frames: Keyframe[][] = [];
		const original = Element.prototype.animate;
		const spy = vi
			.spyOn(Element.prototype, 'animate')
			.mockImplementation(function (this: Element, keyframes, options) {
				if (this instanceof HTMLElement && this.classList.contains('toast')) {
					frames.push(Array.isArray(keyframes) ? (keyframes as Keyframe[]) : []);
				}
				return original.call(this, keyframes, options);
			});
		try {
			render(ToastContainer);
			toastStore.show('Occurrence marked done.', 'success', 3000, undefined, {
				label: 'Undo',
				onAction: () => {}
			});
			flushSync();
			// The stand-in finishes on a microtask; let the real intro start.
			await Promise.resolve();
			await Promise.resolve();
			const all = frames.flat();
			const withOpacity = all.filter((k) => k.opacity !== undefined);
			expect(withOpacity.length, 'the entrance animates and its frames were seen').toBeGreaterThan(0);
			for (const k of withOpacity) expect(Number(k.opacity)).toBe(1);
		} finally {
			spy.mockRestore();
		}
	});

	// Placement is CSS that jsdom cannot lay out, so this reads the component's
	// style source: on a phone with the bottom bar shown (`body.has-bottom-nav`)
	// the stack clears the bar and its safe-area inset; desktop keeps 20px.
	it('the phone stack sits above the bottom bar while the bar is shown', () => {
		const style = (toastSource.match(/<style>([\s\S]*?)<\/style>/)?.[1] ?? '').replace(/\/\*[\s\S]*?\*\//g, '');
		const squash = (s: string) => s.replace(/\s+/g, ' ');
		const mobile = squash(style.slice(style.indexOf('@media (max-width: 768px)')));
		const bottomNavRule = mobile.match(/:global\(body\.has-bottom-nav\) \.toast-container \{([^}]*)\}/);
		expect(bottomNavRule, 'has-bottom-nav rule exists').not.toBeNull();
		expect(bottomNavRule![1]).toMatch(
			/bottom: calc\(var\(--bottom-nav-height\) \+ env\(safe-area-inset-bottom, 0px\) \+ 12px \+ var\(--toast-fab-lift, 0px\)\);/
		);
		expect(bottomNavRule![1]).not.toContain('--toast-fab-safe');
		// Without the bar (or with the keyboard up) the phone keeps 12px (plus any FAB lift and safe area).
		expect(mobile).toMatch(
			/\.toast-container \{ bottom: calc\(12px \+ var\(--toast-fab-lift, 0px\) \+ var\(--toast-fab-safe, 0px\)\);/
		);
		// Desktop placement keeps 20px (plus any FAB lift and safe area).
		expect(squash(style)).toMatch(
			/^ ?\.toast-container \{ position: fixed; bottom: calc\(20px \+ var\(--toast-fab-lift, 0px\) \+ var\(--toast-fab-safe, 0px\)\); right: 20px;/
		);
	});

	// While a bottom-anchored phone surface with controls is open, a toast at
	// the bottom lands on its controls (the Quick capture sheet's "Add and
	// open" was intercepted by an "Added" toast). The stack moves to the top,
	// below the safe area and the context bar when that bar is shown.
	// The members: DockedSheet's panel (Quick capture, Workspace, Account, the
	// phone chat), BottomSheet's sheet (DialogShell and Menu sheet modes, and
	// direct users), and the editor's keyboard toolbar.
	it('the phone stack moves to the top while a bottom-anchored sheet is open', () => {
		const style = (toastSource.match(/<style>([\s\S]*?)<\/style>/)?.[1] ?? '').replace(/\/\*[\s\S]*?\*\//g, '');
		const squash = (s: string) => s.replace(/\s+/g, ' ');
		const media = style.indexOf('@media (max-width: 768px)');
		expect(media).toBeGreaterThan(-1);
		const mobile = squash(style.slice(media));
		const desktop = squash(style.slice(0, media));
		const rule = mobile.match(/((?::global\(body:has\([^)]*\)\) \.toast-container, ?)*:global\(body:has\([^)]*\)\) \.toast-container) \{([^}]*)\}/);
		expect(rule, 'a top-placement rule keyed on open sheets').not.toBeNull();
		const selectors = rule![1].split(',').map((s) => s.trim());
		for (const member of ['.ds-panel', '.bs-sheet', '.mobile-toolbar']) {
			expect(selectors, `covers ${member}`).toContain(`:global(body:has(${member})) .toast-container`);
		}
		const body = rule![2];
		expect(body).toMatch(/top: calc\(env\(safe-area-inset-top, 0px\) \+ 12px \+ var\(--toast-top-offset, 0px\)\);/);
		expect(body).toMatch(/bottom: auto;/);
		// The context bar, when shown, pushes the top placement below it.
		expect(mobile).toMatch(/:global\(body\.has-context-bar\) \.toast-container \{[^}]*--toast-top-offset: var\(--context-bar-height\);/);
		// The sheet rule comes after the bottom-bar rule, so it wins at equal specificity.
		expect(mobile.indexOf(rule![0])).toBeGreaterThan(mobile.indexOf(':global(body.has-bottom-nav) .toast-container {'));
		// None of the sheet top-placement rules reach the desktop rules.
		expect(desktop).not.toMatch(/\.ds-panel|\.bs-sheet|\.mobile-toolbar|--toast-top-offset/);
	});

	// While touch read mode shows the floating Edit button (`[data-body-edit-fab]`),
	// bottom-anchored toasts lift by 72px (56px button + 16px gap) plus the bottom
	// safe-area inset (only where an offset has none of its own) via CSS variables,
	// so the top-anchored phone sheet rules keep winning.
	it('lifts bottom-anchored toasts above the floating Edit button without setting bottom or top', () => {
		const style = (toastSource.match(/<style>([\s\S]*?)<\/style>/)?.[1] ?? '').replace(/\/\*[\s\S]*?\*\//g, '');
		const squash = (s: string) => s.replace(/\s+/g, ' ');
		const media = style.indexOf('@media (max-width: 768px)');
		expect(media).toBeGreaterThan(-1);
		const outsideMedia = squash(style.slice(0, style.indexOf('@media')));
		const mobile = squash(style.slice(media));

		expect(outsideMedia).toMatch(
			/:global\(body:has\(\[data-body-edit-fab\]\)\) \.toast-container \{[^}]*--toast-fab-lift: 72px;/
		);
		expect(outsideMedia).toMatch(
			/:global\(body:has\(\[data-body-edit-fab\]\)\) \.toast-container \{[^}]*--toast-fab-safe: env\(safe-area-inset-bottom, 0px\);/
		);
		expect(outsideMedia).toMatch(
			/\.toast-container \{[^}]*bottom: calc\(20px \+ var\(--toast-fab-lift, 0px\) \+ var\(--toast-fab-safe, 0px\)\);/
		);
		expect(mobile).toMatch(
			/\.toast-container \{[^}]*bottom: calc\(12px \+ var\(--toast-fab-lift, 0px\) \+ var\(--toast-fab-safe, 0px\)\);/
		);
		const bottomNavRule = mobile.match(/:global\(body\.has-bottom-nav\) \.toast-container \{([^}]*)\}/);
		expect(bottomNavRule, 'has-bottom-nav rule exists').not.toBeNull();
		expect(bottomNavRule![1]).toMatch(
			/bottom: calc\(var\(--bottom-nav-height\) \+ env\(safe-area-inset-bottom, 0px\) \+ 12px \+ var\(--toast-fab-lift, 0px\)\);/
		);
		expect(bottomNavRule![1]).not.toContain('--toast-fab-safe');

		const fabRules = [...squash(style).matchAll(/([^{}]*data-body-edit-fab[^{}]*)\{([^}]*)\}/g)];
		expect(fabRules.length, 'at least one rule keyed on data-body-edit-fab').toBeGreaterThan(0);
		for (const [, , body] of fabRules) {
			expect(body).not.toMatch(/(^|[;\s])(bottom|top)\s*:/);
		}
	});
});
