import { test, expect } from './fixtures';
import { browserLogin, seedDoc } from './lib/collab-helpers';
import type { APIRequestContext, Locator, Page } from '@playwright/test';
import type { SuiteFixture } from './fixtures';
import {
	REAL_ZIP,
	VIEWER,
	VIEWER_FALLBACK,
	VIEWER_FALLBACK_NAME,
	VIEWER_FALLBACK_NOTE,
	viewerClose,
	viewerDelete,
	viewerDialog,
	viewerDownloadAnchor
} from './lib/attachment-viewer';

/**
 * Item attachment strip — host-level coverage (PLAN-2382).
 *
 * The component suite (ItemAttachmentStrip.svelte.test.ts) mounts the strip
 * DIRECTLY, so every one of its assertions still passes if the ItemDetail
 * mount is deleted, moved, or handed an ungated id. Three things can only be
 * proven in a real browser, and all three are
 * structurally invisible to jsdom:
 *
 *   1. the strip is actually mounted in the item page, showing the CURRENT
 *      item's attachments across an A→B switch (TASK-2383);
 *   2. `canDelete` is wired to ItemDetail's `mutationsEnabled` and not raw
 *      `canEdit` — a peeking master must show tiles with NO delete control
 *      (TASK-2384 / DR-6). Both the component tests (which inject the prop)
 *      and the masterFreeze unit test (which checks the bare boolean) pass
 *      even if that wiring regressed;
 *   3. the delete control is genuinely keyboard reachable. jsdom applies no
 *      scoped CSS, so a regression to `visibility: hidden` — which silently
 *      drops it from the tab order — is invisible there.
 *
 * Plus the round trip TASK-2385 exists for: a file dropped into the editor
 * appears in the strip immediately, and deleting it removes the tile.
 */

const DESKTOP = { width: 1200, height: 900 };

// 1x1 transparent PNG — same bytes as internal/server/handlers_attachments_test.go
// realPNG() and workspace-bundle-roundtrip.spec.ts, so the upload walks the
// same MIME-validation path.
const REAL_PNG = Buffer.from([
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
	0x89, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x44, 0x41, 0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
	0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00, 0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
	0x42, 0x60, 0x82
]);

const STRIP = '.attachment-strip';
const TILE = `${STRIP} .att-tile`;
const DELETE_BTN = `${STRIP} .att-delete`;

function itemUrl(fixture: SuiteFixture, slug: string): string {
	return `/${fixture.adminUsername}/${fixture.workspaceSlug}/docs/${slug}`;
}

/** Upload a PNG bound to `itemId`, so it lands in that item's strip. */
async function uploadTo(
	fixture: SuiteFixture,
	request: APIRequestContext,
	itemId: string,
	filename: string
): Promise<string> {
	const ws = fixture.workspaceSlug;
	const resp = await request.post(
		`/api/v1/workspaces/${ws}/attachments?item_id=${encodeURIComponent(itemId)}`,
		{
			headers: { Authorization: `Bearer ${fixture.apiToken}` },
			multipart: { file: { name: filename, mimeType: 'image/png', buffer: REAL_PNG } }
		}
	);
	if (!resp.ok()) throw new Error(`upload failed (${resp.status()}): ${await resp.text()}`);
	return ((await resp.json()) as { id: string }).id;
}

/**
 * Upload a NON-image bound to `itemId`, of a type NO RENDERER CLAIMS — so the
 * surface it opens is the no-bytes fallback arm.
 *
 * WAS `text/plain` (IDEA-2712), THEN PDF. Each stopped being a fallback fixture
 * when the viewer gained its in-app renderer (text in IDEA-2712, PDF in
 * TASK-4075): a `.txt` or a PDF now previews, which is the point of those
 * changes, so a test asserting "No preview available" over one would be
 * asserting the bug. A ZIP is the archive the previous note named as the next
 * candidate. The cost is that an archive is not `canBrowserPreview`, so this
 * fixture no longer carries an Open-in-new-tab action; that assertion moved to
 * `attachment-pdf-preview.spec.ts`, where the PDF arm keeps it.
 *
 * A fallback-arm test is only ever as durable as the emptiness of the renderer
 * registry, so it is written to fail loudly when that changes rather than to
 * survive by asserting less.
 *
 * The strip→surface wiring for a PREVIEWABLE text file is covered in
 * `attachment-text-preview.spec.ts`, which opens its document from a tile.
 */
async function uploadFallbackFileTo(
	fixture: SuiteFixture,
	request: APIRequestContext,
	itemId: string,
	filename: string
): Promise<string> {
	const ws = fixture.workspaceSlug;
	const resp = await request.post(
		`/api/v1/workspaces/${ws}/attachments?item_id=${encodeURIComponent(itemId)}`,
		{
			headers: { Authorization: `Bearer ${fixture.apiToken}` },
			multipart: {
				file: { name: filename, mimeType: 'application/zip', buffer: REAL_ZIP }
			}
		}
	);
	if (!resp.ok()) throw new Error(`upload failed (${resp.status()}): ${await resp.text()}`);
	return ((await resp.json()) as { id: string }).id;
}

/** One strip tile and its delete button, addressed by filename. */
function tileFor(page: Page, filename: string): { tile: Locator; del: Locator } {
	return {
		tile: page.locator(`${TILE}[aria-label*="${filename}"]`),
		del: page.locator(`${DELETE_BTN}[aria-label*="${filename}"]`)
	};
}

/**
 * Whether the delete button is shown and clickable. Its opacity transition is
 * finished first, so a reveal that has only just started cannot read as hidden.
 */
function revealState(del: Locator): Promise<{ opacity: string; pointerEvents: string }> {
	return del.evaluate((el) => {
		for (const animation of el.getAnimations()) animation.finish();
		const { opacity, pointerEvents } = getComputedStyle(el);
		return { opacity, pointerEvents };
	});
}

/**
 * Whether a tile's delete button lies wholly inside the row's visible box, and
 * is what a click just inside its top edge lands on. The row scrolls sideways,
 * so it clips anything that sticks out of it.
 */
function deleteButtonVisibility(del: Locator): Promise<{ clippedBy: string[]; hitAtTop: boolean }> {
	return del.evaluate((el) => {
		const button = el.getBoundingClientRect();
		const row = el.closest('.strip-row')!.getBoundingClientRect();
		const clippedBy: string[] = [];
		if (button.top < row.top) clippedBy.push(`top ${row.top - button.top}px`);
		if (button.right > row.right) clippedBy.push(`right ${button.right - row.right}px`);
		if (button.bottom > row.bottom) clippedBy.push(`bottom ${button.bottom - row.bottom}px`);
		if (button.left < row.left) clippedBy.push(`left ${row.left - button.left}px`);
		const hit = document.elementFromPoint(button.left + button.width / 2, button.top + 1);
		return { clippedBy, hitAtTop: hit === el };
	});
}

const HIDDEN = { opacity: '0', pointerEvents: 'none' };
const SHOWN = { opacity: '1', pointerEvents: 'auto' };

/**
 * Drop a file onto the live editor, the way a user does. The upload plugin
 * listens for a real `drop` with a DataTransfer, so we build one in the page
 * rather than driving the (nonexistent) file input.
 */
async function dropFileIntoEditor(
	page: Page,
	filename: string,
	base64: string,
	mimeType = 'image/png'
): Promise<void> {
	const target = page.locator('.editor-content .ProseMirror').first();
	await target.waitFor({ state: 'visible' });
	await target.evaluate(
		(el, { filename, base64, mimeType }) => {
			const bytes = Uint8Array.from(atob(base64), (c) => c.charCodeAt(0));
			const file = new File([bytes], filename, { type: mimeType });
			const dt = new DataTransfer();
			dt.items.add(file);
			const rect = el.getBoundingClientRect();
			el.dispatchEvent(
				new DragEvent('drop', {
					bubbles: true,
					cancelable: true,
					dataTransfer: dt,
					clientX: rect.left + 8,
					clientY: rect.top + 8
				})
			);
		},
		{ filename, base64, mimeType }
	);
}

test.describe('item attachment strip', () => {
	test('is mounted in the item page and shows only the CURRENT item across a switch (TASK-2383)', async ({
		page,
		fixture,
		request
	}, testInfo) => {
		test.skip(testInfo.project.name !== 'desktop-chromium', 'viewport driven explicitly');
		await page.setViewportSize(DESKTOP);
		await browserLogin(page);

		const docA = await seedDoc(fixture, request, 'Strip host A');
		const docB = await seedDoc(fixture, request, 'Strip host B');
		await uploadTo(fixture, request, docA.id, 'alpha-only.png');
		await uploadTo(fixture, request, docB.id, 'bravo-only.png');

		await page.goto(itemUrl(fixture, docA.slug));
		// The strip is mounted between Properties and the editor — its presence
		// here is what the component suite structurally cannot assert.
		await expect(page.locator(TILE)).toHaveCount(1);
		await expect(page.locator(TILE).first()).toHaveAttribute('aria-label', /alpha-only\.png/);

		// A→B switch: B's strip must not carry A's tile. The strip persists
		// across the switch (it sits outside ItemDetail's {#key itemSlug}), so
		// this exercises the generation fence in the real navigation path.
		await page.goto(itemUrl(fixture, docB.slug));
		await expect(page.locator(TILE)).toHaveCount(1);
		await expect(page.locator(TILE).first()).toHaveAttribute('aria-label', /bravo-only\.png/);
		await expect(page.locator(`${TILE}[aria-label*="alpha-only"]`)).toHaveCount(0);
	});

	test('renders nothing at all for an item with no attachments', async ({
		page,
		fixture,
		request
	}, testInfo) => {
		test.skip(testInfo.project.name !== 'desktop-chromium', 'viewport driven explicitly');
		await page.setViewportSize(DESKTOP);
		await browserLogin(page);

		const doc = await seedDoc(fixture, request, 'Strip host empty');
		// Arm BEFORE navigating: absence is only meaningful once the strip's
		// list request has actually answered. Without this the assertion can
		// pass while the fetch is still in flight — and since TASK-2418 a slow
		// fetch deliberately paints a loading row, which would make the timing
		// visible rather than merely unproven.
		const listSettled = page.waitForResponse(
			(r) => r.request().method() === 'GET' && r.url().includes('/attachments?'),
			{ timeout: 15_000 }
		);
		await page.goto(itemUrl(fixture, doc.slug));
		// Wait for the editor so we know the page settled before asserting absence.
		await expect(page.locator('.editor-content .ProseMirror').first()).toBeVisible();
		await listSettled;
		await expect(page.locator(STRIP)).toHaveCount(0);
	});

	test('a dropped file appears immediately, and deleting it removes the tile (TASK-2384 / TASK-2385)', async ({
		page,
		fixture,
		request
	}, testInfo) => {
		test.skip(testInfo.project.name !== 'desktop-chromium', 'viewport driven explicitly');
		await page.setViewportSize(DESKTOP);
		await browserLogin(page);

		const doc = await seedDoc(fixture, request, 'Strip drop + delete');

		// Count attachment-LIST requests so "no refetch" is proven rather than
		// asserted in a comment. An implementation that re-listed after the drop
		// would otherwise pass this test identically (TASK-2385).
		let listCalls = 0;
		await page.route('**/api/v1/workspaces/*/attachments?*', async (route) => {
			// The upload POST hits the same path with a query string; only count
			// the GET list.
			if (route.request().method() === 'GET') listCalls += 1;
			await route.fallback();
		});

		// `listCalls` counts REQUESTS (the route handler runs at request time),
		// so it can't tell us the load finished — wait on the RESPONSE for
		// that. Armed before navigating, per the empty-item test above.
		const listSettled = page.waitForResponse(
			(r) => r.request().method() === 'GET' && r.url().includes('/attachments?'),
			{ timeout: 15_000 }
		);
		await page.goto(itemUrl(fixture, doc.slug));
		await expect(page.locator('.editor-content .ProseMirror').first()).toBeVisible();
		// Let the initial GET settle FIRST, so the count below is a clean
		// baseline, the fetch-vs-upload merge isn't what we're relying on, and
		// the absence assertion isn't racing the in-flight load (which since
		// TASK-2418 paints a loading row when it is slow).
		await listSettled;
		await expect.poll(() => listCalls, { timeout: 10_000 }).toBeGreaterThan(0);
		await expect(page.locator(STRIP)).toHaveCount(0);
		const callsBeforeDrop = listCalls;

		// TASK-2385: the upload announces on the attachment event bus and the
		// strip picks it up — no reload, no refetch.
		await dropFileIntoEditor(page, 'dropped.png', REAL_PNG.toString('base64'));
		await expect(page.locator(TILE)).toHaveCount(1, { timeout: 10_000 });
		expect(
			listCalls,
			'the strip must render the dropped file from the upload event — a new ' +
				'attachment-list GET here means it refetched instead'
		).toBe(callsBeforeDrop);
		await expect(page.locator(TILE).first()).toHaveAttribute('aria-label', /dropped\.png/);

		// The delete control is keyboard reachable: focus it directly (no hover)
		// and confirm it actually took focus. `visibility: hidden` would drop it
		// from the tab order and fail here — the regression jsdom can't see.
		const del = page.locator(DELETE_BTN).first();
		await del.focus();
		await expect(del).toBeFocused();
		// WCAG 2.2 target size (2.5.8), from PLAN-2382. Only a real browser
		// applies the scoped CSS, so this is the only place it can be checked.
		const box = await del.boundingBox();
		expect(box?.width).toBeGreaterThanOrEqual(24);
		expect(box?.height).toBeGreaterThanOrEqual(24);

		// TASK-2425 / DR-18: the confirmation is the app's own drill-down, not
		// a browser dialog. A native `confirm()` would hang this click until
		// Playwright auto-dismissed it, so the absence of a dialog handler is
		// itself part of the assertion.
		await del.click();
		const confirmMenu = page.locator('[role="menu"]');
		await expect(confirmMenu).toBeVisible();
		// The attachment IS embedded in the body (the drop inserted it), so the
		// prompt must say so rather than hedging.
		await expect(confirmMenu.locator('.attachment-delete-prompt')).toContainText(
			"still used in this item's content"
		);
		// Cancel is first, so the focus handoff can never land Enter on Delete.
		await expect(confirmMenu.getByRole('menuitem').first()).toContainText('Cancel');
		await confirmMenu.getByRole('menuitem', { name: 'Delete file' }).click();

		await expect(page.locator(TILE)).toHaveCount(0);
		// ...and, with no live files left, the strip holds only the restore
		// disclosure for the file just deleted (TASK-5025). An item that never
		// had a file still renders no strip (asserted above, before the drop).
		await expect(page.locator(STRIP)).toHaveCount(1);
		await expect(
			page.locator(STRIP).getByRole('button', { name: '1 deleted', exact: true })
		).toBeVisible();

		// The editor's inline image degrades to the missing placeholder without
		// a reload — the deletion bus reaching the live NodeView.
		await expect(page.locator('.editor-content .attachment-missing').first()).toBeVisible();
	});

	test('a peeking master shows tiles but NO delete control (TASK-2384 / DR-6)', async ({
		page,
		fixture,
		request
	}, testInfo) => {
		test.skip(testInfo.project.name !== 'desktop-chromium', 'viewport driven explicitly');
		await page.setViewportSize(DESKTOP);
		await browserLogin(page);

		const master = await seedDoc(fixture, request, 'Strip freeze master');
		const related = await seedDoc(fixture, request, 'Strip freeze related');
		await uploadTo(fixture, request, master.id, 'frozen.png');

		await page.goto(itemUrl(fixture, master.slug));
		const masterHost = page.locator('.item-page-host > .item-page');
		const masterStrip = masterHost.locator(DELETE_BTN);

		// Active master: the control exists (canDelete === mutationsEnabled === true).
		await expect(masterHost.locator(TILE)).toHaveCount(1);
		await expect(masterStrip).toHaveCount(1);

		// Open a pane and click INTO it → the master goes peeking (read-only
		// freeze). Its tiles stay (the strip is a read affordance) but the
		// delete control must go — this is the wiring that regresses silently
		// if ItemDetail passes raw canEdit.
		await page.goto(`${itemUrl(fixture, master.slug)}?item=${encodeURIComponent(related.slug)}`);
		const pane = page.locator('.item-pane');
		await expect(pane).toBeVisible();
		await pane.locator('.editor-wrapper .ProseMirror').first().click();
		await expect(
			masterHost.locator('.editor-wrapper .ProseMirror').first()
		).toHaveAttribute('contenteditable', 'false');

		await expect(masterHost.locator(TILE)).toHaveCount(1);
		await expect(masterStrip).toHaveCount(0);
	});

	test('a file tile opens the converged SURFACE (fallback arm), from mouse and from the keyboard (PLAN-2392 3c-ii)', async ({
		page,
		fixture,
		request
	}, testInfo) => {
		test.skip(testInfo.project.name !== 'desktop-chromium', 'desktop-only surface');

		// FALSIFIED + REWRITTEN for the converged surface (PLAN-2392 3c-ii, T4a/T4b).
		// A file tile no longer opens a `role="menu"` options panel — that channel
		// was retired. It now emits on the ONE surface channel and the ONE
		// `AttachmentSurfaceHost` opens the grown `Lightbox` (a `role="dialog"`),
		// showing the no-bytes fallback arm for a non-previewable-as-image file.
		//
		// This is still the ONE test that exercises the real producer→host wiring
		// end to end: the strip's unit tests mock the event bus and the host's tests
		// emit on the bus directly, so between them a broken `hostToken` thread
		// through ItemDetail would pass everything. Only a real page has a real
		// ItemDetail minting a real token — and "activates exactly once per key
		// press" (DR-12) can only be shown where the UA synthesises the activation
		// click, which jsdom does not.
		await page.setViewportSize(DESKTOP);
		await browserLogin(page);

		const doc = await seedDoc(fixture, request, 'Surface wiring');
		await uploadFallbackFileTo(fixture, request, doc.id, 'notes.zip');

		await page.goto(itemUrl(fixture, doc.slug));
		const tile = page.locator(TILE).first();
		await expect(tile).toBeVisible();

		// A file tile is a real button naming its action, not a download link —
		// the whole point of the change (DR-1, DR-12).
		await expect(tile).toHaveJSProperty('tagName', 'BUTTON');
		await expect(tile).toHaveAttribute('aria-label', /^Options for \u2068notes\.zip/);

		await tile.click();
		// The converged surface opens — a role="dialog" naming the file, NOT a menu.
		const surface = viewerDialog(page, 'notes.zip');
		await expect(surface).toHaveCount(1);
		await expect(page.locator('[role="menu"]')).toHaveCount(0);
		// The no-bytes fallback arm: the family icon, the file's name, an honest
		// "No preview available" — no <img>, no bytes for a non-raster type.
		await expect(page.locator(VIEWER_FALLBACK)).toBeVisible();
		await expect(page.locator(VIEWER_FALLBACK_NAME)).toHaveText('notes.zip');
		await expect(page.locator(VIEWER_FALLBACK_NOTE)).toHaveText('No preview available');
		await expect(page.locator(`${VIEWER} .lightbox-image`)).toHaveCount(0);
		// The toolbar carries the real Download anchor with the filename — the DR-16
		// save semantics a plain navigation would lose.
		await expect(viewerDownloadAnchor(page)).toHaveAttribute('download', 'notes.zip');

		await page.keyboard.press('Escape');
		await expect(page.locator(VIEWER)).toHaveCount(0);

		// Keyboard activation, for real: focus the tile and press each key. EXACTLY
		// ONE NAMED surface opens per press and NO menu — two viewers, or a leftover
		// menu, would mean a hand-rolled handler firing alongside the UA's activation
		// click (DR-12). Asserting the count AND the named dialog AND zero menus is
		// what rules out a duplicate activation a bare count would miss.
		for (const key of ['Enter', ' ']) {
			await tile.focus();
			await page.keyboard.press(key);
			await expect(viewerDialog(page, 'notes.zip')).toHaveCount(1);
			await expect(page.locator(VIEWER)).toHaveCount(1);
			await expect(page.locator('[role="menu"]')).toHaveCount(0);
			await page.keyboard.press('Escape');
			await expect(page.locator(VIEWER)).toHaveCount(0);
		}
	});

	test('an editor file chip opens the same SURFACE as a strip tile (PLAN-2392 3c-ii DR-2)', async ({
		page,
		fixture,
		request
	}, testInfo) => {
		test.skip(testInfo.project.name !== 'desktop-chromium', 'desktop-only surface');

		// FALSIFIED + REWRITTEN: the chip half of "the same surface wherever you
		// meet an attachment". Post-convergence the chip emits on the surface
		// channel too, so a real NodeView reaches the ONE host through the real bus
		// and opens the SAME `role="dialog"` a strip tile does — not a menu. Unit
		// coverage stops at the seam on both sides (the chip's tests mock the bus,
		// the host's inject events directly), so only a real page proves the thread.
		await page.setViewportSize(DESKTOP);
		await browserLogin(page);

		const doc = await seedDoc(fixture, request, 'Chip surface wiring');
		await page.goto(itemUrl(fixture, doc.slug));

		// Drop a NON-image so the editor renders a file chip rather than an
		// inline image — and one NO RENDERER CLAIMS, so the surface shows the
		// fallback arm this test asserts. `text/plain` used to serve here and no
		// longer can: it previews in-app since IDEA-2712.
		await dropFileIntoEditor(
			page,
			'handbook.zip',
			REAL_ZIP.toString('base64'),
			'application/zip'
		);

		const chip = page.locator('.editor-content .ProseMirror button.file-chip').first();
		await expect(chip).toBeVisible();
		// A button, not a link: an anchor left the URL reachable by middle-click,
		// straight past the surface (DR-12).
		await expect(chip).toHaveJSProperty('tagName', 'BUTTON');

		await chip.click();
		// The same converged surface, addressed by the file's own name.
		await expect(viewerDialog(page, 'handbook.zip')).toHaveCount(1);
		await expect(page.locator('[role="menu"]')).toHaveCount(0);
		await expect(page.locator(VIEWER_FALLBACK_NAME)).toHaveText('handbook.zip');
		// The Download anchor carries the filename — even though a dropped chip's
		// metadata may be partial, the download attribute is never dropped (DR-16).
		await expect(viewerDownloadAnchor(page)).toHaveAttribute('download', 'handbook.zip');
	});

	test('without hover, a pointer over a tile leaves its delete button hidden (BUG-5339)', async ({
		page,
		fixture,
		request
	}, testInfo) => {
		test.skip(testInfo.project.name !== 'mobile-chromium', 'needs a device without hover');
		await browserLogin(page);
		const doc = await seedDoc(fixture, request, 'Strip touch reveal');
		await uploadTo(fixture, request, doc.id, 'touch.png');
		await uploadFallbackFileTo(fixture, request, doc.id, 'touch.zip');

		await page.goto(itemUrl(fixture, doc.slug));
		await expect(page.locator(TILE)).toHaveCount(2);
		expect(await page.evaluate(() => matchMedia('(hover: none)').matches)).toBe(true);

		// iOS sends no click for a first tap that reveals something on hover, so
		// hovering must change nothing here.
		for (const filename of ['touch.png', 'touch.zip']) {
			const { tile, del } = tileFor(page, filename);
			await tile.hover();
			expect(await tile.evaluate((el) => el.matches(':hover')), `${filename} is hovered`).toBe(true);
			expect.soft(await revealState(del), filename).toEqual(HIDDEN);
		}
	});

	test('one tap on an image or file tile opens the viewer, which offers Delete (BUG-5339)', async ({
		page,
		fixture,
		request
	}, testInfo) => {
		test.skip(testInfo.project.name !== 'mobile-chromium', 'needs a touch device');
		await browserLogin(page);
		const doc = await seedDoc(fixture, request, 'Strip one tap');
		await uploadTo(fixture, request, doc.id, 'tap.png');
		await uploadFallbackFileTo(fixture, request, doc.id, 'tap.zip');

		await page.goto(itemUrl(fixture, doc.slug));
		await expect(page.locator(TILE)).toHaveCount(2);

		for (const filename of ['tap.png', 'tap.zip']) {
			await tileFor(page, filename).tile.tap();
			await expect(viewerDialog(page, filename)).toHaveCount(1);
			await expect(viewerDelete(page)).toBeVisible();
			await viewerClose(page).tap();
			await expect(page.locator(VIEWER)).toHaveCount(0);
		}
	});

	test('mouse hover and keyboard focus each show a tile delete button (BUG-5339)', async ({
		page,
		fixture,
		request
	}, testInfo) => {
		test.skip(testInfo.project.name !== 'desktop-chromium', 'needs a device with hover');
		await page.setViewportSize(DESKTOP);
		await browserLogin(page);
		const doc = await seedDoc(fixture, request, 'Strip desktop reveal');
		await uploadTo(fixture, request, doc.id, 'reveal.png');
		await uploadFallbackFileTo(fixture, request, doc.id, 'reveal.zip');

		await page.goto(itemUrl(fixture, doc.slug));
		await expect(page.locator(TILE)).toHaveCount(2);

		for (const filename of ['reveal.png', 'reveal.zip']) {
			const { tile, del } = tileFor(page, filename);
			await page.mouse.move(0, 0);
			await expect.poll(() => revealState(del), filename).toEqual(HIDDEN);

			await tile.hover();
			await expect.poll(() => revealState(del), filename).toEqual(SHOWN);

			await page.mouse.move(0, 0);
			await expect.poll(() => revealState(del), filename).toEqual(HIDDEN);

			await tile.focus();
			await page.keyboard.press('Tab');
			await expect(del).toBeFocused();
			await expect.poll(() => revealState(del), filename).toEqual(SHOWN);
			await del.blur();
		}
	});

	test('the whole delete button shows on hover and on keyboard focus (BUG-5340)', async ({
		page,
		fixture,
		request
	}, testInfo) => {
		test.skip(testInfo.project.name !== 'desktop-chromium', 'needs a device with hover');
		await page.setViewportSize(DESKTOP);
		await browserLogin(page);
		const doc = await seedDoc(fixture, request, 'Strip whole button');
		await uploadTo(fixture, request, doc.id, 'whole.png');
		await uploadFallbackFileTo(fixture, request, doc.id, 'whole.zip');

		await page.goto(itemUrl(fixture, doc.slug));
		await expect(page.locator(TILE)).toHaveCount(2);

		const WHOLE = { clippedBy: [], hitAtTop: true };
		for (const filename of ['whole.png', 'whole.zip']) {
			const { tile, del } = tileFor(page, filename);
			await tile.hover();
			await expect.poll(() => revealState(del), filename).toEqual(SHOWN);
			expect.soft(await deleteButtonVisibility(del), `${filename}, hover`).toEqual(WHOLE);

			await page.mouse.move(0, 0);
			await expect.poll(() => revealState(del), filename).toEqual(HIDDEN);
			await tile.focus();
			await page.keyboard.press('Tab');
			await expect(del).toBeFocused();
			await expect.poll(() => revealState(del), filename).toEqual(SHOWN);
			expect.soft(await deleteButtonVisibility(del), `${filename}, focus`).toEqual(WHOLE);
			await del.blur();
		}
	});
});
