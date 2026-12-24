import type { APIRequestContext, Locator, Page } from '@playwright/test';
import { test, expect } from './fixtures';
import type { SuiteFixture } from './fixtures';
import { browserLogin } from './lib/collab-helpers';
import { CdpTouch, authJson, deleteCollection } from './lib/attachment-viewer';

/**
 * BUG-5324: on a phone, a tap on the lower half of a card's title opened the Status or
 * Priority menu, because the chips' touch areas reached up over the title. The whole
 * title opens the card, and the chips stay easy to hit from below.
 */
const CARDS = [
	{ name: 'one-line title', title: 'A title over both chips', lines: 1, tags: [] },
	// Two words that each fit on a line and never share one, so any font gives two lines
	// and the second one is over both chips.
	{ name: 'two-line title', title: 'Counterrevolutionaries counterdemonstrations', lines: 2, tags: [] },
	{ name: 'card with tags', title: 'A tagged card, both chips', lines: 1, tags: ['alpha', 'beta'] }
];
const CHIPS = ['Status', 'Priority'] as const;

async function seed(request: APIRequestContext, fixture: SuiteFixture, view: string): Promise<string> {
	const stamp = `${Date.now()}${Math.floor(Math.random() * 1000)}`;
	const made = await request.post(`/api/v1/workspaces/${fixture.workspaceSlug}/collections`, {
		headers: authJson(fixture),
		data: {
			name: `Title tap ${view} ${stamp}`,
			prefix: `Q${stamp.slice(-5)}`,
			schema: JSON.stringify({
				fields: [
					{ key: 'status', label: 'Status', type: 'select', options: ['open', 'done'], default: 'open', terminal_options: ['done'] },
					{ key: 'priority', label: 'Priority', type: 'select', options: ['low', 'medium', 'high'] }
				]
			})
		}
	});
	expect(made.ok(), await made.text()).toBeTruthy();
	const { slug } = (await made.json()) as { slug: string };
	for (const { title, tags } of CARDS) {
		const item = await request.post(`/api/v1/workspaces/${fixture.workspaceSlug}/collections/${slug}/items`, {
			headers: authJson(fixture),
			data: { title, fields: JSON.stringify({ status: 'open', priority: 'medium' }), tags: JSON.stringify(tags), content: '' }
		});
		expect(item.ok(), await item.text()).toBeTruthy();
	}
	return slug;
}

const cardOf = (page: Page, title: string) =>
	page.locator('.item-card', { has: page.locator('.card-link', { hasText: title }) });
const chipOf = (card: Locator, kind: string) => card.locator(`.card-meta button[title="Change ${kind.toLowerCase()}"]`);

/** The text's line boxes, top to bottom. */
const textLines = (card: Locator) =>
	card.locator('.card-link').evaluate((el) =>
		[...el.getClientRects()].map((r) => ({ left: r.left, right: r.right, bottom: r.bottom }))
	);

/** The point is on the screen and on this card: no header, bar or sheet is over it. */
async function expectOnCard(card: Locator, x: number, y: number) {
	const onCard = await card.evaluate(
		(el, [px, py]) =>
			px >= 0 && py >= 0 && px < innerWidth && py < innerHeight && el.contains(document.elementFromPoint(px, py)),
		[x, y]
	);
	expect(onCard, `(${x}, ${y}) is on the screen and on the card`).toBe(true);
}

for (const view of ['list', 'board'] as const) {
	test.describe(`BUG-5324 (${view})`, () => {
		let slug = '';

		test.beforeEach(async ({ page, fixture, request }, testInfo) => {
			test.skip(testInfo.project.name !== 'mobile-chromium', 'phone width, with real touch');
			test.slow();
			slug = await seed(request, fixture, view);
			await browserLogin(page);
		});

		test.afterEach(async ({ fixture, request }) => {
			if (slug) await deleteCollection(fixture, request, slug);
			slug = '';
		});

		const open = async (page: Page, fixture: SuiteFixture, title: string) => {
			await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}/${slug}?view=${view}`);
			const card = cardOf(page, title);
			// A full page load, which can take longer than 5s on a busy machine.
			await expect(card).toBeVisible({ timeout: 20_000 });
			await card.evaluate((el) => el.scrollIntoView({ block: 'center' }));
			return card;
		};

		test('no point of the title lands on the chip row', async ({ page, fixture }) => {
			for (const { name, title, lines } of CARDS) {
				const card = await open(page, fixture, title);
				expect(await textLines(card), `${name}: lines of text`).toHaveLength(lines);
				for (const compact of [false, true]) {
					const { points, bad } = await card.evaluate((el, on) => {
						el.classList.toggle('compact', on);
						const box = el.querySelector('.card-title')!.getBoundingClientRect();
						const bad: string[] = [];
						let points = 0;
						const rows = [box.bottom - 0.1];
						for (let y = box.top + 0.5; y < box.bottom; y += 2) rows.push(y);
						for (const y of rows) {
							for (let x = box.left + 0.5; x < box.right; x += 2) {
								points++;
								const hit = document.elementFromPoint(x, y);
								if (!hit || !el.contains(hit) || hit.closest('.card-meta')) {
									bad.push(`${Math.round(x - box.left)},${Math.round(y - box.top)} on ${hit?.className ?? 'nothing'}`);
								}
							}
						}
						return { points, bad };
					}, compact);
					expect(points).toBeGreaterThan(500);
					expect.soft(bad.length, `${name}, compact ${compact}: ${bad[0]} ... ${bad.at(-1)}`).toBe(0);
				}
			}
		});

		test('a touch at the bottom of the title, above a chip, opens the item', async ({ page, fixture }) => {
			const touch = await CdpTouch.attach(page);
			for (const { name, title } of CARDS) {
				for (const kind of CHIPS) {
					await test.step(`${name}, above ${kind}`, async () => {
						const card = await open(page, fixture, title);
						const chip = (await chipOf(card, kind).boundingBox())!;
						const text = (await textLines(card)).at(-1)!;
						const [x, y] = [chip.x + chip.width / 2, text.bottom - 2];
						expect(x, 'the text is above the chip').toBeGreaterThan(text.left);
						expect(x, 'the text is above the chip').toBeLessThan(text.right);
						await expectOnCard(card, x, y);
						const at = page.url();
						await touch.tap(x, y);
						await expect.configure({ soft: true }).poll(() => page.url(), 'the item opens').not.toBe(at);
						await expect.soft(page.getByRole('dialog', { name: kind }), 'no menu opens').toHaveCount(0);
					});
				}
			}
		});

		test('a touch on a chip, or just below it, opens its menu', async ({ page, fixture }) => {
			const touch = await CdpTouch.attach(page);
			for (const { name, title } of CARDS) {
				for (const kind of CHIPS) {
					for (const below of [false, true]) {
						await test.step(`${name}, ${below ? '6px below' : 'on'} ${kind}`, async () => {
							const card = await open(page, fixture, title);
							const chip = (await chipOf(card, kind).boundingBox())!;
							const [x, y] = [chip.x + chip.width / 2, chip.y + (below ? chip.height + 6 : chip.height / 2)];
							await expectOnCard(card, x, y);
							const at = page.url();
							await touch.tap(x, y);
							await expect.soft(page.getByRole('dialog', { name: kind }), 'the menu opens').toBeVisible();
							expect.soft(page.url(), 'the item does not open').toBe(at);
						});
					}
				}
			}
		});
	});
}
