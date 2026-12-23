// The phone app drops its own bar only while the page says a header with the account
// button is on screen, so what is said, and when, is the contract.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

let sent: string[];
let padApp: typeof import('./padApp.svelte').padApp;
const inApp = () => {
	(window as unknown as Record<string, unknown>).padApp = { postMessage: (m: string) => sent.push(m) };
};
const restored = (persisted: boolean) =>
	window.dispatchEvent(Object.assign(new Event('pageshow'), { persisted }));

beforeEach(async () => {
	vi.useFakeTimers();
	vi.resetModules();
	sent = [];
	({ padApp } = await import('./padApp.svelte'));
});
afterEach(() => {
	vi.runAllTimers();
	vi.useRealTimers();
	delete (window as unknown as Record<string, unknown>).padApp;
});

describe('in a browser, or an app with no channel', () => {
	it('is not available and does nothing', () => {
		expect(padApp.available).toBe(false);
		const gone = padApp.headerShown();
		padApp.open('accounts');
		gone();
		vi.runAllTimers();
		expect(sent).toEqual([]);
	});

	it('does not take something else called padApp for the channel', () => {
		(window as unknown as Record<string, unknown>).padApp = {};
		expect(padApp.available).toBe(false);
	});
});

describe('in the app', () => {
	beforeEach(inApp);

	it('says shown at once, and hidden once no header has come back', () => {
		const gone = padApp.headerShown();
		expect(sent).toEqual(['shown system']);
		gone();
		expect(sent).toEqual(['shown system']);
		vi.runAllTimers();
		expect(sent).toEqual(['shown system', 'hidden']);
	});

	it('says nothing when one header takes over from another, in either order', () => {
		const first = padApp.headerShown();
		first();
		const second = padApp.headerShown();
		const third = padApp.headerShown();
		second();
		vi.runAllTimers();
		expect(sent).toEqual(['shown system']);
		third();
		third();
		vi.runAllTimers();
		expect(sent).toEqual(['shown system', 'hidden']);
	});

	it('says it again when Back brings the whole page back', () => {
		padApp.headerShown();
		restored(false);
		expect(sent).toEqual(['shown system']);
		restored(true);
		expect(sent).toEqual(['shown system', 'shown system']);
	});

	it('says which theme was chosen, and says so again when it changes', () => {
		padApp.theme('dark');
		expect(sent).toEqual([]);
		padApp.headerShown();
		padApp.theme('dark');
		padApp.theme('system');
		expect(sent).toEqual(['shown dark', 'shown system']);
	});

	it.each(['accounts', 'share', 'settings'] as const)('asks for the %s sheet', (sheet) => {
		padApp.open(sheet);
		expect(sent).toEqual([sheet]);
	});
});

describe('a finger held on a card', () => {
	const agent = (ua: string) => vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue(ua);
	afterEach(() => vi.restoreAllMocks());

	it.each([
		['a browser', 'Mozilla/5.0 (Linux; Android 16) Chrome/140', true],
		['the iPhone app, which shows nothing of its own there', 'Mozilla/5.0 (iPhone) PadShell/1.9', true],
		['an Android app with no channel, which opens its own menu', 'Mozilla/5.0 (Linux; Android 16; wv) PadShell/1.9', false],
	])('%s', (_, ua, ours) => {
		agent(ua);
		expect(padApp.canHold).toBe(ours);
	});

	it('is told to an app with the channel', () => {
		agent('Mozilla/5.0 (Linux; Android 16; wv) PadShell/2.0');
		inApp();
		expect(padApp.canHold).toBe(true);
		padApp.hold();
		expect(sent).toEqual(['hold']);
	});
});
