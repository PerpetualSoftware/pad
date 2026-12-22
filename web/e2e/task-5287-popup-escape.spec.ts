import type { Page } from '@playwright/test';
import { test, expect, type SuiteFixture } from './fixtures';
import { browserLogin, seedDoc } from './lib/collab-helpers';

/**
 * TASK-5287: one Escape closes a popup wherever focus is, and only it. The
 * Android app turns Back into one Escape, usually with focus on the page body.
 */

const workspace = (fixture: SuiteFixture) => `/${fixture.adminUsername}/${fixture.workspaceSlug}`;

async function escapeFromBody(page: Page) {
	await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
	await expect(page.locator('body')).toBeFocused();
	await page.keyboard.press('Escape');
}

/** A real touch from the left edge, which opens the drawer inside a workspace. */
async function swipeDrawerOpen(page: Page) {
	const cdp = await page.context().newCDPSession(page);
	await cdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x: 5, y: 500 }] });
	for (const x of [20, 40, 60, 90]) {
		await cdp.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: [{ x, y: 500 }] });
	}
	await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
}

test.describe('on a phone', () => {
	test.beforeEach(({}, testInfo) => {
		test.skip(testInfo.project.name !== 'mobile-chromium', 'a phone case');
	});

	test('Escape closes the drawer, after a panel opened from it', async ({ page, fixture }) => {
		await browserLogin(page);
		await page.goto(`${workspace(fixture)}/tasks`);
		await expect(page.getByRole('button', { name: 'Toggle filters' })).toBeVisible();
		const drawer = page.locator('aside.sidebar');
		await expect(drawer).toHaveAttribute('inert', '');
		const url = page.url();

		await swipeDrawerOpen(page);
		await expect(drawer).not.toHaveAttribute('inert', '');
		await escapeFromBody(page);
		await expect(drawer).toHaveAttribute('inert', '');

		await swipeDrawerOpen(page);
		await page.getByRole('button', { name: 'Notification history' }).tap();
		const panel = page.locator('.panel[role="dialog"]');
		await expect(panel).toBeVisible();
		await escapeFromBody(page);
		await expect(panel).toHaveCount(0);
		await expect(drawer).not.toHaveClass(/collapsed/);
		await escapeFromBody(page);
		await expect(drawer).toHaveClass(/collapsed/);
		expect(page.url()).toBe(url);
	});

	test('Escape closes the chat sheet over a drawer, then the drawer', async ({ page, fixture }) => {
		await browserLogin(page);
		await page.goto(`${workspace(fixture)}/tasks`);
		await page.locator('[data-chat-slot]').tap();
		const sheet = page.locator('.ds-panel');
		await expect(sheet).toBeVisible();
		await swipeDrawerOpen(page);
		const drawer = page.locator('aside.sidebar');
		await expect(drawer).not.toHaveClass(/collapsed/);
		await escapeFromBody(page);
		await expect(sheet).toHaveCount(0);
		await expect(drawer).not.toHaveClass(/collapsed/);
		await escapeFromBody(page);
		await expect(drawer).toHaveClass(/collapsed/);
	});

	test('Escape closes the block menu, and the item stays open', async ({ page, fixture, request }) => {
		const { slug } = await seedDoc(fixture, request, 'Block menu escape');
		await browserLogin(page);
		await page.goto(`${workspace(fixture)}/docs?item=${slug}`);
		const editor = page.locator('.item-pane .editor-content .ProseMirror');
		await expect(editor).toHaveAttribute('contenteditable', 'true', { timeout: 20_000 });
		await editor.tap();
		await page.keyboard.type('A block');
		// The handle shows at the block that is tapped.
		await editor.locator('p').first().tap();
		await page.locator('.item-pane .block-drag-handle').tap();
		const menu = page.locator('.block-context-menu');
		await expect(menu).toBeVisible();
		await escapeFromBody(page);
		await expect(menu).toBeHidden();
		await expect(editor).not.toBeFocused();
		await expect(page.locator('.item-pane')).toBeVisible();
		await expect(page).toHaveURL(/item=/);
	});
});

test.describe('on a desktop', () => {
	test.beforeEach(({}, testInfo) => {
		test.skip(testInfo.project.name !== 'desktop-chromium', 'a desktop case');
	});

	test('Escape closes the user menu on a page that does not run the stack', async ({ page }) => {
		await browserLogin(page);
		await page.goto('/settings/account');
		const trigger = page.getByRole('button', { name: 'User menu' });
		const menu = page.getByRole('menu', { name: 'User menu' });
		for (const from of ['body', 'trigger'] as const) {
			await trigger.click();
			await expect(menu.getByRole('menuitem').first()).toBeFocused();
			if (from === 'trigger') {
				await trigger.focus();
				await page.keyboard.press('Escape');
			} else {
				await escapeFromBody(page);
			}
			await expect(menu).toHaveCount(0);
			await expect(trigger).toBeFocused();
		}
	});

	test('Escape closes the emoji dropdown, and the dialog around it stays', async ({ page, fixture }) => {
		await browserLogin(page);
		await page.goto(`${workspace(fixture)}/tasks`);
		await page.getByTitle('New collection').click();
		const dialog = page.getByRole('dialog', { name: 'New Collection', exact: true });
		await dialog.getByRole('button', { name: /Blank/ }).click();
		const trigger = dialog.locator('.emoji-picker-button .trigger').first();
		const dropdown = page.locator('.epb-dropdown');
		await trigger.click();
		await expect(dropdown).toBeVisible();
		await escapeFromBody(page);
		await expect(dropdown).toHaveCount(0);
		await expect(dialog).toBeVisible();
		await expect(trigger).toBeFocused();

		await trigger.click();
		await expect(dropdown).toBeVisible();
		for (let i = 0; i < 4; i++) await page.keyboard.down('Escape');
		await page.keyboard.up('Escape');
		await expect(dropdown).toHaveCount(0);
		await expect(dialog, 'a held key stops at the first layer').toBeVisible();

		await page.keyboard.press('Escape');
		await expect(dialog).toHaveCount(0);
	});
});
