import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import {
	createCollabFlusher,
	type CollabFlushContext,
	type CollabFlusherConfig,
} from './collabFlush.svelte';

// BUG-3124 unit B: a deduped flush proves the server holds this document's
// markdown, so it hands the page that content to stamp the watermark with;
// settle() gives a cursor advance with no editor update a flush to dedupe.

function ctx(overrides: Partial<CollabFlushContext> = {}): CollabFlushContext {
	return { wsSlug: 'ws', itemId: 'item-1', baseline: 'stored body', seedMd: null, ...overrides };
}

function makeFlusher(overrides: Partial<CollabFlusherConfig> = {}) {
	const save = vi.fn(async () => 'flushed' as const);
	const stampWatermark = vi.fn();
	const config: CollabFlusherConfig = {
		idleMs: 5000,
		isRecovering: () => false,
		normalize: (m) => m,
		serialize: (m) => m,
		readEditorMarkdown: () => 'stored body',
		isActiveItem: () => true,
		save,
		stampWatermark,
		...overrides,
	};
	return { flusher: createCollabFlusher(config), save, stampWatermark };
}

describe('stampWatermark on dedupe', () => {
	it('storage-space dedupe stamps with the content the server holds, and sends no PATCH', async () => {
		const { flusher, save, stampWatermark } = makeFlusher();
		expect(await flusher.flush(ctx(), 'stored body', false)).toBe('deduped');
		expect(save).not.toHaveBeenCalled();
		expect(stampWatermark).toHaveBeenCalledTimes(1);
		expect(stampWatermark).toHaveBeenCalledWith({
			ws: 'ws',
			itemId: 'item-1',
			content: 'stored body',
			keepalive: false,
		});
	});

	it('editor-space dedupe stamps with the BASELINE (the server copy), not the editor-space markdown', async () => {
		// serialize diverges from the seed, so only the editor-space arm can dedupe.
		const { flusher, save, stampWatermark } = makeFlusher({ serialize: () => 'reserialized differently' });
		const c = ctx({ seedMd: 'editor view' });
		expect(await flusher.flush(c, 'editor view', true)).toBe('deduped');
		expect(save).not.toHaveBeenCalled();
		expect(stampWatermark).toHaveBeenCalledWith({
			ws: 'ws',
			itemId: 'item-1',
			content: 'stored body',
			keepalive: true,
		});
	});

	it('after a real flush, a later dedupe stamps with what was FLUSHED, not the stale baseline', async () => {
		const { flusher, stampWatermark } = makeFlusher();
		flusher.noteOwed('item-1');
		expect(await flusher.flush(ctx(), 'edited body', false)).toBe('flushed');
		expect(stampWatermark).not.toHaveBeenCalled();
		expect(await flusher.flush(ctx(), 'edited body', false)).toBe('deduped');
		expect(stampWatermark).toHaveBeenCalledWith(expect.objectContaining({ content: 'edited body' }));
	});

	it('a differing document PATCHes and does not stamp', async () => {
		const { flusher, save, stampWatermark } = makeFlusher();
		flusher.noteOwed('item-1');
		expect(await flusher.flush(ctx(), 'a real edit', false)).toBe('flushed');
		expect(save).toHaveBeenCalledTimes(1);
		expect(stampWatermark).not.toHaveBeenCalled();
	});

	it('stamps synchronously, before flush() yields, so a pagehide keepalive request starts in time', () => {
		const { flusher, stampWatermark } = makeFlusher();
		void flusher.flush(ctx(), 'stored body', true);
		expect(stampWatermark).toHaveBeenCalledTimes(1);
	});
});

describe('settle()', () => {
	beforeEach(() => vi.useFakeTimers());
	afterEach(() => vi.useRealTimers());

	it('runs an idle flushNow of the live editor markdown, which dedupes and stamps', () => {
		const { flusher, stampWatermark } = makeFlusher();
		flusher.settle(ctx());
		expect(stampWatermark).not.toHaveBeenCalled();
		vi.advanceTimersByTime(5000);
		expect(stampWatermark).toHaveBeenCalledTimes(1);
	});

	it('does not postpone a pending edit flush', () => {
		const { flusher, save } = makeFlusher({ readEditorMarkdown: () => 'an edit' });
		flusher.noteOwed('item-1');
		flusher.schedule(ctx(), 'an edit');
		vi.advanceTimersByTime(4000);
		flusher.settle(ctx()); // must NOT re-arm the timer
		vi.advanceTimersByTime(1000);
		expect(save).toHaveBeenCalledTimes(1);
		expect(save).toHaveBeenCalledWith(expect.objectContaining({ toSave: 'an edit' }));
	});

	it('is inert while force-refresh recovery is in flight', () => {
		const { flusher, stampWatermark, save } = makeFlusher({ isRecovering: () => true });
		flusher.settle(ctx());
		vi.advanceTimersByTime(5000);
		expect(stampWatermark).not.toHaveBeenCalled();
		expect(save).not.toHaveBeenCalled();
	});
});


describe('BUG-5006: snapshots need an owed change', () => {
	beforeEach(() => vi.useFakeTimers());
	afterEach(() => vi.useRealTimers());
	const view = () => ctx({ baseline: '* a', seedMd: '* a' });
	const make = (overrides: Partial<CollabFlusherConfig> = {}) => makeFlusher({
		readEditorMarkdown: () => '- a', canonicalize: () => null, ...overrides,
	});

	it('a1 settle: a view saves nothing and stamps nothing', async () => {
		const { flusher, save, stampWatermark } = make();
		flusher.settle(view());
		await vi.advanceTimersByTimeAsync(5000);
		expect(save).not.toHaveBeenCalled();
		expect(stampWatermark).not.toHaveBeenCalled();
	});

	it('a2 flushNow: a view sends no keepalive save', () => {
		const { flusher, save, stampWatermark } = make();
		expect(flusher.flushNow(view(), true)).toBe(true);
		expect(save).not.toHaveBeenCalled();
		expect(stampWatermark).not.toHaveBeenCalled();
	});

	it('a3 schedule: a view saves nothing', async () => {
		const { flusher, save, stampWatermark } = make();
		flusher.schedule(view(), '- a');
		await vi.advanceTimersByTimeAsync(5000);
		expect(save).not.toHaveBeenCalled();
		expect(stampWatermark).not.toHaveBeenCalled();
	});

	it('a4 seededHere: a view stamps the baseline with keepalive without saving', () => {
		const { flusher, save, stampWatermark } = make();
		flusher.flushNow({ ...view(), seededHere: true }, true);
		expect(save).not.toHaveBeenCalled();
		expect(stampWatermark).toHaveBeenCalledExactlyOnceWith({
			ws: 'ws', itemId: 'item-1', content: '* a', keepalive: true,
		});
	});

	it('b pending at load owes one save, then no second snapshot', async () => {
		const { flusher, save } = make();
		flusher.beginOwed('item-1', true);
		expect(flusher.owesSnapshot('item-1')).toBe(true);
		expect(await flusher.flush(view(), '- a', false)).toBe('flushed');
		expect(flusher.owesSnapshot('item-1')).toBe(false);
		expect(await flusher.flush(view(), '- a serialized differently', false)).toBe('deduped');
		expect(save).toHaveBeenCalledTimes(1);
		flusher.noteOwed('item-1');
		flusher.beginOwed('item-1', false);
		expect(flusher.owesSnapshot('item-1')).toBe(false);
	});

	it('c a marked local change flushes immediately with keepalive', async () => {
		const { flusher, save } = make();
		flusher.noteOwed('item-1');
		flusher.flushNow(view(), true);
		expect(save).toHaveBeenCalledWith(expect.objectContaining({ toSave: '- a', keepalive: true }));
		await Promise.resolve();
		expect(flusher.owesSnapshot('item-1')).toBe(false);
	});

	it('d a marked change flushes on the scheduled timer', async () => {
		const { flusher, save } = make();
		flusher.noteOwed('item-1');
		flusher.schedule(view(), '- a');
		await vi.advanceTimersByTimeAsync(5000);
		expect(save).toHaveBeenCalledTimes(1);
		expect(flusher.owesSnapshot('item-1')).toBe(false);
	});

	it('e a mark during a deferred save survives and new markdown saves again', async () => {
		let resolve!: (result: 'flushed') => void;
		const save = vi.fn().mockImplementationOnce(() => new Promise<'flushed'>((r) => { resolve = r; }))
			.mockResolvedValue('flushed');
		const { flusher } = make({ save });
		flusher.noteOwed('item-1');
		const pending = flusher.flush(view(), '- a', false);
		flusher.noteOwed('item-1');
		resolve('flushed');
		await pending;
		expect(flusher.owesSnapshot('item-1')).toBe(true);
		expect(await flusher.flush(view(), '- a new edit', false)).toBe('flushed');
		expect(save).toHaveBeenCalledTimes(2);
		expect(flusher.owesSnapshot('item-1')).toBe(false);
	});

	it('f a mark after schedule saves the live text it describes (BUG-5365)', async () => {
		let live = '- a';
		const { flusher, save, stampWatermark } = make({ readEditorMarkdown: () => live });
		flusher.schedule({ ...view(), seededHere: true }, '- a');
		live = '- a, edited';
		flusher.noteOwed('item-1');
		await vi.advanceTimersByTimeAsync(5000);
		expect(save).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ toSave: '- a, edited' }));
		expect(stampWatermark).not.toHaveBeenCalled();
		expect(flusher.owesSnapshot('item-1')).toBe(false);
	});

	it('f2 with another item open, a mark after schedule cannot authorize the scheduled markdown or a seed stamp', async () => {
		const { flusher, save, stampWatermark } = make({ isActiveItem: () => false });
		flusher.schedule({ ...view(), seededHere: true }, '- a');
		flusher.noteOwed('item-1');
		await vi.advanceTimersByTimeAsync(5000);
		expect(save).not.toHaveBeenCalled();
		expect(stampWatermark).not.toHaveBeenCalled();
		expect(flusher.owesSnapshot('item-1')).toBe(true);
	});

	it('g beginning B preserves A owed state across teardown and reset', async () => {
		const { flusher, save } = make({ isActiveItem: (id) => id === 'B' });
		flusher.noteOwed('A');
		flusher.beginOwed('B', false);
		flusher.resetDedup();
		expect(await flusher.flush({ ...view(), itemId: 'A' }, '- a', true)).toBe('flushed');
		expect(save).toHaveBeenCalledWith(expect.objectContaining({ itemId: 'A' }));
		expect(flusher.owesSnapshot('A')).toBe(false);
		expect(flusher.owesSnapshot('B')).toBe(false);
		expect(flusher.lastFlushed).toBeNull();
	});

	it('h a raw-toggle context without a seed saves only when marked', async () => {
		const { flusher, save } = make();
		const raw = { ...view(), seedMd: null };
		expect(await flusher.flush(raw, '- a', false)).toBe('deduped');
		expect(save).not.toHaveBeenCalled();
		flusher.noteOwed('item-1');
		expect(await flusher.flush(raw, '- a', false)).toBe('flushed');
		expect(save).toHaveBeenCalledTimes(1);
	});

	it('dedupe and reset leave a mark owed; flushAndWait reads the live mark', async () => {
		const { flusher, save } = make();
		flusher.noteOwed('item-1');
		expect(await flusher.flush(view(), '* a', false)).toBe('deduped');
		expect(await flusher.flush({ ...view(), seedMd: null }, '* a', false)).toBe('deduped');
		flusher.resetDedup();
		expect(flusher.owesSnapshot('item-1')).toBe(true);
		expect(await flusher.flushAndWait(view())).toBe('flushed');
		expect(save).toHaveBeenCalledTimes(1);
	});
});
