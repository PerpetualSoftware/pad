import { test, expect } from './fixtures';
import { browserLogin, SYNCED_BADGE_SELECTOR, SYNC_TIMEOUT } from './lib/collab-helpers';
import { authJson } from './lib/attachment-viewer';

test('BUG-4995: raw crash draft patches USER and MORE over OTHER from its original base', async ({ browser, fixture, request }) => {
	test.setTimeout(120_000);
	const headers = authJson(fixture);
	const original = 'Original body.';
	const created = await request.post(`/api/v1/workspaces/${fixture.workspaceSlug}/collections/docs/items`, {
		headers, data: { title: `BUG-4995 ${Date.now()}`, content: original },
	});
	expect(created.ok(), await created.text()).toBeTruthy();
	const doc = await created.json() as { id: string; ref: string; seq: number };
	const me = await (await request.get('/api/v1/auth/me', { headers })).json() as { id: string };
	const key = `pad:refused-raw-draft:${me.id}:${doc.id}`;
	const endpoint = `/api/v1/workspaces/${fixture.workspaceSlug}/items/${doc.id}`;
	const url = `/${fixture.adminUsername}/${fixture.workspaceSlug}/docs?item=${doc.ref}`;
	const ctx = await browser.newContext();
	const page = await ctx.newPage();
	await page.clock.install();
	await browserLogin(page);
	await page.goto(url);
	await expect(page.locator(SYNCED_BADGE_SELECTOR)).toBeVisible({ timeout: SYNC_TIMEOUT });
	await page.getByTitle('Raw markdown editor').click();
	await expect(page.locator('.raw-textarea')).toHaveValue(original);
	await page.clock.pauseAt(await page.evaluate(() => Date.now() + 1000));
	let sends = 0;
	await page.route(`**/api/v1/workspaces/${fixture.workspaceSlug}/items/*`, (route) => {
		if (route.request().method() === 'PATCH') { sends++; return route.abort(); }
		return route.continue();
	});
	await page.locator('.raw-textarea').fill(`${original} USER`);
	const adopted = page.waitForResponse(async (r) => r.request().method() === 'GET'
		&& r.url().includes(`/api/v1/workspaces/${fixture.workspaceSlug}/items/`)
		&& r.ok() && (await r.json()).content === `OTHER ${original}`);
	const changed = await request.patch(endpoint, { headers, data: { content: `OTHER ${original}` } });
	expect(changed.ok(), await changed.text()).toBeTruthy();
	await adopted;
	// Keep typing inside the 1200ms debounce while crossing the next
	// 2000ms keeper tick, regardless of its phase at pauseAt(). This is the nothing-sent timeline: a send would
	// intentionally make this base stale and offer Copy instead of Restore.
	await page.clock.runFor(1000);
	await page.locator('.raw-textarea').fill(`${original} USER MORE`);
	await page.clock.runFor(1000);
	// Another input keeps the debounce pending until a tick sees MORE.
	await page.locator('.raw-textarea').fill(`${original} USER MORE`);
	await page.clock.runFor(1000);
	await expect.poll(async () => JSON.parse((await page.evaluate((k) => localStorage.getItem(k), key)) ?? 'null'))
		.toMatchObject({ markdown: `${original} USER MORE` });
	const kept = JSON.parse((await page.evaluate((k) => localStorage.getItem(k), key))!);
	expect.soft(kept.baseSeq).toBe(doc.seq);
	expect.soft(kept.baseBody).toBe(original);
	expect(sends, 'crash before either debounce sends').toBe(0);
	const state = await ctx.storageState();
	await ctx.close({ runBeforeUnload: false });
	const againContext = await browser.newContext({ storageState: state });
	const again = await againContext.newPage();
	await browserLogin(again);
	await again.goto(url);
	const notice = again.getByTestId('refused-raw-draft');
	await expect(notice).toBeVisible({ timeout: SYNC_TIMEOUT });
	await notice.getByRole('button', { name: 'Restore it' }).click();
	const ask = again.getByRole('dialog', { name: 'Unsaved edits in an open tab' });
	let confirmed = false;
	await expect.poll(async () => {
		if (!confirmed && await ask.isVisible()) {
			confirmed = true;
			await ask.getByRole('button', { name: 'Overwrite them' }).click();
		}
		return (await (await request.get(endpoint, { headers })).json()).content as string;
	}, { timeout: SYNC_TIMEOUT }).toBe(`OTHER ${original} USER MORE`);
	await againContext.close();
});
