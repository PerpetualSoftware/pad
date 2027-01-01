import { request as playwrightRequest, type APIRequestContext, type Page } from '@playwright/test';
import { test, expect, suiteFixture } from './fixtures';

/**
 * TASK-5304: Home and the collection pages lay out by their OWN width, not the
 * window's. With an item open beside them on a wide window the left column can
 * be narrow, and a viewport media query never notices.
 *
 * Every test keeps one wide window and changes only the pane, so a rule keyed
 * to the viewport fails here. The browser signs in as a fresh member: Home
 * then holds only what this file seeds.
 */

const PASSWORD = 'Playwright-Split-View-2026!';
/** Pane widths (`pad-pane-width`) for a 1920 window: a stacked column, and one near a phone's width. */
const WIDE = 1056;
const WIDEST = 1350;

test.use({ viewport: { width: 1920, height: 1000 }, timezoneId: 'UTC' });

interface Seeded { username: string; email: string; ws: string; coll: string; ref: string; ask: string }

async function ok(resp: Awaited<ReturnType<APIRequestContext['get']>>, what: string) {
	expect(resp.ok(), `${what}: ${resp.status()} ${await resp.text()}`).toBe(true);
	return resp.json();
}

async function seed(): Promise<Seeded> {
	const { baseURL, adminSessionToken } = suiteFixture();
	const tag = `${Date.now().toString(36)}${Math.random().toString(36).slice(2, 6)}`;
	const email = `e2e-split-${tag}@example.com`;
	const username = `e2esplit${tag}`;
	const client = (token?: string) =>
		playwrightRequest.newContext({ baseURL, extraHTTPHeaders: token ? { Authorization: `Bearer ${token}` } : {} });

	const admin = await client(adminSessionToken);
	await ok(await admin.post('/api/v1/auth/register', { data: { email, username, name: `Split ${tag}`, password: PASSWORD } }), 'register');
	await admin.dispose();
	const anon = await client();
	const { token } = await ok(await anon.post('/api/v1/auth/login', { data: { email, password: PASSWORD } }), 'login');
	await anon.dispose();

	const member = await client(token);
	try {
		const me = await ok(await member.get('/api/v1/auth/me'), 'me');
		const { slug: ws } = await ok(await member.post('/api/v1/workspaces', { data: { name: `Split ${tag}`, template: 'startup' } }), 'workspace');
		const collection = (data: object) => member.post(`/api/v1/workspaces/${ws}/collections`, { data });
		const schema = JSON.stringify({
			fields: [
				{ key: 'status', label: 'Status', type: 'select', options: ['backlog', 'open', 'in-progress', 'review', 'blocked', 'done'], terminal_options: ['done'], default: 'open' },
				{ key: 'area', label: 'Area', type: 'text' }
			]
		});
		const { slug: coll } = await ok(await collection({ name: 'Work', icon: '🧩', schema }), 'collection');
		const { slug: asks } = await ok(await collection({ name: 'Asks', awaits_human: true }), 'asks');
		const item = async (into: string, data: object) => {
			const made = await ok(await member.post(`/api/v1/workspaces/${ws}/collections/${into}/items`, { data }), 'item');
			return `${made.collection_prefix}-${made.item_number}`;
		};
		let ref = '';
		for (const status of ['backlog', 'open', 'in-progress', 'review', 'blocked', 'done'])
			ref = await item(coll, { title: `A card in ${status} with a title of ordinary length`, fields: JSON.stringify({ status }) });
		let ask = '';
		for (let i = 0; i < 3; i++) ask = await item(asks, { title: `Owner controls stay hidden after an outage ${i}`, assigned_user_id: me.id });
		// Tomorrow in the last 15 minutes of a day, so the 23:50 schedule is never already past.
		const day = new Date(Date.now() + 15 * 60_000).toISOString().slice(0, 10);
		await ok(await member.post(`/api/v1/workspaces/${ws}/items/${ask}/commitment`, {
			data: {
				dtstart: `${day}T23:50:00`, tz: 'UTC', audience: 'human',
				roles: { target_days: 0, target_secs: 0, deadline_days: 1, deadline_secs: 3600, deadline_behavior: 'stays_owed' }
			}
		}), 'commitment');
		// An agent with one item in progress and two queued fills Home's Agents panel.
		await ok(await member.post(`/api/v1/workspaces/${ws}/agent-roles`, { data: { name: 'Release helper', slug: 'release-helper' } }), 'role');
		const roles = (await ok(await member.get(`/api/v1/workspaces/${ws}/agent-roles`), 'roles')) as Array<{ id: string; slug: string }>;
		const agent_role_id = roles.find((r) => r.slug === 'release-helper')!.id;
		for (const status of ['in-progress', 'open', 'open'])
			await item('tasks', { title: 'Reconnect after an outage without a reload', agent_role_id, fields: JSON.stringify({ status, priority: 'high' }) });
		return { username, email, ws, coll, ref, ask };
	} finally {
		await member.dispose();
	}
}

/** Replace the fixture's admin session with the seeded member's. */
async function signIn(page: Page, email: string) {
	await page.goto('/api/v1/health/live');
	const status = await page.evaluate(async (data) => {
		const r = await fetch('/api/v1/auth/login', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(data) });
		return r.status;
	}, { email, password: PASSWORD });
	expect(status).toBe(200);
}

const setPane = (page: Page, width: number) => page.evaluate((w) => localStorage.setItem('pad-pane-width', String(w)), width);

/** Text under `root` that some ancestor cuts off. An ellipsis is a deliberate cut, so it is left out. */
async function cutOff(page: Page, root: string): Promise<string[]> {
	return page.evaluate((selector) => {
		const out: string[] = [];
		for (const top of document.querySelectorAll<HTMLElement>(selector)) {
			const walk = document.createTreeWalker(top, NodeFilter.SHOW_TEXT);
			for (let node = walk.nextNode(); node; node = walk.nextNode()) {
				if (!node.textContent?.trim()) continue;
				const range = document.createRange();
				range.selectNodeContents(node);
				const text = range.getBoundingClientRect();
				if (text.width < 2 || text.height < 2) continue;
				for (let el = node.parentElement; el && el !== document.body; el = el.parentElement) {
					const style = getComputedStyle(el);
					// Text hidden on purpose, for screen readers only.
					if (style.position === 'absolute' && el.offsetWidth <= 1) break;
					if (style.textOverflow === 'ellipsis') break;
					if (style.overflowX === 'visible') continue;
					const box = el.getBoundingClientRect();
					if (text.right > box.right + 1 || text.left < box.left - 1) {
						out.push(`"${node.textContent.trim()}" is cut by .${el.className}`);
						break;
					}
				}
			}
		}
		return out;
	}, root);
}

const HOME_PARTS = '.home .greeting, .home .strip, .home .overview-columns, .home .agent, .home .workspaces';

async function homeLayout(page: Page) {
	return page.evaluate(() => {
		const box = (s: string) => {
			const r = document.querySelector(s)!.getBoundingClientRect();
			return { x: r.x, y: r.y, width: r.width, bottom: r.bottom };
		};
		return {
			home: box('.home'), needs: box('.needs-panel'), today: box('.today-panel'),
			cards: getComputedStyle(document.querySelector('.workspace-cards')!).gridTemplateColumns.split(' ').length
		};
	});
}

test.beforeEach(({}, testInfo) => {
	test.skip(testInfo.project.name !== 'desktop-chromium', 'the split view is a desktop layout');
	test.setTimeout(90_000);
});

test('Home stacks its panels by its own width while the window stays wide', async ({ page }) => {
	const s = await seed();
	await signIn(page, s.email);
	const pane = page.locator('aside.item-pane');
	const ready = async () => {
		await expect(page.locator('.needs-panel .needs-row').first()).toBeVisible();
		await expect(page.locator('.today-panel .agenda-row').first()).toBeVisible();
		await expect(page.locator('.home [data-agent-toggle]')).toBeVisible();
	};

	await page.goto('/');
	await ready();
	let at = await homeLayout(page);
	expect(at.today.x, 'no pane: Today is beside Needs you').toBeGreaterThan(at.needs.x + at.needs.width);
	expect(Math.abs(at.today.y - at.needs.y)).toBeLessThanOrEqual(1);
	expect(at.cards).toBe(4);

	for (const [width, cards] of [[WIDE, 2], [WIDEST, 1]] as const) {
		await setPane(page, width);
		await page.goto('/');
		await ready();
		await page.locator('.needs-panel .needs-row a.title').first().click();
		await expect(pane).toBeVisible();
		await expect.poll(async () => (await homeLayout(page)).home.width).toBeLessThan(width === WIDE ? 700 : 420);
		at = await homeLayout(page);
		const label = `pane ${width}, column ${Math.round(at.home.width)}`;
		expect(at.today.y, `${label}: Today is below Needs you`).toBeGreaterThanOrEqual(at.needs.bottom);
		for (const panel of [at.needs, at.today])
			expect(Math.abs(panel.width - at.home.width), `${label}: a panel fills the column`).toBeLessThanOrEqual(1);
		expect(at.cards, label).toBe(cards);
		const agent = page.locator('.home [data-agent-toggle]');
		if ((await agent.getAttribute('aria-expanded')) !== 'true') await agent.click();
		await expect(page.locator('.home .agent .queue .row')).toHaveCount(2);
		expect((await agent.locator('.now').boundingBox())!.width, `${label}: the agent's current item has room`).toBeGreaterThanOrEqual(120);
		expect(await cutOff(page, HOME_PARTS), label).toEqual([]);
		// Every day and audience tab is there to be read, not only not cut.
		await expect(page.locator('.home .strip .dow:visible')).toHaveCount(7);
		for (const name of ['Mine', 'Agents', 'All'])
			await expect(page.locator('.today-panel').getByRole('button', { name })).toBeVisible();
	}

	// In the narrowest column the actions sit under the title, and the Defer menu opens whole.
	for (const row of [page.locator('.needs-panel .needs-row').first(), page.locator('.needs-panel .needs-row').last()]) {
		const title = (await row.locator('.title').boundingBox())!;
		const actions = (await row.locator('.actions').boundingBox())!;
		expect(actions.y, 'actions are below the title').toBeGreaterThanOrEqual(title.y + title.height);
		const defer = row.locator('.defer-wrap > button');
		await defer.click();
		const menu = page.getByRole('group', { name: 'Defer until' });
		await expect(menu).toBeVisible();
		// Clipping leaves the box as it is, so ask what is painted just inside each corner.
		const painted = await menu.evaluate((el) => {
			el.scrollIntoView({ block: 'center' });
			const r = el.getBoundingClientRect();
			return [[r.left + 4, r.top + 4], [r.right - 4, r.top + 4], [r.left + 4, r.bottom - 4], [r.right - 4, r.bottom - 4]]
				.map(([x, y]) => el.contains(document.elementFromPoint(x, y)));
		});
		expect(painted, 'the Defer menu is not clipped').toEqual([true, true, true, true]);
		// The button toggles it.
		await defer.click();
		await expect(menu).toHaveCount(0);
	}

	await pane.getByRole('button', { name: /close/i }).first().click();
	await expect(pane).toHaveCount(0);
	at = await homeLayout(page);
	expect(Math.abs(at.today.y - at.needs.y), 'closing the pane puts the panels side by side again').toBeLessThanOrEqual(1);
	expect(at.cards).toBe(4);
});

test('board lanes keep a wider minimum while an item is open beside them', async ({ page }) => {
	const s = await seed();
	await signIn(page, s.email);
	const board = `/${s.username}/${s.ws}/${s.coll}?view=board`;
	const measure = () => page.evaluate(() => {
		const view = document.querySelector<HTMLElement>('.board-view')!;
		return {
			lanes: [...document.querySelectorAll('.kanban-column')].map((l) => l.getBoundingClientRect().width),
			scroll: view.scrollWidth - view.clientWidth
		};
	});

	await page.goto(board);
	await expect(page.locator('.kanban-column').nth(4)).toBeVisible();
	expect((await measure()).scroll, 'no pane at 1920: every lane fits').toBeLessThanOrEqual(0);
	await page.setViewportSize({ width: 1280, height: 1000 });
	const plain = await measure();
	expect(plain.lanes.map(Math.round), 'no pane at 1280: the lanes keep their 220px floor').toEqual(plain.lanes.map(() => 220));
	expect(plain.scroll).toBeGreaterThan(0);

	await page.setViewportSize({ width: 1920, height: 1000 });
	for (const width of [WIDE, WIDEST]) {
		await setPane(page, width);
		await page.goto(`${board}&item=${s.ref}`);
		await expect(page.locator('aside.item-pane')).toBeVisible();
		await expect(page.locator('.kanban-column').nth(4)).toBeAttached();
		const open = await measure();
		expect(Math.min(...open.lanes), `pane ${width}`).toBeGreaterThanOrEqual(280);
		expect(open.scroll, 'the board scrolls sideways').toBeGreaterThan(0);
	}
});

test('the collection toolbar and filters fit a narrow column', async ({ page }) => {
	const s = await seed();
	await signIn(page, s.email);
	const collection = `/${s.username}/${s.ws}/${s.coll}`;
	await setPane(page, WIDEST);
	await page.goto(`${collection}?view=board&item=${s.ref}`);
	await expect(page.locator('aside.item-pane')).toBeVisible();
	const bar = page.locator('.header-actions');
	await expect(bar).toBeVisible();

	const middles = await bar.evaluate((el) =>
		[...el.querySelectorAll<HTMLElement>('button')].filter((b) => b.offsetWidth).map((b) => {
			const r = b.getBoundingClientRect();
			return r.y + r.height / 2;
		}));
	expect(middles.length, 'precondition: view, sort, filter, quick actions, new, more').toBe(6);
	expect(Math.max(...middles) - Math.min(...middles), 'the controls share one row').toBeLessThanOrEqual(1);
	const create = bar.getByRole('button', { name: /^New / });
	await expect(create).toBeVisible();
	await expect(create.locator('.new-btn-label')).toBeHidden();

	// A menu opened from the row stays inside the column that would clip it.
	for (const name of ['Change view', 'Sort items', 'Quick actions', 'Collection menu']) {
		await bar.getByRole('button', { name }).or(bar.locator(`button[title="${name}"]`)).first().click();
		const menu = page.getByRole('menu');
		await expect(menu).toBeVisible();
		const painted = await menu.evaluate((el) => {
			const r = el.getBoundingClientRect();
			return [r.left + 4, r.right - 4].map((x) => el.contains(document.elementFromPoint(x, r.top + 12)));
		});
		expect(painted, `the ${name} menu is not clipped`).toEqual([true, true]);
		await page.keyboard.press('Escape');
		await expect(menu).toHaveCount(0);
	}

	await bar.getByRole('button', { name: 'Toggle filters' }).click();
	await expect(page.locator('.filters-panel')).toBeVisible();
	expect(await cutOff(page, '.page-header')).toEqual([]);

	// With the column wide again the label is back.
	await setPane(page, 500);
	await page.goto(`${collection}?view=board&item=${s.ref}`);
	await expect(page.locator('.new-btn-label')).toBeVisible();
});

test('the table Title header is aligned with the titles under it', async ({ page }) => {
	const s = await seed();
	await signIn(page, s.email);
	await page.goto(`/${s.username}/${s.ws}/${s.coll}?view=table`);
	const title = page.locator('.table-row:not(.table-header) .title-link').first();
	await expect(title).toBeVisible();
	const header = (await page.locator('.table-header .col-title .header-label').boundingBox())!;
	expect(Math.abs(header.x - (await title.boundingBox())!.x)).toBeLessThanOrEqual(1);
});
