import { test, expect } from './fixtures';
import { browserLogin, SYNCED_BADGE_SELECTOR, SYNC_TIMEOUT } from './lib/collab-helpers';
import { authJson } from './lib/attachment-viewer';

test('BUG-4996: toggle-only raw edits safely refuse an unseen server body', async ({ page, fixture, request }) => {
	test.setTimeout(90_000);
	const headers = authJson(fixture);
	const original = 'Original body.';
	const created = await request.post(`/api/v1/workspaces/${fixture.workspaceSlug}/collections/docs/items`, {
		headers, data: { title: `BUG-4996 ${Date.now()}`, content: original },
	});
	expect(created.ok(), await created.text()).toBeTruthy();
	const doc = await created.json() as { id: string; ref: string; seq: number };
	const endpoint = `/api/v1/workspaces/${fixture.workspaceSlug}/items/${doc.id}`;
	await browserLogin(page);
	await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}/docs?item=${doc.ref}`);
	await expect(page.locator(SYNCED_BADGE_SELECTOR)).toBeVisible({ timeout: SYNC_TIMEOUT });
	await page.getByTitle('Raw markdown editor').click();
	const editor = page.locator('.raw-textarea');
	await expect(editor).toHaveValue(original);
	const adopted = page.waitForResponse(async (r) => r.request().method() === 'GET'
		&& r.url().includes(`/api/v1/workspaces/${fixture.workspaceSlug}/items/`)
		&& r.ok() && (await r.json()).content === `OTHER ${original}`);
	const changed = await request.patch(endpoint, { headers, data: { content: `OTHER ${original}` } });
	expect(changed.ok(), await changed.text()).toBeTruthy();
	await adopted;
	// Let the response's adoption and Svelte's content-prop mirror finish.
	await page.evaluate(() => new Promise<void>((resolve) => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))));
	await expect(editor).toHaveValue(original);
	const saved = page.waitForResponse((r) => r.request().method() === 'PATCH' && r.url().endsWith(endpoint));
	await editor.click();
	await page.keyboard.press('Control+End');
	await page.keyboard.type(' USER');
	const response = await saved;
	expect(response.status(), await response.text()).toBe(409);
	expect(response.request().postDataJSON().expected_seq).toBe(doc.seq);
	const stored = await (await request.get(endpoint, { headers })).json() as { content: string };
	expect.soft(stored.content).toContain('OTHER');
	expect(stored.content).not.toContain('USER');
	await expect(page.getByRole('dialog', { name: 'This item changed since you opened the raw editor' })).toBeVisible();
	await expect(editor).toHaveValue(`${original} USER`);
});

// Reload clears rawSeedMarkdown and rawBase; the next edit must use a real
// server-received pair even if another SSE arrives while the editor is clean.
test('BUG-4996: first edit after conflict Reload and SSE preserves OTHER2', async ({ page, fixture, request }) => {
	test.setTimeout(90_000);
	const headers = authJson(fixture);
	const original = 'Original body.';
	const created = await request.post(`/api/v1/workspaces/${fixture.workspaceSlug}/collections/docs/items`, {
		headers, data: { title: `BUG-4996 reload ${Date.now()}`, content: original },
	});
	expect(created.ok(), await created.text()).toBeTruthy();
	const doc = await created.json() as { id: string; ref: string; seq: number };
	const endpoint = `/api/v1/workspaces/${fixture.workspaceSlug}/items/${doc.id}`;
	await browserLogin(page);
	await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}/docs?item=${doc.ref}`);
	await expect(page.locator(SYNCED_BADGE_SELECTOR)).toBeVisible({ timeout: SYNC_TIMEOUT });
	await page.getByTitle('Raw markdown editor').click();
	const editor = page.locator('.raw-textarea');
	await expect(editor).toHaveValue(original);

	async function otherWriter(body: string) {
		const adopted = page.waitForResponse(async (r) => r.request().method() === 'GET'
			&& r.url().includes(`/api/v1/workspaces/${fixture.workspaceSlug}/items/`)
			&& r.ok() && (await r.json()).content === body);
		const response = await request.patch(endpoint, { headers, data: { content: body } });
		expect(response.ok(), await response.text()).toBeTruthy();
		const row = await response.json() as { seq: number; content: string };
		await adopted;
		await page.evaluate(() => new Promise<void>((resolve) => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))));
		return row;
	}
	const reloaded = `OTHER ${original}`;
	await otherWriter(reloaded);
	const refused = page.waitForResponse((r) => r.request().method() === 'PATCH' && r.url().endsWith(endpoint));
	await editor.fill(`${original} discarded`);
	expect((await refused).status()).toBe(409);
	const dialog = page.getByRole('dialog', { name: 'This item changed since you opened the raw editor' });
	await expect(dialog).toBeVisible();
	await dialog.getByRole('button', { name: 'Reload the stored text' }).click();
	await expect(dialog).toBeHidden();
	await expect(editor).toHaveValue(reloaded);
	// Reload discarded the pending edit and left the stored body on screen.
	await expect(editor).not.toHaveValue(/discarded/);
	// A clean editor does not cancel unload to warn about unsaved edits.
	expect(await page.evaluate(() => window.dispatchEvent(new Event('beforeunload', { cancelable: true })))).toBe(true);

	const other = await otherWriter(`OTHER2 ${reloaded}`);
	const shown = await editor.inputValue();
	const saved = page.waitForResponse((r) => r.request().method() === 'PATCH' && r.url().endsWith(endpoint));
	await editor.click();
	await page.keyboard.press('Control+End');
	await page.keyboard.type(' USER');
	const response = await saved;
	console.log('BUG-4996 null-seed evidence:', { shown, server: { seq: other.seq, content: other.content }, sent: response.request().postDataJSON(), status: response.status() });
	expect(response.ok(), await response.text()).toBeTruthy();
	const stored = await (await request.get(endpoint, { headers })).json() as { content: string };
	expect.soft(stored.content).toContain('OTHER2');
	expect.soft(stored.content).toContain('USER');
	await expect(editor).toHaveValue(stored.content);
});
