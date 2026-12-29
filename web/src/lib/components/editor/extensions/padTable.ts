import type { Attributes } from '@tiptap/core';
import { Table, TableCell, TableHeader } from '@tiptap/extension-table';
import type { Node } from '@tiptap/pm/model';
import type MarkdownIt from 'markdown-it';

// The editor's table. Shared by the live editor (Editor.svelte, which adds its
// copy plugin on top) and (TASK-2198) the headless materializer bundle, so
// anything that changes the SCHEMA, renderHTML or markdown serialization belongs
// here, and nothing DOM- or component-dependent may be imported into this module.
export const PAD_TABLE_OPTIONS = { resizable: true, HTMLAttributes: { class: 'table-wrapper' } };

/**
 * The library refuses a `colwidth` that is not a list of positive numbers, and a node the
 * schema refuses is deleted from the shared document, text included. Stored tables have such
 * widths (`<col width="auto">` was once read as NaN), so a cell takes any value here; the
 * table view and the column group skip a width they cannot use.
 */
function anyColwidth(attributes: Attributes = {}): Attributes {
	const { validate: _validate, ...colwidth } = attributes.colwidth ?? {};
	return { ...attributes, colwidth };
}

export const PadTableCell = TableCell.extend({
	addAttributes() {
		return anyColwidth(this.parent?.());
	},
});

export const PadTableHeader = TableHeader.extend({
	addAttributes() {
		return anyColwidth(this.parent?.());
	},
});

type Serialize = (state: TableState, node: Node, parent: Node, index: number) => void;
type TableState = {
	inTable?: boolean;
	out: string;
	nodes: Record<string, Serialize>;
	write(value: string): void;
	renderInline(node: Node): void;
	ensureNewLine(): void;
	closeBlock(node: Node): void;
};

/** Markdown has one header row, one paragraph per cell and no spans; anything else is stored as HTML. */
function fitsMarkdown(table: Node): boolean {
	return table.children.every((row, r) =>
		row.children.every(
			(cell) =>
				(cell.type.name === 'tableHeader') === (r === 0) &&
				!(cell.attrs.colspan > 1 || cell.attrs.rowspan > 1) &&
				(cell.childCount === 0 || (cell.childCount === 1 && cell.child(0).type.name === 'paragraph'))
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
 * Write a cell with every pipe in it escaped (BUG-5349). A table row is split at
 * its bare pipes before anything inside a cell is read, and the split takes one
 * backslash off each escaped pipe, whatever holds it: text, code, a link target or
 * an attachment's name. So the finished cell is escaped here, once, and the
 * serializers of those need not know they are in a table.
 */
function writeCell(state: TableState, block: Node): void {
	const start = state.out.length;
	state.renderInline(block);
	state.out = state.out.slice(0, start) + state.out.slice(start).replaceAll('|', '\\|');
}

// A start tag with its attributes, each taken whole: a quoted value may hold `<`, `>` or
// something that reads like a tag. In the text between tags a `<` is always escaped.
const START_TAG = /<([a-z][^\s/>]*)((?:\s+[^\s=>"/]+(?:="[^"]*")?)*)\s*>/gi;
const ATTRIBUTE = /(\s+)([^\s=>"/]+)((?:="[^"]*")?)/g;

/**
 * The HTML of a table as it is stored (BUG-5352). Its links get a real `href`: the editor's
 * DOM has `data-href` instead (safeLink.ts), which nothing that shows a stored body can
 * follow. A `<` or `>` in an attribute is escaped: the server's DOM writes it bare, and the
 * next load, which ends a tag at its first `>` (htmlProse.ts), would not know the table.
 */
export function storedTableHtml(html: string): string {
	return html.replace(START_TAG, (_tag: string, name: string, attributes: string) => {
		const stored = attributes.replace(ATTRIBUTE, (_whole: string, space: string, key: string, value: string) => {
			const written = name.toLowerCase() === 'a' && key === 'data-href' ? 'href' : key;
			return space + written + value.replaceAll('<', '&lt;').replaceAll('>', '&gt;');
		});
		return `<${name}${stored}>`;
	});
}

type BlockRule = Parameters<MarkdownIt['block']['ruler']['at']>[1];

// `[[TASK-5|Label]]`, up to its bare pipe. Only the ref form: any wider rule would join
// two cells that hold a `[[` and a `]]` of their own.
const LABELED_REF = /(\[\[(?:[a-z0-9][a-z0-9-]*::)?[A-Za-z][A-Za-z0-9]*-\d+)\|(?=(?:\\.|[^\]\\|])+\]\])/g;

/**
 * The cells of a row as markdown-it splits them, at bare pipes and with `\|` read as a
 * pipe, except that the pipe before the label of a `[[REF|Label]]` does not end a cell. Only a
 * link that did not resolve is still in this form, and it is stored with that pipe bare.
 */
function splitRow(line: string): string[] {
	const whole = line.trim().replace(LABELED_REF, '$1\\|');
	const cells = whole.split(/(?<!\\)\|/).map((cell) => cell.replaceAll('\\|', '|'));
	if (cells[0] === '') cells.shift();
	if (cells.at(-1) === '') cells.pop();
	return cells;
}

/** Whether the line can be the row under a table's header: only `|`, `-`, `:` and blanks, with a `-`. */
function canDelimit(line: string): boolean {
	return line.includes('-') && /^[-|: \t]+$/.test(line);
}

/**
 * markdown-it drops the cells of a row that go past its header, so a save lost their
 * text (BUG-5349). They stay in the last cell instead, with their pipes as text.
 */
function keepCells(table: BlockRule): BlockRule {
	return (state, startLine, endLine, silent) => {
		const from = state.tokens.length;
		// The rule compares the header's cells with the delimiter row's, so a label's pipe
		// is hidden from it there. Every cell is read again below, from the real text.
		// That copies the whole body, and the rule is asked about every line of a paragraph,
		// so it is done only for a line that a delimiter row can follow (BUG-5354).
		const src = state.src;
		const next = startLine + 1;
		if (next < endLine && canDelimit(src.slice(state.bMarks[next] + state.tShift[next], state.eMarks[next]))) {
			const [start, end] = [state.bMarks[startLine], state.eMarks[startLine]];
			const header = src.slice(start, end);
			const hidden = header.replace(LABELED_REF, '$1\uE000');
			if (hidden !== header) state.src = src.slice(0, start) + hidden + src.slice(end);
		}
		const found = table(state, startLine, endLine, silent);
		if (state.src !== src) state.src = src;
		if (!found) return false;
		const tokens = state.tokens.slice(from);
		const columns = tokens.filter((token) => token.type === 'th_open').length;
		let row: string[] = [];
		let column = 0;
		for (const token of tokens) {
			if (token.type === 'tr_open' && token.map) {
				const line = token.map[0];
				row = splitRow(state.src.slice(state.bMarks[line] + state.tShift[line], state.eMarks[line]));
				while (row.length > columns && !row.at(-1)?.trim()) row.pop();
				column = 0;
			}
			if (token.type === 'inline') {
				const last = ++column === columns;
				token.content = (last ? row.slice(columns - 1).join('|') : row[column - 1] ?? '').trim();
			}
		}
		return true;
	};
}

const registered = new WeakSet<MarkdownIt>();

/**
 * tiptap-markdown's table serializer, except that it asks for content where the
 * original asks for text (it left a cell holding only an image empty, BUG-5347) and
 * escapes the pipes in a cell. On load, a row longer than its header keeps its text.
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
						// It may first end the block before it and write a quote's or list's
						// prefix; neither holds a tag.
						const start = state.out.length;
						state.nodes.tableRow(state, node, parent, index);
						state.out = state.out.slice(0, start) + storedTableHtml(state.out.slice(start));
						return;
					}
					state.inTable = true;
					node.forEach((row, _offset, r) => {
						state.write('| ');
						row.forEach((cell, _cellOffset, c) => {
							if (c) state.write(' | ');
							if (cell.firstChild && hasContent(cell.firstChild)) writeCell(state, cell.firstChild);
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
				parse: {
					setup(md: MarkdownIt) {
						if (registered.has(md)) return;
						registered.add(md);
						// The ruler has no public way to read a rule by name.
						const rules = (md.block.ruler as unknown as { __rules__: Array<{ name: string; fn: BlockRule; alt: string[] }> }).__rules__;
						const table = rules.find((rule) => rule.name === 'table');
						if (table) md.block.ruler.at('table', keepCells(table.fn), { alt: table.alt });
					},
				},
			},
		};
	},
});
