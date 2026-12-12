import type { APIRequestContext, Locator, Page } from '@playwright/test';
import { test, expect, type SuiteFixture } from './fixtures';
import { browserLogin } from './lib/collab-helpers';

const url = 'https://example.org/documentation/getting-started';
const text = 'example link';

async function openItem(page: Page, fixture: SuiteFixture, request: APIRequestContext) {
	const created = await request.post(`/api/v1/workspaces/${fixture.workspaceSlug}/collections/docs/items`, {
		headers: { Authorization: `Bearer ${fixture.apiToken}` },
		data: { title: `Touch fields ${Date.now()}`, content: `Read [${text}](${url}) for details.` },
	});
	expect(created.ok()).toBeTruthy();
	const item = await created.json();
	await browserLogin(page);
	await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}/docs?item=${item.ref}`);
	await expect(page.locator('.editor-content .ProseMirror a', { hasText: text })).toBeVisible({ timeout: 15000 });
}

async function fontSize(field: Locator) {
	await expect(field).toBeVisible();
	return field.evaluate(el => parseFloat(getComputedStyle(el).fontSize));
}

test('text entry respects the touch floor and preserves the title size', async ({ page, fixture, request }, info) => {
	const mobile = info.project.name === 'mobile-chromium';
	await openItem(page, fixture, request);
	for (const width of mobile ? [360, 393] : [page.viewportSize()!.width]) {
		await page.setViewportSize({ width, height: page.viewportSize()!.height });
		for (const selector of ['#item-comments .compose .ProseMirror', '.fields-panel .assignment-select', '.fields-panel .field-input']) {
			const size = await fontSize(page.locator(selector).first());
			if (mobile) expect(size, selector).toBeGreaterThanOrEqual(16);
			else expect(size, selector).toBeLessThan(16);
		}
		await page.locator('button.title').first().click();
		const title = page.locator('textarea.title-input');
		expect(await fontSize(title)).toBeCloseTo(22.4);
		await title.blur();
		if (mobile) {
			const overflow = await page.locator('.fields-panel .field-row').evaluateAll(rows =>
				rows.filter(row => row.scrollWidth > row.clientWidth + 1).map(row => row.textContent));
			expect(overflow).toEqual([]);
		}
	}
});
