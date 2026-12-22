import { test, expect } from './fixtures';
import { browserLogin } from './lib/collab-helpers';
import { createWorkspace, deleteWorkspace } from './lib/attachment-viewer';
import type { APIRequestContext, Page } from '@playwright/test';
import type { SuiteFixture } from './fixtures';

/**
 * TASK-5254: a shorter workspace dashboard on phones: smaller row caps, Up Next
 * after the catch-up card, two compact collection columns, no header create
 * buttons, and 44x44 tap areas for "Show all" and "View all". Every other
 * device keeps the dashboard it had, which the desktop test pins.
 *
 * Own workspace, so the counts are exactly what this file seeds.
 */

const PHONE_WIDTHS = [320, 375, 412];
const LONG_COLLECTION = 'Extraordinarily Long Collection Name For Truncation';

function authJson(fixture: SuiteFixture) {
	return { Authorization: `Bearer ${fixture.apiToken}`, 'Content-Type': 'application/json' };
}

async function post(fixture: SuiteFixture, request: APIRequestContext, path: string, data: Record<string, unknown> = {}) {
	const resp = await request.post(`/api/v1/workspaces/${path}`, { headers: authJson(fixture), data });
	if (!resp.ok()) throw new Error(`POST ${path}: ${resp.status()} ${await resp.text()}`);
	const text = await resp.text();
	return (text ? JSON.parse(text) : {}) as { slug: string };
}

interface Totals { attention: number; active: number; starred: number; plans: number }

/** 7 active plans, 6 tasks in progress, 8 loose open tasks, 5 stars, one long collection name. */
async function seed(fixture: SuiteFixture, request: APIRequestContext, ws: string): Promise<Totals> {
	const create = (coll: string, title: string, fields: Record<string, unknown>) =>
		post(fixture, request, `${ws}/collections/${coll}/items`, { title, fields: JSON.stringify(fields) });
	const plans = [];
	for (let i = 1; i <= 7; i++) plans.push(await create('plans', `Phone plan ${i}`, { status: 'active' }));
	const busy = [];
	for (let i = 1; i <= 6; i++) {
		busy.push(await create('tasks', `Busy task ${i}`, { status: 'in-progress', parent: plans[0]!.slug }));
	}
	for (let i = 1; i <= 8; i++) await create('tasks', `Loose task ${i}`, { status: 'open', priority: 'high' });
	for (const item of busy.slice(0, 5)) await post(fixture, request, `${ws}/items/${item.slug}/star`);
	await post(fixture, request, `${ws}/collections`, { name: LONG_COLLECTION });

	const resp = await request.get(`/api/v1/workspaces/${ws}/dashboard`, { headers: authJson(fixture) });
	const b = (await resp.json()) as Record<string, unknown[]>;
	expect(b.attention!.length, 'precondition: attention over the desktop cap').toBeGreaterThan(6);
	expect(b.active_items!.length, 'precondition: active work over the phone cap').toBeGreaterThan(4);
	expect(b.starred_items!.length, 'precondition: 5 stars').toBe(5);
	expect(b.active_plans!.length, 'precondition: 7 active plans').toBe(7);
	expect(b.recent_activity!.length, 'precondition: a full activity list').toBeGreaterThanOrEqual(10);
	expect(b.suggested_next!.length, 'precondition: something is up next').toBeGreaterThan(0);
	return { attention: b.attention!.length, active: b.active_items!.length, starred: 5, plans: 7 };
}

async function openDashboard(page: Page, fixture: SuiteFixture, ws: string) {
	await page.goto(`/${fixture.adminUsername}/${ws}`);
	await expect(page.locator('.dash-header h1')).toBeVisible();
	await expect(page.getByTestId('catch-up-card')).toBeVisible();
}

const section = (page: Page, label: string) =>
	page.locator('section.section').filter({ has: page.locator('.section-label', { hasText: label }) });

/** Section labels top to bottom, the catch-up card included. */
async function sectionOrder(page: Page): Promise<string[]> {
	return page.locator('section.section, [data-testid="catch-up-card"]').evaluateAll((els) =>
		els
			.map((el) => ({
				top: el.getBoundingClientRect().top,
				label: el.matches('.section') ? (el.querySelector('.section-label')?.textContent ?? '').trim() : 'Catch up',
			}))
			.sort((a, b) => a.top - b.top)
			.map((e) => e.label),
	);
}

async function expectRows(page: Page, want: Totals & { activity: number }) {
	await expect(section(page, 'Needs Attention').locator('.attention-card')).toHaveCount(want.attention);
	await expect(section(page, 'Active Work').locator('.active-card')).toHaveCount(want.active);
	await expect(section(page, 'Starred').locator('.active-card')).toHaveCount(want.starred);
	await expect(section(page, 'Active Plans').locator('.plan-row')).toHaveCount(want.plans);
	await expect(section(page, 'Recent Activity').locator('.activity-row')).toHaveCount(want.activity);
}

/** Elements inside the page that stick out past the right edge or can scroll sideways. */
async function sidewaysScroll(page: Page): Promise<string[]> {
	return page.evaluate(() => {
		const out: string[] = [];
		for (let el: Element | null = document.querySelector('.main-content .dashboard'); el; el = el.parentElement) {
			if (el.scrollWidth > el.clientWidth) out.push(`${el.tagName}.${el.className}: ${el.scrollWidth} > ${el.clientWidth}`);
		}
		return out;
	});
}

/**
 * Every "Show all" and "View all" is at least 44x44, owns its whole area, and
 * keeps 1px or more from every other control on the page.
 */
async function tapAreaProblems(page: Page): Promise<{ checked: number; problems: string[] }> {
	return page.evaluate(() => {
		const problems: string[] = [];
		const controls = Array.from(document.querySelectorAll<HTMLElement>('.main-content .dashboard :is(a, button, summary)'));
		const targets = controls.filter((el) => el.matches('.show-all-btn, .section-link'));
		const name = (el: Element) => `"${el.textContent?.trim().slice(0, 30)}"`;
		for (const el of targets) {
			el.scrollIntoView({ block: 'center' });
			const r = el.getBoundingClientRect();
			if (r.width < 44 || r.height < 44) problems.push(`${name(el)} is ${r.width}x${r.height}`);
			for (const [x, y] of [[r.left + 1, r.top + 1], [r.right - 1, r.top + 1], [r.left + 1, r.bottom - 1], [r.right - 1, r.bottom - 1]]) {
				const hit = document.elementFromPoint(x!, y!);
				if (!hit || !el.contains(hit)) problems.push(`${name(el)} does not receive a tap at its corner (${hit?.className})`);
			}
			for (const other of controls) {
				if (other === el) continue;
				const o = other.getBoundingClientRect();
				if (o.width === 0 || o.height === 0) continue;
				const gap = Math.max(o.left - r.right, r.left - o.right, o.top - r.bottom, r.top - o.bottom);
				if (gap < 0.99) problems.push(`${name(el)} is ${gap.toFixed(2)}px from ${name(other)}`);
			}
		}
		return { checked: targets.length, problems };
	});
}

test.describe('phone dashboard (TASK-5254)', () => {
	test.beforeEach(({}, testInfo) => {
		test.skip(testInfo.project.name !== 'mobile-chromium', 'phone layout');
	});

	test('short lists, Up Next early, two collection columns, and 44x44 tap areas', async ({ page, fixture, request }) => {
		test.setTimeout(90_000);
		const { slug: ws } = await createWorkspace(fixture, request, 'Dash phone');
		try {
			const totals = await seed(fixture, request, ws);
			await browserLogin(page);
			for (const width of PHONE_WIDTHS) {
				await page.setViewportSize({ width, height: 852 });
				for (const factor of ['1', '3']) {
					await test.step(`${width}px, text factor ${factor}`, async () => {
						await openDashboard(page, fixture, ws);
						await page.evaluate((f) => document.documentElement.style.setProperty('--system-text-factor', f), factor);

						await expectRows(page, { attention: 3, active: 4, starred: 3, plans: 3, activity: 5 });
						await expect(section(page, 'Active Work').locator('.section-badge')).toHaveText(String(totals.active));
						expect(await sectionOrder(page)).toEqual([
							'Needs Attention', 'Catch up', 'Up Next', 'Active Work', '⭐ Starred', 'Active Plans', 'Collections', 'Recent Activity',
						]);
						await expect(page.locator('.dash-header-actions')).toHaveCount(0);
						await expect(page.locator('nav.bottom-nav .bn-capture')).toBeVisible();

						const tiles = await page.locator('.coll-card').evaluateAll((els) =>
							els.map((el) => {
								const r = el.getBoundingClientRect();
								return { left: Math.round(r.left), height: r.height };
							}),
						);
						expect(new Set(tiles.map((t) => t.left)).size, 'collection columns').toBe(2);
						expect(Math.min(...tiles.map((t) => t.height)), 'shortest tile').toBeGreaterThanOrEqual(44);
						await expect(page.locator('.coll-statuses:visible, .coll-progress-bar:visible')).toHaveCount(0);
						const long = page.locator('.coll-card-name', { hasText: LONG_COLLECTION });
						expect(await long.evaluate((el) => el.scrollWidth > el.clientWidth), 'the long name is truncated').toBe(true);
						const create = page.locator('.coll-card-new .coll-card-name');
						expect(await create.evaluate((el) => el.scrollWidth - el.clientWidth), 'New Collection is whole').toBeLessThanOrEqual(0);

						expect(await sidewaysScroll(page)).toEqual([]);
						expect(await tapAreaProblems(page)).toEqual({ checked: 7, problems: [] });
					});
				}
			}

			await test.step('every toggle expands and collapses', async () => {
				for (const button of await page.getByRole('button', { name: /^Show all/ }).all()) {
					await expect(button).toHaveAttribute('aria-expanded', 'false');
				}
				for (let left = 5; left > 0; left--) {
					await expect(page.getByRole('button', { name: /^Show all/ })).toHaveCount(left);
					await page.getByRole('button', { name: /^Show all/ }).first().click();
				}
				await expectRows(page, { ...totals, activity: 10 });
				expect(await tapAreaProblems(page)).toEqual({ checked: 7, problems: [] });
			});

			await test.step('rotating to a wide landscape brings the header buttons back and keeps the lists open', async () => {
				await page.setViewportSize({ width: 852, height: 393 });
				await expect(page.getByRole('button', { name: '+ New Task', exact: true })).toBeVisible();
				await expect(page.locator('nav.bottom-nav .bn-capture')).toHaveCount(0);
				await expectRows(page, { ...totals, activity: 10 });
				// The sidebar slides from its phone width (280px) to 260px over 0.25s, and
				// the page is laid out again on every frame. Measure the layout it settles
				// on (BUG-5279); overflow that stays still runs out the poll.
				await expect(page.locator('.sidebar')).toHaveCSS('width', '260px');
				await expect.poll(() => sidewaysScroll(page)).toEqual([]);
				await expect.poll(() => tapAreaProblems(page)).toEqual({ checked: 7, problems: [] });
			});
		} finally {
			await deleteWorkspace(fixture, request, ws);
		}
	});
});

test.describe('desktop dashboard (TASK-5254)', () => {
	test.beforeEach(({}, testInfo) => {
		test.skip(testInfo.project.name !== 'desktop-chromium', 'the layout every other device keeps');
	});

	test('row counts, section order, tiles and buttons are as they were', async ({ page, fixture, request }) => {
		const { slug: ws } = await createWorkspace(fixture, request, 'Dash desktop');
		try {
			const totals = await seed(fixture, request, ws);
			await browserLogin(page);
			await openDashboard(page, fixture, ws);
			await expectRows(page, { attention: 6, active: totals.active, starred: totals.starred, plans: 5, activity: 10 });
			expect(await sectionOrder(page)).toEqual([
				'Needs Attention', 'Catch up', 'Active Work', '⭐ Starred', 'Active Plans', 'Collections', 'Up Next', 'Recent Activity',
			]);
			await expect(page.locator('.show-all-btn')).toHaveCount(2);
			await expect(page.locator('.dash-header-actions button')).toHaveCount(2);
			await expect(page.locator('.coll-statuses').first()).toBeVisible();
			// Sizes from before the phone layout: 11.9px text with 4px above and below; 11.2px text.
			const css = (selector: string) =>
				page.locator(selector).first().evaluate((el) => {
					const s = getComputedStyle(el);
					return [s.display, s.minHeight, s.marginTop, s.marginBottom, s.paddingTop, s.fontSize];
				});
			expect(await css('.show-all-btn')).toEqual(['inline-block', '0px', '8px', '0px', '4px', '11.9px']);
			expect(await css('.section-link')).toEqual(['block', 'auto', '0px', '0px', '0px', '11.2px']);
		} finally {
			await deleteWorkspace(fixture, request, ws);
		}
	});
});
