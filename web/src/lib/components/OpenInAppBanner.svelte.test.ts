import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/svelte';
import { tick } from 'svelte';

vi.mock('$app/state', async () => await import('../../test/mocks/app-state-reactive.svelte'));
vi.mock('$lib/openInApp', { spy: true });

import { page } from '$app/state';
import { androidIntentHref, openViaSchemeThenStore, schemeHref, APP_STORE_URL } from '$lib/openInApp';
import OpenInAppBanner from './OpenInAppBanner.svelte';

const itemRoute = '/[username]/[workspace]/[collection]/[slug]';
const path = '/user/workspace/tasks/TASK-5';
const android = 'Mozilla/5.0 (Linux; Android 14) Chrome/130.0 Mobile Safari/537.36';
const safari = 'Mozilla/5.0 (iPhone) Version/18.0 Mobile/15E148 Safari/604.1';
const chromeIos = 'Mozilla/5.0 (iPhone) CriOS/130.0 Mobile/15E148 Safari/604.1';
const desktop = 'Mozilla/5.0 (Windows NT 10.0) Chrome/130.0 Safari/537.36';
const key = 'pad-open-in-app-dismissed-until';
const banner = () => screen.queryByText('Open this item in the Pad app');
const metas = () => document.head.querySelectorAll('meta[name="apple-itunes-app"]');

function platform(ua: string, maxTouchPoints = 5) {
	vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue(ua);
	Object.defineProperty(navigator, 'maxTouchPoints', { configurable: true, value: maxTouchPoints });
}
function navigate(pathname: string, route = itemRoute) {
	window.history.replaceState({}, '', `${pathname}?x=1#y`);
	page.url = new URL(window.location.href);
	page.route = { id: route };
}
async function mount() {
	const result = render(OpenInAppBanner);
	await tick();
	return result;
}

beforeEach(() => {
	platform(android);
	navigate(path);
});
afterEach(() => {
	cleanup();
	vi.restoreAllMocks();
	vi.useRealTimers();
});

describe('OpenInAppBanner', () => {
	it('offers an Android intent containing only origin and pathname', async () => {
		await mount();
		expect(banner()).toBeVisible();
		const href = screen.getByRole('link', { name: 'Open' }).getAttribute('href');
		expect(href).toBe(androidIntentHref(window.location.origin, path));
		for (const excluded of ['x%3D1', '%23y', '?x=1']) expect(href).not.toContain(excluded);
		expect(metas()).toHaveLength(1);
	});
	it('hides both the banner and meta inside the native shell', async () => {
		platform(`${android} PadShell/1`);
		await mount();
		expect(banner()).toBeNull();
		expect(metas()).toHaveLength(0);
	});
	it.each([
		'/[username]/[workspace]/tags/[tag]',
		'/[username]/[workspace]/playbooks/[slug]',
		'/[username]/[workspace]/insights/print',
		'/login',
	])('hides both the banner and meta on %s', async (route) => {
		page.route = { id: route };
		await mount();
		expect(banner()).toBeNull();
		expect(metas()).toHaveLength(0);
	});
	it('leaves iPhone Safari to its single Smart App Banner meta tag', async () => {
		platform(safari);
		await mount();
		expect(banner()).toBeNull();
		expect(metas()).toHaveLength(1);
		expect(metas()[0]).toHaveAttribute('content', `app-id=6785342186, app-argument=${window.location.origin}${path}`);
	});
	it('updates links and meta between items and removes them on a tags route', async () => {
		await mount();
		const nextPath = '/user/workspace/tasks/another-item';
		navigate(nextPath);
		await tick();
		expect(metas()).toHaveLength(1);
		expect(metas()[0]).toHaveAttribute('content', `app-id=6785342186, app-argument=${window.location.origin}${nextPath}`);
		expect(screen.getByRole('link', { name: 'Open' })).toHaveAttribute('href', androidIntentHref(window.location.origin, nextPath));
		navigate('/user/workspace/tags/example', '/[username]/[workspace]/tags/[tag]');
		await tick();
		expect(banner()).toBeNull();
		expect(metas()).toHaveLength(0);
	});
	it('persists dismissal for thirty days without hiding the meta', async () => {
		vi.spyOn(Date, 'now').mockReturnValue(1000);
		const first = await mount();
		await fireEvent.click(screen.getByRole('button', { name: 'Dismiss' }));
		expect(banner()).toBeNull();
		expect(localStorage.getItem(key)).toBe(String(1000 + 30 * 24 * 60 * 60 * 1000));
		expect(metas()).toHaveLength(1);
		first.unmount();
		const second = await mount();
		expect(banner()).toBeNull();
		second.unmount();
		localStorage.setItem(key, '999');
		await mount();
		expect(banner()).toBeVisible();
	});
	it('still shows and dismisses when accessing localStorage throws', async () => {
		vi.spyOn(window, 'localStorage', 'get').mockImplementation(() => { throw new Error('unavailable'); });
		await mount();
		expect(banner()).toBeVisible();
		await fireEvent.click(screen.getByRole('button', { name: 'Dismiss' }));
		expect(banner()).toBeNull();
	});
	it.each([android, safari, chromeIos, desktop])('never navigates on mount for %s', async (ua) => {
		platform(ua);
		vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
		const before = window.location.href;
		await mount();
		await vi.advanceTimersByTimeAsync(2000);
		expect(window.location.href).toBe(before);
		expect(openViaSchemeThenStore).not.toHaveBeenCalled();
		if (ua === desktop) expect(banner()).toBeNull();
	});
	it('opens other iOS browsers only on click and cancels on destroy', async () => {
		platform(chromeIos);
		const cancel = vi.fn();
		vi.mocked(openViaSchemeThenStore).mockReturnValue(cancel);
		const component = await mount();
		expect(banner()).toBeVisible();
		await fireEvent.click(screen.getByRole('button', { name: 'Open' }));
		expect(openViaSchemeThenStore).toHaveBeenCalledWith(window, document, schemeHref(window.location.origin, path), APP_STORE_URL, 1500);
		component.unmount();
		expect(cancel).toHaveBeenCalled();
	});
});
