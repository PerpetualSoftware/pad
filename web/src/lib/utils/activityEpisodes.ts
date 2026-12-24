import type { Activity } from '#lib/types/index.ts';
import { agentNameFromMetadata } from '#lib/utils/agentActor.ts';

/**
 * Live groups the newest-first activity list by item, reorder batch, or
 * workspace. The first event for each key sets the card order and liveness.
 * Within a card, consecutive events with the same actor and action share a
 * row, even when other cards have events between them.
 */
export interface ItemCard {
	key: string;
	itemRef?: string;
	itemTitle?: string;
	itemSlug?: string;
	collectionSlug?: string;
	/** A reorder has one event per moved item and no single item to name. */
	reorder?: boolean;
	latest: Activity;
	count: number;
	actorKind: string;
	live: boolean;
	rows: ItemCardRow[];
}

export interface ItemCardRow {
	key: string;
	actorLabel: string;
	actorKind: string;
	action: string;
	count: number;
	latest: Activity;
}

export interface FoldOptions {
	liveMinutes?: number;
	now?: () => number;
}

/**
 * The fold key must distinguish "this actor" from "an actor we have no name
 * for", and the LABEL cannot do that job: an agent may legitimately send
 * `agent` in X-Pad-Agent, and a person's display name may be `cli`, so a key
 * built from the label alone silently merges a named actor with the nameless
 * ones. The name is client-supplied text, so treating it as a distinct
 * namespace rather than a value in the same one is the only version that
 * cannot collide. (Both halves matter: the user branch had the same defect
 * for a person named `cli` or `web` — CONVE-18.)
 */
function actorKeyOf(a: Activity): { key: string; label: string; kind: string } {
	if (a.actor === 'agent') {
		const name = agentNameFromMetadata(a.metadata);
		return { key: name ? `agent:named:${name}` : 'agent:anon', label: name ?? 'agent', kind: 'agent' };
	}
	if (a.actor_name) {
		return { key: `user:named:${a.actor_name}`, label: a.actor_name, kind: 'user' };
	}
	const label = a.source === 'cli' ? 'cli' : 'web';
	return { key: `user:anon:${label}`, label, kind: 'user' };
}

export function foldItemCards(activities: Activity[], opts: FoldOptions = {}): ItemCard[] {
	const liveAfter = (opts.now ?? Date.now)() - (opts.liveMinutes ?? 10) * 60_000;
	const groups = new Map<string, { card: ItemCard; lastActorKey: string }>();

	for (const a of activities) {
		const batch = reorderBatchOf(a);
		const item = a.document_id || a.item_ref;
		const key = batch ? `reorder:${batch}` : item ? `item:${item}` : 'workspace';
		const actor = actorKeyOf(a);
		let group = groups.get(key);
		if (!group) {
			const card: ItemCard = {
				key,
				...(batch ? { reorder: true } : {}),
				latest: a,
				count: 0,
				actorKind: actor.kind,
				live: Date.parse(a.created_at) > liveAfter,
				rows: []
			};
			group = { card, lastActorKey: actor.key };
			groups.set(key, group);
		}

		const { card } = group;
		card.count++;
		if (item && !batch) {
			card.itemRef ||= a.item_ref;
			card.itemTitle ||= a.item_title;
			card.itemSlug ||= a.item_slug;
			card.collectionSlug ||= a.collection_slug;
		}

		const last = card.rows.at(-1);
		if (last && group.lastActorKey === actor.key && last.action === a.action) {
			last.count++;
		} else {
			card.rows.push({
				key: a.id,
				actorLabel: actor.label,
				actorKind: actor.kind,
				action: a.action,
				count: 1,
				latest: a
			});
			group.lastActorKey = actor.key;
		}
	}

	return Array.from(groups.values(), ({ card }) => card);
}

function reorderBatchOf(a: Activity): string {
	if (a.action !== 'reordered' || !a.metadata) return '';
	try {
		const meta = JSON.parse(a.metadata) as Record<string, unknown>;
		return typeof meta.reorder_batch === 'string' ? meta.reorder_batch : '';
	} catch {
		return '';
	}
}
