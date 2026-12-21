import { test, expect } from './fixtures';
import { browserLogin, EDITOR_MOUNT_TIMEOUT } from './lib/collab-helpers';
import type { APIRequestContext, Locator, Page } from '@playwright/test';
import type { SuiteFixture } from './fixtures';

/**
 * TASK-5254: touch targets on the item page, the list group header and the
 * phone bars. With a coarse pointer each control is 44x44, through its own box
 * or through an invisible extender; with a fine pointer nothing changes, so
 * that leg pins the sizes measured before the touch styles existed.
 *
 * A control that has a 44x44 box is proved by its box plus elementFromPoint
 * inside the rounded corners; an extended one by elementFromPoint across the
 * whole area. Two neighbors that both pass cannot overlap.
 */

const MIN = 44;

// Dozens of elementFromPoint sweeps per test.
test.setTimeout(90_000);

type Box = { x: number; y: number; w: number; h: number };

/** Sample `box` every 4px and return the points that do not land on `target`. */
async function misses(target: Locator, box: Box) {
	return target.evaluate((el, b) => {
		const bad: string[] = [];
		for (let x = b.x + 0.5; x < b.x + b.w; x += 4) {
			for (let y = b.y + 0.5; y < b.y + b.h; y += 4) {
				const hit = document.elementFromPoint(x, y);
				if (!hit || !(hit === el || el.contains(hit))) {
					bad.push(`${Math.round(x)},${Math.round(y)} hits ${hit?.className || hit?.tagName}`);
				}
			}
		}
		return bad;
	}, box);
}

/** The control is visible and takes a tap anywhere in its 44x44 area. */
async function expectTarget(name: string, target: Locator) {
	await expect(target, `${name} is visible`).toBeVisible();
	await target.evaluate((el) => el.scrollIntoView({ block: 'center', behavior: 'instant' }));
	const opacity = await target.evaluate((el) => Number(getComputedStyle(el).opacity));
	expect.soft(opacity, `${name} can be seen without a hover`).toBeGreaterThan(0.4);
	const b = (await target.boundingBox())!;
	const inset = b.width >= MIN && b.height >= MIN ? 3 : 0;
	const w = Math.max(b.width, MIN) - inset * 2;
	const h = Math.max(b.height, MIN) - inset * 2;
	const area = { x: b.x + b.width / 2 - w / 2, y: b.y + b.height / 2 - h / 2, w, h };
	expect.soft(await misses(target, area), `points of the ${name} area that miss it (box ${b.width}x${b.height})`).toEqual([]);
}

function headers(fixture: SuiteFixture) {
	return { Authorization: `Bearer ${fixture.apiToken}`, 'Content-Type': 'application/json' };
}

async function post<T>(request: APIRequestContext, fixture: SuiteFixture, path: string, data: unknown): Promise<T> {
	const res = await request.post(`/api/v1/workspaces/${fixture.workspaceSlug}${path}`, { headers: headers(fixture), data });
	expect(res.ok(), await res.text()).toBeTruthy();
	return (await res.json()) as T;
}

/** An item with every field type, a comment with a reply, and a relationship. */
async function seed(request: APIRequestContext, fixture: SuiteFixture) {
	const stamp = `${Date.now()}${Math.floor(Math.random() * 1000)}`;
	const schema = JSON.stringify({
		fields: [
			{ key: 'status', label: 'Status', type: 'select', options: ['open', 'done'], default: 'open', terminal_options: ['done'] },
			{ key: 'note', label: 'Note', type: 'text' },
			{ key: 'score', label: 'Score', type: 'number' },
			{ key: 'due', label: 'Due', type: 'date' },
			{ key: 'site', label: 'Site', type: 'url' },
			{ key: 'flag', label: 'Flag', type: 'checkbox' },
			{ key: 'areas', label: 'Areas', type: 'multi_select', options: ['web', 'api'] }
		]
	});
	const coll = await post<{ slug: string }>(request, fixture, '/collections', {
		name: `T5254 ${stamp}`, prefix: `TT${stamp.slice(-5)}`, schema
	});
	const make = (title: string) =>
		post<{ id: string; slug: string; ref: string }>(request, fixture, `/collections/${coll.slug}/items`, {
			title,
			fields: JSON.stringify({ status: 'open', due: '2026-03-04', site: 'https://example.org/' }),
			content: ''
		});
	const item = await make(`Touch targets ${stamp}`);
	const other = await make(`Linked item ${stamp}`);
	const comment = await post<{ id: string }>(request, fixture, `/items/${item.slug}/comments`, { body: 'A comment.' });
	await post(request, fixture, `/items/${item.slug}/comments`, { body: 'A reply.', parent_id: comment.id });
	await post(request, fixture, `/items/${item.slug}/links`, { target_id: other.id, link_type: 'related' });
	return { collSlug: coll.slug, item };
}

/** The history arrows are a per-user choice; turn them on for this page only. */
async function withItemHistory(page: Page) {
	await page.route('**/api/v1/auth/session', async (route) => {
		const res = await route.fetch();
		const body = await res.json();
		const user = body.user ? { ...body.user, item_history: true } : body.user;
		await route.fulfill({ response: res, json: { ...body, user, item_history_available: true, item_history: true } });
	});
}

async function openItem(page: Page, fixture: SuiteFixture, collSlug: string, item: { slug: string }) {
	await withItemHistory(page);
	await browserLogin(page);
	await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}/${collSlug}/${item.slug}`);
	// First mount of the page: its latency is not what these tests check.
	await expect(page.locator('.comment-card').first()).toBeVisible({ timeout: EDITOR_MOUNT_TIMEOUT });
	await expect(page.locator('.add-date-btn:enabled')).toBeVisible();
}

const row = (page: Page, label: string) => page.locator(`.fields-panel .field-row:has(.field-label:text-is("${label}"))`);

/** The controls of the item page itself, by the name a reader would use. */
function itemControls(page: Page): Array<[string, Locator]> {
	const card = page.locator('.comment-card').first();
	const reply = card.locator('.reply-card').first();
	return [
		['copy item ID', page.locator('.sticky-header .copy-ref-btn')],
		['star', page.locator('.meta-actions .star-btn')],
		['quick actions', page.locator('.meta-actions .quick-actions-menu > .trigger-btn')],
		['add date', page.locator('.meta-actions .add-date-btn')],
		['more actions', page.locator('.meta-actions .pane-more-btn')],
		['Details tab', page.locator('.pane-tab').nth(0)],
		['Relationships tab', page.locator('.pane-tab').nth(1)],
		['History tab', page.locator('.pane-tab').nth(2)],
		['Rich', page.locator('.mode-btn').nth(0)],
		['Markdown', page.locator('.mode-btn').nth(1)],
		['edit comment', card.locator('.comment-header > .edit-btn')],
		['delete comment', card.locator('.comment-header > .delete-btn')],
		['comment reaction', card.locator('.comment-footer .trigger')],
		['reply', card.locator('.reply-btn')],
		['edit reply', reply.locator('.edit-btn')],
		['delete reply', reply.locator('.delete-btn')],
		['reply reaction', reply.locator('.trigger')]
	];
}

function fieldControls(page: Page): Array<[string, Locator]> {
	return [
		['status select', row(page, 'Status').locator('.select-trigger')],
		['text input', row(page, 'Note').locator('.field-input')],
		['number minus', row(page, 'Score').locator('.number-btn').nth(0)],
		['number input', row(page, 'Score').locator('.number-input')],
		['number plus', row(page, 'Score').locator('.number-btn').nth(1)],
		['date trigger', row(page, 'Due').locator('.date-trigger')],
		['date clear', row(page, 'Due').locator('.date-clear')],
		['open link', row(page, 'Site').locator('.url-open')],
		['checkbox', row(page, 'Flag').locator('.toggle')],
		['multi select', row(page, 'Areas').locator('.select-trigger')],
		['assigned to', page.locator('.assignment-select').first()]
	];
}

test.describe('TASK-5254: 44x44 with a coarse pointer', () => {
	test.beforeEach(({}, testInfo) => {
		test.skip(testInfo.project.name !== 'mobile-chromium', 'coarse pointer only');
	});

	// Two phones, the narrow one also with the largest text, and a tablet, which
	// has touch targets but neither the phone text size nor the compact page.
	for (const [width, factor] of [[320, '1'], [320, '3'], [412, '1'], [1024, '1']] as const) {
		test(`every item page control takes a tap across 44x44 at ${width}px, text factor ${factor}`, async ({ page, fixture, request }) => {
			const { collSlug, item } = await seed(request, fixture);
			await page.setViewportSize({ width, height: 850 });
			await openItem(page, fixture, collSlug, item);
			await page.evaluate((f) => document.documentElement.style.setProperty('--system-text-factor', f), factor);
			for (const [name, control] of itemControls(page)) await expectTarget(name, control);
			const arrows = page.locator('.history > button');
			await expectTarget('history back', arrows.nth(0));
			await expectTarget('history forward', arrows.nth(1));

			const properties = page.locator('button.fields-header');
			if (width < 640) {
				await expect(properties).toHaveAttribute('aria-expanded', 'false');
				await properties.tap();
			} else {
				await expect(properties).toHaveCount(0);
			}
			for (const [name, control] of fieldControls(page)) await expectTarget(name, control);
		});
	}

	test('the comment, edit and reply forms have 44x44 submit and cancel buttons', async ({ page, fixture, request }) => {
		const { collSlug, item } = await seed(request, fixture);
		await openItem(page, fixture, collSlug, item);
		await expectTarget('comment submit', page.locator('#item-comments .compose .ce-submit'));

		const card = page.locator('.comment-card').first();
		await card.getByRole('button', { name: 'Edit comment', exact: true }).tap();
		await expectTarget('edit save', card.locator('.edit-compose .ce-submit'));
		await expectTarget('edit cancel', card.locator('.edit-compose .ce-cancel'));
		await card.locator('.edit-compose .ce-cancel').tap();

		await card.locator('.reply-btn').tap();
		await expectTarget('reply submit', card.locator('.reply-compose .ce-submit'));
		await expectTarget('reply cancel', card.locator('.reply-compose .ce-cancel'));
		await card.locator('.reply-compose .ce-cancel').tap();

		await expect(card.getByRole('button', { name: 'Edit reply', exact: true })).toHaveCount(1);
		await expect(card.getByRole('button', { name: 'Delete comment', exact: true })).toHaveCount(1);
		await expect(card.getByRole('button', { name: 'Delete reply', exact: true })).toHaveCount(1);
	});

	test('the emoji sheet: every choice and the close button', async ({ page, fixture, request }) => {
		const { collSlug, item } = await seed(request, fixture);
		await page.setViewportSize({ width: 320, height: 740 });
		await openItem(page, fixture, collSlug, item);
		await page.locator('.comment-card .comment-footer .trigger').first().tap();
		const choices = page.locator('.emoji-btn');
		await expect(choices).toHaveCount(12);
		for (let i = 0; i < 12; i++) await expectTarget(`emoji ${i}`, choices.nth(i));
		await expectTarget('sheet close', page.locator('.bs-close'));
	});

	test('a relationship can be removed by touch', async ({ page, fixture, request }) => {
		const { collSlug, item } = await seed(request, fixture);
		await openItem(page, fixture, collSlug, item);
		await page.locator('.pane-tab').nth(1).tap();
		const remove = page.getByRole('button', { name: 'Remove relationship' });
		await expectTarget('remove relationship', remove);
		await remove.tap();
		await expect(remove).toHaveCount(0);
	});

	test('the docked pane header', async ({ page, fixture, request }) => {
		const { collSlug, item } = await seed(request, fixture);
		await page.setViewportSize({ width: 320, height: 740 });
		await browserLogin(page);
		await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}/${collSlug}?item=${item.ref}`);
		const pane = page.locator('.item-pane');
		await expect(pane.locator('.pane-header .copy-ref-btn')).toBeVisible({ timeout: EDITOR_MOUNT_TIMEOUT });
		await expectTarget('pane copy', pane.locator('.pane-header .copy-ref-btn'));
		const buttons = pane.locator('.pane-header-actions .pane-header-btn');
		await expect(buttons).toHaveCount(3);
		for (let i = 0; i < 3; i++) await expectTarget(`pane header ${i}`, buttons.nth(i));
	});

	test('the list group toggle and the top bar', async ({ page, fixture, request }) => {
		const { collSlug } = await seed(request, fixture);
		await browserLogin(page);
		await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}/${collSlug}?view=list`);
		await expectTarget('group toggle', page.locator('.group-toggle').first());
		await expectTarget('group archive', page.locator('.archive-group-btn').first());
		// The bar is 44 tall with its border, so half a pixel falls off the screen.
		await expectTarget('back', page.locator('.context-bar .cb-back'));
		await expectTarget('account', page.locator('.context-bar .account-avatar'));
	});
});

/**
 * Fine pointer: the sizes from before the touch styles. Only what the CSS fixes
 * is pinned, since a text-sized box depends on the machine's fonts; no control
 * may carry an extender, which would show in no size.
 */
const FINE: Record<string, { w?: number; h?: number; opacity?: string }> = {
	'copy item ID': { w: 24, h: 24 },
	star: { w: 70 },
	'quick actions': { w: 70 },
	'add date': { w: 70 },
	'edit comment': { w: 22, h: 22, opacity: '0' },
	'delete comment': { w: 22, h: 22, opacity: '0' },
	'edit reply': { w: 22, h: 22, opacity: '0' },
	'delete reply': { w: 22, h: 22, opacity: '0' },
	'comment reaction': { h: 26 },
	'reply reaction': { h: 26 },
	'status select': { h: 30 },
	'text input': { h: 30 },
	'number minus': { w: 28, h: 30 },
	'number plus': { w: 28, h: 30 },
	'date trigger': { h: 30 },
	'open link': { w: 16, h: 16 },
	checkbox: { w: 36, h: 20 },
	'multi select': { h: 30 }
};

test('TASK-5254: with a fine pointer the controls keep their sizes', async ({ page, fixture, request }, testInfo) => {
	test.skip(testInfo.project.name !== 'desktop-chromium', 'fine pointer');
	const { collSlug, item } = await seed(request, fixture);
	await openItem(page, fixture, collSlug, item);

	const check = async (name: string, control: Locator, want: { w?: number; h?: number; opacity?: string } = {}) => {
		const b = (await control.boundingBox())!;
		if (want.w !== undefined) expect.soft(b.width, `${name} width`).toBeCloseTo(want.w, 0);
		if (want.h !== undefined) expect.soft(b.height, `${name} height`).toBeCloseTo(want.h, 0);
		// Text-sized boxes are not pinned, but none of them is a touch target.
		else expect.soft(b.height, `${name} height`).toBeLessThan(40);
		const style = await control.evaluate((el) => ({
			opacity: getComputedStyle(el).opacity,
			extender: getComputedStyle(el, '::after').content
		}));
		expect.soft(style, name).toEqual({ opacity: want.opacity ?? '1', extender: 'none' });
	};
	for (const [name, control] of [...itemControls(page), ...fieldControls(page)]) await check(name, control, FINE[name]);
	// Both are disabled here, hence the opacity.
	await check('history back', page.locator('.topbar .history > button').first(), { w: 28, h: 28, opacity: '0.45' });
	await check('comment submit', page.locator('#item-comments .compose .ce-submit'), { opacity: '0.5' });
	// 30px control, 8px padding above and below, 1px border.
	await check('field row', row(page, 'Status'), { h: 47 });

	await page.locator('.comment-card .comment-footer .trigger').first().click();
	await check('emoji choice', page.locator('.emoji-btn').first(), { w: 36, h: 36 });
	await page.locator('.pane-tab').nth(1).click();
	const remove = page.locator('.link-delete-btn');
	await page.mouse.move(0, 0);
	await expect(remove).toBeHidden();
	await page.locator('.link-row').hover();
	await expect(remove).toBeVisible();

	await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}/${collSlug}?view=list&item=${item.ref}`);
	const pane = page.locator('.item-pane');
	await check('pane copy', pane.locator('.pane-header .copy-ref-btn'), { w: 24, h: 24 });
	for (let i = 0; i < 3; i++) await check(`pane header ${i}`, pane.locator('.pane-header-btn').nth(i), { w: 28, h: 28 });
	await check('group toggle', page.locator('.group-toggle').first());
	await check('group header', page.locator('.group-header').first(), { h: 52 });
});
