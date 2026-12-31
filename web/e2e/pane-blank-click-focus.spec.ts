import { test, expect } from './fixtures';
import { browserLogin, seedDoc } from './lib/collab-helpers';

test('desktop: Tab enters the pane after a blank click and j', async ({ page, fixture, request }, testInfo) => {
	test.skip(testInfo.project.name !== 'desktop-chromium', 'desktop split pane only');
	await page.setViewportSize({ width: 1200, height: 900 });
	await browserLogin(page);
	await seedDoc(fixture, request, 'Blank click alpha');
	await seedDoc(fixture, request, 'Blank click bravo');
	// Keep the banner's blank top margin available even if other specs have
	// already recorded agent activity in the shared workspace.
	await page.route(`**/workspaces/${fixture.workspaceSlug}/agent-activity`, route =>
		route.fulfill({ json: { has_agent_activity: false } }),
	);
	await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}/docs?view=list`);

	const main = page.getByRole('main');
	const connect = main.getByRole('button', { name: 'Connect agent' });
	await expect(connect).toBeVisible();
	await page.locator('.item-card').first().click();
	const pane = page.locator('.item-pane');
	await expect(pane).toBeVisible();
	const item = () => new URL(page.url()).searchParams.get('item');
	const opened = item();
	expect(opened).not.toBeNull();

	// Click the blank margin above the list. Inside .list-column a background
	// click intentionally dismisses the pane.
	await main.evaluate(el => el.scrollTop = 0);
	await main.click({ position: { x: 40, y: 4 } });
	expect.soft(await page.evaluate(() => document.activeElement === document.body)).toBe(true);
	await expect(pane).toBeVisible();
	await page.keyboard.press('j');
	await expect.poll(item).not.toBe(opened);
	await page.keyboard.press('Tab');
	await expect(pane).toBeFocused();

	// A deliberate skip uses native Tab order, even with a selected row.
	await page.getByRole('link', { name: 'Skip to content' }).press('Enter');
	await expect(main).toBeFocused();
	await page.keyboard.press('Tab');
	await expect(connect).toBeFocused();
});
