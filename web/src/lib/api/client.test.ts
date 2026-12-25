import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import {
	api,
	parseRetryAfterMs,
	isRateLimitError,
	PadApiError,
	setRateLimitHandler,
	setReturnPathProvider,
	setDatabaseBusyHandler,
	isDatabaseBusyError,
	databaseBusyMessage,
	isNotFoundError,
	isUpdateConflictError,
	isConflictOrNotFound,
	MAX_RATE_LIMIT_RETRIES,
	rateLimitRetryDelayMs
} from './client';

// The 401 interceptor branches on `typeof window !== 'undefined'`. The
// vitest environment here is 'node' (see vitest.config.ts), so `window` is
// absent by default — exactly like calling the client from a non-browser
// context. Tests that need to observe the redirect side effect stub a
// minimal `window` global and restore it afterward so other tests keep
// running in the "no window" (no-op redirect) branch.
function stubWindow(pathname: string, search = '') {
	const win = {
		location: {
			pathname,
			search,
			href: '',
		},
	};
	vi.stubGlobal('window', win);
	return win;
}

function mockFetchOnce(status: number, body: unknown) {
	vi.stubGlobal(
		'fetch',
		vi.fn(async () => ({
			status,
			ok: status >= 200 && status < 300,
			json: async () => body,
		}))
	);
}

// BUG-2265 Pattern C: retry paths must recover from BOTH a 409 update_conflict
// (settings/schema changed) AND a 404 not_found (a competing RENAME killed the
// slug). These verify the classification helpers those retries branch on, and
// that a real 404/409 response surfaces as the right PadApiError code.
describe('conflict/not-found classification (BUG-2265 Pattern C)', () => {
	beforeEach(() => vi.unstubAllGlobals());
	afterEach(() => vi.unstubAllGlobals());

	it('a 404 surfaces as not_found and is classified for retry', async () => {
		mockFetchOnce(404, { error: { code: 'not_found', message: 'gone' } });
		const err = await api.collections
			.update('ws', 'renamed-away', { settings: '{}' })
			.then(() => null)
			.catch((e) => e);
		expect(err).toBeInstanceOf(PadApiError);
		expect((err as PadApiError).code).toBe('not_found');
		expect(isNotFoundError(err)).toBe(true);
		expect(isConflictOrNotFound(err)).toBe(true);
		expect(isUpdateConflictError(err)).toBe(false);
	});

	it('a 409 surfaces as update_conflict and is classified for retry', async () => {
		mockFetchOnce(409, {
			error: { code: 'update_conflict', message: 'stale', details: { ref: 'tasks' } },
		});
		const err = await api.collections
			.update('ws', 'tasks', { settings: '{}', expected_updated_at: 'x' })
			.then(() => null)
			.catch((e) => e);
		expect(err).toBeInstanceOf(PadApiError);
		expect((err as PadApiError).code).toBe('update_conflict');
		expect(isUpdateConflictError(err)).toBe(true);
		expect(isConflictOrNotFound(err)).toBe(true);
		expect(isNotFoundError(err)).toBe(false);
	});

	it('an unrelated error is NOT classified for conflict/not-found retry', async () => {
		mockFetchOnce(500, { error: { code: 'internal_error', message: 'boom' } });
		const err = await api.collections
			.update('ws', 'tasks', { settings: '{}' })
			.then(() => null)
			.catch((e) => e);
		expect(isConflictOrNotFound(err)).toBe(false);
	});
});

describe('api client 401 handling (BUG-1929)', () => {
	beforeEach(() => {
		vi.unstubAllGlobals();
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	it('surfaces the real server message for a bad /auth/login attempt, without redirecting', async () => {
		const win = stubWindow('/login');
		mockFetchOnce(401, { error: { code: 'unauthorized', message: 'Invalid email or password' } });

		await expect(api.auth.login('a@b.com', 'wrong')).rejects.toMatchObject({
			message: 'Invalid email or password',
			code: 'unauthorized',
		});
		expect(win.location.href).toBe('');
	});

	it('surfaces the real server message for a bad /auth/2fa/login-verify attempt, without redirecting', async () => {
		const win = stubWindow('/login');
		mockFetchOnce(401, { error: { code: 'unauthorized', message: 'Invalid 2FA verification' } });

		await expect(api.auth.verify2FA('challenge-token', '000000')).rejects.toMatchObject({
			message: 'Invalid 2FA verification',
			code: 'unauthorized',
		});
		expect(win.location.href).toBe('');
	});

	it('surfaces the real server message for a bad /auth/register attempt, without redirecting', async () => {
		const win = stubWindow('/register');
		mockFetchOnce(401, { error: { code: 'unauthorized', message: 'Registration failed' } });

		await expect(api.auth.register('a@b.com', 'A', 'password123')).rejects.toMatchObject({
			message: 'Registration failed',
			code: 'unauthorized',
		});
		expect(win.location.href).toBe('');
	});

	it('still redirects to /login with a ?redirect= return-to path for a non-auth-form 401 (session expiry)', async () => {
		const win = stubWindow('/some/workspace/items', '?foo=bar');
		mockFetchOnce(401, { error: { code: 'unauthorized', message: 'Not logged in' } });

		await expect(api.items.list('some-workspace')).rejects.toMatchObject({
			message: 'Authentication required',
			code: 'unauthorized',
		});
		expect(win.location.href).toBe(
			`/login?redirect=${encodeURIComponent('/some/workspace/items?foo=bar')}`
		);
	});

	it('a 401 on the workspace export preflight keeps the return-to path too', async () => {
		const win = stubWindow('/alice/acme/settings', '?tab=general');
		mockFetchOnce(401, {});
		await expect(api.workspaces.preflightExport('acme')).rejects.toMatchObject({ code: 'unauthorized' });
		expect(win.location.href).toBe(
			`/login?redirect=${encodeURIComponent('/alice/acme/settings?tab=general')}`
		);
	});

	it('the return-to path comes from the registered provider (the page beneath an open Chat), not the address bar', async () => {
		const win = stubWindow('/messages/7');
		setReturnPathProvider(() => '/ws/tasks?status=done');
		try {
			mockFetchOnce(401, { error: { code: 'unauthorized', message: 'Not logged in' } });
			await expect(api.items.list('some-workspace')).rejects.toMatchObject({ code: 'unauthorized' });
			expect(win.location.href).toBe(`/login?redirect=${encodeURIComponent('/ws/tasks?status=done')}`);
		} finally {
			setReturnPathProvider(null);
		}
	});

	it('CONTROL: with no provider registered the return-to path is the address bar', async () => {
		const win = stubWindow('/ws/tasks', '?status=done');
		mockFetchOnce(401, { error: { code: 'unauthorized', message: 'Not logged in' } });
		await expect(api.items.list('some-workspace')).rejects.toMatchObject({ code: 'unauthorized' });
		expect(win.location.href).toBe(`/login?redirect=${encodeURIComponent('/ws/tasks?status=done')}`);
	});

	it('does not redirect (or loop) when the 401 fires while already on /login', async () => {
		const win = stubWindow('/login', '?redirect=%2Fconsole');
		mockFetchOnce(401, { error: { code: 'unauthorized', message: 'Not logged in' } });

		await expect(api.items.list('some-workspace')).rejects.toMatchObject({
			message: 'Authentication required',
		});
		expect(win.location.href).toBe('');
	});
});

describe('credential-reconfirmation 401 handling (BUG-3688, BUG-4909)', () => {
	beforeEach(() => {
		vi.unstubAllGlobals();
	});

	afterEach(() => {
		vi.unstubAllGlobals();
	});

	it('surfaces invalid_code from /auth/2fa/verify inline', async () => {
		const win = stubWindow('/settings/account', '?tab=security');
		mockFetchOnce(401, {
			error: { code: 'invalid_code', message: 'Invalid TOTP code. Please try again.' },
		});

		await expect(api.auth.totp.verify('000000', 'secret')).rejects.toMatchObject({
			code: 'invalid_code',
			message: 'Invalid TOTP code. Please try again.',
		});
		expect(win.location.href).toBe('');
	});

	it('redirects unauthorized from /auth/2fa/verify', async () => {
		const win = stubWindow('/settings/account', '?tab=security');
		mockFetchOnce(401, { error: { code: 'unauthorized', message: 'Not logged in' } });

		await expect(api.auth.totp.verify('000000', 'secret')).rejects.toMatchObject({
			code: 'unauthorized',
			message: 'Authentication required',
		});
		expect(win.location.href).toBe(
			`/login?redirect=${encodeURIComponent('/settings/account?tab=security')}`
		);
	});

	it('redirects session_ip_changed from /auth/2fa/verify', async () => {
		const win = stubWindow('/settings/account', '?tab=security');
		mockFetchOnce(401, {
			error: { code: 'session_ip_changed', message: 'Session IP changed — please log in again.' },
		});

		await expect(api.auth.totp.verify('000000', 'secret')).rejects.toMatchObject({
			code: 'unauthorized',
			message: 'Authentication required',
		});
		expect(win.location.href).toBe(
			`/login?redirect=${encodeURIComponent('/settings/account?tab=security')}`
		);
	});

	it('surfaces totp_invalid from /auth/delete-account inline', async () => {
		const win = stubWindow('/settings/account', '?tab=security');
		mockFetchOnce(401, { error: { code: 'totp_invalid', message: 'Invalid 2FA code' } });

		await expect(api.auth.deleteAccount({ totp_code: '000000' })).rejects.toMatchObject({
			code: 'totp_invalid',
			message: 'Invalid 2FA code',
		});
		expect(win.location.href).toBe('');
	});

	it('redirects session_ua_changed from /auth/delete-account', async () => {
		const win = stubWindow('/settings/account', '?tab=security');
		mockFetchOnce(401, {
			error: { code: 'session_ua_changed', message: 'Session client changed — please log in again.' },
		});

		await expect(api.auth.deleteAccount({ totp_code: '000000' })).rejects.toMatchObject({
			code: 'unauthorized',
			message: 'Authentication required',
		});
		expect(win.location.href).toBe(
			`/login?redirect=${encodeURIComponent('/settings/account?tab=security')}`
		);
	});

	it('redirects credentials_changed from /auth/delete-account', async () => {
		const win = stubWindow('/settings/account', '?tab=security');
		mockFetchOnce(401, {
			error: { code: 'credentials_changed', message: 'Credentials changed — please log in again.' },
		});

		await expect(api.auth.deleteAccount({ totp_code: '000000' })).rejects.toMatchObject({
			code: 'unauthorized',
			message: 'Authentication required',
		});
		expect(win.location.href).toBe(
			`/login?redirect=${encodeURIComponent('/settings/account?tab=security')}`
		);
	});

	it('redirects a 401 with an empty body from /auth/delete-account', async () => {
		const win = stubWindow('/settings/account', '?tab=security');
		mockFetchOnce(401, {});

		await expect(api.auth.deleteAccount({ totp_code: '000000' })).rejects.toMatchObject({
			code: 'unauthorized',
			message: 'Authentication required',
		});
		expect(win.location.href).toBe(
			`/login?redirect=${encodeURIComponent('/settings/account?tab=security')}`
		);
	});

	it('redirects totp_invalid from /auth/2fa/verify because it belongs to another path', async () => {
		const win = stubWindow('/settings/account', '?tab=security');
		mockFetchOnce(401, { error: { code: 'totp_invalid', message: 'Invalid 2FA code' } });

		await expect(api.auth.totp.verify('000000', 'secret')).rejects.toMatchObject({
			code: 'unauthorized',
			message: 'Authentication required',
		});
		expect(win.location.href).toBe(
			`/login?redirect=${encodeURIComponent('/settings/account?tab=security')}`
		);
	});
});

// ── 429 / Retry-After handling (TASK-2026) ──────────────────────────────────

/**
 * Fetch mock that returns a scripted sequence of responses. Each entry is
 * `{ status, body, retryAfter? }`; the last entry repeats for any calls
 * beyond the script length. Responses carry a minimal `headers.get` so the
 * client's `Retry-After` lookup works.
 */
function mockFetchSequence(responses: { status: number; body: unknown; retryAfter?: string }[]) {
	let i = 0;
	const fetchMock = vi.fn(async () => {
		const r = responses[Math.min(i, responses.length - 1)];
		i += 1;
		return {
			status: r.status,
			ok: r.status >= 200 && r.status < 300,
			headers: {
				get: (name: string) =>
					name.toLowerCase() === 'retry-after' ? (r.retryAfter ?? null) : null,
			},
			json: async () => r.body,
		};
	});
	vi.stubGlobal('fetch', fetchMock);
	return fetchMock;
}

describe('parseRetryAfterMs (TASK-2026)', () => {
	it('parses the delta-seconds form to milliseconds', () => {
		expect(parseRetryAfterMs('3')).toBe(3000);
		expect(parseRetryAfterMs('0')).toBe(0);
	});

	it('clamps a huge Retry-After to the 5s ceiling so the UI cannot hang', () => {
		expect(parseRetryAfterMs('86400')).toBe(5000);
	});

	it('parses the HTTP-date form as a clamped future delta', () => {
		const future = new Date(Date.now() + 2000).toUTCString();
		const ms = parseRetryAfterMs(future);
		expect(ms).not.toBeNull();
		// ~2s out, clamped to <= 5s; allow scheduling slack.
		expect(ms!).toBeGreaterThan(500);
		expect(ms!).toBeLessThanOrEqual(5000);
	});

	it('returns 0 for a past HTTP-date', () => {
		const past = new Date(Date.now() - 60_000).toUTCString();
		expect(parseRetryAfterMs(past)).toBe(0);
	});

	it('returns null for a missing / empty / garbage header', () => {
		expect(parseRetryAfterMs(null)).toBeNull();
		expect(parseRetryAfterMs(undefined)).toBeNull();
		expect(parseRetryAfterMs('')).toBeNull();
		expect(parseRetryAfterMs('   ')).toBeNull();
		expect(parseRetryAfterMs('soon')).toBeNull();
	});
});

describe('rateLimitRetryDelayMs (BUG-3192)', () => {
	it('never retries sooner than the server asked', () => {
		expect(rateLimitRetryDelayMs(1000, 0, () => 0)).toBe(1000);
		expect(rateLimitRetryDelayMs(1000, 2, () => 0)).toBe(1000);
	});

	it('spreads over one more floor above it', () => {
		expect(rateLimitRetryDelayMs(1000, 0, () => 0.5)).toBe(1500);
		expect(rateLimitRetryDelayMs(1000, 0, () => 0.999)).toBeCloseTo(1999, 0);
	});

	it('doubles the default floor per attempt when the server sent no Retry-After', () => {
		expect(rateLimitRetryDelayMs(null, 0, () => 0)).toBe(750);
		expect(rateLimitRetryDelayMs(null, 1, () => 0)).toBe(1500);
		expect(rateLimitRetryDelayMs(null, 2, () => 0)).toBe(3000);
	});

	it('stays under the 5 s ceiling for any floor at or under it', () => {
		expect(rateLimitRetryDelayMs(4000, 0, () => 0.999)).toBeLessThanOrEqual(5000);
		expect(rateLimitRetryDelayMs(4000, 0, () => 0)).toBe(4000);
		expect(rateLimitRetryDelayMs(5000, 0, () => 0.999)).toBe(5000);
	});

	it('does NOT retry when the floor is above the ceiling, rather than retrying early at it', () => {
		// Clamping 12 s down to 5 s would retry into a bucket that said wait.
		expect(rateLimitRetryDelayMs(12_000, 0, () => 0)).toBeNull();
		expect(rateLimitRetryDelayMs(5001, 0, () => 0)).toBeNull();
		// The unhinted floor crosses the cap too, from attempt 3 (6000 ms).
		expect(rateLimitRetryDelayMs(null, 3, () => 0)).toBeNull();
	});
});

describe('api client 429 handling (TASK-2026)', () => {
	beforeEach(() => {
		vi.unstubAllGlobals();
	});
	afterEach(() => {
		vi.unstubAllGlobals();
	});

	it('arms a global cooldown so a follow-up GET waits out the last Retry-After instead of bursting', async () => {
		vi.useFakeTimers();
		// Jitter pinned to the floor, so each retry sleeps exactly Retry-After.
		const random = vi.spyOn(Math, 'random').mockReturnValue(0);
		// Anchor the clock at epoch 0 so the cooldown this test arms is a
		// small number that is safely in the past once real timers resume —
		// no module-level cooldown leaks into later tests.
		vi.setSystemTime(0);
		try {
			// First chain: a GET that 429s on the original and every retry
			// (Retry-After: 1s), exhausting the retries and arming the
			// cooldown ~1s past the last one.
			mockFetchSequence([
				{ status: 429, body: { error: { code: 'rate_limited' } }, retryAfter: '1' },
			]);
			const p1 = api.workspaces.list().catch((e) => e);
			// resolve the internal retry sleeps
			await vi.advanceTimersByTimeAsync(1000 * MAX_RATE_LIMIT_RETRIES);
			expect(isRateLimitError(await p1)).toBe(true);

			// Second chain: an INDEPENDENT follow-up GET. It must sit in the
			// cooldown sleep — no network call — until the window elapses.
			const fetchMock2 = mockFetchSequence([{ status: 200, body: [] }]);
			const p2 = api.workspaces.list();
			expect(fetchMock2).toHaveBeenCalledTimes(0);
			await vi.advanceTimersByTimeAsync(1000);
			await p2;
			expect(fetchMock2).toHaveBeenCalledTimes(1);
		} finally {
			random.mockRestore();
			vi.useRealTimers();
		}
	});

	it('sleeps the JITTERED delay, not the bare Retry-After (the herd must spread)', async () => {
		// Placed right after the cooldown leg and anchored just past ITS
		// cooldown: the cooldown is module state in wall-clock ms, so a leg
		// running after the real-time 429 legs would sit in their window.
		vi.useFakeTimers();
		vi.setSystemTime(10_000);
		const random = vi.spyOn(Math, 'random').mockReturnValue(0.5);
		try {
			const fetchMock = mockFetchSequence([
				{ status: 429, body: { error: { code: 'rate_limited' } }, retryAfter: '1' },
				{ status: 200, body: [] },
			]);
			const p = api.workspaces.list();
			// Floor 1000, window up to 2000, random 0.5: the retry goes at 1500.
			await vi.advanceTimersByTimeAsync(1499);
			expect(fetchMock).toHaveBeenCalledTimes(1);
			await vi.advanceTimersByTimeAsync(1);
			await p;
			expect(fetchMock).toHaveBeenCalledTimes(2);
		} finally {
			random.mockRestore();
			vi.useRealTimers();
		}
	});

	it('a Retry-After longer than the cap is not retried: rate_limited surfaces at once', async () => {
		// Fake clock anchored in the far past, after the other anchored legs:
		// this 429 arms the module cooldown 5 s out, and in real time that
		// would stall every GET leg after it.
		vi.useFakeTimers();
		vi.setSystemTime(20_000);
		const handler = vi.fn();
		setRateLimitHandler(handler);
		try {
			const fetchMock = mockFetchSequence([
				{ status: 429, body: { error: { code: 'rate_limited' } }, retryAfter: '12' },
				{ status: 200, body: [] },
			]);
			const err = (await api.workspaces.list().catch((e) => e)) as PadApiError;
			expect(isRateLimitError(err)).toBe(true);
			expect(fetchMock, 'no retry into a bucket that asked for 12 s').toHaveBeenCalledTimes(1);
			expect(handler).toHaveBeenCalledTimes(1);
		} finally {
			setRateLimitHandler(null);
			vi.useRealTimers();
		}
	});

	it('retries an idempotent GET after a 429, then returns the retry payload', async () => {
		const fetchMock = mockFetchSequence([
			{ status: 429, body: { error: { code: 'rate_limited' } }, retryAfter: '0' },
			{ status: 200, body: [{ id: 'w1' }] },
		]);

		const result = await api.workspaces.list();
		expect(result).toEqual([{ id: 'w1' }]);
		// One original call + one retry.
		expect(fetchMock).toHaveBeenCalledTimes(2);
	});

	it('surfaces a distinct rate_limited error when every GET retry also 429s', async () => {
		const fetchMock = mockFetchSequence([
			{ status: 429, body: { error: { code: 'rate_limited' } }, retryAfter: '0' },
		]);

		const err = await api.workspaces.list().catch((e) => e);
		expect(isRateLimitError(err)).toBe(true);
		expect(err).toBeInstanceOf(PadApiError);
		expect((err as PadApiError).code).toBe('rate_limited');
		// Original + MAX_RATE_LIMIT_RETRIES retries — never more (BUG-3192).
		expect(fetchMock).toHaveBeenCalledTimes(1 + MAX_RATE_LIMIT_RETRIES);
	});

	it('recovers on the LAST allowed retry (BUG-3192: one retry left tabs unloaded)', async () => {
		const fetchMock = mockFetchSequence([
			...Array.from({ length: MAX_RATE_LIMIT_RETRIES }, () => ({
				status: 429, body: { error: { code: 'rate_limited' } }, retryAfter: '0',
			})),
			{ status: 200, body: [{ id: 'w1' }] },
		]);
		expect(await api.workspaces.list()).toEqual([{ id: 'w1' }]);
		expect(fetchMock).toHaveBeenCalledTimes(1 + MAX_RATE_LIMIT_RETRIES);
	});

	it('does NOT retry a non-idempotent POST on 429 (avoids duplicate writes)', async () => {
		const fetchMock = mockFetchSequence([
			{ status: 429, body: { error: { code: 'rate_limited' } }, retryAfter: '0' },
			{ status: 200, body: { id: 'w2' } },
		]);

		const err = await api.workspaces
			.create({ name: 'X' } as unknown as Parameters<typeof api.workspaces.create>[0])
			.catch((e) => e);
		expect(isRateLimitError(err)).toBe(true);
		// Exactly one call: the POST was never retried.
		expect(fetchMock).toHaveBeenCalledTimes(1);
	});

	it('carries the parsed Retry-After delay on the rate_limited error', async () => {
		mockFetchSequence([
			// Zero until the surfaced one, so the retries do not really sleep.
			...Array.from({ length: MAX_RATE_LIMIT_RETRIES }, () => ({
				status: 429, body: { error: { code: 'rate_limited' } }, retryAfter: '0',
			})),
			{ status: 429, body: { error: { code: 'rate_limited' } }, retryAfter: '2' },
		]);

		const err = (await api.workspaces.list().catch((e) => e)) as PadApiError;
		expect(err.code).toBe('rate_limited');
		expect(err.retryAfterMs).toBe(2000);
	});
});

describe('rate-limit UI seam / setRateLimitHandler (TASK-2080)', () => {
	beforeEach(() => {
		vi.unstubAllGlobals();
	});
	afterEach(() => {
		vi.unstubAllGlobals();
		setRateLimitHandler(null);
	});

	it('fires the registered handler once (with the Retry-After delay) when a 429 surfaces', async () => {
		const handler = vi.fn();
		setRateLimitHandler(handler);
		mockFetchSequence([
			// Zero until the surfaced one, so the retries do not really sleep.
			...Array.from({ length: MAX_RATE_LIMIT_RETRIES }, () => ({
				status: 429, body: { error: { code: 'rate_limited' } }, retryAfter: '0',
			})),
			{ status: 429, body: { error: { code: 'rate_limited' } }, retryAfter: '2' },
		]);

		const err = await api.workspaces.list().catch((e) => e);
		expect(isRateLimitError(err)).toBe(true);
		// The surfaced 429 is the single chokepoint — handler fires exactly once,
		// receiving the parsed Retry-After so the toast can name the wait.
		expect(handler).toHaveBeenCalledTimes(1);
		expect(handler).toHaveBeenCalledWith(2000);
	});

	it('does NOT fire the handler for a non-429 error', async () => {
		const handler = vi.fn();
		setRateLimitHandler(handler);
		mockFetchOnce(500, { error: { code: 'internal', message: 'boom' } });

		await expect(api.workspaces.list()).rejects.toBeTruthy();
		expect(handler).not.toHaveBeenCalled();
	});
});

// TASK-2120 — /server/capabilities is static for the binary's lifetime, so the
// client memoizes it at module scope. This locks in the two properties the
// Editor-remount hot path relies on: repeat callers share one fetch, and a
// failed fetch is NOT cached (a later call retries). NOTE: the cache is a
// module singleton, so these tests must be the file's only capabilities()
// callers and must run in order — the failure test runs first (cold cache),
// leaving it cold for the dedupe test that follows.
describe('server.capabilities() caching (TASK-2120)', () => {
	beforeEach(() => {
		vi.unstubAllGlobals();
	});
	afterEach(() => {
		vi.unstubAllGlobals();
	});

	it('does NOT cache a failed capabilities fetch — a later call retries', async () => {
		const failing = vi.fn(async () => ({
			status: 500,
			ok: false,
			json: async () => ({ error: { code: 'internal', message: 'boom' } }),
		}));
		vi.stubGlobal('fetch', failing);
		await expect(api.server.capabilities()).rejects.toBeTruthy();
		expect(failing).toHaveBeenCalledTimes(1);

		// The rejected promise was dropped from the cache, so a retry re-fetches.
		const ok = vi.fn(async () => ({
			status: 200,
			ok: true,
			json: async () => ({ image: { image_formats: ['png'], transcode: false, max_pixels: 1 } }),
		}));
		vi.stubGlobal('fetch', ok);
		await expect(api.server.capabilities()).resolves.toMatchObject({
			image: { image_formats: ['png'] },
		});
		expect(ok).toHaveBeenCalledTimes(1);
	});

	it('fetches /server/capabilities at most once across repeat callers', async () => {
		// The success above warmed the cache, so no further fetch should fire —
		// both callers resolve from the shared cached promise (same reference).
		const fetchMock = vi.fn(async () => ({
			status: 200,
			ok: true,
			json: async () => ({ image: { image_formats: ['jpeg'], transcode: true, max_pixels: 2 } }),
		}));
		vi.stubGlobal('fetch', fetchMock);
		const a = await api.server.capabilities();
		const b = await api.server.capabilities();
		expect(a).toBe(b);
		expect(fetchMock).not.toHaveBeenCalled();
		// Still the warmed 'png' value, proving the cache served it (not 'jpeg').
		expect(a.image.image_formats).toEqual(['png']);
	});
});

// ── database_busy 503 (TASK-4278) ───────────────────────────────────────────

const BUSY_READ = 'The server is busy. Please try again.';
const BUSY_WRITE = 'The server is busy; nothing was saved. Please try again.';
const busy = (message: string) => ({ error: { code: 'database_busy', message } });

describe('api client database_busy 503 (TASK-4278)', () => {
	beforeEach(() => {
		vi.unstubAllGlobals();
	});
	afterEach(() => {
		vi.unstubAllGlobals();
		setDatabaseBusyHandler(null);
	});

	it('retries an idempotent GET, then returns the retry payload', async () => {
		const fetchMock = mockFetchSequence([
			{ status: 503, body: busy(BUSY_READ), retryAfter: '0' },
			{ status: 200, body: [{ id: 'w1' }] },
		]);
		const handler = vi.fn();
		setDatabaseBusyHandler(handler);
		expect(await api.workspaces.list()).toEqual([{ id: 'w1' }]);
		expect(fetchMock).toHaveBeenCalledTimes(2);
		// A retry that recovered is not surfaced.
		expect(handler).not.toHaveBeenCalled();
	});

	it('shows the busy message once when every GET retry is also busy', async () => {
		const fetchMock = mockFetchSequence([{ status: 503, body: busy(BUSY_READ), retryAfter: '0' }]);
		const handler = vi.fn();
		setDatabaseBusyHandler(handler);
		const err = await api.workspaces.list().catch((e) => e);
		expect(isDatabaseBusyError(err)).toBe(true);
		expect((err as PadApiError).message).toBe(BUSY_READ);
		expect(fetchMock).toHaveBeenCalledTimes(1 + MAX_RATE_LIMIT_RETRIES);
		expect(handler).toHaveBeenCalledTimes(1);
		expect(handler.mock.calls[0][0]).toMatchObject({ message: BUSY_READ, isWrite: false });
	});

	it('shows the "nothing was saved" message once for a POST and never retries it', async () => {
		const fetchMock = mockFetchSequence([
			{ status: 503, body: busy(BUSY_WRITE), retryAfter: '2' },
			{ status: 200, body: { id: 'w2' } },
		]);
		const handler = vi.fn();
		setDatabaseBusyHandler(handler);
		const err = (await api.workspaces
			.create({ name: 'X' } as unknown as Parameters<typeof api.workspaces.create>[0])
			.catch((e) => e)) as PadApiError;
		expect(isDatabaseBusyError(err)).toBe(true);
		expect(err.message).toBe(BUSY_WRITE);
		expect(err.retryAfterMs).toBe(2000);
		expect(fetchMock).toHaveBeenCalledTimes(1);
		expect(handler).toHaveBeenCalledTimes(1);
		expect(handler.mock.calls[0][0]).toMatchObject({ isWrite: true, retryAfterMs: 2000 });
	});

	it('a 503 without the database_busy code is the generic error, not ours', async () => {
		mockFetchSequence([{ status: 503, body: { error: { code: 'unavailable', message: 'down' } } }]);
		const handler = vi.fn();
		setDatabaseBusyHandler(handler);
		const err = await api.workspaces.list().catch((e) => e);
		expect(isDatabaseBusyError(err)).toBe(false);
		expect(handler).not.toHaveBeenCalled();
	});

	it('never shows SQL or an SQLSTATE, even if a body carried it', async () => {
		mockFetchSequence([
			{
				status: 503,
				body: busy('pq: canceling statement due to statement timeout (SQLSTATE 57014): UPDATE items SET fields = $1 WHERE id = $2'),
				retryAfter: '0',
			},
		]);
		const err = (await api.workspaces
			.create({ name: 'X' } as unknown as Parameters<typeof api.workspaces.create>[0])
			.catch((e) => e)) as PadApiError;
		expect(err.message).toBe(BUSY_WRITE);
		expect(err.message).not.toMatch(/sqlstate|update items|pq:/i);
	});

	it('databaseBusyMessage keeps a custom server sentence and falls back on empty input', () => {
		expect(databaseBusyMessage('Custom busy wording.', true)).toBe('Custom busy wording.');
		expect(databaseBusyMessage('', false)).toBe(BUSY_READ);
		expect(databaseBusyMessage(undefined, true)).toBe(BUSY_WRITE);
	});
});

describe('getMyAgenda include query', () => {
	afterEach(() => vi.unstubAllGlobals());

	it.each([
		{ include: undefined, expected: null },
		{ include: ['completed'], expected: 'completed' },
		{ include: ['created', 'completed'], expected: 'created,completed' },
		{ include: [], expected: '' },
	])('serializes include=$expected', async ({ include, expected }) => {
		mockFetchOnce(200, {});
		await api.getMyAgenda('2031-03-10T00:00:00Z', '2031-03-11T00:00:00Z', 'UTC', { kind: 'group', id: 'mine' }, include);
		const query = new URL(vi.mocked(fetch).mock.calls[0][0] as string, 'https://example.test').searchParams;
		expect(query.get('from')).toBe('2031-03-10T00:00:00Z');
		expect(query.get('to')).toBe('2031-03-11T00:00:00Z');
		expect(query.get('tz')).toBe('UTC');
		expect(query.get('group')).toBe('mine');
		expect(query.get('include')).toBe(expected);
	});
});


describe('getMyCompleted', () => {
	afterEach(() => vi.unstubAllGlobals());
	it.each([
		{ limit: undefined, query: { from: 'from', to: 'to', tz: 'UTC' } },
		{ limit: 0, query: { from: 'from', to: 'to', tz: 'UTC', limit: '0' } },
		{ limit: 500, query: { from: 'from', to: 'to', tz: 'UTC', limit: '500' } },
	])('sends limit=$limit', async ({ limit, query }) => {
		mockFetchOnce(200, { complete: true, total: 0, entries: [] });
		expect(await api.getMyCompleted('from', 'to', 'UTC', limit)).toEqual({ complete: true, total: 0, entries: [] });
		const url = new URL(vi.mocked(fetch).mock.calls[0][0] as string, 'https://example.test');
		expect(url.pathname).toBe('/api/v1/me/completed');
		expect(Object.fromEntries(url.searchParams)).toEqual(query);
	});
});

describe('getMyAgenda workspace selection wire shape', () => {
 afterEach(() => vi.unstubAllGlobals());
 it.each([
  { selection: undefined, suffix: '' },
  { selection: { kind: 'group' as const, id: 'mine' }, suffix: '&group=mine' },
  { selection: { kind: 'workspace' as const, id: '00000000-0000-4000-8000-000000000001' }, suffix: '&workspace=00000000-0000-4000-8000-000000000001' },
 ])('serializes exactly one selector: $suffix', async ({ selection, suffix }) => {
  mockFetchOnce(200, {});
  await api.getMyAgenda('from', 'to', 'UTC', selection, []);
  expect(vi.mocked(fetch).mock.calls[0][0]).toBe('/api/v1/me/agenda?from=from&to=to&tz=UTC' + suffix + '&include=');
 });
});


describe('agenda counts query (TASK-4587)', () => {
 afterEach(() => vi.unstubAllGlobals());
 it.each([undefined, 'include', 'omit'] as const)('list counts=%s', async counts => {
  mockFetchOnce(200, {});
  await api.getMyAgenda('from', 'to', undefined, undefined, undefined, counts);
  const query = new URL(vi.mocked(fetch).mock.calls[0][0] as string, 'https://example.test').searchParams;
  expect(query.get('counts')).toBe(counts ?? null);
 });
 it.each([{ kind: 'workspace' as const, id: 'ws-id' }, { kind: 'group' as const, id: 'mine' }])('reads only counts with $kind selection', async selection => {
  mockFetchOnce(200, { from: 'from', to: 'to', tz: 'UTC', counts: [] });
  expect(await api.getMyAgendaCounts('from', 'to', 'UTC', selection)).toEqual({ from: 'from', to: 'to', tz: 'UTC', counts: [] });
  const query = new URL(vi.mocked(fetch).mock.calls[0][0] as string, 'https://example.test').searchParams;
  expect(Object.fromEntries(query)).toEqual({ from: 'from', to: 'to', tz: 'UTC', [selection.kind]: selection.id, counts: 'only' });
 });
});


describe('attachments.rename', () => {
	afterEach(() => vi.unstubAllGlobals());
	it('PATCHes the new name and returns the row the server answers with', async () => {
		mockFetchOnce(200, { id: 'att-1', filename: '_nul.pdf' });
		expect(await api.attachments.rename('ws', 'att-1', 'nul.pdf')).toMatchObject({ filename: '_nul.pdf' });
		const [url, init] = vi.mocked(fetch).mock.calls[0];
		expect(url).toBe('/api/v1/workspaces/ws/attachments/att-1');
		expect(init).toMatchObject({ method: 'PATCH', body: JSON.stringify({ filename: 'nul.pdf' }) });
	});
});

describe('attachments.listDeleted', () => {
	afterEach(() => vi.unstubAllGlobals());
	it('builds the deleted URL with all filters and pagination', async () => {
		const body = { attachments: [], total: 0, limit: 25, offset: 50, restore_window_seconds: 3600 };
		mockFetchOnce(200, body);
		expect(await api.attachments.listDeleted('ws', { category: 'image', item: 'attached', item_id: 'item & 1', collection: 'coll', sort: 'deleted_at_desc', limit: 25, offset: 50 })).toEqual({ available: true, ...body });
		const url = new URL(vi.mocked(fetch).mock.calls[0][0] as string, 'http://localhost');
		expect(url.pathname).toBe('/api/v1/workspaces/ws/deleted-attachments');
		expect(Object.fromEntries(url.searchParams)).toEqual({ category: 'image', item: 'attached', item_id: 'item & 1', collection: 'coll', sort: 'deleted_at_desc', limit: '25', offset: '50' });
	});
	it('recognizes only the plain-text unknown-route 404 as unavailable', async () => {
		vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ status: 404, ok: false, json: async () => { throw new SyntaxError('plain text'); } }));
		expect(await api.attachments.listDeleted('ws')).toEqual({ available: false });
	});
	it.each([404, 403])('rethrows a JSON %i PadApiError', async (status) => {
		mockFetchOnce(status, { error: { code: status === 404 ? 'not_found' : 'forbidden', message: 'API error: 404' } });
		await expect(api.attachments.listDeleted('ws')).rejects.toBeInstanceOf(PadApiError);
	});
	it('rethrows network errors', async () => {
		const error = new TypeError('Failed to fetch');
		vi.stubGlobal('fetch', vi.fn().mockRejectedValue(error));
		await expect(api.attachments.listDeleted('ws')).rejects.toMatchObject({ code: 'network_unreachable' });
	});
});


describe('items.verifications (TASK-5074)', () => {
	afterEach(() => vi.unstubAllGlobals());
	it('GETs the latest verdicts (no ?all) and returns the body as sent', async () => {
		const body = {
			ref: 'TASK-1',
			criteria: ['AC-1', 'AC-2'],
			verifications: [
				{
					id: 'v1', item_id: 'i1', criterion: 'AC-1', criterion_hash: 'h', spec_seq: 4, verdict: 'pass',
					run_id: 'r1', created_at: '2026-12-01T00:00:00Z', state: 'current',
					possibly_stale: { via: 'TASK-2', merged_sha: 'abc' },
				},
			],
		};
		mockFetchOnce(200, body);
		expect(await api.items.verifications('ws', 'item-id')).toEqual(body);
		const [url, init] = vi.mocked(fetch).mock.calls[0] as [string, RequestInit | undefined];
		expect(url).toBe('/api/v1/workspaces/ws/items/item-id/verifications');
		expect((init?.method ?? 'GET').toUpperCase()).toBe('GET');
	});
});

// TASK-5111: the search filter `nonTerminal` is sent as non_terminal=true.
describe('api.search non_terminal', () => {
	beforeEach(() => vi.unstubAllGlobals());
	afterEach(() => vi.unstubAllGlobals());

	async function searchedParams(filters?: Parameters<typeof api.search>[1]): Promise<URLSearchParams> {
		mockFetchOnce(200, { results: [], total: 0, limit: 50, offset: 0 });
		await api.search('kestrel', filters);
		const [url] = vi.mocked(fetch).mock.calls[0] as [string, RequestInit | undefined];
		return new URL(url, 'http://x').searchParams;
	}

	it('sends non_terminal=true when asked', async () => {
		const p = await searchedParams({ nonTerminal: true, status: 'todo' });
		expect(p.get('non_terminal')).toBe('true');
		expect(p.get('status')).toBe('todo');
	});

	it('sends no non_terminal otherwise', async () => {
		expect((await searchedParams()).has('non_terminal')).toBe(false);
		expect((await searchedParams({ nonTerminal: false })).has('non_terminal')).toBe(false);
	});
});
