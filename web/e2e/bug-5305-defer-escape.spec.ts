import { request as playwrightRequest, type APIRequestContext, type Page } from '@playwright/test';
import { test, expect, suiteFixture } from './fixtures';

/**
 * BUG-5305: with an item open beside the list, Escape in a row's Defer menu
 * closes the menu and gives focus back to its button. The next Escape closes
 * the item.
 */

const PASSWORD = 'Playwright-Defer-Escape-2026!';

test.use({ viewport: { width: 1920, height: 1000 } });

async function ok(resp: Awaited<ReturnType<APIRequestContext['get']>>, what: string) {
	expect(resp.ok(), `${what}: ${resp.status()} ${await resp.text()}`).toBe(true);
	return resp.json();
}

/** A fresh member with one item waiting on them, so its row is the only one. */
async function seed(): Promise<string> {
	const { baseURL, adminSessionToken } = suiteFixture();
	const tag = `${Date.now().toString(36)}${Math.random().toString(36).slice(2, 6)}`;
	const email = `e2e-defer-${tag}@example.com`;
	const client = (token?: string) =>
		playwrightRequest.newContext({ baseURL, extraHTTPHeaders: token ? { Authorization: `Bearer ${token}` } : {} });

	const admin = await client(adminSessionToken);
	await ok(await admin.post('/api/v1/auth/register', { data: { email, username: `e2edefer${tag}`, name: `Defer ${tag}`, password: PASSWORD } }), 'register');
	await admin.dispose();
	const anon = await client();
	const { token } = await ok(await anon.post('/api/v1/auth/login', { data: { email, password: PASSWORD } }), 'login');
	await anon.dispose();

	const member = await client(token);
	try {
		const me = await ok(await member.get('/api/v1/auth/me'), 'me');
		const { slug: ws } = await ok(await member.post('/api/v1/workspaces', { data: { name: `Defer ${tag}`, template: 'startup' } }), 'workspace');
		const { slug: asks } = await ok(await member.post(`/api/v1/workspaces/${ws}/collections`, { data: { name: 'Asks', awaits_human: true } }), 'asks');
		await ok(await member.post(`/api/v1/workspaces/${ws}/collections/${asks}/items`, { data: { title: 'Pick a launch day', assigned_user_id: me.id } }), 'item');
		return email;
	} finally {
		await member.dispose();
	}
}

/** Replace the fixture's admin session with the seeded member's. */
async function signIn(page: Page, email: string) {
	await page.goto('/api/v1/health/live');
	const status = await page.evaluate(async (data) => {
		const r = await fetch('/api/v1/auth/login', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(data) });
		return r.status;
	}, { email, password: PASSWORD });
	expect(status).toBe(200);
}

/** The page with the row's item open in the pane. */
async function openBeside(page: Page, path: string) {
	await signIn(page, await seed());
	await page.goto(path);
	const row = page.getByTestId('needs-row');
	await expect(row).toHaveCount(1);
	await row.locator('a.title').click();
	const pane = page.locator('aside.item-pane');
	await expect(pane.getByText('Pick a launch day').first()).toBeVisible();
	return { row, pane, defer: row.locator('.defer-wrap > button'), menu: page.getByRole('group', { name: 'Defer until' }) };
}

test.beforeEach(({}, testInfo) => {
	test.skip(testInfo.project.name !== 'desktop-chromium', 'the pane sits beside the list on a desktop only');
	test.setTimeout(60_000);
});

for (const { name, path, field } of [
	{ name: 'Home', path: '/', field: false },
	{ name: 'Home, from the date field', path: '/', field: true },
	{ name: 'Needs you', path: '/needs', field: false }
]) {
	test(`${name}: Escape closes the Defer menu, then the item`, async ({ page }) => {
		const { pane, defer, menu } = await openBeside(page, path);
		await defer.click();
		await expect(menu).toBeVisible();
		if (field) {
			await menu.getByLabel('Defer until date').focus();
			await expect(menu.getByLabel('Defer until date')).toBeFocused();
		} else {
			await expect(menu.getByRole('button').first()).toBeFocused();
		}

		await page.keyboard.press('Escape');
		await expect(menu).toHaveCount(0);
		await expect(page, 'the item is still open').toHaveURL(/[?&]item=/);
		await expect(pane).toBeVisible();
		await expect(defer).toBeFocused();

		await page.keyboard.press('Escape');
		await expect(pane).toHaveCount(0);
		await expect(page).not.toHaveURL(/[?&]item=/);
	});
}

test('Needs you: Escape closes the more actions menu, then the item', async ({ page }) => {
	const { row, pane } = await openBeside(page, '/needs');
	const more = row.getByRole('button', { name: /^More actions/ });
	const menu = page.getByRole('menu');
	// From the menu, and from its button.
	for (const from of ['menu', 'button']) {
		await more.click();
		await expect(menu.getByRole('menuitem').first()).toBeFocused();
		if (from === 'button') await more.focus();
		await page.keyboard.press('Escape');
		await expect(menu).toHaveCount(0);
		await expect(page).toHaveURL(/[?&]item=/);
		await expect(more).toBeFocused();
	}
	await page.keyboard.press('Escape');
	await expect(pane).toHaveCount(0);
});
