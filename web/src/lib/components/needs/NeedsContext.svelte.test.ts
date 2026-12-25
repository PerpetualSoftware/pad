import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/svelte';
import { tick } from 'svelte';
import { authStore } from '#lib/stores/auth.svelte.ts';
import type { NeedsRow as Row } from '#lib/types/index.ts';
import NeedsRow from './NeedsRow.svelte';

const api = vi.hoisted(() => ({
	auth: { session: vi.fn() },
	comments: { list: vi.fn() },
	items: { get: vi.fn(), update: vi.fn() },
	needs: { snooze: vi.fn(), notMine: vi.fn() }
}));
vi.mock('#lib/api/client.ts', () => ({ api }));

const item = { title: 'Fix', collection_slug: 'tasks', collection_prefix: 'TASK', item_number: 7 };
const path = '/bea/north/tasks/fix';
const at = (n: number) => new Date(Date.now() - (10 - n) * 60000).toISOString();
const comment = (n: number, body = `Comment ${n}`) => ({
	id: `c${n}`, author: `Author ${n}`, created_at: at(n), body
});
const mention = (n: number) => ({ kind: 'mention', comment_id: `c${n}`, at: at(n) });
const row = (rule = 'mentioned', id?: string): Row => ({
	workspace: { slug: 'north', owner_username: 'bea', name: 'North' },
	item: { ref: 'TASK-7', title: 'Fix', path, seq: 2, collection: 'Tasks', collection_slug: 'tasks', created_at: at(0), updated_at: at(1) },
	why: { rule, text: 'Waiting', comment_id: id },
	because: [],
	waiting_on: { kind: 'person', rule },
	waiting_since: at(1)
});
function mount(r: Row) {
	const actions = { ondismiss: vi.fn(), ondefer: vi.fn(), onrestore: vi.fn() };
	return { ...render(NeedsRow, { row: r, view: 'active', ...actions }), actions };
}
const toggle = () => screen.getByRole('button', { name: /context.*TASK-7/i });
const expand = async () => {
	const button = toggle();
	await fireEvent.click(button);
	return document.getElementById(button.getAttribute('aria-controls')!)!;
};

beforeEach(async () => {
	vi.resetAllMocks();
	api.auth.session.mockResolvedValue({ authenticated: true, user: { id: 'me', username: 'mara' } });
	await authStore.load();
	api.items.get.mockResolvedValue({ ...item, content: '**Opening**' });
	api.comments.list.mockResolvedValue([]);
});
afterEach(() => {
	cleanup();
	vi.unstubAllGlobals();
});

it('discloses in place on demand, keeps the links and reuses a successful read without acting', async () => {
	const { actions } = mount(row('mentioned', 'c1'));
	expect(toggle().tagName).toBe('BUTTON');
	expect(toggle()).toHaveAttribute('aria-expanded', 'false');
	expect(screen.getByRole('link', { name: 'Fix' })).toHaveAttribute('href', path);
	expect(screen.getByText('a comment')).toHaveAttribute('href', path + '?comment=c1');
	expect(api.comments.list).not.toHaveBeenCalled();
	expect(api.items.get).not.toHaveBeenCalled();
	api.comments.list.mockResolvedValue([comment(1)]);
	const panel = await expand();
	expect(toggle()).toHaveAttribute('aria-expanded', 'true');
	expect(await within(panel).findByText('Comment 1')).toBeVisible();
	await fireEvent.click(toggle());
	expect(toggle()).toHaveAttribute('aria-expanded', 'false');
	expect(panel).not.toBeVisible();
	await expand();
	expect(api.comments.list.mock.calls).toEqual([['north', 'TASK-7']]);
	for (const fn of [...Object.values(actions), api.items.update, api.needs.snooze, api.needs.notMine]) {
		expect(fn).not.toHaveBeenCalled();
	}
});

it('keeps the primary mention even outside the newest three, with no duplicates or unrelated comments', async () => {
	const r = row('mentioned', 'c1');
	r.because = [mention(1), mention(2), mention(4), mention(3), mention(4), { ...mention(5), kind: 'due' }];
	api.comments.list.mockResolvedValue([comment(2), comment(1), comment(5), comment(4), comment(3)]);
	mount(r);
	const panel = await expand();
	await within(panel).findByText('Comment 1');
	expect(within(panel).getAllByText(/^Comment \d/).map(el => el.textContent)).toEqual(['Comment 4', 'Comment 3', 'Comment 1']);
	expect([...panel.querySelectorAll('a')].map(a => a.getAttribute('href'))).toEqual([
		path + '?comment=c4', path + '?comment=c3', path + '?comment=c1', path
	]);
});

it('renders a primary reply absent from because, highlights only self and sanitizes Markdown', async () => {
	const reply = { ...comment(6, '**Please** @Mara and @bea `@mara`\n\n<script>window.bad = true</script>'), id: 'c 6/x' };
	api.comments.list.mockResolvedValue([{ ...comment(4), replies: [reply] }]);
	mount(row('mentioned', reply.id));
	const panel = await expand();
	expect((await within(panel).findByText('Please')).tagName).toBe('STRONG');
	expect(panel).toHaveTextContent('Author 6');
	expect(panel.querySelector('time')).toHaveTextContent('4m ago');
	expect(panel.querySelector('time')).toHaveAttribute('title', new Date(reply.created_at).toLocaleString());
	expect(panel.querySelectorAll('mark.mention-self')).toHaveLength(1);
	expect(panel.querySelector('mark')).toHaveTextContent('@Mara');
	expect(panel.querySelector('script')).toBeNull();
	expect(panel).not.toHaveTextContent('window.bad');
	expect(window).not.toHaveProperty('bad');
	expect(within(panel).getByRole('link')).toHaveAttribute('href', path + '?comment=c%206%2Fx');
});

it.each(['asked', 'assigned', 'due', 'admin_fallback', 'future_rule'])('%s shows the opening and latest comment', async rule => {
	api.comments.list.mockResolvedValue([comment(8), comment(1)]);
	mount(row(rule));
	const panel = await expand();
	expect((await within(panel).findByText('Opening')).tagName).toBe('STRONG');
	expect(api.items.get).toHaveBeenCalledWith('north', 'TASK-7');
	expect(panel).toHaveTextContent('Latest comment');
	expect(panel).toHaveTextContent('Comment 8');
	expect(panel).not.toHaveTextContent('Comment 1');
});

it('skips a deleted newest comment when no comment is the reason', async () => {
	api.comments.list.mockResolvedValue([{ ...comment(9, ''), deleted: true }, comment(8)]);
	mount(row('assigned'));
	const panel = await expand();
	await within(panel).findByText('Opening');
	expect(panel).toHaveTextContent('Comment 8');
	expect(panel).not.toHaveTextContent('no longer available');
});

it('a body mention shows only the opening, with links and images scoped to the row', async () => {
	const id = 'aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee';
	const head = vi.fn().mockResolvedValue(new Response(null, { headers: { 'Content-Type': 'image/png' } }));
	vi.stubGlobal('fetch', head);
	api.items.get.mockResolvedValue({ ...item, content:
		`@mara [[TASK-7|This task]] [[BUG-42]] [Here](#section) ![shot](pad-attachment:${id})` });
	api.comments.list.mockResolvedValue([comment(8)]);
	mount(row());
	const panel = await expand();
	const image = await within(panel).findByRole('img');
	expect(image.getAttribute('src')).toContain(`/api/v1/workspaces/north/attachments/${id}`);
	expect(within(panel).getByText('This task')).toHaveAttribute('href', '/bea/north/tasks/TASK-7');
	expect(within(panel).getByText('BUG-42')).toHaveAttribute('href', '/-/r/north/BUG-42');
	expect(within(panel).getByText('Here')).toHaveAttribute('href', path + '#section');
	expect(panel.querySelector('mark')).toHaveTextContent('@mara');
	expect(panel).not.toHaveTextContent('Comment 8');
});

it.each(['missing', 'tombstone'])('a %s mention falls back to the item without revealing deleted text', async kind => {
	api.comments.list.mockResolvedValue(kind === 'missing' ? [] : [{ ...comment(1), deleted: true }]);
	mount(row('mentioned', 'c1'));
	const panel = await expand();
	await within(panel).findByText('This comment is no longer available.');
	expect(panel).toHaveTextContent('Opening');
	expect(panel).not.toHaveTextContent('Comment 1');
	expect(panel.querySelector('a')).toBeNull();
});

it('shows one empty state without an opening or comments', async () => {
	api.items.get.mockResolvedValue({ content: '  ' });
	mount(row('assigned'));
	expect(await within(await expand()).findByText('No description or comments.')).toBeVisible();
});

it('leaves all links as text when the owner no longer resolves', async () => {
	const r = row('mentioned', 'c1');
	r.item.path = '';
	r.workspace.owner_username = '';
	api.comments.list.mockResolvedValue([comment(1, '[Read](https://example.org) [[BUG-42]]')]);
	mount(r);
	await expand();
	await screen.findByText(/Read/);
	expect(screen.queryByRole('link')).toBeNull();
});

it('keeps actions available through loading, failure and retry', async () => {
	const pending = Promise.withResolvers<never>();
	api.comments.list.mockReturnValueOnce(pending.promise).mockResolvedValue([comment(1)]);
	mount(row('mentioned', 'c1'));
	const panel = await expand();
	expect(panel).toHaveTextContent(/Loading/);
	pending.reject(new Error('private details'));
	const retry = await within(panel).findByRole('button', { name: 'Try again' });
	expect(panel).not.toHaveTextContent('private details');
	expect(screen.getByRole('button', { name: 'Dismiss' })).toBeEnabled();
	await fireEvent.click(retry);
	await within(panel).findByText('Comment 1');
});

it.each(['collapse', 'replacement', 'account change'])('discards a late response after %s', async edge => {
	const pending = Promise.withResolvers<unknown>();
	api.comments.list.mockReturnValueOnce(pending.promise).mockResolvedValue([comment(1, 'Fresh')]);
	const r = row('mentioned', 'c1');
	const { rerender } = mount(r);
	await expand();
	if (edge === 'collapse') await fireEvent.click(toggle());
	if (edge === 'replacement') await rerender({ row: { ...r, item: { ...r.item, ref: 'TASK-8' } } });
	if (edge === 'account change') {
		api.auth.session.mockResolvedValue({ authenticated: true, user: { id: 'other', username: 'other' } });
		await authStore.load();
	}
	pending.resolve([comment(1, 'Stale')]);
	await tick();
	expect(screen.queryByText('Stale')).toBeNull();
	const button = screen.getByRole('button', { name: /context.*TASK-/i });
	expect(button).toHaveAttribute('aria-expanded', 'false');
	await fireEvent.click(button);
	expect(await screen.findByText('Fresh')).toBeVisible();
	expect(api.comments.list).toHaveBeenCalledTimes(2);
});

it('refreshes open context on seq, because or why changes, deferring a closed refresh until expand', async () => {
	const r = row('mentioned', 'c1');
	api.comments.list.mockResolvedValue([comment(1), comment(2)]);
	const { rerender } = mount(r);
	await expand();
	await screen.findByText('Comment 1');
	await rerender({ row: { ...r, why: { ...r.why } } });
	expect(api.comments.list).toHaveBeenCalledTimes(1);
	const updated = { ...r, item: { ...r.item, seq: 3 } };
	await rerender({ row: updated });
	expect(api.comments.list).toHaveBeenCalledTimes(2);
	const added = { ...updated, because: [mention(2)] };
	await rerender({ row: added });
	await screen.findByText('Comment 2');
	expect(api.comments.list).toHaveBeenCalledTimes(3);
	await rerender({ row: { ...added, why: { ...r.why, comment_id: 'c2' } } });
	expect(api.comments.list).toHaveBeenCalledTimes(4);
	await fireEvent.click(toggle());
	await rerender({ row: r });
	expect(api.comments.list).toHaveBeenCalledTimes(4);
	await expand();
	expect(api.comments.list).toHaveBeenCalledTimes(5);
});

it.each(['success', 'failure'])('keeps open context until a reload answers with %s', async outcome => {
	const pending = Promise.withResolvers<unknown>();
	api.comments.list.mockResolvedValueOnce([comment(1, 'Original')])
		.mockReturnValueOnce(pending.promise)
		.mockResolvedValue([comment(1, 'Updated')]);
	const r = row('mentioned', 'c1');
	const { rerender } = mount(r);
	const panel = await expand();
	await within(panel).findByText('Original');
	await rerender({ row: { ...r, item: { ...r.item, seq: 3 } } });
	expect.soft(panel).toHaveTextContent('Original');
	expect.soft(within(panel).queryByRole('status')).toBeNull();

	if (outcome === 'failure') {
		pending.reject(new Error('offline'));
		expect(await within(panel).findByRole('alert')).toHaveTextContent('Couldn’t load context.');
		expect(panel).not.toHaveTextContent('Original');
		await fireEvent.click(within(panel).getByRole('button', { name: 'Try again' }));
	} else {
		pending.resolve([comment(1, 'Updated')]);
	}
	expect(await within(panel).findByText('Updated')).toBeVisible();
	expect(panel).not.toHaveTextContent('Original');
});

function observePreview() {
	let resize: (height: number) => void;
	vi.stubGlobal('ResizeObserver', class {
		constructor(callback: ResizeObserverCallback) {
			resize = height => callback([{ contentRect: { height } } as ResizeObserverEntry], this as unknown as ResizeObserver);
		}
		observe() {}
		disconnect() {}
	});
	return (height: number) => resize(height);
}

it.each(['pointer', 'keyboard'])('only expands a clipped preview for keyboard focus (%s)', async input => {
	const resize = observePreview();
	api.comments.list.mockResolvedValue([comment(1, '@mara [Read](/needs)')]);
	mount(row('mentioned', 'c1'));
	const panel = await expand();
	const link = await within(panel).findByRole('link', { name: 'Read' });
	resize(480);
	await tick();
	const button = within(panel).getByRole('button', { name: 'Show all' });
	// jsdom doesn't distinguish input modalities for :focus-visible.
	const matches = link.matches.bind(link);
	vi.spyOn(link, 'matches').mockImplementation(selector =>
		selector === ':focus-visible' ? input === 'keyboard' : matches(selector));
	link.focus();
	await tick();
	expect(link).toHaveFocus();
	expect(button).toHaveAttribute('aria-expanded', String(input === 'keyboard'));
});

it('aims at a mention inside a table cell', async () => {
	const resize = observePreview();
	api.comments.list.mockResolvedValue([comment(1, '| Who |\n|---|\n| @mara |')]);
	mount(row('mentioned', 'c1'));
	const panel = await expand();
	const mark = (await within(panel).findByText('@mara')).closest('mark')!;
	const prose = panel.querySelector<HTMLElement>('.prose')!;
	// A cell is the mark's offsetParent, so offsetTop would read 0 here.
	expect(mark.closest('td')).not.toBeNull();
	vi.spyOn(prose, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 100, 300, 480));
	vi.spyOn(mark, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 344, 40, 20));
	resize(480);
	await tick();
	expect(prose.style.top).toBe('-200px');
});

it('only offers the text toggle while the content exceeds the preview height', async () => {
	const resize = observePreview();
	mount(row());
	await expand();
	await screen.findByText('Opening');
	expect(screen.queryByText('Show all')).toBeNull();
	resize(480);
	await tick();
	await fireEvent.click(screen.getByRole('button', { name: 'Show all' }));
	await fireEvent.click(screen.getByRole('button', { name: 'Show less' }));
	resize(30);
	await tick();
	expect(screen.queryByText('Show all')).toBeNull();
});

/** Every preview is this tall, once the returned function has run. */
function observeHeights(height: number) {
	const observers = new Set<() => void>();
	vi.stubGlobal('ResizeObserver', class {
		report: () => void;
		constructor(callback: ResizeObserverCallback) {
			this.report = () => callback([{ contentRect: { height } } as ResizeObserverEntry], this as unknown as ResizeObserver);
		}
		observe() { observers.add(this.report); }
		disconnect() { observers.delete(this.report); }
	});
	return async () => {
		for (const report of observers) report();
		await tick();
	};
}

/** TASK-5322: "Needs you" holds what is open; Home leaves it to the row. */
it('without a holder, opens, shows a preview whole and closes by itself', async () => {
	const resize = observeHeights(400);
	api.comments.list.mockResolvedValue([comment(1)]);
	mount(row('assigned'));
	const panel = await expand();
	await within(panel).findByText('Comment 1');
	await resize();
	const [body, reply] = within(panel).getAllByRole('button', { name: 'Show all' });
	await fireEvent.click(body);
	expect(body).toHaveAttribute('aria-expanded', 'true');
	expect(reply).toHaveAttribute('aria-expanded', 'false');
	await fireEvent.click(toggle());
	expect(panel).not.toBeVisible();
	await expand();
	await resize();
	expect(within(panel).getAllByRole('button', { name: 'Show all' }), 'cut again').toHaveLength(2);
});

it('with a holder, shows what it is given and reports each change by key', async () => {
	const resize = observeHeights(400);
	api.comments.list.mockResolvedValue([comment(1)]);
	const onopened = vi.fn();
	const onloaded = vi.fn();
	const actions = { ondismiss: vi.fn(), ondefer: vi.fn(), onrestore: vi.fn() };
	const { rerender } = render(NeedsRow, { row: row('assigned'), view: 'active', ...actions, opened: ['c1'], onopened, onloaded });
	expect(toggle()).toHaveAttribute('aria-expanded', 'true');
	expect(onloaded).not.toHaveBeenCalled();
	await screen.findByText('Comment 1');
	expect(onloaded).toHaveBeenCalledOnce();
	await resize();
	await fireEvent.click(screen.getByRole('button', { name: 'Show all' }));
	expect(onopened).toHaveBeenLastCalledWith(['c1', 'item']);
	await fireEvent.click(screen.getByRole('button', { name: 'Show less' }));
	expect(onopened).toHaveBeenLastCalledWith([]);
	await fireEvent.click(toggle());
	expect(onopened).toHaveBeenLastCalledWith(null);
	expect(toggle(), 'the holder decides').toHaveAttribute('aria-expanded', 'true');
	await rerender({ opened: null });
	expect(toggle()).toHaveAttribute('aria-expanded', 'false');
});

it('cuts a preview again when its text has changed, and only that one', async () => {
	const resize = observeHeights(400);
	api.comments.list.mockResolvedValue([comment(1)]);
	const r = row('assigned');
	const { rerender } = mount(r);
	const panel = await expand();
	await within(panel).findByText('Comment 1');
	await resize();
	for (const button of within(panel).getAllByRole('button', { name: 'Show all' })) await fireEvent.click(button);
	expect(within(panel).getAllByRole('button', { name: 'Show less' })).toHaveLength(2);
	api.comments.list.mockResolvedValue([comment(1, 'Edited')]);
	await rerender({ row: { ...r, item: { ...r.item, seq: 3 } } });
	await within(panel).findByText('Edited');
	await resize();
	expect(within(panel).getAllByRole('button', { name: /^Show (all|less)$/ }).map((b) => b.textContent!.trim())).toEqual(['Show less', 'Show all']);
});
