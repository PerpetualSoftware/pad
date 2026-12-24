import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { cleanup, fireEvent, render } from '@testing-library/svelte';
import { tick } from 'svelte';
import type { Activity, Comment } from '#lib/types/index.ts';

const commentsListMock = vi.hoisted(() =>
	vi.fn<(ws: string, slug: string) => Promise<Comment[]>>()
);

vi.mock('#lib/api/client.ts', () => ({
	api: {
		comments: {
			list: (ws: string, ref: string) => commentsListMock(ws, ref),
		},
	},
}));

const { default: EpisodeFeed } = await import('./EpisodeFeed.svelte');

let seq = 0;
function act(minutesAgo: number, over: Partial<Activity> = {}): Activity {
	seq += 1;
	return {
		id: `a${seq}`,
		workspace_id: 'ws',
		action: 'updated',
		actor: 'agent',
		source: 'cli',
		metadata: '{}',
		created_at: new Date(Date.now() - minutesAgo * 60_000).toISOString(),
		document_id: 'item-live',
		item_ref: 'TASK-1',
		item_title: 'Live thing',
		item_slug: 'live-thing',
		collection_slug: 'tasks',
		...over,
	};
}

function comment(body: string, minutesAgo: number): Comment {
	return {
		id: `c${++seq}`,
		item_id: 'item-live',
		workspace_id: 'ws',
		author: 'agent',
		body,
		created_by: 'agent',
		source: 'cli',
		created_at: new Date(Date.now() - minutesAgo * 60_000).toISOString(),
		updated_at: new Date(Date.now() - minutesAgo * 60_000).toISOString(),
	};
}

function renderFeed(activities: Activity[]) {
	return render(EpisodeFeed, { props: { activities, wsSlug: 'ws', username: 'alice' } });
}

beforeEach(() => {
	commentsListMock.mockReset();
	commentsListMock.mockResolvedValue([]);
});
afterEach(() => cleanup());

describe('EpisodeFeed', () => {
	it('shows one card per item across actors and gaps, with the newest actor accent and time', () => {
		const person = { actor: 'user', actor_name: 'Sam' };
		const latest = act(1, { metadata: '{"agent":"wren"}' });
		const { container, getByText } = renderFeed([
			latest,
			act(2, { ...person, action: 'commented' }),
			act(120, { ...person, document_id: 'other', item_ref: 'TASK-2' }),
			act(130, { document_id: 'other', item_ref: 'TASK-2' })
		]);
		const cards = container.querySelectorAll('.episode-card');
		expect(cards).toHaveLength(2);
		expect(getByText('Happening now').closest('.feed-section')?.contains(cards[0])).toBe(true);
		expect(getByText('Earlier').closest('.feed-section')?.contains(cards[1])).toBe(true);
		expect(cards[0].classList.contains('agent')).toBe(true);
		expect(cards[1].classList.contains('agent')).toBe(false);
		expect([...cards[0].querySelectorAll('.ep-actor')].map((el) => el.textContent)).toEqual(['wren', 'Sam']);
		expect([...cards[0].querySelectorAll('.ep-verb')].map((el) => el.textContent)).toEqual(['updated', 'commented']);
		const header = cards[0].querySelector('.ep-main')!;
		expect(header.querySelector('a')?.getAttribute('href')).toBe('/alice/ws/tasks/live-thing');
		expect(header.textContent).toContain('Live thing');
		expect(header.textContent).toContain('tasks');
		expect(header.querySelector('time')?.title).toBe(new Date(latest.created_at).toLocaleString());
		expect(header.querySelector('time')?.textContent).toBe('1m ago');
	});

	it('shows the lowercase verb, count, time and only the newest changes for a collapsed row', () => {
		const action = 'field_changed';
		const { container, getByText } = renderFeed([
			act(1, { action, metadata: JSON.stringify({ changes: 'status: open → done; priority: low → high' }) }),
			act(3, { action, metadata: JSON.stringify({ changes: 'status: new → open' }) })
		]);
		expect(container.querySelectorAll('li')).toHaveLength(1);
		expect(getByText('changed')).toBeTruthy();
		expect(getByText('×2')).toBeTruthy();
		const changes = 'status: open → done, priority: low → high';
		expect(getByText(changes).title).toBe(changes);
		expect(container.textContent).not.toContain('new → open');
		expect(container.querySelector('li time')?.textContent).toBe('1m ago');
	});

	it('caps each card at five rows and preserves expansion across head refreshes', async () => {
		const events = Array.from({ length: 5 }, (_, i) => act(i + 1, { action: i % 2 ? 'created' : 'updated' }));
		const { container, queryByRole, getByRole, rerender } = renderFeed(events);
		expect(queryByRole('button')).toBeNull();

		const sixRows = [...events, act(6), act(7, { action: 'archived' })];
		await rerender({ activities: sixRows });
		const button = getByRole('button', { name: 'Show all 6' });
		expect(button.getAttribute('aria-expanded')).toBe('false');
		expect(container.querySelectorAll('li')).toHaveLength(5);
		expect(container.textContent).not.toContain('archived');
		await fireEvent.click(button);
		expect(getByRole('button', { name: 'Show fewer' }).getAttribute('aria-expanded')).toBe('true');
		expect(container.querySelectorAll('li')).toHaveLength(6);
		expect(container.textContent).toContain('archived');

		const other = sixRows.map((event) => ({ ...event, id: 'other-' + event.id, document_id: 'other' }));
		await rerender({ activities: [act(0, { action: 'moved' }), ...sixRows, ...other] });
		const cards = container.querySelectorAll('.episode-card');
		expect(cards[0].querySelectorAll('li')).toHaveLength(7);
		expect(cards[1].querySelectorAll('li')).toHaveLength(5);
		await fireEvent.click(getByRole('button', { name: 'Show fewer' }));
		expect(cards[0].querySelectorAll('li')).toHaveLength(5);
	});

	it('labels reorder and workspace cards without linking a single item', () => {
		const reorder = { action: 'reordered', metadata: '{"reorder_batch":"one"}' };
		const { getByText, queryByRole } = renderFeed([
			act(1, reorder), act(1, { ...reorder, document_id: 'other' }),
			act(2, { document_id: undefined, item_ref: undefined })
		]);
		expect(getByText('2 items')).toBeTruthy();
		expect(getByText('Workspace')).toBeTruthy();
		expect(queryByRole('link')).toBeNull();
	});

	it('isolates stamped labels and keeps the full label in the title', () => {
		const name = 'wren\u202egnimalb';
		const { getByText } = renderFeed([
			act(1, { metadata: JSON.stringify({ agent: name }) }),
			act(2, { metadata: '{"agent":"rook"}' }),
			act(3)
		]);
		const label = getByText(name);
		expect(label.tagName).toBe('BDI');
		expect(label.title).toBe(name);
		expect(getByText('rook')).toBeTruthy();
		expect(getByText('agent')).toBeTruthy();
	});

	it('shows the newest comment first line and fetches only once per card and newest event', async () => {
		commentsListMock.mockResolvedValue([comment('older note', 30), comment('Ready\nhidden', 2)]);
		const events = [act(1), act(120, { document_id: 'earlier' })];
		const { findByText, rerender } = renderFeed(events);
		await findByText('latest: Ready');
		await rerender({ activities: [...events, act(130)] });
		expect(commentsListMock).toHaveBeenCalledTimes(1);
		expect(commentsListMock).toHaveBeenCalledWith('ws', 'item-live');
		await rerender({ activities: [act(0), ...events] });
		expect(commentsListMock).toHaveBeenCalledTimes(2);
	});

	it('keeps the checkpoint visible while a newer event’s request is pending', async () => {
		commentsListMock
			.mockResolvedValueOnce([comment('Ready', 2)])
			.mockReturnValueOnce(new Promise<Comment[]>(() => {}));
		const event = act(1);
		const { findByText, getByText, rerender } = renderFeed([event]);
		await findByText('latest: Ready');

		await rerender({ activities: [act(0), event] });
		expect(commentsListMock).toHaveBeenCalledTimes(2);
		expect(getByText('latest: Ready')).toBeTruthy();
	});

	it('ignores an older checkpoint response that arrives after the newer one', async () => {
		const older = Promise.withResolvers<Comment[]>();
		commentsListMock
			.mockReturnValueOnce(older.promise)
			.mockResolvedValueOnce([comment('Done', 0)]);
		const event = act(1);
		const { findByText, getByText, rerender } = renderFeed([event]);
		await rerender({ activities: [act(0), event] });
		await findByText('latest: Done');

		older.resolve([comment('In progress', 1)]);
		await tick();
		expect(getByText('latest: Done')).toBeTruthy();
	});

	it('requests checkpoints for the first four live cards with slugs', () => {
		renderFeed([
			act(0, { item_slug: undefined }),
			...Array.from({ length: 5 }, (_, i) => act(i + 1, { document_id: 'item-' + i }))
		]);
		expect(commentsListMock.mock.calls.map(([, id]) => id)).toEqual(['item-0', 'item-1', 'item-2', 'item-3']);
	});
});
