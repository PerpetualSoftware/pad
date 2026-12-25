// BUG-3039 — a debounced typed edit is cancelled and lost when the PREVIOUS
// keystroke's write echoes back.
//
// The sequence, all inside one 500ms window's worth of typing:
//
//   1. Type `a`. The debounce fires and the parent's onchange sends a PATCH.
//   2. Before it answers, type `b`. The field holds `ab` and arms a new timer.
//   3. The `a` response lands and the parent re-props `value` as `a`.
//   4. The value-track $effect sees `hasPending` and cancels the `ab` timer.
//
// `ab` is never sent and never shown. No ticket is taken for it, so the write
// ordering added in PLAN-2857 U4 cannot see it either — that model orders
// writes that were DISPATCHED, and this one never is.
//
// The effect exists for a real reason: a value arriving from SSE, a collab peer,
// or the parent's own 409 refetch must replace what the field shows. What it
// cannot currently do is tell that case apart from its OWN write echoing back,
// and the two want opposite answers.
//
// This suite mounts FieldEditor DIRECTLY. ItemDetail wraps its fields in
// `{#key itemSlug}` and so remounts them on an item switch — a fact BUG-3039
// originally got wrong, from a stale comment in the component itself — which
// means the item-switch legs below pin the component's own behaviour for a
// caller that does not remount, not a path the pane can reach today.
//
// Written before the fix, per CONVE-29, and confirmed RED against the unfixed
// tree — see the BUG-3039 trail for the run.
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, cleanup } from '@testing-library/svelte';
import { tick } from 'svelte';

vi.mock('#lib/api/client.ts', () => ({ api: { search: vi.fn(), items: { create: vi.fn() } } }));
vi.mock('#lib/stores/localIndex.svelte.ts', () => ({
	localIndex: {
		bootstrapStateFor: vi.fn(() => 'ready'),
		findByIdOrSlug: vi.fn(),
		getByCollection: vi.fn(() => []),
		cursorFor: vi.fn(),
		upsert: vi.fn(),
		scopeEpochFor: vi.fn(),
		pendingResyncFor: vi.fn(),
		resetGenerationFor: vi.fn(),
	},
}));
vi.mock('#lib/stores/localSearch.svelte.ts', () => ({
	localSearch: { search: vi.fn(() => []), epoch: vi.fn(() => 0) },
}));
vi.mock('#lib/stores/collections.svelte.ts', () => ({
	collectionStore: { collections: [], collectionsAreFreshFor: vi.fn(() => true) },
}));
vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: { canEditCollection: vi.fn(() => true) },
}));
vi.mock('#lib/stores/toast.svelte.ts', () => ({ toastStore: { show: vi.fn() } }));

import FieldEditor from './FieldEditor.svelte';

// BUG-2858 — the date picker could not be dismissed in Safari. WebKit closes
// its macOS date popover only when a FOCUSED segment of the input blurs, and on
// iOS a date picker is presented only by FOCUS inside the tap; `showPicker()`
// alone never focuses. So the trigger focuses the input, synchronously, before
// `showPicker()`. What these tests can prove is the page's half (Chromium /
// jsdom); the Safari behaviour itself needs verification on real devices.
const field = { key: 'due', label: 'Due', type: 'date' as const };

function mount(onchange: (v: unknown) => void = () => {}) {
	const r = render(FieldEditor, { props: { field, value: null, onchange, itemId: 'item-A' } });
	const trigger = r.container.querySelector('button.date-trigger') as HTMLButtonElement;
	const input = r.container.querySelector('input.date-hidden-input') as HTMLInputElement;
	expect(trigger, 'date trigger renders').toBeTruthy();
	expect(input, 'hidden date input renders').toBeTruthy();
	return { ...r, trigger, input };
}

let calls: string[];
beforeEach(() => {
	calls = [];
	// jsdom has no showPicker; record the ORDER of focus vs showPicker.
	(HTMLInputElement.prototype as unknown as { showPicker: () => void }).showPicker = function (this: HTMLInputElement) {
		calls.push(`showPicker:${document.activeElement === this ? 'focused' : 'unfocused'}`);
	};
	const origFocus = HTMLElement.prototype.focus;
	vi.spyOn(HTMLElement.prototype, 'focus').mockImplementation(function (this: HTMLElement, opts?: FocusOptions) {
		if (this instanceof HTMLInputElement && this.type === 'date') calls.push(`focus:${JSON.stringify(opts ?? null)}`);
		return origFocus.call(this, opts);
	});
});

afterEach(() => {
	cleanup();
	vi.restoreAllMocks();
	delete (HTMLInputElement.prototype as unknown as { showPicker?: unknown }).showPicker;
});

describe('date picker opens from a FOCUSED input (BUG-2858)', () => {
	it('the trigger focuses the input (preventScroll) BEFORE showPicker, synchronously in the click', () => {
		const { trigger, input } = mount();
		trigger.click();
		// Nothing awaited: both happened before click() returned (iOS presents
		// its picker only for a focus inside the tap).
		expect(calls).toEqual(['focus:{"preventScroll":true}', 'showPicker:focused']);
		expect(document.activeElement).toBe(input);
	});

	it('a showPicker that throws does not undo the focus', () => {
		(HTMLInputElement.prototype as unknown as { showPicker: () => void }).showPicker = () => {
			throw new DOMException('no activation', 'NotAllowedError');
		};
		const { trigger, input } = mount();
		expect(() => trigger.click()).not.toThrow();
		expect(document.activeElement).toBe(input);
	});

	it('is hidden from assistive tech only while NOT focused, and carries the field label', async () => {
		const { trigger, input } = mount();
		expect(input.getAttribute('aria-hidden')).toBe('true');
		trigger.click();
		await Promise.resolve();
		await new Promise((r) => setTimeout(r, 0));
		expect(input.hasAttribute('aria-hidden'), 'a focused element must not be aria-hidden').toBe(false);
		expect(input.getAttribute('aria-label')).toBeTruthy();
		input.blur();
		await new Promise((r) => setTimeout(r, 0));
		expect(input.getAttribute('aria-hidden')).toBe('true');
	});

	it('Escape in the input closes it: blur, focus back to the trigger, key marked handled', () => {
		const { trigger, input } = mount();
		trigger.click();
		const ev = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true });
		input.dispatchEvent(ev);
		expect(ev.defaultPrevented, 'the key is marked handled').toBe(true);
		expect(document.activeElement).toBe(trigger);
	});

	it('another key in the input is left alone', () => {
		const { trigger, input } = mount();
		trigger.click();
		const ev = new KeyboardEvent('keydown', { key: 'ArrowUp', bubbles: true, cancelable: true });
		input.dispatchEvent(ev);
		expect(ev.defaultPrevented).toBe(false);
		expect(document.activeElement).toBe(input);
	});
});

// BUG-3225: an RFC3339 value, which the server accepts for a date field,
// rendered "Invalid Date" because a midnight was appended to the WHOLE string.
describe('a date field holding an RFC3339 timestamp (BUG-3225)', () => {
	const label = (c: HTMLElement) => c.querySelector('.date-label')?.textContent?.trim();
	const dateInput = (c: HTMLElement) => c.querySelector('input[type="date"]') as HTMLInputElement;

	it('shows the day as written, and preselects it in the picker', () => {
		const { container } = render(FieldEditor, {
			props: { field, value: '2026-09-26T23:30:00-05:00', onchange: vi.fn(), itemId: 'item-A' },
		});
		expect(label(container)).toBe('Sep 26, 2026');
		expect(dateInput(container).value).toBe('2026-09-26');
	});

	it('read-only shows the same day', () => {
		const { container } = render(FieldEditor, {
			props: { field, value: '2026-09-26T10:00:00Z', onchange: vi.fn(), itemId: 'item-A', readonly: true },
		});
		expect(container.textContent).toContain('Sep 26, 2026');
		expect(container.textContent).not.toContain('Invalid Date');
	});

	it('control: a bare date is unchanged', () => {
		const { container } = render(FieldEditor, { props: { field, value: '2026-09-26', onchange: vi.fn(), itemId: 'item-A' } });
		expect(label(container)).toBe('Sep 26, 2026');
		expect(dateInput(container).value).toBe('2026-09-26');
	});

	it('a string that is not a date shows as itself, not "Invalid Date"', () => {
		const { container } = render(FieldEditor, { props: { field, value: 'next week', onchange: vi.fn(), itemId: 'item-A' } });
		expect(label(container)).toBe('next week');
	});
});

// BUG-5329: on iOS, focusing an EMPTY date input makes the picker send `input`
// and `change` with today's date about a second later, though nobody chose it.
// Tapping today afterwards sends nothing, and dismissing sends only `blur`, so
// the first today is held and offered as a button instead of being saved.
describe('iOS fills an empty date input with today (BUG-5329)', () => {
	const IPHONE = 'Mozilla/5.0 (iPhone; CPU iPhone OS 27_0 like Mac OS X) AppleWebKit/605.1.15 Mobile/15E148';
	const IPAD = 'Mozilla/5.0 (iPad; CPU OS 27_0 like Mac OS X) AppleWebKit/605.1.15 Mobile/15E148';
	const MAC = 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 Version/27.0 Safari/605.1.15';
	const ANDROID = 'Mozilla/5.0 (Linux; Android 16) AppleWebKit/537.36 Chrome/140.0 Mobile Safari/537.36';
	const TODAY = '2026-12-24';
	const OTHER = '2026-12-28';

	function device(ua: string, maxTouchPoints: number) {
		Object.defineProperty(navigator, 'userAgent', { configurable: true, value: ua });
		Object.defineProperty(navigator, 'maxTouchPoints', { configurable: true, value: maxTouchPoints });
	}

	beforeEach(() => {
		// Late in the local evening, where a UTC date can already be tomorrow.
		vi.useFakeTimers({ toFake: ['Date'], now: new Date(2026, 11, 24, 23, 30) });
		device(IPHONE, 5);
	});

	afterEach(() => {
		vi.useRealTimers();
		// Drop the own properties; the prototype getters answer again.
		delete (navigator as unknown as Record<string, unknown>).userAgent;
		delete (navigator as unknown as Record<string, unknown>).maxTouchPoints;
	});

	function setup(value: string | null = null) {
		const onchange = vi.fn();
		const props = { field, value, onchange, itemId: 'item-A' };
		const r = render(FieldEditor, { props });
		const input = r.container.querySelector('input.date-hidden-input') as HTMLInputElement;
		return {
			onchange,
			input,
			rerender: (next: Record<string, unknown>) => r.rerender({ ...props, ...next }),
			open: () => (r.container.querySelector('button.date-trigger') as HTMLButtonElement).click(),
			/** What the picker sends for a day, for Reset (''), and by itself. */
			pick(day: string) {
				input.value = day;
				input.dispatchEvent(new Event('input', { bubbles: true }));
				input.dispatchEvent(new Event('change', { bubbles: true }));
			},
			async close() {
				input.blur();
				await tick();
			},
			offer: () => r.container.querySelector<HTMLButtonElement>('button.date-offer'),
			triggerText: () => r.container.querySelector('button.date-trigger')?.textContent?.trim(),
		};
	}

	it('open, automatic today, dismiss: saves nothing and offers the date', async () => {
		const p = setup();
		p.open();
		p.pick(TODAY);
		await tick();
		expect(p.offer(), 'nothing is shown while the picker is open').toBeNull();
		await p.close();
		expect(p.onchange).not.toHaveBeenCalled();
		expect(p.offer()?.textContent?.trim()).toBe('Set Dec 24');
		expect(p.offer()?.getAttribute('aria-label')).toBe('Set Dec 24, Due');
		expect(p.triggerText()).toBe('Pick a date...');
		expect(p.input.value, 'the next opening starts empty').toBe('');
	});

	it('the button saves the held date and goes away', async () => {
		const p = setup();
		p.open();
		p.pick(TODAY);
		await p.close();
		p.offer()!.click();
		await tick();
		expect(p.onchange.mock.calls).toEqual([[TODAY]]);
		expect(p.offer()).toBeNull();
	});

	it('automatic today, then another day: saves only that day', async () => {
		const p = setup();
		p.open();
		p.pick(TODAY);
		p.pick(OTHER);
		await p.close();
		expect(p.onchange.mock.calls).toEqual([[OTHER]]);
		expect(p.offer()).toBeNull();
	});

	it('another day, then back to today: saves today', async () => {
		const p = setup();
		p.open();
		p.pick(TODAY);
		p.pick(OTHER);
		p.pick(TODAY);
		await p.close();
		expect(p.onchange.mock.calls).toEqual([[OTHER], [TODAY]]);
		expect(p.offer()).toBeNull();
	});

	it('a first change to another day saves, and so does a later today', async () => {
		const p = setup();
		p.open();
		p.pick(OTHER);
		p.pick(TODAY);
		await p.close();
		expect(p.onchange.mock.calls).toEqual([[OTHER], [TODAY]]);
	});

	it('automatic today, then Reset: saves nothing and offers nothing', async () => {
		const p = setup();
		p.open();
		p.pick(TODAY);
		p.pick('');
		await p.close();
		expect(p.onchange).not.toHaveBeenCalled();
		expect(p.offer()).toBeNull();
	});

	it('Reset with nothing held still saves null', async () => {
		const p = setup();
		p.open();
		p.pick(OTHER);
		p.pick('');
		await p.close();
		expect(p.onchange.mock.calls).toEqual([[OTHER], [null]]);
	});

	it('a field with a date saves today at once', async () => {
		const p = setup(OTHER);
		p.open();
		p.pick(TODAY);
		expect(p.onchange.mock.calls).toEqual([[TODAY]]);
		await p.close();
		expect(p.offer()).toBeNull();
	});

	it('opening again withdraws the offer and holds again', async () => {
		const p = setup();
		p.open();
		p.pick(TODAY);
		await p.close();
		p.open();
		await tick();
		expect(p.offer()).toBeNull();
		p.pick(TODAY);
		await p.close();
		expect(p.onchange).not.toHaveBeenCalled();
		expect(p.offer()?.textContent?.trim()).toBe('Set Dec 24');
	});

	it.each([
		['an item switch', { itemId: 'item-B' }],
		['a field switch', { field: { ...field, key: 'start', label: 'Start' } }],
	])('%s drops the offer', async (_name, next) => {
		const p = setup();
		p.open();
		p.pick(TODAY);
		await p.close();
		expect(p.offer()).not.toBeNull();
		await p.rerender(next);
		expect(p.offer()).toBeNull();
		expect(p.onchange).not.toHaveBeenCalled();
	});

	it('an item switch while the picker is open drops the held date', async () => {
		const p = setup();
		p.open();
		p.pick(TODAY);
		await p.rerender({ itemId: 'item-B' });
		expect(p.input.value).toBe('');
		await p.close();
		expect(p.offer()).toBeNull();
		expect(p.onchange).not.toHaveBeenCalled();
	});

	it('a date arriving from elsewhere drops the offer for good', async () => {
		const p = setup();
		p.open();
		p.pick(TODAY);
		await p.close();
		expect(p.offer()).not.toBeNull();
		await p.rerender({ value: OTHER });
		expect(p.offer()).toBeNull();
		expect(p.input.value).toBe(OTHER);
		await p.rerender({ value: null });
		expect(p.offer()).toBeNull();
	});

	it('unmounting saves nothing', async () => {
		const p = setup();
		p.open();
		p.pick(TODAY);
		cleanup();
		expect(p.onchange).not.toHaveBeenCalled();
	});

	it.each([
		['an iPad', IPAD, 5],
		['an iPad asking for desktop sites', MAC, 5],
	])('%s holds today too', async (_name, ua, touches) => {
		device(ua, touches);
		const p = setup();
		p.open();
		p.pick(TODAY);
		await p.close();
		expect(p.onchange).not.toHaveBeenCalled();
		expect(p.offer()).not.toBeNull();
	});

	it.each([
		['a Mac', MAC, 0],
		['Android', ANDROID, 5],
	])('control: %s saves today at once', async (_name, ua, touches) => {
		device(ua, touches);
		const p = setup();
		p.open();
		p.pick(TODAY);
		expect(p.onchange.mock.calls).toEqual([[TODAY]]);
		await p.close();
		expect(p.offer()).toBeNull();
	});
});
