import { test, expect } from './fixtures';
import type { APIRequestContext, Page } from '@playwright/test';
import { readFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { browserLogin, seedDoc } from './lib/collab-helpers';
import { CdpTouch, DESKTOP, TILE, VIEWER, VIEWER_FALLBACK, itemUrl, viewerDownloadAnchor } from './lib/attachment-viewer';
import type { SuiteFixture } from './fixtures';

/**
 * THE IN-PANE SPREADSHEET PREVIEW, IN A REAL BROWSER AGAINST THE BUILT BINARY
 * (TASK-4076).
 *
 * Read from the real server: the type it STORES for each upload (the preview
 * claims a type by MIME, never by name, so the stored value is what decides the
 * arm), the bytes it serves, and the CSP it sends. The fixtures are generated
 * (fixtures/sheets/ORIGIN.md); the readers' structure-by-structure coverage is
 * the unit suites under src/lib/attachments/sheets/.
 */

const HERE = dirname(fileURLToPath(import.meta.url));
const SHEETS = resolve(HERE, 'fixtures', 'sheets');
const XLSX = 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet';
const ODS = 'application/vnd.oasis.opendocument.spreadsheet';
const XLS = 'application/vnd.ms-excel';

const ARM = `${VIEWER} .lightbox-spreadsheet`;
const PICKER = `${ARM} select.attachment-sheet-picker`;
const TABLE_SCROLL = `${ARM} .attachment-table-scroll`;

/** Document-level CSP violations and console refusals, recorded from before the app loads. */
async function instrument(page: Page): Promise<{ console: string[]; errors: string[] }> {
	const seen = { console: [] as string[], errors: [] as string[] };
	await page.addInitScript(() => {
		(window as unknown as { __csp: string[] }).__csp = [];
		document.addEventListener('securitypolicyviolation', (e) => {
			(window as unknown as { __csp: string[] }).__csp.push(`${e.violatedDirective} ${e.blockedURI}`);
		});
	});
	page.on('console', (m) => {
		if (m.type() !== 'error') return;
		const t = m.text();
		if (/Content Security Policy|Refused to/i.test(t)) seen.console.push(t.slice(0, 200));
	});
	page.on('pageerror', (e) => seen.errors.push(String(e).slice(0, 200)));
	return seen;
}

async function violations(page: Page, seen: { console: string[] }): Promise<string[]> {
	const doc = await page.evaluate(() => (window as unknown as { __csp?: string[] }).__csp ?? []);
	return [...doc, ...seen.console];
}

/** Upload one fixture and return what the server stored: its id and MIME (`mime`, handlers_attachments.go upload response). */
async function upload(
	fixture: SuiteFixture,
	request: APIRequestContext,
	itemId: string,
	file: string,
	declared: string
): Promise<{ id: string; mime: string }> {
	const resp = await request.post(`/api/v1/workspaces/${fixture.workspaceSlug}/attachments?item_id=${encodeURIComponent(itemId)}`, {
		headers: { Authorization: `Bearer ${fixture.apiToken}` },
		multipart: { file: { name: file, mimeType: declared, buffer: readFileSync(resolve(SHEETS, file)) } }
	});
	expect(resp.ok(), await resp.text()).toBe(true);
	return (await resp.json()) as { id: string; mime: string };
}

async function openSheet(page: Page, fixture: SuiteFixture, request: APIRequestContext, title: string, file: string, declared: string, stored: string) {
	await browserLogin(page);
	const doc = await seedDoc(fixture, request, title);
	const row = await upload(fixture, request, doc.id, file, declared);
	// THE SERVER'S WORD FIRST (CONVE-4093): the stored type, then the served one.
	expect(row.mime).toBe(stored);
	const head = await request.head(`/api/v1/workspaces/${fixture.workspaceSlug}/attachments/${row.id}`, {
		headers: { Authorization: `Bearer ${fixture.apiToken}` }
	});
	expect(head.headers()['content-type']).toContain(stored);
	await page.goto(itemUrl(fixture, doc.slug));
	await expect(page.locator(TILE)).toHaveCount(1);
	await page.locator(`${TILE}[aria-label*="${file}"]`).click();
	await expect(page.locator(VIEWER)).toBeVisible();
	return row;
}

test.describe('attachment viewer — spreadsheet preview (TASK-4076), desktop', () => {
	test.describe.configure({ timeout: 60_000 });
	test.beforeEach(async ({ page }, testInfo) => {
		test.skip(testInfo.project.name !== 'desktop-chromium', 'desktop legs only');
		await page.setViewportSize(DESKTOP);
	});

	test('XLSX: header and a known cell, the real sheet names, sheet 2, the disclosures, and no CSP violation', async ({ page, fixture, request }) => {
		const seen = await instrument(page);
		// Declared as a zip, as a browser might: the server stores the type from the bytes and the name.
		await openSheet(page, fixture, request, 'Sheet E1 xlsx', 'two-sheets.xlsx', 'application/zip', XLSX);
		await expect(page.locator(`${ARM} th`).first()).toHaveText('Item');
		await expect(page.locator(`${ARM} td`, { hasText: 'Known cell: alpha-bravo' })).toHaveCount(1);
		// A formula column shows its cached value; the date format is applied.
		await expect(page.locator(`${ARM} tbody tr`).first().locator('td')).toHaveText(['Widget 001', '8', '5.2', '41.6', '2023-03-16', 'Known cell: alpha-bravo']);
		// The very hidden sheet is not listed; the hidden one is, marked.
		await expect(page.locator(`${PICKER} option`)).toHaveText(['Summary', 'Details (hidden)']);
		await expect(page.locator(ARM)).toContainText("1 sheet isn't shown (very hidden or chart sheets).");
		await expect(page.locator(ARM)).toContainText("Numbers are shown as stored, without the workbook's number formatting.");
		await expect(page.locator(ARM)).toContainText('Formulas show their last saved values.');
		await expect(page.locator(VIEWER_FALLBACK)).toHaveCount(0);

		await page.locator(PICKER).selectOption({ label: 'Details (hidden)' });
		await expect(page.locator(`${ARM} th`).first()).toHaveText('Region');
		await expect(page.locator(`${ARM} td`, { hasText: 'Second sheet known cell' })).toHaveCount(1);
		await expect(page.locator(ARM)).not.toContainText('Formulas show their last saved values.');
		// Nothing from the file became markup.
		await expect(page.locator(`${ARM} :is(a, img, iframe, script, object, embed)`)).toHaveCount(0);

		expect(await violations(page, seen), 'CSP violations').toEqual([]);
		expect(seen.errors, 'page errors').toEqual([]);
	});

	test('XLSX written by openpyxl: header, a known cell, a full first row, the picker, the disclosures, the hidden sheet, and no CSP violation', async ({ page, fixture, request }) => {
		const seen = await instrument(page);
		await openSheet(page, fixture, request, 'Sheet E1 openpyxl', 'openpyxl.xlsx', 'application/zip', XLSX);
		await expect(page.locator(`${ARM} th`).first()).toHaveText('Item');
		await expect(page.locator(`${ARM} td`, { hasText: 'Known openpyxl cell' })).toHaveCount(1);
		// openpyxl writes no cached value for a formula, so Total is empty; Shipped has a custom
		// date format, which the preview does not apply (the stored serial); Due has the built-in
		// date format 14, shown as an ISO date.
		await expect(page.locator(`${ARM} tbody tr`).first().locator('td')).toHaveText(['Anvil', '3', '1.25', '', '45352', 'Line 1', '2024-04-01']);
		await expect(page.locator(`${PICKER} option`)).toHaveText(['Ledger', 'Archive (hidden)']);
		// The very hidden sheet and the chart sheet are omitted, and the disclosure counts both.
		await expect(page.locator(ARM)).toContainText("2 sheets aren't shown (very hidden or chart sheets).");
		await expect(page.locator(ARM)).toContainText("Numbers are shown as stored, without the workbook's number formatting.");
		await expect(page.locator(ARM)).toContainText('Formulas show their last saved values. Formulas with no saved value are shown empty.');
		await expect(page.locator(VIEWER_FALLBACK)).toHaveCount(0);

		await page.locator(PICKER).selectOption({ label: 'Archive (hidden)' });
		// Archive's only row is its first, which the preview renders as the header.
		await expect(page.locator(`${ARM} th`).first()).toHaveText('Hidden openpyxl cell');
		await expect(page.locator(ARM)).not.toContainText('Formulas show their last saved values.');
		await expect(page.locator(`${ARM} :is(a, img, iframe, script, object, embed)`)).toHaveCount(0);

		expect(await violations(page, seen), 'CSP violations').toEqual([]);
		expect(seen.errors, 'page errors').toEqual([]);
	});

	test('ODS: header and a known cell, the sheet names, sheet 2, and no CSP violation', async ({ page, fixture, request }) => {
		const seen = await instrument(page);
		await openSheet(page, fixture, request, 'Sheet E1 ods', 'two-sheets.ods', ODS, ODS);
		await expect(page.locator(`${ARM} th`).first()).toHaveText('Part');
		await expect(page.locator(`${ARM} td`, { hasText: 'Known ODS cell' })).toHaveCount(1);
		await expect(page.locator(`${PICKER} option`)).toHaveText(['Inventory', 'Notes']);
		await expect(page.locator(ARM)).toContainText('Formulas show their last saved values.');
		await page.locator(PICKER).selectOption({ label: 'Notes' });
		await expect(page.locator(`${ARM} td`, { hasText: 'ODS second sheet cell' })).toHaveCount(1);
		expect(await violations(page, seen), 'CSP violations').toEqual([]);
		expect(seen.errors, 'page errors').toEqual([]);
	});

	test('CSP control: the instrument does see a violation on this page', async ({ page, fixture, request }) => {
		const seen = await instrument(page);
		await openSheet(page, fixture, request, 'Sheet CSP control', 'two-sheets.ods', ODS, ODS);
		await expect(page.locator(`${ARM} th`).first()).toHaveText('Part');
		// An inline event handler: refused by the app CSP's `script-src-attr 'none'`.
		await page.evaluate(() => {
			const img = document.createElement('img');
			img.setAttribute('onerror', 'window.__attrRan = true');
			img.src = '/does-not-exist.png';
			document.body.appendChild(img);
		});
		await expect.poll(async () => (await violations(page, seen)).join('\n'), { timeout: 5000 }).toMatch(/script-src-attr/);
		expect(await page.evaluate(() => (window as unknown as { __attrRan?: boolean }).__attrRan ?? false)).toBe(false);
	});

	test('.xls (legacy BIFF) gets the fallback arm with Download, and its bytes are never requested', async ({ page, fixture, request }) => {
		const downloads: string[] = [];
		page.on('request', (r) => {
			if (/\/attachments\/[0-9a-f-]+(\?|$)/.test(r.url()) && r.method() === 'GET' && r.resourceType() === 'fetch') downloads.push(r.url());
		});
		await openSheet(page, fixture, request, 'Sheet xls', 'legacy.xls', XLS, XLS);
		await expect(page.locator(VIEWER_FALLBACK)).toBeVisible();
		await expect(page.locator(ARM)).toHaveCount(0);
		await expect(viewerDownloadAnchor(page)).toBeVisible();
		expect(downloads).toEqual([]);
	});
});

test.describe('attachment viewer — spreadsheet preview (TASK-4076), phone', () => {
	test.describe.configure({ timeout: 60_000 });
	test.beforeEach(async ({}, testInfo) => {
		test.skip(testInfo.project.name !== 'mobile-chromium', 'mobile legs only');
	});

	test('the sheet scrolls by touch on both axes', async ({ page, fixture, request }) => {
		await openSheet(page, fixture, request, 'Sheet touch', 'two-sheets.xlsx', XLSX, XLSX);
		const region = page.locator(TABLE_SCROLL);
		await expect(page.locator(`${ARM} th`).first()).toHaveText('Item');
		const dims = await region.evaluate((el) => ({ sw: el.scrollWidth, cw: el.clientWidth, sh: el.scrollHeight, ch: el.clientHeight }));
		expect(dims.sw, 'wider than the phone').toBeGreaterThan(dims.cw);
		expect(dims.sh, 'taller than the stage').toBeGreaterThan(dims.ch);

		const box = (await region.boundingBox())!;
		const touch = await CdpTouch.attach(page);
		const x0 = box.x + box.width * 0.7;
		const y0 = box.y + box.height * 0.7;
		await touch.down(0, x0, y0);
		for (let i = 1; i <= 10; i++) await touch.move(0, x0 - i * 15, y0 - i * 15);
		await touch.lift(0);
		await expect.poll(() => region.evaluate((el) => el.scrollLeft), { timeout: 3000 }).toBeGreaterThan(0);
		await expect.poll(() => region.evaluate((el) => el.scrollTop), { timeout: 3000 }).toBeGreaterThan(0);
		// Still the same attachment: the swipe scrolled the table, it did not page or close.
		await expect(page.locator(ARM)).toHaveCount(1);
	});
});
