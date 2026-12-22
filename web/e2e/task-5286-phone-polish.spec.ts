import type { APIRequestContext, Locator, Page } from '@playwright/test';
import { test, expect, type SuiteFixture } from './fixtures';
import { browserLogin, seedDoc } from './lib/collab-helpers';
import { shownTheme } from './lib/theme';

/**
 * TASK-5286, on a phone: the comment box and its button stay above the on-screen
 * keyboard, Escape closes the board's popups wherever focus is, and the theme
 * follows the system until the user picks one.
 *
 * Chromium emulation raises no keyboard, so it is modeled by what it does to the
 * page: the whole view shrinks (the Android shell), or only the visual viewport
 * does (iOS Safari).
 */

const KEYBOARD_HEIGHT = 350;
type Keyboard = { raise(height?: number): Promise<void>; lower(): Promise<void> };

const headers = (fixture: SuiteFixture) => ({
	Authorization: `Bearer ${fixture.apiToken}`,
	'Content-Type': 'application/json'
});

async function shrinkingView(page: Page): Promise<Keyboard> {
	const full = page.viewportSize()!;
	return {
		raise: (height = KEYBOARD_HEIGHT) => page.setViewportSize({ width: full.width, height: full.height - height }),
		lower: () => page.setViewportSize(full)
	};
}

async function overlay(page: Page): Promise<Keyboard> {
	await page.addInitScript(() => {
		class VisualViewportStub extends EventTarget {
			covered = 0;
			get height() {
				return window.innerHeight - this.covered;
			}
			get width() {
				return window.innerWidth;
			}
			offsetTop = 0;
			offsetLeft = 0;
			pageTop = 0;
			pageLeft = 0;
			scale = 1;
		}
		const stub = new VisualViewportStub();
		Object.defineProperty(window, 'visualViewport', { configurable: true, get: () => stub });
		(window as unknown as { __cover: (px: number) => void }).__cover = (px) => {
			stub.covered = px;
			stub.dispatchEvent(new Event('resize'));
		};
	});
	const cover = (px: number) => page.evaluate((n) => (window as unknown as { __cover: (px: number) => void }).__cover(n), px);
	return { raise: (height = KEYBOARD_HEIGHT) => cover(height), lower: () => cover(0) };
}

/** An item with a body longer than the screen and one comment, open in the full-screen pane. */
async function openItem(page: Page, fixture: SuiteFixture, request: APIRequestContext): Promise<void> {
	const { slug } = await seedDoc(fixture, request, 'Phone comment');
	const item = `/api/v1/workspaces/${fixture.workspaceSlug}/items/${slug}`;
	const body = Array.from({ length: 30 }, (_, i) => `Paragraph ${i + 1}.`).join('\n\n');
	const patched = await request.patch(item, { headers: headers(fixture), data: { content: body, replace: true } });
	expect(patched.ok(), await patched.text()).toBe(true);
	const comment = await request.post(`${item}/comments`, { headers: headers(fixture), data: { body: 'First comment' } });
	expect(comment.ok(), await comment.text()).toBe(true);
	await browserLogin(page);
	await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}/docs?item=${slug}`);
	await expect(page.locator('#item-comments').getByText('First comment')).toBeVisible({ timeout: 15_000 });
}

/** Where the composer's parts are against the part of the screen that shows. */
async function geometry(composer: Locator) {
	return composer.evaluate((root) => {
		const box = root.getBoundingClientRect();
		const surface = root.querySelector('.ce-surface')!.getBoundingClientRect();
		const button = root.querySelector('.ce-submit')!;
		const b = button.getBoundingClientRect();
		const header = document.querySelector('.item-pane .pane-header')?.getBoundingClientRect();
		const range = window.getSelection()!.getRangeAt(0);
		// An empty line has no text box: its paragraph stands in.
		const node = range.startContainer;
		const line = range.getClientRects()[0] ?? (node instanceof Element ? node : node.parentElement!).getBoundingClientRect();
		const hit = document.elementFromPoint(b.left + b.width / 2, b.top + b.height / 2);
		return {
			top: box.top,
			bottom: box.bottom,
			visibleTop: header?.bottom ?? 0,
			visibleBottom: Math.min(window.innerHeight, window.visualViewport!.height),
			lineInSurface: line.top >= surface.top - 1 && line.bottom <= surface.bottom + 1,
			buttonOnTop: !!hit && button.contains(hit)
		};
	});
}

async function expectWhole(composer: Locator, when: string): Promise<void> {
	await expect
		.poll(async () => {
			const g = await geometry(composer);
			return g.top >= g.visibleTop && g.bottom <= g.visibleBottom && g.lineInSurface && g.buttonOnTop ? 'whole' : JSON.stringify(g);
		}, { message: `the composer ${when}` })
		.toBe('whole');
}

async function tapInto(composer: Locator): Promise<Locator> {
	const box = composer.locator('.ProseMirror');
	await box.tap();
	await expect(box).toBeFocused();
	return box;
}

const composerIn = (page: Page) => page.locator('#item-comments .compose .comment-editor');

test.beforeEach(({}, testInfo) => {
	test.skip(testInfo.project.name !== 'mobile-chromium', 'a phone case');
	testInfo.setTimeout(60_000);
});

for (const [name, keyboardFor] of [['a view that shrinks', shrinkingView], ['a keyboard over the page', overlay]] as const) {
	test(`the new comment box stays above the keyboard: ${name}`, async ({ page, fixture, request }, testInfo) => {
		const keyboard = await keyboardFor(page);
		await openItem(page, fixture, request);
		const composer = composerIn(page);
		// The box sits low on the screen, where the keyboard opens over it.
		await composer.evaluate((el) => el.scrollIntoView({ block: 'end' }));
		await tapInto(composer);
		await expect(composer.locator('.ce-hint')).toHaveCount(0);
		await expect(composer.locator('[data-placeholder]')).toHaveAttribute('data-placeholder', 'Write a comment…');
		await keyboard.raise();
		await expectWhole(composer, 'after the keyboard opens');
		await page.screenshot({ path: testInfo.outputPath('open.png') });

		for (let i = 1; i <= 24; i++) {
			await page.keyboard.type(`Line ${i}`);
			await page.keyboard.press('Enter');
			if (i % 6 === 0) await expectWhole(composer, `after ${i} lines`);
		}
		await page.keyboard.type('The end');
		await page.screenshot({ path: testInfo.outputPath('grown.png') });

		await composer.locator('.ce-submit').tap();
		await expect(page.locator('#item-comments .comment-body', { hasText: 'The end' })).toBeVisible();
		await keyboard.lower();
		await expect.poll(() => page.locator('.item-pane').evaluate((el) => (el as HTMLElement).style.paddingBottom)).toBe('');
	});

	test(`the reply box stays above the keyboard: ${name}`, async ({ page, fixture, request }) => {
		const keyboard = await keyboardFor(page);
		await openItem(page, fixture, request);
		const reply = page.locator('#item-comments').getByRole('button', { name: /^Reply/ }).first();
		await reply.scrollIntoViewIfNeeded();
		await reply.tap();
		const composer = page.locator('.reply-compose .comment-editor');
		await expect(composer.locator('.ProseMirror')).toBeFocused();
		await keyboard.raise();
		await expectWhole(composer, 'after the keyboard opens');
		await page.keyboard.type('A reply');
		for (let i = 0; i < 12; i++) await page.keyboard.press('Enter');
		await page.keyboard.type('that grew');
		await expectWhole(composer, 'after it grew');
		await composer.locator('.ce-submit').tap();
		await expect(page.locator('#item-comments').getByText('that grew')).toBeVisible();
	});
}

test('focus that arrives with the keyboard already up, and a reader who scrolls away', async ({ page, fixture, request }) => {
	const keyboard = await overlay(page);
	await openItem(page, fixture, request);
	await keyboard.raise();
	const composer = composerIn(page);
	// Only the top edge of the box shows above the keyboard.
	await composer.evaluate((el) => {
		el.closest('.item-pane')!.scrollTop += el.getBoundingClientRect().top - (window.visualViewport!.height - 40);
	});
	await composer.locator('.ce-surface').tap({ position: { x: 60, y: 15 } });
	await expect(composer.locator('.ProseMirror')).toBeFocused();
	await expectWhole(composer, 'after focus');

	const pane = page.locator('.item-pane');
	await pane.evaluate((el) => (el.scrollTop = 0));
	await keyboard.raise(KEYBOARD_HEIGHT + 30);
	await page.waitForTimeout(250);
	expect(await pane.evaluate((el) => el.scrollTop)).toBe(0);
});

test('a phone on its side shows the text line and the button', async ({ page, fixture, request }, testInfo) => {
	await page.setViewportSize({ width: 863, height: 360 });
	const keyboard = await shrinkingView(page);
	await openItem(page, fixture, request);
	const composer = composerIn(page);
	await composer.scrollIntoViewIfNeeded();
	await tapInto(composer);
	for (let i = 1; i <= 8; i++) {
		await page.keyboard.type(`Line ${i}`);
		await page.keyboard.press('Enter');
	}
	await page.keyboard.type('Last');
	await keyboard.raise(190);
	await expectWhole(composer, 'in landscape');
	await page.screenshot({ path: testInfo.outputPath('landscape.png') });
	await composer.locator('.ce-submit').tap();
	await expect(page.locator('#item-comments .comment-body', { hasText: 'Last' })).toBeVisible();
});

test('the floating Edit button does not cover the comment button', async ({ page, fixture, request }) => {
	await page.route('**/api/v1/auth/session', async (route) => {
		const response = await route.fetch();
		const session = await response.json();
		if (session.user) session.user.touch_edit_button = true;
		await route.fulfill({ response, json: session });
	});
	await openItem(page, fixture, request);
	await expect(page.locator('[data-body-edit-fab]')).toBeVisible();
	const keyboard = await shrinkingView(page);
	const composer = composerIn(page);
	await tapInto(composer);
	await keyboard.raise();
	await expectWhole(composer, 'with the Edit button on');
});

const pressEscape = async (page: Page, from: 'body' | 'trigger', trigger: Locator) => {
	if (from === 'trigger') await trigger.focus();
	else await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
	await page.keyboard.press('Escape');
};

test('Escape closes the lane menu, and only it', async ({ page, fixture, request }) => {
	const created = await request.post(`/api/v1/workspaces/${fixture.workspaceSlug}/collections/tasks/items`, {
		headers: headers(fixture),
		data: { title: `Lane escape ${Date.now()}`, content: '', fields: JSON.stringify({ status: 'open' }) }
	});
	expect(created.ok(), await created.text()).toBe(true);
	const { slug } = (await created.json()) as { slug: string };
	await browserLogin(page);
	await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}/tasks?view=board`);
	// The seeded item's lane: an empty one offers no Tag all.
	const trigger = page.getByRole('button', { name: 'Open lane actions' });
	const menu = page.locator('.lane-menu');
	for (const from of ['body', 'trigger'] as const) {
		await trigger.tap();
		await expect(menu).toBeVisible();
		await pressEscape(page, from, trigger);
		await expect(menu).toHaveCount(0);
		await expect(trigger).toBeFocused();
	}
	await trigger.tap();
	await page.getByRole('menuitem', { name: /Tag all/ }).tap();
	await menu.locator('input').focus();
	await page.keyboard.press('Escape');
	await expect(menu).toHaveCount(0);

	// On a wide touch screen the item docks beside the board.
	await page.setViewportSize({ width: 1280, height: 800 });
	await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}/tasks?view=board&item=${slug}`);
	const pane = page.locator('.item-pane');
	await expect(pane).toBeVisible();
	await trigger.tap();
	await expect(menu).toBeVisible();
	await pressEscape(page, 'body', trigger);
	await expect(menu).toHaveCount(0);
	await expect(pane).toBeVisible();
	await expect(page).toHaveURL(/item=/);
});

test('Escape closes the relation filter picker', async ({ page, fixture, request }) => {
	const api = `/api/v1/workspaces/${fixture.workspaceSlug}/collections`;
	const stamp = Date.now();
	const create = async (name: string) => {
		const res = await request.post(api, { headers: headers(fixture), data: { name } });
		expect(res.ok(), await res.text()).toBe(true);
		return (await res.json()) as { slug: string };
	};
	const colors = await create(`Shades ${stamp}`);
	const cars = await create(`Vans ${stamp}`);
	try {
		const schema = JSON.stringify({ fields: [{ key: 'shade', label: 'Shade', type: 'relation', collection: colors.slug }] });
		const patched = await request.patch(`${api}/${cars.slug}`, { headers: headers(fixture), data: { schema } });
		expect(patched.ok(), await patched.text()).toBe(true);
		const item = await request.post(`${api}/${cars.slug}/items`, { headers: headers(fixture), data: { title: 'Van', content: '', fields: '{}' } });
		expect(item.ok(), await item.text()).toBe(true);

		await browserLogin(page);
		await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}/${cars.slug}?view=list`);
		await page.getByRole('button', { name: 'Toggle filters' }).tap();
		const trigger = page.locator('.relation-filter-trigger');
		const picker = page.locator('.relation-filter-picker');
		for (const from of ['body', 'trigger'] as const) {
			await trigger.tap();
			await expect(picker).toBeVisible();
			await pressEscape(page, from, trigger);
			await expect(picker).toHaveCount(0);
			await expect(trigger).toBeFocused();
		}
		await trigger.tap();
		await picker.locator('input').fill('red');
		await page.keyboard.press('Escape');
		await expect(picker.locator('input')).toHaveValue('');
		await page.keyboard.press('Escape');
		await expect(picker).toHaveCount(0);
		await expect(trigger).toBeFocused();
	} finally {
		for (const { slug } of [cars, colors]) await request.delete(`${api}/${slug}`, { headers: headers(fixture) }).catch(() => {});
	}
});

test('the theme follows the system until one is picked', async ({ page, fixture }) => {
	await page.emulateMedia({ colorScheme: 'light' });
	await browserLogin(page);
	await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}`);
	await page.getByRole('button', { name: 'Account', exact: true }).tap();
	const row = page.getByRole('button', { name: 'Dark mode' });
	const pill = row.locator('.toggle');
	await expect(pill).not.toHaveClass(/\bon\b/);
	expect(await shownTheme(page)).toBe('light');

	await page.emulateMedia({ colorScheme: 'dark' });
	await expect.poll(() => shownTheme(page)).toBe('dark');
	await expect(pill).toHaveClass(/\bon\b/);
	expect(await page.locator('html').getAttribute('data-theme')).toBeNull();

	await row.tap();
	await expect.poll(() => shownTheme(page)).toBe('light');
	await page.emulateMedia({ colorScheme: 'light' });
	await page.emulateMedia({ colorScheme: 'dark' });
	expect(await shownTheme(page), 'a picked theme stays').toBe('light');
});

test('touch devices keep the native scrollbar', async ({ page }) => {
	await page.goto('/login');
	const width = await page.evaluate(() => getComputedStyle(document.documentElement, '::-webkit-scrollbar').width);
	expect(width).toBe('auto');
});
