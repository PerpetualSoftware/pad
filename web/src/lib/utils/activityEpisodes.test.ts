import { describe, it, expect } from 'vitest';
import { foldItemCards } from './activityEpisodes';
import type { Activity } from '#lib/types/index.ts';

// Fixed clock: all tests measure liveness against this instant.
const NOW = new Date('2026-08-24T12:00:00Z').getTime();
const now = () => NOW;

let seq = 0;
function act(minutesAgo: number, over: Partial<Activity> = {}): Activity {
	seq += 1;
	return {
		id: `a${seq}`,
		workspace_id: 'ws',
		action: 'updated',
		actor: 'agent',
		source: 'cli',
		metadata: '{"agent":"claude-code"}',
		created_at: new Date(NOW - minutesAgo * 60_000).toISOString(),
		document_id: 'item-1',
		item_ref: 'BUG-1',
		item_title: 'One',
		item_slug: 'one',
		collection_slug: 'bugs',
		...over
	};
}

describe('foldItemCards', () => {
	it('keeps actor changes in order on one card, including a return to the first actor', () => {
		const latest = act(1);
		const middle = act(2, { actor: 'user', actor_name: 'Sam' });
		const oldest = act(3);
		const cards = foldItemCards([latest, middle, oldest], { now });

		expect(cards).toHaveLength(1);
		expect(cards[0]).toMatchObject({ key: 'item:item-1', count: 3, latest, actorKind: 'agent' });
		expect(cards[0].rows).toMatchObject([
			{ actorLabel: 'claude-code', actorKind: 'agent', latest },
			{ actorLabel: 'Sam', actorKind: 'user', latest: middle },
			{ actorLabel: 'claude-code', actorKind: 'agent', latest: oldest }
		]);
	});

	it('orders cards by newest event and collapses runs within each item across gaps and other items', () => {
		const latest = act(1);
		const other = act(3, { document_id: undefined, item_ref: 'BUG-2' });
		const cards = foldItemCards([
			latest, other, act(121), act(122, { action: 'commented' }), act(123)
		], { now });

		expect(cards.map((card) => card.key)).toEqual(['item:item-1', 'item:BUG-2']);
		expect(cards[0].rows).toMatchObject([
			{ key: latest.id, latest, action: 'updated', count: 2 },
			{ action: 'commented', count: 1 },
			{ action: 'updated', count: 1 }
		]);
	});

	it('keeps a stable card key after loading older events and refreshing the head', () => {
		const event = act(5);
		const [card] = foldItemCards([event], { now });
		for (const activities of [[event, act(125)], [act(1), event]]) {
			const cards = foldItemCards(activities, { now });
			expect(cards).toHaveLength(1);
			expect(cards[0].key).toBe(card.key);
		}
	});

	it('distinguishes named actors from identical fallback labels', () => {
		const [card] = foldItemCards([
			act(1, { metadata: '{"agent":"agent"}' }),
			act(2, { metadata: '{}' }),
			act(3, { actor: 'user', actor_name: 'cli' }),
			act(4, { actor: 'user' }),
			act(5, { actor: 'user', source: 'web' })
		], { now });
		expect(card.rows.map((row) => row.actorLabel)).toEqual(['agent', 'agent', 'cli', 'cli', 'web']);
	});

	it('uses the first non-empty value of each item field', () => {
		const [card] = foldItemCards([
			act(1, { item_title: undefined, item_ref: '', item_slug: 'new-slug' }),
			act(2, { collection_slug: 'other' })
		], { now });
		expect(card).toMatchObject({
			itemTitle: 'One', itemRef: 'BUG-1', itemSlug: 'new-slug', collectionSlug: 'bugs'
		});
	});

	it('measures liveness from the newest event against the configured clock and window', () => {
		const events = [act(9), act(11, { document_id: 'other' }), act(90)];
		expect(foldItemCards(events, { now }).map((card) => card.live)).toEqual([true, false]);
		expect(foldItemCards(events, { now, liveMinutes: 5 })[0].live).toBe(false);
	});

	it('groups itemless events into one workspace card and tolerates malformed metadata', () => {
		const workspace = { document_id: undefined, item_ref: undefined, metadata: 'invalid' };
		const cards = foldItemCards([act(1, workspace), act(2, { ...workspace, actor: 'user' })], { now });
		expect(cards).toMatchObject([{ key: 'workspace', count: 2 }]);
		expect(cards[0].rows[0].actorLabel).toBe('agent');
		expect(cards[0].itemSlug).toBeUndefined();
	});

	it('counts moved items per batch separately from ordinary item events', () => {
		const reorder = (document_id: string, batch: string) =>
			act(1, { document_id, action: 'reordered', metadata: JSON.stringify({ reorder_batch: batch }) });
		const cards = foldItemCards([
			reorder('item-1', 'a'), reorder('item-2', 'a'), reorder('item-1', 'b'), act(2)
		], { now });
		expect(cards).toMatchObject([
			{ key: 'reorder:a', reorder: true, count: 2 },
			{ key: 'reorder:b', reorder: true, count: 1 },
			{ key: 'item:item-1', count: 1 }
		]);
		expect(cards[0].itemRef).toBeUndefined();
		expect(cards[0].itemTitle).toBeUndefined();
		expect(cards[0].itemSlug).toBeUndefined();
		expect(cards[0].collectionSlug).toBeUndefined();
	});
});
