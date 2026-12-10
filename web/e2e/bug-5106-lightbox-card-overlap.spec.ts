import { test, expect } from './fixtures';
import type { APIRequestContext, Locator, Page } from '@playwright/test';
import { readFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { browserLogin, seedDoc } from './lib/collab-helpers';
import { TILE, VIEWER, VIEWER_META, VIEWER_TOOLBAR, itemUrl, uploadAttachment } from './lib/attachment-viewer';
import { buildMultiPagePdf } from './lib/pdf-fixtures';
import type { SuiteFixture } from './fixtures';

/**
 * BUG-5106: on the document arms of the attachment viewer (CSV table, spreadsheet,
 * text, PDF) the floating chrome painted over the card. At desktop the card layer
 * spanned the whole viewport, so the bottom-left caption (`.lightbox-meta`) sat on
 * top of the table's row-count line and the top-centre toolbar on the card's top
 * edge. The loader status lines were white text on the table card's light
 * background in light theme.
 *
 * jsdom does not lay out, so overlap is measured here from real boxes, at the
 * desktop size the bug was seen at and at a phone size, in light theme (the theme
 * the contrast half of the bug was seen in).
 */

const HERE = dirname(fileURLToPath(import.meta.url));
const SHEETS = resolve(HERE, 'fixtures', 'sheets');
const XLSX = 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet';

const CARD = `${VIEWER} :is(.lightbox-text-scroll, .lightbox-pdf-scroll)`;
const TABLE_COUNT = `${VIEWER} .attachment-table-count`;
const STATUS = `${VIEWER} .lightbox-text-status`;

const DESKTOP_1280 = { width: 1280, height: 800 };
const PHONE = { width: 390, height: 844 };

const CSV_BODY = [
	'Item,Qty,Unit price,Total,Updated,Note',
	...Array.from({ length: 80 }, (_, i) => `Widget ${String(i + 1).padStart(3, '0')},${i + 1},${i + 1.5},${(i + 1) * 3},2023-03-${String((i % 28) + 1).padStart(2, '0')},row ${i + 1} note`)
].join('\n');
const MD_BODY = `# Overlap heading\n\n${'Filler paragraph for a tall card. '.repeat(300)}\n`;

type Box = { x: number; y: number; width: number; height: number };

/** True when two boxes share any area (touching edges is not an overlap). */
function intersects(a: Box, b: Box): boolean {
	return a.x < b.x + b.width && b.x < a.x + a.width && a.y < b.y + b.height && b.y < a.y + a.height;
}

async function box(loc: Locator, what: string): Promise<Box> {
	const b = await loc.boundingBox();
	if (!b) throw new Error(`${what} has no box`);
	return b;
}

async function openAttachment(
	page: Page,
	fixture: SuiteFixture,
	request: APIRequestContext,
	title: string,
	file: { name: string; mime: string; bytes: Buffer },
	beforeOpen?: () => Promise<void>
) {
	await page.emulateMedia({ colorScheme: 'light' });
	await browserLogin(page);
	const doc = await seedDoc(fixture, request, title);
	await uploadAttachment(fixture, request, doc.id, file.name, file.mime, file.bytes);
	await page.goto(itemUrl(fixture, doc.slug));
	await expect.poll(() => page.evaluate(() => document.documentElement.getAttribute('data-theme'))).toBe('light');
	await expect(page.locator(TILE)).toHaveCount(1);
	if (beforeOpen) await beforeOpen();
	await page.locator(TILE).first().click();
	await expect(page.locator(VIEWER)).toBeVisible();
	await expect(page.locator(CARD)).toBeVisible();
}

/** The chrome never shares area with the card: caption and toolbar both. */
async function expectChromeClearOfCard(page: Page) {
	const card = await box(page.locator(CARD), 'card');
	const meta = await box(page.locator(VIEWER_META), 'caption');
	const toolbar = await box(page.locator(VIEWER_TOOLBAR), 'toolbar');
	expect(intersects(meta, card), `caption ${JSON.stringify(meta)} overlaps card ${JSON.stringify(card)}`).toBe(false);
	expect(intersects(toolbar, card), `toolbar ${JSON.stringify(toolbar)} overlaps card ${JSON.stringify(card)}`).toBe(false);
}

const SIZES = [
	{ label: 'desktop 1280x800', size: DESKTOP_1280 },
	{ label: 'phone 390x844', size: PHONE }
];

test.describe('BUG-5106: the viewer chrome never covers a document card', () => {
	test.describe.configure({ timeout: 60_000 });
	test.beforeEach(async ({}, testInfo) => {
		// Each leg sets its own viewport; the phone leg's sheet layout follows the
		// viewport width, so one project covers both.
		test.skip(testInfo.project.name !== 'desktop-chromium', 'viewport set per leg');
	});

	for (const { label, size } of SIZES) {
		test(`CSV table arm, ${label}: caption clear of the row count, toolbar clear of the card`, async ({ page, fixture, request }) => {
			await page.setViewportSize(size);
			await openAttachment(page, fixture, request, `BUG-5106 csv ${label}`, {
				name: 'quarterly-report.csv',
				mime: 'text/csv',
				bytes: Buffer.from(CSV_BODY, 'utf8')
			});
			await expect(page.locator(TABLE_COUNT)).toBeVisible();
			const meta = await box(page.locator(VIEWER_META), 'caption');
			const count = await box(page.locator(TABLE_COUNT), 'row count');
			expect(intersects(meta, count), `caption ${JSON.stringify(meta)} overlaps row count ${JSON.stringify(count)}`).toBe(false);
			await expectChromeClearOfCard(page);
		});

		test(`XLSX spreadsheet arm, ${label}: caption and toolbar clear of the card`, async ({ page, fixture, request }) => {
			await page.setViewportSize(size);
			await openAttachment(page, fixture, request, `BUG-5106 xlsx ${label}`, {
				name: 'two-sheets.xlsx',
				mime: XLSX,
				bytes: readFileSync(resolve(SHEETS, 'two-sheets.xlsx'))
			});
			await expect(page.locator(`${VIEWER} .lightbox-spreadsheet th`).first()).toHaveText('Item');
			await expect(page.locator(TABLE_COUNT)).toBeVisible();
			const meta = await box(page.locator(VIEWER_META), 'caption');
			const count = await box(page.locator(TABLE_COUNT), 'row count');
			expect(intersects(meta, count), `caption ${JSON.stringify(meta)} overlaps row count ${JSON.stringify(count)}`).toBe(false);
			await expectChromeClearOfCard(page);
		});
	}

	/**
	 * Close stacks above every arm's content (round 2). The table preview's sticky
	 * header (`th`, `z-index: 1`) shared the backdrop's stacking context with Close
	 * (also `z-index: 1`) and came later in the DOM, so on the phone sheet, where the
	 * table reaches the top of the screen, it painted over Close and took its
	 * clicks. Asserted by hit-testing, not by z-index: the element at the centre of
	 * Close's box must be Close, and a real click on it must close the viewer.
	 */
	async function expectCloseOnTopAndWorking(page: Page) {
		// Scroll every scroller above the header row to its end, so the sticky
		// header is pinned at the top of its scroller wherever that sits (on the
		// spreadsheet the sheet notes start above it and scroll away first).
		await page.locator(`${VIEWER} th`).first().evaluate((th) => {
			for (let el = th.parentElement; el; el = el.parentElement) {
				const o = getComputedStyle(el).overflowY;
				if ((o === 'auto' || o === 'scroll') && el.scrollHeight > el.clientHeight) el.scrollTop = el.scrollHeight;
			}
		});
		await page.evaluate(() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))));
		const close = page.locator(VIEWER).getByRole('button', { name: 'Close', exact: true });
		const b = await box(close, 'Close');
		const hit = await page.evaluate(
			([x, y]) => {
				const el = document.elementFromPoint(x, y);
				return { onClose: !!el?.closest('.lightbox-close'), what: el ? `${el.tagName.toLowerCase()}.${[...el.classList].join('.')}` : 'nothing' };
			},
			[b.x + b.width / 2, b.y + b.height / 2]
		);
		expect(hit.onClose, `element at Close's centre is ${hit.what}`).toBe(true);
		await close.click({ timeout: 5_000 });
		await expect(page.locator(VIEWER)).toHaveCount(0);
	}

	for (const { label, size } of SIZES) {
		test(`CSV table arm, ${label}: Close is on top of the table and closes the viewer`, async ({ page, fixture, request }) => {
			await page.setViewportSize(size);
			await openAttachment(page, fixture, request, `BUG-5106 csv close ${label}`, {
				name: 'quarterly-report.csv',
				mime: 'text/csv',
				bytes: Buffer.from(CSV_BODY, 'utf8')
			});
			await expect(page.locator(`${VIEWER} .lightbox-table th`).first()).toHaveText('Item');
			await expectCloseOnTopAndWorking(page);
		});

		test(`XLSX spreadsheet arm, ${label}: Close is on top of the sheet and closes the viewer`, async ({ page, fixture, request }) => {
			await page.setViewportSize(size);
			await openAttachment(page, fixture, request, `BUG-5106 xlsx close ${label}`, {
				name: 'two-sheets.xlsx',
				mime: XLSX,
				bytes: readFileSync(resolve(SHEETS, 'two-sheets.xlsx'))
			});
			await expect(page.locator(`${VIEWER} .lightbox-spreadsheet th`).first()).toHaveText('Item');
			await expectCloseOnTopAndWorking(page);
		});
	}

	test('text arm, desktop 1280x800: caption and toolbar clear of a tall card', async ({ page, fixture, request }) => {
		await page.setViewportSize(DESKTOP_1280);
		await openAttachment(page, fixture, request, 'BUG-5106 text', {
			name: 'notes.md',
			mime: 'text/markdown',
			bytes: Buffer.from(MD_BODY, 'utf8')
		});
		await expect(page.locator(`${VIEWER} .lightbox-text-body`)).toBeVisible();
		await expectChromeClearOfCard(page);
	});

	test('PDF arm, desktop 1280x800: caption and toolbar clear of the card', async ({ page, fixture, request }) => {
		await page.setViewportSize(DESKTOP_1280);
		await openAttachment(page, fixture, request, 'BUG-5106 pdf', {
			name: 'report.pdf',
			mime: 'application/pdf',
			bytes: buildMultiPagePdf(2)
		});
		await expectChromeClearOfCard(page);
	});

	/** WCAG contrast of an element's text against the first painted background at or above it. */
	async function contrastOf(loc: Locator): Promise<{ ratio: number; fg: string; bg: string }> {
		const { fg, bg } = await loc.evaluate((el) => {
			const fgc = getComputedStyle(el).color;
			let node: Element | null = el;
			let bgc = 'rgba(0, 0, 0, 0)';
			while (node) {
				const c = getComputedStyle(node).backgroundColor;
				if (c && c !== 'transparent' && !/rgba\(.*,\s*0\)$/.test(c)) {
					bgc = c;
					break;
				}
				node = node.parentElement;
			}
			return { fg: fgc, bg: bgc };
		});
		const rgb = (c: string) => (c.match(/[\d.]+/g) ?? []).slice(0, 3).map(Number);
		const lum = ([r, g, b]: number[]) => {
			const ch = (v: number) => {
				const x = v / 255;
				return x <= 0.03928 ? x / 12.92 : ((x + 0.055) / 1.055) ** 2.4;
			};
			return 0.2126 * ch(r) + 0.7152 * ch(g) + 0.0722 * ch(b);
		};
		const [l1, l2] = [lum(rgb(fg)), lum(rgb(bg))].sort((a, b) => b - a);
		return { ratio: (l1 + 0.05) / (l2 + 0.05), fg, bg };
	}

	// The preview's byte fetch: a GET `fetch` of the attachment itself (not a
	// thumbnail image, not a sub-resource).
	const BYTES = /\/attachments\/[0-9a-f-]+(\?|$)/;

	test('the Loading status line reads on the table card in light theme', async ({ page, fixture, request }) => {
		await page.setViewportSize(DESKTOP_1280);
		await openAttachment(
			page,
			fixture,
			request,
			'BUG-5106 status',
			{ name: 'held.csv', mime: 'text/csv', bytes: Buffer.from(CSV_BODY, 'utf8') },
			// Hold the byte fetch so the loader stays on "Loading preview…".
			() =>
				page.route(BYTES, (route) => {
					if (route.request().resourceType() === 'fetch' && route.request().method() === 'GET') return;
					return route.continue();
				})
		);
		await expect(page.locator(STATUS)).toHaveText('Loading preview…');
		const c = await contrastOf(page.locator(STATUS));
		expect(c.ratio, `status ${c.fg} on ${c.bg}`).toBeGreaterThanOrEqual(4.5);
	});

	test('the error line reads on the table card in light theme', async ({ page, fixture, request }) => {
		await page.setViewportSize(DESKTOP_1280);
		await openAttachment(
			page,
			fixture,
			request,
			'BUG-5106 error',
			{ name: 'broken.csv', mime: 'text/csv', bytes: Buffer.from(CSV_BODY, 'utf8') },
			() =>
				page.route(BYTES, (route) => {
					if (route.request().resourceType() === 'fetch' && route.request().method() === 'GET') return route.fulfill({ status: 500, body: 'boom' });
					return route.continue();
				})
		);
		const line = page.locator(`${VIEWER} .lightbox-table .lightbox-error-text`);
		await expect(line).toHaveText("This file couldn't be loaded.");
		const c = await contrastOf(line);
		expect(c.ratio, `error ${c.fg} on ${c.bg}`).toBeGreaterThanOrEqual(4.5);
	});
});
