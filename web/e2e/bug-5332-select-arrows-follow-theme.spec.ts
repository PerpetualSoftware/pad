import { test, expect } from './fixtures';
import { browserLogin, seedDoc } from './lib/collab-helpers';

// The browser draws a select's arrows from `color-scheme`, not from `color`.
// Without it the iPhone draws near-black arrows on the dark theme.
test('BUG-5332: select boxes in the copy window follow the theme, also when it changes while open', async ({ page, fixture, request }, testInfo) => {
	const doc = await seedDoc(fixture, request, `Select arrows ${testInfo.project.name} ${Date.now()}`);
	await page.emulateMedia({ colorScheme: 'dark' });
	await browserLogin(page);
	await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}/docs/${doc.slug}`);
	await page.getByRole('button', { name: 'More item actions' }).first().click();
	await page.getByRole('menuitem', { name: 'Copy or move to workspace…' }).click();
	const dialog = page.getByRole('dialog', { name: /^Copy or move / });
	const boxes = [dialog.getByLabel('Workspace', { exact: true }), dialog.getByLabel('Collection', { exact: true })];

	const follows = async (scheme: 'dark' | 'light', shot: string) => {
		for (const box of boxes) await expect(box).toHaveCSS('color-scheme', scheme);
		await page.screenshot({ path: testInfo.outputPath(`${shot}.png`) });
	};
	const force = (theme: string) => page.evaluate((t) => document.documentElement.setAttribute('data-theme', t), theme);

	await follows('dark', 'system-dark');
	await page.emulateMedia({ colorScheme: 'light' });
	await follows('light', 'system-light');
	// A theme chosen in the app wins over the system's.
	await force('dark');
	await follows('dark', 'chosen-dark');
	await page.emulateMedia({ colorScheme: 'dark' });
	await force('light');
	await follows('light', 'chosen-light');
});
