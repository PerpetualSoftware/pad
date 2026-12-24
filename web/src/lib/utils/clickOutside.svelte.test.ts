import { describe, it, expect, vi, afterEach } from 'vitest';
import { clickOutside } from './clickOutside';

// BUG-3231: the shared outside-dismissal primitive decides on the PRESS. A
// drag that starts inside the node and is released outside produces a click
// on a common ancestor outside the node; a click-based closer took that for an
// outside click. This one never sees it, because the press was inside.

const live: { destroy: () => void }[] = [];

function setup(opts: Partial<Parameters<typeof clickOutside>[1]> = {}) {
	const outside = document.body.appendChild(document.createElement('div'));
	const node = document.body.appendChild(document.createElement('div'));
	const inside = node.appendChild(document.createElement('span'));
	const extraEl = document.body.appendChild(document.createElement('button'));
	const onOutside = vi.fn();
	const action = clickOutside(node, { onOutside, ...opts });
	live.push(action);
	return { outside, node, inside, extraEl, onOutside, action };
}

const down = (el: Element) => el.dispatchEvent(new Event('pointerdown', { bubbles: true }));
const up = (el: Element) => el.dispatchEvent(new Event('pointerup', { bubbles: true }));
const click = (el: Element) => el.dispatchEvent(new MouseEvent('click', { bubbles: true }));

afterEach(() => {
	// Each one listens on the document, which every test here shares.
	live.splice(0).forEach((action) => action.destroy());
	document.body.innerHTML = '';
});

describe('clickOutside (BUG-3231)', () => {
	it('a press outside dismisses', () => {
		const { outside, onOutside } = setup();
		down(outside);
		expect(onOutside).toHaveBeenCalledTimes(1);
	});

	it('a drag that starts inside and is released outside does not dismiss', () => {
		const { inside, outside, onOutside } = setup();
		down(inside);
		up(outside);
		click(document.body); // the common ancestor of the press and the release
		expect(onOutside).not.toHaveBeenCalled();
	});

	it('a press inside does not dismiss', () => {
		const { inside, onOutside } = setup();
		down(inside);
		expect(onOutside).not.toHaveBeenCalled();
	});

	it('a press on an extra container does not dismiss', () => {
		const { extraEl, onOutside } = setup({ extra: () => [document.querySelector('button')] });
		down(extraEl);
		expect(onOutside).not.toHaveBeenCalled();
	});

	it('enabled=false and suppress hold it off', () => {
		const a = setup({ enabled: false });
		down(a.outside);
		expect(a.onOutside).not.toHaveBeenCalled();
		a.action.destroy();
		document.body.innerHTML = '';
		const b = setup({ suppress: () => true });
		down(b.outside);
		expect(b.onOutside).not.toHaveBeenCalled();
	});

	it('destroy removes the listener', () => {
		const { outside, onOutside, action } = setup();
		action.destroy();
		down(outside);
		expect(onOutside).not.toHaveBeenCalled();
	});
});

// BUG-5312: on touch, the tap that closes a menu must not also act on what is under
// it. Cancelling its touchend is what stops the browser making a click from it.
describe('the tap that dismisses (BUG-5312)', () => {
	const press = (el: Element, pointerType: string) =>
		el.dispatchEvent(Object.assign(new Event('pointerdown', { bubbles: true }), { pointerType }));
	/** Lifts the finger; true when the browser would go on to make a click. */
	const lift = (el: Element) => el.dispatchEvent(new Event('touchend', { bubbles: true, cancelable: true }));

	it('makes no click, even when closing destroys the menu, and the next tap does', () => {
		const { outside, onOutside, action } = setup();
		onOutside.mockImplementation(() => action.destroy());
		press(outside, 'touch');
		expect(lift(outside)).toBe(false);
		press(outside, 'touch');
		expect(lift(outside)).toBe(true);
		expect(onOutside).toHaveBeenCalledTimes(1);
	});

	it('a tap inside, or on an extra container, still clicks', () => {
		const { inside, extraEl } = setup({ extra: () => [document.querySelector('button')] });
		press(inside, 'touch');
		expect(lift(inside)).toBe(true);
		press(extraEl, 'touch');
		expect(lift(extraEl)).toBe(true);
	});

	it('a mouse press outside is left alone', () => {
		const { outside, onOutside } = setup();
		press(outside, 'mouse');
		expect(onOutside).toHaveBeenCalledTimes(1);
		expect(lift(outside)).toBe(true);
	});

	it('a second finger that lifts first does not let the first one click', () => {
		const { outside, onOutside, action } = setup();
		onOutside.mockImplementation(() => action.destroy());
		press(outside, 'touch');
		const second = new Event('touchend', { bubbles: true, cancelable: true });
		outside.dispatchEvent(Object.assign(second, { touches: [{}] }));
		expect(lift(outside)).toBe(false);
		press(outside, 'touch');
		expect(lift(outside)).toBe(true);
	});

	it('a cancelled touch does not swallow the tap after it', () => {
		const { outside, onOutside, action } = setup();
		onOutside.mockImplementation(() => action.destroy());
		press(outside, 'touch');
		outside.dispatchEvent(new Event('touchcancel', { bubbles: true }));
		press(outside, 'touch');
		expect(lift(outside)).toBe(true);
	});
});
