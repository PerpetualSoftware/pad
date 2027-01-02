import { itemUrlId, type Item } from '#lib/types/index.ts';

/**
 * The href of a link to `item` in the editor, or '' when one cannot be built.
 * Same shape as wikiLinksToMarkdown produces, so that a save
 * (markdownToWikiLinks) turns the link back into a wiki-link.
 */
export function itemLinkHref(item: Item, username: string, workspaceSlug: string): string {
	const collSlug = item.collection_slug ?? '';
	const idSeg = itemUrlId(item);
	const prefix = username ? `/${username}/${workspaceSlug}` : `/${workspaceSlug}`;
	return collSlug && idSeg && workspaceSlug ? `${prefix}/${collSlug}/${idSeg}` : '';
}
