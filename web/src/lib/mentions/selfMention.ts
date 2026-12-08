/**
 * The viewer's own @mentions, found client-side for highlighting (TASK-5031).
 *
 * A port of the server's parse rules in internal/links/mentions.go
 * (ExtractMentions): the same candidate run, the same bad-prefix and
 * bad-follower checks and the same username shape. It runs over plain text
 * (a DOM text node or a ProseMirror text node), so the code-range skipping the
 * Go parser does on raw markdown is done by the callers, which skip code
 * elements and code marks instead; findSelfMentionsInMarkdown does it on raw
 * markdown (TASK-5067).
 *
 * Match the viewer by USERNAME only, case-insensitively, never display name:
 * that is what the server indexes (internal/store/comment_mentions.go).
 */

const MENTION_MIN_LEN = 3;
const MENTION_MAX_LEN = 39;

function isSpace(c: string): boolean {
	return c === ' ' || c === '\t' || c === '\n' || c === '\r' || c === '\v' || c === '\f';
}

function isAsciiAlnum(c: string | undefined): boolean {
	return c !== undefined && /^[A-Za-z0-9]$/.test(c);
}

function emailLocalChar(c: string): boolean {
	return /^[A-Za-z0-9._%+-]$/.test(c);
}

function isMentionShape(name: string): boolean {
	if (name.length < MENTION_MIN_LEN || name.length > MENTION_MAX_LEN) return false;
	if (name.startsWith('-') || name.endsWith('-') || name.includes('--')) return false;
	return true;
}

/**
 * Answers "is the non-space run ending at this @ a URL" (contains "://" or
 * starts with "www."). Matches arrive in increasing order, so advance walks
 * each character once and a call stays linear in the text, like the Go
 * urlScan (TASK-3917: a backward scan per match is quadratic on "/@a/@a…").
 */
class UrlScan {
	private pos = 0;
	private runStart = 0;
	private scheme = -1;

	advance(text: string, at: number): void {
		for (; this.pos < at; this.pos++) {
			const c = text[this.pos];
			if (isSpace(c)) this.runStart = this.pos + 1;
			else if (c === ':' && text.startsWith('://', this.pos)) this.scheme = this.pos;
		}
	}

	inURL(text: string, at: number): boolean {
		return (this.scheme >= this.runStart && this.scheme + 3 <= at) || (this.runStart + 4 <= at && text.startsWith('www.', this.runStart));
	}
}

function badPrefix(text: string, at: number, u: UrlScan): boolean {
	const c = text[at - 1];
	switch (c) {
		case '\\':
			return true;
		case '/':
			return u.inURL(text, at);
		case '_':
			return !(at - 1 === 0 || isSpace(text[at - 2]));
	}
	return emailLocalChar(c);
}

// Go's unicode.IsLetter / IsDigit (Nd only) / IsMark.
const NON_ASCII_WORD = /^[\p{L}\p{Nd}\p{M}]$/u;

function badFollower(text: string, end: number): boolean {
	if (end >= text.length) return false;
	const c = text[end];
	if (c.charCodeAt(0) >= 0x80) {
		const cp = text.codePointAt(end);
		return cp !== undefined && NON_ASCII_WORD.test(String.fromCodePoint(cp));
	}
	if (c === '_' || c === '.') return isAsciiAlnum(text[end + 1]);
	return false;
}

/**
 * The [start, end) ranges in `text` that @-mention `username`, the "@"
 * included and a trimmed trailing hyphen excluded. Empty for an empty or
 * legacy (under 3 characters) username.
 */
export function findSelfMentions(text: string, username: string): Array<[number, number]> {
	return scanSelfMentions(text, username, null);
}

/**
 * Like findSelfMentions, over a whole raw markdown document (TASK-5067):
 * a mention inside fenced code (``` or ~~~, an unclosed fence running to the
 * end) or an inline code span is skipped, as ExtractMentions does on the
 * server (internal/links/mentions.go). Offsets are into `md`.
 */
export function findSelfMentionsInMarkdown(md: string, username: string): Array<[number, number]> {
	const want = (username ?? '').toLowerCase();
	if (want.length < MENTION_MIN_LEN || !md || !md.includes('@')) return [];
	const fenced = fencedCodeRanges(md);
	const inline = inlineCodeRanges(md, fenced);
	const fc = new RangeCursor(fenced);
	const ic = new RangeCursor(inline);
	return scanSelfMentions(md, username, (at) => fc.contains(at) || ic.contains(at));
}

/** A run of text, and whether it is one of the viewer's mentions. */
export interface SelfMentionSegment {
	text: string;
	self: boolean;
}

/**
 * Splits `text` at sorted, non-overlapping [start, end) `ranges` into
 * segments; no segment is empty.
 */
export function selfMentionSegments(text: string, ranges: Array<[number, number]>): SelfMentionSegment[] {
	const out: SelfMentionSegment[] = [];
	let pos = 0;
	for (const [s, e] of ranges) {
		if (s > pos) out.push({ text: text.slice(pos, s), self: false });
		if (e > s) out.push({ text: text.slice(s, e), self: true });
		pos = e;
	}
	if (pos < text.length || out.length === 0) out.push({ text: text.slice(pos), self: false });
	return out;
}

function scanSelfMentions(text: string, username: string, skip: ((at: number) => boolean) | null): Array<[number, number]> {
	const want = (username ?? '').toLowerCase();
	if (want.length < MENTION_MIN_LEN || !text || !text.includes('@')) return [];
	const out: Array<[number, number]> = [];
	const re = /@([A-Za-z0-9][A-Za-z0-9-]*)/g;
	const u = new UrlScan();
	let m: RegExpExecArray | null;
	while ((m = re.exec(text)) !== null) {
		const at = m.index;
		const runEnd = at + m[0].length;
		u.advance(text, at);
		if (skip && skip(at)) continue;
		if (at > 0 && badPrefix(text, at, u)) continue;
		if (badFollower(text, runEnd)) continue;
		const raw = m[1].replace(/-+$/, '');
		const name = raw.toLowerCase();
		if (!isMentionShape(name) || name !== want) continue;
		out.push([at, at + 1 + raw.length]);
	}
	return out;
}

/**
 * Answers "is this offset inside one of the ranges" for offsets asked in
 * increasing order, walking the sorted ranges once (the Go rangeCursor).
 */
class RangeCursor {
	private i = 0;
	constructor(private ranges: Array<[number, number]>) {}

	contains(at: number): boolean {
		while (this.i < this.ranges.length && this.ranges[this.i][1] <= at) this.i++;
		return this.i < this.ranges.length && this.ranges[this.i][0] <= at;
	}
}

/** The index just past the next newline at or after `from`, or -1. */
function nextLine(md: string, from: number): number {
	const nl = md.indexOf('\n', from);
	return nl < 0 ? -1 : nl + 1;
}

/**
 * The [start, end) ranges of fenced code blocks, a port of Go
 * fencedCodeRanges (internal/links/extract.go): an opener is 0-3 spaces then
 * 3+ backticks or tildes at a line start (a backtick fence with a backtick in
 * its info string is not one); the closer is the same character, at least as
 * long, 0-3 spaces of indent and only spaces after it. No closer runs to the
 * end of the document.
 */
function fencedCodeRanges(md: string): Array<[number, number]> {
	const ranges: Array<[number, number]> = [];
	const n = md.length;
	let i = 0;
	while (i < n) {
		if (i > 0 && md[i - 1] !== '\n') {
			i = nextLine(md, i);
			if (i < 0) return ranges;
			continue;
		}
		let fenceStart = i;
		let spaces = 0;
		while (spaces < 4 && fenceStart < n && md[fenceStart] === ' ') {
			fenceStart++;
			spaces++;
		}
		const fenceChar = spaces < 4 && (md[fenceStart] === '`' || md[fenceStart] === '~') ? md[fenceStart] : '';
		let j = fenceStart;
		while (fenceChar && j < n && md[j] === fenceChar) j++;
		const runLen = j - fenceStart;
		let opener = fenceChar !== '' && runLen >= 3;
		if (opener && fenceChar === '`') {
			const eol = md.indexOf('\n', j);
			if (md.slice(j, eol < 0 ? n : eol).includes('`')) opener = false;
		}
		if (!opener) {
			i = nextLine(md, i);
			if (i < 0) return ranges;
			continue;
		}
		const closer = findFenceCloser(md, j, runLen, fenceChar);
		if (closer < 0) {
			ranges.push([fenceStart, n]);
			return ranges;
		}
		let k = closer;
		while (k < n && md[k] === fenceChar) k++;
		ranges.push([fenceStart, k]);
		i = k;
	}
	return ranges;
}

function findFenceCloser(md: string, start: number, runLen: number, fenceChar: string): number {
	const n = md.length;
	let i = start;
	while (i < n) {
		const lineStart = nextLine(md, i);
		if (lineStart < 0 || lineStart >= n) return -1;
		let c = lineStart;
		let spaces = 0;
		while (spaces < 4 && c < n && md[c] === ' ') {
			c++;
			spaces++;
		}
		if (spaces < 4) {
			let j = c;
			while (j < n && md[j] === fenceChar) j++;
			if (j - c >= runLen) {
				let rest = j;
				while (rest < n && md[rest] === ' ') rest++;
				if (rest >= n || md[rest] === '\n') return c;
			}
		}
		i = lineStart;
	}
	return -1;
}

function isBlankLineAt(md: string, pos: number): boolean {
	for (let i = pos; i < md.length; i++) {
		const c = md[i];
		if (c === '\n') return true;
		if (c !== ' ' && c !== '\t') return false;
	}
	return true;
}

/**
 * The [start, end) ranges of inline code spans outside `fenced`, a port of Go
 * inlineCodeRanges: a run of N backticks is closed by the next run of exactly
 * N, across single newlines but not a blank line; an unclosed run is literal.
 */
function inlineCodeRanges(md: string, fenced: Array<[number, number]>): Array<[number, number]> {
	const ranges: Array<[number, number]> = [];
	const n = md.length;
	let i = 0;
	let fi = 0;
	while (i < n) {
		while (fi < fenced.length && fenced[fi][1] <= i) fi++;
		if (fi < fenced.length && fenced[fi][0] <= i) {
			i = fenced[fi][1];
			fi++;
			continue;
		}
		const openStart = md.indexOf('`', i);
		if (openStart < 0) return ranges;
		if (fi < fenced.length && fenced[fi][0] <= openStart && openStart < fenced[fi][1]) {
			i = fenced[fi][1];
			fi++;
			continue;
		}
		let j = openStart + 1;
		while (j < n && md[j] === '`') j++;
		const openLen = j - openStart;
		let closerEnd = -1;
		let k = j;
		while (k < n) {
			if (md[k] === '\n') {
				if (isBlankLineAt(md, k + 1)) break;
				k++;
				continue;
			}
			if (md[k] !== '`') {
				k++;
				continue;
			}
			const runStart = k;
			while (k < n && md[k] === '`') k++;
			if (k - runStart === openLen) {
				closerEnd = k;
				break;
			}
		}
		if (closerEnd < 0) {
			i = openStart + 1;
			continue;
		}
		ranges.push([openStart, closerEnd]);
		i = closerEnd;
	}
	return ranges;
}

const SKIP_TAGS = new Set(['CODE', 'PRE', 'A', 'MARK']);

function skipped(node: Node, root: Node): boolean {
	for (let p = node.parentNode; p && p !== root; p = p.parentNode) {
		if (p.nodeType === 1 && SKIP_TAGS.has((p as Element).tagName)) return true;
	}
	return false;
}

/**
 * Wraps the viewer's @mentions in already-rendered (and already sanitized)
 * HTML with `<mark class="mention-self">`. Text inside code, pre, links and
 * existing marks is left alone. Returns the input string itself when nothing
 * matches. It only ever adds mark elements around existing text.
 */
export function highlightSelfMentionsHtml(html: string, username: string): string {
	if (!html || !username || username.length < MENTION_MIN_LEN || !html.includes('@')) return html;
	if (typeof document === 'undefined') return html;
	const tpl = document.createElement('template');
	tpl.innerHTML = html;
	const root = tpl.content;
	const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
	const hits: Array<{ node: Text; ranges: Array<[number, number]> }> = [];
	for (let n = walker.nextNode(); n; n = walker.nextNode()) {
		const t = n as Text;
		if (skipped(t, root)) continue;
		const ranges = findSelfMentions(t.data, username);
		if (ranges.length) hits.push({ node: t, ranges });
	}
	if (!hits.length) return html;
	for (const { node, ranges } of hits) {
		const doc = node.ownerDocument;
		const frag = doc.createDocumentFragment();
		let pos = 0;
		for (const [s, e] of ranges) {
			if (s > pos) frag.appendChild(doc.createTextNode(node.data.slice(pos, s)));
			const mark = doc.createElement('mark');
			mark.className = 'mention-self';
			mark.textContent = node.data.slice(s, e);
			frag.appendChild(mark);
			pos = e;
		}
		if (pos < node.data.length) frag.appendChild(doc.createTextNode(node.data.slice(pos)));
		node.parentNode?.replaceChild(frag, node);
	}
	return tpl.innerHTML;
}
