/**
 * Angle-bracketed prose survives the editor (BUG-3557).
 *
 * The editor reads markdown through markdown-it with `html: true`, so any
 * `<Name …>` in a body is passed to the browser as a tag. A tag the schema has
 * no rule for is discarded by ProseMirror's DOM parser (`the <Button>
 * component` → `the component`, `Promise<T>` → `Promise`), comments vanish,
 * and `<Table>` (HTML names are case-insensitive) becomes an empty table that
 * is then removed. The loss lands on the next flush: one keystroke, or an
 * agent's write applied by an open tab.
 *
 * Raw HTML is still needed: the editor writes some of its own nodes and marks
 * as HTML (a table with spans or multi-block cells, an HTML-only mark), and
 * those must read back. So the allowlist is the schema's own parse rules:
 *
 * - An inline tag passes through only if it is written in lower case, matches
 *   an inline node's or a mark's `parseDOM` rule (attribute conditions
 *   included), and, for a closing tag, closes one that passed. Anything else
 *   becomes literal text.
 * - An HTML block passes through only if every tag in it matches some rule;
 *   otherwise the whole block becomes an HtmlBlock, verbatim (stored as a
 *   ```html fence), so nothing in it is dropped.
 * - The checkbox the checklist plugin makes from `- [x]` passes through, so the
 *   item keeps its tick (BUG-5551).
 * - Comments become literal text: a hidden comment that is then dropped is
 *   the loss this exists to stop.
 *
 * On the way out, text escapes `<` only where it would open an inline tag this
 * parse lets through, or start an HTML block at the beginning of a line; elsewhere
 * `Promise<T>` stays `Promise<T>` instead of turning into `Promise&lt;T&gt;`.
 *
 * Both the live editor and the headless materializer (the server's recovery)
 * take their extensions from `htmlProseExtensions()`, so they parse the same.
 */

import { Extension, type Editor } from '@tiptap/core';
import Text from '@tiptap/extension-text';
import { PadHardBreak } from './padHardBreak';
import { flankingMarkExtensions } from './flankingMarks';
import type MarkdownIt from 'markdown-it';
import type { Schema } from '@tiptap/pm/model';
import blockNames from 'markdown-it/lib/common/html_blocks.mjs';

interface AttrCond {
	name: string;
	op: 'has' | '=' | '^=';
	value: string;
}

interface Rule {
	tag: string;
	conds: AttrCond[];
	inline: boolean;
}

/** Wrapper tags the DOM parser walks through without losing their content. */
const TRANSPARENT = new Set(['tbody', 'thead', 'tfoot', 'colgroup', 'col']);
const VOID = new Set(['br', 'img', 'hr', 'col', 'wbr']);
const BLOCK_NAMES = new Set<string>(blockNames as string[]);

/**
 * `tag`, `tag[attr]`, `tag[attr="v"]`, `tag[attr^="v"]`; any other selector
 * form is not understood and so never lets a tag through (it becomes text,
 * which loses nothing).
 */
function parseSelector(sel: string): { tag: string; conds: AttrCond[] } | null {
	const m = /^([a-z][a-z0-9]*)((?:\[[^\]]+\])*)$/.exec(sel.trim());
	if (!m) return null;
	const conds: AttrCond[] = [];
	const attrRe = /\[([a-zA-Z_:][-a-zA-Z0-9_:.]*)(?:(\^?=)"([^"]*)")?\]/g;
	let rest = m[2];
	let a: RegExpExecArray | null;
	while ((a = attrRe.exec(m[2])) !== null) {
		conds.push({ name: a[1].toLowerCase(), op: (a[2] as AttrCond['op']) ?? 'has', value: a[3] ?? '' });
		rest = rest.replace(a[0], '');
	}
	if (rest !== '') return null;
	return { tag: m[1], conds };
}

const rulesCache = new WeakMap<Schema, Rule[]>();

/** Every tag-based parse rule in the schema, nodes and marks. */
export function schemaTagRules(schema: Schema): Rule[] {
	const cached = rulesCache.get(schema);
	if (cached) return cached;
	const rules: Rule[] = [];
	const add = (parseDOM: unknown, inline: boolean) => {
		for (const r of (parseDOM as Array<{ tag?: string }> | undefined) ?? []) {
			if (!r.tag) continue;
			for (const sel of r.tag.split(',')) {
				const p = parseSelector(sel);
				if (p) rules.push({ ...p, inline });
			}
		}
	};
	for (const name of Object.keys(schema.nodes)) {
		const type = schema.nodes[name];
		add(type.spec.parseDOM, type.isInline);
	}
	for (const name of Object.keys(schema.marks)) add(schema.marks[name].spec.parseDOM, true);
	rulesCache.set(schema, rules);
	return rules;
}

interface Tag {
	closing: boolean;
	name: string;
	attrs: Map<string, string>;
	selfClosing: boolean;
}

const TAG_RE = /^<(\/?)([A-Za-z][A-Za-z0-9-]*)((?:\s[^<>]*?)?)\s*(\/?)>$/s;

function parseTag(src: string): Tag | null {
	const m = TAG_RE.exec(src.trim());
	if (!m) return null;
	const attrs = new Map<string, string>();
	const attrRe = /([^\s=/>"']+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>`]+)))?/g;
	let a: RegExpExecArray | null;
	while ((a = attrRe.exec(m[3] ?? '')) !== null) attrs.set(a[1].toLowerCase(), a[2] ?? a[3] ?? a[4] ?? '');
	return { closing: m[1] === '/', name: m[2], attrs, selfClosing: m[4] === '/' };
}

function condHolds(c: AttrCond, attrs: Map<string, string>): boolean {
	if (!attrs.has(c.name)) return false;
	const v = attrs.get(c.name) ?? '';
	if (c.op === '=') return v === c.value;
	if (c.op === '^=') return v.startsWith(c.value);
	return true;
}

/**
 * Whether the schema has a rule for this tag. Only a name written in lower
 * case qualifies: the editor writes lower case, and `<Table>` or `<Button>`
 * in prose is a name, not markup. A closing tag is judged by name alone.
 */
function ruleMatches(tag: Tag, rules: Rule[], inlineOnly: boolean): boolean {
	if (tag.name !== tag.name.toLowerCase()) return false;
	if (!inlineOnly && TRANSPARENT.has(tag.name)) return true;
	return rules.some(
		(r) =>
			r.tag === tag.name &&
			(!inlineOnly || r.inline) &&
			(tag.closing || r.conds.every((c) => condHolds(c, tag.attrs))),
	);
}

const STACK = Symbol('padHtmlProseStack');
/** Marks the checkbox token that markdown-it-task-lists puts in a checklist item. */
const TASK_CHECKBOX = 'padTaskCheckbox';
/** The tag that plugin writes, as earlier editors also stored it in bodies. */
const TASK_CHECKBOX_TAG = /^<input class="task-list-item-checkbox"( checked="")? disabled="" type="checkbox">$/;

function escapeText(md: MarkdownIt, s: string): string {
	return md.utils.escapeHtml(s);
}

/** The markdown-it render rules: the parse half of BUG-3557. */
export function installHtmlProseGuard(md: MarkdownIt, editor: Editor): void {
	const rules = () => schemaTagRules(editor.schema);

	// markdown-it-task-lists writes its checkbox as an html_inline token, always
	// the first child of an item it gives the `task-list-item` class. TaskItem
	// reads the tick from that tag, so it must render as a tag (BUG-5551). It is
	// found by position, not by its text: the same tag typed in a body stays text.
	md.core.ruler.push('pad_task_checkbox', (state) => {
		for (let i = 2; i < state.tokens.length; i++) {
			if (state.tokens[i].type !== 'inline' || state.tokens[i - 2].attrGet('class') !== 'task-list-item') continue;
			const children = state.tokens[i].children ?? [];
			const checkbox = children[0];
			if (checkbox?.type !== 'html_inline') continue;
			checkbox.meta = TASK_CHECKBOX;
			// Editors before this fix stored the tag as text at the start of the item,
			// one more on each edit, and unticked the box. Drop those and keep the
			// tick if any of them had it.
			while (children[1]?.type === 'text' && children[1].content.trim() === '' && children[2]?.type === 'html_inline') {
				const stored = TASK_CHECKBOX_TAG.exec(children[2].content);
				if (!stored) break;
				if (stored[1]) checkbox.content = children[2].content;
				children.splice(1, 2);
			}
		}
	});

	md.renderer.rules.html_inline = (tokens, idx, _options, env) => {
		const src = tokens[idx].content;
		if (tokens[idx].meta === TASK_CHECKBOX) return src;
		const tag = parseTag(src);
		if (!tag) return escapeText(md, src); // comments, processing instructions, CDATA
		const e = env as Record<symbol, string[] | undefined>;
		const stack = (e[STACK] ??= []);
		if (tag.closing) {
			const at = stack.lastIndexOf(tag.name);
			if (at === -1) return escapeText(md, src);
			stack.splice(at, 1);
			return src;
		}
		if (!ruleMatches(tag, rules(), true)) return escapeText(md, src);
		if (!tag.selfClosing && !VOID.has(tag.name)) stack.push(tag.name);
		return src;
	};

	md.renderer.rules.html_block = (tokens, idx) => {
		const src = tokens[idx].content;
		const all = src.match(/<!--[\s\S]*?(?:-->|$)|<\/?[A-Za-z][^<>]*>/g) ?? [];
		const keepsAll = all.every((t) => {
			if (t.startsWith('<!--')) return false;
			const tag = parseTag(t);
			return !!tag && ruleMatches(tag, rules(), false);
		});
		if (keepsAll && all.length > 0) return src;
		if (/^\s*<!--[\s\S]*-->\s*$/.test(src)) {
			// A block that is only a comment: visible text, not hidden and dropped.
			return `<p>${escapeText(md, src.trim())}</p>\n`;
		}
		const html = src.replace(/\n$/, '');
		return `<div data-pad-html-block="" data-html="${escapeText(md, html)}"></div>\n`;
	};
}

/**
 * The serialize half: escape `<` only where the parse above would read a tag
 * (or an HTML block at the start of a line), so ordinary prose keeps its
 * angle brackets verbatim.
 */
export function escapeTagOpeners(text: string, schema: Schema, atLineStart: boolean): string {
	const rules = schemaTagRules(schema);
	return text.replace(/<(\/?)([A-Za-z][A-Za-z0-9-]*)?/g, (whole, slash: string, name: string | undefined, offset: number) => {
		if (!name) return whole;
		const lower = name.toLowerCase();
		const startsLine = offset === 0 ? atLineStart : text[offset - 1] === '\n';
		if (startsLine && BLOCK_NAMES.has(lower)) return `&lt;${slash}${name}`;
		// Mid-line, markdown-it reads a tag as inline HTML, which the parse lets
		// through only for an inline node or mark.
		if (name !== lower) return whole;
		return rules.some((r) => r.tag === lower && r.inline) ? `&lt;${slash}${name}` : whole;
	});
}

/**
 * The block marker a line starting with `text` would open, if any, as the raw
 * escaped form to write and the length of `text` it stands for (BUG-3584).
 * After up to three spaces: a bullet (`-`, `+`, `*`) or ordered marker
 * (`1.`, `1)`) followed by a space, tab or nothing; `>`; one to six `#`
 * followed by a space, tab or nothing; or a line of only `-`, `=`, `_` or `*`
 * (a thematic break or a setext underline).
 *
 * `next` is the first character of what follows `text` on the same line: ''
 * when the line ends with it (a hard break or the end of the block), a space
 * when the following marked text starts with one (prosemirror-markdown moves
 * it outside the mark), or that text's first character (BUG-3600). A marker
 * followed directly by marked text, as `-**item**`, opens nothing and keeps
 * its form.
 */
export function lineStartMarker(text: string, next = ''): { raw: string; length: number; beyondBlockStartEscape: boolean } | null {
	const m = markerOf(text + next);
	// The lookahead character only decides whether the marker opens a block;
	// a marker that would need it as part of itself (`1` then `2. x`) is not
	// one this node starts.
	return m && m.length <= text.length ? m : null;
}

function markerOf(text: string): { raw: string; length: number; beyondBlockStartEscape: boolean } | null {
	const ordered = /^( {0,3})(\d{1,9})([.)])(?=[ \t]|$)/.exec(text);
	if (ordered) {
		return { raw: `${ordered[1]}${ordered[2]}\\${ordered[3]}`, length: ordered[0].length, beyondBlockStartEscape: ordered[3] === ')' };
	}
	const m = /^( {0,3})([-+*>#=_])/.exec(text);
	if (!m) return null;
	const [whole, spaces, ch] = m;
	const rest = text.slice(whole.length);
	const lineOfOnly = /^ {0,3}(?:(?:-[ \t]*)+|(?:=[ \t]*)+|(?:_[ \t]*){3,}|(?:\*[ \t]*){3,})$/.test(text);
	const opens =
		lineOfOnly ||
		ch === '>' ||
		(ch === '#' && /^#{0,5}(?:[ \t]|$)/.test(rest)) ||
		('-+*'.includes(ch) && /^(?:[ \t]|$)/.test(rest));
	if (!opens) return null;
	return { raw: `${spaces}\\${ch}`, length: whole.length, beyondBlockStartEscape: spaces.length > 0 && '-+*>'.includes(ch) };
}

/**
 * The first character of what follows the inline node at `index` on the same
 * line, for lineStartMarker's lookahead (BUG-3600): '' when nothing does (the
 * block ends, or a hard break starts the next line); the next text node's
 * first character, whitespace included, since prosemirror-markdown writes a
 * mark's leading space outside it; and a stand-in non-space for any other
 * inline node (an image, a mention), which is never whitespace.
 */
function followingChar(
	parent: { childCount: number; child(i: number): { isText?: boolean; text?: string; type: { name: string } } } | undefined,
	index: number | undefined,
): string {
	if (!parent || index === undefined || index + 1 >= parent.childCount) return '';
	const next = parent.child(index + 1);
	if (next.type.name === 'hardBreak') return '';
	if (next.isText) return (next.text ?? '').charAt(0);
	return 'x';
}

interface SerializerState {
	text: (s: string, escape?: boolean) => void;
	out?: string;
	atBlockStart?: boolean;
}

/**
 * The Text node with the narrower escape. tiptap-markdown takes an extension's
 * own `storage.markdown` over its built-in spec for the same name.
 */
export const PadText = Text.extend({
	addStorage() {
		return {
			markdown: {
				serialize(
					state: SerializerState,
					node: { text?: string; type: { schema: Schema } },
					parent?: { childCount: number; child(i: number): { isText?: boolean; text?: string; type: { name: string } } },
					index?: number,
				) {
					const out = state.out ?? '';
					const atLineStart = out === '' || out.endsWith('\n');
					// A hard break starts a new line, and CommonMark reads a block
					// marker there: `- x`, `1) x` and `   * x` start a list, `> x` a
					// quote, `# x` a heading, `---` / `___` a break, `===` a setext
					// underline (BUG-3584). prosemirror-markdown escapes only some of
					// those, and only at a BLOCK start. At any line start the marker
					// (after up to three spaces) is written escaped here, raw so the
					// backslash is not itself escaped, and the rest as ordinary text.
					// Only what would parse as a block is escaped, so text such as
					// `#tag` or `-5` keeps its form; at a true block start everything
					// else stays with prosemirror-markdown's own escape, unchanged.
					let text = escapeTagOpeners(node.text ?? '', node.type.schema, atLineStart);
					if (atLineStart) {
						const next = followingChar(parent, index);
						let m = lineStartMarker(text, next);
						if (!state.atBlockStart) {
							// Only 1 with nonempty content can interrupt a paragraph.
							const ordered = /^ {0,3}(\d{1,9})[.)](?:[ \t]|$)/.exec(text + next);
							let line = text;
							if (parent && index !== undefined) {
								for (let i = index + 1; i < parent.childCount; i++) {
									const child = parent.child(i);
									if (child.type.name === 'hardBreak') break;
									line += child.isText ? child.text ?? '' : 'x';
								}
							}
							if ((ordered && (Number(ordered[1]) !== 1 || !/\S/.test(line.slice(ordered[0].length)))) || /^ {0,3}\+[ \t]*$/.test(line)) m = null;
							// A delimiter row after a break must remain paragraph text.
							if (!next && /^ {0,3}\|?[ \t]*:?-+:?[ \t]*(?:\|[ \t]*:?-+:?[ \t]*)*\|?[ \t]*$/.test(text) && text.includes('|')) {
								const indent = text.length - text.trimStart().length;
								m = { raw: text.slice(0, indent) + '\\' + text[indent], length: indent + 1, beyondBlockStartEscape: false };
							}
						}
						// At a true block start prosemirror-markdown's own escape already
						// covers most markers, and changing its output would rewrite
						// stored bodies for nothing: take over there only for what it
						// misses (`1)` and an indented bullet or quote).
						if (m && (!state.atBlockStart || m.beyondBlockStartEscape)) {
							state.text(m.raw, false);
							text = text.slice(m.length);
							// The marker is written; the rest no longer starts the
							// line, so prosemirror-markdown must not escape it as if
							// it did (`---` stays `\---`, not `\-\--`).
							const blockStart = state.atBlockStart;
							state.atBlockStart = false;
							try {
								if (text) state.text(text);
							} finally {
								state.atBlockStart = blockStart;
							}
							return;
						}
					}
					if (text) state.text(text);
				},
				parse: {},
			},
		};
	},
});

/** The parse guard as an extension: tiptap-markdown runs `parse.setup(md)`. */
export const HtmlProseGuard = Extension.create({
	name: 'padHtmlProseGuard',
	addStorage() {
		return {
			markdown: {
				parse: {
					setup(this: { editor: Editor }, md: MarkdownIt) {
						installHtmlProseGuard(md, this.editor);
					},
				},
			},
		};
	},
});

/**
 * For the editor's and the materializer's extension lists alike. StarterKit
 * must be configured with `hardBreak: false, text: false, bold: false, code: false,
 * italic: false, strike: false, underline: false` beside them: PadText
 * replaces Text, and flankingMarkExtensions() replaces the five marks
 * (BUG-3583, flankingMarks.ts).
 */
export function htmlProseExtensions() {
	return [PadHardBreak, PadText, HtmlProseGuard, ...flankingMarkExtensions()];
}
