import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { LegalNotice } from '#lib/types/index.ts';

const auth = vi.hoisted(() => {
	const listeners = new Set<(prev: string) => void>();
	let epoch = 0;
	const store = {
		userId: 'user-a',
		identityFence() {
			const at = epoch;
			return () => at === epoch;
		},
		onIdentityChange(fn: (prev: string) => void) {
			listeners.add(fn);
			return () => listeners.delete(fn);
		},
		change(next: string) {
			const prev = store.userId;
			store.userId = next;
			epoch++;
			for (const fn of listeners) fn(prev);
		},
		reset() {
			listeners.clear();
			epoch = 0;
			store.userId = 'user-a';
		},
	};
	return store;
});

vi.mock('#lib/stores/auth.svelte.ts', () => ({ authStore: auth }));

const vis = vi.hoisted(() => {
	const listeners = new Set<() => void>();
	return {
		init: vi.fn(),
		onTabResume(fn: () => void) {
			listeners.add(fn);
			return () => listeners.delete(fn);
		},
		triggerResume() {
			for (const fn of listeners) fn();
		},
		reset() {
			listeners.clear();
		},
	};
});

vi.mock('#lib/services/visibility.svelte.ts', () => ({ visibility: vis }));

const server = vi.hoisted(() => ({
	get: vi.fn(),
	markSeen: vi.fn(),
}));
const client = vi.hoisted(() => ({
	api: { legalNotice: server } as { legalNotice: typeof server },
}));

vi.mock('#lib/api/client.ts', () => ({
	api: client.api,
	PadApiError: class PadApiError extends Error {
		code: string;
		constructor(err: { code: string; message: string }) {
			super(err.message);
			this.code = err.code;
		}
	},
}));

// In-memory BroadcastChannel polyfill so we can verify cross-tab delivery.
class FakeBroadcastChannel {
	static channels = new Map<string, Set<FakeBroadcastChannel>>();
	readonly name: string;
	onmessage: ((ev: MessageEvent) => void) | null = null;
	closed = false;

	constructor(name: string) {
		this.name = name;
		let set = FakeBroadcastChannel.channels.get(name);
		if (!set) {
			set = new Set();
			FakeBroadcastChannel.channels.set(name, set);
		}
		set.add(this);
	}

	postMessage(data: unknown) {
		if (this.closed) return;
		const peers = FakeBroadcastChannel.channels.get(this.name);
		if (!peers) return;
		for (const peer of peers) {
			if (peer === this || peer.closed) continue;
			peer.onmessage?.({ data } as MessageEvent);
		}
	}

	close() {
		this.closed = true;
		FakeBroadcastChannel.channels.get(this.name)?.delete(this);
	}

	static reset() {
		FakeBroadcastChannel.channels.clear();
	}
}

function makeNotice(version = '2026-05'): LegalNotice {
	return {
		version,
		documents: ['privacy', 'terms'],
		summary: 'We updated our privacy policy and terms.',
		effective_date: '2026-05-01',
		privacy_url: 'https://getpad.dev/privacy',
		terms_url: 'https://getpad.dev/terms',
	};
}

function deferred<T>() {
	let resolve!: (value: T) => void;
	let reject!: (reason?: unknown) => void;
	const promise = new Promise<T>((res, rej) => {
		resolve = res;
		reject = rej;
	});
	return { promise, resolve, reject };
}

type Mod = typeof import('./legalNotice.svelte');

async function loadMod(): Promise<Mod> {
	vi.resetModules();
	return await import('./legalNotice.svelte');
}

const origBroadcastChannel = globalThis.BroadcastChannel;

beforeEach(() => {
	vi.useFakeTimers();
	auth.reset();
	vis.reset();
	FakeBroadcastChannel.reset();
	(globalThis as { BroadcastChannel?: unknown }).BroadcastChannel = FakeBroadcastChannel;
	server.get.mockReset().mockResolvedValue({ notice: null });
	server.markSeen.mockReset().mockResolvedValue({ notice: null });
});

afterEach(() => {
	vi.useRealTimers();
	vi.restoreAllMocks();
	(globalThis as { BroadcastChannel?: unknown }).BroadcastChannel = origBroadcastChannel;
});

describe('legalNoticeStore', () => {
	it('stop clears the shown notice and the page-load suppression', async () => {
		const mod = await loadMod();
		const s = mod.createLegalNoticeStore();
		const n = makeNotice('v1');
		server.get.mockResolvedValue({ notice: n });
		s.start();
		await vi.advanceTimersByTimeAsync(0);
		expect(s.notice).toEqual(n);

		// A network error hides it for this page load only.
		server.markSeen.mockRejectedValueOnce(new TypeError('network'));
		await s.dismiss();
		expect(s.notice).toBeNull();

		// Leaving for a page without notices stops the store and clears its state.
		s.stop();
		expect(s.notice).toBeNull();
		expect(s.pending).toBeNull();

		// Coming back: nothing was recorded, so the notice shows again.
		s.start();
		await vi.advanceTimersByTimeAsync(0);
		expect(s.notice).toEqual(n);

		// A shown notice does not survive a stop.
		s.stop();
		expect(s.notice).toBeNull();
	});

	it('dismiss hides at once, and a second click sends nothing', async () => {
		const mod = await loadMod();
		const s = mod.createLegalNoticeStore();
		const n = makeNotice('v1');
		server.get.mockResolvedValue({ notice: n });
		s.start();
		await vi.advanceTimersByTimeAsync(0);

		const post = deferred<{ notice: null }>();
		server.markSeen.mockClear();
		server.markSeen.mockReturnValueOnce(post.promise);
		const first = s.dismiss();
		expect(s.notice).toBeNull();
		await s.dismiss();
		expect(server.markSeen).toHaveBeenCalledTimes(1);
		post.resolve({ notice: null });
		await first;
		s.stop();
	});

	it('a broadcast received while this tab has a load in flight keeps the stale answer out', async () => {
		const mod = await loadMod();
		const tabA = mod.createLegalNoticeStore();
		const tabB = mod.createLegalNoticeStore();
		server.get.mockResolvedValue({ notice: null });
		tabA.start();
		tabB.start();
		await vi.advanceTimersByTimeAsync(0);

		// Tab B starts a resume load that will answer with v1 (read before the dismissal).
		const n = makeNotice('v1');
		const slow = deferred<{ notice: LegalNotice }>();
		server.get.mockReturnValueOnce(slow.promise);
		void tabB.load({ immediate: false });

		// Tab A dismisses v1 and broadcasts it.
		server.get.mockResolvedValueOnce({ notice: n });
		await tabA.load({ immediate: true });
		server.markSeen.mockResolvedValueOnce({ notice: null });
		await tabA.dismiss();

		slow.resolve({ notice: n });
		await vi.advanceTimersByTimeAsync(0);
		expect(tabB.pending).toBeNull();
		tabB.onNavigate();
		expect(tabB.notice).toBeNull();

		tabA.stop();
		tabB.stop();
	});

	it('a background load showing the notice on screen clears a different pending one', async () => {
		const mod = await loadMod();
		const s = mod.createLegalNoticeStore();
		const v1 = makeNotice('v1');
		const v2 = makeNotice('v2');
		server.get.mockResolvedValueOnce({ notice: v1 });
		await s.load({ immediate: true });
		server.get.mockResolvedValueOnce({ notice: v2 });
		await s.load({ immediate: false });
		expect(s.pending).toEqual(v2);

		// The operator puts v1 back: v2 must not open at the next navigation.
		server.get.mockResolvedValueOnce({ notice: v1 });
		await s.load({ immediate: false });
		expect(s.pending).toBeNull();
		s.onNavigate();
		expect(s.notice).toEqual(v1);
	});

	it('start turns on the tab-resume listener', async () => {
		const mod = await loadMod();
		const s = mod.createLegalNoticeStore();
		server.get.mockResolvedValue({ notice: null });
		vis.init.mockClear();
		s.start();
		expect(vis.init).toHaveBeenCalled();
		s.stop();
	});

	it('a background load during an in-flight dismiss neither cancels it nor brings the notice back', async () => {
		const mod = await loadMod();
		const tabA = mod.createLegalNoticeStore();
		const tabB = mod.createLegalNoticeStore();
		const n = makeNotice('v1');
		server.get.mockResolvedValue({ notice: n });
		tabA.start();
		tabB.start();
		await vi.advanceTimersByTimeAsync(0);
		expect(tabA.notice).toEqual(n);

		const post = deferred<{ notice: null }>();
		server.markSeen.mockReturnValueOnce(post.promise);
		const dismissing = tabA.dismiss();

		// A resume fetch starts while the POST is in flight and reads the old state.
		vis.triggerResume();
		await vi.advanceTimersByTimeAsync(0);

		post.resolve({ notice: null });
		await dismissing;
		await vi.advanceTimersByTimeAsync(0);

		expect(tabA.notice).toBeNull();
		expect(tabA.pending).toBeNull();
		expect(tabB.notice).toBeNull();
		tabA.onNavigate();
		expect(tabA.notice).toBeNull();

		tabA.stop();
		tabB.stop();
	});

	it('immediate load shows the notice', async () => {
		const mod = await loadMod();
		const s = mod.createLegalNoticeStore();
		const n = makeNotice('v1');
		server.get.mockResolvedValueOnce({ notice: n });

		await s.load({ immediate: true });

		expect(server.get).toHaveBeenCalledWith('user-a');
		expect(s.notice).toEqual(n);
		expect(s.pending).toBeNull();
	});

	it('resume and 60m poll set pending without showing, and onNavigate promotes it', async () => {
		const mod = await loadMod();
		const s = mod.createLegalNoticeStore();
		server.get.mockResolvedValueOnce({ notice: null });
		s.start();
		await vi.advanceTimersByTimeAsync(0);
		expect(s.notice).toBeNull();
		expect(s.pending).toBeNull();

		// Tab resume fetches deferred.
		const n1 = makeNotice('v1');
		server.get.mockResolvedValueOnce({ notice: n1 });
		vis.triggerResume();
		await vi.advanceTimersByTimeAsync(0);
		expect(s.notice).toBeNull();
		expect(s.pending).toEqual(n1);

		// Navigation promotes pending to shown.
		s.onNavigate();
		expect(s.notice).toEqual(n1);
		expect(s.pending).toBeNull();

		// Clear via null then verify 60-minute poll sets pending only.
		server.get.mockResolvedValueOnce({ notice: null });
		await s.load({ immediate: true });
		expect(s.notice).toBeNull();

		const n2 = makeNotice('v2');
		server.get.mockResolvedValueOnce({ notice: n2 });
		await vi.advanceTimersByTimeAsync(60 * 60 * 1000);
		expect(s.notice).toBeNull();
		expect(s.pending).toEqual(n2);

		s.onNavigate();
		expect(s.notice).toEqual(n2);
		expect(s.pending).toBeNull();

		// 60-minute poll does not fetch while document is hidden.
		const callsBeforeHidden = server.get.mock.calls.length;
		Object.defineProperty(document, 'hidden', { value: true, configurable: true });
		try {
			await vi.advanceTimersByTimeAsync(60 * 60 * 1000);
			expect(server.get.mock.calls.length).toBe(callsBeforeHidden);
		} finally {
			Object.defineProperty(document, 'hidden', { value: false, configurable: true });
		}
		s.stop();
	});

	it('dismiss posts version with expectedUser, hides on 200, and broadcasts to another instance', async () => {
		const mod = await loadMod();
		const tabA = mod.createLegalNoticeStore();
		const tabB = mod.createLegalNoticeStore();
		const n = makeNotice('v1');

		server.get.mockResolvedValue({ notice: n });
		tabA.start();
		tabB.start();
		await vi.advanceTimersByTimeAsync(0);
		expect(tabA.notice).toEqual(n);
		expect(tabB.notice).toEqual(n);

		await tabA.dismiss();

		expect(server.markSeen).toHaveBeenCalledWith('v1', 'user-a');
		expect(tabA.notice).toBeNull();
		expect(tabB.notice).toBeNull();

		tabA.stop();
		tabB.stop();
	});

	it('broadcast hides a pending notice in another instance as well', async () => {
		const mod = await loadMod();
		const tabA = mod.createLegalNoticeStore();
		const tabB = mod.createLegalNoticeStore();
		const n = makeNotice('v1');

		server.get.mockResolvedValueOnce({ notice: n }).mockResolvedValueOnce({ notice: null });
		tabA.start();
		tabB.start();
		await vi.advanceTimersByTimeAsync(0);

		server.get.mockResolvedValueOnce({ notice: n });
		await tabB.load({ immediate: false });
		expect(tabB.pending).toEqual(n);
		expect(tabB.notice).toBeNull();

		await tabA.dismiss();
		expect(tabB.pending).toBeNull();
		expect(tabB.notice).toBeNull();

		tabA.stop();
		tabB.stop();
	});

	it('dismiss on 409 notice_superseded clears and refetches immediately', async () => {
		const mod = await loadMod();
		const { PadApiError } = await import('#lib/api/client.ts');
		const s = mod.createLegalNoticeStore();
		const v1 = makeNotice('v1');
		const v2 = makeNotice('v2');

		server.get.mockResolvedValueOnce({ notice: v1 });
		await s.load({ immediate: true });
		expect(s.notice).toEqual(v1);

		server.markSeen.mockRejectedValueOnce(
			new PadApiError({ code: 'notice_superseded', message: 'Notice superseded' })
		);
		server.get.mockResolvedValueOnce({ notice: v2 });

		await s.dismiss();

		expect(s.notice).toEqual(v2);
		expect(s.pending).toBeNull();
	});

	it('identity change clears state and drops a late result', async () => {
		const mod = await loadMod();
		const s = mod.createLegalNoticeStore();
		const slowA = deferred<{ notice: LegalNotice | null }>();
		const fastB = deferred<{ notice: LegalNotice | null }>();
		const noticeA = makeNotice('v-a');
		const noticeB = makeNotice('v-b');

		server.get.mockReturnValueOnce(slowA.promise).mockReturnValueOnce(fastB.promise);
		s.start();

		// Switch identity while user-a load is still in flight.
		auth.change('user-b');
		expect(s.notice).toBeNull();
		expect(s.pending).toBeNull();

		// Late user-a response resolves after switch -> must be dropped.
		slowA.resolve({ notice: noticeA });
		await vi.advanceTimersByTimeAsync(0);
		expect(s.notice).toBeNull();

		// user-b response resolves -> shown.
		fastB.resolve({ notice: noticeB });
		await vi.advanceTimersByTimeAsync(0);
		expect(s.notice).toEqual(noticeB);

		// Sign out clears everything.
		auth.change('');
		expect(s.notice).toBeNull();
		expect(s.pending).toBeNull();
		s.stop();
	});

	it('network error on dismiss hides for this page load without broadcasting', async () => {
		const mod = await loadMod();
		const tabA = mod.createLegalNoticeStore();
		const tabB = mod.createLegalNoticeStore();
		const n = makeNotice('v1');

		server.get.mockResolvedValue({ notice: n });
		tabA.start();
		tabB.start();
		await vi.advanceTimersByTimeAsync(0);
		expect(tabA.notice).toEqual(n);
		expect(tabB.notice).toEqual(n);

		server.markSeen.mockRejectedValueOnce(new Error('network down'));
		await tabA.dismiss();

		expect(tabA.notice).toBeNull();
		// Other tab was NOT notified because the server did not record it.
		expect(tabB.notice).toEqual(n);

		tabA.stop();
		tabB.stop();
	});
});
