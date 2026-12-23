// Connectivity recovery (TASK-2201, BUG-3554).
//
// The browser's `online` event signals recovery immediately. A live stream
// returning from reconnecting or disconnected to connected or polling signals
// recovery after a random delay to spread reloads across clients. A first
// connect doesn't count unless the stream was already reconnecting. An `online`
// event cancels a pending stream signal, and triggers within DEDUPE_MS count
// as one recovery.
//
// Requests can still fail after either signal. A listener that resolves false
// gets up to three follow-ups with independent jitter. Each delay starts when
// the previous attempt settles. A new recovery replaces the whole series.
import { sseService, type SSEStatus } from './sse.svelte';

export const DEDUPE_MS = 2000;
export const JITTER_MS = 5000;
export const RETRY_DELAYS_MS = [1000, 3000, 9000] as const;

let random: () => number = Math.random;
let pendingStream: ReturnType<typeof setTimeout> | undefined;

type Listener = () => void | Promise<boolean>;
type Series = { timer?: ReturnType<typeof setTimeout> };

const listeners = new Map<Listener, Series>();
let lastFired = -Infinity;
let started = false;

function isUp(s: SSEStatus): boolean {
	return s === 'connected' || s === 'polling';
}

async function attempt(listener: Listener, series: Series, retry: number): Promise<void> {
	try {
		if ((await listener()) !== false) return;
	} catch {
		// A thrown error or rejection ends only this listener's series.
		return;
	}
	// A new signal or unsubscribe may have superseded this attempt.
	if (listeners.get(listener) !== series || retry >= RETRY_DELAYS_MS.length) return;
	const delay = RETRY_DELAYS_MS[retry];
	series.timer = setTimeout(() => {
		if (navigator.onLine === false) {
			// The next `online` is a new recovery, however soon it comes.
			lastFired = -Infinity;
			return;
		}
		void attempt(listener, series, retry + 1);
	}, delay + random() * delay / 2);
}

/** Start a fresh series for each subscriber. Exported for tests. */
export function signalRecovered(now: number = Date.now()): void {
	if (now - lastFired < DEDUPE_MS) return;
	lastFired = now;
	for (const listener of [...listeners.keys()]) {
		const previous = listeners.get(listener);
		if (!previous) continue;
		clearTimeout(previous.timer);
		const series: Series = {};
		listeners.set(listener, series);
		void attempt(listener, series, 0);
	}
}

/** A stream recovery: announced after a random delay (herd control). */
function streamRecovered(): void {
	if (Date.now() - lastFired < DEDUPE_MS) return; // `online` already announced it
	if (pendingStream !== undefined) return;
	pendingStream = setTimeout(() => {
		pendingStream = undefined;
		signalRecovered();
	}, Math.floor(random() * JITTER_MS));
}

function start(): void {
	if (started || typeof window === 'undefined') return;
	started = true;
	window.addEventListener('online', () => {
		clearTimeout(pendingStream);
		pendingStream = undefined;
		signalRecovered();
	});
	// The stream starts `disconnected` before its first connect, so that state
	// counts as down only after the stream has been up once; otherwise every
	// page load would announce a recovery (and spend the dedupe window the
	// real one may need). `reconnecting` is only ever set after a failure, so
	// it counts at once: the outage may predate the first listener.
	let seenUp = false;
	let wasDown = false;
	$effect.root(() => {
		$effect(() => {
			const s = sseService.status as SSEStatus;
			if (isUp(s)) {
				if (wasDown) streamRecovered();
				seenUp = true;
				wasDown = false;
			} else if (s === 'reconnecting' || (s === 'disconnected' && seenUp)) {
				wasDown = true;
			}
		});
	});
}

/**
 * Call `listener` whenever the connection recovers. Resolve false to retry.
 * Call from a component's setup or an `$effect`, and unsubscribe on teardown.
 */
export function onConnectivityRecovered(listener: Listener): () => void {
	start();
	if (!listeners.has(listener)) listeners.set(listener, {});
	return () => {
		clearTimeout(listeners.get(listener)?.timer);
		listeners.delete(listener);
	};
}

/** The state of a page that shows a load error. */
export interface RecoverableLoad {
	/** What the page shows, such as its workspace. Empty: nothing to load. */
	key: () => string;
	/** A load is in flight. */
	loading: () => boolean;
	/** The page shows an error that a retry could fix. */
	failed: () => boolean;
	load: () => Promise<unknown>;
}

/**
 * Reload a failed page when the connection recovers, and follow up while it
 * still fails. A healthy page is left alone. Returns the unsubscribe.
 */
export function reloadFailedOnRecovery({ key, loading, failed, load }: RecoverableLoad): () => void {
	return onConnectivityRecovered(() => {
		const shown = key();
		if (!shown) return;
		// Sent before the server came back, so it may still fail: ask again.
		if (loading()) return Promise.resolve(false);
		if (!failed()) return;
		return load().then(() => key() !== shown || !failed());
	});
}

/** Test-only. */
export function __resetConnectivityForTests(rng: () => number = Math.random): void {
	for (const series of listeners.values()) clearTimeout(series.timer);
	listeners.clear();
	lastFired = -Infinity;
	clearTimeout(pendingStream);
	pendingStream = undefined;
	random = rng;
}
