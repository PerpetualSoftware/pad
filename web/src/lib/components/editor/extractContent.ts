// The markdown of a range of the document, for an item extracted from it (BUG-5521).
// Reads the document only: no transaction, and the live editor is not changed.
import type { Editor } from '@tiptap/core';
import { Fragment, type Node } from '@tiptap/pm/model';
import type { Item } from '#lib/types/index.ts';
import { cleanBrokenLinks, markdownToWikiLinks, unescapeDocLinks } from '#lib/utils/markdown.ts';

const isItem = (node: Node | null | undefined) =>
	node?.type.name === 'listItem' || node?.type.name === 'taskItem';

/** One textblock of text without marks: nothing in it that plain text would lose. */
export function isPlainRange(doc: Node, from: number, to: number): boolean {
	const $from = doc.resolve(from);
	const block = $from.parent;
	if (!block.isTextblock || block.type.spec.code || !$from.sameParent(doc.resolve(to))) return false;
	let plain = true;
	doc.nodesBetween(from, to, (node) => {
		if (node.isInline && (!node.isText || node.marks.length > 0)) plain = false;
	});
	return plain;
}

/**
 * The markdown between `from` and `to`, as a save would store it. `index` is the
 * workspace's link index. Falls back to plain text, so the text is never lost.
 */
export function rangeToMarkdown(editor: Editor, doc: Node, from: number, to: number, index: Item[]): string {
	const serializer = (
		editor.storage as { markdown?: { serializer?: { serialize(content: Node): string } } }
	).markdown?.serializer;
	const plainText = () => doc.textBetween(from, to, '\n\n').trim();
	if (!serializer) return plainText();
	let markdown: string;
	try {
		markdown = serializer.serialize(doc.copy(Fragment.from(rangeBlocks(doc, from, to))));
	} catch {
		return plainText();
	}
	// The steps of a save, in its order.
	markdown = unescapeDocLinks(markdown);
	if (index.length > 0) markdown = markdownToWikiLinks(markdown, index);
	return cleanBrokenLinks(markdown).trim();
}

/** The range as blocks that can stand at the top of a document. */
function rangeBlocks(doc: Node, from: number, to: number): Node[] {
	const $from = doc.resolve(from);
	const block = $from.parent;
	if (block.isTextblock && $from.sameParent(doc.resolve(to))) {
		const part = block.cut($from.parentOffset, $from.parentOffset + to - from);
		// A phrase of a heading is not a heading, but part of a code block is code.
		return [block.type.spec.code ? part : doc.type.schema.nodes.paragraph.create(null, part.content)];
	}

	let depth = $from.sharedDepth(to);
	const start = $from.start(depth);
	const shared = cutChildren($from.node(depth), from - start, to - start);
	// An item's own line together with its nested list is several items.
	if (isItem($from.node(depth)) && $from.index(depth) === 0 && shared.some((node) => isItem(node.firstChild))) depth--;
	// Items need their list, and cells and rows their table.
	while (depth > 0 && !doc.type.contentMatch.matchType($from.node(depth).child($from.index(depth)).type)) depth--;
	return cutChildren($from.node(depth), from - $from.start(depth), to - $from.start(depth));
}

/**
 * The children of `parent` cut to a range of its content. Unlike `Node.cut`, it leaves out
 * blocks the range only touches the edge of, keeps the columns of a table, and does not
 * leave an item whose own line is outside the range as an empty one around the rest.
 */
function cutChildren(parent: Node, from: number, to: number): Node[] {
	const kept: Node[] = [];
	let found = false;
	parent.forEach((child, offset) => {
		const end = offset + child.nodeSize;
		let parts: Node[] = [];
		if (from <= offset && end <= to) {
			parts = [child];
		} else if (end > from && offset < to && !child.isLeaf) {
			const [innerFrom, innerTo] = [Math.max(0, from - offset - 1), Math.min(child.content.size, to - offset - 1)];
			if (child.isTextblock) {
				if (innerFrom < innerTo) parts = [child.cut(innerFrom, innerTo)];
			} else {
				const inside = cutChildren(child, innerFrom, innerTo);
				if (isItem(child) && inside[0]?.type.name !== 'paragraph') {
					parts = inside;
				} else if (isItem(child.firstChild)) {
					const items = inside.filter((node) => isItem(node));
					parts = inside.filter((node) => !isItem(node));
					if (items.length > 0) parts.push(child.copy(Fragment.from(items)));
				} else if (inside.length > 0) {
					parts = [child.copy(Fragment.from(inside))];
				}
			}
		}
		if (parts.length > 0) found = true;
		else if (parent.type.name === 'tableRow') parts = [child.type.createAndFill(child.attrs) ?? child.copy()];
		kept.push(...parts);
	});
	return found ? kept : [];
}
