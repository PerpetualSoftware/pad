import { test, expect } from './fixtures';
import { browserLogin } from './lib/collab-helpers';

const MIN_TARGET = 44;
const MIN_LABEL_PX = 11;

for (const width of [320, 375, 412] as const) {
	test(`TASK-5254: bottom nav fits at ${width}px width at default and capped text scale`, async ({
		page,
		fixture
	}, testInfo) => {
		test.skip(testInfo.project.name !== 'mobile-chromium', 'phone bottom bar');

		await page.setViewportSize({ width, height: 800 });
		await browserLogin(page);
		await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}`);

		const nav = page.locator('nav.bottom-nav[aria-label="Primary"]');
		await expect(nav).toBeVisible();

		for (const [scaleName, factor] of [
			['default', null],
			['cap', '3']
		] as const) {
			await page.evaluate((f) => {
				if (f === null) {
					document.documentElement.style.removeProperty('--system-text-factor');
				} else {
					document.documentElement.style.setProperty('--system-text-factor', f);
				}
			}, factor);

			const slots = nav.locator('.bn-item');
			const slotCount = await slots.count();
			expect(slotCount, `${width}px ${scaleName}: slot count`).toBeGreaterThanOrEqual(4);

			for (let i = 0; i < slotCount; i++) {
				const box = await slots.nth(i).boundingBox();
				expect(box, `${width}px ${scaleName}: slot ${i} box`).not.toBeNull();
				expect(box!.width, `${width}px ${scaleName}: slot ${i} width`).toBeGreaterThanOrEqual(MIN_TARGET);
				expect(box!.height, `${width}px ${scaleName}: slot ${i} height`).toBeGreaterThanOrEqual(MIN_TARGET);
			}

			const labels = nav.locator('.bn-label');
			const labelCount = await labels.count();
			expect(labelCount, `${width}px ${scaleName}: label count`).toBeGreaterThanOrEqual(3);

			const labelMetrics = await labels.evaluateAll((els) =>
				els.map((el) => ({
					text: el.textContent?.trim() ?? '',
					fontSize: Number.parseFloat(getComputedStyle(el).fontSize),
					scrollWidth: el.scrollWidth,
					clientWidth: el.clientWidth
				}))
			);
			for (const m of labelMetrics) {
				expect(m.fontSize, `${width}px ${scaleName}: "${m.text}" font size`).toBeGreaterThanOrEqual(MIN_LABEL_PX);
				expect(m.scrollWidth, `${width}px ${scaleName}: "${m.text}" not truncated`).toBeLessThanOrEqual(m.clientWidth);
			}

			const overflow = await page.evaluate(() => ({
				scrollWidth: document.documentElement.scrollWidth,
				clientWidth: document.documentElement.clientWidth
			}));
			expect(
				overflow.scrollWidth,
				`${width}px ${scaleName}: no horizontal page scroll`
			).toBeLessThanOrEqual(overflow.clientWidth);
		}
	});
}
