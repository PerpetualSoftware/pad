import { test, expect } from './fixtures';
import { browserLogin } from './lib/collab-helpers';
import type { APIRequestContext } from '@playwright/test';
import type { SuiteFixture } from './fixtures';

/**
 * BUG-5520: the pane menu's "Move to collection…" dropped values the
 * destination cannot hold without a word. It now opens the copy dialog, which
 * names them, before anything is sent to /move.
 */

const DESKTOP = { width: 1280, height: 800 };

function headers(fixture: SuiteFixture) {
	return { Authorization: `Bearer ${fixture.apiToken}`, 'Content-Type': 'application/json' };
}

async function seedCollection(request: APIRequestContext, fixture: SuiteFixture, name: string, fields: unknown[]) {
	const r = await request.post(`/api/v1/workspaces/${fixture.workspaceSlug}/collections`, {
		headers: headers(fixture),
		data: { name, schema: JSON.stringify({ fields }) },
	});
	expect(r.ok(), await r.text()).toBeTruthy();
	return (await r.json()) as { slug: string; name: string };
}

test('a pane-menu move names the values it would lose before moving', async ({ page, fixture, request }, testInfo) => {
	test.skip(testInfo.project.name !== 'desktop-chromium', 'viewport driven explicitly');
	await page.setViewportSize(DESKTOP);
	await browserLogin(page);

	const stamp = Date.now();
	const source = await seedCollection(request, fixture, `ML Src ${stamp}`, [
		{ key: 'estimate', label: 'Estimate', type: 'number' },
	]);
	const target = await seedCollection(request, fixture, `ML Dst ${stamp}`, [
		{ key: 'note', label: 'Note', type: 'text' },
	]);
	const created = await request.post(
		`/api/v1/workspaces/${fixture.workspaceSlug}/collections/${source.slug}/items`,
		{
			headers: headers(fixture),
			data: { title: `Move loses estimate ${stamp}`, fields: JSON.stringify({ estimate: 5 }), content: '' },
		}
	);
	expect(created.ok(), await created.text()).toBeTruthy();
	const { id, slug } = (await created.json()) as { id: string; slug: string };

	const moves: string[] = [];
	page.on('request', (r) => {
		if (r.method() === 'POST' && /\/move(\?|$)/.test(r.url())) moves.push(r.url());
	});

	await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}/${source.slug}/${slug}`);
	await page.getByRole('button', { name: 'More item actions' }).first().click();
	await page.getByRole('menuitem', { name: 'Move to collection…' }).click();
	await page.getByRole('menuitem', { name: target.name, exact: true }).click();

	const dialog = page.getByRole('dialog', { name: /^Copy or move / });
	await expect(dialog).toBeVisible();
	await expect(dialog.getByText(`Moving to ${target.name} will remove Estimate.`)).toBeVisible();
	const confirm = dialog.getByRole('button', { name: 'Move anyway', exact: true });
	await expect(confirm).toBeEnabled();
	expect(moves, 'nothing was moved before the user agreed').toEqual([]);

	const moved = page.waitForResponse((r) => /\/move(\?|$)/.test(r.url()) && r.request().method() === 'POST');
	await confirm.click();
	expect((await moved).status()).toBe(200);
	await expect(dialog).toBeHidden();

	const after = await request.get(`/api/v1/workspaces/${fixture.workspaceSlug}/items/${id}`, {
		headers: headers(fixture),
	});
	const body = (await after.json()) as { id: string; collection_slug?: string };
	expect(body.id, 'the same item moved, not a copy').toBe(id);
	expect(body.collection_slug).toBe(target.slug);
});
