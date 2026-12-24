import { describe, it, expect, vi, afterEach } from 'vitest';
import { flushSync, mount, unmount } from 'svelte';
import type { ItemDecision, ItemDecisionsResponse } from '#lib/types/index.ts';

// DecisionChips (TASK-3118): renders nothing without current answers, and a
// response for an item the page has switched away from never paints.

const pending = new Map<string, (r: ItemDecisionsResponse) => void>();
vi.mock('#lib/api/client.ts', () => ({
	api: {
		items: {
			decisions: vi.fn(
				(_ws: string, slug: string) =>
					new Promise<ItemDecisionsResponse>((resolve) => pending.set(slug, resolve))
			),
		},
	},
}));

// A real epoch behind a mock, so the fence the component captures is the one
// an identity change actually moves (BUG-3130).
const auth = vi.hoisted(() => {
	let epoch = 0;
	return {
		identityFence() {
			const captured = epoch;
			return () => epoch === captured;
		},
		changeIdentity() {
			epoch++;
		},
	};
});
vi.mock('#lib/stores/auth.svelte.ts', () => ({ authStore: auth }));

import DecisionChips from './DecisionChips.svelte';

function answer(key: string, noul: number): ItemDecision {
	return {
		id: key, item_id: 'x', question_set: 'attention', question_key: key, kind: 'noul',
		answer: { type: 'noul', noul }, confidence: null, provider: 'p', model: 'm',
		evaluated_at: '2026-09-22T00:00:00Z', current: true,
	};
}

// The one chip left (TASK-4643): a current convention break at or above .9.
function conv(ref: string, noul: number): ItemDecision {
	return { ...answer(`conv:${ref}`, noul), question_set: 'conventions' };
}

async function settle() {
	await Promise.resolve();
	await Promise.resolve();
	flushSync();
}

let cmp: ReturnType<typeof mount> | null = null;
afterEach(() => {
	if (cmp) unmount(cmp);
	cmp = null;
	pending.clear();
	document.body.innerHTML = '';
});

describe('DecisionChips', () => {
	it('TASK-3924: a conventions_comments row (the retired per-comment set) paints no chip', async () => {
		cmp = mount(DecisionChips, { target: document.body, props: { wsSlug: 'ws', itemRef: 'a', itemId: 'A' } });
		flushSync();
		pending.get('a')!({
			ref: 'A-1',
			decisions: [
				{ ...answer('conv:CONVE-2@c-1', 0.96), question_set: 'conventions_comments' },
				// Control: an item-level conventions row in the same response does paint.
				{ ...answer('conv:CONVE-9', 0.96), question_set: 'conventions' },
			],
		});
		await settle();
		const labels = [...document.querySelectorAll('.decision-chip-label')].map((e) => e.textContent);
		expect(labels).toEqual(['Possibly breaks CONVE-9']);
	});

	it('TASK-4643: a current needs_human answer at .95 paints no chip', async () => {
		cmp = mount(DecisionChips, { target: document.body, props: { wsSlug: 'ws', itemRef: 'a', itemId: 'A' } });
		flushSync();
		pending.get('a')!({
			ref: 'A-1',
			decisions: [
				answer('needs_human_decision', 0.95),
				// Control: a convention break in the same response does paint.
				{ ...answer('conv:CONVE-9', 0.96), question_set: 'conventions' },
			],
		});
		await settle();
		const labels = [...document.querySelectorAll('.decision-chip-label')].map((e) => e.textContent);
		expect(labels).toEqual(['Possibly breaks CONVE-9']);
		expect(document.body.textContent).not.toMatch(/Needs a human/);
	});

	it('renders nothing when the item has no answers', async () => {
		cmp = mount(DecisionChips, { target: document.body, props: { wsSlug: 'ws', itemRef: 'a', itemId: 'A' } });
		flushSync();
		pending.get('a')!({ ref: 'A-1', decisions: [] });
		await settle();
		expect(document.querySelector('.decision-chips')).toBeNull();
	});

	it("does not paint a switched-away item's late response", async () => {
		const props = $state({ wsSlug: 'ws', itemRef: 'a', itemId: 'A' });
		cmp = mount(DecisionChips, { target: document.body, props });
		flushSync();
		props.itemRef = 'b';
		props.itemId = 'B';
		flushSync();
		pending.get('b')!({ ref: 'B-1', decisions: [conv('CONVE-8', 0.92)] });
		await settle();
		// The counterfactual: A answers LAST, with a chip B does not have.
		pending.get('a')!({ ref: 'A-1', decisions: [conv('CONVE-9', 0.95)] });
		await settle();
		const labels = [...document.querySelectorAll('.decision-chip-label')].map((e) => e.textContent);
		expect(labels).toEqual(['Possibly breaks CONVE-8']);
	});

	it("does not paint a response issued under the previous identity (BUG-3130)", async () => {
		// Same item throughout: `latest` does not move, so only the identity
		// fence can refuse this. The answer describes what the PREVIOUS caller
		// may see.
		cmp = mount(DecisionChips, { target: document.body, props: { wsSlug: 'ws', itemRef: 'a', itemId: 'A' } });
		flushSync();
		auth.changeIdentity();
		pending.get('a')!({ ref: 'A-1', decisions: [conv('CONVE-9', 0.95)] });
		await settle();
		expect(document.querySelector('.decision-chips')).toBeNull();
	});

	it('CONTROL: the same response paints when the identity holds still', async () => {
		// Without this the leg above passes for a component that never paints.
		cmp = mount(DecisionChips, { target: document.body, props: { wsSlug: 'ws', itemRef: 'a', itemId: 'A' } });
		flushSync();
		pending.get('a')!({ ref: 'A-1', decisions: [conv('CONVE-9', 0.95)] });
		await settle();
		expect(document.querySelector('.decision-chips')).not.toBeNull();
	});

	it('TASK-3119: a convention break is a "Possibly breaks" link; a low or absent one shows nothing', async () => {
		cmp = mount(DecisionChips, { target: document.body, props: { wsSlug: 'ws', itemRef: 'a', itemId: 'A' } });
		flushSync();
		const c = (key: string, noul: number): ItemDecision => ({ ...answer(key, noul), question_set: 'conventions' });
		pending.get('a')!({ ref: 'A-1', decisions: [c('conv:CONVE-17', 0.95), c('conv:CONVE-2', 0.4)] });
		await settle();
		const links = [...document.querySelectorAll('a.convention-chip')] as HTMLAnchorElement[];
		expect(links.map((l) => l.textContent?.trim())).toEqual(['Possibly breaks CONVE-17']);
		expect(links[0].getAttribute('href')).toBe('/-/r/ws/CONVE-17');
		// /-/r/ is a server redirect: the client router must not take the click.
		expect(links[0].hasAttribute('data-sveltekit-reload')).toBe(true);
		// Nothing anywhere reads as compliance: not the text, and not the
		// title or any other attribute (the title once did).
		expect(document.body.innerHTML).not.toMatch(/complies|compliant|passes/i);
	});
});
