import { test, expect } from './fixtures';
import type { APIRequestContext } from '@playwright/test';
import { browserLogin, expectEditorMounted, seedDoc, SYNCED_BADGE_SELECTOR } from './lib/collab-helpers';
import { REAL_PDF, authJson, itemUrl, uploadAttachment } from './lib/attachment-viewer';

/**
 * AN ATTACHMENT ALONE IN A TABLE CELL (BUG-5347). The serializer took a cell without text
 * for an empty one, so the next save of the body dropped the image.
 */

type Fixture = Parameters<typeof seedDoc>[0];

async function seedTable(fixture: Fixture, request: APIRequestContext) {
	const doc = await seedDoc(fixture, request, 'Image in a table');
	const png = await uploadAttachment(fixture, request, doc.id, 'picture.png');
	const pdf = await uploadAttachment(fixture, request, doc.id, 'notes.pdf', 'application/pdf', REAL_PDF);
	const cells = `| ![picture.png](pad-attachment:${png}) | [notes.pdf](pad-attachment:${pdf}) |`;
	const body = `Intro\n\n| a | b |\n| --- | --- |\n${cells}\n\nOutro`;
	const url = `/api/v1/workspaces/${fixture.workspaceSlug}/items/${doc.slug}`;
	const resp = await request.patch(url, { headers: authJson(fixture), data: { content: body } });
	expect(resp.ok()).toBe(true);
	const stored = async () => (await (await request.get(url, { headers: authJson(fixture) })).json()).content as string;
	expect(await stored()).toBe(body);
	return { doc, png, cells, body, stored };
}

test('an edit elsewhere keeps an image and a file alone in table cells', async ({ page, fixture, request }, info) => {
	test.skip(info.project.name !== 'desktop-chromium');
	await browserLogin(page);
	const { doc, png, cells, stored } = await seedTable(fixture, request);
	await page.goto(itemUrl(fixture, doc.slug));
	const editor = await expectEditorMounted(page);
	await expect(page.locator(SYNCED_BADGE_SELECTOR)).toBeVisible();
	const image = editor.locator(`td img[data-attachment-id="${png}"]`);
	await expect(image).toBeVisible();

	await editor.locator('p').filter({ hasText: 'Outro' }).click();
	await page.keyboard.press('End');
	await page.keyboard.type(' edited');
	await expect.poll(stored, { timeout: 30_000 }).toContain('Outro edited');
	expect(await stored()).toContain(cells);

	await page.reload();
	await expectEditorMounted(page);
	await expect(image).toBeVisible();
});

test('opening and leaving the item does not change its table', async ({ page, fixture, request }, info) => {
	test.skip(info.project.name !== 'desktop-chromium');
	await browserLogin(page);
	const { doc, png, body, stored } = await seedTable(fixture, request);
	const writes: string[] = [];
	page.on('request', (r) => {
		if (r.method() === 'PATCH' && r.url().includes(`/items/${doc.id}`)) writes.push(r.url());
	});
	await page.goto(itemUrl(fixture, doc.slug));
	const editor = await expectEditorMounted(page);
	await expect(page.locator(SYNCED_BADGE_SELECTOR)).toBeVisible();
	await expect(editor.locator(`td img[data-attachment-id="${png}"]`)).toBeVisible();
	await editor.locator('p').filter({ hasText: 'Outro' }).click();
	await page.waitForTimeout(8_000); // past the flush debounce
	await page.goto('/');
	await page.waitForTimeout(1_000);
	expect(writes).toEqual([]);
	expect(await stored()).toBe(body);
});
