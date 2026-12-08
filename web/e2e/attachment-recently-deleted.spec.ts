import { test, expect } from './fixtures';
import { browserLogin, seedDoc } from './lib/collab-helpers';
import { DESKTOP, TILE, STRIP_DELETE, itemUrl, uploadAttachment } from './lib/attachment-viewer';

test.describe('recently deleted attachments', () => {
	test.beforeEach(async ({ page }, testInfo) => {
		test.skip(testInfo.project.name !== 'desktop-chromium', 'desktop leg only');
		await page.setViewportSize(DESKTOP);
	});

	test('restores from the item disclosure and Settings Storage', async ({ page, fixture, request }) => {
		await browserLogin(page);
		const doc = await seedDoc(fixture, request, 'Recently deleted attachments');
		const id = await uploadAttachment(fixture, request, doc.id, 'restore-in-place.png');
		await page.goto(itemUrl(fixture, doc.slug));
		await expect(page.locator(TILE)).toHaveCount(1);

		async function deleteTile() {
			const del = page.locator(STRIP_DELETE).first();
			await del.focus();
			await del.click();
			await page.locator('[role="menu"]').getByRole('menuitem', { name: 'Delete file' }).click();
			await expect(page.locator(TILE)).toHaveCount(0);
			const toast = page.locator('.toast-container .toast', { hasText: 'Deleted' }).last();
			await expect(toast).toBeVisible();
			await toast.getByRole('button', { name: 'Dismiss notification' }).click();
			await expect(toast).toBeHidden();
		}

		await deleteTile();
		await page.evaluate(() => { (window as unknown as { __restoreInPlace?: boolean }).__restoreInPlace = true; });
		const strip = page.getByRole('region', { name: 'Attachments', exact: true });
		await strip.getByRole('button', { name: '1 deleted', exact: true }).click();
		await expect(strip).toContainText('Restore until');
		await expect(strip).toContainText('Permanently deleted');
		await strip.getByRole('button', { name: 'Restore', exact: true }).click();
		await expect(page.locator(TILE)).toHaveCount(1);
		await expect(strip.getByRole('button', { name: '1 deleted', exact: true })).toHaveCount(0);
		expect(await page.evaluate(() => (window as unknown as { __restoreInPlace?: boolean }).__restoreInPlace)).toBe(true);

		await deleteTile();
		await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}/settings#storage`);
		await page.getByRole('tab', { name: 'Recently deleted', exact: true }).click();
		const row = page.locator('.storage-tab .att-row', { hasText: 'restore-in-place.png' });
		await expect(row).toContainText('Restore until');
		await expect(row).toContainText('Permanently deleted');
		const restored = page.waitForResponse(r => r.request().method() === 'POST' && r.url().endsWith(`/attachments/${id}/restore`));
		await row.getByRole('button', { name: 'Restore', exact: true }).click();
		expect((await restored).status()).toBe(200);
		await expect(row).toHaveCount(0);
		await page.getByRole('tab', { name: 'Files', exact: true }).click();
		await expect(page.locator('.storage-tab .att-row', { hasText: 'restore-in-place.png' })).toBeVisible();
	});
});
