import { test, expect } from './fixtures';
import { authJson, createDoc, createWorkspace, deleteWorkspace } from './lib/attachment-viewer';

test('a clipped mention opens links by pointer and reveals them on Tab', async ({
	page, fixture, request, isMobile
}) => {
	const { slug: ws } = await createWorkspace(fixture, request, 'Needs preview');
	try {
		const title = `Preview links ${Date.now()}`;
		const doc = await createDoc(fixture, request, ws, title);
		// A human self-mention is already answered. An agent can ask its user.
		const comment = await request.post(`/api/v1/workspaces/${ws}/items/${doc.slug}/comments`, {
			headers: { ...authJson(fixture), 'X-Pad-Agent': 'Reviewer' },
			data: {
				body: '[Background](/)\n\n' + 'Earlier notes.\n\n'.repeat(5) +
					`@${fixture.adminUsername} [Review agenda](/agenda)\n\n` + 'More notes.\n\n'.repeat(6)
			}
		});
		expect(comment.ok(), await comment.text()).toBeTruthy();

		await page.goto('/needs');
		const row = page.getByTestId('needs-row').filter({ hasText: title });
		await row.getByRole('button', { name: /Show context/ }).click();
		const background = row.getByRole('link', { name: 'Background' });
		const agenda = row.getByRole('link', { name: 'Review agenda' });
		const showAll = row.getByRole('button', { name: 'Show all' });
		await expect(showAll).toBeVisible();
		await showAll.scrollIntoViewIfNeeded();
		await expect(background).not.toBeInViewport();
		await expect(agenda).toBeInViewport();

		await row.getByRole('link', { name: 'Open comment' }).focus();
		await page.keyboard.press('Tab');
		await expect(background).toBeFocused();
		await expect(background).toBeInViewport();
		await page.keyboard.press('Tab');
		await expect(agenda).toBeFocused();
		await expect(agenda).toBeInViewport();

		await row.getByRole('button', { name: 'Show less' }).click();
		await expect(showAll).toBeVisible();
		await expect(row.locator('.clipped')).toHaveJSProperty('scrollTop', 0);
		await expect(background).not.toBeInViewport();
		await expect(agenda).toBeInViewport();
		if (isMobile) {
			await agenda.tap();
		} else {
			const box = (await agenda.boundingBox())!;
			await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
			await page.mouse.down();
			await page.mouse.up();
		}
		await expect(page).toHaveURL('/agenda');
	} finally {
		await deleteWorkspace(fixture, request, ws);
	}
});
