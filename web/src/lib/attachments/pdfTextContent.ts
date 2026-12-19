import type { TextContent } from 'pdfjs-dist/types/src/display/api';

export const PDF_MAX_TEXT_ITEMS = 20_000;
export const PDF_MAX_TEXT_CHARS = 1_000_000;

/** Keep whole text runs so pdf.js measures each string against its original width. */
export function capTextContent(content: TextContent, maxItems: number, maxChars: number): TextContent {
	let count = 0;
	let chars = 0;
	for (const [index, item] of content.items.entries()) {
		if (!('str' in item)) continue;
		chars += item.str.length;
		if (++count > maxItems || chars > maxChars) {
			return { ...content, items: content.items.slice(0, index) };
		}
	}
	return content;
}
