// TASK-2201: the one "connection recovered" signal.
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { flushSync } from 'svelte';

const sse = vi.hoisted(() => ({ box: null as null | { status: string } }));
vi.mock('./sse.svelte', async () => {
	const { createStatusBox } = await import('../../test/sseStatusBox.svelte');
	sse.box = createStatusBox();
	return { sseService: sse.box };
});

import {
	onConnectivityRecovered, reloadFailedOnRecovery, signalRecovered, __resetConnectivityForTests,
	DEDUPE_MS, JITTER_MS, RETRY_DELAYS_MS,
} from './connectivity.svelte';

function setStatus(s: string) {
	sse.box!.status = s;
	flushSync();
}

beforeEach(() => {
	__resetConnectivityForTests();
	vi.useRealTimers();
});

describe('onConnectivityRecovered', () => {
	it('the first connect after load is not a recovery; a drop and reconnect is', () => {
		vi.useFakeTimers();
		vi.setSystemTime(5_000_000);
		const heard = vi.fn();
		const off = onConnectivityRecovered(heard);
		// The stream starts `disconnected`: that is not an outage.
		setStatus('disconnected');
		setStatus('connected');
		vi.advanceTimersByTime(JITTER_MS);
		expect(heard).not.toHaveBeenCalled();
		setStatus('reconnecting');
		setStatus('connected');
		vi.advanceTimersByTime(JITTER_MS);
		expect(heard).toHaveBeenCalledTimes(1);
		off();
	});

	it('a reconnect into polling (no stream slot) counts as recovered', () => {
		vi.useFakeTimers();
		vi.setSystemTime(10_000_000);
		const heard = vi.fn();
		const off = onConnectivityRecovered(heard);
		setStatus('connected');
		setStatus('disconnected');
		setStatus('polling');
		vi.advanceTimersByTime(JITTER_MS);
		expect(heard).toHaveBeenCalledTimes(1);
		off();
	});

	it('a STREAM recovery waits a random 0..JITTER_MS (herd control); the draw sets the delay', () => {
		vi.useFakeTimers();
		vi.setSystemTime(30_000_000);
		__resetConnectivityForTests(() => 0.6); // 0.6 * 5000 = 3000 ms
		const heard = vi.fn();
		const off = onConnectivityRecovered(heard);
		setStatus('connected');
		setStatus('reconnecting');
		setStatus('connected');
		vi.advanceTimersByTime(2999);
		expect(heard).not.toHaveBeenCalled();
		vi.advanceTimersByTime(1);
		expect(heard).toHaveBeenCalledTimes(1);
		off();
	});

	it('an `online` during the jitter wait is the same recovery: immediate, and the stream signal is cancelled', () => {
		vi.useFakeTimers();
		vi.setSystemTime(40_000_000);
		__resetConnectivityForTests(() => 0.99);
		const heard = vi.fn();
		const off = onConnectivityRecovered(heard);
		setStatus('connected');
		setStatus('reconnecting');
		setStatus('connected');
		window.dispatchEvent(new Event('online'));
		expect(heard).toHaveBeenCalledTimes(1);
		vi.advanceTimersByTime(JITTER_MS * 2);
		expect(heard).toHaveBeenCalledTimes(1);
		off();
	});

	it('the window coming online is a recovery', () => {
		const heard = vi.fn();
		const off = onConnectivityRecovered(heard);
		vi.useFakeTimers();
		vi.setSystemTime(20_000_000);
		window.dispatchEvent(new Event('online'));
		expect(heard).toHaveBeenCalledTimes(1);
		off();
	});

	it('two triggers of one recovery notify once; a later recovery notifies again', () => {
		const heard = vi.fn();
		const off = onConnectivityRecovered(heard);
		signalRecovered(1_000);
		signalRecovered(1_000 + DEDUPE_MS - 1);
		expect(heard).toHaveBeenCalledTimes(1);
		signalRecovered(1_000 + DEDUPE_MS + 1);
		expect(heard).toHaveBeenCalledTimes(2);
		off();
	});

	it('an unsubscribed listener hears nothing, and one throwing listener does not stop the rest', () => {
		const gone = vi.fn();
		const thrower = vi.fn(() => {
			throw new Error('boom');
		});
		const kept = vi.fn();
		onConnectivityRecovered(gone)();
		const a = onConnectivityRecovered(thrower);
		const b = onConnectivityRecovered(kept);
		signalRecovered(50_000_000);
		expect(gone).not.toHaveBeenCalled();
		expect(kept).toHaveBeenCalledTimes(1);
		a();
		b();
	});
});

// What the module saw before its first listener is module state, so each case
// loads a fresh copy.
describe('an outage already in progress at the first subscription', () => {
	async function firstListener(status: string) {
		vi.resetModules();
		// The reset gives the module a fresh svelte runtime too: the status box
		// must live on that one, and so must the flush.
		vi.doMock('./sse.svelte', async () => {
			const { createStatusBox } = await import('../../test/sseStatusBox.svelte');
			sse.box = createStatusBox();
			return { sseService: sse.box };
		});
		const { flushSync: flush } = await import('svelte');
		const fresh = await import('./connectivity.svelte');
		const set = (s: string) => {
			sse.box!.status = s;
			flush();
		};
		set(status);
		vi.useFakeTimers();
		const heard = vi.fn();
		const off = fresh.onConnectivityRecovered(heard);
		flush();
		return { heard, off, set };
	}

	it('reconnecting -> connected announces once, with no earlier up state', async () => {
		const { heard, off, set } = await firstListener('reconnecting');
		set('connected');
		vi.advanceTimersByTime(JITTER_MS);
		expect(heard).toHaveBeenCalledTimes(1);
		off();
	});

	it('disconnected -> connected announces nothing', async () => {
		const { heard, off, set } = await firstListener('disconnected');
		set('connected');
		vi.advanceTimersByTime(JITTER_MS);
		expect(heard).not.toHaveBeenCalled();
		off();
	});
});

describe('recovery follow-ups (BUG-3554)', () => {
	beforeEach(() => {
		vi.useFakeTimers();
		__resetConnectivityForTests(() => 0);
	});

	afterEach(() => {
		__resetConnectivityForTests();
		vi.useRealTimers();
		vi.restoreAllMocks();
	});

	it('retries false after 1, 3, and 9 seconds, then stops', async () => {
		const retry = vi.fn(async () => false);
		onConnectivityRecovered(retry);
		signalRecovered();
		for (const [i, delay] of [1000, 3000, 9000].entries()) {
			await vi.advanceTimersByTimeAsync(delay - 1);
			expect(retry).toHaveBeenCalledTimes(i + 1);
			await vi.advanceTimersByTimeAsync(1);
			expect(retry).toHaveBeenCalledTimes(i + 2);
		}
		expect(vi.getTimerCount()).toBe(0);
		expect(RETRY_DELAYS_MS).toEqual([1000, 3000, 9000]);
	});

	it('stops when a follow-up resolves true', async () => {
		const retry = vi.fn(async () => true).mockResolvedValueOnce(false);
		onConnectivityRecovered(retry);
		signalRecovered();
		await vi.advanceTimersByTimeAsync(30_000);
		expect(retry).toHaveBeenCalledTimes(2);
	});

	it('calls a listener returning undefined only once while another retries', async () => {
		const heard = vi.fn();
		onConnectivityRecovered(heard);
		onConnectivityRecovered(async () => false);
		signalRecovered();
		await vi.advanceTimersByTimeAsync(30_000);
		expect(heard).toHaveBeenCalledTimes(1);
	});

	it('handles a rejected follow-up and ends the series', async () => {
		const retry = vi.fn<() => Promise<boolean>>()
			.mockResolvedValueOnce(false)
			.mockRejectedValue(new Error('reload failed'));
		onConnectivityRecovered(retry);
		signalRecovered();
		await vi.advanceTimersByTimeAsync(30_000);
		expect(retry).toHaveBeenCalledTimes(2);
	});

	it('draws fresh jitter from zero to half of each delay', async () => {
		__resetConnectivityForTests(vi.fn().mockReturnValueOnce(0).mockReturnValueOnce(0.5).mockReturnValueOnce(1));
		const start = Date.now();
		const times: number[] = [];
		onConnectivityRecovered(async () => {
			times.push(Date.now() - start);
			return false;
		});
		signalRecovered();
		await vi.advanceTimersByTimeAsync(30_000);
		expect(times).toEqual([0, 1000, 4750, 18_250]);
	});

	it('restarts at the first delay, canceling old timers and ignoring superseded results', async () => {
		const pending = Promise.withResolvers<boolean>();
		const retry = vi.fn(async () => true)
			.mockResolvedValueOnce(false)
			.mockResolvedValueOnce(false)
			.mockResolvedValueOnce(false)
			.mockReturnValueOnce(pending.promise);
		onConnectivityRecovered(retry);
		signalRecovered();
		await vi.advanceTimersByTimeAsync(DEDUPE_MS);
		expect(retry).toHaveBeenCalledTimes(2);
		signalRecovered();
		await vi.advanceTimersByTimeAsync(1000);
		expect(retry).toHaveBeenCalledTimes(4);
		await vi.advanceTimersByTimeAsync(10_000);
		expect(retry).toHaveBeenCalledTimes(4);
		signalRecovered();
		pending.resolve(false);
		await vi.advanceTimersByTimeAsync(30_000);
		expect(retry).toHaveBeenCalledTimes(5);
	});

	it('unsubscribing cancels a timer and prevents a pending result from scheduling one', async () => {
		const pending = Promise.withResolvers<boolean>();
		const offTimer = onConnectivityRecovered(async () => false);
		const offPending = onConnectivityRecovered(() => pending.promise);
		signalRecovered();
		await vi.advanceTimersByTimeAsync(0);
		expect(vi.getTimerCount()).toBe(1);
		offTimer();
		offPending();
		pending.resolve(false);
		await vi.advanceTimersByTimeAsync(0);
		expect(vi.getTimerCount()).toBe(0);
	});

	it('ends the series if offline when a follow-up is due', async () => {
		const online = vi.spyOn(navigator, 'onLine', 'get').mockReturnValue(true);
		const retry = vi.fn(async () => false);
		onConnectivityRecovered(retry);
		signalRecovered();
		await vi.advanceTimersByTimeAsync(999);
		online.mockReturnValue(false);
		await vi.advanceTimersByTimeAsync(1);
		online.mockReturnValue(true);
		await vi.advanceTimersByTimeAsync(30_000);
		expect(retry).toHaveBeenCalledTimes(1);
	});

	it('an `online` right after a follow-up was skipped offline is a new recovery, not a duplicate', async () => {
		const online = vi.spyOn(navigator, 'onLine', 'get').mockReturnValue(false);
		const retry = vi.fn(async () => true).mockResolvedValueOnce(false);
		onConnectivityRecovered(retry);
		signalRecovered();
		await vi.advanceTimersByTimeAsync(1000);
		expect(retry).toHaveBeenCalledTimes(1);
		online.mockReturnValue(true);
		await vi.advanceTimersByTimeAsync(DEDUPE_MS - 1500);
		window.dispatchEvent(new Event('online'));
		await vi.advanceTimersByTimeAsync(0);
		expect(retry).toHaveBeenCalledTimes(2);
	});
});

describe('reloadFailedOnRecovery', () => {
	let shown = 'ws';
	let loading = false;
	let failed = true;
	const load = vi.fn<() => Promise<void>>();
	const subscribe = () => reloadFailedOnRecovery({
		key: () => shown, loading: () => loading, failed: () => failed, load,
	});

	beforeEach(() => {
		vi.useFakeTimers();
		__resetConnectivityForTests(() => 0);
		shown = 'ws';
		loading = false;
		failed = true;
		load.mockReset().mockImplementation(async () => { failed = false; });
	});

	afterEach(() => {
		__resetConnectivityForTests();
		vi.useRealTimers();
	});

	it('reloads a failed page once', async () => {
		subscribe();
		signalRecovered();
		await vi.advanceTimersByTimeAsync(30_000);
		expect(load).toHaveBeenCalledTimes(1);
	});

	it('does nothing for an empty key, even while loading', async () => {
		shown = '';
		loading = true;
		subscribe();
		signalRecovered();
		await vi.advanceTimersByTimeAsync(0);
		expect(vi.getTimerCount()).toBe(0);
		expect(load).not.toHaveBeenCalled();
	});

	it('does nothing when the page has not failed', async () => {
		failed = false;
		subscribe();
		signalRecovered();
		await vi.advanceTimersByTimeAsync(30_000);
		expect(load).not.toHaveBeenCalled();
	});

	it('waits for a load in flight, then reloads if it failed', async () => {
		loading = true;
		failed = false;
		subscribe();
		signalRecovered();
		await vi.advanceTimersByTimeAsync(0);
		expect(load).not.toHaveBeenCalled();
		loading = false;
		failed = true;
		await vi.advanceTimersByTimeAsync(RETRY_DELAYS_MS[0]);
		expect(load).toHaveBeenCalledTimes(1);
	});

	it('follows up while the page still fails, then stops', async () => {
		load.mockImplementation(async () => {});
		subscribe();
		signalRecovered();
		await vi.advanceTimersByTimeAsync(60_000);
		expect(load).toHaveBeenCalledTimes(1 + RETRY_DELAYS_MS.length);
	});

	it('does not follow up once the page shows something else', async () => {
		load.mockImplementation(async () => { shown = 'other'; });
		subscribe();
		signalRecovered();
		await vi.advanceTimersByTimeAsync(60_000);
		expect(load).toHaveBeenCalledTimes(1);
	});

	it('hears nothing after unsubscribing', async () => {
		subscribe()();
		signalRecovered();
		await vi.advanceTimersByTimeAsync(60_000);
		expect(load).not.toHaveBeenCalled();
	});
});
