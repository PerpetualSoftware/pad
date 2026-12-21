// @vitest-environment jsdom
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { startDynamicType } from './dynamicType';

let cleanups: Array<() => void> = [];

function stubCssSupports(supported: boolean) {
	vi.stubGlobal('CSS', {
		supports: vi.fn((prop: string, val?: string) => prop === 'font' && val === '-apple-system-body' && supported),
	});
}

function stubProbeFontSize(getSize: () => string) {
	const origGetComputedStyle = window.getComputedStyle.bind(window);
	return vi.spyOn(window, 'getComputedStyle').mockImplementation((el: Element, pseudo?: string | null) => {
		if (el.getAttribute('aria-hidden') === 'true' && el.textContent) {
			return { fontSize: getSize() } as CSSStyleDeclaration;
		}
		return origGetComputedStyle(el, pseudo);
	});
}

beforeEach(() => {
	cleanups = [];
	document.body.innerHTML = '';
	document.documentElement.style.removeProperty('--system-text-factor');
});

afterEach(() => {
	for (const stop of cleanups) stop();
	cleanups = [];
	vi.restoreAllMocks();
	vi.unstubAllGlobals();
	document.body.innerHTML = '';
	document.documentElement.style.removeProperty('--system-text-factor');
});

describe('startDynamicType', () => {
	it('sets --system-text-factor to 1 when the probe computes to 17px', () => {
		stubCssSupports(true);
		stubProbeFontSize(() => '17px');
		const setPropSpy = vi.spyOn(CSSStyleDeclaration.prototype, 'setProperty');

		cleanups.push(startDynamicType());

		expect(document.documentElement.style.getPropertyValue('--system-text-factor')).toBe('1');
		const probe = document.body.querySelector<HTMLElement>('[aria-hidden="true"]');
		expect(probe).not.toBeNull();
		expect(probe!.style.position).toBe('absolute');
		expect(probe!.style.visibility).toBe('hidden');
		expect(probe!.hasAttribute('tabindex')).toBe(false);
		expect(setPropSpy).toHaveBeenCalledWith('font', '-apple-system-body');
	});

	it('runs only once while active and can start again after cleanup', () => {
		stubCssSupports(true);
		stubProbeFontSize(() => '17px');

		const stop1 = startDynamicType();
		const stop2 = startDynamicType();
		expect(document.body.children).toHaveLength(1);

		stop2();
		expect(document.body.children).toHaveLength(1);

		stop1();
		expect(document.body.children).toHaveLength(0);

		cleanups.push(startDynamicType());
		expect(document.body.children).toHaveLength(1);
	});

	it('sets --system-text-factor to 23/17 when the probe computes to 23px', () => {
		stubCssSupports(true);
		stubProbeFontSize(() => '23px');

		cleanups.push(startDynamicType());

		expect(Number(document.documentElement.style.getPropertyValue('--system-text-factor'))).toBeCloseTo(23 / 17, 10);
	});

	it.each(['13px', '61px', 'NaN', ''])('clears --system-text-factor when the probe computes to %j', (reported) => {
		stubCssSupports(true);
		document.documentElement.style.setProperty('--system-text-factor', '1.2');
		stubProbeFontSize(() => reported);

		cleanups.push(startDynamicType());

		expect(document.documentElement.style.getPropertyValue('--system-text-factor')).toBe('');
	});

	it('accepts inclusive bounds 14px and 60px', () => {
		stubCssSupports(true);
		let size = '14px';
		stubProbeFontSize(() => size);

		const stop = startDynamicType();
		cleanups.push(stop);
		expect(Number(document.documentElement.style.getPropertyValue('--system-text-factor'))).toBeCloseTo(14 / 17, 10);

		size = '60px';
		window.dispatchEvent(new Event('pageshow'));
		expect(Number(document.documentElement.style.getPropertyValue('--system-text-factor'))).toBeCloseTo(60 / 17, 10);
	});

	it('adds no probe and sets nothing when -apple-system-body is unsupported', () => {
		stubCssSupports(false);
		document.documentElement.style.setProperty('--system-text-factor', '1.25');

		cleanups.push(startDynamicType());

		expect(document.body.children).toHaveLength(0);
		expect(document.documentElement.style.getPropertyValue('--system-text-factor')).toBe('1.25');
	});

	it('re-reads on visibilitychange when visible, on pageshow, and on ResizeObserver', () => {
		stubCssSupports(true);
		let size = '17px';
		stubProbeFontSize(() => size);

		let roCallback: ResizeObserverCallback | null = null;
		const disconnect = vi.fn();
		const observe = vi.fn();
		vi.stubGlobal(
			'ResizeObserver',
			class {
				constructor(cb: ResizeObserverCallback) {
					roCallback = cb;
				}
				observe = observe;
				disconnect = disconnect;
				unobserve = vi.fn();
			},
		);

		cleanups.push(startDynamicType());
		expect(document.documentElement.style.getPropertyValue('--system-text-factor')).toBe('1');
		expect(observe).toHaveBeenCalledTimes(1);

		// Hidden visibilitychange must not trigger a read.
		size = '20px';
		Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'hidden' });
		document.dispatchEvent(new Event('visibilitychange'));
		expect(document.documentElement.style.getPropertyValue('--system-text-factor')).toBe('1');

		// Visible visibilitychange re-reads.
		Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible' });
		document.dispatchEvent(new Event('visibilitychange'));
		expect(Number(document.documentElement.style.getPropertyValue('--system-text-factor'))).toBeCloseTo(20 / 17, 10);

		// ResizeObserver re-reads.
		size = '24px';
		roCallback!([], {} as ResizeObserver);
		expect(Number(document.documentElement.style.getPropertyValue('--system-text-factor'))).toBeCloseTo(24 / 17, 10);

		// pageshow re-reads.
		size = '19px';
		window.dispatchEvent(new Event('pageshow'));
		expect(Number(document.documentElement.style.getPropertyValue('--system-text-factor'))).toBeCloseTo(19 / 17, 10);
	});

	it('tolerates a missing ResizeObserver', () => {
		stubCssSupports(true);
		stubProbeFontSize(() => '17px');
		vi.stubGlobal('ResizeObserver', undefined);

		cleanups.push(startDynamicType());

		expect(document.documentElement.style.getPropertyValue('--system-text-factor')).toBe('1');
	});

	it('cleanup removes the probe and listeners', () => {
		stubCssSupports(true);
		let size = '17px';
		const styleSpy = stubProbeFontSize(() => size);

		const disconnect = vi.fn();
		vi.stubGlobal(
			'ResizeObserver',
			class {
				observe = vi.fn();
				disconnect = disconnect;
				unobserve = vi.fn();
			},
		);

		const stop = startDynamicType();
		expect(document.body.children).toHaveLength(1);
		const readsBeforeStop = styleSpy.mock.calls.length;

		stop();

		expect(document.body.children).toHaveLength(0);
		expect(disconnect).toHaveBeenCalledTimes(1);

		size = '25px';
		Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible' });
		document.dispatchEvent(new Event('visibilitychange'));
		window.dispatchEvent(new Event('pageshow'));

		expect(styleSpy.mock.calls.length).toBe(readsBeforeStop);
		expect(document.documentElement.style.getPropertyValue('--system-text-factor')).toBe('1');
	});
});
