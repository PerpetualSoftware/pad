import { request as playwrightRequest, type APIRequestContext, type Page } from '@playwright/test';
import { test, expect, type SuiteFixture } from './fixtures';
import { actAs, seedPermissionWalk, waitForAccessSettled } from './lib/permission-walk';
import { browserLogin, expectEditorMounted, seedDoc, SYNCED_BADGE_SELECTOR } from './lib/collab-helpers';
import {
	REAL_PNG,
	TILE,
	VIEWER,
	VIEWER_IMAGE,
	VIEWER_META_NAME,
	authJson,
	itemUrl,
	uploadAttachment,
	viewerClose,
	viewerDelete,
	viewerTapLoad
} from './lib/attachment-viewer';

/**
 * The alt text of an image in the body, against a real server: it belongs to one image,
 * not to the file, and only a person who may edit the body is offered it.
 */
const FORM = `${VIEWER} .attachment-alt`;
const field = (page: Page) => page.locator(FORM).getByLabel('Alt text');
const altAction = (page: Page) => page.locator(VIEWER).getByRole('button', { name: 'Alt text', exact: true });
const altButton = (page: Page) => page.getByRole('button', { name: 'Edit alt text' });
const image = (page: Page, nth: number) => page.locator('.ProseMirror img.attachment-image').nth(nth);

async function seedBody(fixture: SuiteFixture, request: APIRequestContext, body: (png: string) => string) {
	const doc = await seedDoc(fixture, request, 'Alt text');
	const png = await uploadAttachment(fixture, request, doc.id, 'picture.png');
	const url = `/api/v1/workspaces/${fixture.workspaceSlug}/items/${doc.slug}`;
	const resp = await request.patch(url, { headers: authJson(fixture), data: { content: body(png) } });
	expect(resp.ok(), await resp.text()).toBe(true);
	const stored = async () => (await (await request.get(url, { headers: authJson(fixture) })).json()).content as string;
	return { doc, png, stored };
}
const twice = (png: string) => `Intro\n\n![one](pad-attachment:${png})\n\n![two](pad-attachment:${png})\n\nOutro`;

async function openItem(page: Page, url: string) {
	await page.goto(url);
	await expectEditorMounted(page);
	await expect(page.locator(SYNCED_BADGE_SELECTOR)).toBeVisible();
	await expect(image(page, 0)).toBeVisible();
}

/** Select the image, which shows its toolbar, and open the form from there. */
async function openFromToolbar(page: Page, nth: number) {
	await image(page, nth).click();
	await viewerClose(page).click();
	await expect(page.locator(VIEWER)).toHaveCount(0);
	await altButton(page).click();
	await expect(field(page)).toBeFocused();
}

test('one image used twice keeps two alt texts over a save and a reload', async ({ page, fixture, request }, info) => {
	await browserLogin(page);
	const { doc, png, stored } = await seedBody(fixture, request, twice);
	await openItem(page, itemUrl(fixture, doc.slug));

	// From the viewer: the form gives way to the viewer it was opened from.
	await image(page, 0).click();
	await altAction(page).click();
	await expect(field(page)).toHaveValue('one');
	await field(page).fill('a [1] and C:\\');
	await page.keyboard.press('Enter');
	await expect(page.locator(FORM)).toHaveCount(0);
	await expect(altAction(page)).toBeFocused();
	// A phone does not load an image of unknown size by itself.
	if (info.project.name === 'mobile-chromium') await viewerTapLoad(page).click();
	await expect(page.locator(VIEWER_IMAGE)).toHaveAttribute('alt', 'a [1] and C:\\');
	await expect(page.locator(VIEWER_META_NAME)).toHaveText('picture.png');
	await expect(page.locator('.toast-message', { hasText: 'Alt text saved' })).toBeAttached();
	await viewerClose(page).click();

	// From the image toolbar: the viewer goes with the form.
	await openFromToolbar(page, 1);
	await expect(field(page)).toHaveValue('two');
	await field(page).fill('the <second> `one` | here');
	await page.locator(FORM).getByRole('button', { name: 'Save' }).click();
	await expect(page.locator(VIEWER)).toHaveCount(0);
	await expect(image(page, 1)).toBeFocused();

	await expect.poll(stored, { timeout: 30_000 }).toBe(
		`Intro\n\n![a \\[1\\] and C:\\\\](pad-attachment:${png})\n\n![the \\<second> \\\`one\\\` | here](pad-attachment:${png})\n\nOutro`
	);
	await page.reload();
	await expectEditorMounted(page);
	await expect(image(page, 0)).toHaveAttribute('alt', 'a [1] and C:\\');
	await expect(image(page, 1)).toHaveAttribute('alt', 'the <second> `one` | here');
});

test('one undo takes back one save', async ({ page, fixture, request }, info) => {
	test.skip(info.project.name !== 'desktop-chromium', 'a keyboard shortcut');
	await browserLogin(page);
	const { doc } = await seedBody(fixture, request, twice);
	await openItem(page, itemUrl(fixture, doc.slug));
	await openFromToolbar(page, 1);
	await field(page).fill('changed');
	await page.keyboard.press('Enter');
	await expect(image(page, 1)).toHaveAttribute('alt', 'changed');
	await page.locator('.ProseMirror p', { hasText: 'Outro' }).click();
	await page.keyboard.press('ControlOrMeta+z');
	await expect(image(page, 1)).toHaveAttribute('alt', 'two');
	await expect(image(page, 0)).toHaveAttribute('alt', 'one');
});

test('Escape in the form opened from the toolbar returns to the image and writes nothing', async ({ page, fixture, request }) => {
	await browserLogin(page);
	const { doc } = await seedBody(fixture, request, twice);
	await openItem(page, itemUrl(fixture, doc.slug));
	await openFromToolbar(page, 0);
	await field(page).fill('not this');
	await page.keyboard.press('Escape');
	await expect(page.locator(VIEWER)).toHaveCount(0);
	await expect(image(page, 0)).toBeFocused();
	await expect(image(page, 0)).toHaveAttribute('alt', 'one');
});

test('the form says so when another person changes or deletes the image', async ({ page, browser, fixture, request }, info) => {
	test.skip(info.project.name !== 'desktop-chromium', 'two browsers, once');
	await browserLogin(page);
	const { doc } = await seedBody(fixture, request, twice);
	const other = await browser.newContext({ baseURL: info.project.use.baseURL });
	const peer = await other.newPage();
	await browserLogin(peer);
	await openItem(page, itemUrl(fixture, doc.slug));
	await openItem(peer, itemUrl(fixture, doc.slug));

	await image(page, 1).click();
	await altAction(page).click();
	await field(page).fill('mine');

	await openFromToolbar(peer, 1);
	await field(peer).fill('theirs');
	await peer.keyboard.press('Enter');
	await expect(image(page, 1)).toHaveAttribute('alt', 'theirs');
	await page.keyboard.press('Enter');
	const alert = page.locator(FORM).getByRole('alert');
	await expect(alert).toHaveText('The alt text is now “theirs”. Save again to replace it.');
	await expect(field(page)).toHaveValue('mine');

	// The first Backspace joins the paragraphs, the second deletes the image.
	await peer.locator('.ProseMirror p', { hasText: 'Outro' }).click();
	await peer.keyboard.press('Home');
	await peer.keyboard.press('Backspace');
	await peer.keyboard.press('Backspace');
	await expect(peer.locator('.ProseMirror img.attachment-image')).toHaveCount(1);
	await expect(page.locator('.ProseMirror img.attachment-image')).toHaveCount(1);
	await page.keyboard.press('Enter');
	await expect(alert).toHaveText('This image is no longer in the text.');
	await expect(field(page)).toHaveValue('mine');
	await expect(image(page, 0)).toHaveAttribute('alt', 'one');
	await other.close();
});

test('a file that is not in the text offers no alt text', async ({ page, fixture, request }) => {
	await browserLogin(page);
	const { doc } = await seedBody(fixture, request, twice);
	await uploadAttachment(fixture, request, doc.id, 'loose.png');
	await openItem(page, itemUrl(fixture, doc.slug));
	// Not from a tile either, whether or not its file is in the text.
	for (const name of ['loose.png', 'picture.png']) {
		await page.locator(`${TILE}[aria-label*="${name}"]`).click();
		await expect(page.locator(VIEWER_META_NAME)).toHaveText(name);
		await expect(viewerDelete(page)).toBeVisible();
		await expect(altAction(page)).toHaveCount(0);
		await viewerClose(page).click();
	}
});

test('a person who can only view gets no alt text action', async ({ browser }, info) => {
	test.skip(info.project.name !== 'desktop-chromium', 'the rule does not depend on the screen');
	const walk = await seedPermissionWalk();
	const owner = await playwrightRequest.newContext({
		baseURL: walk.baseURL,
		extraHTTPHeaders: { Authorization: `Bearer ${walk.accounts.owner.token}` }
	});
	const base = `/api/v1/workspaces/${walk.workspaceSlug}`;
	const task = (await (await owner.get(`${base}/items/${walk.grantedTask.slug}`)).json()) as { id: string };
	const upload = await owner.post(`${base}/attachments?item_id=${task.id}`, {
		multipart: { file: { name: 'shared.png', mimeType: 'image/png', buffer: REAL_PNG } }
	});
	expect(upload.ok(), await upload.text()).toBe(true);
	const { id } = (await upload.json()) as { id: string };
	const patched = await owner.patch(`${base}/items/${walk.grantedTask.slug}`, {
		data: { content: `![shared](pad-attachment:${id})` }
	});
	expect(patched.ok(), await patched.text()).toBe(true);
	await owner.dispose();

	// The editor is the control: the same page does offer it to someone who may edit.
	for (const [account, offered] of [['editor', 1], ['viewer', 0]] as const) {
		const context = await browser.newContext({ baseURL: walk.baseURL });
		await actAs(context, walk.accounts[account]);
		const page = await context.newPage();
		await page.goto(`${walk.workspacePath}/tasks/${walk.grantedTask.slug}`);
		await waitForAccessSettled(page);
		await image(page, 0).click();
		await expect(page.locator(VIEWER_META_NAME)).toHaveText('shared.png');
		await expect(altAction(page), account).toHaveCount(offered);
		await viewerClose(page).click();
		await expect(altButton(page), account).toHaveCount(offered);
		await context.close();
	}
});

test('on a phone the form fits the screen, with a message as long as it gets', async ({ page, fixture, request }, info) => {
	test.skip(info.project.name !== 'mobile-chromium', 'phone layout');
	await browserLogin(page);
	const { doc } = await seedBody(fixture, request, (png) => `![${'long '.repeat(300)}](pad-attachment:${png})\n\nOutro`);
	await openItem(page, itemUrl(fixture, doc.slug));
	await image(page, 0).click();
	await altAction(page).click();
	const viewport = page.viewportSize()!;
	const boxes = await page.locator(FORM).evaluate((form) =>
		[form, ...form.querySelectorAll('textarea, button, p, label')].map((el) => {
			const r = el.getBoundingClientRect();
			return { what: el.tagName, left: r.left, right: r.right, bottom: r.bottom, height: r.height };
		})
	);
	for (const b of boxes) {
		expect(b.left, b.what).toBeGreaterThanOrEqual(0);
		expect(b.right, b.what).toBeLessThanOrEqual(viewport.width);
		expect(b.bottom, b.what).toBeLessThanOrEqual(viewport.height);
		if (b.what === 'TEXTAREA' || b.what === 'BUTTON') expect(b.height, b.what).toBeGreaterThanOrEqual(44);
	}
	expect(await field(page).evaluate((el) => parseFloat(getComputedStyle(el).fontSize))).toBeGreaterThanOrEqual(16);
});

test('opening and leaving an item whose alt text is in the old form writes nothing', async ({ page, fixture, request }, info) => {
	test.skip(info.project.name !== 'desktop-chromium', 'the rule does not depend on the screen');
	await browserLogin(page);
	const old = (png: string) =>
		['a < b', 'run `ls` now', 'C:\\temp\\x.png'].map((alt) => `![${alt}](pad-attachment:${png})`).join('\n\n') + '\n\nOutro';
	const { doc, png, stored } = await seedBody(fixture, request, old);
	expect(await stored()).toBe(old(png));
	const writes: string[] = [];
	page.on('request', (r) => {
		if (r.method() === 'PATCH' && r.url().includes(`/items/${doc.id}`)) writes.push(r.url());
	});
	await openItem(page, itemUrl(fixture, doc.slug));
	await expect(image(page, 2)).toHaveAttribute('alt', 'C:\\temp\\x.png');
	await page.waitForTimeout(8_000); // past the flush debounce
	await page.goto('/');
	await page.waitForTimeout(1_000);
	expect(writes).toEqual([]);
	expect(await stored()).toBe(old(png));

	// The control: an edit elsewhere is saved, and every alt text still means the same.
	await page.goto(itemUrl(fixture, doc.slug));
	await expectEditorMounted(page);
	await expect(page.locator(SYNCED_BADGE_SELECTOR)).toBeVisible();
	await page.locator('.ProseMirror p', { hasText: 'Outro' }).click();
	await page.keyboard.press('End');
	await page.keyboard.type(' edited');
	await expect.poll(stored, { timeout: 30_000 }).toContain('Outro edited');
	await page.reload();
	await expectEditorMounted(page);
	for (const [i, alt] of ['a < b', 'run `ls` now', 'C:\\temp\\x.png'].entries()) {
		await expect(image(page, i)).toHaveAttribute('alt', alt);
	}
});
