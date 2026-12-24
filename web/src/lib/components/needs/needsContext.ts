import { api } from '#lib/api/client.ts';
import type { Comment, Item, NeedsRow } from '#lib/types/index.ts';

export interface Context {
	item?: Item;
	comments: Comment[];
	unavailable: boolean;
	more: boolean;
}

const LIMIT = 3;

export async function loadContext(row: NeedsRow, current: () => boolean): Promise<Context> {
	const ws = row.workspace.slug;
	const ref = row.item.ref;
	const { why } = row;
	const mentioned = why.rule === 'mentioned';
	const mentions = (row.because ?? []).filter(b => b.kind === 'mention');
	const ids = new Set<string>();
	if (mentioned) {
		if (why.comment_id) ids.add(why.comment_id);
		for (const m of mentions) if (m.comment_id) ids.add(m.comment_id);
	}

	const needsBody = !mentioned || !why.comment_id || mentions.some(m => !m.comment_id);
	const [item, list] = await Promise.all([
		needsBody ? api.items.get(ws, ref) : undefined,
		!mentioned || ids.size > 0 ? api.comments.list(ws, ref) : []
	]);
	const all = list.flatMap(c => [c, ...(c.replies ?? [])]);
	const newest = (a: Comment, b: Comment) => Date.parse(b.created_at) - Date.parse(a.created_at);
	if (!mentioned) {
		const latest = all.filter(c => !c.deleted).sort(newest)[0];
		return { item, comments: latest ? [latest] : [], unavailable: false, more: false };
	}

	const byId = new Map(all.map(c => [c.id, c]));
	const available = [...ids].map(id => byId.get(id)).filter((c): c is Comment => !!c && !c.deleted);
	const unavailable = available.length < ids.size;
	// The reason can be the oldest mention. Reserve its place before taking
	// the newest others, then display the selection newest first.
	const primary = available.find(c => c.id === why.comment_id);
	const comments = available.filter(c => c !== primary).sort(newest).slice(0, primary ? LIMIT - 1 : LIMIT);
	if (primary) comments.push(primary);
	return {
		item: item ?? (unavailable && current() ? await api.items.get(ws, ref) : undefined),
		comments: comments.sort(newest),
		unavailable,
		more: available.length > LIMIT
	};
}
