import { test, expect } from './fixtures';
import { browserLogin, seedDoc } from './lib/collab-helpers';
import { DESKTOP, TILE, STRIP_DELETE, itemUrl, uploadAttachment } from './lib/attachment-viewer';

/**
 * Undo of an attachment delete, in a real browser against a real server: delete
 * a tile from the item strip, press Undo on the toast, and the tile is back with
 * no reload. jsdom covers the fences and the error mapping; this proves the
 * restore endpoint, the toast action and the strip's refetch line up end to end.
 */
test.describe('attachment delete Undo', () => {
	test.beforeEach(async ({ page }, testInfo) => {
		test.skip(testInfo.project.name !== 'desktop-chromium', 'desktop leg only');
		await page.setViewportSize(DESKTOP);
	});

	test('deleting a strip attachment and pressing Undo brings it back, no reload', async ({
		page,
		fixture,
		request
	}) => {
		await browserLogin(page);
		const doc = await seedDoc(fixture, request, 'Undo attachment delete');
		const att = await uploadAttachment(fixture, request, doc.id, 'undo-me.png');

		await page.goto(itemUrl(fixture, doc.slug));
		await expect(page.locator(TILE)).toHaveCount(1);

		// A full reload clears this stamp; it surviving proves the tile came back
		// through the live restore path, not a reload.
		await page.evaluate(() => {
			(window as unknown as { __spa?: number }).__spa = 1;
		});

		// The delete control is CSS-revealed on hover / focus-within; focus it first.
		const del = page.locator(STRIP_DELETE).first();
		await del.focus();
		await expect(del).toBeFocused();
		await del.click();
		const confirmMenu = page.locator('[role="menu"]');
		await expect(confirmMenu).toBeVisible();
		await expect(confirmMenu).toContainText('You can undo this right after.');
		await confirmMenu.getByRole('menuitem', { name: 'Delete file' }).click();
		await expect(page.locator(TILE)).toHaveCount(0);

		const toast = page.locator('.toast-container .toast', { hasText: 'Deleted' }).last();
		await expect(toast).toBeVisible();
		const restored = page.waitForResponse(
			(r) => r.request().method() === 'POST' && r.url().endsWith(`/attachments/${att}/restore`)
		);
		await toast.getByRole('button', { name: 'Undo' }).click();
		expect((await restored).status()).toBe(200);

		await expect(page.locator(TILE)).toHaveCount(1);
		await expect(
			page.locator('.toast-container .toast-message', { hasText: 'Restored' })
		).toBeVisible();
		expect(
			await page.evaluate(() => (window as unknown as { __spa?: number }).__spa === 1),
			'the tile came back without a reload'
		).toBe(true);

		// And the server agrees the row is live again.
		const head = await request.head(
			`/api/v1/workspaces/${fixture.workspaceSlug}/attachments/${att}`,
			{ headers: { Authorization: `Bearer ${fixture.apiToken}` } }
		);
		expect(head.status()).toBe(200);
	});
});
