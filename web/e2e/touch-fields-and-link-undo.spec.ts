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
	// A phone opens with these rows collapsed (TASK-5254).
	if (mobile) await page.locator('button.fields-header').tap();
	for (const width of mobile ? [360, 393] : [page.viewportSize()!.width]) {
		await page.setViewportSize({ width, height: page.viewportSize()!.height });
		for (const selector of ['#item-comments .compose .ProseMirror', '.fields-panel .assignment-select', '.fields-panel .field-input']) {
			const size = await fontSize(page.locator(selector).first());
			if (mobile) expect(size, selector).toBeGreaterThanOrEqual(16);
			else expect(size, selector).toBeLessThan(16);
		}
		await page.locator('button.title').first().click();
		const title = page.locator('textarea.title-input');
		// 1.6em of the page text: 14px on desktop, 16px on a phone.
		expect(await fontSize(title)).toBeCloseTo(mobile ? 25.6 : 22.4);
		await title.blur();
		if (mobile) {
			const overflow = await page.locator('.fields-panel .field-row').evaluateAll(rows =>
				rows.filter(row => row.scrollWidth > row.clientWidth + 1).map(row => row.textContent));
			expect(overflow).toEqual([]);
		}
	}
});

async function touchTargets(controls: Locator, count: number) {
	await expect(controls).toHaveCount(count);
	for (const control of await controls.all()) {
		await expect(control).toBeInViewport({ ratio: 1 });
		await expect.poll(async () => {
			const box = await control.boundingBox();
			return box && Math.min(box.width, box.height);
		}).toBeGreaterThanOrEqual(44);
	}
}

for (const width of [360, 393]) {
	test.describe(`touch link popover at ${width}px`, () => {
		test.beforeEach(async ({ page, fixture, request }, info) => {
			test.skip(info.project.name !== 'mobile-chromium');
			await page.setViewportSize({ width, height: 800 });
			await page.emulateMedia({ colorScheme: width === 360 ? 'light' : 'dark', reducedMotion: 'reduce' });
			await openItem(page, fixture, request);
			await page.locator('.editor-content .ProseMirror a', { hasText: text }).tap();
		});

		test('the URL input fits alongside Save and Cancel', async ({ page }) => {
			const popover = page.locator('.link-popover');
			await popover.getByRole('button', { name: 'Edit link' }).tap();
			expect(await fontSize(popover.locator('input'))).toBeGreaterThanOrEqual(16);
			await expect(popover).toBeInViewport({ ratio: 1 });
			await touchTargets(popover.locator('button'), 2);
		});

		test('link actions fit and Undo restores the link', async ({ page }) => {
			const popover = page.locator('.link-popover');
			await expect(popover).toBeInViewport({ ratio: 1 });
			await touchTargets(popover.locator('a, button'), 4);
			await popover.getByRole('button', { name: 'Remove link' }).tap();
			const link = page.locator('.editor-content .ProseMirror a', { hasText: text });
			await expect(link).toHaveCount(0);
			const toast = page.locator('.toast', { hasText: 'Link removed' });
			await touchTargets(toast.locator('button'), 2);
			await toast.getByRole('button', { name: 'Undo' }).tap();
			await expect(link).toHaveAttribute('data-href', url);
		});
	});
}

test('desktop link buttons stay compact', async ({ page, fixture, request }, info) => {
	test.skip(info.project.name !== 'desktop-chromium');
	await openItem(page, fixture, request);
	await page.locator('.editor-content .ProseMirror a', { hasText: text }).click();
	const buttons = page.locator('.link-popover .link-btn');
	await expect(buttons).toHaveCount(3);
	await expect.poll(() => buttons.evaluateAll(nodes => {
		const boxes = nodes.map(node => node.getBoundingClientRect());
		return boxes.map(({ width, height, left }, i) => [width, height, i ? left - boxes[i - 1].right : 0]);
	})).toEqual([[22, 22, 0], [22, 22, 2], [22, 22, 2]]);
});
