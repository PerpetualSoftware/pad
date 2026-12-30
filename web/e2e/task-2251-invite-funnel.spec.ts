import { expect, test } from '@playwright/test';
import { request, type Browser } from '@playwright/test';
import { suiteFixture } from './fixtures';
import { browserLogin } from './lib/collab-helpers';

/**
 * TASK-2251: the invitation link's funnel does not leak.
 *  - An unknown code says the link is invalid, instead of offering a signup
 *    that can only fail at the end.
 *  - A signed-out invitee is told WHICH workspace invited them.
 *  - An accept refused for the wrong account leads to a sign-in as the invitee,
 *    on this invitation, in the same tab (TASK-5433).
 */

const PASSWORD = 'correct-horse-battery-staple-2251';

async function signedOut(browser: Browser) {
	const { baseURL } = suiteFixture();
	return browser.newContext({ baseURL, storageState: { cookies: [], origins: [] } });
}

/** A workspace, an invitee account, and a pending invitation for it. */
async function seed(tag: string) {
	const fixture = suiteFixture();
	const admin = await request.newContext({
		baseURL: fixture.baseURL,
		extraHTTPHeaders: { Authorization: `Bearer ${fixture.adminSessionToken}` }
	});
	const ws = await admin.post('/api/v1/workspaces', { data: { name: `Funnel ${tag}` } });
	expect(ws.ok(), await ws.text()).toBe(true);
	const { slug, name } = (await ws.json()) as { slug: string; name: string };
	const email = `funnel${tag}@example.com`;
	const reg = await admin.post('/api/v1/auth/register', {
		data: { email, username: `funnel${tag}`, name: `Funnel ${tag}`, password: PASSWORD }
	});
	expect(reg.ok(), await reg.text()).toBe(true);
	const inv = await admin.post(`/api/v1/workspaces/${slug}/members/invite`, { data: { email, role: 'editor' } });
	expect(inv.ok(), await inv.text()).toBe(true);
	const { code } = (await inv.json()) as { code: string };
	return {
		slug,
		name,
		email,
		code,
		cleanup: async () => {
			await admin.delete(`/api/v1/workspaces/${slug}`);
			await admin.dispose();
		}
	};
}

test.describe('invitation funnel (TASK-2251)', () => {
	test.beforeEach(({}, testInfo) => {
		test.skip(testInfo.project.name !== 'desktop-chromium', 'one browser is enough');
	});

	test('an unknown code says the link is invalid, with no signup form', async ({ browser }) => {
		const context = await signedOut(browser);
		try {
			const page = await context.newPage();
			await page.goto('/join/not-a-real-invitation-code-2251');
			await expect(page.getByTestId('join-invalid')).toContainText('invalid or has expired');
			await expect(page.locator('form')).toHaveCount(0);
			await expect(page.getByLabel('Password', { exact: true })).toHaveCount(0);
		} finally {
			await context.close();
		}
	});

	test('a signed-out invitee is told which workspace invited them', async ({ browser }) => {
		const tag = `${Date.now()}${Math.floor(Math.random() * 1e6)}`;
		const world = await seed(tag);
		const context = await signedOut(browser);
		try {
			const page = await context.newPage();
			await page.goto(`/join/${world.code}`);
			await expect(page.getByText(`You've been invited to ${world.name}`)).toBeVisible();
		} finally {
			await context.close();
			await world.cleanup();
		}
	});

	test('a refused accept offers a switch, and the invitee joins in the same tab', async ({ browser }) => {
		const tag = `${Date.now()}${Math.floor(Math.random() * 1e6)}`;
		const world = await seed(tag);
		// Signed in as the ADMIN, who is not the invited address: the accept is
		// refused, and the page offers to switch account.
		const context = await signedOut(browser);
		try {
			const page = await context.newPage();
			await browserLogin(page);
			await page.goto(`/join/${world.code}`);
			await page.getByTestId('join-accept').click();
			await expect(page.getByText('This invitation is for a different account.')).toBeVisible();
			await expect(page.getByText(`Invited: ${world.email}`)).toBeVisible();
			await page.getByTestId('join-switch-account').click();

			// Still on the invitation, with its own sign-in form for the invitee.
			const address = page.getByLabel('Email', { exact: true });
			await expect(address).toHaveValue(world.email);
			await expect(address).toHaveAttribute('readonly', '');
			await expect(page).toHaveURL(new RegExp(`/join/${world.code}$`));
			await page.getByLabel('Password', { exact: true }).fill(PASSWORD);
			await page.getByRole('button', { name: 'Sign in', exact: true }).click();

			await expect(page.getByText(`Signed in as ${world.email}`)).toBeVisible();
			await page.getByTestId('join-accept').click();
			await expect(page).toHaveURL(new RegExp(`/${world.slug}(\\?.*)?$`));
		} finally {
			await context.close();
			await world.cleanup();
		}
	});
});
