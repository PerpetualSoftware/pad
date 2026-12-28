import { type Locator, type Page } from '@playwright/test';
import { test, expect } from './fixtures';
import { browserLogin } from './lib/collab-helpers';

/**
 * BUG-5501: on a phone, the three controls an owner has on another member's
 * row (Manage access, role, Remove) took the whole row, so the name and email
 * shrank to nothing and the access chip was drawn under Manage access.
 */

const MEMBER = {
	user_id: 'bug-5501-member',
	user_name: 'Alexandria Montgomery',
	user_email: 'alexandria.montgomery.longaddress@example.com'
};

interface Box {
	x: number;
	y: number;
	width: number;
	height: number;
}

/** Adds one removable member, restricted to one collection, to the real responses. */
async function addMember(page: Page, workspace: string) {
	await page.route(`**/api/v1/workspaces/${workspace}/members`, async (route) => {
		const response = await route.fetch();
		const body = (await response.json()) as { members: Record<string, unknown>[] };
		body.members.push({ ...body.members[0], ...MEMBER, role: 'editor' });
		await route.fulfill({ response, json: body });
	});
	await page.route(`**/api/v1/workspaces/${workspace}/members/${MEMBER.user_id}/collection-access`, (route) =>
		route.fulfill({ json: { collection_access: 'specific', collection_ids: ['bug-5501-collection'] } })
	);
}

async function boxOf(locator: Locator): Promise<Box> {
	const box = await locator.boundingBox();
	if (!box) throw new Error(`no box for ${locator}`);
	return box;
}

const intersects = (a: Box, b: Box) =>
	a.x < b.x + b.width && b.x < a.x + a.width && a.y < b.y + b.height && b.y < a.y + a.height;

const contains = (outer: Box, inner: Box) =>
	inner.x >= outer.x &&
	inner.y >= outer.y &&
	inner.x + inner.width <= outer.x + outer.width &&
	inner.y + inner.height <= outer.y + outer.height;

test("BUG-5501: a member's name and the access chip stay readable on a phone", async ({ page, fixture }, testInfo) => {
	test.skip(testInfo.project.name !== 'mobile-chromium', 'the controls only crowd the name at phone width');
	await page.setViewportSize({ width: 360, height: 800 });
	await addMember(page, fixture.workspaceSlug);
	await browserLogin(page);
	await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}/settings`);
	await page.getByRole('tab', { name: /Members/ }).click();

	const card = page.locator('.member-row', { hasText: MEMBER.user_email });
	const name = card.getByText(MEMBER.user_name, { exact: true });
	const email = card.getByText(MEMBER.user_email, { exact: true });
	const controls = {
		'Manage access': card.getByRole('button', { name: 'Manage access' }),
		role: card.getByRole('combobox', { name: `Role for ${MEMBER.user_name}` }),
		Remove: card.getByRole('button', { name: 'Remove' })
	};
	await expect(controls.Remove).toBeVisible();

	expect((await boxOf(name)).width, 'width of the name').toBeGreaterThanOrEqual(100);
	for (const [label, control] of Object.entries(controls)) {
		const box = await boxOf(control);
		expect(intersects(await boxOf(name), box), `name overlaps ${label}`).toBe(false);
		expect(intersects(await boxOf(email), box), `email overlaps ${label}`).toBe(false);
	}

	await controls['Manage access'].click();
	const chip = card.getByText('1 collection', { exact: true });
	await expect(chip).toBeVisible();

	const chipBox = await boxOf(chip);
	expect(intersects(chipBox, await boxOf(name)), 'chip overlaps the name').toBe(false);
	expect(intersects(chipBox, await boxOf(email)), 'chip overlaps the email').toBe(false);
	const cardBox = await boxOf(card);
	for (const [label, control] of Object.entries(controls)) {
		const box = await boxOf(control);
		expect(intersects(chipBox, box), `chip overlaps ${label}`).toBe(false);
		expect(contains(cardBox, box), `${label} is inside the card`).toBe(true);
	}
});
