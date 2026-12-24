import type { Page } from '@playwright/test';
import { test, expect } from './fixtures';

/**
 * TASK-5311: on a phone the header on Home, Needs you and Agenda stays at the top at
 * every scroll position, in a browser as in the phone app.
 *
 * The page has to be well over two screens long and scrolled past the first one: the
 * bar used to hold for the first screenful and then leave with the end of <body>.
 */

const bar = (page: Page) => page.locator('header.you-topbar');
const tab = (page: Page, name: string) => bar(page).getByRole('navigation').getByRole('link', { name });

/** Adds a tall block to the page and returns its scroll range. */
const lengthen = (page: Page) =>
	page.evaluate(() => {
		const block = document.createElement('div');
		block.style.height = '3000px';
		document.querySelector('.console-main')!.append(block);
		return document.documentElement.scrollHeight - window.innerHeight;
	});

test.describe('on a phone', () => {
	test.beforeEach(({}, testInfo) => {
		test.skip(testInfo.project.name !== 'mobile-chromium', 'a phone case');
	});

	for (const [name, path] of [
		['Home', '/'],
		['Needs you', '/needs'],
		['Agenda', '/agenda']
	] as const) {
		test(`the header stays at the top of ${name} however far it scrolls`, async ({ page }) => {
			await page.goto(path);
			await expect(tab(page, name)).toHaveAttribute('aria-current', 'page');
			expect(await page.evaluate(() => 'padApp' in window)).toBe(false);
			const range = await lengthen(page);
			const screen = page.viewportSize()!.height;
			expect(range).toBeGreaterThan(2 * screen);
			// The end is asked for by overshooting: the page's own rows may still be loading.
			for (const y of [200, screen, 2 * screen, 'end', 2 * screen, screen / 2, 0] as const) {
				await page.evaluate((top) => window.scrollTo(0, top), y === 'end' ? 1e6 : y);
				const at = await page.evaluate(() => Math.round(window.scrollY));
				if (y === 'end') expect(at).toBeGreaterThan(2 * screen);
				else expect(at).toBe(Math.round(y));
				expect((await bar(page).boundingBox())?.y, `bar at scroll ${y}`).toBe(0);
			}
			// On top of the page and usable, not only in place.
			await page.evaluate((top) => window.scrollTo(0, top), 2 * screen);
			const other = name === 'Agenda' ? 'Home' : 'Agenda';
			await tab(page, other).click();
			await expect(tab(page, other)).toHaveAttribute('aria-current', 'page');
		});
	}

	test('a place scrolled to lands below the header', async ({ page }) => {
		await page.goto('/agenda');
		await expect(bar(page)).toBeVisible();
		await lengthen(page);
		const gap = await page.evaluate(() => {
			const target = document.createElement('h2');
			target.textContent = 'Target';
			const main = document.querySelector('.console-main')!;
			main.insertBefore(target, main.lastElementChild);
			const after = document.createElement('div');
			after.style.height = '2000px';
			main.append(after);
			target.scrollIntoView({ block: 'start' });
			return target.getBoundingClientRect().top - document.querySelector('.you-topbar')!.getBoundingClientRect().bottom;
		});
		// Scroll positions are whole pixels, so the edge can be a fraction out.
		expect(gap).toBeGreaterThan(-1);
	});

	test('a short page still fills the screen without scrolling', async ({ page }) => {
		await page.goto('/needs');
		await expect(bar(page)).toBeVisible();
		const over = await page.evaluate(() => {
			document.querySelector('.console-main')!.replaceChildren();
			return document.documentElement.scrollHeight - window.innerHeight;
		});
		expect(over).toBe(0);
	});
});
