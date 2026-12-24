import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { longPress } from './longPress';

let node: HTMLElement;
let action: ReturnType<typeof longPress>;
let onLong: ReturnType<typeof vi.fn>;
function pointer(type: string, target = node, x = 0) {
	target.dispatchEvent(new PointerEvent(type, { bubbles: true, pointerType: 'touch', clientX: x }));
}
beforeEach(() => {
	vi.useFakeTimers();
	node = document.createElement('article');
	document.body.append(node);
	onLong = vi.fn();
	action = longPress(node, onLong);
});
afterEach(() => {
	action.destroy();
	node.remove();
	window.getSelection()?.removeAllRanges();
	vi.useRealTimers();
});
describe('stationary long press', () => {
	it('fires once at 500ms', () => {
		pointer('pointerdown');
		vi.advanceTimersByTime(499);
		expect(onLong).not.toHaveBeenCalled();
		vi.advanceTimersByTime(1);
		expect(onLong).toHaveBeenCalledTimes(1);
		vi.advanceTimersByTime(500);
		expect(onLong).toHaveBeenCalledTimes(1);
	});
	it.each(['movement', 'scroll', 'pointercancel', 'short tap'])('%s cancels', (kind) => {
		pointer('pointerdown');
		vi.advanceTimersByTime(200);
		if (kind === 'movement') pointer('pointermove', node, 11);
		else if (kind === 'scroll') node.dispatchEvent(new Event('scroll'));
		else pointer(kind === 'short tap' ? 'pointerup' : 'pointercancel');
		vi.advanceTimersByTime(600);
		expect(onLong).not.toHaveBeenCalled();
	});
	it.each(['a', 'button', 'input', 'textarea', 'select'])('does not arm inside %s', (tag) => {
		const control = document.createElement(tag);
		control.innerHTML = tag === 'a' || tag === 'button' ? '<span>text</span>' : '';
		if (tag === 'a') control.setAttribute('href', '/');
		node.append(control);
		pointer('pointerdown', (control.firstElementChild ?? control) as HTMLElement);
		vi.advanceTimersByTime(600);
		expect(onLong).not.toHaveBeenCalled();
	});
	it('does not arm with selected text', () => {
		node.textContent = 'selected text';
		const range = document.createRange();
		range.selectNodeContents(node);
		window.getSelection()!.addRange(range);
		pointer('pointerdown');
		vi.advanceTimersByTime(600);
		expect(onLong).not.toHaveBeenCalled();
	});
	it('honors optional ignore and removes the armed scroll listener on destroy', () => {
		action.destroy();
		const ignore = vi.fn(() => true);
		action = longPress(node, onLong, { ignore });
		pointer('pointerdown');
		vi.advanceTimersByTime(600);
		expect(ignore).toHaveBeenCalled();
		expect(onLong).not.toHaveBeenCalled();
		ignore.mockReturnValue(false);
		pointer('pointerdown');
		action.destroy();
		vi.advanceTimersByTime(600);
		expect(onLong).not.toHaveBeenCalled();
	});
	it('arms through the one control it is told to, and says so at once', () => {
		action.destroy();
		const onDown = vi.fn();
		action = longPress(node, onLong, { through: 'a.whole', onDown });
		node.innerHTML = '<a class="whole" href="/x"><span>title</span></a><button>more</button>';
		pointer('pointerdown', node.querySelector('button') as HTMLElement);
		vi.advanceTimersByTime(600);
		expect(onDown).not.toHaveBeenCalled();
		expect(onLong).not.toHaveBeenCalled();
		pointer('pointerdown', node.querySelector('span') as HTMLElement);
		expect(onDown).toHaveBeenCalledTimes(1);
		vi.advanceTimersByTime(500);
		expect(onLong).toHaveBeenCalledTimes(1);
	});
	const click = (detail: number) => {
		const e = new MouseEvent('click', { bubbles: true, cancelable: true, detail });
		node.dispatchEvent(e);
		return e.defaultPrevented;
	};
	it('takes the click and the callout that end a long press, and no other', () => {
		pointer('pointerdown');
		pointer('pointerup');
		expect(click(1)).toBe(false);
		pointer('pointerdown');
		vi.advanceTimersByTime(500);
		const callout = new Event('contextmenu', { bubbles: true, cancelable: true });
		node.dispatchEvent(callout);
		expect(callout.defaultPrevented).toBe(true);
		pointer('pointerup');
		expect(click(1)).toBe(true);
		expect(click(1)).toBe(false);
	});
	it('takes that click wherever it lands, since what opened may be under the finger', () => {
		const row = document.createElement('button');
		const chosen = vi.fn();
		row.addEventListener('click', chosen);
		document.body.append(row);
		const tap = () => row.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, detail: 1 }));
		pointer('pointerdown');
		vi.advanceTimersByTime(500);
		pointer('pointerup');
		tap();
		expect(chosen).not.toHaveBeenCalled();
		tap();
		expect(chosen).toHaveBeenCalledTimes(1);
		pointer('pointerdown');
		vi.advanceTimersByTime(500);
		pointer('pointerup');
		pointer('pointerdown', row);
		tap();
		expect(chosen).toHaveBeenCalledTimes(2);
		row.remove();
	});
	it('leaves a key press alone after a long press whose click never came', () => {
		pointer('pointerdown');
		vi.advanceTimersByTime(500);
		pointer('pointercancel');
		expect(click(0)).toBe(false);
		pointer('pointerdown');
		pointer('pointerup');
		expect(click(1)).toBe(false);
	});
});
