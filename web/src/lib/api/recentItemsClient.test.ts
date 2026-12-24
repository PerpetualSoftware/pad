// TASK-5110: the recently viewed sync runs in the background, so its requests
// fail quietly. The registered outage, busy and session-expiry handling is for
// requests a person is waiting on. Drives the real request() through `api`.
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
	api,
	setAccessRevokedHandler,
	setDatabaseBusyHandler,
	setNetworkUnreachableHandler,
	setRateLimitHandler,
} from './client';
import { registerSessionExpiryKeeper } from '#lib/stores/sessionExpiryKeep.ts';

const revoked = vi.fn();
const busy = vi.fn();
const unreachable = vi.fn();
const limited = vi.fn();
const kept = vi.fn();
let unregister: () => void;

const answer = (status: number, body: unknown, headers: Record<string, string> = {}) =>
	vi.fn(async (_url: string, _init?: RequestInit) =>
		new Response(status === 204 ? null : JSON.stringify(body), { status, headers }),
	);
const refusal = (code: string) => ({ error: { code, message: 'no' } });

beforeEach(() => {
	vi.unstubAllGlobals();
	for (const f of [revoked, busy, unreachable, limited, kept]) f.mockReset();
	setAccessRevokedHandler(revoked);
	setDatabaseBusyHandler(busy);
	setNetworkUnreachableHandler(unreachable);
	setRateLimitHandler(limited);
	unregister = registerSessionExpiryKeeper(kept);
});
afterEach(() => {
	unregister();
	setAccessRevokedHandler(null);
	setDatabaseBusyHandler(null);
	setNetworkUnreachableHandler(null);
	setRateLimitHandler(null);
	vi.unstubAllGlobals();
	vi.useRealTimers();
});

const CALLS: Array<[string, () => Promise<unknown>]> = [
	['list', () => api.recentItems.list('user-a')],
	['record', () => api.recentItems.record([{ item_id: 'a', age_ms: 5 }], 'user-a')],
];

describe('the recent items requests', () => {
	it('address /me/recent-items with the wire shape', async () => {
		const fetch = answer(200, { items: [] });
		vi.stubGlobal('fetch', fetch);
		await api.recentItems.list('user-a');
		await api.recentItems.record([{ item_id: 'a', age_ms: 5 }], 'user-a');
		vi.stubGlobal('fetch', fetch.mockImplementation(async () => new Response(null, { status: 204 })));
		await api.recentItems.clear('user-a');
		// Each names the user the page shows, so a changed cookie is refused.
		for (const [, init] of fetch.mock.calls) {
			expect(new Headers(init?.headers).get('X-Pad-Expected-User')).toBe('user-a');
			expect(new Headers(init?.headers).get('Content-Type')).toBe('application/json');
		}
		expect(fetch.mock.calls.map(([url, init]) => [init?.method ?? 'GET', url, init?.body])).toEqual([
			['GET', '/api/v1/me/recent-items', undefined],
			['POST', '/api/v1/me/recent-items', '{"views":[{"item_id":"a","age_ms":5}]}'],
			['DELETE', '/api/v1/me/recent-items', undefined],
		]);
	});

	it.each(CALLS)('%s: an unreachable server raises no outage notice', async (_n, call) => {
		vi.stubGlobal('fetch', vi.fn(async () => Promise.reject(new TypeError('Failed to fetch'))));
		await expect(call()).rejects.toMatchObject({ code: 'network_unreachable' });
		expect(unreachable).not.toHaveBeenCalled();
	});

	it.each(CALLS)('%s: a 401 does not send the page to sign in', async (_n, call) => {
		const win = { location: { pathname: '/dave/pad', search: '', href: '' } };
		vi.stubGlobal('window', win);
		vi.stubGlobal('fetch', answer(401, refusal('unauthorized')));
		await expect(call()).rejects.toMatchObject({ code: 'unauthorized' });
		expect(kept).not.toHaveBeenCalled();
		expect(win.location.href).toBe('');
	});

	it.each(CALLS)('%s: a 403 or 404 reaches no access-revoked handling', async (_n, call) => {
		vi.stubGlobal('fetch', answer(403, refusal('session_required')));
		await expect(call()).rejects.toMatchObject({ code: 'session_required' });
		vi.stubGlobal('fetch', answer(404, refusal('not_found')));
		await expect(call()).rejects.toMatchObject({ code: 'not_found' });
		expect(revoked).not.toHaveBeenCalled();
	});

	it.each(CALLS)('%s: a busy server raises no notice and is asked once', async (_n, call) => {
		const db = answer(503, refusal('database_busy'), { 'Retry-After': '0' });
		vi.stubGlobal('fetch', db);
		await expect(call()).rejects.toMatchObject({ code: 'database_busy' });
		const rate = answer(429, refusal('rate_limited'), { 'Retry-After': '0' });
		vi.stubGlobal('fetch', rate);
		await expect(call()).rejects.toMatchObject({ code: 'rate_limited' });
		expect(db).toHaveBeenCalledTimes(1);
		expect(rate).toHaveBeenCalledTimes(1);
		expect(busy).not.toHaveBeenCalled();
		expect(limited).not.toHaveBeenCalled();
	});

	it('clear, which a person asked for, keeps the ordinary handling', async () => {
		vi.stubGlobal('fetch', vi.fn(async () => Promise.reject(new TypeError('Failed to fetch'))));
		await expect(api.recentItems.clear('user-a')).rejects.toMatchObject({ code: 'network_unreachable' });
		expect(unreachable).toHaveBeenCalledTimes(1);
	});
});
