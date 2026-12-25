import { Table } from '@tiptap/extension-table';
import type { Node } from '@tiptap/pm/model';

// The editor's table. Shared by the live editor (Editor.svelte, which adds its
// copy plugin on top) and (TASK-2198) the headless materializer bundle, so
// anything that changes the SCHEMA, renderHTML or markdown serialization belongs
// here, and nothing DOM- or component-dependent may be imported into this module.
export const PAD_TABLE_OPTIONS = { resizable: true, HTMLAttributes: { class: 'table-wrapper' } };

type Serialize = (state: TableState, node: Node, parent: Node, index: number) => void;
type TableState = {
	inTable?: boolean;
	nodes: Record<string, Serialize>;
	write(value: string): void;
	renderInline(node: Node): void;
	ensureNewLine(): void;
	closeBlock(node: Node): void;
};

/** Markdown has one header row, single-block cells and no spans; anything else is stored as HTML. */
function fitsMarkdown(table: Node): boolean {
	return table.children.every((row, r) =>
		row.children.every(
			(cell) =>
				(cell.type.name === 'tableHeader') === (r === 0) &&
				!(cell.attrs.colspan > 1 || cell.attrs.rowspan > 1) &&
				cell.childCount <= 1
		)
	);
}

/** Text, or an inline node that has none of its own: an attachment image or a file chip. */
function hasContent(block: Node): boolean {
	return (
		block.textContent.trim() !== '' ||
		block.children.some((child) => child.isInline && !child.isText && child.type.name !== 'hardBreak')
	);
}

/**
 * tiptap-markdown's table serializer, except that it asks for content where the
 * original asks for text: it left a cell holding only an image empty (BUG-5347).
 */
export const PadTable = Table.extend({
	addStorage() {
		return {
			...this.parent?.(),
			markdown: {
				serialize(state: TableState, node: Node, parent: Node, index: number) {
					if (!fitsMarkdown(node)) {
						// Rows have no serializer of their own, so theirs is the library's
						// generic HTML one, which it does not export.
						state.nodes.tableRow(state, node, parent, index);
						return;
					}
					state.inTable = true;
					node.forEach((row, _offset, r) => {
						state.write('| ');
						row.forEach((cell, _cellOffset, c) => {
							if (c) state.write(' | ');
							if (cell.firstChild && hasContent(cell.firstChild)) state.renderInline(cell.firstChild);
						});
						state.write(' |');
						state.ensureNewLine();
						if (r === 0) {
							state.write(`| ${Array(row.childCount).fill('---').join(' | ')} |`);
							state.ensureNewLine();
						}
					});
					state.closeBlock(node);
					state.inTable = false;
				},
			},
		};
	},
});
