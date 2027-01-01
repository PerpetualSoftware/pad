import { request as playwrightRequest, type APIRequestContext, type Page } from '@playwright/test';
import { test, expect, suiteFixture } from './fixtures';
import { EDITOR_MOUNT_TIMEOUT } from './lib/collab-helpers';

/**
 * TASK-5315: on a phone, Back returns to the place that was left. Needs you and
 * Agenda leave the screen when a row opens the item's own page; a board leaves
 * it when the bottom bar opens another page.
 *
 * TASK-5322: so do the smaller choices on them: open contexts, the Outstanding
 * tab and its "Show all", and a lane's "Show all".
 *
 * The browser signs in as a fresh member, so these pages hold only what this
 * file seeds, and the offsets can be compared exactly.
 */

const PASSWORD = 'Playwright-Back-Place-2026!';
const ASKS = 64; // over one page of 50, so its group offers "Show 14 more"
const DONE = 60; // over the 50 a finished lane shows at first
const LONG = ' with a title that takes two or three lines on a phone and one on a desktop';

test.use({ timezoneId: 'UTC' });
test.setTimeout(120_000);

interface Seeded { username: string; email: string; ws: string; board: string }

async function ok(resp: Awaited<ReturnType<APIRequestContext['get']>>, what: string) {
	expect(resp.ok(), `${what}: ${resp.status()} ${await resp.text()}`).toBe(true);
	return resp.json();
}

/** Counted from tomorrow in the last 15 minutes of a day, so a 23:50 schedule is never already past. */
const dayAt = (offset: number) => new Date(Date.now() + 15 * 60_000 + offset * 86_400_000).toISOString().slice(0, 10);

let made: Promise<Seeded> | undefined;
const seeded = () => (made ??= seed());

async function seed(): Promise<Seeded> {
	const { baseURL, adminSessionToken } = suiteFixture();
	const tag = `${Date.now().toString(36)}${Math.random().toString(36).slice(2, 6)}`;
	const email = `e2e-place-${tag}@example.com`;
	const username = `e2eplace${tag}`;
	const client = (token?: string) =>
		playwrightRequest.newContext({ baseURL, extraHTTPHeaders: token ? { Authorization: `Bearer ${token}` } : {} });

	const admin = await client(adminSessionToken);
	await ok(await admin.post('/api/v1/auth/register', { data: { email, username, name: `Place ${tag}`, password: PASSWORD } }), 'register');
	await admin.dispose();
	const anon = await client();
	const { token } = await ok(await anon.post('/api/v1/auth/login', { data: { email, password: PASSWORD } }), 'login');
	await anon.dispose();

	const member = await client(token);
	try {
		const me = await ok(await member.get('/api/v1/auth/me'), 'me');
		const { slug: ws } = await ok(await member.post('/api/v1/workspaces', { data: { name: `Place ${tag}`, template: 'startup' } }), 'workspace');
		const at = `/api/v1/workspaces/${ws}`;
		const collection = async (data: object) => (await ok(await member.post(`${at}/collections`, { data }), 'collection')).slug as string;
		const item = async (into: string, data: object) => {
			const row = await ok(await member.post(`${at}/collections/${into}/items`, { data }), 'item');
			return `${row.collection_prefix}-${row.item_number}`;
		};

		const asks = await collection({ name: 'Asks', awaits_human: true });
		for (let i = 0; i < ASKS; i++) {
			const ref = await item(asks, { title: `Ask ${i}${i % 3 ? '' : LONG}`, assigned_user_id: me.id, content: 'A paragraph.\n\n'.repeat(20) });
			await ok(await member.post(`${at}/items/${ref}/comments`, { data: { body: 'A long comment.\n\n'.repeat(20) } }), 'comment');
		}
		// A second set, put away, for the Hidden view.
		const old = await collection({ name: 'Old asks', awaits_human: true });
		for (let i = 0; i < 20; i++) await item(old, { title: `Old ask ${i}${i % 3 ? '' : LONG}`, assigned_user_id: me.id });
		const { rows } = await ok(await member.get(`/api/v1/me/needs?limit=200`), 'needs');
		for (const row of rows.filter((r: { item: { title: string } }) => r.item.title.startsWith('Old')))
			await ok(await member.put(`${at}/items/${row.item.ref}/needs/snooze`, { data: { kind: 'dismiss', marker: row.marker } }), 'dismiss');

		const plans = await collection({ name: 'Dated' });
		for (let n = 0; n < 28; n++) {
			const ref = await item(plans, { title: `Dated ${n}${n % 3 ? '' : LONG}`, assigned_user_id: me.id });
			// Two a day over this week and the next.
			await ok(await member.post(`${at}/items/${ref}/commitment`, {
				data: {
					dtstart: `${dayAt(n >> 1)}T23:5${n % 2}:00`, tz: 'UTC', audience: 'human',
					roles: { target_days: 0, target_secs: 0 }
				}
			}), 'commitment');
		}

		const statuses = ['backlog', 'open', 'in-progress', 'review', 'blocked', 'done'];
		const board = await collection({
			name: 'Work',
			schema: JSON.stringify({ fields: [{ key: 'status', label: 'Status', type: 'select', options: statuses, terminal_options: ['done'], default: 'open' }] })
		});
		for (const status of statuses)
			for (let i = 0; i < (status === 'in-progress' ? 40 : status === 'done' ? DONE : 2); i++)
				await item(board, { title: `Card ${i} ${status}${i % 3 ? '' : LONG}`, fields: JSON.stringify({ status }), content: 'A paragraph.\n\n'.repeat(20) });
		return { username, email, ws, board };
	} finally {
		await member.dispose();
	}
}

/** Replace the fixture's admin session with the seeded member's. */
async function signIn(page: Page): Promise<Seeded> {
	const s = await seeded();
	await page.goto('/api/v1/health/live');
	const status = await page.evaluate(async (data) => {
		const r = await fetch('/api/v1/auth/login', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(data) });
		return r.status;
	}, { email: s.email, password: PASSWORD });
	expect(status).toBe(200);
	return s;
}

/** Longer than a restore holds, so a late move is seen too. */
const settle = (page: Page) => page.waitForTimeout(3000);

/** Scrolls the document there, however late its height arrives. */
async function scrollPage(page: Page, top: number) {
	await expect
		.poll(() => page.evaluate((y) => {
			const still = Math.abs(window.scrollY - y) < 1;
			window.scrollTo(0, y);
			return still;
		}, top))
		.toBe(true);
}

/** The first link of `selector` that shows whole between the bars. */
const linkInView = (page: Page, selector: string) =>
	page.locator(selector).evaluateAll((all) => {
		const el = all.find((a) => a.getBoundingClientRect().top > 200)!;
		return { href: el.getAttribute('href')!, top: el.getBoundingClientRect().top };
	});

const scrollY = (page: Page) => page.evaluate(() => window.scrollY);

/** The agenda is two taps from inside a workspace: Home, then the tab at the top. */
async function openAgenda(page: Page) {
	await page.locator('nav.bottom-nav').getByRole('link', { name: 'Home' }).tap();
	await expect(page).toHaveURL(/\/$/);
	await page.locator('header.you-topbar').getByRole('link', { name: 'Agenda' }).tap();
	await expect(page).toHaveURL(/\/agenda$/);
}

async function openItem(page: Page, selector: string, href: string) {
	await page.locator(`${selector}[href="${href}"]`).first().tap();
	await expect(page).toHaveURL(new RegExp(`${href}$`));
	await expect(page.locator('.item-page .title').first()).toBeVisible({ timeout: EDITOR_MOUNT_TIMEOUT });
}

const topOf = (page: Page, selector: string, href: string) =>
	page.locator(`${selector}[href="${href}"]`).first().evaluate((el) => el.getBoundingClientRect().top, undefined, { timeout: 5_000 });

test.beforeEach(({ isMobile }, testInfo) => {
	test.skip(isMobile === testInfo.titlePath.includes('on a desktop'), 'one width each');
});

test.describe('Needs you', () => {
	const ROW = '.needs-row a.title';
	const sort = (page: Page, name: string) => page.getByRole('group', { name: 'Sort by' }).getByRole('button', { name });
	const lists = (page: Page) => {
		const asked: string[] = [];
		page.on('request', (r) => {
			const url = new URL(r.url());
			if (url.pathname.endsWith('/me/needs') && url.searchParams.has('view')) asked.push(url.search);
		});
		return asked;
	};

	for (const view of ['active', 'hidden'] as const) {
		test(`Back returns to the same sort, ${view} view and row`, async ({ page }) => {
			await signIn(page);
			await page.goto('/needs');
			if (view === 'hidden') await page.getByRole('button', { name: /^Hidden \(/ }).tap();
			await sort(page, 'Importance').tap();
			await expect(page.locator(ROW).nth(view === 'hidden' ? 19 : 49)).toBeAttached();
			await scrollPage(page, 900);
			const before = await scrollY(page);
			const row = await linkInView(page, ROW);

			await openItem(page, ROW, row.href);
			const asked = lists(page);
			await page.goBack();
			await expect(page.locator(ROW).first()).toBeVisible();
			await settle(page);
			await expect.soft(page.getByRole('heading', { level: 1 })).toContainText(view === 'hidden' ? 'Hidden' : 'Needs you');
			await expect.soft(sort(page, 'Importance')).toHaveAttribute('aria-pressed', 'true');
			expect.soft(await scrollY(page), 'offset').toBe(before);
			expect.soft(asked, 'one request, for what was on screen').toHaveLength(1);
			expect.soft(asked[0]).toContain('sort=importance');
			expect(await topOf(page, ROW, row.href), 'the opened row').toBe(row.top);
		});
	}

	test('Back keeps a group that Show more had opened', async ({ page }) => {
		await signIn(page);
		await page.goto('/needs');
		await page.getByRole('button', { name: /^Show 14 more/ }).tap();
		await expect(page.locator(ROW)).toHaveCount(ASKS);
		await scrollPage(page, await page.evaluate(() => document.documentElement.scrollHeight - window.innerHeight - 150));
		const before = await scrollY(page);
		const row = await linkInView(page, ROW);
		await openItem(page, ROW, row.href);
		await page.goBack();
		await expect(page.locator(ROW).first()).toBeVisible();
		await settle(page);
		expect.soft(await page.locator(ROW).count(), 'rows').toBe(ASKS);
		expect.soft(await scrollY(page), 'offset').toBe(before);
		expect(await topOf(page, ROW, row.href), 'the opened row').toBe(row.top);
	});

	test('Back keeps the contexts that were open, and the previews shown whole', async ({ page }) => {
		const line = (n: number) => page.locator('.needs-row').nth(n);
		const toggle = (n: number) => line(n).getByRole('button', { name: /^(Show|Hide) context/ });
		const more = (n: number) => line(n).locator('.preview button');
		const states = (list: ReturnType<typeof more>) => list.evaluateAll((all) => all.map((b) => b.getAttribute('aria-expanded')));
		await signIn(page);
		await page.goto('/needs');
		await expect(page.locator(ROW).nth(49)).toBeAttached();
		for (const n of [1, 2, 3]) {
			await toggle(n).tap();
			await expect(more(n), 'premise: a body and a comment, both cut').toHaveCount(2);
		}
		await more(1).nth(0).tap();
		await more(2).nth(1).tap();
		await toggle(3).tap(); // closed again
		const context = { 1: ['true', 'false'], 2: ['false', 'true'] };
		await scrollPage(page, 2400);
		const before = await scrollY(page);
		const row = await linkInView(page, ROW);

		await openItem(page, ROW, row.href);
		await page.goBack();
		await expect(page.locator(ROW).first()).toBeVisible();
		await settle(page);
		for (const n of [0, 1, 2, 3]) await expect.soft(toggle(n), `row ${n}`).toHaveAttribute('aria-expanded', String(n in context));
		expect.soft({ 1: await states(more(1)), 2: await states(more(2)) }, 'the previews').toEqual(context);
		expect.soft(await scrollY(page), 'offset').toBe(before);
		expect(await topOf(page, ROW, row.href), 'the opened row').toBe(row.top);
	});

	test('a visit through the header starts at the defaults, at the top', async ({ page }) => {
		await signIn(page);
		await page.goto('/needs');
		await sort(page, 'Importance').tap();
		await expect(page.locator(ROW).nth(49)).toBeAttached();
		await scrollPage(page, 900);
		const row = await linkInView(page, ROW);
		await openItem(page, ROW, row.href);
		await openAgenda(page);
		await page.locator('header.you-topbar').getByRole('link', { name: 'Needs you' }).tap();
		await expect(page.locator(ROW).nth(49)).toBeAttached();
		await settle(page);
		await expect(sort(page, 'Oldest waiting')).toHaveAttribute('aria-pressed', 'true');
		expect(await scrollY(page)).toBe(0);
	});
});

test.describe('Agenda', () => {
	const ROW = '.agenda-row .title a';
	const period = (page: Page) => page.locator('.console-content h2').first();
	const range = async (page: Page, name: string) => {
		await page.getByRole('button', { name: /^Range:/ }).tap();
		await page.getByRole('menuitemradio', { name }).tap();
	};
	const open = async (page: Page) => {
		await signIn(page);
		await page.goto('/agenda');
		await expect(page.locator(ROW).first()).toBeVisible({ timeout: 15_000 });
	};

	test('Back returns to the same week, surface and row', async ({ page }) => {
		await open(page);
		const now = await period(page).innerText();
		await page.getByRole('button', { name: 'Next week' }).tap();
		await expect(period(page)).not.toHaveText(now);
		await expect(page.locator(ROW).nth(12)).toBeAttached({ timeout: 15_000 });
		await scrollPage(page, 500);
		const before = { period: await period(page).innerText(), y: await scrollY(page) };
		const row = await linkInView(page, ROW);
		await openItem(page, ROW, row.href);
		await page.goBack();
		await expect(page.locator(ROW).first()).toBeVisible({ timeout: 15_000 });
		await settle(page);
		expect.soft({ period: await period(page).innerText(), y: await scrollY(page) }).toEqual(before);
		await expect.soft(page.getByRole('tab', { name: 'Schedule' })).toHaveAttribute('aria-selected', 'true');
		expect(await topOf(page, ROW, row.href), 'the opened row').toBe(row.top);
	});

	test('Back returns to the same day in Day range, though the preference changed since', async ({ page }) => {
		await open(page);
		await range(page, 'Day');
		await page.locator('button[data-strip-day]').nth(3).tap();
		await expect(page.locator('button[data-strip-day]').nth(3)).toHaveAttribute('aria-pressed', 'true');
		await expect(page.locator(ROW).first()).toBeVisible({ timeout: 15_000 });
		const strip = () => page.locator('button[data-strip-day]').evaluateAll((all) => all.map((b) => `${b.getAttribute('data-strip-day')} ${b.getAttribute('aria-pressed')}`));
		const before = { period: await period(page).innerText(), strip: await strip() };
		const row = await linkInView(page, ROW);
		await openItem(page, ROW, row.href);
		const key = await page.evaluate(() => {
			const name = Object.keys(localStorage).find((k) => k.startsWith('pad-agenda-mode:'))!;
			localStorage.setItem(name, 'month');
			return name;
		});
		await page.goBack();
		await expect(page.locator(ROW).first()).toBeVisible({ timeout: 15_000 });
		await settle(page);
		expect({ period: await period(page).innerText(), strip: await strip() }).toEqual(before);
		expect(await page.evaluate((k) => localStorage.getItem(k), key), 'Back does not write the preference').toBe('month');
	});

	test('Back returns to the Outstanding surface at the same place', async ({ page }) => {
		const WORK = '.outstanding li a';
		await open(page);
		await page.getByRole('tab', { name: /^Outstanding/ }).first().tap();
		await expect(page.locator(WORK).nth(5)).toBeAttached({ timeout: 15_000 });
		await scrollPage(page, 300);
		const before = await scrollY(page);
		const row = await linkInView(page, WORK);
		await openItem(page, WORK, row.href);
		await page.goBack();
		await expect(page.locator(WORK).first()).toBeVisible({ timeout: 15_000 });
		await settle(page);
		await expect.soft(page.getByRole('tab', { name: /^Outstanding/ }).first()).toHaveAttribute('aria-selected', 'true');
		expect.soft(await scrollY(page), 'offset').toBe(before);
		expect(await topOf(page, WORK, row.href), 'the opened row').toBe(row.top);
	});

	for (const [what, choose] of [
		['No date tab', (page: Page) => page.locator('.outstanding').getByRole('tab', { name: /^No date/ }).tap()],
		['whole By priority list', (page: Page) => page.locator('.outstanding').getByRole('button', { name: 'Show all' }).tap()]
	] as const)
	test(`Back returns to the ${what}`, async ({ page }) => {
		const WORK = '.outstanding li a';
		const shows = () => page.evaluate((work) => ({
			tab: document.querySelector('.outstanding [role="tab"][aria-selected="true"]')!.textContent!.trim(),
			rows: document.querySelectorAll(work).length
		}), WORK);
		await open(page);
		await page.getByRole('tab', { name: /^Outstanding/ }).first().tap();
		await expect(page.locator(WORK).nth(5)).toBeAttached({ timeout: 15_000 });
		await choose(page);
		await expect(page.locator(WORK).nth(20)).toBeAttached();
		await scrollPage(page, 900);
		const before = { ...(await shows()), y: await scrollY(page) };
		const row = await linkInView(page, WORK);
		await openItem(page, WORK, row.href);
		await page.goBack();
		await expect(page.locator(WORK).first()).toBeVisible({ timeout: 15_000 });
		await settle(page);
		expect.soft({ ...(await shows()), y: await scrollY(page) }).toEqual(before);
		expect(await topOf(page, WORK, row.href), 'the opened row').toBe(row.top);
	});

	test('a visit through Home starts at this week, at the top', async ({ page }) => {
		await open(page);
		const now = await period(page).innerText();
		await page.getByRole('button', { name: 'Next week' }).tap();
		await expect(period(page)).not.toHaveText(now);
		await expect(page.locator(ROW).nth(12)).toBeAttached({ timeout: 15_000 });
		await scrollPage(page, 500);
		const row = await linkInView(page, ROW);
		await openItem(page, ROW, row.href);
		await openAgenda(page);
		await expect(page.locator(ROW).first()).toBeVisible({ timeout: 15_000 });
		await settle(page);
		await expect(period(page)).toHaveText(now);
		expect(await scrollY(page)).toBe(0);
	});
});

test.describe('a board', () => {
	const LANE = 2; // in-progress, the long one
	const pane = (page: Page) => page.locator('aside.item-pane');
	/** The board's offsets and where the lane's cards are. */
	const place = (page: Page, at = LANE) =>
		page.evaluate((n) => {
			const lane = document.querySelectorAll('.column-cards')[n];
			const box = lane.getBoundingClientRect();
			return {
				left: document.querySelector('.board-view')!.scrollLeft,
				top: lane.scrollTop,
				cards: [...lane.querySelectorAll('.card-wrapper')]
					.map((c) => ({ title: c.querySelector('a')?.textContent?.trim(), top: c.getBoundingClientRect().top, bottom: c.getBoundingClientRect().bottom }))
					.filter((c) => c.bottom > box.top && c.top < box.bottom)
					.map((c) => `${c.title} ${c.top.toFixed(1)}`)
			};
		}, at);

	async function openBoard(page: Page, left?: number) {
		const s = await signIn(page);
		await page.goto(`/${s.username}/${s.ws}/${s.board}?view=board`);
		await expect(page.locator('.column-cards').nth(LANE).locator('.card-wrapper')).toHaveCount(40, { timeout: 15_000 });
		if (left === undefined) await page.locator('.kanban-column').nth(LANE).evaluate((el) => el.scrollIntoView({ inline: 'center' }));
		else await page.locator('.board-view').evaluate((el, x) => el.scrollTo(x, 0), left);
		// A step at a time, as a finger does, so the cards on the way take their real height.
		for (let n = 0; n < 12; n++) {
			await page.locator('.column-cards').nth(LANE).evaluate((el) => el.scrollBy(0, 100));
			await page.waitForTimeout(50);
		}
		await page.waitForTimeout(500);
	}
	const openCard = async (page: Page) => {
		const lane = page.locator('.column-cards').nth(LANE);
		// By position: a locator's tap would first scroll a cut-off card into view.
		const at = await lane.locator('.item-card').evaluateAll((all) => {
			const box = all.map((el) => el.getBoundingClientRect()).find((r) => r.top > 300)!;
			return { x: Math.max(box.left, 0) + 60, y: box.top + 20 };
		});
		await page.touchscreen.tap(at.x, at.y);
		await expect(pane(page).locator('.title')).toBeVisible({ timeout: EDITOR_MOUNT_TIMEOUT });
	};

	for (const [where, left] of [['with a lane in the middle', undefined], ['between two lanes', 470]] as const)
	test(`${where}, keeps its place when Agenda is opened from an open item, and Back returns through Home and the item`, async ({ page }) => {
		await openBoard(page, left);
		const before = await place(page);
		expect(before.top).toBeGreaterThan(1000);
		if (left) expect(before.left, 'premise: the snap left it there').toBe(left);
		else expect(before.left).toBeGreaterThan(300);
		await openCard(page);
		expect(await place(page), 'under the item').toEqual(before);

		await openAgenda(page);
		await page.goBack();
		await expect(page).toHaveURL(/\/$/);
		await page.goBack();
		await expect(pane(page).locator('.title')).toBeVisible({ timeout: EDITOR_MOUNT_TIMEOUT });
		await expect(page.locator('.column-cards').nth(LANE).locator('.card-wrapper')).toHaveCount(40);
		await settle(page);
		expect.soft(await place(page), 'under the item, after Back to it').toEqual(before);

		await page.goBack();
		await expect(pane(page)).toHaveCount(0);
		await settle(page);
		expect(await place(page), 'after Back from the item').toEqual(before);
	});

	test('Back keeps a lane that Show all had opened, past its first 50 cards', async ({ page }) => {
		const FULL = 5; // done, the last one
		const s = await signIn(page);
		await page.goto(`/${s.username}/${s.ws}/${s.board}?view=board`);
		const lane = page.locator('.kanban-column').nth(FULL);
		await expect(lane.locator('.card-wrapper')).toHaveCount(50, { timeout: 15_000 });
		await lane.evaluate((el) => el.scrollIntoView({ inline: 'center' }));
		await lane.getByRole('button', { name: `Show all ${DONE}` }).tap();
		await expect(lane.locator('.card-wrapper')).toHaveCount(DONE);
		const past = () => lane.locator('.column-cards').evaluate((el) => {
			el.scrollBy(0, 200);
			return el.querySelectorAll('.card-wrapper')[50].getBoundingClientRect().top < el.getBoundingClientRect().top;
		});
		await expect.poll(past, { intervals: [50], timeout: 15_000 }).toBe(true);
		await page.waitForTimeout(500);
		const before = await place(page, FULL);

		await openAgenda(page);
		await page.goBack();
		await expect(page).toHaveURL(/\/$/);
		await page.goBack();
		await expect(lane.locator('.card-wrapper').first()).toBeAttached({ timeout: 15_000 });
		await settle(page);
		expect.soft(await lane.locator('.card-wrapper').count(), 'cards').toBe(DONE);
		expect(await place(page, FULL)).toEqual(before);
	});

	test('is not moved by a Back or Forward that stays on it', async ({ page }) => {
		await openBoard(page);
		await openCard(page);
		await page.goBack();
		await expect(pane(page)).toHaveCount(0);
		await page.locator('.column-cards').nth(LANE).evaluate((el) => el.scrollTo(0, 400));
		await page.waitForTimeout(500);
		const moved = await place(page);
		expect(moved.top).toBe(400);
		await page.goForward();
		await expect(pane(page).locator('.title')).toBeVisible({ timeout: EDITOR_MOUNT_TIMEOUT });
		await settle(page);
		expect(await place(page), 'after Forward').toEqual(moved);
		await page.goBack();
		await expect(pane(page)).toHaveCount(0);
		await settle(page);
		expect(await place(page), 'after Back').toEqual(moved);
	});

	test('a visit through a link starts at the top', async ({ page }) => {
		await openBoard(page);
		const board = new URL(page.url()).pathname;
		await openAgenda(page);
		await page.evaluate((href) => {
			const link = document.createElement('a');
			link.href = href;
			document.querySelector('.console-main')!.append(link);
			link.click();
		}, `${board}?view=board`);
		await expect(page.locator('.column-cards').nth(LANE).locator('.card-wrapper')).toHaveCount(40, { timeout: 15_000 });
		await settle(page);
		const at = await place(page);
		expect({ left: at.left, top: at.top }).toEqual({ left: 0, top: 0 });
	});
});

test.describe('on a desktop', () => {
	const ROW = '.needs-row a.title';
	const top = (page: Page) => page.evaluate(() => document.querySelector('.main-content')!.scrollTop);

	test('the side pane resets, moves and reloads nothing, and Back from another page restores the place', async ({ page }) => {
		const s = await signIn(page);
		await page.goto('/needs');
		const sort = (name: string) => page.getByRole('group', { name: 'Sort by' }).getByRole('button', { name });
		await sort('Importance').click();
		await expect(page.locator(ROW).nth(49)).toBeAttached();
		await page.locator(ROW).first().click();
		const pane = page.locator('aside.item-pane');
		await expect(pane.locator('.title')).toBeVisible({ timeout: EDITOR_MOUNT_TIMEOUT });
		await sort('Simplicity').click();
		await expect(page.locator(ROW).nth(49)).toBeAttached();
		const asked: string[] = [];
		page.on('request', (r) => {
			if (r.url().includes('/me/needs?') && r.url().includes('view=')) asked.push(r.url());
		});
		await page.goBack();
		await expect(pane).toHaveCount(0);
		await settle(page);
		await expect(sort('Simplicity')).toHaveAttribute('aria-pressed', 'true');
		expect(asked).toEqual([]);

		await page.locator('.main-content').evaluate((el) => el.scrollTo(0, 700));
		await page.evaluate((href) => {
			const link = document.createElement('a');
			link.href = href;
			document.querySelector('.main-content')!.append(link);
			link.click();
			link.remove();
		}, `/${s.username}/${s.ws}`);
		await expect(page).toHaveURL(new RegExp(`/${s.ws}`));
		await page.goBack();
		await expect(page.locator(ROW).nth(49)).toBeAttached();
		await settle(page);
		await expect(sort('Simplicity')).toHaveAttribute('aria-pressed', 'true');
		expect(await top(page)).toBe(700);
		expect(asked).toHaveLength(1);
	});
});
