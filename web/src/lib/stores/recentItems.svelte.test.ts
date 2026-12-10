import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

// A controllable identity: `userId` is what the store reads, `change` mimics
// `notifyIdentityChange` (sets the new user, then calls listeners with the
// previous one).
const auth = vi.hoisted(() => {
	const listeners = new Set<(prev: string) => void>();
	const store = {
		userId: 'user-a',
		onIdentityChange(fn: (prev: string) => void) {
			listeners.add(fn);
			return () => listeners.delete(fn);
		},
		change(next: string) {
			const prev = store.userId;
			store.userId = next;
			for (const fn of listeners) fn(prev);
		},
		reset() {
			listeners.clear();
			store.userId = 'user-a';
		},
	};
	return store;
});

vi.mock('$lib/stores/auth.svelte', () => ({ authStore: auth }));

type Mod = typeof import('./recentItems.svelte');
type Writes = typeof import('$lib/api/workspaceWrites');

async function load(): Promise<{ mod: Mod; writes: Writes }> {
	vi.resetModules();
	const writes = await import('$lib/api/workspaceWrites');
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

const KEY_A = 'pad-recent-items:user-a';
const KEY_B = 'pad-recent-items:user-b';

beforeEach(() => {
	localStorage.clear();
	auth.reset();
});

afterEach(() => {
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
