import { test, expect } from './fixtures';
import { browserLogin } from './lib/collab-helpers';
import { CdpTouch, deleteCollection } from './lib/attachment-viewer';

/**
 * Holding a card on a phone opens the menu its ⋯ opens, and lifting the finger
 * does not open the item under it. Real touch through CDP: a synthetic pointer
 * event brings none of the browser's own long-press handling with it.
 */
for (const view of ['list', 'board'] as const) {
	test(`holding a card opens its menu, a tap still opens the item (${view})`, async ({ page, fixture, request }, testInfo) => {
		test.skip(testInfo.project.name !== 'mobile-chromium', 'needs a touch device');
		const headers = { Authorization: `Bearer ${fixture.apiToken}`, 'Content-Type': 'application/json' };
		const stamp = Date.now();
		const made = await request.post(`/api/v1/workspaces/${fixture.workspaceSlug}/collections`, {
			headers,
			data: {
				name: `Hold ${view} ${stamp}`,
				prefix: `H${view[0].toUpperCase()}${String(stamp).slice(-4)}`,
				schema: JSON.stringify({ fields: [{ key: 'status', label: 'Status', type: 'select', options: ['open', 'done'], default: 'open' }] }),
			},
		});
		expect(made.ok(), await made.text()).toBeTruthy();
		const { slug } = (await made.json()) as { slug: string };
		try {
			// A card on each side, so the held one can move every way.
			for (const name of ['Below', 'Held card', 'Above']) {
				const item = await request.post(`/api/v1/workspaces/${fixture.workspaceSlug}/collections/${slug}/items`, {
					headers,
					data: { title: name, fields: JSON.stringify({ status: 'open' }), content: '' },
				});
				expect(item.ok(), await item.text()).toBeTruthy();
			}
			await browserLogin(page);
			await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}/${slug}?view=${view}`);
			const title = page.locator('.item-card .card-link', { hasText: 'Held card' });
			await expect(title).toBeVisible();
			const at = page.url();
			const box = (await title.boundingBox())!;
			// Near the title's end: the status chip's touch area reaches over its start.
			const [x, y] = [box.x + box.width - 4, box.y + box.height / 2];
			const chip = (await page.locator('.item-card', { has: page.locator('.card-link', { hasText: 'Held card' }) }).locator('.status-hit button').boundingBox())!;

			const touch = await CdpTouch.attach(page);
			await touch.down(1, x, y);
			const menu = page.getByRole('menu', { name: 'Actions for Held card' });
			await expect(menu).toBeVisible();
			await touch.lift(1);
			await page.waitForTimeout(400);
			await expect(menu).toBeVisible();
			await expect(menu.getByRole('menuitem', { name: 'Copy link' })).toBeVisible();
			const rows = await menu.getByRole('menuitem').all();
			expect(rows.length).toBeGreaterThanOrEqual(view === 'board' ? 8 : 7);
			for (const row of rows) await expect(row).toBeInViewport({ ratio: 1 });
			expect(page.url()).toBe(at);

			await page.keyboard.press('Escape');
			await expect(menu).toBeHidden();
			await touch.down(1, chip.x + chip.width / 2, chip.y + chip.height / 2);
			await expect(menu).toBeVisible();
			await touch.lift(1);
			await page.waitForTimeout(400);
			await expect(page.getByRole('menu')).toHaveCount(1);
			await expect(menu).toBeVisible();
			await page.keyboard.press('Escape');
			await expect(menu).toBeHidden();

			await touch.tap(x, y);
			await expect.poll(() => page.url()).not.toBe(at);
		} finally {
			await deleteCollection(fixture, request, slug);
		}
	});
}
