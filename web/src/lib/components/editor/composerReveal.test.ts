// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { createComposerReveal, type ComposerReveal } from './composerReveal';

// A page in a scroller: a 40px sticky header, then a composer `at` px down the content.
// The surface wants `text` px and obeys --ce-room; the action row is 44px, the gap 8px.
const VIEW = 800;
let up = false;
let bottom = VIEW;
let at = 700;
let text = 60;
let content = 1000;
let scrollTop = 0;
let scroller: HTMLElement;
let root: HTMLElement;
let surface: HTMLElement;
let reveal: ComposerReveal;

const rect = (top: number, height: number) => ({ top, height, bottom: top + height, left: 0, right: 390, width: 390 }) as DOMRect;
const room = () => parseFloat(root.style.getPropertyValue('--ce-room')) || 360;
const surfaceHeight = () => Math.min(text, 360, room());
const beside = () => root.style.flexDirection === 'row';
const rootHeight = () => (beside() ? Math.max(surfaceHeight(), 44) : surfaceHeight() + 8 + 44);
const box = () => root.getBoundingClientRect();

beforeEach(() => {
	up = false;
	bottom = VIEW;
	at = 700;
	text = 60;
	content = 1000;
	scrollTop = 0;
	document.body.innerHTML = `
		<div id="scroller" style="overflow-y: auto">
			<div id="header" style="position: sticky; top: 0px"></div>
			<div id="root" style="row-gap: 8px"><div id="surface"><div tabindex="0"></div></div><div id="actions"><button></button></div></div>
		</div>`;
	const get = (id: string) => document.getElementById(id)!;
	scroller = get('scroller');
	root = get('root');
	surface = get('surface');
	const padding = () => parseFloat(scroller.style.paddingBottom) || 0;
	Object.defineProperties(scroller, {
		clientHeight: { get: () => VIEW },
		scrollHeight: { get: () => Math.max(VIEW, content + padding()) },
		scrollTop: {
			get: () => scrollTop,
			set: (v: number) => (scrollTop = Math.max(0, Math.min(v, scroller.scrollHeight - VIEW)))
		}
	});
	scroller.getBoundingClientRect = () => rect(0, VIEW);
	get('header').getBoundingClientRect = () => rect(0, 40);
	root.getBoundingClientRect = () => rect(at - scrollTop, rootHeight());
	surface.getBoundingClientRect = () => rect(at - scrollTop, surfaceHeight());
	Object.defineProperty(get('actions'), 'offsetHeight', { get: () => 44 });
	vi.stubGlobal('innerHeight', VIEW);
	vi.stubGlobal('innerWidth', 390);
	vi.stubGlobal('visualViewport', { width: 390, get height() { return bottom; }, offsetTop: 0, pageTop: 0, pageLeft: 0 });
	reveal = createComposerReveal({ root, surface, actions: get('actions') }, () => up);
	(surface.firstElementChild as HTMLElement).focus();
});
afterEach(() => {
	vi.unstubAllGlobals();
	document.body.innerHTML = '';
});

function raise(to = 450) {
	up = true;
	bottom = to;
	reveal.viewportChanged();
}

describe('createComposerReveal', () => {
	it('puts the whole composer above the keyboard, with end room when the page runs out', () => {
		raise();
		expect(box().bottom).toBe(442);
		expect(scroller.style.paddingBottom).not.toBe('');
	});

	it('does nothing with the keyboard down or without focus', () => {
		reveal.viewportChanged();
		reveal.focused();
		reveal.resized();
		expect(scrollTop).toBe(0);
		(document.activeElement as HTMLElement).blur();
		raise();
		expect(scrollTop).toBe(0);
		expect(root.style.getPropertyValue('--ce-room')).toBe('');
	});

	it('follows the box as it grows, then caps it so both ends stay visible', () => {
		raise();
		text = 160;
		reveal.resized();
		expect(box().bottom).toBe(442);
		text = 2000;
		reveal.resized();
		expect(box().bottom).toBe(442);
		expect(box().top).toBe(48);
	});

	it('puts the buttons beside the box where the two do not fit one above the other', () => {
		text = 300;
		raise(150);
		expect(beside()).toBe(true);
		expect(box().top).toBe(48);
		expect(box().bottom).toBe(142);
	});

	it('follows a keyboard that slides up in steps', () => {
		for (const to of [700, 600, 500, 450]) {
			raise(to);
			expect(box().bottom).toBeLessThanOrEqual(to - 8);
		}
	});

	it('leaves a reader who scrolled away where they are on a later viewport change', () => {
		content = 3000;
		raise();
		scrollTop += 500;
		const there = scrollTop;
		raise(430);
		expect(scrollTop).toBe(there);
		reveal.resized();
		expect(scrollTop).toBe(there);
		reveal.focused();
		expect(box().top).toBe(48);
	});

	it('reveals again after a rotation, wherever the new layout left it', () => {
		content = 3000;
		raise();
		at = 1400;
		vi.stubGlobal('innerWidth', 800);
		raise(300);
		expect(box().bottom).toBe(292);
	});

	it('gives everything back when the keyboard closes, and keeps it on blur', () => {
		raise();
		const padding = scroller.style.paddingBottom;
		(document.activeElement as HTMLElement).blur();
		expect(scroller.style.paddingBottom).toBe(padding);
		up = false;
		bottom = VIEW;
		reveal.viewportChanged();
		expect(scroller.style.paddingBottom).toBe('');
		expect(root.style.getPropertyValue('--ce-room')).toBe('');
	});
});
