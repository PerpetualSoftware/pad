/**
 * An incremental XML tag scanner for the spreadsheet preview (TASK-4076).
 * XLSX and ODS parts arrive as UTF-8 string chunks from ./zip.ts
 * `inflateEntry`; each chunk is handed to {@link XmlScanner.feed}, which emits
 * open, close and text events synchronously and keeps only the unfinished
 * token between chunks. It runs unchanged in node, the browser and a Worker
 * (no DOMParser), and the main thread yields between chunks.
 *
 * WHAT IT IS NOT: a validating or namespace-aware parser. Element names are
 * reported by local name (any prefix stripped); attributes keep their
 * qualified names and {@link attrLocal} matches by local name. Whitespace and
 * attribute values are not normalised.
 *
 * SAFETY RULES (lead ruling 12-10, Q1):
 *  - No DTD and no entity expansion. Any `<!DOCTYPE` refuses the part
 *    (`doctype`); any other markup declaration is `malformed`. Only the five
 *    predefined entities and numeric character references to valid XML
 *    characters decode; anything else stays literal text.
 *  - Every buffered token has its own cap: a tag ({@link TAG_CAP}), each
 *    attribute value ({@link ATTR_VALUE_CAP}) and each text run
 *    ({@link TEXT_RUN_CAP}). Comments and processing instructions are skipped
 *    without buffering. An unclosed tag or an oversized attribute is a parse
 *    error at its cap, never a buffer the size of the entry.
 *  - Nesting is bounded by {@link MAX_DEPTH}.
 * Nothing here produces markup: events carry plain strings, and the preview
 * renders cells as text only.
 */

/**
 * Longest tag, `<` to `>` inclusive (name plus every attribute). Bounds the
 * scanner's carry-over buffer while a tag is incomplete. Real XLSX and ODS
 * tags are under a few KiB; the longest are root elements carrying a dozen
 * namespace declarations.
 */
export const TAG_CAP = 256 * 1024;

/**
 * Longest single attribute value, in characters as written (before entity
 * decoding). Bounds what one attribute can hold inside a tag; below
 * {@link TAG_CAP} so a single huge value is named as such. Long ODS
 * `table:formula` values are the largest legitimate ones.
 */
export const ATTR_VALUE_CAP = 64 * 1024;

/**
 * Most decoded text retained for one text run (the characters between two
 * tags, CDATA included), in UTF-16 code units. The rest of the run is scanned
 * and dropped, and the run is reported as truncated. Display truncation to
 * CELL_CAP code points happens later; this cap only has to exceed CELL_CAP
 * code points (at most 2 * CELL_CAP code units) with room to spare.
 */
export const TEXT_RUN_CAP = 8 * 1024;

/**
 * Deepest element nesting accepted. XLSX worksheets nest about six deep and
 * ODS content.xml about twenty; anything deeper is not a spreadsheet part.
 */
export const MAX_DEPTH = 128;

export type XmlErrorKind = 'doctype' | 'malformed' | 'tag-too-long' | 'attribute-too-long' | 'too-deep' | 'truncated';

/** The part cannot be scanned past this point. */
export class XmlParseError extends Error {
	readonly kind: XmlErrorKind;
	constructor(kind: XmlErrorKind) {
		super(`xml parse error: ${kind}`);
		this.name = 'XmlParseError';
		this.kind = kind;
	}
}

/** Attributes by qualified name, in document order. A Map, so no name reaches a prototype. */
export type XmlAttrs = ReadonlyMap<string, string>;

export interface XmlHandler {
	/** A start tag; a self-closing tag is reported as `open(.., true)` followed by `close`. */
	open?(name: string, attrs: XmlAttrs, selfClosing: boolean): void;
	close?(name: string): void;
	/**
	 * Decoded text inside an element, coalesced across comments, PIs and
	 * CDATA. `truncated` means the run passed {@link TEXT_RUN_CAP}.
	 * Text outside the root element is not reported.
	 */
	text?(text: string, truncated: boolean): void;
}

/** The first attribute whose local name is `local` (`r:id` matches `id`); namespace declarations never match. */
export function attrLocal(attrs: XmlAttrs, local: string): string | undefined {
	for (const [name, value] of attrs) {
		if (name === local) return value;
		if (name.startsWith('xmlns')) continue;
		const colon = name.indexOf(':');
		if (colon >= 0 && name.slice(colon + 1) === local) return value;
	}
	return undefined;
}

const PREDEFINED: Record<string, string> = { lt: '<', gt: '>', amp: '&', quot: '"', apos: "'" };
const ENTITY_RE = /&(#x[0-9A-Fa-f]{1,8}|#[0-9]{1,10}|lt|gt|amp|quot|apos);/g;

/** The XML `Char` production: a numeric reference to anything else stays literal. */
function isXmlChar(cp: number): boolean {
	return (
		cp === 0x9 ||
		cp === 0xa ||
		cp === 0xd ||
		(cp >= 0x20 && cp <= 0xd7ff) ||
		(cp >= 0xe000 && cp <= 0xfffd) ||
		(cp >= 0x10000 && cp <= 0x10ffff)
	);
}

/** Decode the five predefined entities and valid numeric references; leave everything else literal. */
export function decodeEntities(raw: string): string {
	if (!raw.includes('&')) return raw;
	return raw.replace(ENTITY_RE, (match, body: string) => {
		if (body[0] !== '#') return PREDEFINED[body];
		const cp = body[1] === 'x' ? parseInt(body.slice(2), 16) : parseInt(body.slice(1), 10);
		return isXmlChar(cp) ? String.fromCodePoint(cp) : match;
	});
}

/** Longer than any entity or reference this decoder recognises (`&#1114111;`). */
const ENTITY_LOOKBACK = 12;

const NAME_RE = /[A-Za-z_:\u00C0-\uFFFF][-.\w:\u00B7\u00C0-\uFFFF]*/y;
const WS_RE = /[ \t\r\n]*/y;

function localName(qname: string): string {
	return qname.slice(qname.indexOf(':') + 1);
}

function isHighSurrogate(unit: number): boolean {
	return unit >= 0xd800 && unit <= 0xdbff;
}

type Mode = 'text' | 'comment' | 'pi' | 'cdata';

export class XmlScanner {
	private readonly handler: XmlHandler;
	/** Unconsumed input: an unfinished token, never more than one tag's worth. */
	private buf = '';
	private mode: Mode = 'text';
	/** Open elements by qualified name. */
	private readonly stack: string[] = [];
	/** Decoded text of the current run, at most TEXT_RUN_CAP code units. */
	private text = '';
	private textTruncated = false;
	/** Resume state for a tag split across chunks, relative to its `<`. */
	private tagScanned = 1;
	private tagQuote = 0;
	private valueStart = 0;
	private failed: XmlParseError | null = null;

	constructor(handler: XmlHandler) {
		this.handler = handler;
	}

	/**
	 * Scan the next chunk. Throws {@link XmlParseError}, and again on every
	 * call after one. An exception thrown by a handler propagates unchanged.
	 */
	feed(chunk: string): void {
		if (this.failed) throw this.failed;
		this.buf += chunk;
		this.guard(() => this.run(false));
	}

	/** The input is complete. Throws `truncated` if it ended inside a token or an element. */
	end(): void {
		if (this.failed) throw this.failed;
		this.guard(() => {
			this.run(true);
			if (this.mode !== 'text' || this.buf.length > 0 || this.stack.length > 0) {
				throw new XmlParseError('truncated');
			}
			this.flushText();
		});
	}

	private guard(fn: () => void): void {
		try {
			fn();
		} catch (e) {
			if (e instanceof XmlParseError) this.failed = e;
			throw e;
		}
	}

	private fail(kind: XmlErrorKind): never {
		throw new XmlParseError(kind);
	}

	private run(final: boolean): void {
		const b = this.buf;
		let i = 0;
		try {
			for (;;) {
				if (this.mode === 'comment' || this.mode === 'pi') {
					const term = this.mode === 'comment' ? '-->' : '?>';
					const at = b.indexOf(term, i);
					if (at < 0) {
						// Skip without buffering; keep only what could start the terminator.
						i = Math.max(i, b.length - (term.length - 1));
						return;
					}
					i = at + term.length;
					this.mode = 'text';
					continue;
				}
				if (this.mode === 'cdata') {
					const at = b.indexOf(']]>', i);
					if (at < 0) {
						const keep = Math.max(i, b.length - 2);
						this.appendText(b.slice(i, keep));
						i = keep;
						return;
					}
					this.appendText(b.slice(i, at));
					i = at + 3;
					this.mode = 'text';
					continue;
				}

				const lt = b.indexOf('<', i);
				if (lt < 0) {
					i = this.takeText(b, i, final);
					return;
				}
				if (lt > i && !this.textTruncated) this.appendText(decodeEntities(b.slice(i, lt)));
				i = lt;
				const left = b.length - i;
				if (left < 2) return;
				const next = b[i + 1];
				if (next === '!') {
					if (left < 4) return;
					if (b.startsWith('<!--', i)) {
						this.mode = 'comment';
						i += 4;
						continue;
					}
					if (left < 9) return;
					if (b.startsWith('<![CDATA[', i)) {
						this.mode = 'cdata';
						i += 9;
						continue;
					}
					this.fail(b.slice(i, i + 9).toUpperCase() === '<!DOCTYPE' ? 'doctype' : 'malformed');
				}
				if (next === '?') {
					this.mode = 'pi';
					i += 2;
					continue;
				}
				const end = this.scanTag(b, i);
				if (end < 0) return;
				this.flushText();
				this.tag(b.slice(i, end + 1));
				i = end + 1;
			}
		} finally {
			this.buf = b.slice(i);
		}
	}

	/**
	 * Text with no `<` after it yet. Decode and keep it, except a trailing `&...`
	 * that may be an entity split across chunks; that stays in the buffer.
	 */
	private takeText(b: string, from: number, final: boolean): number {
		let to = b.length;
		if (!final) {
			const amp = b.lastIndexOf('&');
			if (amp >= from && to - amp < ENTITY_LOOKBACK && b.indexOf(';', amp) < 0) to = amp;
		}
		if (to > from && !this.textTruncated) this.appendText(decodeEntities(b.slice(from, to)));
		return to;
	}

	/** Append decoded text to the run, keeping at most TEXT_RUN_CAP code units. */
	private appendText(s: string): void {
		if (!s || this.textTruncated) return;
		const room = TEXT_RUN_CAP - this.text.length;
		if (s.length <= room) {
			this.text += s;
			return;
		}
		let cut = room;
		if (cut > 0 && isHighSurrogate(s.charCodeAt(cut - 1))) cut--;
		this.text += s.slice(0, cut);
		this.textTruncated = true;
	}

	private flushText(): void {
		if (this.text || this.textTruncated) {
			if (this.stack.length > 0) this.handler.text?.(this.text, this.textTruncated);
			this.text = '';
			this.textTruncated = false;
		}
	}

	/**
	 * Find the `>` ending the tag that starts at `start`, honouring quotes.
	 * Resumable: a tag split across chunks is not rescanned. Returns -1 when
	 * more input is needed; throws at the tag and attribute caps.
	 */
	private scanTag(b: string, start: number): number {
		let quote = this.tagQuote;
		let valueStart = start + this.valueStart;
		let j = start + this.tagScanned;
		for (; j < b.length; j++) {
			const c = b.charCodeAt(j);
			if (quote) {
				if (c === quote) quote = 0;
				else if (j - valueStart >= ATTR_VALUE_CAP) this.fail('attribute-too-long');
			} else if (c === 0x22 || c === 0x27) {
				quote = c;
				valueStart = j + 1;
			} else if (c === 0x3e) {
				this.tagScanned = 1;
				this.tagQuote = 0;
				this.valueStart = 0;
				return j;
			}
			if (j - start + 1 >= TAG_CAP) this.fail('tag-too-long');
		}
		this.tagScanned = j - start;
		this.tagQuote = quote;
		this.valueStart = valueStart - start;
		return -1;
	}

	private tag(raw: string): void {
		if (raw[1] === '/') {
			const qname = raw.slice(2, -1).replace(/[ \t\r\n]+$/, '');
			if (this.stack.length === 0 || this.stack[this.stack.length - 1] !== qname) this.fail('malformed');
			this.stack.pop();
			this.handler.close?.(localName(qname));
			return;
		}
		const selfClosing = raw.length > 2 && raw[raw.length - 2] === '/';
		const inner = raw.slice(1, selfClosing ? -2 : -1);
		NAME_RE.lastIndex = 0;
		const m = NAME_RE.exec(inner);
		if (!m) this.fail('malformed');
		const qname = m[0];
		const attrs = new Map<string, string>();
		let p = qname.length;
		for (;;) {
			const before = p;
			p = skipSpace(inner, p);
			if (p >= inner.length) break;
			if (p === before) this.fail('malformed');
			NAME_RE.lastIndex = p;
			const a = NAME_RE.exec(inner);
			if (!a) this.fail('malformed');
			p = skipSpace(inner, NAME_RE.lastIndex);
			if (inner[p] !== '=') this.fail('malformed');
			p = skipSpace(inner, p + 1);
			const q = inner[p];
			if (q !== '"' && q !== "'") this.fail('malformed');
			const close = inner.indexOf(q, p + 1);
			if (close < 0) this.fail('malformed');
			const value = inner.slice(p + 1, close);
			if (value.includes('<') || attrs.has(a[0])) this.fail('malformed');
			attrs.set(a[0], decodeEntities(value));
			p = close + 1;
		}
		if (this.stack.length + 1 > MAX_DEPTH) this.fail('too-deep');
		const name = localName(qname);
		this.handler.open?.(name, attrs, selfClosing);
		if (selfClosing) this.handler.close?.(name);
		else this.stack.push(qname);
	}
}

function skipSpace(s: string, p: number): number {
	WS_RE.lastIndex = p;
	WS_RE.exec(s);
	return WS_RE.lastIndex;
}
