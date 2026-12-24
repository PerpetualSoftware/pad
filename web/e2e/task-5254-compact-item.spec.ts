import { test, expect } from './fixtures';
import { browserLogin, EDITOR_MOUNT_TIMEOUT } from './lib/collab-helpers';
import type { APIRequestContext, Page } from '@playwright/test';
import type { SuiteFixture } from './fixtures';

/**
 * TASK-5254: on a phone the item page opens with its properties collapsed to
 * the status row, so the body starts on the first screen. The other rows are
 * hidden with CSS only: they stay mounted, print, and keep an unsaved draft.
 */

test.setTimeout(60_000);

type Layout = 'balanced' | 'content-primary' | 'fields-primary';

async function seed(request: APIRequestContext, fixture: SuiteFixture, layout: Layout) {
	const headers = { Authorization: `Bearer ${fixture.apiToken}`, 'Content-Type': 'application/json' };
	const stamp = `${Date.now()}${Math.floor(Math.random() * 1000)}`;
	const base = `/api/v1/workspaces/${fixture.workspaceSlug}`;
	const coll = await request.post(`${base}/collections`, {
		headers,
		data: {
			name: `T5254c ${stamp}`,
			prefix: `TC${stamp.slice(-5)}`,
			settings: JSON.stringify({ layout, default_view: 'list' }),
			schema: JSON.stringify({
				fields: [
					{ key: 'note', label: 'Note', type: 'text' },
					{ key: 'status', label: 'Status', type: 'select', options: ['open', 'done'], default: 'open', terminal_options: ['done'] },
					{ key: 'owner', label: 'Owner', type: 'text' },
					{ key: 'score', label: 'Score', type: 'number' },
					{ key: 'stage', label: 'Stage', type: 'select', options: ['waiting_for_an_external_review'] }
				]
			})
		}
	});
	expect(coll.ok(), await coll.text()).toBeTruthy();
	const collSlug = (await coll.json()).slug as string;
	const made = await request.post(`${base}/collections/${collSlug}/items`, {
		headers,
		data: {
			title: `Compact item with a title that wraps ${stamp}`,
			fields: JSON.stringify({ status: 'open', note: 'printed note', owner: 'printed owner', score: 7, stage: 'waiting_for_an_external_review' }),
			tags: JSON.stringify(['alpha', 'beta']),
			content: 'Body text.'
		}
	});
	expect(made.ok(), await made.text()).toBeTruthy();
	const item = (await made.json()) as { slug: string; ref: string };
	return { collSlug, item };
}

async function open(page: Page, fixture: SuiteFixture, path: string) {
	await browserLogin(page);
	await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}/${path}`);
	// First mount of the page: its latency is not what these tests check.
	await expect(page.locator('.fields-panel').first()).toBeVisible({ timeout: EDITOR_MOUNT_TIMEOUT });
	await expect(rows(page, 'Assigned to')).toHaveCount(1);
}

const rows = (page: Page, label: string) =>
	page.locator(`.fields-panel .field-row:has(.field-label:text-is("${label}"))`);
const toggle = (page: Page) => page.locator('.fields-panel > button.fields-header');
const HIDDEN = ['Note', 'Owner', 'Score', 'Stage', 'Tags', 'Assigned to'];

async function expectNoSideScroll(page: Page, what: string) {
	const over = await page.evaluate(() => {
		const wide = [document.documentElement, ...document.querySelectorAll('.main-content, .item-pane')];
		return wide.filter((el) => el.scrollWidth > el.clientWidth).map((el) => `${el.className || el.tagName} ${el.scrollWidth}>${el.clientWidth}`);
	});
	expect(over, what).toEqual([]);
}

const setFactor = (page: Page, factor: string) =>
	page.evaluate((f) => document.documentElement.style.setProperty('--system-text-factor', f), factor);

test.describe('TASK-5254: compact item page on a phone', () => {
	test.beforeEach(({}, testInfo) => {
		test.skip(testInfo.project.name !== 'mobile-chromium', 'phones only');
	});

	for (const width of [320, 375, 412]) {
		test(`collapsed to the status row at ${width}px, and expands to every row`, async ({ page, fixture, request }) => {
			const { collSlug, item } = await seed(request, fixture, 'balanced');
			await page.setViewportSize({ width, height: 850 });
			await open(page, fixture, `${collSlug}/${item.slug}`);

			await expect(toggle(page)).toHaveText('Properties, 6 more');
			await expect(toggle(page)).toHaveAttribute('aria-expanded', 'false');
			expect((await toggle(page).boundingBox())!.height).toBeGreaterThanOrEqual(44);
			for (const label of HIDDEN) await expect(rows(page, label), label).toBeHidden();
			await expect(page.locator('.fields-header', { hasText: 'Assignment' })).toBeHidden();
			for (const factor of ['1', '3']) {
				await setFactor(page, factor);
				await expectNoSideScroll(page, `collapsed at factor ${factor}`);
			}
			await setFactor(page, '1');

			await rows(page, 'Status').locator('.select-trigger').tap();
			await page.locator('.bs-sheet .select-option', { hasText: 'Done' }).tap();
			await expect(rows(page, 'Status').locator('.select-label')).toHaveText('Done');

			await toggle(page).tap();
			await expect(toggle(page)).toHaveText('Properties');
			await expect(toggle(page)).toHaveAttribute('aria-expanded', 'true');
			for (const label of ['Status', ...HIDDEN]) await expect(rows(page, label), label).toBeVisible();
			for (const factor of ['1', '3']) {
				await setFactor(page, factor);
				await expectNoSideScroll(page, `expanded at factor ${factor}`);
			}
		});
	}

	test('a phone on its side is compact too', async ({ page, fixture, request }) => {
		const { collSlug, item } = await seed(request, fixture, 'balanced');
		await page.setViewportSize({ width: 852, height: 393 });
		await open(page, fixture, `${collSlug}/${item.slug}`);
		await expect(toggle(page)).toHaveAttribute('aria-expanded', 'false');
		await expect(rows(page, 'Status')).toBeVisible();
		await expect(rows(page, 'Note')).toBeHidden();
		const panel = (await page.locator('.fields-panel').boundingBox())!;
		expect((await toggle(page).boundingBox())!.width, 'the toggle spans both grid columns').toBeCloseTo(panel.width, 0);
		await expectNoSideScroll(page, 'landscape');
	});

	test('content-primary shows the toggle on a full row; fields-primary starts collapsed too', async ({ page, fixture, request }) => {
		const content = await seed(request, fixture, 'content-primary');
		await open(page, fixture, `${content.collSlug}/${content.item.slug}`);
		await expect(toggle(page)).toBeVisible();
		await expect(rows(page, 'Note')).toBeHidden();
		const panel = (await page.locator('.fields-panel').boundingBox())!;
		expect((await toggle(page).boundingBox())!.width).toBeCloseTo(panel.width, 0);

		const fields = await seed(request, fixture, 'fields-primary');
		await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}/${fields.collSlug}/${fields.item.slug}`);
		await expect(toggle(page)).toHaveAttribute('aria-expanded', 'false');
		await expect(rows(page, 'Note')).toBeHidden();
		await toggle(page).tap();
		await expect(rows(page, 'Note')).toBeVisible();

		// Open, narrow and at the largest text, neither layout widens the page.
		await page.setViewportSize({ width: 320, height: 740 });
		await setFactor(page, '3');
		await expectNoSideScroll(page, 'fields-primary');
		await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}/${content.collSlug}/${content.item.slug}`);
		await toggle(page).tap();
		await expect(rows(page, 'Score')).toBeVisible();
		await setFactor(page, '3');
		await expectNoSideScroll(page, 'content-primary');
	});

	test('the breadcrumb carries the ref once, without Home, on the item page and over a list', async ({ page, fixture, request }) => {
		const { collSlug, item } = await seed(request, fixture, 'balanced');
		await page.setViewportSize({ width: 320, height: 740 });
		await open(page, fixture, `${collSlug}/${item.slug}`);
		const crumbs = page.locator('.sticky-header .breadcrumb');
		await expect(crumbs.getByRole('link', { name: 'Home' })).toBeHidden();
		await expect(crumbs.locator('.sep:visible')).toHaveCount(1);
		const current = crumbs.locator('.current');
		await expect(current).toHaveText(item.ref);
		const cut = await current.evaluate((el) => el.scrollWidth - el.clientWidth);
		expect(cut, 'the ref is whole').toBeLessThanOrEqual(0);
		await expect(page.locator('.title-row .item-ref')).toBeHidden();

		await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}/${collSlug}?item=${item.ref}`);
		const pane = page.locator('.item-pane');
		await expect(pane.locator('.sticky-header .current')).toHaveText(item.ref);
		await expect(pane.locator('.title-row .item-ref')).toBeHidden();
		await expect(toggle(page)).toHaveAttribute('aria-expanded', 'false');
		await expectNoSideScroll(page, 'over a list');
	});

	test('print shows every row, the plain header and the ref while collapsed', async ({ page, fixture, request }) => {
		const { collSlug, item } = await seed(request, fixture, 'balanced');
		await open(page, fixture, `${collSlug}/${item.slug}`);
		await expect(rows(page, 'Note')).toBeHidden();
		await page.emulateMedia({ media: 'print' });
		for (const label of ['Status', ...HIDDEN]) await expect(rows(page, label), label).toBeVisible();
		await expect(page.locator('.title-row .item-ref')).toBeVisible();
		await expect(page.locator('.fields-header .fields-more')).toBeHidden();
		await expect(page.locator('.fields-header .fields-chevron')).toBeHidden();
	});

	test('a typed draft survives collapse and expand, with only its ordinary save', async ({ page, fixture, request }) => {
		const { collSlug, item } = await seed(request, fixture, 'balanced');
		await open(page, fixture, `${collSlug}/${item.slug}`);
		const writes: string[] = [];
		page.on('request', (req) => {
			if (req.method() === 'PATCH' && /\/items\/[^/]+$/.test(new URL(req.url()).pathname)) writes.push(req.postData() ?? '');
		});
		await toggle(page).tap();
		await toggle(page).tap();
		await toggle(page).tap();
		const input = rows(page, 'Note').locator('input');
		await input.fill('typed draft');
		await toggle(page).tap();
		await expect(input).toBeHidden();
		await toggle(page).tap();
		await expect(input).toHaveValue('typed draft');
		// Past the field's own typing delay, so a second save would be counted.
		await page.waitForTimeout(1500);
		expect(writes.length, writes.join('\n')).toBe(1);
		expect(writes[0]).toContain('typed draft');
		await expect(input).toHaveValue('typed draft');
	});
});

test('TASK-5254: with a fine pointer there is no toggle, at any width', async ({ page, fixture, request }, testInfo) => {
	test.skip(testInfo.project.name !== 'desktop-chromium', 'fine pointer');
	const { collSlug, item } = await seed(request, fixture, 'balanced');
	for (const width of [1440, 400]) {
		await page.setViewportSize({ width, height: 800 });
		await open(page, fixture, `${collSlug}/${item.slug}`);
		await expect(toggle(page)).toHaveCount(0);
		await expect(page.locator('div.fields-header').first()).toHaveText('Properties');
		for (const label of ['Status', ...HIDDEN]) await expect(rows(page, label), label).toBeVisible();
		await expect(page.locator('.title-row .item-ref')).toBeVisible();
		await expect(page.locator('.sticky-header .breadcrumb').getByRole('link', { name: 'Home' })).toBeVisible();
	}
});
