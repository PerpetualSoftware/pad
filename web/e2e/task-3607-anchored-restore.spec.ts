import { test, expect } from './fixtures';
import { browserLogin, SYNCED_BADGE_SELECTOR, SYNC_TIMEOUT } from './lib/collab-helpers';
import { authJson } from './lib/attachment-viewer';

/**
 * TASK-3607: restoring a kept draft after someone else saved the item applies
 * only the draft's own changes (base → draft, anchored on the base's text,
 * through the patch endpoint), so the newer version survives. When the same
 * text changed on both sides, nothing is written: the notice shows the diff
 * and leads with Copy.
 *
 * The draft is seeded as the crash keeper writes it (TASK-3606 proves the
 * keeper), with the base it was edited from. The page holds the item's room,
 * so the patch goes through its patch-capable editor, the path a real
 * restore takes.
 */
const BODY = 'Paragraph one.\n\nParagraph two.\n\nParagraph three.';

type Fixture = { workspaceSlug: string; adminUsername: string };

async function setUp(request: import('@playwright/test').APIRequestContext, fixture: Fixture, title: string, content = BODY) {
	const headers = authJson(fixture as never);
	const created = await request.post(`/api/v1/workspaces/${fixture.workspaceSlug}/collections/docs/items`, {
		headers,
		data: { title, content },
	});
	expect(created.ok(), await created.text()).toBeTruthy();
	const { id, ref } = (await created.json()) as { id: string; ref: string };
	const base = (await (await request.get(`/api/v1/workspaces/${fixture.workspaceSlug}/items/${id}`, { headers })).json()) as {
		content: string;
		seq: number;
	};
	const me = (await (await request.get('/api/v1/auth/me', { headers })).json()) as { id: string };
	return { id, ref, base, key: `pad:refused-raw-draft:${me.id}:${id}`, headers };
}

async function collaboratorWrites(request: import('@playwright/test').APIRequestContext, fixture: Fixture, id: string, headers: Record<string, string>, content: string) {
	const res = await request.patch(`/api/v1/workspaces/${fixture.workspaceSlug}/items/${id}`, { headers, data: { content } });
	expect(res.ok(), await res.text()).toBeTruthy();
}

async function openWithDraft(
	browser: import('@playwright/test').Browser,
	fixture: Fixture,
	ref: string,
	key: string,
	draft: { markdown: string; savedAt: number; baseSeq: number; baseBody: string; baseStale?: true; patchOnly?: true },
) {
	const ctx = await browser.newContext();
	await ctx.addInitScript(([k, v]) => localStorage.setItem(k, v), [key, JSON.stringify(draft)] as const);
	const page = await ctx.newPage();
	await browserLogin(page);
	await page.goto(`/${fixture.adminUsername}/${fixture.workspaceSlug}/docs?item=${ref}`);
	await expect(page.locator(SYNCED_BADGE_SELECTOR)).toBeVisible({ timeout: SYNC_TIMEOUT });
	return { ctx, page };
}

test('a collaborator changed paragraph one, the draft changed paragraph three: Restore keeps both', async ({ browser, fixture, request }, testInfo) => {
	test.skip(testInfo.project.name !== 'desktop-chromium', 'one project is enough for a restore flow');
	test.setTimeout(120_000);
	const { id, ref, base, key, headers } = await setUp(request, fixture, `TASK-3607 both ${Date.now()}`);
	await collaboratorWrites(request, fixture, id, headers, base.content.replace('Paragraph one.', 'Paragraph one, theirs.'));
	const draft = { markdown: base.content.replace('Paragraph three.', 'Paragraph three, mine.'), savedAt: Date.now(), baseSeq: base.seq, baseBody: base.content };

	const { ctx, page } = await openWithDraft(browser, fixture, ref, key, draft);
	const notice = page.getByTestId('refused-raw-draft');
	await expect(notice).toContainText('restoring applies only your changes');
	await notice.getByRole('button', { name: 'Restore it' }).click();

	await expect(page.getByTestId('restored-draft-result')).toContainText('Paragraph three, mine.');
	await expect
		.poll(
			async () => ((await (await request.get(`/api/v1/workspaces/${fixture.workspaceSlug}/items/${id}`, { headers })).json()) as { content: string }).content,
			{ timeout: SYNC_TIMEOUT, message: 'the row holds both versions once the editor flushes' },
		)
		.toMatch(/Paragraph one, theirs\.[\s\S]*Paragraph three, mine\./);
	// Both slots (BUG-3863): the shown draft was held when it was offered.
	await expect.poll(() => page.evaluate((k) => [localStorage.getItem(k), localStorage.getItem(`${k}:held`)], key)).toEqual([null, null]);
	await ctx.close();
});

test('both sides changed the same paragraph: nothing is written and the notice shows the diff with Copy', async ({ browser, fixture, request }, testInfo) => {
	test.skip(testInfo.project.name !== 'desktop-chromium', 'one project is enough for a restore flow');
	test.setTimeout(120_000);
	const { id, ref, base, key, headers } = await setUp(request, fixture, `TASK-3607 overlap ${Date.now()}`);
	const theirs = base.content.replace('Paragraph three.', 'Paragraph three, theirs.');
	await collaboratorWrites(request, fixture, id, headers, theirs);
	const draft = { markdown: base.content.replace('Paragraph three.', 'Paragraph three, mine.'), savedAt: Date.now(), baseSeq: base.seq, baseBody: base.content };

	const { ctx, page } = await openWithDraft(browser, fixture, ref, key, draft);
	const notice = page.getByTestId('refused-raw-draft');
	await notice.getByRole('button', { name: 'Restore it' }).click();

	await expect(notice.getByTestId('refused-raw-draft-conflict')).toBeVisible();
	await expect(notice).toContainText('Paragraph three, mine.');
	await expect(notice.getByRole('button', { name: 'Restore it' })).toHaveCount(0);
	await expect(notice.getByRole('button', { name: 'Copy it' })).toBeVisible();
	const stored = (await (await request.get(`/api/v1/workspaces/${fixture.workspaceSlug}/items/${id}`, { headers })).json()) as { content: string };
	expect(stored.content).toContain('Paragraph three, theirs.');
	expect(stored.content).not.toContain('mine');
	expect(await page.evaluate((k) => localStorage.getItem(`${k}:held`), key), 'the draft is kept, held while it is shown (BUG-3863)').not.toBeNull();
	await ctx.close();
});

// TASK-3856: a draft whose base is flagged stale (a remote update or this tab's
// own send outran it, or no confirmed snapshot) can never patch, so the notice
// says so up front and offers no Restore.
test('a stale-base draft on a changed item says it cannot be applied and offers only Copy', async ({ browser, fixture, request }, testInfo) => {
	test.skip(testInfo.project.name !== 'desktop-chromium', 'one project is enough for a restore flow');
	test.setTimeout(120_000);
	const { id, ref, base, key, headers } = await setUp(request, fixture, `TASK-3856 stale ${Date.now()}`);
	await collaboratorWrites(request, fixture, id, headers, base.content.replace('Paragraph one.', 'Paragraph one, theirs.'));
	const draft = {
		markdown: base.content.replace('Paragraph three.', 'Paragraph three, mine.'),
		savedAt: Date.now(),
		baseSeq: base.seq,
		baseBody: base.content,
		baseStale: true as const,
	};

	const { ctx, page } = await openWithDraft(browser, fixture, ref, key, draft);
	const notice = page.getByTestId('refused-raw-draft');
	await expect(notice.getByTestId('refused-raw-draft-stale')).toContainText("can't be applied by themselves");
	await expect(notice).not.toContainText('restoring applies only your changes');
	await expect(notice.locator('.diff'), 'no diff: its base is the untrusted part').toHaveCount(0);
	await expect(notice).toContainText('may not all have reached the server');
	await expect(notice.getByRole('button', { name: 'Restore it' })).toHaveCount(0);
	await expect(notice.getByRole('button', { name: 'Copy it' })).toBeVisible();
	const stored = (await (await request.get(`/api/v1/workspaces/${fixture.workspaceSlug}/items/${id}`, { headers })).json()) as { content: string };
	expect(stored.content).toContain('Paragraph one, theirs.');
	expect(stored.content).not.toContain('mine');
	expect(await page.evaluate((k) => localStorage.getItem(`${k}:held`), key), 'the draft is kept, held while it is shown (BUG-3863)').not.toBeNull();
	await ctx.close();
});

// TASK-3856: the crash keeper rewrites a draft it kept as stale
// when this tab sends, after the notice may already show it. Restore reads the
// stored draft first: now stale, the notice re-renders without Restore and
// nothing is written.
test('a shown draft rewritten as stale in storage is not patched when Restore is clicked', async ({ browser, fixture, request }, testInfo) => {
	test.skip(testInfo.project.name !== 'desktop-chromium', 'one project is enough for a restore flow');
	test.setTimeout(120_000);
	const { id, ref, base, key, headers } = await setUp(request, fixture, `TASK-3856 flipped ${Date.now()}`);
	await collaboratorWrites(request, fixture, id, headers, base.content.replace('Paragraph one.', 'Paragraph one, theirs.'));
	// Kept by a live keeper in another tab (BUG-3863: stamped with its id).
	const draft = { markdown: base.content.replace('Paragraph three.', 'Paragraph three, mine.'), savedAt: Date.now(), baseSeq: base.seq, baseBody: base.content, keeper: 'k-other-tab' };

	const { ctx, page } = await openWithDraft(browser, fixture, ref, key, draft);
	const notice = page.getByTestId('refused-raw-draft');
	await expect(notice, 'premise: shown as a patch restore').toContainText('restoring applies only your changes');
	// This tab held it (BUG-3863); that keeper's send then flags the held
	// copy stale by its id: same text, same base.
	expect(await page.evaluate((k) => localStorage.getItem(k), key), 'premise: the shown draft was held').toBeNull();
	await page.evaluate(([k, v]) => localStorage.setItem(`${k}:held`, v), [key, JSON.stringify({ ...draft, baseStale: true })] as const);
	await notice.getByRole('button', { name: 'Restore it' }).click();

	await expect(notice.getByTestId('refused-raw-draft-stale')).toBeVisible();
	await expect(notice.getByRole('button', { name: 'Restore it' })).toHaveCount(0);
	await expect(page.getByTestId('restored-draft-result')).toHaveCount(0);
	const stored = (await (await request.get(`/api/v1/workspaces/${fixture.workspaceSlug}/items/${id}`, { headers })).json()) as { content: string };
	expect(stored.content).toContain('Paragraph one, theirs.');
	expect(stored.content).not.toContain('mine');
	expect(await page.evaluate((k) => localStorage.getItem(`${k}:held`), key), 'the draft is kept, held while it is shown (BUG-3863)').not.toBeNull();
	await ctx.close();
});

// TASK-3856 / BUG-3854 legacy-draft pin: a draft stored before BUG-3854 (no
// patchOnly) on an unchanged item still takes the whole-body path, which never
// reads the base, so a stale rewrite of the shown draft does not stop it: the
// first click sends the restore. (With the editor open the server may refuse it
// over pending edits and ask first; that flow is the existing one and is not
// what this pins.)
test('a shown draft rewritten as stale on an unchanged item is sent whole on the first click', async ({ browser, fixture, request }, testInfo) => {
	test.skip(testInfo.project.name !== 'desktop-chromium', 'one project is enough for a restore flow');
	test.setTimeout(120_000);
	const { id, ref, base, key, headers } = await setUp(request, fixture, `TASK-3856 whole ${Date.now()}`);
	const draft = { markdown: base.content.replace('Paragraph three.', 'Paragraph three, mine.'), savedAt: Date.now(), baseSeq: base.seq, baseBody: base.content };

	const { ctx, page } = await openWithDraft(browser, fixture, ref, key, draft);
	const notice = page.getByTestId('refused-raw-draft');
	await expect(notice, 'premise: the item has not changed').not.toContainText('This item changed');
	await page.evaluate(([k, v]) => localStorage.setItem(k, v), [key, JSON.stringify({ ...draft, savedAt: draft.savedAt + 1, baseStale: true })] as const);
	const sent = page.waitForRequest(
		(r) => r.method() === 'PATCH' && r.url().endsWith(`/items/${id}`) && (r.postData() ?? '').includes('Paragraph three, mine.'),
		{ timeout: SYNC_TIMEOUT },
	);
	await notice.getByRole('button', { name: 'Restore it' }).click();
	const req = await sent;
	expect(JSON.parse(req.postData() ?? '{}').content, 'the whole kept text, not a patch').toBe(draft.markdown);
	await expect(notice.getByTestId('refused-raw-draft-stale')).toHaveCount(0);
	await ctx.close();
});

// BUG-3854: a rich crash draft (patchOnly: true) whose baseSeq already equals
// item.seq after an unreceived change P still restores by anchored patch, so
// both P and the draft's edit survive.
test('BUG-3854: patchOnly draft at seq == baseSeq after P issues a patch POST and keeps both P and the draft edit', async ({ browser, fixture, request }, testInfo) => {
	test.skip(testInfo.project.name !== 'desktop-chromium', 'one project is enough for a restore flow');
	test.setTimeout(120_000);
	const { id, ref, base, key, headers } = await setUp(request, fixture, `BUG-3854 patchOnly ${Date.now()}`);
	await collaboratorWrites(request, fixture, id, headers, base.content.replace('Paragraph one.', 'Paragraph one, P.'));
	const afterP = (await (await request.get(`/api/v1/workspaces/${fixture.workspaceSlug}/items/${id}`, { headers })).json()) as {
		content: string;
		seq: number;
	};
	const draft = {
		markdown: base.content.replace('Paragraph three.', 'Paragraph three, mine.'),
		savedAt: Date.now(),
		baseSeq: afterP.seq,
		baseBody: base.content,
		patchOnly: true as const,
	};

	const { ctx, page } = await openWithDraft(browser, fixture, ref, key, draft);
	const notice = page.getByTestId('refused-raw-draft');
	const patchSent = page.waitForRequest(
		(r) => r.method() === 'POST' && r.url().endsWith(`/items/${id}/patch`),
		{ timeout: SYNC_TIMEOUT },
	);
	await notice.getByRole('button', { name: 'Restore it' }).click();
	await patchSent;

	await expect(page.getByTestId('restored-draft-result')).toContainText('Paragraph three, mine.');
	await expect
		.poll(
			async () => ((await (await request.get(`/api/v1/workspaces/${fixture.workspaceSlug}/items/${id}`, { headers })).json()) as { content: string }).content,
			{ timeout: SYNC_TIMEOUT, message: 'the row keeps both P and the draft edit once the editor flushes' },
		)
		.toMatch(/Paragraph one, P\.[\s\S]*Paragraph three, mine\./);
	await expect.poll(() => page.evaluate((k) => [localStorage.getItem(k), localStorage.getItem(`${k}:held`)], key)).toEqual([null, null]);
	await ctx.close();
});

// BUG-3854: a stale patchOnly draft at unchanged seq takes the whole-body path
// behind an explicit warning: Copy and Restore are offered, opening writes
// nothing, and clicking Restore writes the draft markdown.
test('BUG-3854: stale patchOnly draft at unchanged seq warns, offers Copy and Restore, writes nothing on open, and restores whole on click', async ({ browser, fixture, request }, testInfo) => {
	test.skip(testInfo.project.name !== 'desktop-chromium', 'one project is enough for a restore flow');
	test.setTimeout(120_000);
	const { id, ref, base, key, headers } = await setUp(request, fixture, `BUG-3854 stale patchOnly ${Date.now()}`);
	const draft = {
		markdown: base.content.replace('Paragraph three.', 'Paragraph three, mine.'),
		savedAt: Date.now(),
		baseSeq: base.seq,
		baseBody: base.content,
		baseStale: true as const,
		patchOnly: true as const,
	};

	const { ctx, page } = await openWithDraft(browser, fixture, ref, key, draft);
	const notice = page.getByTestId('refused-raw-draft');
	await expect(notice).toBeVisible();
	await expect(notice).toContainText('Restoring replaces the whole item and may replace changes made elsewhere.');
	await expect(notice.getByTestId('refused-raw-draft-stale')).toHaveCount(0);
	await expect(notice.getByRole('button', { name: 'Copy it' })).toBeVisible();
	await expect(notice.getByRole('button', { name: 'Restore it' })).toBeVisible();
	const readBody = async () =>
		((await (await request.get(`/api/v1/workspaces/${fixture.workspaceSlug}/items/${id}`, { headers })).json()) as { content: string }).content;
	expect(await readBody(), 'nothing written by opening: body is byte-identical to before').toBe(base.content);

	await notice.getByRole('button', { name: 'Restore it' }).click();
	let confirmed = false;
	const ask = page.getByRole('dialog', { name: 'Unsaved edits in an open tab' });
	await expect
		.poll(
			async () => {
				if (!confirmed && (await ask.isVisible())) {
					confirmed = true;
					await ask.getByRole('button', { name: 'Overwrite them' }).click();
				}
				return readBody();
			},
			{ timeout: SYNC_TIMEOUT, message: 'restoring writes the kept draft markdown back to the item' },
		)
		.toBe(draft.markdown);
	await ctx.close();
});

// BUG-3854: a fresh patchOnly draft whose edits cannot be anchored (empty base)
// takes the whole-body path behind the may-replace warning rather than showing
// a false overlap conflict.
test('BUG-3854: fresh patchOnly draft on an empty item warns, offers Copy and Restore, writes nothing on open, and restores whole on click', async ({ browser, fixture, request }, testInfo) => {
	test.skip(testInfo.project.name !== 'desktop-chromium', 'one project is enough for a restore flow');
	test.setTimeout(120_000);
	const { id, ref, base, key, headers } = await setUp(request, fixture, `BUG-3854 empty base ${Date.now()}`, '');
	expect(base.content).toBe('');
	const draft = {
		markdown: 'Typed into an empty item.',
		savedAt: Date.now(),
		baseSeq: base.seq,
		baseBody: '',
		patchOnly: true as const,
	};

	const { ctx, page } = await openWithDraft(browser, fixture, ref, key, draft);
	const notice = page.getByTestId('refused-raw-draft');
	await expect(notice).toBeVisible();
	await expect(notice).toContainText('Restoring replaces the whole item and may replace changes made elsewhere.');
	await expect(notice.getByTestId('refused-raw-draft-conflict')).toHaveCount(0);
	await expect(notice.getByRole('button', { name: 'Copy it' })).toBeVisible();
	await expect(notice.getByRole('button', { name: 'Restore it' })).toBeVisible();
	const readBody = async () =>
		((await (await request.get(`/api/v1/workspaces/${fixture.workspaceSlug}/items/${id}`, { headers })).json()) as { content: string }).content;
	expect(await readBody(), 'nothing written by opening: body is still empty').toBe('');

	await notice.getByRole('button', { name: 'Restore it' }).click();
	let confirmed = false;
	const ask = page.getByRole('dialog', { name: 'Unsaved edits in an open tab' });
	await expect
		.poll(
			async () => {
				if (!confirmed && (await ask.isVisible())) {
					confirmed = true;
					await ask.getByRole('button', { name: 'Overwrite them' }).click();
				}
				return readBody();
			},
			{ timeout: SYNC_TIMEOUT, message: 'restoring writes the kept draft markdown back to the empty item' },
		)
		.toBe(draft.markdown);
	await ctx.close();
});
