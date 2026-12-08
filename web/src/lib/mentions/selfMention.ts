/**
 * The viewer's own @mentions, found client-side for highlighting (TASK-5031).
 *
 * A port of the server's parse rules in internal/links/mentions.go
 * (ExtractMentions): the same candidate run, the same bad-prefix and
 * bad-follower checks and the same username shape. It runs over plain text
 * (a DOM text node or a ProseMirror text node), so the code-range skipping the
 * Go parser does on raw markdown is done by the callers, which skip code
 * elements and code marks instead.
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
		if (at > 0 && badPrefix(text, at, u)) continue;
		if (badFollower(text, runEnd)) continue;
		const raw = m[1].replace(/-+$/, '');
		const name = raw.toLowerCase();
		if (!isMentionShape(name) || name !== want) continue;
		out.push([at, at + 1 + raw.length]);
	}
	return out;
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
