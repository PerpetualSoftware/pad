// A popup inside a dialog closes ahead of it; a dialog opened over the popup keeps Escape.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { escapeLayer } from './escapeLayer';
import { acquire, hasForeignEscapeOwner, __resetViewerBackdropForTests } from './viewerBackdrop';
import { ESCAPE_PRIORITY, pushEscapeHandler, topEscapePriority, _resetEscapeStackForTests } from '$lib/stores/escapeStack';

const windowEscape = vi.fn();
const onWindow = (e: KeyboardEvent) => windowEscape(e.defaultPrevented);

function press(target: Element = document.body, repeat = false): KeyboardEvent {
	const event = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true, repeat });
	target.dispatchEvent(event);
	return event;
}

const add = <K extends keyof HTMLElementTagNameMap>(tag: K, parent: Element = document.body) =>
	parent.appendChild(document.createElement(tag));

function sheet(): HTMLElement {
	const el = add('div');
	el.setAttribute('role', 'dialog');
	return el;
}

/** jsdom has no top layer, so the listed dialogs stand in for `dialog:modal`. */
function topLayer(...modals: Element[]) {
	const one = document.querySelector.bind(document);
	const all = document.querySelectorAll.bind(document);
	vi.spyOn(document, 'querySelector').mockImplementation((s: string) => (s === 'dialog:modal' ? (modals[0] ?? null) : one(s)));
	vi.spyOn(document, 'querySelectorAll').mockImplementation(((s: string) => (s === 'dialog:modal' ? modals : all(s))) as typeof document.querySelectorAll);
}

function popup(parent: Element, extra: { enabled?: boolean } = {}) {
	const node = add('div', parent);
	const close = vi.fn(() => layer.destroy());
	const layer = escapeLayer(node, { close, ...extra });
	return { node, close, layer };
}

beforeEach(() => {
	_resetEscapeStackForTests();
	windowEscape.mockClear();
	window.addEventListener('keydown', onWindow);
});
afterEach(() => {
	window.removeEventListener('keydown', onWindow);
	vi.restoreAllMocks();
	__resetViewerBackdropForTests();
	_resetEscapeStackForTests();
	document.body.innerHTML = '';
});

describe('a popup inside a dialog', () => {
	it('closes in a native modal, which gets neither the press nor its default', () => {
		const modal = add('dialog');
		modal.setAttribute('role', 'dialog');
		topLayer(modal);
		const { close } = popup(modal);
		expect(press(modal).defaultPrevented).toBe(true);
		expect(close).toHaveBeenCalledTimes(1);
		expect(windowEscape).not.toHaveBeenCalled();
		expect(press(modal).defaultPrevented, 'the next press is the dialog\'s').toBe(false);
		expect(windowEscape).toHaveBeenCalledTimes(1);
	});

	it('closes in an ARIA sheet, which listens on the window', () => {
		const { close } = popup(sheet());
		press();
		expect(close).toHaveBeenCalledTimes(1);
		expect(windowEscape).not.toHaveBeenCalled();
		press();
		expect(windowEscape).toHaveBeenCalledTimes(1);
	});

	it('closes in a dialog where the browser has no :modal', () => {
		const modal = add('dialog');
		modal.setAttribute('open', '');
		const one = document.querySelector.bind(document);
		vi.spyOn(document, 'querySelector').mockImplementation((s: string) => {
			if (s === 'dialog:modal') throw new SyntaxError(s);
			return one(s);
		});
		const inside = popup(modal);
		press();
		expect(inside.close).toHaveBeenCalledTimes(1);
		const under = popup(document.body);
		press();
		expect(under.close).not.toHaveBeenCalled();
	});

	it('closes in a sheet nested in the frontmost viewer', () => {
		const viewer = add('div');
		viewer.className = 'attachment-viewer';
		const inner = add('div', viewer);
		inner.setAttribute('role', 'dialog');
		acquire(viewer);
		const { close } = popup(inner);
		press();
		expect(close).toHaveBeenCalledTimes(1);
	});
});

it('swallows the repeats of the press that closed the popup, until the key is released', () => {
	const { close } = popup(sheet());
	press();
	expect(press(document.body, true).defaultPrevented).toBe(true);
	expect(press(document.body, true).defaultPrevented).toBe(true);
	expect(windowEscape).not.toHaveBeenCalled();
	expect(close).toHaveBeenCalledTimes(1);
	document.body.dispatchEvent(new KeyboardEvent('keyup', { key: 'Escape', bubbles: true }));
	press();
	expect(windowEscape).toHaveBeenCalledTimes(1);
	press(document.body, true);
	expect(windowEscape).toHaveBeenCalledTimes(2);
});

describe('a dialog opened over the popup', () => {
	it('keeps Escape when it is a native modal, also over the popup\'s own dialog', () => {
		const own = add('dialog');
		const over = add('dialog');
		topLayer(over);
		const page = popup(document.body);
		press();
		expect(page.close).not.toHaveBeenCalled();
		page.layer.destroy();
		vi.restoreAllMocks();

		topLayer(own, over);
		const nested = popup(own);
		expect(press().defaultPrevented).toBe(false);
		expect(nested.close).not.toHaveBeenCalled();
	});

	it('keeps Escape when it is a sheet, also over the popup\'s own sheet', () => {
		const { close } = popup(sheet());
		const over = sheet();
		press();
		expect(close).not.toHaveBeenCalled();
		expect(windowEscape).toHaveBeenCalledWith(false);
		over.remove();
		press();
		expect(close).toHaveBeenCalledTimes(1);
	});
});

it('counts every dialog as an owner when no popup is named', () => {
	expect(hasForeignEscapeOwner()).toBe(false);
	const own = sheet();
	const node = add('div', own);
	expect(hasForeignEscapeOwner()).toBe(true);
	expect(hasForeignEscapeOwner(node)).toBe(false);
	own.remove();
	const modal = add('dialog');
	topLayer(modal);
	expect(hasForeignEscapeOwner()).toBe(true);
	expect(hasForeignEscapeOwner(add('div', modal))).toBe(false);
});

it('leaves the stack while it is disabled', () => {
	const pane = vi.fn(() => true);
	pushEscapeHandler(pane, ESCAPE_PRIORITY.pane);
	const { close, layer } = popup(document.body, { enabled: false });
	expect(topEscapePriority()).toBe(ESCAPE_PRIORITY.pane);
	press();
	expect(close).not.toHaveBeenCalled();
	expect(windowEscape).toHaveBeenCalledTimes(1);
	layer.update({ close, enabled: true });
	expect(topEscapePriority()).toBe(ESCAPE_PRIORITY.menu);
	press();
	expect(close).toHaveBeenCalledTimes(1);
	expect(topEscapePriority()).toBe(ESCAPE_PRIORITY.pane);
});
