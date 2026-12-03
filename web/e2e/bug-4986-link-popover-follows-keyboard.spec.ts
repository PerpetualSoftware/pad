import { test, expect } from './fixtures';
import { browserLogin } from './lib/collab-helpers';
import type { Page } from '@playwright/test';

/**
 * BUG-4986 — on a phone, the first tap on a body link (keyboard down) showed
 * the link popover, then the keyboard opened, the visible area shrank and the
 * link scrolled into view, while the popover kept the coordinates it was given
 * at the tap. It was left under the keyboard or away from the link, so opening
 * a link took three taps instead of two.
 *
 * Chromium emulation raises no soft keyboard, so the keyboard is modelled by
 * what it does to the page: the viewport shrinks, then the caret's line is
 * scrolled into view inside the item pane. The assertion is geometric: after
 * both, the popover sits just under the link and inside the visible area.
 */

const LINK_TEXT = 'the example link';

async function openItemWithLowLink(page: Page, fixture: { apiToken: string; workspaceSlug: string; adminUsername: string }, request: import('@playwright/test').APIRequestContext) {
	const stamp = Date.now();
	const filler = Array.from({ length: 14 }, (_, i) => `Paragraph ${i + 1} of filler text so the link sits low on the page.`).join('\n\n');
	const content = `${filler}\n\nRead [${LINK_TEXT}](https://example.com/docs) for details.\n\n${filler}`;
	const created = await request.post(`/api/v1/workspaces/${fixture.workspaceSlug}/collections/docs/items`, {
		headers: { Authorization: `Bearer ${fixture.apiToken}`, 'Content-Type': 'application/json' },
		data: { title: `B4986 link popover ${stamp}`, content },
	});
	expect(created.ok(), await created.text()).toBeTruthy();
	const item = await created.json();
	await browserLogin(page);
	await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}/docs?item=${item.ref}`);
	const link = page.locator('.ProseMirror a', { hasText: LINK_TEXT });
	await expect(link).toBeVisible({ timeout: 15_000 });
	return link;
}

/** Just under the link: within a few pixels of the 4px the popover asks for. */
function near(gap: number | undefined) {
	return gap !== undefined && gap >= 0 && gap <= 10;
}

/** Popover top vs link bottom, and whether the popover is inside the visual viewport. */
async function geometry(page: Page) {
	return page.evaluate((text) => {
		const link = Array.from(document.querySelectorAll('.ProseMirror a')).find((a) => a.textContent?.includes(text));
		const pop = document.querySelector('.link-popover');
		if (!link || !pop) return null;
		const l = link.getBoundingClientRect();
		const p = pop.getBoundingClientRect();
		const vv = window.visualViewport;
		const vTop = vv ? vv.offsetTop : 0;
		const vBottom = vv ? vv.offsetTop + vv.height : window.innerHeight;
		return { gap: p.top - l.bottom, popTop: p.top, popBottom: p.bottom, vTop, vBottom };
	}, LINK_TEXT);
}

for (const colorScheme of ['light', 'dark'] as const) {
	test(`BUG-4986: the link popover follows the link when the keyboard opens (${colorScheme})`, async ({ page, fixture, request }, testInfo) => {
		test.skip(testInfo.project.name !== 'mobile-chromium', 'the soft keyboard is a phone case');
		await page.emulateMedia({ colorScheme });
		const link = await openItemWithLowLink(page, fixture, request);

		// Put the link in the lower part of the screen, as a reader scrolling down would.
		await link.evaluate((el) => el.scrollIntoView({ block: 'end' }));
		await link.tap();
		const popover = page.locator('.link-popover');
		await expect(popover).toBeVisible();
		await page.screenshot({ path: testInfo.outputPath(`phone-${colorScheme}-1-tap.png`) });

		// The keyboard: the visible area shrinks to about half, then the caret's line scrolls into view.
		const size = page.viewportSize()!;
		await page.setViewportSize({ width: size.width, height: Math.round(size.height * 0.55) });
		await link.evaluate((el) => el.scrollIntoView({ block: 'center' }));

		await expect(popover).toBeVisible();
		// 4px under the caret's line box, which can sit a pixel or two off the anchor's own box.
		await expect.poll(async () => near((await geometry(page))?.gap), { message: 'popover should sit just under the link' }).toBe(true);
		const g = (await geometry(page))!;
		expect(g.popTop, 'popover top inside the visible area').toBeGreaterThanOrEqual(g.vTop);
		expect(g.popBottom, 'popover bottom inside the visible area').toBeLessThanOrEqual(g.vBottom);
		await page.screenshot({ path: testInfo.outputPath(`phone-${colorScheme}-2-keyboard.png`) });

		// The second tap picks an option: the address opens the link.
		await expect(popover.locator('a.link-href')).toHaveAttribute('href', 'https://example.com/docs');
	});

	test(`BUG-4986: desktop click on a body link still shows the popover under it (${colorScheme})`, async ({ page, fixture, request }, testInfo) => {
		test.skip(testInfo.project.name !== 'desktop-chromium', 'desktop control');
		await page.emulateMedia({ colorScheme });
		const link = await openItemWithLowLink(page, fixture, request);
		await link.click();
		await expect(page.locator('.link-popover')).toBeVisible();
		await expect.poll(async () => near((await geometry(page))?.gap)).toBe(true);
		await page.screenshot({ path: testInfo.outputPath(`desktop-${colorScheme}.png`) });
	});
}
