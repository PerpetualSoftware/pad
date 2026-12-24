import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { flushSync, mount, unmount, tick } from 'svelte';
import type { Comment, TimelineEntry, TimelineResponse } from '#lib/types/index.ts';

/**
 * TASK-5031: a Needs You mention link opens the item with ?comment=<id>, and
 * ItemDetail asks the comments timeline to reveal that comment. These drive
 * ItemTimeline.revealComment against a mocked timeline feed.
 */

type ListParams = { before?: string; before_id?: string; kinds?: readonly string[] } | undefined;

const calls: ListParams[] = [];
let respond: (params: ListParams) => Promise<TimelineResponse> = async () => ({ entries: [], has_more: false });

const timelineListMock = vi.fn(async (_ws: string, _slug: string, params: ListParams) => {
	calls.push(params);
	return respond(params);
});

vi.mock('#lib/api/client.ts', () => ({
	api: {
		timeline: {
			list: (ws: string, slug: string, params: ListParams) => timelineListMock(ws, slug, params)
		},
		comments: {
			create: vi.fn(),
			update: vi.fn(),
			delete: vi.fn(),
			addReaction: vi.fn(),
			removeReaction: vi.fn()
		},
		attachments: {
			downloadUrl: (ws: string, id: string) => `/api/v1/workspaces/${ws}/attachments/${id}`
		}
	}
}));

vi.mock('#lib/services/sse.svelte.ts', () => ({
	sseService: { onItemEvent: () => () => {} }
}));

vi.mock('#lib/stores/auth.svelte.ts', () => ({
	authStore: {
		userId: 'user-1',
		user: { id: 'user-1', role: 'member', username: 'alice' },
		identityFence: () => () => true,
		onIdentityChange: () => () => {}
	}
}));

vi.mock('#lib/stores/workspace.svelte.ts', () => ({
	workspaceStore: { canEditItem: () => false }
}));

vi.mock('#lib/components/CommentEditor.svelte', async () => ({
	default: (await import('./fixtures/InertCommentEditor.svelte')).default
}));

const { default: ItemTimeline } = await import('./ItemTimeline.svelte');

function comment(id: string, createdAt: string, body = 'hello', replies?: Comment[]): Comment {
	return {
		id,
		item_id: 'item-a',
		workspace_id: 'ws-1',
		author: 'bob',
		body,
		created_by: 'bob',
		source: 'web',
		created_at: createdAt,
		updated_at: createdAt,
		...(replies ? { replies } : {})
	};
}

function entry(c: Comment): TimelineEntry {
	return { id: c.id, kind: 'comment', created_at: c.created_at, actor: 'bob', source: 'web', comment: c };
}

const ts = (n: number) => new Date(Date.UTC(2026, 0, 1, 0, 0, 0) - n * 1000).toISOString().replace('.000', '');

/** A page holding one comment `p-<n>` and a cursor to page n+1. */
function page(n: number, extra: TimelineEntry[] = [], more = true): TimelineResponse {
	return {
		entries: [entry(comment(`p-${n}`, ts(n * 10))), ...extra],
		has_more: more,
		...(more ? { next_before: ts(n * 10), next_before_id: `p-${n}` } : {})
	};
}

let host: HTMLElement;
let app: Record<string, unknown> | null = null;
type Reveal = (id: string) => Promise<'found' | 'missing' | 'aborted'>;
const reveal = (id: string) => (app!.revealComment as Reveal)(id);

const props = $state({
	wsSlug: 'ws',
	username: 'dave',
	itemSlug: 'TASK-1',
	currentContent: '',
	itemId: 'item-a',
	collectionId: 'coll-1',
	hostToken: 'host-1',
	visibleKinds: ['comment'] as Array<'comment'>,
	fetchKinds: ['comment'] as readonly string[]
});

async function settle() {
	for (let i = 0; i < 8; i++) {
		await tick();
		flushSync();
	}
}

const pagingCalls = () => calls.filter((c) => c?.before);
const scrollSpy = vi.fn();

beforeEach(() => {
	host = document.createElement('div');
	document.body.appendChild(host);
	calls.length = 0;
	timelineListMock.mockClear();
	scrollSpy.mockClear();
	props.itemSlug = 'TASK-1';
	Element.prototype.scrollIntoView = scrollSpy;
});

afterEach(() => {
	if (app) unmount(app);
	app = null;
	host.remove();
});

describe('ItemTimeline.revealComment (TASK-5031)', () => {
	it('a target on page 1 is found with no further fetch, scrolled to, flashed and focused', async () => {
		respond = async () => page(1, [entry(comment('target', ts(5), 'hi @alice'))]);
		app = mount(ItemTimeline, { target: host, props }) as Record<string, unknown>;
		await settle();

		expect(await reveal('target')).toBe('found');
		expect(calls).toHaveLength(1);
		const card = host.querySelector<HTMLElement>('.comment-card.comment-flash');
		expect(card?.dataset.commentId).toBe('target');
		expect(scrollSpy).toHaveBeenCalledTimes(1);
		expect(scrollSpy.mock.contexts[0]).toBe(card);
		expect(card?.getAttribute('tabindex')).toBe('-1');
		expect(document.activeElement).toBe(card);
		// The viewer's own @mention is highlighted in the comment body.
		expect(card?.querySelector('mark.mention-self')?.textContent).toBe('@alice');
	});

	it('a reply on page 2 is found after one page, and the reply card flashes', async () => {
		respond = async (p) =>
			p?.before ? page(2, [entry(comment('parent', ts(25), 'parent', [comment('reply-x', ts(24), 'the reply')]))], false) : page(1);
		app = mount(ItemTimeline, { target: host, props }) as Record<string, unknown>;
		await settle();

		expect(await reveal('reply-x')).toBe('found');
		expect(pagingCalls()).toHaveLength(1);
		const card = host.querySelector<HTMLElement>('.reply-card.comment-flash');
		expect(card?.dataset.commentId).toBe('reply-x');
		expect(scrollSpy).toHaveBeenCalledTimes(1);
	});

	it('an exhausted feed answers missing', async () => {
		respond = async (p) => (p?.before ? page(2, [], false) : page(1));
		app = mount(ItemTimeline, { target: host, props }) as Record<string, unknown>;
		await settle();

		expect(await reveal('gone')).toBe('missing');
		expect(pagingCalls()).toHaveLength(1);
		expect(scrollSpy).not.toHaveBeenCalled();
	});

	it('an endless feed stops after 20 page fetches', async () => {
		let n = 1;
		respond = async () => page(n++);
		app = mount(ItemTimeline, { target: host, props }) as Record<string, unknown>;
		await settle();

		expect(await reveal('never')).toBe('missing');
		expect(pagingCalls()).toHaveLength(20);
	});

	it('called before the first load finishes, it waits for it and finds the target', async () => {
		let release!: () => void;
		const gate = new Promise<void>((r) => (release = r));
		respond = async () => {
			await gate;
			return page(1, [entry(comment('target', ts(5)))]);
		};
		app = mount(ItemTimeline, { target: host, props }) as Record<string, unknown>;
		const result = reveal('target');
		await settle();
		release();
		expect(await result).toBe('found');
		expect(calls).toHaveLength(1);
	});

	it('an item switch mid-search aborts', async () => {
		let release!: () => void;
		const gate = new Promise<void>((r) => (release = r));
		respond = async (p) => {
			if (p?.before) {
				await gate;
				return page(2, [entry(comment('target', ts(25)))], false);
			}
			return page(1);
		};
		app = mount(ItemTimeline, { target: host, props }) as Record<string, unknown>;
		await settle();

		const result = reveal('target');
		await settle();
		props.itemSlug = 'TASK-2';
		await settle();
		release();
		expect(await result).toBe('aborted');
		expect(scrollSpy).not.toHaveBeenCalled();
	});
});
