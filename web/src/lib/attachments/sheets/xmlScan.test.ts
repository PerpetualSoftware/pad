import { describe, expect, it } from 'vitest';
import {
	ATTR_VALUE_CAP,
	MAX_DEPTH,
	TAG_CAP,
	TEXT_RUN_CAP,
	XmlParseError,
	XmlScanner,
	attrLocal,
	decodeEntities,
	type XmlErrorKind,
	type XmlHandler
} from './xmlScan';

// TASK-4076: the incremental XML tag scanner under the spreadsheet preview.
// No DTD, no entity expansion, every buffered token capped, depth bounded.

type Ev =
	| ['open', string, Record<string, string>, boolean]
	| ['close', string]
	| ['text', string, boolean];

function recorder(evs: Ev[]): XmlHandler {
	return {
		open: (name, attrs, selfClosing) => evs.push(['open', name, Object.fromEntries(attrs), selfClosing]),
		close: (name) => evs.push(['close', name]),
		text: (text, truncated) => evs.push(['text', text, truncated])
	};
}

function scan(chunks: string[]): Ev[] {
	const evs: Ev[] = [];
	const s = new XmlScanner(recorder(evs));
	for (const c of chunks) s.feed(c);
	s.end();
	return evs;
}

/** Every split of `xml` into single characters: the worst chunking there is. */
const perChar = (xml: string) => Array.from(xml);

function failure(fn: () => unknown): XmlParseError {
	try {
		fn();
	} catch (e) {
		expect(e).toBeInstanceOf(XmlParseError);
		return e as XmlParseError;
	}
	throw new Error('expected an XmlParseError, nothing was thrown');
}

function kindOf(fn: () => unknown): XmlErrorKind {
	return failure(fn).kind;
}

const KiB = 1024;
const MiB = 1024 * KiB;

describe('XmlScanner: events', () => {
	const doc =
		'<?xml version="1.0" encoding="UTF-8" standalone="yes"?>\n' +
		'<x:root xmlns:x="urn:x" a="1" b=\'two\' c = "q>uote\'d"><x:c r="A1"/><t>hi</t></x:root>';

	it('emits open, self-close, text and close with prefixes stripped from element names', () => {
		const evs = scan([doc]);
		expect(evs).toEqual([
			['open', 'root', { 'xmlns:x': 'urn:x', a: '1', b: 'two', c: "q>uote'd" }, false],
			['open', 'c', { r: 'A1' }, true],
			['close', 'c'],
			['open', 't', {}, false],
			['text', 'hi', false],
			['close', 't'],
			['close', 'root']
		]);
	});

	it('gives the same events when every tag is split across chunk boundaries', () => {
		expect(scan(perChar(doc))).toEqual(scan([doc]));
		expect(scan([doc.slice(0, 70), doc.slice(70, 71), doc.slice(71)])).toEqual(scan([doc]));
	});

	it('decodes the five predefined entities and numeric references in text and attributes', () => {
		const evs = scan(['<a v="&lt;&gt;&amp;&quot;&apos;&#65;&#x42;">&lt;b&gt; &amp;amp; &#x1F600;&#169;</a>']);
		expect(evs[0]).toEqual(['open', 'a', { v: '<>&"\'AB' }, false]);
		expect(evs[1]).toEqual(['text', '<b> &amp; 😀©', false]);
	});

	it('leaves an unknown or custom entity literal, never expanding it', () => {
		expect(decodeEntities('&nbsp;&lol9;&copy;&foo&;&#;&#xZZ;')).toBe('&nbsp;&lol9;&copy;&foo&;&#;&#xZZ;');
		const evs = scan(['<a t="&nbsp;">&lol9;&nbsp;x</a>']);
		expect(evs[0]).toEqual(['open', 'a', { t: '&nbsp;' }, false]);
		expect(evs[1]).toEqual(['text', '&lol9;&nbsp;x', false]);
	});

	it('leaves a numeric reference to an invalid code point literal', () => {
		expect(decodeEntities('&#0;&#xD800;&#x110000;&#99999999999;')).toBe('&#0;&#xD800;&#x110000;&#99999999999;');
	});

	it('reads CDATA as literal text, joined with the surrounding run, even split per character', () => {
		const xml = '<t>a<![CDATA[<b>&amp;]]]]>c</t>';
		for (const chunks of [[xml], perChar(xml)]) {
			const evs = scan(chunks);
			expect(evs[1]).toEqual(['text', 'a<b>&amp;]]c', false]);
		}
	});

	it('skips comments and processing instructions, even split per character', () => {
		const xml = '<a><!-- <b>not a tag</b> -- --><?pi <c/> ?>x<!---->y</a>';
		for (const chunks of [[xml], perChar(xml)]) {
			expect(scan(chunks)).toEqual([
				['open', 'a', {}, false],
				['text', 'xy', false],
				['close', 'a']
			]);
		}
	});

	it('does not let an attribute named __proto__ reach a prototype', () => {
		const seen: Map<string, string>[] = [];
		const s = new XmlScanner({ open: (_n, a) => seen.push(new Map(a)) });
		s.feed('<a __proto__="x" constructor="y"/>');
		s.end();
		expect(seen[0].get('__proto__')).toBe('x');
		expect(({} as Record<string, unknown>).x).toBeUndefined();
	});

	it('attrLocal matches an attribute by local name, ignoring its prefix', () => {
		let attrs: ReadonlyMap<string, string> = new Map();
		const s = new XmlScanner({ open: (_n, a) => (attrs = a) });
		s.feed('<sheet name="S" r:id="rId3" xmlns:r="urn:r"/>');
		s.end();
		expect(attrLocal(attrs, 'id')).toBe('rId3');
		expect(attrLocal(attrs, 'name')).toBe('S');
		expect(attrLocal(attrs, 'r')).toBeUndefined();
		expect(attrLocal(attrs, 'missing')).toBeUndefined();
	});
});

describe('XmlScanner: no DTD, no entity expansion', () => {
	const billionLaughs =
		'<?xml version="1.0"?>\n' +
		'<!DOCTYPE lolz [\n' +
		' <!ENTITY lol "lol">\n' +
		Array.from(
			{ length: 9 },
			(_, i) => ` <!ENTITY lol${i + 1} "${`&lol${i === 0 ? '' : i};`.repeat(10)}">\n`
		).join('') +
		']>\n' +
		'<lolz>&lol9;</lolz>';

	it('refuses a billion-laughs document at its DOCTYPE and never expands it', () => {
		const evs: Ev[] = [];
		const s = new XmlScanner(recorder(evs));
		expect(kindOf(() => (s.feed(billionLaughs), s.end()))).toBe('doctype');
		expect(evs).toEqual([]);
	});

	it('refuses the DOCTYPE however it is chunked or cased', () => {
		expect(kindOf(() => scan(perChar(billionLaughs)))).toBe('doctype');
		expect(kindOf(() => scan(['<!doctype x>', '<x/>']))).toBe('doctype');
		expect(kindOf(() => scan(['<a><!DOCTYPE x></a>']))).toBe('doctype');
	});

	it('refuses any other markup declaration', () => {
		expect(kindOf(() => scan(['<a><!ENTITY x "y"></a>']))).toBe('malformed');
	});

	it('keeps refusing after a refusal', () => {
		const s = new XmlScanner({});
		expect(kindOf(() => s.feed('<!DOCTYPE a []><a/>'))).toBe('doctype');
		expect(kindOf(() => s.feed('<b/>'))).toBe('doctype');
		expect(kindOf(() => s.end())).toBe('doctype');
	});
});

describe('XmlScanner: every buffered token is capped', () => {
	it('ends an unclosed tag as a parse error at TAG_CAP, not at the end of the entry', () => {
		const s = new XmlScanner({});
		s.feed('<root><c');
		const chunk = ' a="1"'.repeat(10_000); // 60,000 chars of short attributes
		let fed = 0;
		const err = failure(() => {
			while (fed < 16 * MiB) {
				s.feed(chunk);
				fed += chunk.length;
			}
		});
		expect(err.kind).toBe('tag-too-long');
		expect(fed).toBeLessThanOrEqual(TAG_CAP + chunk.length);
	});

	it('ends a 16 MiB attribute value as a parse error at ATTR_VALUE_CAP', () => {
		expect(ATTR_VALUE_CAP).toBeLessThan(TAG_CAP);
		const s = new XmlScanner({});
		s.feed('<root><c v="');
		const chunk = 'x'.repeat(64 * KiB);
		let fed = 0;
		const err = failure(() => {
			while (fed < 16 * MiB) {
				s.feed(chunk);
				fed += chunk.length;
			}
		});
		expect(err.kind).toBe('attribute-too-long');
		expect(fed).toBeLessThanOrEqual(ATTR_VALUE_CAP + chunk.length);
	});

	it('keeps an attribute value of exactly ATTR_VALUE_CAP', () => {
		const value = 'v'.repeat(ATTR_VALUE_CAP);
		const evs = scan(['<a v="', value, '"/>']);
		expect(evs[0]).toEqual(['open', 'a', { v: value }, true]);
	});

	it('retains at most TEXT_RUN_CAP characters of a 16 MiB text run and says it truncated', () => {
		const evs: Ev[] = [];
		const s = new XmlScanner(recorder(evs));
		s.feed('<t>');
		const chunk = 'y'.repeat(64 * KiB);
		for (let fed = 0; fed < 16 * MiB; fed += chunk.length) s.feed(chunk);
		s.feed('</t>');
		s.end();
		const texts = evs.filter((e) => e[0] === 'text') as ['text', string, boolean][];
		expect(texts).toHaveLength(1);
		expect(texts[0][1].length).toBeLessThanOrEqual(TEXT_RUN_CAP);
		expect(texts[0][1].length).toBeGreaterThan(0);
		expect(texts[0][2]).toBe(true);
		expect(evs.at(-1)).toEqual(['close', 't']);
	});

	it('caps a CDATA run the same way', () => {
		const evs = scan(['<t><![CDATA[', 'z'.repeat(TEXT_RUN_CAP + 10), ']]></t>']);
		const text = evs[1] as ['text', string, boolean];
		expect(text[1].length).toBeLessThanOrEqual(TEXT_RUN_CAP);
		expect(text[2]).toBe(true);
	});

	it('does not buffer a long comment or processing instruction', () => {
		const evs = scan(['<a><!--', '-'.repeat(TAG_CAP * 2), 'x-->', '<?pi ', '?'.repeat(TAG_CAP * 2), '?>b</a>']);
		expect(evs).toEqual([
			['open', 'a', {}, false],
			['text', 'b', false],
			['close', 'a']
		]);
	});
});

describe('XmlScanner: nesting and well-formedness', () => {
	const nested = (n: number) => '<a>'.repeat(n) + '</a>'.repeat(n);

	it('accepts nesting to MAX_DEPTH', () => {
		expect(scan([nested(MAX_DEPTH)]).filter((e) => e[0] === 'open')).toHaveLength(MAX_DEPTH);
	});

	it('refuses nesting past MAX_DEPTH', () => {
		expect(kindOf(() => scan([nested(MAX_DEPTH + 1)]))).toBe('too-deep');
		expect(kindOf(() => scan(['<a>'.repeat(MAX_DEPTH) + '<b/>']))).toBe('too-deep');
	});

	it('refuses a close tag that does not match the open element', () => {
		expect(kindOf(() => scan(['<a><b></a></b>']))).toBe('malformed');
		expect(kindOf(() => scan(['</a>']))).toBe('malformed');
	});

	it('refuses malformed tags', () => {
		for (const bad of ['<a b></a>', '<a b=c></a>', '<a b="1"c="2"/>', '< a/>', '<a b="1" b="2"/>', '<1a/>']) {
			expect(kindOf(() => scan([bad])), bad).toBe('malformed');
		}
	});

	it('reports an input that ends inside an element or a tag as truncated', () => {
		expect(kindOf(() => scan(['<a><b>x</b>']))).toBe('truncated');
		expect(kindOf(() => scan(['<a><b x="1']))).toBe('truncated');
		expect(kindOf(() => scan(['<a><!-- x']))).toBe('truncated');
		expect(kindOf(() => scan(['<a><![CDATA[x']))).toBe('truncated');
	});

	it('flushes text that precedes a parse error so a reader keeps what it saw', () => {
		const evs: Ev[] = [];
		const s = new XmlScanner(recorder(evs));
		expect(kindOf(() => s.feed('<a><v>1</v><v>2</v></b>'))).toBe('malformed');
		expect(evs.filter((e) => e[0] === 'text').map((e) => e[1])).toEqual(['1', '2']);
	});
});
