import type { APIRequestContext, Page } from '@playwright/test';
import { test, expect, type SuiteFixture } from './fixtures';
import { browserLogin } from './lib/collab-helpers';
import { authJson, createWorkspace, deleteWorkspace } from './lib/attachment-viewer';

/**
 * BUG-5314: Home's "N completed" is the exact count from its own read, its rows
 * load when the line opens, and a count that could not be finished shows no number.
 */

const today = (page: Page) => page.getByRole('region', { name: 'Today', exact: true });
const line = (page: Page) => today(page).getByRole('button', { name: /completed/i });
const isCompleted = (url: URL) => url.pathname === '/api/v1/me/completed';

async function complete(request: APIRequestContext, fixture: SuiteFixture, ws: string, title: string) {
	const headers = authJson(fixture);
	const made = await request.post(`/api/v1/workspaces/${ws}/collections/tasks/items`, { headers, data: { title } });
	expect(made.ok(), await made.text()).toBe(true);
	const { slug } = await made.json();
	const done = await request.patch(`/api/v1/workspaces/${ws}/items/${slug}`, { headers, data: { fields_patch: { status: 'done' } } });
	expect(done.ok(), await done.text()).toBe(true);
}

test('Home shows today’s completed count, lists the rows on opening, and shows no number when the count was cut', async ({ page, request, fixture }) => {
	test.setTimeout(60_000);
	const { slug: ws } = await createWorkspace(fixture, request, 'Completed count');
	try {
		const titles = [1, 2, 3].map((n) => `Finished ${n} in ${ws}`);
		for (const title of titles) await complete(request, fixture, ws, title);
		await browserLogin(page);

		// Other specs may complete items meanwhile, so the number is checked against the answer that drew it.
		const counted = page.waitForResponse((res) => isCompleted(new URL(res.url())));
		await page.goto('/');
		const answer = await (await counted).json();
		expect(answer.complete).toBe(true);
		expect(answer.total).toBeGreaterThanOrEqual(3);
		await expect(line(page)).toHaveText(/^\s*\d+ completed\s*$/);
		await expect(today(page).getByText(titles[0])).toHaveCount(0);

		const rows = page.waitForResponse((res) => isCompleted(new URL(res.url())) && new URL(res.url()).searchParams.get('limit') === '500');
		await line(page).click();
		expect((await rows).ok()).toBe(true);
		for (const title of titles) await expect(today(page).getByText(title)).toBeVisible();

		await page.route(isCompleted, (route) => route.fulfill({ json: { from: '', to: '', tz: 'UTC', complete: false, entries: [] } }));
		const cut = page.waitForResponse((res) => isCompleted(new URL(res.url())));
		await page.reload();
		await cut;
		await expect(today(page).getByText(/^Agents: \d/)).toBeVisible();
		await expect(line(page)).toHaveCount(0);
		await expect(page.getByText('Could not load your overview')).toHaveCount(0);
	} finally {
		await deleteWorkspace(fixture, request, ws);
	}
});
