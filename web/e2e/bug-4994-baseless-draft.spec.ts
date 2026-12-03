import { test, expect } from './fixtures';
import { browserLogin, SYNCED_BADGE_SELECTOR, SYNC_TIMEOUT } from './lib/collab-helpers';
import { authJson } from './lib/attachment-viewer';

/**
 * BUG-4994: base-less kept drafts and one-shot kept drafts (baseStale + patchOnly)
 * must never silently overwrite the body on restore.
 */
test.describe('BUG-4994: base-less and one-shot kept draft restore safety', () => {
	test.setTimeout(120_000);
	test.beforeEach(({}, testInfo) => {
		test.skip(testInfo.project.name !== 'desktop-chromium', 'one project is enough for a client-side draft notice');
	});

	async function setupDoc(
		fixture: import('./fixtures').SuiteFixture,
		request: import('@playwright/test').APIRequestContext,
		title: string,
		content: string,
	) {
		const headers = authJson(fixture as never);
		const created = await request.post(`/api/v1/workspaces/${fixture.workspaceSlug}/collections/docs/items`, {
			headers,
			data: { title, content },
		});
		expect(created.ok(), await created.text()).toBeTruthy();
		const doc = (await created.json()) as { id: string; ref: string; seq: number };
		const me = (await (await request.get('/api/v1/auth/me', { headers })).json()) as { id: string };
		const key = `pad:refused-raw-draft:${me.id}:${doc.id}`;
		const url = `/${fixture.adminUsername}/${fixture.workspaceSlug}/docs?item=${doc.ref}`;
		const read = async () =>
			(await (
				await request.get(`/api/v1/workspaces/${fixture.workspaceSlug}/items/${doc.id}`, { headers })
			).json()) as { content: string; seq: number };
		return { headers, doc, key, url, read };
	}

	test('(a) base-less draft after body changed via API: may-replace warning shows, Copy leads, nothing written on open', async ({
		browser,
		fixture,
		request,
	}) => {
		const { headers, doc, key, url, read } = await setupDoc(
			fixture,
			request,
			`BUG-4994 baseless ${Date.now()}`,
			'Original server body.',
		);

		// Another writer changes the body via the API.
		const updatedBody = 'Newer body written via API.';
		const patchRes = await request.patch(`/api/v1/workspaces/${fixture.workspaceSlug}/items/${doc.id}`, {
			headers,
			data: { content: updatedBody },
		});
		expect(patchRes.ok(), await patchRes.text()).toBeTruthy();

		// Seed a base-less draft in localStorage before opening the item.
		const draftText = 'Unsaved base-less draft text.';
		const ctx = await browser.newContext();
		await ctx.addInitScript(
			([k, v]) => localStorage.setItem(k, v),
			[key, JSON.stringify({ markdown: draftText, savedAt: Date.now() })] as const,
		);
		const page = await ctx.newPage();

		const writeRequests: string[] = [];
		await page.route(`**/api/v1/workspaces/${fixture.workspaceSlug}/items/${doc.id}*`, (route) => {
			const method = route.request().method();
			if (method === 'PATCH' || method === 'PUT') writeRequests.push(method);
			return route.continue();
		});

		await browserLogin(page);
		await page.goto(url);
		await expect(page.locator(SYNCED_BADGE_SELECTOR)).toBeVisible({ timeout: SYNC_TIMEOUT });

		const notice = page.getByTestId('refused-raw-draft');
		await expect(notice).toBeVisible({ timeout: SYNC_TIMEOUT });
		await expect(notice).toContainText('Restoring replaces the whole item and may replace changes made elsewhere.');

		// Copy is the leading button ahead of Restore.
		const buttonTexts = await notice.locator('button').allInnerTexts();
		const trimmed = buttonTexts.map((t) => t.trim());
		expect(trimmed.indexOf('Copy it')).toBe(0);
		expect(trimmed.indexOf('Restore it')).toBe(1);

		// Nothing was written on open, and the server body is untouched.
		expect(writeRequests).toEqual([]);
		expect((await read()).content).toBe(updatedBody);

		await ctx.close();
	});

	test('(b) one-shot (baseStale + patchOnly) draft at a lower seq than the item: only Copy is offered, no Restore', async ({
		browser,
		fixture,
		request,
	}) => {
		const { headers, doc, key, url } = await setupDoc(
			fixture,
			request,
			`BUG-4994 oneshot stale ${Date.now()}`,
			'Base body at older seq.',
		);
		const baseSeq = doc.seq;

		// Advance the item on the server so item.seq > baseSeq.
		const patchRes = await request.patch(`/api/v1/workspaces/${fixture.workspaceSlug}/items/${doc.id}`, {
			headers,
			data: { content: 'Server body moved ahead.' },
		});
		expect(patchRes.ok(), await patchRes.text()).toBeTruthy();

		// Seed a one-shot draft recorded at the lower baseSeq.
		const ctx = await browser.newContext();
		await ctx.addInitScript(
			([k, v]) => localStorage.setItem(k, v),
			[
				key,
				JSON.stringify({
					markdown: 'One-shot draft from older seq.',
					savedAt: Date.now(),
					baseSeq,
					baseBody: 'Base body at older seq.',
					baseStale: true,
					patchOnly: true,
				}),
			] as const,
		);
		const page = await ctx.newPage();

		await browserLogin(page);
		await page.goto(url);
		await expect(page.locator(SYNCED_BADGE_SELECTOR)).toBeVisible({ timeout: SYNC_TIMEOUT });

		const notice = page.getByTestId('refused-raw-draft');
		await expect(notice).toBeVisible({ timeout: SYNC_TIMEOUT });
		await expect(notice.getByTestId('refused-raw-draft-stale')).toBeVisible();
		await expect(notice.getByRole('button', { name: 'Copy it' })).toBeVisible();
		await expect(notice.getByRole('button', { name: 'Restore it' })).toHaveCount(0);

		await ctx.close();
	});

	test('(c) one-shot draft at current seq: Restore replaces body and sends expected_seq equal to current seq', async ({
		browser,
		fixture,
		request,
	}) => {
		const { doc, key, url, read } = await setupDoc(
			fixture,
			request,
			`BUG-4994 oneshot equal ${Date.now()}`,
			'Current body at current seq.',
		);
		const currentSeq = doc.seq;
		const draftText = 'Restored one-shot draft body.';

		// Seed a one-shot draft at the item's current seq.
		const ctx = await browser.newContext();
		await ctx.addInitScript(
			([k, v]) => localStorage.setItem(k, v),
			[
				key,
				JSON.stringify({
					markdown: draftText,
					savedAt: Date.now(),
					baseSeq: currentSeq,
					baseBody: 'Current body at current seq.',
					baseStale: true,
					patchOnly: true,
				}),
			] as const,
		);
		const page = await ctx.newPage();

		const interceptedBodies: Array<{ method: string; body: Record<string, unknown> }> = [];
		await page.route(`**/api/v1/workspaces/${fixture.workspaceSlug}/items/${doc.id}*`, (route) => {
			const req = route.request();
			const method = req.method();
			if (method === 'PATCH' || method === 'PUT') {
				const raw = req.postData();
				if (raw) {
					try {
						interceptedBodies.push({ method, body: JSON.parse(raw) as Record<string, unknown> });
					} catch {
						// ignore non-JSON
					}
				}
			}
			return route.continue();
		});

		await browserLogin(page);
		await page.goto(url);
		await expect(page.locator(SYNCED_BADGE_SELECTOR)).toBeVisible({ timeout: SYNC_TIMEOUT });

		const notice = page.getByTestId('refused-raw-draft');
		await expect(notice).toBeVisible({ timeout: SYNC_TIMEOUT });
		await expect(notice).toContainText('Restoring replaces the whole item and may replace changes made elsewhere.');
		await notice.getByRole('button', { name: 'Restore it' }).click();

		// The open editor's own room holds unflushed state, so the first write is
		// refused and the existing confirmation asks before overwriting it.
		const dialog = page.getByRole('dialog', { name: 'Unsaved edits in an open tab' });
		await expect(dialog).toBeVisible({ timeout: 10_000 });
		await dialog.getByRole('button', { name: 'Overwrite them' }).click();

		await expect.poll(async () => (await read()).content, { timeout: SYNC_TIMEOUT }).toBe(draftText);

		// The whole restore is guarded: its first write carries the seq shown and
		// refuses pending edits; only the confirmed retry overwrites them.
		const restores = interceptedBodies.filter((r) => r.body.content === draftText);
		expect(restores.length, 'intercepted restore writes').toBeGreaterThanOrEqual(2);
		expect(restores[0]!.body.expected_seq).toBe(currentSeq);
		expect(restores[0]!.body.refuse_pending_edits).toBe(true);
		expect(restores[1]!.body.overwrite_pending_edits).toBe(true);
		expect(Number(restores[1]!.body.expected_seq)).toBeGreaterThanOrEqual(currentSeq);

		await ctx.close();
	});
});
