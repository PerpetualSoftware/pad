import { test, expect } from './fixtures';
import type { Locator } from '@playwright/test';
import { authJson, createWorkspace, deleteWorkspace } from './lib/attachment-viewer';
import { browserLogin } from './lib/collab-helpers';

async function box(locator: Locator) {
	await expect(locator).toBeAttached();
	const bounds = await locator.boundingBox();
	expect(bounds).not.toBeNull();
	return bounds!;
}

for (const layout of ['content-primary', 'balanced', 'fields-primary'] as const) {
	test(`commitment When panel does not reserve blank height (${layout})`, async ({ page, request, fixture }, testInfo) => {
		if (testInfo.project.name === 'desktop-chromium') {
			await page.setViewportSize({ width: 1440, height: 900 });
		}
		const { slug: ws } = await createWorkspace(fixture, request, `When panel ${layout}`);
		const headers = authJson(fixture);
		try {
			const collResp = await request.get(`/api/v1/workspaces/${ws}/collections/tasks`, { headers });
			expect(collResp.ok(), await collResp.text()).toBe(true);
			const coll = (await collResp.json()) as { settings?: string | Record<string, unknown> };
			const existingSettings =
				typeof coll.settings === 'string' && coll.settings
					? (JSON.parse(coll.settings) as Record<string, unknown>)
					: coll.settings && typeof coll.settings === 'object'
						? coll.settings
						: {};
			const patched = await request.patch(`/api/v1/workspaces/${ws}/collections/tasks`, {
				headers,
				data: { settings: JSON.stringify({ ...existingSettings, layout }) }
			});
			expect(patched.ok(), await patched.text()).toBe(true);

			const made = await request.post(`/api/v1/workspaces/${ws}/collections/tasks/items`, {
				headers,
				data: { title: `When panel height ${layout}` }
			});
			expect(made.ok(), await made.text()).toBe(true);
			const item = (await made.json()) as { collection_prefix: string; item_number: number };
			const ref = `${item.collection_prefix}-${item.item_number}`;

			const yesterday = new Date(Date.now() - 86_400_000);
			const dtstart = `${yesterday.toISOString().slice(0, 10)}T09:00:00`;
			const created = await request.post(`/api/v1/workspaces/${ws}/items/${ref}/commitment`, {
				headers,
				data: {
					dtstart,
					tz: 'UTC',
					rrule: 'FREQ=DAILY',
					roles: { target_days: 0, target_secs: 0 }
				}
			});
			expect(created.ok(), await created.text()).toBe(true);

			await browserLogin(page);
			await page.goto(`/${fixture.adminUsername}/${ws}/tasks/${ref}`);

			const panel = page.locator('section.commitment-panel');
			await expect(panel).toBeVisible();
			await expect(panel).toContainText('every day');

			const firstRow = page.locator('.fields-panel .field-row').first();
			await expect(firstRow).toBeVisible();

			const panelBox = await box(panel);
			const firstRowBox = await box(firstRow);
			const gap = firstRowBox.y - (panelBox.y + panelBox.height);

			expect(panelBox.height, `When panel height in ${layout}`).toBeLessThan(400);
			expect(gap, `first field row comes after When panel in ${layout}`).toBeGreaterThanOrEqual(0);
			expect(gap, `gap below When panel in ${layout}`).toBeLessThanOrEqual(80);

			await testInfo.attach(`fields-panel-${layout}-${testInfo.project.name}`, {
				body: await page.locator('.fields-panel').screenshot(),
				contentType: 'image/png'
			});
		} finally {
			await deleteWorkspace(fixture, request, ws);
		}
	});
}
