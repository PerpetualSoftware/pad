import type { APIRequestContext, Locator, Page } from '@playwright/test';
import { test, expect, type SuiteFixture } from './fixtures';
import { seedDoc } from './lib/collab-helpers';

/**
 * BUG-5292: a phone has no sidebar. The bottom bar, the workspace sheet and the
 * account sheet hold everything it did, and a swipe from the left edge does nothing.
 */

const base = (fixture: SuiteFixture) => `/${fixture.adminUsername}/${fixture.workspaceSlug}`;
const sidebar = (page: Page) => page.locator('aside.sidebar');
const headers = (fixture: SuiteFixture) => ({
	Authorization: `Bearer ${fixture.apiToken}`,
	'Content-Type': 'application/json'
});

/** A new workspace, so a reorder touches no other test and the home page shows the setup guide. */
async function ownWorkspace(request: APIRequestContext, fixture: SuiteFixture): Promise<string> {
	const name = `bug5292-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`;
	const made = await request.post('/api/v1/workspaces', { headers: headers(fixture), data: { name, slug: name } });
	expect(made.ok(), await made.text()).toBeTruthy();
	const { slug } = await made.json();
	// The roles page needs a role to show.
	for (const [path, data] of [
		['collections', { name: 'Alpha', icon: '📁' }],
		['agent-roles', { name: 'Reviewer' }]
	] as const) {
		const added = await request.post(`/api/v1/workspaces/${slug}/${path}`, { headers: headers(fixture), data });
		expect(added.ok(), await added.text()).toBeTruthy();
	}
	return slug;
}
const inInert = (el: Locator) => el.evaluate((node) => !!node.closest('[inert]'));

test.describe('on a phone', () => {
	test.beforeEach(({}, testInfo) => {
		test.skip(testInfo.project.name !== 'mobile-chromium', 'a phone case');
	});

	async function swipeFromEdge(page: Page) {
		const cdp = await page.context().newCDPSession(page);
		await cdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x: 5, y: 500 }] });
		for (const x of [20, 40, 70, 120, 200]) {
			await cdp.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: [{ x, y: 500 }] });
		}
		await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
	}

	for (const where of ['a collection', 'the workspace home', 'an item'] as const) {
		test(`a swipe from the left edge changes nothing on ${where} page`, async ({ page, fixture, request }) => {
			if (where === 'a collection') {
				await page.goto(`${base(fixture)}/tasks`);
				await expect(page.getByRole('button', { name: 'Toggle filters' })).toBeVisible();
			} else if (where === 'an item') {
				await page.goto(`${base(fixture)}/docs/${(await seedDoc(fixture, request, 'Edge swipe')).slug}`);
				await expect(page.locator('.editor-content .ProseMirror')).toBeVisible({ timeout: 20_000 });
			} else {
				await page.goto(`/${fixture.adminUsername}/${await ownWorkspace(request, fixture)}`);
				await expect(page.getByRole('button', { name: /Skip setup/ })).toBeVisible();
			}
			const url = page.url();
			await swipeFromEdge(page);
			// Longer than the slide the drawer used to have.
			await page.waitForTimeout(400);
			await expect(sidebar(page)).toHaveCount(0);
			await expect(page.locator('.backdrop, .ds-panel')).toHaveCount(0);
			expect(page.url()).toBe(url);
		});
	}

	for (const [where, path] of [
		['a workspace page', '/tasks'],
		['Home', null],
		['the chat inbox', null],
		['a page that does not exist', '/a/b/c/d']
	] as const) {
		test(`the account sheet opens and closes the notifications on ${where}`, async ({ page, fixture }) => {
			await page.goto(path ? base(fixture) + path : where === 'Home' ? '/' : '/messages');
			const avatar = page.getByRole('button', { name: 'Account', exact: true });
			const sheet = page.getByRole('dialog', { name: 'Account', exact: true });
			const panel = page.getByRole('dialog', { name: 'Notifications' });
			await expect(avatar).toHaveCount(1);
			for (const close of ['button', 'Escape'] as const) {
				await avatar.tap();
				await expect(sheet.locator('.version')).toHaveText(/^(dev|v\d)/);
				await sheet.getByRole('button', { name: /^Notifications/ }).tap();
				await expect(panel).toBeVisible();
				await expect(sheet).toHaveCount(0);
				await expect(panel).toBeFocused();
				expect(await inInert(panel)).toBe(false);
				if (close === 'button') await panel.getByRole('button', { name: 'Close notifications' }).tap();
				else await page.keyboard.press('Escape');
				await expect(panel).toHaveCount(0);
				await expect(avatar).toBeFocused();
			}
		});
	}

	test('the workspace sheet reaches every destination and collection', async ({ page, fixture, request }) => {
		test.setTimeout(90_000);
		const slug = await ownWorkspace(request, fixture);
		const root = `/${fixture.adminUsername}/${slug}`;
		const listed = await request.get(`/api/v1/workspaces/${slug}/collections`, { headers: headers(fixture) });
		const collections = ((await listed.json()) as { slug: string; name: string }[]);
		expect(collections.length).toBeGreaterThan(2);

		await page.goto(`${root}/settings`);
		const sheet = page.getByRole('dialog', { name: 'Workspace', exact: true });
		const go = async (row: Locator, path: string) => {
			await page.locator('nav.bottom-nav').getByRole('button').filter({ hasText: 'Workspace' }).tap();
			await row.tap();
			await expect(page).toHaveURL(new RegExp(`${path}(\\?.*)?$`));
			await expect(sheet).toHaveCount(0);
		};
		for (const name of ['Dashboard', 'Insights', 'Graph', 'Roles', 'Activity', 'Starred', 'Tags', 'Library', 'Settings']) {
			const path = name === 'Dashboard' ? root : `${root}/${name.toLowerCase()}`;
			await go(sheet.locator('.tile').filter({ hasText: name }), path);
		}
		for (const c of collections) {
			await go(sheet.locator('button.coll').filter({ has: page.getByText(c.name, { exact: true }) }), `${root}/${c.slug}`);
		}
	});

	test('quick-add works from the workspace home page', async ({ page, fixture, request }) => {
		const slug = await ownWorkspace(request, fixture);
		await page.goto(`/${fixture.adminUsername}/${slug}`);
		await expect(page.getByRole('button', { name: /Skip setup/ })).toBeVisible();
		const dialog = page.getByRole('dialog', { name: 'Quick add' });
		// The key does nothing until the workspace's collections have loaded.
		await expect(async () => {
			await page.keyboard.press('c');
			await expect(dialog).toBeVisible({ timeout: 500 });
		}).toPass({ timeout: 10_000 });
		const title = `Phone quick add ${Date.now()}`;
		await dialog.getByRole('textbox', { name: 'New item title' }).fill(title);
		await dialog.getByRole('button', { name: 'Add and open' }).tap();
		// The item page drops ?new=1 once it has read it, so wait for the item itself.
		await expect(page).toHaveURL(/\/tasks\/TASK-\d+(\?|$)/);
		const item = await request.get(`/api/v1/workspaces/${slug}/items/${new URL(page.url()).pathname.split('/').pop()}`, {
			headers: headers(fixture)
		});
		expect((await item.json()).title).toBe(title);
	});
});

test.describe('on a desktop', () => {
	test.beforeEach(({}, testInfo) => {
		test.skip(testInfo.project.name !== 'desktop-chromium', 'a desktop case');
	});

	test('the sidebar hides and shows', async ({ page, fixture }) => {
		await page.goto(`${base(fixture)}/tasks`);
		await expect(sidebar(page).getByRole('link', { name: 'Dashboard' })).toBeVisible();
		const shown = (await sidebar(page).boundingBox())!.width;
		expect(shown).toBe(260);
		const width = async () => (await sidebar(page).boundingBox())?.width;
		await page.getByRole('button', { name: 'Hide sidebar' }).click();
		await expect.poll(width).toBeLessThanOrEqual(1);
		await page.getByRole('button', { name: 'Open sidebar' }).click();
		await expect.poll(width).toBe(shown);
		await page.keyboard.press('ControlOrMeta+\\');
		await expect.poll(width).toBeLessThanOrEqual(1);
		await page.keyboard.press('ControlOrMeta+\\');
		await expect.poll(width).toBe(shown);
	});

	test('narrowing the window to phone width and back keeps quick-add and opens the sidebar', async ({ page, fixture, request }) => {
		const wide = { width: 1280, height: 800 };
		const narrow = { width: 700, height: 800 };
		await page.setViewportSize(narrow);
		await page.goto(`/${fixture.adminUsername}/${await ownWorkspace(request, fixture)}`);
		await page.getByRole('button', { name: /Skip setup/ }).click();
		await page.getByRole('button', { name: '+ New Task' }).click();
		const dialog = page.getByRole('dialog', { name: 'Quick add' });
		const title = dialog.getByRole('textbox', { name: 'New item title' });
		await title.fill('Half a title');
		await expect(sidebar(page)).toHaveCount(0);
		for (let i = 0; i < 2; i++) {
			await page.setViewportSize(wide);
			await expect(sidebar(page)).toBeVisible();
			await expect.poll(async () => (await sidebar(page).boundingBox())?.width).toBe(260);
			await expect(title).toHaveValue('Half a title');
			await page.setViewportSize(narrow);
			await expect(sidebar(page)).toHaveCount(0);
			await expect(title).toHaveValue('Half a title');
		}
		const added = `Narrow quick add ${Date.now()}`;
		await title.fill(added);
		await dialog.getByRole('button', { name: 'Add', exact: true }).click();
		await expect(title).toHaveValue('');
		await dialog.getByRole('button', { name: 'Close' }).click();
		await expect(page.getByText('Added').first()).toBeVisible();
	});

	test('a drag cut short by a narrow window leaves the collection list working', async ({ page, fixture, request }) => {
		const slug = await ownWorkspace(request, fixture);
		await page.setViewportSize({ width: 1280, height: 900 });
		await page.goto(`/${fixture.adminUsername}/${slug}`);
		const rows = sidebar(page).locator('.nav-section .nav-label');
		await expect(rows.filter({ hasText: 'Alpha' })).toBeVisible();
		const before = (await rows.allTextContents()).sort();
		const from = (await rows.filter({ hasText: 'Alpha' }).boundingBox())!;
		await page.mouse.move(from.x + 10, from.y + 8);
		await page.mouse.down();
		await page.mouse.move(from.x + 14, from.y - 20, { steps: 5 });
		await expect(page.locator('#dnd-action-dragged-el')).toHaveCount(1);
		await page.setViewportSize({ width: 700, height: 900 });
		await page.waitForTimeout(400);
		await page.mouse.up();
		await expect(page.locator('#dnd-action-dragged-el')).toHaveCount(0);
		await expect(sidebar(page)).toHaveCount(0);

		await page.setViewportSize({ width: 1280, height: 900 });
		await expect(rows.first()).toBeVisible();
		await expect.poll(async () => (await rows.allTextContents()).sort()).toEqual(before);
		await page.getByTitle('New collection').click();
		const dialog = page.getByRole('dialog', { name: 'New Collection', exact: true });
		await dialog.getByRole('button', { name: /Blank/ }).click();
		await dialog.getByRole('textbox').first().fill('Gamma');
		await dialog.getByRole('button', { name: /^Create/ }).click();
		await expect(rows.filter({ hasText: 'Gamma' }), 'the list still follows the workspace').toBeVisible();
	});
});
