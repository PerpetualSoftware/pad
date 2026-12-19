import { test, expect } from './fixtures';
import { browserLogin, expectEditorMounted, seedDoc, SYNCED_BADGE_SELECTOR } from './lib/collab-helpers';
import {
	DESKTOP, REAL_PDF, TILE, VIEWER, VIEWER_SHEET, itemUrl, uploadAttachment
} from './lib/attachment-viewer';

test('drag an image once and insert a file from the keyboard', async ({ page, fixture, request }, info) => {
	test.skip(info.project.name !== 'desktop-chromium');
	test.setTimeout(60_000);
	await page.setViewportSize(DESKTOP);
	await browserLogin(page);
	const doc = await seedDoc(fixture, request, 'Insert attachments');
	const png = await uploadAttachment(fixture, request, doc.id, 'picture.png');
	const pdf = await uploadAttachment(fixture, request, doc.id, 'notes.pdf', 'application/pdf', REAL_PDF);
	await page.goto(itemUrl(fixture, doc.slug));
	const editor = await expectEditorMounted(page);
	await expect(page.locator(SYNCED_BADGE_SELECTOR)).toBeVisible();
	await editor.click();
	await page.keyboard.type('First paragraph');
	await page.keyboard.press('Enter');
	await page.keyboard.type('Second paragraph');

	const second = editor.locator('p').filter({ hasText: 'Second paragraph' });
	const picture = page.locator(`${TILE}[aria-label*="picture.png"]`);
	const image = `img[data-attachment-id="${png}"]`;
	const saved = (id: string) => page.waitForResponse(async (response) =>
		response.request().method() === 'PATCH' && response.ok() &&
		response.url().includes(`/items/${doc.id}?`) && response.url().includes('source=collab-snapshot') &&
		(await response.text()).includes(`pad-attachment:${id}`), { timeout: 30_000 });
	const imageSaved = saved(png);
	await picture.dragTo(second);
	await expect(second.locator(image)).toBeVisible();
	const first = await (await imageSaved).json();
	expect(first.content.split(`pad-attachment:${png}`)).toHaveLength(2);

	await picture.dragTo(second);
	await expect(editor.locator(image)).toHaveCount(1);
	const notes = page.locator(`${TILE}[aria-label*="notes.pdf"]`);
	const insert = page.locator(VIEWER).getByRole('button', { name: 'Insert into body' });
	await notes.press('Enter');
	await expect(insert).toBeVisible();
	const fileSaved = saved(pdf);
	await insert.press('Enter');
	await expect(notes).toBeFocused();
	await expect(second.locator(`.file-chip[data-attachment-id="${pdf}"]`)).toBeVisible();
	await notes.press('Enter');
	await expect(page.locator(VIEWER)).toBeVisible();
	await expect(insert).toHaveCount(0);
	const last = await (await fileSaved).json();
	expect(last.content.split(`pad-attachment:${png}`)).toHaveLength(2);
	expect(last.content.indexOf(`pad-attachment:${pdf}`)).toBeGreaterThan(last.content.indexOf(`pad-attachment:${png}`));
});

test('tap the attachment sheet action to insert into the body', async ({ page, fixture, request }, info) => {
	test.skip(info.project.name !== 'mobile-chromium');
	await browserLogin(page);
	const doc = await seedDoc(fixture, request, 'Insert from sheet');
	const png = await uploadAttachment(fixture, request, doc.id, 'picture.png');
	await page.goto(itemUrl(fixture, doc.slug));
	const editor = await expectEditorMounted(page);
	await page.locator(TILE).tap();
	await page.locator(VIEWER_SHEET).getByRole('button', { name: 'Insert into body' }).tap();
	await expect(page.locator(VIEWER_SHEET)).toHaveCount(0);
	await expect(editor.locator(`img[data-attachment-id="${png}"]`)).toBeVisible();
});
