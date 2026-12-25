import { request as playwrightRequest, type Page } from '@playwright/test';
import { test, expect, type SuiteFixture } from './fixtures';
import { actAs, seedPermissionWalk, waitForAccessSettled } from './lib/permission-walk';
import { browserLogin, seedDoc } from './lib/collab-helpers';
import {
	DESKTOP,
	MOBILE,
	REAL_ZIP,
	TILE,
	VIEWER,
	VIEWER_META_NAME,
	itemUrl,
	uploadAttachment,
	viewerClose,
	viewerDelete,
	viewerDialog,
	viewerDownloadAnchor
} from './lib/attachment-viewer';

/**
 * Renaming an attachment from the viewer, against a real server: the name the
 * server stores is what the viewer, the strip and a reload show, and text that
 * already names the file keeps its label.
 */
const FORM = `${VIEWER} .attachment-rename`;
const renameButton = (page: Page) => page.locator(VIEWER).getByRole('button', { name: 'Rename', exact: true });
const field = (page: Page) => page.locator(FORM).getByLabel('File name');

test.beforeEach(({}, testInfo) => {
	test.skip(testInfo.project.name !== 'desktop-chromium', 'sets its own viewport sizes');
});

async function docWithFile(
	fixture: SuiteFixture,
	request: Parameters<typeof uploadAttachment>[1],
	filename: string
) {
	const doc = await seedDoc(fixture, request, 'Rename attachment');
	const id = await uploadAttachment(fixture, request, doc.id, filename, 'application/zip', REAL_ZIP);
	return { ...doc, attachment: id };
}

for (const [size, viewport] of [['desktop', DESKTOP], ['phone', MOBILE]] as const) {
	test(`renames from the viewer and keeps it over a reload (${size})`, async ({ page, fixture, request }) => {
		await page.setViewportSize(viewport);
		await browserLogin(page);
		const doc = await docWithFile(fixture, request, 'before.zip');
		await page.goto(itemUrl(fixture, doc.slug));
		await page.locator(TILE).click();
		await renameButton(page).click();
		await expect(field(page)).toBeFocused();
		expect(await field(page).evaluate((el: HTMLInputElement) => [el.value, el.selectionStart, el.selectionEnd]))
			.toEqual(['before', 0, 6]);

		// The arrow keys move the caret, and Escape in the field closes the form only.
		await page.keyboard.press('ArrowLeft');
		await page.keyboard.type('x');
		await expect(field(page)).toHaveValue('xbefore');
		await page.keyboard.press('Escape');
		await expect(page.locator(FORM)).toHaveCount(0);
		await expect(renameButton(page)).toBeFocused();

		// A refused name keeps the form and the text.
		await page.keyboard.press('Enter');
		await field(page).fill('a/b');
		await page.keyboard.press('Enter');
		await expect(page.locator(FORM).getByRole('alert')).toHaveText("A file name can't contain / or \\.");
		await expect(field(page)).toHaveValue('a/b');
		await expect(field(page)).toBeFocused();

		// The server stores "nul.zip" as "_nul.zip", and that is the name shown.
		await field(page).fill('nul.zip');
		await page.keyboard.press('Enter');
		await expect(page.locator(FORM)).toHaveCount(0);
		await expect(page.locator(VIEWER_META_NAME)).toHaveText('_nul.zip');
		await expect(viewerDialog(page, '_nul.zip')).toBeVisible();
		await expect(viewerDownloadAnchor(page)).toHaveAttribute('download', '_nul.zip');
		await expect(renameButton(page)).toBeFocused();
		await expect(page.locator('.toast-message', { hasText: 'File renamed' })).toBeAttached();

		await viewerClose(page).click();
		await expect(page.locator(TILE)).toContainText('_nul.zip');
		await page.reload();
		await expect(page.locator(TILE)).toContainText('_nul.zip');
	});
}

test('a chip in the body keeps its label and opens the new name', async ({ page, fixture, request }) => {
	await page.setViewportSize(DESKTOP);
	await browserLogin(page);
	const doc = await docWithFile(fixture, request, 'chip.zip');
	const headers = { Authorization: `Bearer ${fixture.apiToken}` };
	const url = `/api/v1/workspaces/${fixture.workspaceSlug}`;
	const body = await request.patch(`${url}/items/${doc.slug}`, {
		headers,
		data: { content: `See [chip.zip](pad-attachment:${doc.attachment}).` }
	});
	expect(body.ok(), await body.text()).toBe(true);
	const renamed = await request.patch(`${url}/attachments/${doc.attachment}`, {
		headers,
		data: { filename: 'renamed.zip' }
	});
	expect(renamed.ok(), await renamed.text()).toBe(true);

	await page.goto(itemUrl(fixture, doc.slug));
	const chip = page.locator('.file-chip');
	await expect(chip).toContainText('chip.zip');
	await chip.click();
	await expect(page.locator(VIEWER_META_NAME)).toHaveText('renamed.zip');
	await renameButton(page).click();
	await field(page).fill('again');
	await page.locator(FORM).getByRole('button', { name: 'Save' }).click();
	await expect(page.locator(VIEWER_META_NAME)).toHaveText('again.zip');
	await viewerClose(page).click();
	await expect(chip).toContainText('chip.zip');
	await expect(page.locator(TILE)).toContainText('again.zip');
});

test('the form fits a 390px screen with a long name', async ({ page, fixture, request }) => {
	await page.setViewportSize(MOBILE);
	await browserLogin(page);
	const doc = await docWithFile(fixture, request, `${'quarterly-planning-notes-'.repeat(7)}final.zip`);
	await page.goto(itemUrl(fixture, doc.slug));
	await page.locator(TILE).click();
	await renameButton(page).click();
	await field(page).fill('a/'.repeat(80));
	await page.keyboard.press('Enter');
	await expect(page.locator(FORM).getByRole('alert')).toBeVisible();

	const boxes = await page.locator(FORM).evaluate((form) =>
		[form, ...form.querySelectorAll('input, button, bdi, p, label')].map((el) => {
			const r = el.getBoundingClientRect();
			return { what: el.tagName, left: r.left, right: r.right, bottom: r.bottom, height: r.height };
		})
	);
	for (const b of boxes) {
		expect(b.left, b.what).toBeGreaterThanOrEqual(0);
		expect(b.right, b.what).toBeLessThanOrEqual(MOBILE.width);
		expect(b.bottom, b.what).toBeLessThanOrEqual(MOBILE.height);
		if (b.what === 'INPUT' || b.what === 'BUTTON') expect(b.height, b.what).toBeGreaterThanOrEqual(44);
	}
	expect(await field(page).evaluate((el) => parseFloat(getComputedStyle(el).fontSize))).toBeGreaterThanOrEqual(16);
});

test('a person who can only view gets no Rename', async ({ browser }) => {
	const walk = await seedPermissionWalk();
	const owner = await playwrightRequest.newContext({
		baseURL: walk.baseURL,
		extraHTTPHeaders: { Authorization: `Bearer ${walk.accounts.owner.token}` }
	});
	const base = `/api/v1/workspaces/${walk.workspaceSlug}`;
	const task = (await (await owner.get(`${base}/items/${walk.grantedTask.slug}`)).json()) as { id: string };
	const upload = await owner.post(
		`${base}/attachments?item_id=${task.id}`,
		{ multipart: { file: { name: 'shared.zip', mimeType: 'application/zip', buffer: REAL_ZIP } } }
	);
	expect(upload.ok(), await upload.text()).toBe(true);
	await owner.dispose();

	// The editor is the control: the same page does offer it to someone who may edit.
	for (const [account, offered] of [['editor', 1], ['viewer', 0]] as const) {
		const context = await browser.newContext({ baseURL: walk.baseURL, viewport: DESKTOP });
		await actAs(context, walk.accounts[account]);
		const page = await context.newPage();
		await page.goto(`${walk.workspacePath}/tasks/${walk.grantedTask.slug}`);
		await waitForAccessSettled(page);
		await page.locator(TILE).click();
		await expect(page.locator(VIEWER_META_NAME)).toHaveText('shared.zip');
		await expect(viewerDownloadAnchor(page)).toBeVisible();
		await expect(renameButton(page), account).toHaveCount(offered);
		await expect(viewerDelete(page), account).toHaveCount(offered);
		await context.close();
	}
});
