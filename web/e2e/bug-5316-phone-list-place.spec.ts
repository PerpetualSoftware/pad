import type { APIRequestContext, Page } from '@playwright/test';
import { test, expect, type SuiteFixture } from './fixtures';
import { browserLogin, EDITOR_MOUNT_TIMEOUT } from './lib/collab-helpers';

/**
 * BUG-5316, BUG-5317: on a phone an open item covers the list, so the list keeps
 * its layout, its scroller (`.main-content`) and its place. It used to move into
 * `.list-column` and back. WebKit then left the rows in view blank, and in the
 * Android app, where the space kept for the status bar can change during a Back,
 * each Back moved the list by that much.
 *
 * BUG-5321: the "Connect an AI agent" banner above the list comes when the
 * server has answered. After a reload that is later than the list, so an offset
 * counted from the top of the page was wrong by the banner's height.
 *
 * BUG-5334: over a list that Back had just restored, the short inset change of
 * the Android app moved the list up and not down again.
 */

test.setTimeout(120_000);

const ROWS = 64;
const pane = (page: Page) => page.locator('aside.item-pane');
const card = (page: Page, i: number) => page.locator('.list-column .item-card').nth(i);
const headerBack = (page: Page) => page.locator('header.context-bar').getByRole('button', { name: 'Back', exact: true });

let made: Promise<string> | undefined;

/** One long list for the file: some titles wrap on a phone, and some items are long. */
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
		const coll = await post('/collections', { name: `B5316 ${stamp}`, prefix: `BP${stamp.slice(-5)}` });
		for (let i = 0; i < ROWS; i++) {
			const more = i % 3 ? '' : ' with a title that takes two or three lines on a phone and one on a desktop';
			await post(`/collections/${coll.slug}/items`, { title: `Row ${i}${more}`, content: 'A paragraph.\n\n'.repeat(40) });
		}
		return `/${fixture.adminUsername}/${fixture.workspaceSlug}/${coll.slug}`;
	})());
}

async function openList(page: Page, url: string, top: number) {
	await browserLogin(page);
	await page.goto(`${url}?view=list`);
	await expect(card(page, ROWS - 1)).toBeAttached({ timeout: 15_000 });
	await scrollList(page, top);
}

async function scrollList(page: Page, top: number) {
	await expect
		.poll(() => page.evaluate((y) => {
			const el = document.querySelector('.main-content')!;
			const still = el.scrollTop === y;
			el.scrollTop = y;
			return still;
		}, top))
		.toBe(true);
}

/** The first row that shows whole between the bars, below `y`. */
const rowBelow = (page: Page, y = 200) =>
	page.locator('.list-column .item-card').evaluateAll((all, from) => all.findIndex((el) => el.getBoundingClientRect().top > from), y);

/** Where the list is: its scroller's offset, the column's own, and the row's top. */
const place = (page: Page, i: number) =>
	page.evaluate((n) => ({
		main: document.querySelector('.main-content')!.scrollTop,
		column: document.querySelector('.list-column')!.scrollTop,
		row: document.querySelectorAll('.list-column .item-card')[n].getBoundingClientRect().top
	}), i);

async function openRow(page: Page, i: number) {
	await card(page, i).tap();
	await expect(pane(page).locator('.title')).toBeVisible({ timeout: EDITOR_MOUNT_TIMEOUT });
}

/** The item's own page, through a link as the app has them. */
async function openFullPage(page: Page, url: string, item: string) {
	await page.evaluate((href) => {
		const link = document.createElement('a');
		link.href = href;
		document.querySelector('.app-layout')!.append(link);
		link.click();
		link.remove();
	}, `${url}/${item}`);
	await expect(page).toHaveURL(new RegExp(`/${item}$`));
	await expect(page.locator('.item-page .title').first()).toBeVisible({ timeout: EDITOR_MOUNT_TIMEOUT });
}

/** Longer than any correction the page makes after a Back, so a late move is seen too. */
const settle = (page: Page) => page.waitForTimeout(700);

test.beforeEach(({}, testInfo) => {
	test.skip(testInfo.project.name !== 'mobile-chromium', 'a phone case');
});

for (const [where, top] of [['the top', 0], ['the middle', 1800]] as const) {
	for (const [how, close] of [
		['a browser Back', (page: Page) => page.goBack()],
		['the header Back', (page: Page) => headerBack(page).tap()],
		['Escape', (page: Page) => page.keyboard.press('Escape')]
	] as const) {
		test(`from ${where}, opening a row and closing it with ${how} three times leaves the list exactly where it was`, async ({ page, fixture, request }) => {
			await openList(page, await collection(request, fixture), top);
			const row = await rowBelow(page);
			const before = await place(page, row);
			expect(before.main).toBe(top);
			for (let n = 1; n <= 3; n++) {
				await openRow(page, row);
				await close(page);
				await expect(pane(page)).toHaveCount(0);
				await settle(page);
				expect(await place(page, row), `after close ${n}`).toEqual(before);
			}
		});
	}

	test(`from ${where}, the list keeps its place when the top inset is gone for a moment during Back`, async ({ page, fixture, request }) => {
		const inset = (px: number) => page.evaluate((v) => document.documentElement.style.setProperty('--safe-top', `${v}px`), px);
		await openList(page, await collection(request, fixture), top);
		await inset(52);
		await scrollList(page, top);
		const row = await rowBelow(page);
		const before = await place(page, row);
		for (let n = 1; n <= 3; n++) {
			await openRow(page, row);
			await inset(0);
			await page.goBack();
			await expect(pane(page)).toHaveCount(0);
			await inset(52);
			await settle(page);
			expect(await place(page, row), `after Back ${n}`).toEqual(before);
		}
	});
}

for (const [name, height] of [['a long item, to its end', 0], ['an item too short to scroll', 6000]] as const) {
	test(`with an item open the list stays in its scroller, and scrolling ${name} does not move it`, async ({ page, fixture, request }) => {
		if (height) await page.setViewportSize({ width: 412, height });
		await openList(page, await collection(request, fixture), 500);
		const row = await rowBelow(page);
		const before = await place(page, row);
		await openRow(page, row);
		await settle(page);
		expect(await place(page, row), 'with the item open').toEqual(before);
		expect(await page.locator('.list-column').evaluate((el) => (el as HTMLElement).inert)).toBe(true);

		const reach = () => pane(page).evaluate((el) => Math.round(el.scrollHeight - el.clientHeight - el.scrollTop));
		if (height) expect(await reach(), 'premise: nothing to scroll').toBe(0);
		else expect(await reach(), 'premise: something to scroll').toBeGreaterThan(300);
		const cdp = await page.context().newCDPSession(page);
		/** A finger moving up (toward the end) or down the item. */
		const drag = async (way: 'up' | 'down') => {
			const from = way === 'up' ? 650 : 150;
			const step = way === 'up' ? -40 : 40;
			const touch = (type: 'touchStart' | 'touchMove' | 'touchEnd', touchPoints: { x: number; y: number }[]) =>
				cdp.send('Input.dispatchTouchEvent', { type, touchPoints });
			await touch('touchStart', [{ x: 200, y: from }]);
			for (let n = 1; n <= 12; n++) await touch('touchMove', [{ x: 200, y: from + n * step }]);
			await touch('touchEnd', []);
			await page.waitForTimeout(200);
		};
		await expect(async () => {
			await drag('up');
			expect(await reach()).toBeLessThanOrEqual(1);
		}).toPass({ timeout: 30_000, intervals: [0] });
		await drag('up'); // past the end
		expect(await place(page, row), 'past the end').toEqual(before);
		await expect(async () => {
			await drag('down');
			expect(await pane(page).evaluate((el) => el.scrollTop)).toBe(0);
		}).toPass({ timeout: 30_000, intervals: [0] });
		await drag('down'); // past the top
		expect(await place(page, row), 'past the top').toEqual(before);
	});
}

for (const [name, wide] of [['a desktop', { width: 1280, height: 800 }], ['a phone on its side', { width: 850, height: 390 }]] as const) {
	test(`the opened row stays in view from phone width to ${name} and back`, async ({ page, fixture, request }) => {
		await openList(page, await collection(request, fixture), 1800);
		const phone = page.viewportSize()!;
		const row = await rowBelow(page, 380);
		await openRow(page, row);
		await settle(page);
		const shows = () =>
			card(page, row).evaluate((el) => {
				const r = el.getBoundingClientRect();
				return r.height > 0 && r.top >= 0 && r.bottom <= window.innerHeight;
			});
		const split = () => page.locator('.collection-page').evaluate((el) => el.classList.contains('pane-open'));

		await page.setViewportSize(wide);
		await expect.poll(split).toBe(true);
		await page.waitForTimeout(1500); // the sidebar slides in and the rows reflow
		expect(await shows(), 'beside the item').toBe(true);

		await page.setViewportSize(phone);
		await expect.poll(split).toBe(false);
		await page.waitForTimeout(1500);
		expect(await shows(), 'back at phone width').toBe(true);

		await page.goBack();
		await expect(pane(page)).toHaveCount(0);
		await settle(page);
		expect(await shows(), 'after Back').toBe(true);
	});
}

test("Back from the item's full page, and from another page, restores the place", async ({ page, fixture, request }) => {
	const url = await collection(request, fixture);
	await openList(page, url, 1800);
	const row = await rowBelow(page);
	const before = await place(page, row);
	const near = async () => Math.abs((await place(page, row)).main - before.main);

	// Another page, inside the app.
	await page.locator('nav.bottom-nav').getByRole('link', { name: 'Home' }).tap();
	await expect(page).toHaveURL(/\/$/);
	await page.locator('header.you-topbar').getByRole('link', { name: 'Agenda' }).tap();
	await expect(page).toHaveURL(/agenda/);
	await page.goBack();
	await expect(page).toHaveURL(/\/$/);
	await page.goBack();
	await expect(card(page, ROWS - 1)).toBeAttached({ timeout: 15_000 });
	await expect.poll(near).toBeLessThanOrEqual(2);

	// The item's full page, from the open item.
	await openRow(page, row);
	const item = new URL(page.url()).searchParams.get('item')!;
	await openFullPage(page, url, item);
	await page.goBack();
	await expect(pane(page).locator('.title')).toBeVisible({ timeout: EDITOR_MOUNT_TIMEOUT });
	await expect(card(page, ROWS - 1)).toBeAttached({ timeout: 15_000 });
	await expect.poll(near, { message: 'behind the item' }).toBeLessThanOrEqual(2);
	await settle(page);
	await page.goBack();
	await expect(pane(page)).toHaveCount(0);
	await settle(page);
	expect(await near(), 'after closing it').toBeLessThanOrEqual(2);
});

test("the list keeps its place when the top inset is gone for a moment while an item closes, after Back from the item's full page", async ({ page, fixture, request }) => {
	const inset = (px: number) => page.evaluate((v) => document.documentElement.style.setProperty('--safe-top', `${v}px`), px);
	const url = await collection(request, fixture);
	await openList(page, url, 1200);
	await inset(52);
	await scrollList(page, 1200);
	const row = await rowBelow(page);
	const before = await place(page, row);
	const off = async () => Math.abs((await place(page, row)).row - before.row);

	await openRow(page, row);
	await openFullPage(page, url, new URL(page.url()).searchParams.get('item')!);
	await page.goBack();
	await expect(pane(page).locator('.title')).toBeVisible({ timeout: EDITOR_MOUNT_TIMEOUT });
	await expect(card(page, ROWS - 1)).toBeAttached({ timeout: 15_000 });
	await page.waitForTimeout(2500); // in place, and watched for some seconds more
	expect(await off(), 'behind the item').toBeLessThanOrEqual(1);

	await inset(0);
	await page.waitForTimeout(100);
	await page.goBack();
	await expect(pane(page)).toHaveCount(0);
	await page.waitForTimeout(600);
	await inset(52);
	await settle(page);
	expect(await off(), 'after closing it').toBeLessThanOrEqual(1);
});

test("Back after a reload on the item's full page restores the place, though the banner above the list comes later", async ({ page, fixture, request }) => {
	// Whether an agent has worked here is the server's answer; this one says no, when it is let go.
	let answer = Promise.resolve();
	let letGo = () => {};
	await page.route(/\/workspaces\/[^/]+\/agent-activity(\?|$)/, async (route) => {
		const res = await route.fetch();
		const json = { ...(await res.json()), has_agent_activity: false };
		await answer;
		await route.fulfill({ response: res, json });
	});
	const banner = page.getByRole('button', { name: 'Connect agent' });
	const url = await collection(request, fixture);
	await browserLogin(page);
	await page.goto(`${url}?view=list`);
	await expect(card(page, ROWS - 1)).toBeAttached({ timeout: 15_000 });
	await expect(banner).toBeAttached();
	await scrollList(page, 1800);
	const row = await rowBelow(page);
	const before = await place(page, row);

	await openRow(page, row);
	const item = new URL(page.url()).searchParams.get('item')!;
	await openFullPage(page, url, item);
	answer = new Promise((done) => (letGo = done));
	await page.reload();
	await expect(page.locator('.item-page .title').first()).toBeVisible({ timeout: EDITOR_MOUNT_TIMEOUT });
	await page.goBack();
	await expect(pane(page).locator('.title')).toBeVisible({ timeout: EDITOR_MOUNT_TIMEOUT });
	await expect(card(page, ROWS - 1)).toBeAttached({ timeout: 15_000 });
	const off = async () => {
		const now = await place(page, row);
		return { row: Math.abs(now.row - before.row), main: Math.abs(now.main - before.main) };
	};
	await page.waitForTimeout(2500); // the restore is over
	await expect(banner, 'premise: the banner is late').toHaveCount(0);
	expect.soft((await off()).row, 'the row, before the banner').toBeLessThanOrEqual(1);

	letGo();
	await expect(banner).toBeAttached();
	await settle(page);
	expect.soft((await off()).row, 'the row, behind the item').toBeLessThanOrEqual(1);
	expect.soft((await off()).main, 'the offset, behind the item').toBeLessThanOrEqual(1);
	await page.goBack();
	await expect(pane(page)).toHaveCount(0);
	await settle(page);
	expect.soft((await off()).row, 'the row, after closing it').toBeLessThanOrEqual(1);
	expect((await off()).main, 'the offset, after closing it').toBeLessThanOrEqual(1);
});
