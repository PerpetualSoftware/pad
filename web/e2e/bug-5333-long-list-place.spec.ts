import type { APIRequestContext, Page } from '@playwright/test';
import { test, expect, type SuiteFixture } from './fixtures';
import { browserLogin, EDITOR_MOUNT_TIMEOUT } from './lib/collab-helpers';

/**
 * BUG-5333: rows out of view have a placeholder height until they are drawn for
 * the first time. After Back renders the list again, the rows above the view are
 * placeholders, so a pixel offset saved over drawn rows showed other rows, by
 * thousands of pixels in a long list. The place is kept by row.
 */

test.setTimeout(180_000);

const ROWS = 250;
const pane = (page: Page) => page.locator('aside.item-pane');
const rows = (page: Page) => page.locator('.list-column [data-item-key]');

let made: Promise<string> | undefined;

/** One list for the file: every third title wraps, so its row is taller than a placeholder. */
function collection(request: APIRequestContext, fixture: SuiteFixture): Promise<string> {
	return (made ??= (async () => {
		const post = async (path: string, data: unknown) => {
			const res = await request.post(`/api/v1/workspaces/${fixture.workspaceSlug}${path}`, {
				headers: { Authorization: `Bearer ${fixture.apiToken}`, 'Content-Type': 'application/json' },
				data
			});
			expect(res.ok(), await res.text()).toBeTruthy();
			return res.json();
		};
		const stamp = `${Date.now()}${Math.floor(Math.random() * 1000)}`;
		const coll = await post('/collections', { name: `B5333 ${stamp}`, prefix: `BQ${stamp.slice(-5)}` });
		for (let from = 0; from < ROWS; from += 8) {
			await Promise.all(
				Array.from({ length: Math.min(8, ROWS - from) }, (_, n) => {
					const i = from + n;
					const more = i % 3 ? '' : ' with a title that wraps onto more lines'.repeat(5);
					return post(`/collections/${coll.slug}/items`, { title: `Row ${i}${more}`, content: 'A paragraph.\n\n'.repeat(10) });
				})
			);
		}
		return `/${fixture.adminUsername}/${fixture.workspaceSlug}/${coll.slug}`;
	})());
}

async function openList(page: Page, url: string) {
	await browserLogin(page);
	await page.goto(`${url}?view=list`);
	await expect(rows(page).nth(ROWS - 1)).toBeAttached({ timeout: 15_000 });
}

/** Scroll `scroller` to `top`, at once or in steps that draw every row on the way. */
async function scrollTo(page: Page, scroller: string, top: number, how: 'walk' | 'jump') {
	await page.evaluate(
		async ([sel, to, step]) => {
			const el = document.querySelector(sel)!;
			const drawn = () => new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(done)));
			while (el.scrollTop < to - 1) {
				const was = el.scrollTop;
				el.scrollTop = Math.min(to, was + step);
				await drawn();
				if (el.scrollTop <= was) break;
			}
		},
		[scroller, top, how === 'walk' ? 400 : top] as const
	);
	await settle(page);
	expect(await page.locator(scroller).evaluate((el) => el.scrollTop), 'premise: far down the list').toBeGreaterThan(top / 2);
}

/** Longer than any correction the page makes after a Back. */
const settle = (page: Page) => page.waitForTimeout(1000);

/** The key of the first row whose top is below `y`. */
const rowBelow = (page: Page, y: number) =>
	rows(page).evaluateAll((all, from) => (all.find((el) => el.getBoundingClientRect().top > from) as HTMLElement).dataset.itemKey!, y);

const row = (page: Page, key: string) => page.locator(`.list-column [data-item-key="${key}"]`);
const topOf = (page: Page, key: string) => row(page, key).evaluate((el) => el.getBoundingClientRect().top);

async function expectAt(page: Page, key: string, top: number, when: string) {
	await expect(rows(page).nth(ROWS - 1)).toBeAttached({ timeout: 15_000 });
	await page.waitForTimeout(2500); // the restore is over
	expect(Math.abs((await topOf(page, key)) - top), `${when}: how far the row is from its place`).toBeLessThanOrEqual(1);
}

/** The item's own page, through a link as the app has them. */
async function fullPage(page: Page, url: string, key: string) {
	await page.evaluate((href) => {
		const link = document.createElement('a');
		link.href = href;
		document.querySelector('.app-layout')!.append(link);
		link.click();
		link.remove();
	}, `${url}/${key}`);
	await expect(page).toHaveURL(new RegExp(`/${key}$`));
	await expect(page.locator('.item-page .title').first()).toBeVisible({ timeout: EDITOR_MOUNT_TIMEOUT });
}

async function back(page: Page) {
	await page.goBack();
	await expect(pane(page).locator('.title')).toBeVisible({ timeout: EDITOR_MOUNT_TIMEOUT });
}

async function fullPageAndBack(page: Page, url: string, key: string) {
	await fullPage(page, url, key);
	await back(page);
}

const PLACES = 'sveltekit:snapshot';

/**
 * Reload as if the page had been ended without warning. SvelteKit writes the
 * places to sessionStorage as the page unloads, so what was there before is put
 * back ahead of the app's own scripts.
 */
async function endAndReopen(page: Page) {
	await page.addInitScript((places) => {
		const kept = localStorage.getItem('e2e-session');
		if (kept === null) return;
		localStorage.removeItem('e2e-session');
		const written = sessionStorage.getItem(places) !== null;
		sessionStorage.clear();
		for (const [key, value] of Object.entries(JSON.parse(kept))) sessionStorage.setItem(key, value as string);
		Object.assign(window, { undone: { written, left: sessionStorage.getItem(places) } });
	}, PLACES);
	await page.evaluate(() => localStorage.setItem('e2e-session', JSON.stringify({ ...sessionStorage })));
	await page.reload();
	await expect(page.locator('.item-page .title').first()).toBeVisible({ timeout: EDITOR_MOUNT_TIMEOUT });
	expect(await page.evaluate(() => (window as unknown as { undone: unknown }).undone), 'premise: the reload wrote the places, and they are gone').toEqual({
		written: true,
		left: null
	});
}

test.describe('on a phone', () => {
	test.beforeEach(({}, testInfo) => {
		test.skip(testInfo.project.name !== 'mobile-chromium', 'a phone case');
	});

	for (const how of ['walk', 'jump'] as const) {
		test(`Back from the item's full page returns to the same row after a ${how} down the list`, async ({ page, fixture, request }) => {
			const url = await collection(request, fixture);
			await openList(page, url);
			await scrollTo(page, '.main-content', 12_000, how);
			const key = await rowBelow(page, 250);
			const top = await topOf(page, key);

			await row(page, key).tap();
			await expect(pane(page).locator('.title')).toBeVisible({ timeout: EDITOR_MOUNT_TIMEOUT });
			await fullPageAndBack(page, url, key);
			await expectAt(page, key, top, 'behind the item');

			await page.goBack();
			await expect(pane(page)).toHaveCount(0);
			await expectAt(page, key, top, 'after closing it');
		});
	}

	test('Back returns to the same row after the page was ended without warning', async ({ page, fixture, request }) => {
		const url = await collection(request, fixture);
		await openList(page, url);
		await scrollTo(page, '.main-content', 12_000, 'walk');
		const key = await rowBelow(page, 250);
		const top = await topOf(page, key);
		await row(page, key).tap();
		await expect(pane(page).locator('.title')).toBeVisible({ timeout: EDITOR_MOUNT_TIMEOUT });
		await fullPage(page, url, key);
		await endAndReopen(page);
		await back(page);
		await expectAt(page, key, top, 'behind the item');

		await page.goBack();
		await expect(pane(page)).toHaveCount(0);
		await expectAt(page, key, top, 'after closing it');
	});

	test('the list does not follow a row that leaves its place after Back', async ({ page, fixture, request }) => {
		const url = await collection(request, fixture);
		await openList(page, url);
		await scrollTo(page, '.main-content', 3000, 'walk');
		const key = await rowBelow(page, 250);
		await row(page, key).tap();
		await expect(pane(page).locator('.title')).toBeVisible({ timeout: EDITOR_MOUNT_TIMEOUT });
		await fullPageAndBack(page, url, key);
		await expect(rows(page).nth(ROWS - 1)).toBeAttached({ timeout: 15_000 });
		await page.waitForTimeout(2500);
		const near = await rowBelow(page, (await topOf(page, key)) + 1);
		const top = await topOf(page, near);
		// The rows are created in parallel, so this one can be a wrapped row or a short one.
		const height = await page.evaluate((k) => {
			const line = document.querySelector(`.list-column [data-item-key="${k}"]`)!.closest('.list-row')!;
			const { height } = line.getBoundingClientRect();
			line.parentElement!.append(line);
			return height;
		}, key);
		await settle(page);
		// The rows below close the gap, at most by the height of the row that left.
		expect(Math.abs((await topOf(page, near)) - top)).toBeLessThanOrEqual(height + 1);
	});
});

test.describe('beside an open item', () => {
	test.beforeEach(({}, testInfo) => {
		test.skip(testInfo.project.name !== 'desktop-chromium', 'the split pane is a desktop layout');
	});

	for (const [view, scroller, down] of [
		['list', '.main-content', 8000],
		['table', '.table-scroll', 6000]
	] as const) {
		test(`${view} view: Expand to full page, then Back, returns to the same row`, async ({ page, fixture, request }) => {
			await openList(page, await collection(request, fixture));
			if (view === 'table') {
				// ?view= has no table value; the view menu has.
				await page.getByRole('button', { name: 'Change view' }).click();
				await page.getByRole('menuitemradio', { name: /Table/ }).or(page.getByRole('menuitem', { name: /Table/ })).first().click();
				await expect(page.locator('.table-row[data-item-key]').nth(ROWS - 1)).toBeAttached({ timeout: 10_000 });
			}
			await scrollTo(page, scroller, down, 'walk');
			const key = await rowBelow(page, 300);
			await row(page, key).locator('.card-title, .title-link').first().click();
			await expect(pane(page).locator('.title')).toBeVisible({ timeout: EDITOR_MOUNT_TIMEOUT });
			await page.waitForTimeout(1500); // the sidebar slides and the rows reflow
			const top = await topOf(page, key);

			await pane(page).locator('button.pane-header-btn[aria-label="Expand to full page"]').click();
			await expect(page).toHaveURL(new RegExp(`/${key}$`));
			await expect(page.locator('.item-page .title').first()).toBeVisible({ timeout: EDITOR_MOUNT_TIMEOUT });
			await page.goBack();
			await expect(pane(page).locator('.title')).toBeVisible({ timeout: EDITOR_MOUNT_TIMEOUT });
			await expectAt(page, key, top, 'beside the item');
		});
	}
});
