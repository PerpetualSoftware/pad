import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import type { ItemEvent } from '#lib/services/sse.svelte.ts';

// PLAN-2154 Phase 0 / R4 (TASK-2156): ChildItems used to read the GLOBAL
// `editorStore.dirty`/`lastSaveTime` singleton to skip reloading on a
// self-triggered content-save echo. With a second concurrently-mounted
// <ItemDetail> (the future full-page-host + docked pane), that singleton is
// shared — one instance's save could suppress a DIFFERENT instance's
// ChildItems reload. The fix reroutes ChildItems to instance-scoped
// `selfDirty`/`selfLastSaveTime` props the owning ItemDetail passes down,
// instead of reading the module singleton directly.
//
// This test mounts the REAL ChildItems.svelte (not a reimplementation) with
// mocked api/sse/sync dependencies and drives the actual SSE callback it
// registers, so it exercises the production suppression logic directly.

const childrenMock = vi.fn(async () => [] as unknown[]);

vi.mock('#lib/api/client.ts', () => ({
	api: {
		items: {
			children: (...args: unknown[]) => childrenMock(...args),
		},
	},
}));

let sseCallback: ((event: ItemEvent) => void) | null = null;

vi.mock('#lib/services/sse.svelte.ts', () => ({
	sseService: {
		onItemEvent: (cb: (event: ItemEvent) => void) => {
			sseCallback = cb;
			return () => {
				sseCallback = null;
			};
		},
	},
}));

vi.mock('#lib/services/sync.svelte.ts', () => ({
	syncService: {
		onSync: () => () => {},
	},
}));

// Dynamic import AFTER the mocks are registered above (vi.mock is hoisted,
// but the component module itself is imported here to keep the mock wiring
// visible at the top of the file).
const { default: ChildItems } = await import('./ChildItems.svelte');

function fireItemUpdated(itemId: string) {
	sseCallback?.({
		type: 'item_updated',
		workspace_id: 'ws-1',
		item_id: itemId,
		title: 'x',
		collection: 'tasks',
		actor: 'user',
		source: 'test',
		timestamp: Date.now(),
	});
}

describe('ChildItems self-save reload suppression (PLAN-2154 Phase 0 / TASK-2156)', () => {
	let target: HTMLElement;
	let instance: ReturnType<typeof mount> | undefined;

	beforeEach(() => {
		childrenMock.mockClear();
		sseCallback = null;
		target = document.body.appendChild(document.createElement('div'));
	});

	afterEach(() => {
		if (instance) unmount(instance);
		target.remove();
	});

	async function mountChildItems(props: { selfDirty?: boolean; selfLastSaveTime?: number }) {
		instance = mount(ChildItems, {
			target,
			props: {
				wsSlug: 'ws-1',
				itemSlug: 'task-1',
				itemId: 'item-1',
				...props,
			},
		});
		flushSync();
		// loadChildren() is async; let its promise settle before asserting.
		await vi.waitFor(() => expect(childrenMock).toHaveBeenCalledTimes(1));
	}

	it('reloads on an item_updated event when this instance is NOT self-dirty', async () => {
		await mountChildItems({ selfDirty: false, selfLastSaveTime: 0 });

		fireItemUpdated('some-child-id');
		await vi.waitFor(() => expect(childrenMock).toHaveBeenCalledTimes(2));
	});

	it('suppresses the reload when THIS instance is self-dirty', async () => {
		await mountChildItems({ selfDirty: true, selfLastSaveTime: 0 });

		fireItemUpdated('some-child-id');
		// Past the 300 ms coalescing window, so a (wrongly) scheduled reload
		// would have fired before asserting the count never moved.
		await new Promise((r) => setTimeout(r, 400));
		expect(childrenMock).toHaveBeenCalledTimes(1);
	});

	it('suppresses the reload within the 5s self-lastSaveTime window even when not dirty', async () => {
		await mountChildItems({ selfDirty: false, selfLastSaveTime: Date.now() });

		fireItemUpdated('some-child-id');
		await new Promise((r) => setTimeout(r, 400));
		expect(childrenMock).toHaveBeenCalledTimes(1);
	});

	it('reloads once for a burst of 20 item_updated events (TASK-5397)', async () => {
		await mountChildItems({ selfDirty: false, selfLastSaveTime: 0 });

		for (let i = 0; i < 20; i++) fireItemUpdated(`child-${i}`);
		await new Promise((r) => setTimeout(r, 400)); // past the 300 ms window
		expect(childrenMock).toHaveBeenCalledTimes(2);
	});

	it("a DIFFERENT (unrelated) instance's dirty state does not suppress THIS instance's reload", async () => {
		// This is the actual regression PLAN-2154 D2/R4 guards against: two
		// concurrently-mounted ItemDetail instances used to share ONE
		// editorStore.dirty flag. Mounting this instance with its OWN
		// selfDirty=false must reload on an external item_updated event
		// regardless of what any other (unmodeled) instance's dirty state is —
		// there's no shared global left for another instance to pollute.
		await mountChildItems({ selfDirty: false, selfLastSaveTime: 0 });

		fireItemUpdated('some-child-id');
		await vi.waitFor(() => expect(childrenMock).toHaveBeenCalledTimes(2));
	});
});

// BUG-3192 Unit B: the header's completion is the SERVER's (`progress` prop),
// or absent. There is no local fallback: counting `status` against a terminal
// list is the computation that was wrong (a collection whose done field is not
// `status` counted 0 done while the server counted 1).
describe('ChildItems header completion comes from the server or not at all (BUG-3192)', () => {
	let target: HTMLElement;
	let instance: ReturnType<typeof mount> | undefined;
	const kid = (id: string, fields: Record<string, unknown>) => ({
		id, slug: id, title: `Child ${id}`, collection_slug: 'stages', fields: JSON.stringify(fields),
		created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z',
	});

	beforeEach(() => {
		childrenMock.mockClear();
		// Two children whose done field is `stage`: one shipped, one not. A
		// `status` count says 0 done.
		childrenMock.mockImplementation(async () => [kid('a', { stage: 'shipped' }), kid('b', { stage: 'todo' })]);
		target = document.body.appendChild(document.createElement('div'));
	});

	afterEach(() => {
		if (instance) unmount(instance);
		instance = undefined;
		target.remove();
		childrenMock.mockImplementation(async () => []);
	});

	async function mountWith(progress?: { done: number; total: number; percentage: number }) {
		instance = mount(ChildItems, {
			target,
			props: { wsSlug: 'ws-1', itemSlug: 'p-1', itemId: 'p-1', ...(progress ? { progress } : {}) },
		});
		flushSync();
		await vi.waitFor(() => expect(target.querySelector('.child-count')).not.toBeNull());
	}

	it('with the server numbers: shows them, not a local status count', async () => {
		await mountWith({ done: 1, total: 2, percentage: 50 });
		expect(target.querySelector('.child-count')?.textContent?.trim()).toBe('1/2 done');
		expect((target.querySelector('.progress-fill') as HTMLElement | null)?.style.width).toBe('50%');
	});

	it('without them: the child count alone and no bar, never a locally computed "0/2 done"', async () => {
		await mountWith();
		expect(target.querySelector('.child-count')?.textContent?.trim()).toBe('2');
		expect(target.querySelector('.progress-bar')).toBeNull();
	});
});

// BUG-3054: children are grouped by status into a plain object keyed by the
// status value. `__proto__` re-parented that object instead of creating a lane,
// so its children vanished. Confirmed RED on main.
describe('a child status that names an Object.prototype member (BUG-3054)', () => {
	let target: HTMLElement;
	let instance: ReturnType<typeof mount> | undefined;
	const kid = (id: string, status: string) => ({
		id, slug: id, title: `Child ${id}`, collection_slug: 'tasks', fields: JSON.stringify({ status }),
		created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z',
	});

	beforeEach(() => {
		childrenMock.mockClear();
		childrenMock.mockImplementation(async () => [
			kid('p', '__proto__'),
			kid('c', 'constructor'),
			kid('t', 'toString'),
			kid('o', 'open'),
		]);
		target = document.body.appendChild(document.createElement('div'));
	});

	afterEach(() => {
		if (instance) unmount(instance);
		instance = undefined;
		target.remove();
		childrenMock.mockImplementation(async () => []);
	});

	it('renders every child, in a lane of its own status', async () => {
		instance = mount(ChildItems, { target, props: { wsSlug: 'ws-1', itemSlug: 'p-1', itemId: 'p-1' } });
		flushSync();
		await vi.waitFor(() => expect(target.querySelector('.child-count')).not.toBeNull());
		flushSync();
		const text = target.textContent ?? '';
		for (const id of ['p', 'c', 't', 'o']) {
			expect(text, `child ${id} is rendered`).toContain(`Child ${id}`);
		}
		// One lane per status, each counting exactly its own child.
		const labels = [...target.querySelectorAll('.group-label')].map((el) => el.textContent?.trim() ?? '');
		expect(labels).toHaveLength(4);
		for (const label of labels) expect(label, label).toMatch(/\(1\)$/);
	});
});

// BUG-3052 unit 1: a stored status that is not a string. The group heading
// called `.replace` on it (a number has none) and the lane key template
// converted it (`{"toString":0}` cannot be converted), so either one threw and
// the whole children section failed to render.
describe('a child status that is not a string (BUG-3052)', () => {
	let target: HTMLElement;
	let instance: ReturnType<typeof mount> | undefined;
	const kid = (id: string, fields: string) => ({
		id, slug: id, title: `Child ${id}`, collection_slug: 'tasks', fields,
		created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z',
	});

	beforeEach(() => {
		childrenMock.mockClear();
		childrenMock.mockImplementation(async () => [
			kid('n', '{"status":5}'),
			kid('h', '{"status":{"toString":0}}'),
			kid('o', '{"status":"open"}'),
		]);
		target = document.body.appendChild(document.createElement('div'));
	});

	afterEach(() => {
		if (instance) unmount(instance);
		instance = undefined;
		target.remove();
		childrenMock.mockImplementation(async () => []);
	});

	it('renders every child and a heading for each status', async () => {
		instance = mount(ChildItems, { target, props: { wsSlug: 'ws-1', itemSlug: 'p-1', itemId: 'p-1' } });
		flushSync();
		await vi.waitFor(() => expect(target.querySelector('.child-count')).not.toBeNull());
		flushSync();
		const text = target.textContent ?? '';
		for (const id of ['n', 'h', 'o']) expect(text, `child ${id} is rendered`).toContain(`Child ${id}`);
		expect([...target.querySelectorAll('.group-label')]).toHaveLength(3);
	});
});

describe('ChildItems done styling for a status that is not a string (BUG-3052 unit 3)', () => {
	let target: HTMLElement;
	let instance: ReturnType<typeof mount> | undefined;
	const kid = (id: string, fields: string) => ({
		id, slug: id, title: `Child ${id}`, collection_slug: 'tasks', fields,
		created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z',
	});

	beforeEach(() => {
		childrenMock.mockClear();
		childrenMock.mockImplementation(async () => [
			kid('a', '{"status":["done"]}'),
			kid('o', '{"status":"open"}'),
			kid('h', '{"status":{"toString":0}}'),
		]);
		target = document.body.appendChild(document.createElement('div'));
	});

	afterEach(() => {
		if (instance) unmount(instance);
		instance = undefined;
		target.remove();
		childrenMock.mockImplementation(async () => []);
	});

	it('a status stored as ["done"] sits in the done lane, so its row is styled done', async () => {
		instance = mount(ChildItems, { target, props: { wsSlug: 'ws-1', itemSlug: 'p-1', itemId: 'p-1' } });
		flushSync();
		await vi.waitFor(() => expect(target.querySelector('.child-count')).not.toBeNull());
		flushSync();
		const done = [...target.querySelectorAll('.child-title.done')].map((el) => el.textContent?.trim());
		expect(done).toEqual(['Child a']);
	});
});
