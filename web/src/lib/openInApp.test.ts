import { afterEach, describe, expect, it, vi } from 'vitest';
import {
	androidIntentHref, appleItunesMetaContent, detectPlatform, dismissOpenInApp,
	isOpenInAppDismissed, openViaSchemeThenStore, schemeHref,
} from './openInApp';

const origin = 'https://app.getpad.dev';
const pathname = '/user/workspace/tasks/TASK-5';
const key = 'pad-open-in-app-dismissed-until';
const thirtyDays = 30 * 24 * 60 * 60 * 1000;

describe('detectPlatform', () => {
	it.each([
		['Mozilla/5.0 (Linux; Android 14) Chrome/130.0 Mobile Safari/537.36', 0, 'android'],
		['Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) Version/18.0 Mobile/15E148 Safari/604.1', 5, 'ios-safari'],
		['Mozilla/5.0 (iPhone) CriOS/130.0 Mobile/15E148 Safari/604.1', 5, 'ios-other'],
		['Mozilla/5.0 (iPhone) FxiOS/130.0 Mobile/15E148 Safari/605.1.15', 5, 'ios-other'],
		['Mozilla/5.0 (iPhone) AppleWebKit/605.1.15 Mobile/15E148', 5, 'ios-other'],
		['Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15) Version/18.0 Safari/605.1.15', 5, 'ios-safari'],
		['Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15) Version/18.0 Safari/605.1.15', 0, 'other'],
		['Mozilla/5.0 (Windows NT 10.0; Win64; x64) Chrome/130.0 Safari/537.36', 0, 'other'],
		...['CriOS', 'FxiOS', 'EdgiOS', 'OPiOS', 'OPT/', 'GSA/', 'DuckDuckGo'].map((marker) =>
			[`Mozilla/5.0 (iPad) Version/18.0 Safari/605.1.15 ${marker}`, 5, 'ios-other'] as const),
		['Mozilla/5.0 (iPod) Safari/605.1.15', 5, 'ios-other'],
	] as const)('classifies %s with %i touch points as %s', (ua, touches, expected) => {
		expect(detectPlatform(ua, touches)).toBe(expected);
	});
});

describe('link builders', () => {
	it('builds the exact Android intent with its store fallback', () => {
		expect(androidIntentHref(origin, pathname)).toBe('intent://open?url=https%3A%2F%2Fapp.getpad.dev%2Fuser%2Fworkspace%2Ftasks%2FTASK-5#Intent;scheme=com.perpetualsoftware.pad;package=com.perpetualsoftware.pad;S.browser_fallback_url=https%3A%2F%2Fplay.google.com%2Fstore%2Fapps%2Fdetails%3Fid%3Dcom.perpetualsoftware.pad;end');
	});
	it('builds the exact scheme URL and Apple meta content', () => {
		expect(schemeHref(origin, pathname)).toBe('com.perpetualsoftware.pad://open?url=https%3A%2F%2Fapp.getpad.dev%2Fuser%2Fworkspace%2Ftasks%2FTASK-5');
		expect(appleItunesMetaContent(origin, pathname)).toBe('app-id=6785342186, app-argument=https://app.getpad.dev/user/workspace/tasks/TASK-5');
	});
});

describe('dismissal', () => {
	function storage() {
		const values = new Map<string, string>();
		return {
			getItem: (key: string) => values.get(key) ?? null,
			setItem: (key: string, value: string) => { values.set(key, value); },
		};
	}
	it('persists a thirty-day dismissal with an exclusive expiry', () => {
		const store = storage();
		const now = 1000;
		expect(isOpenInAppDismissed(store, now)).toBe(false);
		dismissOpenInApp(store, now);
		expect(store.getItem(key)).toBe(String(now + thirtyDays));
		expect(isOpenInAppDismissed(store, now + 1)).toBe(true);
		expect(isOpenInAppDismissed(store, now + thirtyDays - 1)).toBe(true);
		expect(isOpenInAppDismissed(store, now + thirtyDays)).toBe(false);
		expect(isOpenInAppDismissed(store, now + thirtyDays + 1)).toBe(false);
	});
	it('ignores non-numeric stored values', () => {
		const store = storage();
		store.setItem(key, 'abc');
		expect(isOpenInAppDismissed(store, 1000)).toBe(false);
	});
	it('tolerates storage read and write failures', () => {
		const store = {
			getItem: () => { throw new Error('unavailable'); },
			setItem: () => { throw new Error('unavailable'); },
		};
		expect(isOpenInAppDismissed(store, 1000)).toBe(false);
		expect(() => dismissOpenInApp(store, 1000)).not.toThrow();
	});
});

describe('openViaSchemeThenStore', () => {
	afterEach(() => vi.useRealTimers());
	function setup() {
		vi.useFakeTimers();
		const navigations: string[] = [];
		const win = Object.assign(new EventTarget(), {
			location: { set href(value: string) { navigations.push(value); } },
			setTimeout: (callback: () => void, delay: number) => Number(setTimeout(callback, delay)),
			clearTimeout: (id: number) => clearTimeout(id),
		});
		const doc = Object.assign(new EventTarget(), { visibilityState: 'visible' });
		const removeWindowListener = vi.spyOn(win, 'removeEventListener');
		const removeDocumentListener = vi.spyOn(doc, 'removeEventListener');
		const scheme = schemeHref(origin, pathname);
		const storeUrl = 'https://apps.apple.com/app/id6785342186';
		const cancel = openViaSchemeThenStore(win, doc, scheme, storeUrl, 1500);
		function expectClean() {
			expect(vi.getTimerCount()).toBe(0);
			expect(removeWindowListener).toHaveBeenCalledWith('pagehide', expect.any(Function));
			expect(removeDocumentListener).toHaveBeenCalledWith('visibilitychange', expect.any(Function));
		}
		return { win, doc, navigations, scheme, storeUrl, cancel, expectClean };
	}
	it('opens the scheme immediately, then the store only after 1500 ms visible', () => {
		const f = setup();
		expect(f.navigations).toEqual([f.scheme]);
		vi.advanceTimersByTime(1499);
		expect(f.navigations).toEqual([f.scheme]);
		vi.advanceTimersByTime(1);
		expect(f.navigations).toEqual([f.scheme, f.storeUrl]);
		f.expectClean();
	});
	it.each(['visibilitychange', 'pagehide', 'cancel'])('cancels on %s', (event) => {
		const f = setup();
		vi.advanceTimersByTime(500);
		if (event === 'visibilitychange') {
			f.doc.visibilityState = 'hidden';
			f.doc.dispatchEvent(new Event(event));
			f.doc.visibilityState = 'visible';
		} else if (event === 'pagehide') {
			f.win.dispatchEvent(new Event(event));
		} else {
			f.cancel();
		}
		f.expectClean();
		vi.advanceTimersByTime(2000);
		expect(f.navigations).toEqual([f.scheme]);
	});
	it('does not redirect if hidden when the timer fires even without an event', () => {
		const f = setup();
		f.doc.visibilityState = 'hidden';
		vi.advanceTimersByTime(1500);
		expect(f.navigations).toEqual([f.scheme]);
		f.expectClean();
	});
});
