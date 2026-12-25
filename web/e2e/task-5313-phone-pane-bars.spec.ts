import type { APIRequestContext, Locator, Page } from '@playwright/test';
import { test, expect, type SuiteFixture } from './fixtures';
import { browserLogin, EDITOR_MOUNT_TIMEOUT } from './lib/collab-helpers';

/**
 * TASK-5313: on a phone an open item sits between the header and the bottom bar,
 * both bars keep working, and the list behind it keeps its place.
 */

test.setTimeout(60_000);

type Made = { id: string; slug: string; ref: string };
type Seeded = { coll: string; name: string; item: Made; child: Made; title: string };

const workspace = (fixture: SuiteFixture) => `/${fixture.adminUsername}/${fixture.workspaceSlug}`;
const pane = (page: Page) => page.locator('aside.item-pane');
const frame = (page: Page) => page.locator('.item-pane-frame');
const positionOf = (target: Locator) => target.evaluate((el) => getComputedStyle(el).position);
const header = (page: Page) => page.locator('header.context-bar');
const nav = (page: Page) => page.locator('nav.bottom-nav');
const headerBack = (page: Page) => header(page).getByRole('button', { name: 'Back', exact: true });
const itemParam = (page: Page) => new URL(page.url()).searchParams.get('item');

async function post<T>(request: APIRequestContext, fixture: SuiteFixture, path: string, data: unknown): Promise<T> {
	const res = await request.post(`/api/v1/workspaces/${fixture.workspaceSlug}${path}`, {
		headers: { Authorization: `Bearer ${fixture.apiToken}`, 'Content-Type': 'application/json' },
		data
	});
	expect(res.ok(), await res.text()).toBeTruthy();
	return (await res.json()) as T;
}

/** A collection of its own, with an item that has a child, and `extra` more open items. */
async function seed(request: APIRequestContext, fixture: SuiteFixture, extra = 0): Promise<Seeded> {
	const stamp = `${Date.now()}${Math.floor(Math.random() * 1000)}`;
	const name = `T5313 ${stamp}`;
	const coll = await post<{ slug: string }>(request, fixture, '/collections', {
		name,
		prefix: `TP${stamp.slice(-5)}`,
		schema: JSON.stringify({
			fields: [
				{ key: 'status', label: 'Status', type: 'select', options: ['open', 'doing', 'done'], default: 'open', terminal_options: ['done'] },
				{ key: 'due', label: 'Due', type: 'date' }
			]
		})
	});
	const make = (title: string, fields: Record<string, unknown> = {}) =>
		post<Made>(request, fixture, `/collections/${coll.slug}/items`, {
			title,
			fields: JSON.stringify({ status: 'open', ...fields }),
			content: ''
		});
	for (let i = 0; i < extra; i++) await make(`Filler ${i} ${stamp}`);
	const title = `Parent ${stamp}`;
	const now = new Date();
	const due = `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}-15`;
	const item = await make(title, { due });
	const child = await make(`Child ${stamp}`, { parent: item.id, status: 'doing' });
	return { coll: coll.slug, name, item, child, title };
}

/** The point is on the screen, and a tap there lands on `target`. */
async function expectTakesTap(target: Locator, what: string) {
	await expect(target, `${what} is shown`).toBeVisible();
	await expect
		.poll(
			() =>
				target.evaluate((el) => {
					const b = el.getBoundingClientRect();
					const x = b.left + b.width / 2;
					const y = b.top + b.height / 2;
					if (x < 0 || y < 0 || x > window.innerWidth || y > window.innerHeight) return `off screen at ${x},${y}`;
					const hit = document.elementFromPoint(x, y);
					return hit && el.contains(hit) ? 'lands' : `covered by ${hit?.tagName}.${hit?.className}`;
				}),
			{ message: `a tap on ${what}` }
		)
		.toBe('lands');
}

async function tap(target: Locator, what: string) {
	await target.scrollIntoViewIfNeeded();
	await expectTakesTap(target, what);
	await target.tap();
}

/** The pane fills exactly the space between the bars, and every button in them takes a tap. */
async function expectBetweenBars(page: Page, top: Locator = header(page)) {
	await expect(pane(page)).toBeVisible();
	await expect(nav(page)).toBeVisible();
	await expect
		.poll(async () => {
			const [t, p, b] = await Promise.all([top, pane(page), nav(page)].map((l) => l.boundingBox()));
			const width = page.viewportSize()!.width;
			return [p!.y - (t!.y + t!.height), b!.y - (p!.y + p!.height), p!.x, p!.width - width].map(Math.round);
		}, { message: 'gap to the header, gap to the bottom bar, left edge, spare width' })
		.toEqual([0, 0, 0, 0]);
	for (const bar of [top, nav(page)]) {
		const buttons = bar.locator('a, button');
		const count = await buttons.count();
		expect(count).toBeGreaterThan(1);
		for (let i = 0; i < count; i++) await expectTakesTap(buttons.nth(i), `bar button ${i}`);
	}
}

const VIEWS = {
	board: { query: '?view=board', row: (page: Page, title: string) => page.locator('.board-view .item-card', { hasText: title }).first() },
	list: { query: '?view=list', row: (page: Page, title: string) => page.locator('.item-card', { hasText: title }).first() },
	table: { query: '?view=table', row: (page: Page, title: string) => page.locator('.table-row', { hasText: title }).first() },
	calendar: { query: '?view=calendar', row: (page: Page, title: string) => page.locator('.calendar a.line', { hasText: title }).first() }
} as const;

async function openCollection(page: Page, fixture: SuiteFixture, s: Seeded, query: string) {
	await page.addInitScript(
		([key, value]) => localStorage.setItem(key, value),
		[`pad-calendar:${fixture.workspaceSlug}:${s.coll}`, JSON.stringify({ date_field: 'due' })]
	);
	await browserLogin(page);
	await page.goto(`${workspace(fixture)}/${s.coll}${query}`);
}

/** Open the seeded parent from the collection page by tapping its card. */
async function openItem(page: Page, fixture: SuiteFixture, s: Seeded, view: keyof typeof VIEWS = 'board', more = '') {
	await openCollection(page, fixture, s, VIEWS[view].query + more);
	await tap(VIEWS[view].row(page, s.title), `the item in the ${view}`);
	await expect(pane(page).locator('.title')).toHaveText(s.title, { timeout: EDITOR_MOUNT_TIMEOUT });
}

/** Tap the child in `item`'s Relationships tab. */
async function tapChild(item: Locator) {
	await tap(item.getByRole('tab', { name: 'Relationships' }), 'Relationships');
	await tap(item.locator('a.child-row').first(), 'the child row');
}

/** Drill from the open parent into its child. */
async function drill(page: Page, s: Seeded) {
	await tapChild(pane(page));
	await expect.poll(() => itemParam(page)).toContain(s.child.ref);
	await expect(header(page).locator('.cb-title')).toHaveText(s.child.ref);
}

test.describe('on a phone', () => {
	test.beforeEach(({}, testInfo) => {
		test.skip(testInfo.project.name !== 'mobile-chromium', 'a phone case');
	});

	for (const view of ['board', 'list', 'table', 'calendar'] as const) {
		test(`opened from the ${view}, the item sits between two working bars`, async ({ page, fixture, request }) => {
			const s = await seed(request, fixture);
			await openItem(page, fixture, s, view);
			await expectBetweenBars(page);
			await tap(headerBack(page), 'Back');
			await expect(pane(page)).toHaveCount(0);
			await expect(VIEWS[view].row(page, s.title)).toBeVisible();
		});
	}

	test('a child opened from an item page sits between the bars, and Back returns to the parent', async ({ page, fixture, request }) => {
		const s = await seed(request, fixture);
		await browserLogin(page);
		await page.goto(`${workspace(fixture)}/${s.coll}/${s.item.slug}`);
		await expect(page.locator('.title')).toHaveText(s.title, { timeout: EDITOR_MOUNT_TIMEOUT });
		await tapChild(page.locator('.item-page-host > .item-page'));
		await expect(header(page).locator('.cb-title')).toHaveText(s.child.ref);
		await expectBetweenBars(page);
		await tap(headerBack(page), 'Back');
		await expect(pane(page)).toHaveCount(0);
		await expect(header(page).locator('.cb-title')).toHaveText(s.item.ref);
		await expect(page.locator('.title')).toHaveText(s.title);
		// The parent crumb goes to the page behind the child, so it closes the child.
		await tapChild(page.locator('.item-page-host > .item-page'));
		await expect(header(page).locator('.cb-title')).toHaveText(s.child.ref);
		await tap(pane(page).locator('.breadcrumb').getByRole('link', { name: s.item.ref }), 'the parent crumb');
		await expect(pane(page)).toHaveCount(0);
		await expect(header(page).locator('.cb-title')).toHaveText(s.item.ref);
	});

	test('the header names the item; Back undoes one step at a time, then closes', async ({ page, fixture, request }) => {
		const s = await seed(request, fixture);
		await openItem(page, fixture, s);
		const title = header(page).locator('.cb-title');
		await expect(title).toHaveText(s.item.ref);
		await drill(page, s);
		await tap(headerBack(page), 'Back');
		await expect(title).toHaveText(s.item.ref);
		await expect(pane(page)).toBeVisible();
		await tap(headerBack(page), 'Back');
		await expect(pane(page)).toHaveCount(0);
		await expect(title).toHaveText(s.name);
	});

	test('the item keeps its own row, with no second Back or Close', async ({ page, fixture, request }) => {
		const s = await seed(request, fixture);
		await openItem(page, fixture, s);
		const row = pane(page).locator('.sticky-header .breadcrumb');
		await expect(row.locator('.current')).toHaveText(s.item.ref);
		await expect(row.getByRole('button', { name: 'Copy item ID' })).toBeVisible();
		await expect(pane(page).locator('.pane-header')).toHaveCount(0);
		await expect(pane(page).locator('.pane-back-btn')).toHaveCount(0);
		await expect(pane(page).getByRole('button', { name: 'Close pane' })).toHaveCount(0);
		await expect(pane(page).getByRole('group', { name: 'Item history' })).toHaveCount(0);
		await expect(pane(page).locator('.title-row .item-ref')).toBeHidden();

		// The parent crumb goes one step further in; the collection behind it closes the item.
		await drill(page, s);
		await tap(row.getByRole('link', { name: s.item.ref }), 'the parent crumb');
		await expect(row.locator('.current')).toHaveText(s.item.ref);
		await expect(pane(page)).toBeVisible();
		await tap(row.getByRole('link', { name: s.name }), 'the collection crumb');
		await expect(pane(page)).toHaveCount(0);
		await expect(page).toHaveURL(/view=board/);
	});

	test('a link straight to an open item closes to the filtered board, and Back then stays in Pad', async ({ page, fixture, request }) => {
		const s = await seed(request, fixture);
		await openCollection(page, fixture, s, `?view=board&status=open&item=${s.item.ref}`);
		await expect(pane(page).locator('.title')).toHaveText(s.title, { timeout: EDITOR_MOUNT_TIMEOUT });
		await tap(headerBack(page), 'Back');
		await expect(pane(page)).toHaveCount(0);
		const url = new URL(page.url());
		expect(url.pathname).toBe(`${workspace(fixture)}/${s.coll}`);
		expect(url.searchParams.get('status')).toBe('open');
		await tap(headerBack(page), 'Back');
		await expect(page).toHaveURL(new RegExp(`${workspace(fixture)}$`));
	});

	test('the workspace switcher, the bar sheets and Account open above the item', async ({ page, fixture, request }) => {
		const s = await seed(request, fixture);
		await openItem(page, fixture, s);
		const surfaces: [string, Locator, Locator][] = [
			['the workspace switcher', header(page).locator('.cb-ws button.current'), page.locator('.bs-sheet')],
			['Workspace', nav(page).getByRole('button', { name: /Workspace/ }), page.locator('.ds-panel[aria-label="Workspace"]')],
			['+', nav(page).getByRole('button', { name: 'Quick capture' }), page.locator('.ds-panel')],
			['Account', header(page).locator('[data-account-button]'), page.locator('.ds-panel')]
		];
		for (const [name, trigger, sheet] of surfaces) {
			await tap(trigger, name);
			await expect(sheet, name).toBeVisible();
			// Its first control, not only its box, is what a tap reaches.
			await expect
				.poll(() => sheet.evaluate((el) => {
					const b = el.getBoundingClientRect();
					return [0.1, 0.5, 0.9].every((f) => el.contains(document.elementFromPoint(b.left + b.width / 2, b.top + b.height * f)));
				}), { message: `${name} is on top` })
				.toBe(true);
			await page.keyboard.press('Escape');
			await expect(sheet, name).toHaveCount(0);
			await expect(pane(page)).toBeVisible();
		}
	});

	test('choosing the collection that is already behind the item closes the item and keeps the filters', async ({ page, fixture, request }) => {
		const s = await seed(request, fixture);
		await openItem(page, fixture, s, 'board', '&status=open');
		await tap(nav(page).getByRole('button', { name: /Workspace/ }), 'Workspace');
		const sheet = page.locator('.ds-panel[aria-label="Workspace"]');
		await tap(sheet.locator('button.coll', { hasText: s.name }), 'the current collection');
		await expect(sheet).toHaveCount(0);
		await expect(pane(page)).toHaveCount(0);
		const url = new URL(page.url());
		expect(url.searchParams.get('status')).toBe('open');
		expect(url.searchParams.get('view')).toBe('board');
	});

	test('Tab reaches both bars and never the list', async ({ page, fixture, request }) => {
		const s = await seed(request, fixture);
		await openItem(page, fixture, s);
		await pane(page).focus();
		const seen = new Set<string>();
		for (let i = 0; i < 90 && !(seen.has('header') && seen.has('nav') && seen.has('pane')); i++) {
			await page.keyboard.press(i < 6 ? 'Shift+Tab' : 'Tab');
			seen.add(
				await page.evaluate(() => {
					const at = document.activeElement;
					if (at?.closest('.list-column')) return 'list';
					if (at?.closest('.item-pane')) return 'pane';
					if (at?.closest('header.context-bar')) return 'header';
					return at?.closest('nav.bottom-nav') ? 'nav' : 'other';
				})
			);
		}
		expect([...seen]).toEqual(expect.arrayContaining(['header', 'nav', 'pane']));
		expect([...seen]).not.toContain('list');
		await expect(pane(page)).not.toHaveAttribute('aria-modal');
	});

	for (const [name, path] of [['Home', '/'], ['Needs you', '/needs'], ['Agenda', '/agenda']] as const) {
		test(`a link to an open item on ${name} shows it between the bars, with its own Close`, async ({ page, fixture, request }) => {
			const s = await seed(request, fixture);
			await browserLogin(page);
			const within = encodeURIComponent([fixture.adminUsername, fixture.workspaceSlug, s.coll].join('/'));
			await page.goto(`${path}?item=${s.item.ref}&item_in=${within}`);
			await expect(pane(page).locator('.title')).toHaveText(s.title, { timeout: EDITOR_MOUNT_TIMEOUT });
			await expectBetweenBars(page, page.locator('header.you-topbar'));
			await tap(pane(page).getByRole('button', { name: 'Close pane' }), 'Close');
			await expect(pane(page)).toHaveCount(0);
		});
	}

	test('Back leaves the board where it was, column, sideways scroll and filter', async ({ page, fixture, request }) => {
		const s = await seed(request, fixture, 25);
		await openCollection(page, fixture, s, '?view=board&status=open');
		const card = page.locator('.board-view .item-card', { hasText: 'Filler 3 ' }).first();
		await card.scrollIntoViewIfNeeded();
		const where = () =>
			page.evaluate(() => ({
				across: Math.round(document.querySelector('.board-view')!.scrollLeft),
				down: [...document.querySelectorAll('.column-cards')].map((c) => Math.round(c.scrollTop))
			}));
		await page.evaluate(() => (document.querySelector('.board-view')!.scrollLeft = 12));
		await expect.poll(async () => Math.max(...(await where()).down)).toBeGreaterThan(100);
		const before = await where();
		const address = page.url();
		await expectTakesTap(card, 'a card');
		await card.tap();
		await expect(header(page).locator('.cb-title')).toHaveText(/^TP\d+-\d+$/);
		await page.goBack();
		await expect(pane(page)).toHaveCount(0);
		expect(page.url()).toBe(address);
		expect(await where()).toEqual(before);
	});

	test('Back leaves the list where it was', async ({ page, fixture, request }) => {
		const s = await seed(request, fixture, 40);
		await openCollection(page, fixture, s, '?view=list');
		const card = page.locator('.item-card', { hasText: 'Filler 9 ' }).first();
		await card.scrollIntoViewIfNeeded();
		const y = () => card.evaluate((el) => Math.round(el.getBoundingClientRect().top));
		const before = await y();
		await expectTakesTap(card, 'a card');
		await card.tap();
		await expect(pane(page)).toBeVisible();
		await page.goBack();
		await expect(pane(page)).toHaveCount(0);
		await expect.poll(async () => Math.abs((await y()) - before)).toBeLessThanOrEqual(2);
	});

	test('the keyboard opening and closing over an item leaves a column at its end where it was', async ({ page, fixture, request }) => {
		const s = await seed(request, fixture, 25);
		await openCollection(page, fixture, s, `?view=board`);
		const column = page.locator('.column-cards').first();
		await expect(column.locator('.item-card').first()).toBeVisible();
		// Cards off screen have estimated heights, so the end moves as they are drawn.
		await expect
			.poll(() =>
				column.evaluate((el) => {
					const before = el.scrollTop;
					el.scrollTop = el.scrollHeight;
					return el.scrollTop > 0 && el.scrollTop === before;
				})
			)
			.toBe(true);
		const card = column.locator('.item-card').last();
		const top = () => column.evaluate((el) => Math.round(el.scrollTop));
		const before = await top();
		expect(before).toBeGreaterThan(100);
		await expectTakesTap(card, 'the last card');
		await card.tap();
		await expect(pane(page).locator('#item-comments .compose .ProseMirror')).toBeVisible({ timeout: EDITOR_MOUNT_TIMEOUT });
		const full = page.viewportSize()!;
		await page.setViewportSize({ width: full.width, height: full.height - 350 });
		await expect(nav(page)).toHaveCount(0);
		// The item takes the bar's room while the keyboard hides it.
		await expect
			.poll(async () => { const b = (await pane(page).boundingBox())!; return Math.round(b.y + b.height); })
			.toBe(full.height - 350);
		await page.setViewportSize(full);
		await expectBetweenBars(page);
		await page.goBack();
		await expect(pane(page)).toHaveCount(0);
		await expect.poll(async () => Math.abs((await top()) - before)).toBeLessThanOrEqual(1);
	});

	test('turning the phone keeps a typed comment', async ({ page, fixture, request }) => {
		const s = await seed(request, fixture);
		await openItem(page, fixture, s);
		const box = pane(page).locator('#item-comments .compose .ProseMirror');
		await tap(box, 'the comment box');
		await page.keyboard.type('Half a thought');
		const { width, height } = page.viewportSize()!;
		await page.setViewportSize({ width: height, height: width });
		await expect.poll(() => positionOf(frame(page))).not.toBe('fixed');
		expect(await positionOf(pane(page))).not.toBe('fixed');
		await expect(box).toHaveText('Half a thought');
		await page.setViewportSize({ width, height });
		await expect.poll(() => positionOf(frame(page))).toBe('fixed');
		await expect(box).toHaveText('Half a thought');
	});

	test("the item's own sheet and graph drawer cover the bars", async ({ page, fixture, request }) => {
		const s = await seed(request, fixture);
		await openItem(page, fixture, s);
		const hits = (selector: string) =>
			page.evaluate((sel) => {
				const at = (y: number) => !!document.elementFromPoint(window.innerWidth / 2, y)?.closest(sel);
				return [at(20), at(window.innerHeight - 20)];
			}, selector);

		await tap(pane(page).locator('.fields-panel .select-trigger').first(), 'Status');
		await expect(page.locator('.bs-sheet')).toBeVisible();
		await expect.poll(() => hits('.bs-overlay')).toEqual([true, true]);
		await page.keyboard.press('Escape');
		await expect(page.locator('.bs-sheet')).toHaveCount(0);

		await tap(pane(page).getByRole('button', { name: 'More item actions' }), 'More');
		await page.getByRole('menuitem', { name: /graph/i }).tap();
		await expect(page.locator('.graph-drawer')).toBeVisible();
		await expect.poll(() => hits('.graph-drawer')).toEqual([true, true]);
	});

	test('nothing around the item menu can cut it off, and its last row takes a tap over the bottom bar', async ({ page, fixture, request }) => {
		const s = await seed(request, fixture);
		await openItem(page, fixture, s);
		const bar = (await nav(page).boundingBox())!;
		await tap(pane(page).getByRole('button', { name: 'More item actions' }), 'More');
		const overlay = pane(page).locator('.bs-overlay');
		await expect(overlay).toBeVisible();
		// Chromium never draws the iOS clipping (BUG-5326), so this pins the structure that causes it.
		const cutting = await overlay.evaluate((el) => {
			const found: string[] = [];
			for (let n = el.parentElement; n && n !== document.documentElement; n = n.parentElement) {
				const c = getComputedStyle(n);
				if (c.overflowX === 'visible' && c.overflowY === 'visible') continue;
				const parent = n.parentElement ? getComputedStyle(n.parentElement).display : '';
				const layer =
					c.position === 'fixed' ||
					c.position === 'sticky' ||
					(c.zIndex !== 'auto' && (c.position !== 'static' || /flex|grid/.test(parent))) ||
					c.opacity !== '1' ||
					[c.transform, c.translate, c.rotate, c.scale, c.filter, c.backdropFilter, c.perspective, c.clipPath, c.maskImage].some((v) => v && v !== 'none') ||
					c.isolation === 'isolate' ||
					c.mixBlendMode !== 'normal' ||
					/transform|translate|rotate|scale|filter|perspective|opacity|z-index|position/.test(c.willChange) ||
					/layout|paint|strict|content/.test(c.contain);
				if (layer) found.push(`${n.tagName}.${n.className}`);
			}
			return found;
		});
		expect(cutting, 'clipping layers around the menu').toEqual([]);

		const last = overlay.getByRole('menuitem').last();
		const row = (await last.boundingBox())!;
		const middle = row.y + row.height / 2;
		expect(middle, 'the last row is where the bar is').toBeGreaterThan(bar.y);
		expect(middle).toBeLessThan(bar.y + bar.height);
		await expectTakesTap(last, 'the last row');
		await last.tap();
		await expect(overlay.getByRole('menuitem', { name: 'Cancel' })).toBeVisible();
	});
});

test('on a desktop the item stays beside the list, with its own header', async ({ page, fixture, request }, testInfo) => {
	test.skip(testInfo.project.name !== 'desktop-chromium', 'a desktop case');
	const s = await seed(request, fixture);
	await openCollection(page, fixture, s, '?view=list');
	await page.locator('.item-card', { hasText: s.title }).first().click();
	await expect(pane(page).locator('.title')).toHaveText(s.title, { timeout: EDITOR_MOUNT_TIMEOUT });
	expect(await positionOf(pane(page))).toBe('static');
	expect(await positionOf(frame(page))).toBe('static');
	await expect(page.locator('.pane-divider')).toBeVisible();
	await expect(pane(page).locator('.sticky-header')).toHaveCount(0);
	for (const name of ['Expand to full page', 'Close pane']) {
		await expect(pane(page).locator('.pane-header').getByRole('button', { name })).toBeVisible();
	}
	await expect(pane(page).locator('.pane-header').getByRole('link', { name: 'Open in a new tab' })).toBeVisible();
	expect(await page.locator('.list-column').evaluate((el) => (el as HTMLElement).inert)).toBe(false);
	await pane(page).getByRole('button', { name: 'Close pane' }).click();
	await expect(pane(page)).toHaveCount(0);
});

/**
 * On iOS the keyboard scrolls the window, so the header moves down over the open item
 * (BUG-5318). Chromium does not scroll it; reporting the same viewport moves the header
 * the same way, which is enough to see which of the two is on top.
 */
test('the header stays above the open item when the keyboard moves it', async ({ page, request, fixture }, info) => {
	test.skip(info.project.name !== 'mobile-chromium', 'phone only');
	const s = await seed(request, fixture);
	await openItem(page, fixture, s);
	const back = headerBack(page);
	await expectTakesTap(back, 'Back');
	const report = (moved: number) =>
		page.evaluate((top) => {
			const vv = window.visualViewport!;
			const height = window.innerHeight - top;
			for (const [key, value] of Object.entries({ height, offsetTop: top, pageTop: top }))
				Object.defineProperty(vv, key, { configurable: true, get: () => value });
			vv.dispatchEvent(new Event('resize'));
		}, moved);
	await report(300);
	await expect.poll(async () => Math.round((await header(page).boundingBox())!.y)).toBe(300);
	await expectTakesTap(back, 'Back, moved');
	await report(0);
	await expect.poll(async () => Math.round((await header(page).boundingBox())!.y)).toBe(0);
	await expectTakesTap(back, 'Back, in its place');
	// A sheet that opens inside the item covers the header, moved or not.
	await pane(page).locator('button.pane-more-btn').tap();
	await expect(pane(page).locator('.bs-overlay')).toBeVisible();
	await report(300);
	await expect.poll(async () => Math.round((await header(page).boundingBox())!.y)).toBe(300);
	expect(
		await back.evaluate((el) => {
			const b = el.getBoundingClientRect();
			return !!document.elementFromPoint(b.left + b.width / 2, b.top + b.height / 2)?.closest('.bs-overlay');
		}),
		'the sheet is over the moved header'
	).toBe(true);
});
