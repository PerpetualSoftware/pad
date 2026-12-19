import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
	buildPdfLinks, externalHref, linkBox, resolveDestPage,
	PDF_MAX_ANNOTATIONS, PDF_MAX_LINK_AREA, PDF_MAX_LINK_URL, PDF_MAX_LINKS
} from './pdfLinks';

const origin = 'https://pad.test';
const viewport = {
	width: 200, height: 100,
	convertToViewportPoint: (x: number, y: number) => [x, 100 - y]
};
const rect = [20, 10, 80, 30];
const box = { left: 10, top: 70, width: 30, height: 20 };
const link = { annotationType: 2, subtype: 'Link', rect };
const ref = { num: 7, gen: 0 };
const doc = {
	numPages: 3,
	getDestination: async (id: string) => id === 'chapter' ? [ref] : null,
	getPageIndex: async () => 2
};
const active = () => false;

describe('externalHref', () => {
	it('accepts only absolute HTTP and HTTPS URLs allowed by the shared policy', () => {
		expect(PDF_MAX_LINK_URL).toBe(4096);
		for (const value of [
			'javascript:alert(1)', 'JaVaScRiPt:alert(1)', ' javascript:alert(1)', 'data:text/html,x',
			'file:///tmp/file', 'blob:https://h.test/1', 'mailto:a@h.test', 'tel:123', 'ftp://h.test',
			'/x', '//evil.test', 'https://u:p@h.test/', 'https://h.test/a\\b', 'https://h.test/\nx',
			'https://h.test/\u0000', 'https://h.test/\u007f', 'https://h.test/'.padEnd(4097, 'x'),
			42, {}, null, undefined
		]) expect(externalHref(value, origin), String(value)).toBeNull();
		const limit = 'https://h.test/'.padEnd(4096, 'x');
		expect(externalHref(limit, origin)).toBe(limit);
	});

	it.each([
		['https://example.test/a?b#c', 'https://example.test/a?b#c'],
		['http://example.test', 'http://example.test/'],
		['HTTPS://pad.test/doc', 'https://pad.test/doc'],
		['https://bücher.test/', 'https://xn--bcher-kva.test/']
	])('returns an absolute, normalized href for %s', (value, expected) => {
		expect(externalHref(value, origin)).toBe(expected);
	});
});

describe('linkBox', () => {
	it('converts both corners to percentages including page rotation', () => {
		expect(linkBox(rect, viewport)).toEqual(box);
		expect(linkBox(rect, {
			width: 100, height: 200, convertToViewportPoint: (x, y) => [y, x]
		})).toEqual({ left: 10, top: 10, width: 20, height: 30 });
	});

	it('normalizes reversed corners and clips before applying the area limit', () => {
		expect(PDF_MAX_LINK_AREA).toBe(0.9);
		expect(linkBox([220, 120, 40, -10], viewport)).toEqual({ left: 20, top: 0, width: 80, height: 100 });
		expect(linkBox([-1, 0, 180, 100], viewport)).toBeNull();
		expect(linkBox([0, 0, 200, 100], viewport)).toBeNull();
	});

	it('drops malformed, non-finite, empty and off-page rectangles', () => {
		for (const value of [
			null, {}, '1234', [], [1, 2, 3], [...rect, 1], [1, '2', 3, 4], [1, NaN, 3, 4],
			[1, 2, Infinity, 4], [1, 2, 1, 4], [1, 2, 3, 2], [-3, 0, -1, 10], [0, 100, 50, 110]
		]) expect(linkBox(value, viewport)).toBeNull();
		expect(linkBox(rect, { ...viewport, convertToViewportPoint: (x, y) => [x === 20 ? -Infinity : x, y] })).toBeNull();
	});
});

describe('resolveDestPage', () => {
	it('resolves named and explicit destinations to one-based pages', async () => {
		expect(await resolveDestPage('chapter', doc)).toBe(3);
		expect(await resolveDestPage('missing', doc)).toBeNull();
		expect(await resolveDestPage([ref, { name: 'XYZ' }], doc)).toBe(3);
		expect(await resolveDestPage([0], doc)).toBe(1);
	});

	it('drops malformed destinations, failed lookups and invalid page indexes', async () => {
		for (const dest of [null, false, 1, {}, [], [null], [{}], [[]], ['1'], [3], [-1], [0.5]]) {
			expect(await resolveDestPage(dest, doc)).toBeNull();
		}
		expect(await resolveDestPage([ref], { ...doc, getPageIndex: async () => 3 })).toBeNull();
		expect(await resolveDestPage('chapter', { ...doc, getDestination: async () => { throw new Error(); } })).toBeNull();
	});
});

describe('buildPdfLinks', () => {
	beforeEach(() => { vi.stubGlobal('location', { origin }); });
	afterEach(() => { vi.unstubAllGlobals(); });

	it('ignores malformed data, non-Links and alternate URL fields', async () => {
		const url = 'https://x.test';
		expect(await buildPdfLinks({ link }, viewport, doc, active)).toEqual([]);
		expect(await buildPdfLinks([
			null, 1, {}, { ...link, annotationType: 1, url }, { ...link, subtype: 'Text', url },
			{ ...link, unsafeUrl: url }, { ...link, url: 'mailto:a@b.test' }, { ...link, url, rect: null }
		], viewport, doc, active)).toEqual([]);
	});

	it('prefers a valid URL over a destination and accepts a recovered Launch URL', async () => {
		expect(await buildPdfLinks([
			{ ...link, url: 'https://x.test', dest: [1] },
			{ ...link, url: 'http://launch.test/file', newWindow: false }
		], viewport, doc, active)).toEqual([
			{ box, kind: 'external', href: 'https://x.test/' },
			{ box, kind: 'external', href: 'http://launch.test/file' }
		]);
	});

	it('keeps the next destination when a page reference lookup throws', async () => {
		const broken = { ...doc, getPageIndex: async () => { throw new Error('bad ref'); } };
		expect(await buildPdfLinks([{ ...link, dest: [ref] }, { ...link, dest: [1] }], viewport, broken, active))
			.toEqual([{ box, kind: 'page', page: 2 }]);
	});

	it('maps only the four page navigation names', async () => {
		const names = ['NextPage', 'PrevPage', 'FirstPage', 'LastPage', 'Print', 'nextpage', 'constructor', ['NextPage']];
		expect(await buildPdfLinks(names.map(action => ({ ...link, action })), viewport, doc, active))
			.toEqual(['next', 'prev', 'first', 'last'].map(action => ({ box, kind: 'nav', action })));
	});

	it('keeps the first 1,000 honored links', async () => {
		expect(PDF_MAX_LINKS).toBe(1000);
		const many = Array.from({ length: 1001 }, (_, i) => ({ ...link, url: `https://x.test/${i}` }));
		const links = await buildPdfLinks([null, ...many], viewport, doc, active);
		expect(links).toHaveLength(1000);
		expect(links.at(-1)).toEqual({ box, kind: 'external', href: 'https://x.test/999' });
	});

	it('examines at most 10,000 annotations, honored or not', async () => {
		expect(PDF_MAX_ANNOTATIONS).toBe(10_000);
		const ignored = Array.from({ length: 10_000 }, () => ({ annotationType: 1, subtype: 'Text', rect }));
		const links = await buildPdfLinks([...ignored, { ...link, url: 'https://x.test/late' }], viewport, doc, active);
		expect(links).toEqual([]);
		const within = await buildPdfLinks([...ignored.slice(1), { ...link, url: 'https://x.test/last' }], viewport, doc, active);
		expect(within).toEqual([{ box, kind: 'external', href: 'https://x.test/last' }]);
	});

	it('stops between lookups if canceled during a named destination', async () => {
		let canceled = false;
		const lookup = {
			...doc, getPageIndex: vi.fn(doc.getPageIndex),
			getDestination: vi.fn(async () => {
				canceled = true;
				return [ref];
			})
		};
		const entry = { ...link, dest: 'chapter' };
		expect(await buildPdfLinks([entry, entry], viewport, lookup, () => canceled)).toEqual([]);
		expect(lookup.getDestination).toHaveBeenCalledTimes(1);
		expect(lookup.getPageIndex).not.toHaveBeenCalled();
	});
});
