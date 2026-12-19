import { describe, expect, it } from 'vitest';
import type { TextContent, TextItem } from 'pdfjs-dist/types/src/display/api';
import { capTextContent, PDF_MAX_TEXT_CHARS, PDF_MAX_TEXT_ITEMS } from './pdfTextContent';

function text(str: string): TextItem {
	return { str, dir: 'ltr', transform: [], width: 10, height: 12, fontName: 'f1', hasEOL: false };
}

describe('capTextContent', () => {
	const content: TextContent = {
		items: [text('ab'), text('cde'), text('f')],
		styles: { f1: { fontFamily: 'sans-serif', ascent: 1, descent: 0, vertical: false } },
		lang: 'en'
	};

	it('keeps the first items in order and leaves styles, language and input untouched', () => {
		expect(PDF_MAX_TEXT_ITEMS).toBe(20_000);
		const capped = capTextContent(content, 2, PDF_MAX_TEXT_CHARS);
		expect(capped.items).toEqual([text('ab'), text('cde')]);
		expect(capped.styles).toBe(content.styles);
		expect(capped.lang).toBe(content.lang);
		expect(content.items).toHaveLength(3);
	});

	it('stops at the first whole string that would exceed the character budget', () => {
		expect(PDF_MAX_TEXT_CHARS).toBe(1_000_000);
		expect(capTextContent(content, 3, 5).items).toEqual([text('ab'), text('cde')]);
		expect(capTextContent(content, 3, 4).items).toEqual([text('ab')]);
		expect(capTextContent(content, 3, 1).items).toEqual([]);
	});

	it('counts only text entries toward the item and character limits', () => {
		const marker = { type: 'beginMarkedContent', id: 'marker' };
		const items = [marker, ...content.items];
		expect(capTextContent({ ...content, items }, 2, 5).items).toEqual([marker, text('ab'), text('cde')]);
	});
});
