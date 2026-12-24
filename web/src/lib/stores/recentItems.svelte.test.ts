import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

// A controllable identity: `userId` is what the store reads, `change` mimics
// `notifyIdentityChange` (sets the new user, then calls listeners with the
// previous one).
const auth = vi.hoisted(() => {
	const listeners = new Set<(prev: string) => void>();
	let epoch = 0;
	const store = {
		userId: 'user-a',
		session: { recent_items_sync: true } as { recent_items_sync?: boolean } | null,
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
			store.userId = 'user-a';
			store.session = { recent_items_sync: true };
		},
	};
	return store;
});

vi.mock('#lib/stores/auth.svelte.ts', () => ({ authStore: auth }));

const server = vi.hoisted(() => ({ list: vi.fn(), record: vi.fn(), clear: vi.fn() }));
const client = vi.hoisted(() => ({ api: {} as { recentItems?: unknown } }));
vi.mock('#lib/api/client.ts', () => client);

type Mod = typeof import('./recentItems.svelte');
type Writes = typeof import('#lib/api/workspaceWrites.ts');

async function load(): Promise<{ mod: Mod; writes: Writes }> {
	vi.resetModules();
	const writes = await import('#lib/api/workspaceWrites.ts');
	const mod = await import('./recentItems.svelte');
	return { mod, writes };
}

function entry(item_id: string, extra: Partial<Parameters<Mod['recentItems']['recordView']>[0]> = {}) {
	return {
		ws: 'pad',
		owner_username: 'dave',
		ws_name: 'Pad',
		item_id,
		ref: `TASK-${item_id}`,
		title: `Item ${item_id}`,
		collection_slug: 'tasks',
		collection_name: 'Tasks',
		icon: '',
		...extra,
	};
}

const T0 = new Date('2026-10-01T12:00:00Z').getTime();
const KEY_A = 'pad-recent-items:user-a';
const KEY_B = 'pad-recent-items:user-b';

// Each test loads a fresh module, so the window listeners of the ones before it
// have to go, or they would answer the next test's events.
let onlineListeners: EventListener[] = [];

beforeEach(() => {
	vi.useFakeTimers();
	vi.setSystemTime(T0);
	localStorage.clear();
	auth.reset();
	client.api = { recentItems: server };
	server.list.mockReset().mockResolvedValue({ items: [] });
	server.record.mockReset().mockResolvedValue({ items: [] });
	server.clear.mockReset().mockResolvedValue(undefined);
	const add = window.addEventListener.bind(window);
	vi.spyOn(window, 'addEventListener').mockImplementation((type: string, fn: never, opts?: never) => {
		if (type === 'online') onlineListeners.push(fn);
		add(type, fn, opts);
	});
});

afterEach(() => {
	for (const fn of onlineListeners) window.removeEventListener('online', fn);
	onlineListeners = [];
	vi.useRealTimers();
	vi.restoreAllMocks();
});

describe('recentItems', () => {
	it('records views newest first, dedupes by item id and moves a re-view to the front', async () => {
		const { mod } = await load();
		const s = mod.recentItems;
		s.recordView(entry('1', { viewed_at: 100 }));
		s.recordView(entry('2', { viewed_at: 200 }));
		s.recordView(entry('1', { viewed_at: 300 }));
		expect(s.items.map((e) => e.item_id)).toEqual(['1', '2']);
		expect(s.viewedAt('1')).toBe(300);
		expect(s.viewedAt('2')).toBe(200);
		expect(s.viewedAt('nope')).toBeNull();
	});

	it('caps the list at 50, dropping the oldest', async () => {
		const { mod } = await load();
		const s = mod.recentItems;
		for (let i = 0; i < 55; i++) s.recordView(entry(String(i), { viewed_at: i }));
		expect(s.items).toHaveLength(50);
		expect(s.items[0].item_id).toBe('54');
		expect(s.viewedAt('4')).toBeNull();
		expect(s.viewedAt('5')).toBe(5);
	});

	it('refreshes the title and labels on a re-view', async () => {
		const { mod } = await load();
		const s = mod.recentItems;
		s.recordView(entry('1', { title: 'Old', collection_name: 'Tasks', viewed_at: 1 }));
		s.recordView(entry('1', { title: 'New', collection_name: 'Bugs', viewed_at: 2 }));
		expect(s.items).toHaveLength(1);
		expect(s.items[0]).toMatchObject({ title: 'New', collection_name: 'Bugs' });
	});

	it('persists under the user key and reloads it in a fresh module', async () => {
		const first = await load();
		first.mod.recentItems.recordView(entry('1', { viewed_at: 10 }));
		expect(localStorage.getItem(KEY_A)).toContain('"item_id":"1"');
		const second = await load();
		expect(second.mod.recentItems.viewedAt('1')).toBe(10);
	});

	it('touchedAt is the newer of the last view in the workspace and the last write there', async () => {
		const { mod } = await load();
		const s = mod.recentItems;
		expect(s.touchedAt('pad')).toBeNull();
		s.recordView(entry('1', { ws: 'pad', viewed_at: 100 }));
		s.recordView(entry('2', { ws: 'other', viewed_at: 500 }));
		expect(s.touchedAt('pad')).toBe(100);
		s.recordWrite('pad', 300);
		expect(s.touchedAt('pad')).toBe(300);
		s.recordView(entry('3', { ws: 'pad', viewed_at: 400 }));
		expect(s.touchedAt('pad')).toBe(400);
		expect(s.writtenAt('pad')).toBe(300);
		s.recordWrite('only-written', 50);
		expect(s.touchedAt('only-written')).toBe(50);
	});

	it('records a write reported through onWorkspaceWrite', async () => {
		const { mod, writes } = await load();
		vi.spyOn(Date, 'now').mockReturnValue(777);
		writes.reportWorkspaceWrite('/workspaces/pad/items', 'POST');
		expect(mod.recentItems.writtenAt('pad')).toBe(777);
		expect(mod.recentItems.touchedAt('pad')).toBe(777);
	});

	it('switches to the new identity list on a swap and keeps the old key', async () => {
		localStorage.setItem(KEY_B, JSON.stringify({ items: [entry('b1', { viewed_at: 9 })], writes: {} }));
		const { mod } = await load();
		const s = mod.recentItems;
		s.recordView(entry('a1', { viewed_at: 1 }));
		auth.change('user-b');
		expect(s.items.map((e) => e.item_id)).toEqual(['b1']);
		expect(s.viewedAt('a1')).toBeNull();
		expect(localStorage.getItem(KEY_A)).not.toBeNull();
		auth.change('user-a');
		expect(s.items.map((e) => e.item_id)).toEqual(['a1']);
	});

	it('reads the signed-in user even when no identity change was announced', async () => {
		// The first resolution of the session is a baseline and fires no
		// listener, so the store must not cache the id it saw at import.
		auth.userId = '';
		localStorage.setItem(KEY_A, JSON.stringify({ items: [entry('a1', { viewed_at: 3 })], writes: {} }));
		const { mod } = await load();
		auth.userId = 'user-a';
		expect(mod.recentItems.viewedAt('a1')).toBe(3);
		mod.recentItems.recordView(entry('a2', { viewed_at: 4 }));
		expect(mod.recentItems.items.map((e) => e.item_id)).toEqual(['a2', 'a1']);
	});

	it('removes the previous user key on sign-out', async () => {
		const { mod } = await load();
		mod.recentItems.recordView(entry('a1', { viewed_at: 1 }));
		expect(localStorage.getItem(KEY_A)).not.toBeNull();
		auth.change('');
		expect(localStorage.getItem(KEY_A)).toBeNull();
		expect(mod.recentItems.items).toEqual([]);
	});

	it('writes nothing with no user id and keeps the list in memory', async () => {
		auth.userId = '';
		const { mod } = await load();
		const setItem = vi.spyOn(Storage.prototype, 'setItem');
		mod.recentItems.recordView(entry('1', { viewed_at: 1 }));
		mod.recentItems.recordWrite('pad', 2);
		expect(setItem).not.toHaveBeenCalled();
		expect(localStorage.length).toBe(0);
		expect(mod.recentItems.viewedAt('1')).toBe(1);
		expect(mod.recentItems.touchedAt('pad')).toBe(2);
	});

	it('degrades to memory when storage throws', async () => {
		const { mod } = await load();
		vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
			throw new Error('SecurityError');
		});
		vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
			throw new Error('QuotaExceededError');
		});
		const s = mod.recentItems;
		expect(() => s.recordView(entry('1', { viewed_at: 1 }))).not.toThrow();
		expect(() => s.recordView(entry('2', { viewed_at: 2 }))).not.toThrow();
		expect(() => s.recordWrite('pad', 3)).not.toThrow();
		expect(s.items.map((e) => e.item_id)).toEqual(['2', '1']);
		expect(s.touchedAt('pad')).toBe(3);
	});

	it('discards malformed stored JSON', async () => {
		for (const bad of ['{not json', '[]', '{"items":"x","writes":{}}', '{"items":[]}', 'null']) {
			localStorage.setItem(KEY_A, bad);
			const { mod } = await load();
			expect(mod.recentItems.items).toEqual([]);
			expect(() => mod.recentItems.recordView(entry('1', { viewed_at: 1 }))).not.toThrow();
			expect(mod.recentItems.items.map((e) => e.item_id)).toEqual(['1']);
			expect(JSON.parse(localStorage.getItem(KEY_A)!).items).toHaveLength(1);
		}
	});

	it('drops malformed entries inside an otherwise valid blob', async () => {
		localStorage.setItem(
			KEY_A,
			JSON.stringify({
				items: [entry('ok', { viewed_at: 5 }), { item_id: 'no-time' }, 'junk', { viewed_at: 1 }],
				writes: { pad: 4, bad: 'x' },
			}),
		);
		const { mod } = await load();
		expect(mod.recentItems.items.map((e) => e.item_id)).toEqual(['ok']);
		expect(mod.recentItems.writtenAt('pad')).toBe(4);
		expect(mod.recentItems.writtenAt('bad')).toBeNull();
	});
});

describe('reactivity before the first record', () => {
	it('a list read before any view picks up the first recordView', async () => {
		const { mod } = await load();
		const { watch } = await import('./recentItemsWatch.testhelper.svelte');
		const w = watch(() => mod.recentItems.items.map((e) => e.item_id));
		expect(w.values.at(-1)).toEqual([]);
		mod.recentItems.recordView(entry('1'));
		w.flush();
		expect(w.values.at(-1)).toEqual(['1']);
		w.stop();
	});
});

/** One server row for `item_id`, viewed `age_ms` ago. */
function row(item_id: string, age_ms = 0, extra: Record<string, unknown> = {}) {
	return {
		item_id,
		ref: `TASK-${item_id}`,
		title: `Server ${item_id}`,
		collection_slug: 'tasks',
		collection_name: 'Tasks',
		icon: '',
		workspace: { slug: 'pad', name: 'Pad', owner_username: 'dave' },
		age_ms,
		...extra,
	};
}

const stored = (key = KEY_A) => JSON.parse(localStorage.getItem(key)!);
const ids = (list: Array<{ item_id: string }>) => list.map((e) => e.item_id);
const seed = (items: unknown[], key = KEY_A, extra = {}) =>
	localStorage.setItem(key, JSON.stringify({ items, writes: {}, ...extra }));
/** The ids sent by the nth POST. */
const sentIds = (n = 0) => ids(server.record.mock.calls[n][0]);
const tick = (ms: number) => vi.advanceTimersByTimeAsync(ms);
const setOnline = (on: boolean) => vi.spyOn(navigator, 'onLine', 'get').mockReturnValue(on);

/** Makes the next call of `fn` wait until the returned functions settle it. */
function hold(fn: typeof server.list) {
	let resolve!: (v?: unknown) => void;
	let reject!: (e: unknown) => void;
	fn.mockImplementationOnce(() => new Promise((res, rej) => ((resolve = res), (reject = rej))));
	return { resolve: (v?: unknown) => resolve(v), reject: (e: unknown) => reject(e) };
}

describe('mergeRecentItems (TASK-5110)', () => {
	const base = { sent: new Map<string, number>(), startedAt: 1000, now: 1500 };
	async function merge(local: unknown[], rows: unknown[], ctx: Partial<typeof base> = {}) {
		const { mod } = await load();
		return mod.mergeRecentItems(local as never, rows as never, { ...base, ...ctx });
	}

	it('takes the server rows, timed from when the request started', async () => {
		const out = await merge([], [row('1', 200), row('2', 400)]);
		expect(out).toEqual([
			{ ...entry('1'), title: 'Server 1', viewed_at: 800, synced_at: 1500 },
			{ ...entry('2'), title: 'Server 2', viewed_at: 600, synced_at: 1500 },
		]);
	});

	it('keeps a pending entry that was not sent, and one viewed again since it was sent', async () => {
		const local = [entry('new', { viewed_at: 1200 }), entry('again', { viewed_at: 1300 })];
		const out = await merge(local, [row('again', 100)], { sent: new Map([['again', 900]]) });
		expect(out.map((e) => [e.item_id, e.viewed_at, e.synced_at])).toEqual([
			['again', 1300, undefined],
			['new', 1200, undefined],
		]);
	});

	it('drops an entry that was sent and is not in the answer', async () => {
		expect(await merge([entry('gone', { viewed_at: 900 })], [], { sent: new Map([['gone', 900]]) })).toEqual([]);
	});

	it('keeps an entry another tab synced since the request started, and drops older synced ones', async () => {
		const local = [
			{ ...entry('fresh', { viewed_at: 950 }), synced_at: 1000 },
			{ ...entry('old', { viewed_at: 940 }), synced_at: 999 },
		];
		expect(ids(await merge(local, []))).toEqual(['fresh']);
	});

	it('drops an entry whose sync time is in the future', async () => {
		expect(await merge([{ ...entry('1', { viewed_at: 1 }), synced_at: 99_999 }], [])).toEqual([]);
	});

	it('the newer view of one item wins, either way', async () => {
		const out = await merge(
			[entry('mine', { viewed_at: 990 }), entry('theirs', { viewed_at: 100 })],
			[row('mine', 500), row('theirs', 50)],
		);
		expect(out.map((e) => [e.item_id, e.viewed_at])).toEqual([['mine', 990], ['theirs', 950]]);
	});

	it('sorts newest first and caps at 50', async () => {
		const out = await merge(
			[entry('newest', { viewed_at: 1400 })],
			Array.from({ length: 50 }, (_, i) => row(String(i), i)),
		);
		expect(out).toHaveLength(50);
		expect(out[0].item_id).toBe('newest');
		expect(out.at(-1)!.item_id).toBe('48');
	});
});

describe('sync (TASK-5110)', () => {
	it('a burst of views sends one POST, two seconds after the last', async () => {
		const { mod } = await load();
		mod.recentItems.recordView(entry('1'));
		await tick(1500);
		mod.recentItems.recordView(entry('2'));
		await tick(1999);
		expect(server.record).not.toHaveBeenCalled();
		await tick(1);
		expect(server.record).toHaveBeenCalledTimes(1);
		expect(server.record.mock.calls[0][0]).toEqual([
			{ item_id: '2', age_ms: 2000 },
			{ item_id: '1', age_ms: 3500 },
		]);
	});

	it('viewing the newest item again within a minute sends nothing, later it does', async () => {
		server.record.mockResolvedValue({ items: [row('1', 0)] });
		const { mod } = await load();
		mod.recentItems.recordView(entry('1'));
		await tick(2000);
		await tick(50_000);
		mod.recentItems.recordView(entry('1'));
		expect(mod.recentItems.viewedAt('1')).toBe(Date.now());
		expect(vi.getTimerCount()).toBe(0);
		await tick(10_000);
		expect(server.record).toHaveBeenCalledTimes(1);
		mod.recentItems.recordView(entry('1'));
		await tick(2000);
		expect(server.record).toHaveBeenCalledTimes(2);
	});

	it('viewing an older synced item again is sent', async () => {
		server.record.mockResolvedValue({ items: [row('2', 0), row('1', 10)] });
		const { mod } = await load();
		mod.recentItems.recordView(entry('1'));
		mod.recentItems.recordView(entry('2'));
		await tick(2000);
		mod.recentItems.recordView(entry('1'));
		await tick(2000);
		expect(sentIds(1)).toEqual(['1']);
	});

	it('uploads a list stored by an earlier version once, then only reads', async () => {
		seed([entry('1', { viewed_at: T0 - 5000 }), entry('2', { viewed_at: T0 - 9000 })]);
		server.record.mockResolvedValue({ items: [row('1', 5000), row('2', 9000)] });
		server.list.mockResolvedValue({ items: [row('1', 5000), row('2', 9000)] });
		const { mod } = await load();
		expect(await mod.recentItems.refresh()).toBe(true);
		expect(server.record.mock.calls).toEqual([[[{ item_id: '1', age_ms: 5000 }, { item_id: '2', age_ms: 9000 }], 'user-a']]);
		await tick(30_000);
		expect(await mod.recentItems.refresh()).toBe(true);
		expect(server.record).toHaveBeenCalledTimes(1);
		expect(server.list).toHaveBeenCalledTimes(1);
	});

	it('a view timed in the future is sent with age 0', async () => {
		seed([entry('1', { viewed_at: T0 + 60_000 })]);
		const { mod } = await load();
		await mod.recentItems.refresh();
		expect(server.record.mock.calls[0][0]).toEqual([{ item_id: '1', age_ms: 0 }]);
	});

	it('refresh reads at most every 30 seconds, unless a view is waiting', async () => {
		const { mod } = await load();
		expect(await mod.recentItems.refresh()).toBe(true);
		await tick(29_999);
		expect(await mod.recentItems.refresh()).toBe(false);
		expect(server.list).toHaveBeenCalledTimes(1);
		mod.recentItems.recordView(entry('1'));
		expect(await mod.recentItems.refresh()).toBe(true);
		expect(server.record).toHaveBeenCalledTimes(1);
		// It sent the view, so the wait to send it is over.
		expect(vi.getTimerCount()).toBe(0);
		await tick(30_000);
		expect(await mod.recentItems.refresh()).toBe(true);
		expect(server.list).toHaveBeenCalledTimes(2);
	});

	it('a refresh during a request shares its answer', async () => {
		const held = hold(server.list);
		const { mod } = await load();
		const both = Promise.all([mod.recentItems.refresh(), mod.recentItems.refresh()]);
		await tick(0);
		held.resolve({ items: [row('1')] });
		expect(await both).toEqual([true, true]);
		expect(server.list).toHaveBeenCalledTimes(1);
	});

	it('runs one request at a time and keeps a view made during one pending', async () => {
		const held = hold(server.record);
		const { mod } = await load();
		mod.recentItems.recordView(entry('1'));
		await tick(2000);
		mod.recentItems.recordView(entry('2'));
		await tick(5000);
		expect(server.record).toHaveBeenCalledTimes(1);
		const second = hold(server.record);
		held.resolve({ items: [row('1', 2000)] });
		await tick(0);
		expect(ids(mod.recentItems.items)).toEqual(['2', '1']);
		expect(stored().items[0].synced_at).toBeUndefined();
		second.resolve({ items: [row('2'), row('1', 10)] });
		await tick(0);
		expect(server.record).toHaveBeenCalledTimes(2);
		expect(sentIds(1)).toEqual(['2']);
	});

	it('offline views are kept and sent once when the browser comes back online', async () => {
		const online = setOnline(false);
		const { mod } = await load();
		mod.recentItems.recordView(entry('1'));
		await tick(120_000);
		expect(await mod.recentItems.refresh()).toBe(false);
		expect(server.record).not.toHaveBeenCalled();
		online.mockReturnValue(true);
		window.dispatchEvent(new Event('online'));
		await tick(0);
		expect(sentIds()).toEqual(['1']);
	});

	it('coming online with nothing pending sends nothing', async () => {
		await load();
		window.dispatchEvent(new Event('online'));
		await tick(120_000);
		expect(server.list).not.toHaveBeenCalled();
		expect(server.record).not.toHaveBeenCalled();
	});

	it('sends nothing without a user id', async () => {
		auth.userId = '';
		const { mod } = await load();
		mod.recentItems.recordView(entry('1'));
		expect(vi.getTimerCount()).toBe(0);
		expect(await mod.recentItems.refresh()).toBe(false);
		window.dispatchEvent(new Event('online'));
		await tick(5000);
		expect(server.record).not.toHaveBeenCalled();
		expect(server.list).not.toHaveBeenCalled();
	});

	it('touchedAt and viewedAt use a view synced from another device', async () => {
		server.list.mockResolvedValue({
			items: [row('9', 4000, { workspace: { slug: 'other', name: 'Other', owner_username: 'dave' } })],
		});
		const { mod } = await load();
		await mod.recentItems.refresh();
		expect(mod.recentItems.touchedAt('other')).toBe(T0 - 4000);
		expect(mod.recentItems.viewedAt('9')).toBe(T0 - 4000);
		expect(mod.recentItems.writtenAt('other')).toBeNull();
	});

	it('keeps the workspace writes, which stay in this browser', async () => {
		const { mod } = await load();
		mod.recentItems.recordWrite('pad', 50);
		await mod.recentItems.refresh();
		expect(mod.recentItems.writtenAt('pad')).toBe(50);
		expect(stored().writes).toEqual({ pad: 50 });
	});
});

describe('refresh on arrival (TASK-5323)', () => {
	it('asks inside the 30 seconds, and leaves the throttle to the other callers', async () => {
		const { mod } = await load();
		await mod.recentItems.refresh();
		expect(await mod.recentItems.refresh(true)).toBe(true);
		expect(server.list).toHaveBeenCalledTimes(2);
		expect(await mod.recentItems.refresh()).toBe(false);
		expect(server.list).toHaveBeenCalledTimes(2);
	});

	it('does not take the answer to a request made before it', async () => {
		const { mod } = await load();
		const first = hold(server.list);
		void mod.recentItems.refresh();
		await tick(0);
		server.list.mockResolvedValue({ items: [row('1', 0, { status: 'done' })] });
		const mine = mod.recentItems.refresh(true);
		first.resolve({ items: [row('1', 0, { status: 'open' })] });
		await mine;
		expect(server.list).toHaveBeenCalledTimes(2);
		expect(mod.recentItems.items[0].status).toBe('done');
	});

	it('keeps the wait after a failure, and reads what another tab stored', async () => {
		const { mod } = await load();
		server.list.mockRejectedValueOnce(new Error('down'));
		await mod.recentItems.refresh();
		seed([entry('2', { viewed_at: 2 })]);
		expect(await mod.recentItems.refresh(true)).toBe(false);
		expect(server.list).toHaveBeenCalledTimes(1);
		expect(ids(mod.recentItems.items)).toEqual(['2']);
	});
});

describe('status (TASK-5323)', () => {
	it('is stored with a view, read back, and taken from the server row', async () => {
		const { mod } = await load();
		mod.recentItems.recordView(entry('1', { status: 'open', viewed_at: 5 }));
		expect((await load()).mod.recentItems.items[0].status).toBe('open');
		const [merged] = mod.mergeRecentItems([], [row('1', 0, { status: 'done' })] as never, { sent: new Map(), startedAt: 1, now: 2 });
		expect(merged.status).toBe('done');
	});

	it('is absent for older stored data, an older server and a value that is not text', async () => {
		seed([entry('1', { viewed_at: 3 }), { ...entry('2', { viewed_at: 2 }), status: 7 }, { ...entry('3', { viewed_at: 1 }), status: '' }]);
		const { mod } = await load();
		expect(mod.recentItems.items).toHaveLength(3);
		for (const e of mod.recentItems.items) expect(e).not.toHaveProperty('status');
		const [merged] = mod.mergeRecentItems([], [row('1')] as never, { sent: new Map(), startedAt: 1, now: 2 });
		expect(merged).not.toHaveProperty('status');
	});
});

describe('forgetItem (TASK-5323)', () => {
	it('drops one item by number or id, in its own workspace only', async () => {
		const { mod } = await load();
		const s = mod.recentItems;
		s.recordView(entry('1', { viewed_at: 4 }));
		s.recordView(entry('2', { viewed_at: 3 }));
		s.recordView(entry('3', { viewed_at: 2, ref: '' }));
		s.recordView(entry('4', { viewed_at: 1, ws: 'other', ref: 'TASK-1' }));
		s.forgetItem('pad', 'task-1');
		expect(ids(s.items)).toEqual(['2', '3', '4']);
		s.forgetItem('pad', '2');
		s.forgetItem('pad', '');
		s.forgetItem('pad', 'TASK-99');
		expect(ids(s.items)).toEqual(['3', '4']);
		expect(ids(stored().items)).toEqual(['3', '4']);
	});

	it('writes nothing when there is nothing to drop', async () => {
		const { mod } = await load();
		mod.recentItems.forgetItem('pad', 'TASK-1');
		expect(localStorage.getItem(KEY_A)).toBeNull();
	});
});

describe('two tabs (TASK-5110)', () => {
	it('a view the other tab made during a request survives the answer', async () => {
		const held = hold(server.list);
		const { mod } = await load();
		const answered = mod.recentItems.refresh();
		await tick(0);
		seed([entry('other-tab', { viewed_at: Date.now() })]);
		held.resolve({ items: [row('1', 500)] });
		await answered;
		expect(ids(stored().items)).toEqual(['other-tab', '1']);
		expect(ids(mod.recentItems.items)).toEqual(['other-tab', '1']);
	});

	it('sends the views another tab left pending', async () => {
		const { mod } = await load();
		expect(mod.recentItems.items).toEqual([]);
		mod.recentItems.recordWrite('pad', 1);
		seed([entry('other-tab', { viewed_at: T0 })]);
		await mod.recentItems.refresh();
		expect(sentIds()).toEqual(['other-tab']);
	});

	it('an answer to a request from before another tab cleared the list is dropped', async () => {
		const held = hold(server.list);
		const { mod } = await load();
		const answered = mod.recentItems.refresh();
		await tick(0);
		seed([], KEY_A, { cleared_at: Date.now() + 5 });
		await tick(10);
		held.resolve({ items: [row('1', 500)] });
		await answered;
		expect(stored().items).toEqual([]);
	});

	it('a clear time in the future does not block every later answer', async () => {
		seed([], KEY_A, { cleared_at: T0 + 3_600_000 });
		server.list.mockResolvedValue({ items: [row('1')] });
		const { mod } = await load();
		await mod.recentItems.refresh();
		expect(ids(mod.recentItems.items)).toEqual(['1']);
	});

	it('a snapshot shows what the other tab stored', async () => {
		const { mod } = await load();
		mod.recentItems.recordView(entry('1'));
		seed([entry('other-tab', { viewed_at: T0 })]);
		expect(ids(mod.recentItems.snapshot().items)).toEqual(['other-tab']);
	});
});

describe('identity (TASK-5110)', () => {
	it.each([
		['a swap', 'user-b'],
		['a sign-out', ''],
	])('an answer that lands after %s writes to neither list', async (_n, next) => {
		seed([{ ...entry('b1', { viewed_at: 5 }), synced_at: 5 }], KEY_B);
		const before = localStorage.getItem(KEY_B);
		const held = hold(server.record);
		const { mod } = await load();
		mod.recentItems.recordView(entry('a1'));
		await tick(2000);
		auth.change(next);
		const a = localStorage.getItem(KEY_A);
		held.resolve({ items: [row('a1'), row('a-other-device')] });
		await tick(0);
		expect(localStorage.getItem(KEY_A)).toBe(a);
		expect(localStorage.getItem(KEY_B)).toBe(before);
		expect(ids(mod.recentItems.items)).toEqual(next ? ['b1'] : []);
	});

	it('out and back in as the same user still drops the old answer', async () => {
		const held = hold(server.list);
		const { mod } = await load();
		void mod.recentItems.refresh();
		await tick(0);
		auth.change('');
		auth.change('user-a');
		held.resolve({ items: [row('old-session')] });
		await tick(0);
		expect(mod.recentItems.items).toEqual([]);
		expect(localStorage.getItem(KEY_A)).toBeNull();
	});

	it('an answer is dropped when the session is lost without an announced change', async () => {
		const held = hold(server.list);
		const { mod } = await load();
		void mod.recentItems.refresh();
		await tick(0);
		auth.userId = '';
		held.resolve({ items: [row('a1')] });
		await tick(0);
		expect(mod.recentItems.items).toEqual([]);
	});

	it.each([
		['sign-out', ''],
		['swap', 'user-b'],
	])('a %s cancels the waiting upload', async (_n, next) => {
		const { mod } = await load();
		mod.recentItems.recordView(entry('a1'));
		expect(vi.getTimerCount()).toBe(1);
		auth.change(next);
		expect(vi.getTimerCount()).toBe(0);
		await tick(120_000);
		expect(server.record).not.toHaveBeenCalled();
	});

	it("the next user does not inherit the last one's wait or running request", async () => {
		server.list.mockRejectedValueOnce({ code: 'network_unreachable' });
		const { mod } = await load();
		await mod.recentItems.refresh();
		auth.change('user-b');
		expect(await mod.recentItems.refresh()).toBe(true);
		hold(server.list);
		await tick(30_000);
		void mod.recentItems.refresh();
		await tick(0);
		auth.change('user-a');
		expect(await mod.recentItems.refresh()).toBe(true);
	});
});

describe('failures (TASK-5110)', () => {
	it.each(['bad_request', 'validation_error'])('a %s is not resent', async (code) => {
		server.record.mockRejectedValue({ code });
		const { mod } = await load();
		mod.recentItems.recordView(entry('1'));
		await tick(2000);
		expect(ids(mod.recentItems.items)).toEqual(['1']);
		expect(await mod.recentItems.refresh()).toBe(true);
		expect(server.record).toHaveBeenCalledTimes(1);
		expect(server.list).toHaveBeenCalledTimes(1);
	});

	it('a refusal leaves a view made during the request pending', async () => {
		const held = hold(server.record);
		const { mod } = await load();
		mod.recentItems.recordView(entry('1'));
		await tick(2000);
		mod.recentItems.recordView(entry('2'));
		held.reject({ code: 'bad_request' });
		await tick(2000);
		expect(sentIds(1)).toEqual(['2']);
	});

	it.each(['not_found', 'network_unreachable', 'unauthorized', 'session_required', 'user_mismatch'])(
		'%s keeps the list and waits 60 s, with nothing on a timer',
		async (code) => {
			server.record.mockRejectedValue({ code });
			const { mod } = await load();
			mod.recentItems.recordView(entry('1'));
			await tick(2000);
			expect(ids(stored().items)).toEqual(['1']);
			expect(stored().items[0].synced_at).toBeUndefined();
			expect(vi.getTimerCount()).toBe(0);
			await tick(59_999);
			expect(await mod.recentItems.refresh()).toBe(false);
			expect(server.record).toHaveBeenCalledTimes(1);
			await tick(1);
			expect(await mod.recentItems.refresh()).toBe(false);
			expect(server.record).toHaveBeenCalledTimes(2);
		},
	);

	it('views made while the server is away cost one attempt a minute', async () => {
		server.record.mockRejectedValue({ code: 'network_unreachable' });
		const { mod } = await load();
		for (let i = 0; i < 300; i++) {
			mod.recentItems.recordView(entry(String(i % 40)));
			await tick(3000 - (i % 2));
		}
		// 15 minutes of steady browsing.
		expect(server.record.mock.calls.length).toBeGreaterThan(5);
		expect(server.record.mock.calls.length).toBeLessThanOrEqual(15);
	});

	it('a view made during the wait is sent when the wait ends', async () => {
		server.record.mockRejectedValueOnce({ code: 'network_unreachable' });
		const { mod } = await load();
		mod.recentItems.recordView(entry('1'));
		await tick(2000);
		await tick(10_000);
		mod.recentItems.recordView(entry('2'));
		// One timer, set for the end of the wait: it does not wake up to look.
		await vi.advanceTimersToNextTimerAsync();
		expect(Date.now()).toBe(T0 + 62_000);
		expect(server.record).toHaveBeenCalledTimes(2);
		expect(sentIds(1)).toEqual(['2', '1']);
	});

	it('a view made just before a failure is sent when the wait ends', async () => {
		const held = hold(server.record);
		const { mod } = await load();
		mod.recentItems.recordView(entry('1'));
		await tick(2000);
		mod.recentItems.recordView(entry('2'));
		held.reject({ code: 'network_unreachable' });
		await tick(59_999);
		expect(server.record).toHaveBeenCalledTimes(1);
		await tick(1);
		expect(sentIds(1)).toEqual(['2', '1']);
	});

	it('never rejects, even when the session store is not all there', async () => {
		const { mod } = await load();
		vi.spyOn(auth, 'identityFence').mockImplementation(() => {
			throw new Error('x');
		});
		expect(await mod.recentItems.refresh()).toBe(false);
	});

	it('coming online ends the wait', async () => {
		server.record.mockRejectedValueOnce({ code: 'network_unreachable' });
		const { mod } = await load();
		mod.recentItems.recordView(entry('1'));
		await tick(2000);
		window.dispatchEvent(new Event('online'));
		await tick(0);
		expect(server.record).toHaveBeenCalledTimes(2);
	});

	it.each([
		['no api.recentItems', undefined],
		['an empty answer', { list: async () => undefined, record: async () => undefined }],
		['an answer without a list', { list: async () => ({}), record: async () => ({ items: 'x' }) }],
		['a client that throws', { list: () => { throw new Error('x'); }, record: () => { throw new Error('x'); } }],
	])('%s throws nothing and keeps the list', async (_n, recentItems) => {
		client.api = { recentItems };
		const { mod } = await load();
		mod.recentItems.recordView(entry('1'));
		await tick(2000);
		await tick(60_000);
		expect(await mod.recentItems.refresh()).toBe(false);
		expect(ids(stored().items)).toEqual(['1']);
	});

	it('skips a malformed row and keeps the others', async () => {
		server.list.mockResolvedValue({ items: [null, { item_id: 'x' }, row('1'), { ...row('2'), workspace: null }] });
		const { mod } = await load();
		await mod.recentItems.refresh();
		expect(ids(mod.recentItems.items)).toEqual(['1']);
	});

	it('syncs from memory when storage throws', async () => {
		const { mod } = await load();
		vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
			throw new Error('SecurityError');
		});
		vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
			throw new Error('QuotaExceededError');
		});
		server.record.mockResolvedValue({ items: [row('1'), row('2', 10)] });
		mod.recentItems.recordView(entry('1'));
		await tick(2000);
		expect(sentIds()).toEqual(['1']);
		expect(ids(mod.recentItems.snapshot().items)).toEqual(['1', '2']);
	});

	it('keeps a view in memory when only writing fails', async () => {
		seed([{ ...entry('old', { viewed_at: 1 }), synced_at: 1 }]);
		const { mod } = await load();
		vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
			throw new Error('QuotaExceededError');
		});
		mod.recentItems.recordView(entry('1'));
		expect(ids(mod.recentItems.snapshot().items)).toEqual(['1', 'old']);
		await tick(2000);
		expect(sentIds()).toEqual(['1']);
	});
});

describe('clear (TASK-5110)', () => {
	it('empties the list once the server agrees, keeping the writes', async () => {
		const held = hold(server.clear);
		const { mod } = await load();
		mod.recentItems.recordView(entry('1'));
		mod.recentItems.recordWrite('pad', 5);
		const cleared = mod.recentItems.clear();
		await tick(0);
		expect(ids(mod.recentItems.items)).toEqual(['1']);
		held.resolve();
		await cleared;
		expect(mod.recentItems.items).toEqual([]);
		expect(stored()).toMatchObject({ items: [], writes: { pad: 5 }, cleared_at: Date.now() });
		// The upload that was waiting has nothing left to send.
		await tick(120_000);
		expect(server.record).not.toHaveBeenCalled();
	});

	it('names the user whose list it is on every request', async () => {
		const { mod } = await load();
		await mod.recentItems.refresh();
		mod.recentItems.recordView(entry('1'));
		await tick(2000);
		await mod.recentItems.clear();
		auth.change('user-b');
		await mod.recentItems.refresh();
		expect(server.list.mock.calls).toEqual([['user-a'], ['user-b']]);
		expect(server.record.mock.calls[0][1]).toBe('user-a');
		expect(server.clear.mock.calls).toEqual([['user-a']]);
	});

	it('a failed clear changes nothing and rejects', async () => {
		server.clear.mockRejectedValue({ code: 'network_unreachable' });
		const { mod } = await load();
		mod.recentItems.recordView(entry('1'));
		const before = localStorage.getItem(KEY_A);
		await expect(mod.recentItems.clear()).rejects.toMatchObject({ code: 'network_unreachable' });
		expect(localStorage.getItem(KEY_A)).toBe(before);
		expect(ids(mod.recentItems.items)).toEqual(['1']);
	});

	it('waits for the running request, and its slow answer does not bring the list back', async () => {
		const held = hold(server.record);
		const { mod } = await load();
		mod.recentItems.recordView(entry('1'));
		await tick(2000);
		const cleared = mod.recentItems.clear();
		await tick(3000);
		expect(server.clear).not.toHaveBeenCalled();
		// The view reached the server a second after it was sent.
		held.resolve({ items: [row('1', 0)] });
		await cleared;
		expect(server.clear).toHaveBeenCalledTimes(1);
		expect(mod.recentItems.items).toEqual([]);
	});

	it('keeps a view made after the click, and sends it again', async () => {
		const held = hold(server.clear);
		const { mod } = await load();
		mod.recentItems.recordView(entry('1'));
		const cleared = mod.recentItems.clear();
		await tick(5);
		mod.recentItems.recordView(entry('2'));
		held.resolve();
		await cleared;
		expect(ids(mod.recentItems.items)).toEqual(['2']);
		await tick(2000);
		expect(sentIds()).toEqual(['2']);
	});

	it('resends a view that another tab synced between the click and the answer', async () => {
		const held = hold(server.clear);
		const { mod } = await load();
		const cleared = mod.recentItems.clear();
		await tick(5);
		seed([{ ...entry('2', { viewed_at: Date.now() }), synced_at: Date.now() }]);
		held.resolve();
		await cleared;
		await tick(2000);
		expect(sentIds()).toEqual(['2']);
	});

	it('with no user clears memory only', async () => {
		auth.userId = '';
		const { mod } = await load();
		mod.recentItems.recordView(entry('1'));
		mod.recentItems.recordWrite('pad', 5);
		await mod.recentItems.clear();
		expect(server.clear).not.toHaveBeenCalled();
		expect(mod.recentItems.items).toEqual([]);
		expect(mod.recentItems.writtenAt('pad')).toBe(5);
		expect(localStorage.length).toBe(0);
	});

	it("a swap while it waits never clears the next user's list", async () => {
		const held = hold(server.list);
		seed([entry('b1', { viewed_at: 9 })], KEY_B);
		const { mod } = await load();
		void mod.recentItems.refresh();
		const refused = expect(mod.recentItems.clear()).rejects.toBeDefined();
		await tick(0);
		auth.change('user-b');
		held.resolve({ items: [] });
		await refused;
		expect(server.clear).not.toHaveBeenCalled();
		expect(ids(mod.recentItems.items)).toEqual(['b1']);
	});

	it('a swap during the request leaves both lists alone', async () => {
		const held = hold(server.clear);
		seed([entry('b1', { viewed_at: 9 })], KEY_B);
		const { mod } = await load();
		mod.recentItems.recordView(entry('a1'));
		const cleared = mod.recentItems.clear();
		await tick(0);
		auth.change('user-b');
		const a = localStorage.getItem(KEY_A);
		held.resolve();
		await cleared;
		expect(localStorage.getItem(KEY_A)).toBe(a);
		expect(ids(mod.recentItems.items)).toEqual(['b1']);
	});
});

describe('snapshot (TASK-5110)', () => {
	it('does not change when the store does', async () => {
		const { mod } = await load();
		mod.recentItems.recordView(entry('1', { viewed_at: 100 }));
		const snap = mod.recentItems.snapshot();
		mod.recentItems.recordView(entry('2', { viewed_at: 200 }));
		mod.recentItems.recordWrite('pad', 300);
		expect(ids(snap.items)).toEqual(['1']);
		expect(snap.viewedAt('2')).toBeNull();
		expect(snap.touchedAt('pad')).toBe(100);
		expect(snap.writtenAt('pad')).toBeNull();
	});
});

describe('recent_items_sync switch', () => {
	it.each([
		['false', { recent_items_sync: false }],
		['absent (older server)', {}],
		['null session', null],
	])('when flag is %s: stores locally, sends nothing on view/timer/refresh/online/clear, and clear empties immediately', async (_label, sess) => {
		auth.session = sess;
		const { mod } = await load();
		const s = mod.recentItems;

		s.recordView(entry('1', { viewed_at: T0 - 1_000 }));
		s.recordView(entry('2', { viewed_at: T0 }));
		expect(ids(s.items)).toEqual(['2', '1']);
		expect(s.items.every((e) => e.synced_at === undefined)).toBe(true);
		expect(localStorage.getItem(KEY_A)).toContain('"item_id":"2"');

		// Advancing timers must not trigger any flush.
		await vi.advanceTimersByTimeAsync(10_000);
		expect(server.record).not.toHaveBeenCalled();
		expect(server.list).not.toHaveBeenCalled();

		// Palette open (refresh) makes zero calls.
		expect(await s.refresh()).toBe(false);
		expect(server.record).not.toHaveBeenCalled();
		expect(server.list).not.toHaveBeenCalled();

		// Browser online event makes zero calls.
		window.dispatchEvent(new Event('online'));
		await vi.advanceTimersByTimeAsync(10_000);
		expect(server.record).not.toHaveBeenCalled();
		expect(server.list).not.toHaveBeenCalled();

		// clear() empties local list and localStorage immediately with zero calls.
		await s.clear();
		expect(s.items).toEqual([]);
		expect(JSON.parse(localStorage.getItem(KEY_A) ?? '{}').items).toEqual([]);
		expect(server.clear).not.toHaveBeenCalled();
	});

	it('entries recorded while off stay pending and upload normally once the flag becomes true', async () => {
		auth.session = { recent_items_sync: false };
		const { mod } = await load();
		const s = mod.recentItems;

		s.recordView(entry('1', { viewed_at: T0 - 5_000 }));
		s.recordView(entry('2', { viewed_at: T0 - 1_000 }));
		await vi.advanceTimersByTimeAsync(10_000);
		expect(server.record).not.toHaveBeenCalled();
		expect(s.items.every((e) => e.synced_at === undefined)).toBe(true);

		// Flag switches on: refresh uploads the pending entries normally.
		server.record.mockResolvedValueOnce({
			items: [
				{
					item_id: '2',
					ref: 'TASK-2',
					title: 'Item 2',
					collection_slug: 'tasks',
					collection_name: 'Tasks',
					icon: '',
					workspace: { slug: 'pad', name: 'Pad', owner_username: 'dave' },
					age_ms: 11_000,
				},
				{
					item_id: '1',
					ref: 'TASK-1',
					title: 'Item 1',
					collection_slug: 'tasks',
					collection_name: 'Tasks',
					icon: '',
					workspace: { slug: 'pad', name: 'Pad', owner_username: 'dave' },
					age_ms: 15_000,
				},
			],
		});
		auth.session = { recent_items_sync: true };
		expect(await s.refresh()).toBe(true);
		expect(server.record).toHaveBeenCalledTimes(1);
		const [postedViews] = server.record.mock.calls[0];
		expect(postedViews.map((v: { item_id: string }) => v.item_id)).toEqual(['2', '1']);
		expect(s.items.every((e) => e.synced_at !== undefined)).toBe(true);
	});
});
