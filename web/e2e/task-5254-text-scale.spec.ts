import { test, expect } from './fixtures';
import { browserLogin } from './lib/collab-helpers';
import type { Locator, Page } from '@playwright/test';

async function fontSizePx(locator: Locator): Promise<number> {
	return locator.evaluate((el) => Number.parseFloat(getComputedStyle(el).fontSize));
}

async function htmlFontSizePx(page: Page): Promise<number> {
	return page.evaluate(() => Number.parseFloat(getComputedStyle(document.documentElement).fontSize));
}

test('TASK-5254: phone scales html to 16px, caps at 18.9px, and keeps form fields >= 16px', async ({
	page
}, testInfo) => {
	test.skip(testInfo.project.name !== 'mobile-chromium', 'phone text scale applies on coarse phone viewports');

	await browserLogin(page);
	await page.goto('/settings/account');

	const textInput = page.locator('input#profile-name');
	const nav = page.locator('nav.bottom-nav[aria-label="Primary"]');
	await expect(textInput).toBeVisible();
	await expect(nav).toBeVisible();

	await nav.locator('.bn-capture').click();
	const selectField = page.locator('select.capture-collection').first();
	const textareaField = page.locator('textarea.capture-title');
	await expect(selectField).toBeVisible();
	await expect(textareaField).toBeVisible();

	// Default phone scale: 14px * (16 / 14) = 16px.
	expect(await htmlFontSizePx(page), 'default phone html font size').toBeCloseTo(16, 1);
	expect(await fontSizePx(textInput), 'text input at default phone scale').toBeGreaterThanOrEqual(16);
	expect(await fontSizePx(selectField), 'select at default phone scale').toBeGreaterThanOrEqual(16);
	expect(await fontSizePx(textareaField), 'textarea at default phone scale').toBeGreaterThanOrEqual(16);

	// Capped scale: --system-text-factor = 3 clamps --text-scale to 1.35 -> 14px * 1.35 = 18.9px.
	await page.evaluate(() => {
		document.documentElement.style.setProperty('--system-text-factor', '3');
	});

	expect(await htmlFontSizePx(page), 'capped phone html font size').toBeCloseTo(18.9, 1);
	expect(await fontSizePx(textInput), 'text input at capped scale').toBeGreaterThanOrEqual(16);
	expect(await fontSizePx(selectField), 'select at capped scale').toBeGreaterThanOrEqual(16);
	expect(await fontSizePx(textareaField), 'textarea at capped scale').toBeGreaterThanOrEqual(16);
});

test('TASK-5254: desktop keeps html at 14px and converted selectors at their original px sizes', async ({
	page
}, testInfo) => {
	test.skip(testInfo.project.name !== 'desktop-chromium', 'desktop fine-pointer invariant');

	await browserLogin(page);
	await page.goto('/');

	const createWorkspaceBtn = page.getByRole('button', { name: 'Create Workspace' });
	await expect(createWorkspaceBtn).toBeVisible();
	await expect(page.locator('.strip .dow').first()).toBeVisible();

	expect(await htmlFontSizePx(page), 'desktop html font size').toBeCloseTo(14, 1);

	const homeSamples: Array<[string, Locator, number]> = [
		['Button.md (Create Workspace)', createWorkspaceBtn, 13],
		['SegmentedControl option', page.locator('.seg .option').first(), 13],
		['AgendaWeekStrip weekday', page.locator('.strip .dow').first(), 11],
		['AgendaWeekStrip day number', page.locator('.strip .num').first(), 18]
	];
	for (const [label, locator, expectedPx] of homeSamples) {
		await expect(locator, label).toBeVisible();
		expect(await fontSizePx(locator), label).toBeCloseTo(expectedPx, 1);
	}

	await page.goto('/agenda');
	await expect(page.locator('h2.period')).toBeVisible();
	await expect(page.locator('section.summary h2')).toBeVisible();

	const agendaSamples: Array<[string, Locator, number]> = [
		['AgendaToolbar period heading', page.locator('h2.period'), 16],
		['AgendaToolbar timezone link', page.locator('a.zone'), 12],
		['AgendaToolbar show label', page.locator('span.show'), 12],
		['WeekSummary heading', page.locator('section.summary h2'), 11.5],
		['WeekSummary stat number', page.locator('[data-stat="past"] b'), 22]
	];
	for (const [label, locator, expectedPx] of agendaSamples) {
		await expect(locator, label).toBeVisible();
		expect(await fontSizePx(locator), label).toBeCloseTo(expectedPx, 1);
	}
});

test('TASK-5254: the phone top bar shows a short title whole beside the workspace switcher', async ({
	page,
	fixture
}, testInfo) => {
	test.skip(testInfo.project.name !== 'mobile-chromium', 'phone top bar');

	await browserLogin(page);
	for (const [width, factor] of [[320, '1'], [375, '3']] as const) {
		await page.setViewportSize({ width, height: 740 });
		await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}/tasks`);
		await page.evaluate((f) => document.documentElement.style.setProperty('--system-text-factor', f), factor);
		const title = page.locator('.context-bar .cb-title');
		await expect(title).toHaveText('Tasks');
		const m = await title.evaluate((el) => ({ scroll: el.scrollWidth, client: el.clientWidth }));
		expect(m.scroll, `${width}px, factor ${factor}: title not cut off`).toBeLessThanOrEqual(m.client);
	}
});

test('TASK-5254: the phone top bar shows an item ref whole', async ({ page, fixture, request }, testInfo) => {
	test.skip(testInfo.project.name !== 'mobile-chromium', 'phone top bar');

	// A five-character prefix and the run's two or three digits: as long as TASK-5254, give or take one.
	const stamp = String(Date.now());
	const coll = await request.post(`/api/v1/workspaces/${fixture.workspaceSlug}/collections`, {
		headers: { Authorization: `Bearer ${fixture.apiToken}` },
		data: { name: `Top bar ${stamp}`, prefix: `TB${stamp.slice(-3)}`, schema: JSON.stringify({ fields: [] }) }
	});
	expect(coll.ok(), await coll.text()).toBeTruthy();
	const collSlug = (await coll.json()).slug as string;
	const made = await request.post(`/api/v1/workspaces/${fixture.workspaceSlug}/collections/${collSlug}/items`, {
		headers: { Authorization: `Bearer ${fixture.apiToken}` },
		data: { title: `Top bar ref ${stamp}`, fields: '{}', content: '' }
	});
	expect(made.ok(), await made.text()).toBeTruthy();
	const item = (await made.json()) as { slug: string; ref: string };

	await browserLogin(page);
	for (const [width, factor] of [[320, '1'], [320, '3'], [375, '3']] as const) {
		await page.setViewportSize({ width, height: 740 });
		await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}/${collSlug}/${item.slug}`);
		await page.evaluate((f) => document.documentElement.style.setProperty('--system-text-factor', f), factor);
		const title = page.locator('.context-bar .cb-title');
		await expect(title).toHaveText(item.ref);
		const m = await title.evaluate((el) => ({ scroll: el.scrollWidth, client: el.clientWidth }));
		expect(m.scroll, `${width}px, factor ${factor}: ref not cut off`).toBeLessThanOrEqual(m.client);
		const [ws, account] = await Promise.all(['.context-bar .cb-ws', '.context-bar .account-avatar'].map((sel) => page.locator(sel).boundingBox()));
		expect(ws!.width, 'the workspace switcher keeps a tappable width').toBeGreaterThanOrEqual(44);
		expect(account!.x + account!.width, 'the bar fits the screen').toBeLessThanOrEqual(width);
	}
});
