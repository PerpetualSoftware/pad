import { test, expect } from './fixtures';
import type { APIRequestContext } from '@playwright/test';
import { browserLogin, expectEditorMounted, seedDoc, SYNCED_BADGE_SELECTOR } from './lib/collab-helpers';
import { authJson, itemUrl } from './lib/attachment-viewer';

/**
 * PIPES IN A TABLE (BUG-5349). A save wrote a cell's pipe without its backslash, and a
 * load dropped what went past the header, so two saves lost the last column.
 */

type Fixture = Parameters<typeof seedDoc>[0];

const table = (...rows: string[]) => ['Intro\n', '| a | b |', '| --- | --- |', ...rows, '\nOutro'].join('\n');
const escaped = ['| x\\|y | t1 |', '| `c\\|d` | t2 |'];
const BODY = table(...escaped, '| one | two | three |');

async function seedTable(fixture: Fixture, request: APIRequestContext, title: string) {
	const doc = await seedDoc(fixture, request, title);
	const url = `/api/v1/workspaces/${fixture.workspaceSlug}/items/${doc.slug}`;
	const resp = await request.patch(url, { headers: authJson(fixture), data: { content: BODY } });
	expect(resp.ok()).toBe(true);
	const stored = async () => (await (await request.get(url, { headers: authJson(fixture) })).json()).content as string;
	expect(await stored()).toBe(BODY);
	return { doc, stored };
}

test('two edits elsewhere keep every cell of a table with pipes', async ({ page, fixture, request }, info) => {
	test.skip(info.project.name !== 'desktop-chromium');
	await browserLogin(page);
	const { doc, stored } = await seedTable(fixture, request, 'Pipes edited');
	const saved = table(...escaped, '| one | two \\| three |');
	let text = 'Outro';
	for (const word of [' first', ' second']) {
		await page.goto(itemUrl(fixture, doc.slug));
		const editor = await expectEditorMounted(page);
		await expect(page.locator(SYNCED_BADGE_SELECTOR)).toBeVisible();
		await expect(editor.locator('td')).toHaveText(['x|y', 't1', 'c|d', 't2', 'one', 'two | three']);
		await editor.locator('p').filter({ hasText: 'Outro' }).click();
		await page.keyboard.press('End');
		await page.keyboard.type(word);
		text += word;
		await expect.poll(stored, { timeout: 15_000 }).toBe(saved.replace('Outro', text));
	}
});

test('opening and leaving the item does not change its table', async ({ page, fixture, request }, info) => {
	test.skip(info.project.name !== 'desktop-chromium');
	await browserLogin(page);
	const { doc, stored } = await seedTable(fixture, request, 'Pipes opened');
	const writes: string[] = [];
	page.on('request', (r) => {
		if (r.method() === 'PATCH' && r.url().includes(`/items/${doc.id}`)) writes.push(r.url());
	});
	await page.goto(itemUrl(fixture, doc.slug));
	const editor = await expectEditorMounted(page);
	await expect(page.locator(SYNCED_BADGE_SELECTOR)).toBeVisible();
	await editor.locator('p').filter({ hasText: 'Outro' }).click();
	await page.waitForTimeout(8_000); // past the flush debounce
	await page.goto('/');
	await page.waitForTimeout(1_000);
	expect(writes).toEqual([]);
	expect(await stored()).toBe(BODY);
});
