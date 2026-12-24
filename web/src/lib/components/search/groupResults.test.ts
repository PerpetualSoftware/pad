import { describe, expect, it } from 'vitest';
import type { Collection, Item, SearchResult } from '#lib/types/index.ts';
import type { PaletteResult } from './groupResults';
import {
	matchMarker,
	reselectAfterAppend,
	resultAnnouncement,
	workspaceLabel,
	collectionChipLabel,
	localStatusFactor,
	localIsTerminal,
	sortLocalResults,
	numberGroup,
	touchLabel,
} from './groupResults';
import { parseGoToTarget } from '#lib/stores/localSearch.svelte.ts';

function hit(id: string, collection_slug: string, extra?: Partial<Item>): PaletteResult {
	return {
		item: { id, collection_slug, fields: '{}', updated_at: '2026-10-01T00:00:00Z', ...extra } as SearchResult['item'],
		snippet: '',
		rank: 0,
	};
}

function makeCollection(slug: string, schema?: object, settings?: object): Collection {
	return {
		id: `col-${slug}`,
		workspace_id: 'ws-1',
		name: slug,
		slug,
		icon: '📋',
		description: '',
		schema: JSON.stringify(schema ?? { fields: [] }),
		settings: JSON.stringify(settings ?? {}),
		sort_order: 0,
		is_default: false,
		is_system: false,
		created_at: '2026-01-01T00:00:00Z',
		updated_at: '2026-01-01T00:00:00Z',
		prefix: 'TASK',
	};
}

// TASK-2234: an append can shift rows; the selection follows the item, not the index.
describe('reselectAfterAppend (TASK-2234)', () => {
	const a1 = hit('a1', 'a');
	const b1 = hit('b1', 'b');
	const a2 = hit('a2', 'a');

	it('keeps the selected item selected when an appended row lands above it', () => {
		const before = [a1, b1];
		const after = [a1, a2, b1];
		expect(reselectAfterAppend(before, after, 1)).toBe(2);
	});

	it('leaves no selection as none, and an unmoved selection where it was', () => {
		const before = [a1, b1];
		const after = [a1, b1, a2];
		expect(reselectAfterAppend(before, after, -1)).toBe(-1);
		expect(reselectAfterAppend(before, after, 0)).toBe(0);
	});
});

// TASK-2234: a body-only term has a local total of 0 while the
// content search runs; announcing "0 results" then would be false.
describe('resultAnnouncement (TASK-2234)', () => {
	it('says nothing while either search is still running', () => {
		expect(resultAnnouncement('quokka', true, false, 0)).toBe('');
		expect(resultAnnouncement('quokka', false, true, 0)).toBe('');
	});

	it('counts once both have answered, and says nothing for an empty query', () => {
		expect(resultAnnouncement('quokka', false, false, 1)).toBe('1 result');
		expect(resultAnnouncement('quokka', false, false, 3)).toBe('3 results');
		expect(resultAnnouncement('  ', false, false, 0)).toBe('');
	});
});

describe('matchMarker', () => {
	it('labels a comment match and no other source', () => {
		expect(matchMarker({ matched_in: 'comment' })).toBe('in comment');
		const others: SearchResult['matched_in'][] = ['title', 'content', 'tags', 'ref'];
		for (const matched_in of others) expect(matchMarker({ matched_in })).toBe('');
	});

	it('labels a note and a decision match', () => {
		expect(matchMarker({ matched_in: 'note' })).toBe('in note');
		expect(matchMarker({ matched_in: 'decision' })).toBe('in decision');
	});

	it('gives no label to a locally built row, which names no source', () => {
		expect(matchMarker(hit('a', 'tasks'))).toBe('');
	});
});

describe('workspaceLabel', () => {
	it('returns null when workspace is absent', () => {
		expect(workspaceLabel({}, 'alpha', false)).toBeNull();
		expect(workspaceLabel({}, 'alpha', true)).toBeNull();
	});

	it('hides the current workspace unless allMode is true', () => {
		const r = { workspace: { slug: 'alpha', name: 'Alpha' } };
		expect(workspaceLabel(r, 'alpha', false)).toBeNull();
		expect(workspaceLabel(r, 'alpha', true)).toBe('Alpha');
	});

	it('shows another workspace in both modes, preferring name over slug', () => {
		const named = { workspace: { slug: 'beta', name: 'Beta' } };
		expect(workspaceLabel(named, 'alpha', false)).toBe('Beta');
		expect(workspaceLabel(named, 'alpha', true)).toBe('Beta');
	});

	it('falls back to slug when name is absent or empty', () => {
		expect(workspaceLabel({ workspace: { slug: 'beta' } }, 'alpha', false)).toBe('beta');
		expect(workspaceLabel({ workspace: { slug: 'alpha', name: '' } }, 'alpha', true)).toBe('alpha');
	});
});

describe('collectionChipLabel', () => {
	it('uses collection_name from the first matching result', () => {
		const results = [
			{ item: { collection_slug: 'bugs', collection_name: 'Bugs' } },
			{ item: { collection_slug: 'tasks', collection_name: 'Alpha Tasks' } },
			{ item: { collection_slug: 'tasks', collection_name: 'Beta Tasks' } },
		];
		expect(collectionChipLabel('tasks', results)).toBe('Alpha Tasks');
		expect(collectionChipLabel('bugs', results)).toBe('Bugs');
	});

	it('falls back to the slug when no matching result carries a name', () => {
		const results = [{ item: { collection_slug: 'tasks' } }];
		expect(collectionChipLabel('tasks', results)).toBe('tasks');
		expect(collectionChipLabel('docs', results)).toBe('docs');
	});
});

describe('localStatusFactor', () => {
	const defaultTasks = makeCollection('tasks', {
		fields: [{ key: 'status', label: 'Status', type: 'select', options: ['open', 'done', 'cancelled'] }],
	});
	const customTasks = makeCollection('custom', {
		fields: [
			{
				key: 'stage',
				label: 'Stage',
				type: 'select',
				options: ['queued', 'shipped', 'scrapped'],
				terminal_options: ['shipped', 'scrapped'],
				abandoned_options: ['scrapped'],
			},
		],
	}, { board_group_by: 'stage' });
	const collections = [defaultTasks, customTasks];

	it('returns 0.35 for an abandoned status', () => {
		const item = { collection_slug: 'tasks', fields: JSON.stringify({ status: 'cancelled' }) } as Item;
		expect(localStatusFactor(item, collections)).toBe(0.35);
		const customItem = { collection_slug: 'custom', fields: JSON.stringify({ stage: 'scrapped' }) } as Item;
		expect(localStatusFactor(customItem, collections)).toBe(0.35);
	});

	it('returns 0.6 for a terminal non-abandoned status', () => {
		const item = { collection_slug: 'tasks', fields: JSON.stringify({ status: 'done' }) } as Item;
		expect(localStatusFactor(item, collections)).toBe(0.6);
		const customItem = { collection_slug: 'custom', fields: JSON.stringify({ stage: 'shipped' }) } as Item;
		expect(localStatusFactor(customItem, collections)).toBe(0.6);
	});

	it('returns 1 for an open status', () => {
		const openItem = { collection_slug: 'tasks', fields: JSON.stringify({ status: 'open' }) } as Item;
		expect(localStatusFactor(openItem, collections)).toBe(1);
	});

	it('judges an unknown collection by status and the default words', () => {
		const unknown = (fields: object) => ({ collection_slug: 'unknown', fields: JSON.stringify(fields) }) as Item;
		expect(localStatusFactor(unknown({ status: 'done' }), collections)).toBe(0.6);
		expect(localStatusFactor(unknown({ status: 'cancelled' }), collections)).toBe(0.35);
		expect(localStatusFactor(unknown({ status: 'open' }), collections)).toBe(1);
		expect(localStatusFactor(unknown({}), collections)).toBe(1);
	});
});

describe('sortLocalResults', () => {
	it('ranks higher score first in relevance mode, and newest updated_at first in updated_at mode', () => {
		const olderOpen = { ...hit('i-open', 'tasks', { updated_at: '2026-10-01T00:00:00Z' }), rank: 10 };
		const newerDone = { ...hit('i-done', 'tasks', { updated_at: '2026-10-20T00:00:00Z' }), rank: 6 };
		expect(sortLocalResults([newerDone, olderOpen], 'relevance').map((r) => r.item.id)).toEqual(['i-open', 'i-done']);
		expect(sortLocalResults([olderOpen, newerDone], 'updated_at').map((r) => r.item.id)).toEqual(['i-done', 'i-open']);
	});
});

// TASK-5099: a bare number or a ref names one item per workspace (per prefix);
// the group orders them by what YOU did last, then by the server's order.
describe('numberGroup and touchLabel (TASK-5099)', () => {
	function refHit(id: string, ws: string, prefix: string, n: number, extra: Partial<PaletteResult> = {}): PaletteResult {
		return {
			item: {
				id,
				collection_slug: prefix.toLowerCase(),
				collection_prefix: prefix,
				item_number: n,
				fields: '{}',
				updated_at: '2026-12-05T00:00:00Z',
			} as SearchResult['item'],
			snippet: '',
			rank: 1000000,
			matched_in: 'ref',
			workspace: { slug: ws, name: ws, owner_username: 'dave' },
			...extra,
		};
	}

	function recency(viewed: Record<string, number>, touched: Record<string, number>, written: Record<string, number> = {}) {
		return {
			viewedAt: (id: string) => viewed[id] ?? null,
			touchedAt: (ws: string) => touched[ws] ?? null,
			writtenAt: (ws: string) => written[ws] ?? null,
		};
	}

	const ids = (rows: PaletteResult[]) => rows.map((r) => r.item.id);

	it('orders viewed items first, then touched workspaces, then server order', () => {
		const server = [
			refHit('s1', 'w1', 'TASK', 260),
			refHit('s2', 'w2', 'TASK', 260),
			refHit('s3', 'w3', 'BUG', 260),
			refHit('s4', 'w4', 'TASK', 260),
			refHit('s5', 'w5', 'DOC', 260),
		];
		const rec = recency({ s4: 100, s5: 200 }, { w3: 50, w2: 80, w4: 100, w5: 200 });
		expect(ids(numberGroup(server, parseGoToTarget('260'), rec))).toEqual(['s5', 's4', 's2', 's3', 's1']);
	});

	it('keeps server order on ties and among untouched rows', () => {
		const server = [
			refHit('a', 'w1', 'TASK', 7),
			refHit('b', 'w2', 'TASK', 7),
			refHit('c', 'w3', 'TASK', 7),
			refHit('d', 'w4', 'TASK', 7),
		];
		const rec = recency({}, { w2: 10, w3: 10 });
		expect(ids(numberGroup(server, parseGoToTarget('7'), rec))).toEqual(['b', 'c', 'a', 'd']);
		expect(ids(numberGroup(server, parseGoToTarget('7'), recency({}, {})))).toEqual(['a', 'b', 'c', 'd']);
	});

	it('keeps only direct ref hits', () => {
		const server = [
			refHit('r', 'w1', 'TASK', 5),
			refHit('t', 'w2', 'TASK', 5, { matched_in: 'title', rank: 3 }),
			{ ...refHit('local', 'w3', 'TASK', 5), matched_in: undefined },
		];
		expect(ids(numberGroup(server, parseGoToTarget('5'), recency({}, {})))).toEqual(['r']);
	});

	it('a ref target keeps only rows with that prefix, case-insensitively', () => {
		const server = [
			refHit('t1', 'w1', 'TASK', 260),
			refHit('b1', 'w2', 'BUG', 260),
			refHit('t2', 'w3', 'Task', 260),
		];
		expect(ids(numberGroup(server, parseGoToTarget('task-260'), recency({}, {})))).toEqual(['t1', 't2']);
		expect(ids(numberGroup(server, parseGoToTarget('BUG-260'), recency({}, {})))).toEqual(['b1']);
	});

	it('a non-number query gives an empty group', () => {
		const server = [refHit('t1', 'w1', 'TASK', 260)];
		expect(numberGroup(server, parseGoToTarget('login bug'), recency({ t1: 1 }, {}))).toEqual([]);
		expect(numberGroup(server, null, recency({ t1: 1 }, {}))).toEqual([]);
	});

	it('touchLabel names the signal that ordered the row', () => {
		const now = Date.parse('2026-12-10T12:00:00Z');
		const h = (n: number) => now - n * 3600000;
		const row = refHit('x', 'w1', 'TASK', 1);
		expect(touchLabel(row, recency({ x: h(2) }, { w1: h(1) }), now)).toEqual({ kind: 'viewed', at: h(2), text: 'viewed 2h ago' });
		expect(touchLabel(row, recency({}, { w1: h(72) }, { w1: h(72) }), now)).toEqual({ kind: 'edited', at: h(72), text: 'you edited 3d ago' });
		expect(touchLabel(row, recency({}, { w1: h(5) }, { w1: h(30) }), now)).toEqual({ kind: 'visited', at: h(5), text: 'you were here 5h ago' });
		expect(touchLabel(row, recency({}, {}), now)).toEqual({ kind: 'updated', at: Date.parse('2026-12-05T00:00:00Z'), text: 'updated 5d ago' });
		const noDate = refHit('y', 'w9', 'TASK', 1);
		noDate.item.updated_at = '';
		expect(touchLabel(noDate, recency({}, {}), now)).toBeNull();
	});
});

// TASK-5111: the client mirror of the server's non_terminal rule, for the
// local-index and offline paths. Matched by collection_id, with the server's
// fallbacks.
describe('localIsTerminal', () => {
	const tasks = makeCollection('tasks', {
		fields: [{ key: 'status', label: 'Status', type: 'select', options: ['open', 'done', 'cancelled'], terminal_options: ['done', 'cancelled'] }],
	});
	const launches = makeCollection('launches', {
		fields: [{ key: 'status', label: 'Status', type: 'select', options: ['planned', 'done', 'shipped'], terminal_options: ['shipped'] }],
	});
	const staged = makeCollection('staged', {
		fields: [
			{ key: 'status', label: 'Status', type: 'select', options: ['x'] },
			{ key: 'stage', label: 'Stage', type: 'select', options: ['queued', 'shipped'], terminal_options: ['shipped'] },
		],
	}, { board_group_by: 'stage' });
	const notes = makeCollection('notes', { fields: [{ key: 'topic', label: 'Topic', type: 'text' }] });
	const collections = [tasks, launches, staged, notes];
	const item = (collection_id: string, fields: object) =>
		({ collection_id, fields: JSON.stringify(fields) }) as Pick<Item, 'collection_id' | 'fields'>;

	it('uses each collection\'s own terminal words', () => {
		expect(localIsTerminal(item(tasks.id, { status: 'done' }), collections)).toBe(true);
		expect(localIsTerminal(item(tasks.id, { status: 'open' }), collections)).toBe(false);
		expect(localIsTerminal(item(launches.id, { status: 'shipped' }), collections)).toBe(true);
		expect(localIsTerminal(item(launches.id, { status: 'done' }), collections)).toBe(false);
	});

	it('compares case-insensitively', () => {
		expect(localIsTerminal(item(launches.id, { status: 'SHIPPED' }), collections)).toBe(true);
	});

	it('reads a board_group_by done field', () => {
		expect(localIsTerminal(item(staged.id, { stage: 'shipped', status: 'x' }), collections)).toBe(true);
		expect(localIsTerminal(item(staged.id, { stage: 'queued', status: 'done' }), collections)).toBe(false);
	});

	it('a collection with no status field: no value is open', () => {
		expect(localIsTerminal(item(notes.id, { topic: 'birds' }), collections)).toBe(false);
	});

	it('an unknown collection falls back to status and the defaults', () => {
		expect(localIsTerminal(item('col-elsewhere', { status: 'done' }), collections)).toBe(true);
		expect(localIsTerminal(item('col-elsewhere', { status: 'shipped' }), collections)).toBe(false);
	});

	it('a non-string value is not terminal', () => {
		expect(localIsTerminal(item(tasks.id, { status: 3 }), collections)).toBe(false);
	});
});
