// In-app notice of privacy policy and terms changes.
//
// No `$effect` lives here: state is updated only from explicit method calls,
// listeners, the hourly visibility-gated timer, and BroadcastChannel messages.
// Loaders wrap reads in `untrack` so callers invoking `start()` or `load()`
// from an effect cannot create a reactive feedback loop.
import { untrack } from 'svelte';
import { api, PadApiError } from '#lib/api/client.ts';
import { authStore } from '#lib/stores/auth.svelte.ts';
import { visibility } from '#lib/services/visibility.svelte.ts';
import type { LegalNotice } from '#lib/types/index.ts';

const CHANNEL_PREFIX = 'pad-legal-notice:';
const POLL_INTERVAL_MS = 60 * 60 * 1000;

interface BroadcastPayload {
	version?: unknown;
}

function isNoticeSupersededError(err: unknown): boolean {
	if (err instanceof PadApiError && err.code === 'notice_superseded') {
		return true;
	}
	return (
		typeof err === 'object' &&
		err !== null &&
		(err as { code?: unknown }).code === 'notice_superseded'
	);
}

export function createLegalNoticeStore() {
	let notice = $state<LegalNotice | null>(null);
	let pending = $state<LegalNotice | null>(null);

	// Plain `let` trackers (never `$state`) so lifecycle bookkeeping cannot
	// trigger reactive re-runs.
	let started = false;
	// generation cancels in-flight loads; epoch moves only on identity change
	// or stop, so a background load never cancels a dismissal in flight.
	let generation = 0;
	let epoch = 0;
	// The version this page dismissed: a load answering with it, possibly read
	// before the dismissal was recorded, never shows it again.
	let dismissedVersion = '';
	let channel: BroadcastChannel | null = null;
	let channelUserId = '';
	let pollTimer: ReturnType<typeof setInterval> | null = null;
	let unsubIdentity: (() => void) | null = null;
	let unsubResume: (() => void) | null = null;

	function closeChannel() {
		const c = channel;
		channel = null;
		channelUserId = '';
		if (c) {
			try {
				c.close();
			} catch {
				// Ignore errors on an already closed channel.
			}
		}
	}

	// Every way a version stops being shown goes through here: this page or
	// another tab dismissed it. Remember it, cancel loads already in flight,
	// and clear it wherever it sits.
	function suppress(version: string) {
		dismissedVersion = version;
		generation++;
		if (untrack(() => notice?.version === version)) notice = null;
		if (untrack(() => pending?.version === version)) pending = null;
	}

	function handleBroadcastMessage(data: BroadcastPayload) {
		const version = typeof data?.version === 'string' ? data.version : '';
		if (!version) return;
		suppress(version);
	}

	function openChannel(userId: string) {
		if (!userId || typeof BroadcastChannel === 'undefined') {
			closeChannel();
			return;
		}
		if (channel && channelUserId === userId) return;
		closeChannel();
		const c = new BroadcastChannel(`${CHANNEL_PREFIX}${userId}`);
		channel = c;
		channelUserId = userId;
		c.onmessage = (ev: MessageEvent) => {
			handleBroadcastMessage(ev.data as BroadcastPayload);
		};
	}

	function broadcastDismissed(userId: string, version: string) {
		if (!userId || !version || typeof BroadcastChannel === 'undefined') return;
		if (channel && channelUserId === userId) {
			try {
				channel.postMessage({ version });
			} catch {
				// Channel already closed.
			}
			return;
		}
		// Fallback when dismiss() is called without start(): post on a short-lived channel.
		try {
			const temp = new BroadcastChannel(`${CHANNEL_PREFIX}${userId}`);
			temp.postMessage({ version });
			temp.close();
		} catch {
			// BroadcastChannel unavailable or blocked.
		}
	}

	async function load(opts: { immediate: boolean }): Promise<void> {
		const userId = untrack(() => authStore.userId);
		if (!userId) {
			generation++;
			notice = null;
			pending = null;
			return;
		}
		const sameIdentity = authStore.identityFence();
		const gen = ++generation;
		try {
			const res = await api.legalNotice.get(userId);
			if (!sameIdentity() || gen !== generation) return;
			const next = res?.notice ?? null;
			if (!next) {
				notice = null;
				pending = null;
				return;
			}
			if (next.version === dismissedVersion) {
				suppress(next.version);
				return;
			}
			if (opts.immediate) {
				notice = next;
				pending = null;
			} else if (untrack(() => notice?.version === next.version)) {
				// Already on screen: nothing waits behind it.
				pending = null;
			} else {
				pending = next;
			}
		} catch {
			// Background load failures stay quiet.
		}
	}

	function onNavigate(): void {
		const next = untrack(() => pending);
		if (next) {
			notice = next;
			pending = null;
		}
	}

	async function dismiss(): Promise<void> {
		const current = untrack(() => notice);
		if (!current) return;
		const userId = untrack(() => authStore.userId);
		const sameIdentity = authStore.identityFence();
		const ep = epoch;
		// Hide at once, so the dialog answers the click; a second click has no
		// notice left to dismiss, so it sends nothing.
		suppress(current.version);
		try {
			await api.legalNotice.markSeen(current.version, userId);
			if (!sameIdentity() || ep !== epoch) return;
			broadcastDismissed(userId, current.version);
		} catch (err) {
			if (!sameIdentity() || ep !== epoch) return;
			if (isNoticeSupersededError(err)) {
				await load({ immediate: true });
			}
			// A network or transient error leaves it hidden for this page load
			// only: nothing was recorded, and other tabs are not told.
		}
	}

	function start(): void {
		if (started) return;
		started = true;
		visibility.init();

		unsubIdentity = authStore.onIdentityChange(() => {
			generation++;
			epoch++;
			dismissedVersion = '';
			notice = null;
			pending = null;
			const nextUserId = untrack(() => authStore.userId);
			if (nextUserId) {
				openChannel(nextUserId);
				void load({ immediate: true });
			} else {
				closeChannel();
			}
		});

		unsubResume = visibility.onTabResume(() => {
			if (!untrack(() => authStore.userId)) return;
			void load({ immediate: false });
		});

		pollTimer = setInterval(() => {
			if (typeof document !== 'undefined' && document.hidden) return;
			if (!untrack(() => authStore.userId)) return;
			void load({ immediate: false });
		}, POLL_INTERVAL_MS);

		const userId = untrack(() => authStore.userId);
		if (userId) {
			openChannel(userId);
			void load({ immediate: true });
		}
	}

	function stop(): void {
		if (!started) {
			closeChannel();
			return;
		}
		started = false;
		generation++;
		epoch++;
		// Nothing outlives a stop: a later start (perhaps as another account)
		// loads fresh, and a page-load suppression ends with the page.
		notice = null;
		pending = null;
		dismissedVersion = '';
		if (pollTimer !== null) {
			clearInterval(pollTimer);
			pollTimer = null;
		}
		if (unsubIdentity) {
			unsubIdentity();
			unsubIdentity = null;
		}
		if (unsubResume) {
			unsubResume();
			unsubResume = null;
		}
		closeChannel();
	}

	return {
		get notice() {
			return notice;
		},
		get pending() {
			return pending;
		},
		load,
		onNavigate,
		dismiss,
		start,
		stop,
	};
}

export const legalNoticeStore = createLegalNoticeStore();
