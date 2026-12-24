import { request as playwrightRequest, type APIRequestContext, type Page, type TestInfo } from '@playwright/test';
import { test, expect, suiteFixture } from './fixtures';
import { EDITOR_MOUNT_TIMEOUT } from './lib/collab-helpers';

/**
 * TASK-5323: the phone bottom bar's Recent slot opens the items viewed last, in
 * every workspace. Each test signs in as a member of its own, so its list holds
 * only what the test viewed.
 */

const PASSWORD = 'Playwright-Recent-2026!';
const LONG = ' with a title that takes two or three lines on a phone and one on a desktop';
const EMPTY = 'Items you open will show up here, from every workspace.';

test.setTimeout(90_000);

type Answer = Awaited<ReturnType<APIRequestContext['get']>>;
async function ok(resp: Answer, what: string) {
	expect(resp.ok(), `${what}: ${resp.status()} ${await resp.text()}`).toBe(true);
	return resp.status() === 204 ? null : resp.json();
}

interface Made { id: string; ref: string; slug: string; title: string; ws: string; path: string }
interface Member { username: string; email: string; id: string; api: APIRequestContext; admin: APIRequestContext }

const opened: APIRequestContext[] = [];
async function client(token?: string) {
	const api = await playwrightRequest.newContext({ baseURL: suiteFixture().baseURL, extraHTTPHeaders: token ? { Authorization: `Bearer ${token}` } : {} });
	opened.push(api);
	return api;
}
test.afterEach(async () => {
	await Promise.all(opened.splice(0).map((api) => api.dispose()));
});

const tagged = () => `${Date.now().toString(36)}${Math.random().toString(36).slice(2, 7)}`;

/** A new member, signed in here in place of the fixture's admin. */
async function signIn(page: Page): Promise<Member> {
	const tag = tagged();
	const [email, username] = [`e2e-recent-${tag}@example.com`, `e2erecent${tag}`];
	const admin = await client(suiteFixture().adminSessionToken);
	await ok(await admin.post('/api/v1/auth/register', { data: { email, username, name: `Recent ${tag}`, password: PASSWORD } }), 'register');
	const { token } = await ok(await (await client()).post('/api/v1/auth/login', { data: { email, password: PASSWORD } }), 'login');
	const api = await client(token);
	const { id } = await ok(await api.get('/api/v1/auth/me'), 'me');
	await page.goto('/api/v1/health/live');
	expect(await page.evaluate(async (data) => (await fetch('/api/v1/auth/login', {
		method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(data)
	})).status, { email, password: PASSWORD })).toBe(200);
	return { username, email, id, api, admin };
}

async function workspace(api: APIRequestContext, name: string): Promise<string> {
	return (await ok(await api.post('/api/v1/workspaces', { data: { name: `${name} ${tagged()}`, template: 'startup' } }), 'workspace')).slug;
}

async function item(api: APIRequestContext, owner: string, ws: string, title: string, status = 'open'): Promise<Made> {
	const row = await ok(await api.post(`/api/v1/workspaces/${ws}/collections/tasks/items`, {
		data: { title, fields: JSON.stringify({ status }), content: 'A paragraph.\n\n'.repeat(3) }
	}), 'item');
	const ref = `${row.collection_prefix}-${row.item_number}`;
	return { id: row.id, ref, slug: row.slug, title, ws, path: `/${owner}/${ws}/tasks/${ref}` };
}

/** Views, newest first and a minute apart, as the browser reports them. */
async function view(page: Page, items: Made[]) {
	const status = await page.evaluate(async (views) => {
		const csrf = document.cookie.match(/(?:__Host-)?pad_csrf=([^;]+)/)![1];
		const r = await fetch('/api/v1/me/recent-items', {
			method: 'POST', headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf }, body: JSON.stringify({ views })
		});
		return r.status;
	}, items.map(({ id }, n) => ({ item_id: id, age_ms: (n + 1) * 60_000 })));
	expect(status).toBe(200);
}

/** This browser as on a server that keeps no list: what it viewed is stored here only. */
async function syncOff(page: Page, member: Member, items: Made[], status = 'open') {
	await page.route('**/api/v1/auth/session', async (route) => {
		const response = await route.fetch();
		await route.fulfill({ response, json: { ...(await response.json()), recent_items_sync: false } });
	});
	await page.evaluate(({ key, value }) => localStorage.setItem(key, value), {
		key: `pad-recent-items:${member.id}`,
		value: JSON.stringify({
			writes: {},
			items: items.map(({ id, ref, title, ws }, n) => ({
				ws, owner_username: member.username, ws_name: '', item_id: id, ref, title, status,
				collection_slug: 'tasks', collection_name: 'Tasks', icon: '', viewed_at: Date.now() - (n + 1) * 60_000
			}))
		})
	});
}

const bar = (page: Page) => page.locator('nav.bottom-nav');
const slot = (page: Page, name: string) => bar(page).getByRole('link', { name });
const rows = (page: Page) => page.locator('.console-main li > a');
const refs = (page: Page) => rows(page).locator('.ref').allInnerTexts();
const row = (page: Page, made: Made) => page.locator(`.console-main li > a[href="${made.path}"]`);
const scrollY = (page: Page) => page.evaluate(() => window.scrollY);
/** Longer than a restore holds, so a late move is seen too. */
const settle = (page: Page) => page.waitForTimeout(3000);
const shown = (page: Page) => expect(page.locator('.item-page .title').first()).toBeVisible({ timeout: EDITOR_MOUNT_TIMEOUT });

async function openRecent(page: Page) {
	await slot(page, 'Recent').tap();
	await expect(page).toHaveURL(/\/recent$/);
	await expect(page.getByRole('heading', { level: 1, name: 'Recent' })).toBeVisible();
}
async function openRow(page: Page, made: Made) {
	await row(page, made).tap();
	await expect(page).toHaveURL(new RegExp(`${made.path}$`));
	await shown(page);
}
/** Only when asked for: SHOTS=<directory>. */
async function shot(page: Page, name: string) {
	if (!process.env.SHOTS) return;
	for (const theme of ['light', 'dark'] as const) {
		await page.evaluate((t) => { document.documentElement.dataset.theme = t; }, theme);
		await page.waitForTimeout(300);
		await page.screenshot({ path: `${process.env.SHOTS}/${name}-${theme}.png` });
	}
}

test.beforeEach(({ isMobile }, testInfo: TestInfo) => {
	test.skip(isMobile === testInfo.titlePath.includes('on a desktop'), 'one width each');
});

test('the slot lists items from two workspaces, newest first, with title, number, workspace and status', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	const me = await signIn(page);
	const [one, two] = [await workspace(me.api, 'First'), await workspace(me.api, 'Second')];
	const made = [
		await item(me.api, me.username, two, `Write the summary${LONG}`, 'in-progress'),
		await item(me.api, me.username, one, 'Call the supplier', 'open'),
		await item(me.api, me.username, two, 'Order the parts', 'done')
	];
	await view(page, made);
	await page.goto('/');
	await openRecent(page);
	await expect(rows(page)).toHaveCount(3);
	const seen = await rows(page).evaluateAll((all) => all.map((a) => ({
		href: a.getAttribute('href'), title: a.querySelector('.title')!.textContent, meta: [...a.querySelectorAll('.meta > *')].map((el) => el.textContent!.trim()),
		height: a.getBoundingClientRect().height, wide: a.getBoundingClientRect().width >= a.closest('ul')!.clientWidth
	})));
	expect(seen.map(({ href, title }) => ({ href, title }))).toEqual(made.map(({ path, title }) => ({ href: path, title })));
	for (const [n, status] of ['in-progress', 'open', 'done'].entries()) {
		expect(seen[n].meta).toEqual([made[n].ref, expect.stringMatching(n === 1 ? /^First / : /^Second /), status]);
		expect(seen[n].height).toBeGreaterThanOrEqual(44);
		expect(seen[n].wide).toBe(true);
	}
	await expect(slot(page, 'Recent')).toHaveAttribute('aria-current', 'page');
	expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0);
	await shot(page, 'list-390');
	await openRow(page, made[0]);
	await shot(page, 'item-from-list-390');
});

test('Back from an item returns to the same offset and order, and the next visit starts over', async ({ page }) => {
	const me = await signIn(page);
	const ws = await workspace(me.api, 'Long');
	const made: Made[] = [];
	for (let n = 0; n < 30; n++) made.push(await item(me.api, me.username, ws, `Item ${n}${n % 3 ? '' : LONG}`));
	await view(page, made);
	await page.goto('/');
	await openRecent(page);
	await expect(rows(page)).toHaveCount(30);
	const order = await refs(page);
	await expect.poll(() => page.evaluate(() => { window.scrollTo(0, 700); return window.scrollY; })).toBe(700);
	const at = await rows(page).evaluateAll((all) => all.findIndex((a) => a.getBoundingClientRect().top > 200));
	const top = () => row(page, made[at]).evaluate((el) => el.getBoundingClientRect().top);
	const before = await top();

	await openRow(page, made[at]);
	await expect(bar(page)).toBeVisible();
	await expect(page.getByRole('button', { name: 'Account', exact: true })).toBeVisible();
	await page.goBack();
	await expect(rows(page)).toHaveCount(30);
	await settle(page);
	expect.soft(await refs(page), 'the opened item has not moved').toEqual(order);
	expect.soft(await scrollY(page), 'offset').toBe(700);
	expect(await top(), 'the opened row').toBe(before);

	await openRecent(page);
	await expect.poll(async () => (await refs(page))[0], 'a tap on the slot starts over').toBe(made[at].ref);
	await settle(page);
	expect(await scrollY(page)).toBe(0);
});

for (const sync of [true, false]) {
	test(`a status and a title changed on the item show after Back, with sync ${sync ? 'on' : 'off'}`, async ({ page }) => {
		const me = await signIn(page);
		const ws = await workspace(me.api, 'Edits');
		const made = [await item(me.api, me.username, ws, 'First thing'), await item(me.api, me.username, ws, 'Second thing')];
		if (sync) await view(page, made);
		else await syncOff(page, me, made);
		await page.goto('/');
		await openRecent(page);
		await expect(row(page, made[1]).locator('.chip')).toHaveText('open');
		await openRow(page, made[1]);

		await page.getByRole('combobox', { name: 'Status' }).or(page.getByRole('button', { name: /^Status/ })).first().tap();
		const saved = page.waitForResponse((r) => r.request().method() === 'PATCH' && r.url().includes('/items/'));
		await page.getByRole('option', { name: /done/i }).or(page.getByRole('menuitemradio', { name: /done/i })).or(page.getByRole('menuitem', { name: /done/i })).first().tap();
		// At once: the workspace's own live update has had no time to run.
		await saved;
		await page.goBack();
		await expect(row(page, made[1]).locator('.chip')).toHaveText('done');
		await expect(row(page, made[0]).locator('.chip')).toHaveText('open');

		await openRow(page, made[0]);
		await page.locator('.item-page .title').first().tap();
		const title = page.locator('.item-page textarea').first();
		await title.fill('First thing, renamed');
		// Held back, so Back is pressed while the save is still running.
		await page.route(`**/items/${made[0].id}`, async (route) => {
			if (route.request().method() !== 'PATCH') return route.fallback();
			await new Promise((r) => setTimeout(r, 1500));
			await route.continue();
		});
		await title.press('Enter');
		await page.goBack();
		await expect(row(page, made[0])).toContainText('First thing, renamed');
	});
}

test('the item it is opened from is left out: its own page, by number and by slug, and over a board', async ({ page }) => {
	const me = await signIn(page);
	const ws = await workspace(me.api, 'Open');
	const [a, b, c] = [await item(me.api, me.username, ws, 'Alpha thing'), await item(me.api, me.username, ws, 'Beta thing'), await item(me.api, me.username, ws, 'Gamma thing')];
	await view(page, [a, b, c]);
	for (const at of [b.path, `/${me.username}/${ws}/tasks/${b.slug}`]) {
		await page.goto(at);
		await shown(page);
		await openRecent(page);
		await expect(rows(page)).toHaveCount(2);
		await settle(page);
		expect(await refs(page), at).toEqual([a.ref, c.ref]);
	}
	await page.goto(`/${me.username}/${ws}/tasks?view=board&item=${c.ref}`);
	await expect(page.locator('aside.item-pane .title')).toBeVisible({ timeout: EDITOR_MOUNT_TIMEOUT });
	await openRecent(page);
	await expect(rows(page)).toHaveCount(2);
	await settle(page);
	expect(await refs(page), 'over a board').toEqual([b.ref, a.ref]);
	// Nothing is open now.
	await openRecent(page);
	await expect.poll(() => refs(page)).toEqual([c.ref, b.ref, a.ref]);
});

test('the list says so when nothing has been opened', async ({ page }) => {
	await page.setViewportSize({ width: 390, height: 844 });
	await signIn(page);
	await page.goto('/');
	await openRecent(page);
	await expect(page.getByText(EMPTY)).toBeVisible();
	await expect(rows(page)).toHaveCount(0);
	await shot(page, 'empty-390');
});

/** A workspace of the admin's that `me` is a member of. */
async function shared(me: Member): Promise<{ ws: string; owner: string }> {
	const ws = await workspace(me.admin, 'Shared');
	await ok(await me.admin.post(`/api/v1/workspaces/${ws}/members/invite`, { data: { email: me.email, role: 'editor' } }), 'invite');
	const { invitations } = await ok(await me.api.get('/api/v1/me/invitations'), 'invitations');
	await ok(await me.api.post(`/api/v1/me/invitations/${invitations[0].id}/accept`), 'accept');
	return { ws, owner: suiteFixture().adminUsername };
}
const removed = async (me: Member, ws: string) => {
	const resp = await me.admin.delete(`/api/v1/workspaces/${ws}/members/${me.id}`);
	expect(resp.ok(), await resp.text()).toBe(true);
};

test('a deleted item and one whose access was removed are gone on arrival', async ({ page }) => {
	const me = await signIn(page);
	const own = await workspace(me.api, 'Own');
	const other = await shared(me);
	const [kept, deleted, lost] = [await item(me.api, me.username, own, 'Kept'), await item(me.api, me.username, own, 'Deleted'), await item(me.admin, other.owner, other.ws, 'Lost')];
	await view(page, [deleted, lost, kept]);
	await page.goto('/');
	await openRecent(page);
	await expect(rows(page)).toHaveCount(3);
	await slot(page, 'Home').tap();
	await expect(page).toHaveURL(/\/$/);
	expect((await me.api.delete(`/api/v1/workspaces/${own}/items/${deleted.ref}`)).ok()).toBe(true);
	await removed(me, other.ws);
	// Well inside the 30 seconds a refresh is otherwise held back.
	await openRecent(page);
	await expect.poll(() => refs(page)).toEqual([kept.ref]);
});

for (const [sync, lost] of [[true, 'collection'], [false, 'collection'], [false, 'workspace']] as const) {
	test(`a row whose ${lost} is no longer shared opens the not-found page, and Back shows the list without it, with sync ${sync ? 'on' : 'off'}`, async ({ page }) => {
		const me = await signIn(page);
		const own = await workspace(me.api, 'Own');
		const other = await shared(me);
		const [dead, kept] = [await item(me.admin, other.owner, other.ws, 'Lost'), await item(me.api, me.username, own, 'Kept')];
		if (sync) await view(page, [dead, kept]);
		else {
			await syncOff(page, me, [dead, kept]);
			await page.evaluate(([key, from, to]) => localStorage.setItem(key, localStorage.getItem(key)!.replace(from, to)), [
				`pad-recent-items:${me.id}`, `"owner_username":"${me.username}"`, `"owner_username":"${other.owner}"`
			]);
		}
		await page.goto('/');
		await openRecent(page);
		await expect(rows(page)).toHaveCount(2);
		if (lost === 'workspace') await removed(me, other.ws);
		else await ok(await me.admin.put(`/api/v1/workspaces/${other.ws}/members/${me.id}/collection-access`, { data: { mode: 'specific', collection_ids: [] } }), 'collection access');
		await row(page, dead).tap();
		await expect(page.getByText('Could not load item')).toBeVisible({ timeout: 15_000 });
		await expect(page.getByText(/not found/i).first()).toBeVisible();
		await expect(bar(page)).toBeVisible();
		// A workspace that cannot be loaded at all has no header of its own.
		if (lost === 'collection') await expect(page.getByRole('button', { name: 'Account', exact: true })).toBeVisible();
		await page.goBack();
		await expect(rows(page)).toHaveCount(1);
		expect(await refs(page)).toEqual([kept.ref]);
		expect(await page.evaluate((key) => localStorage.getItem(key), `pad-recent-items:${me.id}`)).not.toContain(dead.id);
	});
}

for (const width of [320, 375, 390, 412]) {
	test(`the agenda is one tap from Home, with room for a finger, at ${width}px`, async ({ page }) => {
		await page.setViewportSize({ width, height: 844 });
		await signIn(page);
		await page.goto('/');
		const link = page.locator('.summary').getByRole('link', { name: 'Open the full agenda →' });
		for (const factor of ['1', '3']) {
			await page.evaluate((f) => document.documentElement.style.setProperty('--system-text-factor', f), factor);
			await expect(link).toBeVisible();
			const box = (await link.boundingBox())!;
			expect(box.height, `height at text factor ${factor}`).toBeGreaterThanOrEqual(44);
			expect(box.x).toBeGreaterThanOrEqual(0);
			expect(box.x + box.width).toBeLessThanOrEqual(width);
			expect(await link.evaluate((el) => el.scrollWidth - el.clientWidth), 'the text fits').toBeLessThanOrEqual(0);
			expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth), 'no sideways scroll').toBeLessThanOrEqual(0);
		}
		await page.evaluate(() => document.documentElement.style.removeProperty('--system-text-factor'));
		if (width === 390) await shot(page, 'home-390');
		await link.tap();
		await expect(page).toHaveURL(/\/agenda$/);
		await expect(slot(page, 'Home')).toHaveAttribute('aria-current', 'page');
	});
}

test.describe('on a desktop', () => {
	test('the address works as a plain list of links', async ({ page }) => {
		await page.setViewportSize({ width: 1280, height: 800 });
		const me = await signIn(page);
		const ws = await workspace(me.api, 'Desk');
		const made = [await item(me.api, me.username, ws, `Alpha${LONG}`), await item(me.api, me.username, ws, 'Beta', 'done')];
		await view(page, made);
		await page.goto('/recent');
		await expect(rows(page)).toHaveCount(2);
		expect(await refs(page)).toEqual(made.map((m) => m.ref));
		await expect(page.locator('a[href="/recent"]')).toHaveCount(0);
		await shot(page, 'list-1280');
		await rows(page).first().click();
		await expect(page).toHaveURL(new RegExp(`${made[0].path}$`));
	});
});
