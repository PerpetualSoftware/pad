import type { Locator } from '@playwright/test';
import { test, expect } from './fixtures';
import { browserLogin } from './lib/collab-helpers';
import { CdpTouch, deleteCollection } from './lib/attachment-viewer';

/**
 * BUG-5312: with a menu open on a phone, a tap outside it only closes the menu. It used
 * to go on to whatever was under the finger. Real touch through CDP: only the browser
 * turns a lifted finger into the click this is about.
 */
for (const view of ['list', 'board'] as const) {
	test(`a tap outside a card's menu only closes it, the next one works (${view})`, async ({ page, fixture, request }, testInfo) => {
		test.skip(testInfo.project.name !== 'mobile-chromium', 'needs a touch device');
		const headers = { Authorization: `Bearer ${fixture.apiToken}`, 'Content-Type': 'application/json' };
		const stamp = Date.now();
		const made = await request.post(`/api/v1/workspaces/${fixture.workspaceSlug}/collections`, {
			headers,
			data: {
				name: `Tap ${view} ${stamp}`,
				prefix: `T${view[0].toUpperCase()}${String(stamp).slice(-4)}`,
				schema: JSON.stringify({ fields: [{ key: 'status', label: 'Status', type: 'select', options: ['open', 'done'], default: 'open' }] })
			}
		});
		expect(made.ok(), await made.text()).toBeTruthy();
		const { slug } = (await made.json()) as { slug: string };
		try {
			// The held card comes first and its menu opens over the ones below it, so the far
			// card is clear of the menu, and still on the screen.
			for (const name of ['Far card', 'Card 4', 'Card 3', 'Card 2', 'Held card']) {
				const item = await request.post(`/api/v1/workspaces/${fixture.workspaceSlug}/collections/${slug}/items`, {
					headers,
					data: { title: name, fields: JSON.stringify({ status: 'open' }), content: '' }
				});
				expect(item.ok(), await item.text()).toBeTruthy();
			}
			await browserLogin(page);
			await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}/${slug}?view=${view}`);
			const card = (name: string) => page.locator('.item-card', { has: page.locator('.card-link', { hasText: name }) });
			await expect(card('Held card')).toBeVisible();
			await expect(card('Far card')).toBeVisible();
			const at = page.url();
			const menus = page.getByRole('menu');
			const touch = await CdpTouch.attach(page);
			/** A point on the card that opens it: near the title's end, clear of the chips. */
			const spot = async (name: string) => {
				const box = (await card(name).locator('.card-link').boundingBox())!;
				return [box.x + box.width - 4, box.y + box.height / 2] as const;
			};
			const middle = async (el: Locator) => {
				const box = (await el.boundingBox())!;
				return [box.x + box.width / 2, box.y + box.height / 2] as const;
			};
			/** What a finger at the point lands on: the first of these that holds it. */
			const under = ([x, y]: readonly [number, number]) =>
				page.evaluate(
					([px, py]) => document.elementFromPoint(px, py)?.closest('[role="menu"], .item-card, header, nav.bottom-nav')?.className ?? 'nothing',
					[x, y]
				);
			const hold = async () => {
				await touch.down(1, ...(await spot('Held card')));
				await expect(page.getByRole('menu', { name: 'Actions for Held card' })).toBeVisible();
				await touch.lift(1);
				await page.waitForTimeout(400);
				await expect(menus).toHaveCount(1);
			};
			const targets = [
				['the same card', 'item-card', () => spot('Held card')],
				['another card', 'item-card', () => spot('Far card')],
				["another card's menu button", 'item-card', () => middle(card('Far card').getByRole('button', { name: /^Actions for/ }))],
				['the header', 'context-bar', () => middle(page.getByRole('button', { name: 'Account', exact: true }))],
				['the bottom bar', 'bottom-nav', () => middle(page.locator('nav.bottom-nav').getByText('Recent', { exact: true }))]
			] as const;
			for (const [name, surface, point] of targets) {
				await test.step(name, async () => {
					await hold();
					const [x, y] = await point();
					expect(await under([x, y])).toContain(surface);
					await touch.tap(x, y);
					await expect(menus).toHaveCount(0);
					// Longer than a click, a navigation or a sheet takes to show.
					await page.waitForTimeout(500);
					expect(page.url()).toBe(at);
					await expect(menus).toHaveCount(0);
					await expect(page.locator('.ds-panel, .bs-sheet')).toHaveCount(0);
				});
			}
			const far = await spot('Far card');
			expect(await under(far)).toContain('item-card');
			await touch.tap(...far);
			await expect.poll(() => page.url()).not.toBe(at);
		} finally {
			await deleteCollection(fixture, request, slug);
		}
	});
}
