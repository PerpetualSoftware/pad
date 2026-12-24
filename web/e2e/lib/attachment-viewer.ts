import { expect, type APIRequestContext, type CDPSession, type Page } from '@playwright/test';
import { crc32, deflateSync } from 'node:zlib';
import type { SuiteFixture } from '../fixtures';

/**
 * Shared scaffolding for the attachment-viewer browser suite (TASK-2436).
 *
 * Lives here rather than in a spec because THREE specs address the same
 * surfaces (`attachment-viewer-modal`, `-owners`, `-parity`) and a
 * selector that drifts between them would silently retarget one of them.
 *
 * SELECTOR RULE, load-bearing: never a bare `[role="dialog"]`. The viewer,
 * the detail pane, `BottomSheet` and `DockedSheet` are ALL `role="dialog"`
 * now, so a bare locator matches whichever mounted last. Every locator here
 * is either class-qualified or addressed by accessible NAME.
 */

/**
 * A real, decodable 200x150 PNG — deliberately NOT the 1x1 fixture the older
 * attachment specs share.
 *
 * TWO reasons, both of which cost a debugging round to find:
 *
 *  • That fixture carries a BAD IDAT checksum. The server accepts it, but
 *    thumbnail decoding logs `decode png: invalid checksum` and skips, so the
 *    rendered `<img>` has no intrinsic size. A zero-box element is "not
 *    visible" to Playwright and cannot be clicked — which is exactly what an
 *    inline attachment in a comment body then is.
 *  • It has to be BIG. The editor's own image toolbar is absolutely positioned
 *    at the image's top-right, so a thumbnail smaller than the toolbar
 *    intercepts every pointer event aimed at the image itself.
 */
function buildPng(width: number, height: number, rgb: [number, number, number]): Buffer {
	const chunk = (type: string, data: Buffer) => {
		const body = Buffer.concat([Buffer.from(type, 'ascii'), data]);
		const len = Buffer.alloc(4);
		len.writeUInt32BE(data.length);
		const crc = Buffer.alloc(4);
		crc.writeUInt32BE(crc32(body) >>> 0);
		return Buffer.concat([len, body, crc]);
	};
	const ihdr = Buffer.alloc(13);
	ihdr.writeUInt32BE(width, 0);
	ihdr.writeUInt32BE(height, 4);
	ihdr[8] = 8; // bit depth
	ihdr[9] = 2; // colour type: truecolour
	const row = Buffer.concat([Buffer.from([0]), Buffer.from(Array.from({ length: width }, () => rgb).flat())]);
	const raw = Buffer.concat(Array.from({ length: height }, () => row));
	return Buffer.concat([
		Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
		chunk('IHDR', ihdr),
		chunk('IDAT', deflateSync(raw)),
		chunk('IEND', Buffer.alloc(0))
	]);
}

export const REAL_PNG = buildPng(200, 150, [200, 120, 60]);

/**
 * A decodable PNG whose LONG EDGE EXCEEDS 1024 px (TASK-2461). The server derives
 * a `thumb-md` (1024 px long edge) only when the source is bigger, and the DR-5b
 * loader paints that thumb first and upgrades to this original — so the swap is
 * observable only against a fixture this size. Kept flat-colour so `deflate`
 * keeps it small despite the pixel count.
 */
export const BIG_PNG = buildPng(1600, 1200, [40, 110, 190]);

/**
 * A >1024px WIDE fixture (4:1). Fitted into the 4:3 desktop stage it is
 * letterboxed top and bottom, so there is blank stage space INSIDE the stage box
 * but outside the image — the click target the dismiss test needs (TASK-2461).
 */
export const WIDE_PNG = buildPng(1600, 400, [190, 90, 40]);

/**
 * A bounded (<= 1024px long edge) PNG to stand in for the server's `thumb-md`
 * variant under route interception (TASK-2461): the loader's fallback detector
 * treats a decode this size as a real thumbnail and upgrades, so serving it for
 * `?variant=thumb-md` and {@link BIG_PNG} for the original makes the swap
 * deterministic and observable (a 800→1600 naturalWidth jump).
 */
export const MID_PNG = buildPng(800, 600, [90, 170, 90]);

/**
 * A genuinely LARGE fixture — 4000×2500 = 10 MP, OVER the 8 MP
 * `AUTO_LOAD_MAX_PIXELS` — so the DR-5b classifier calls it `large`, not just
 * `small`-but-long. On mobile that is the DEFERRED cell (tap-to-load, no
 * automatic request); a 1.9 MP image is only the mobile thumb cell (TASK-2461).
 * Flat colour keeps the deflated bytes tiny despite the pixel count.
 */
export const HUGE_PNG = buildPng(4000, 2500, [150, 60, 150]);

/**
 * A real, allowlist-passing PDF (PLAN-2392 3c-ii T7). The server SNIFFS the
 * bytes (`internal/attachments/mime.go`) rather than trusting the multipart
 * Content-Type, so the fixture must carry the `%PDF-` signature `http.
 * DetectContentType` maps to `application/pdf`. The `.pdf` extension agrees with
 * the sniffed Document category, so `ValidateUpload` accepts it. A PDF is
 * `canBrowserPreview` but NOT `canOpenInViewer` — the converged surface's file
 * route: the no-bytes fallback arm WITH an Open action.
 */
export const REAL_PDF = Buffer.from(
	'%PDF-1.4\n1 0 obj<< /Type /Catalog >>endobj\ntrailer<< /Root 1 0 R >>\n%%EOF\n',
	'latin1'
);
/**
 * A real, allowlist-passing ZIP (PLAN-2392 3c-ii T7). Starts with the `PK\x03\x04`
 * local-file-header signature `http.DetectContentType` maps to `application/zip`;
 * the `.zip` extension agrees with the sniffed Archive category. A ZIP is neither
 * `canOpenInViewer` NOR `canBrowserPreview` — the file route WITHOUT an Open
 * action, the negative half of the fallback-integration leg.
 */
export const REAL_ZIP = Buffer.concat([Buffer.from([0x50, 0x4b, 0x03, 0x04]), Buffer.alloc(60)]);

export const DESKTOP = { width: 1200, height: 900 };
/** Below the 639.98px mobile breakpoint — BottomNav / DockedSheet branch. */
export const MOBILE = { width: 390, height: 844 };

const STRIP = '.attachment-strip';
export const TILE = `${STRIP} .att-tile`;
/**
 * The strip tile's per-tile delete control (PLAN-2392 3c-iii U5 / TASK-2514).
 * Class-qualified inside the strip, mirroring `item-attachment-strip.spec.ts`'s
 * local `DELETE_BTN` — lifted here because the U5 lifecycle proof deletes a
 * strip attachment to fire `announceAttachmentDeleted` on the process-local bus,
 * and a selector that drifted between the two specs would silently retarget one.
 */
export const STRIP_DELETE = `${STRIP} .att-delete`;
/**
 * The viewer root. Class-qualified on PURPOSE (see the selector rule above);
 * `VIEWER_ROOT_CLASS` in `#lib/a11y/viewerBackdrop.ts` is the same string, and
 * the manager's arbitration keys on it, so a rename that broke this locator
 * would also be a real regression.
 */
export const VIEWER = '.attachment-viewer[role="dialog"]';
export const VIEWER_IMAGE = `${VIEWER} .lightbox-image`;
export const VIEWER_COUNTER = `${VIEWER} .lightbox-counter`;
/** The zoom/pan stage (the letterbox around the image). */
export const VIEWER_STAGE = `${VIEWER} .lightbox-stage`;
/**
 * The PHONE-SHEET root (PLAN-2392 3c-ii / T5). The `.lightbox-sheet` class rides
 * the SAME element as the viewer root — toggled off `viewport.isMobile` — so the
 * sheet layout is a class fact on the dialog, addressable alongside the role.
 */
export const VIEWER_SHEET = '.attachment-viewer.lightbox-sheet[role="dialog"]';

/** The viewer's controls, addressed by the accessible names TASK-2429 gave them. */
export const viewerClose = (page: Page) => page.locator(VIEWER).getByRole('button', { name: 'Close' });
export const viewerNext = (page: Page) =>
	page.locator(VIEWER).getByRole('button', { name: 'Next image' });
export const viewerPrev = (page: Page) =>
	page.locator(VIEWER).getByRole('button', { name: 'Previous image' });
/** The DR-5b mobile tap-to-load affordance (TASK-2460 / TASK-2461). */
export const viewerTapLoad = (page: Page) =>
	page.locator(VIEWER).getByRole('button', { name: 'Tap to load full image' });

// ── 3c-i surface chrome (TASK-2484) ─────────────────────────────────────────
// The toolbar (TASK-2474), metadata header (TASK-2475), fallback arm (TASK-2476)
// and delete drill-down (TASK-2473/2477). Class-qualified inside VIEWER, or —
// for the interactive controls — addressed by the accessible NAME the code gives
// them, per the selector rule above.
export const VIEWER_TOOLBAR = `${VIEWER} .lightbox-toolbar`;
export const VIEWER_META = `${VIEWER} .lightbox-meta`;
export const VIEWER_META_NAME = `${VIEWER} .lightbox-meta-name`;
export const VIEWER_META_DETAIL = `${VIEWER} .lightbox-meta-detail`;
export const VIEWER_FALLBACK = `${VIEWER} .lightbox-fallback`;
export const VIEWER_FALLBACK_NAME = `${VIEWER} .lightbox-fallback-name`;
export const VIEWER_FALLBACK_NOTE = `${VIEWER} .lightbox-fallback-note`;
/** The single-item metadata-404 "no longer available" arm (soleMissing). */
export const VIEWER_MISSING = `${VIEWER} .lightbox-missing`;
export const VIEWER_DELETE_CONFIRM = `${VIEWER} .lightbox-delete-confirm`;

/** Open in new tab — a real anchor (role "link"), so href/target are assertable. */
export const viewerOpenAnchor = (page: Page) =>
	page.locator(VIEWER).getByRole('link', { name: 'Open in new tab' });
/** Download — a real `<a download>` anchor. */
export const viewerDownloadAnchor = (page: Page) =>
	page.locator(VIEWER).getByRole('link', { name: 'Download' });
/** Copy workspace link — a button (JS action, no href). */
export const viewerCopyLink = (page: Page) =>
	page.locator(VIEWER).getByRole('button', { name: 'Copy workspace link' });
/** The toolbar's Delete — a button; `exact` so it never catches the confirm row
 *  "Delete file". Absent entirely when the host withholds mutation permission. */
export const viewerDelete = (page: Page) =>
	page.locator(VIEWER).getByRole('button', { name: 'Delete', exact: true });
/** The drill-down's confirm/cancel rows (role "menuitem", from MenuItem). */
export const viewerConfirmDeleteRow = (page: Page) =>
	page.locator(VIEWER_DELETE_CONFIRM).getByRole('menuitem', { name: 'Delete file' });
export const viewerConfirmCancelRow = (page: Page) =>
	page.locator(VIEWER_DELETE_CONFIRM).getByRole('menuitem', { name: 'Cancel' });

/** Escape a filename for use inside a `RegExp` accessible-name match. */
export function escapeRe(s: string): string {
	return s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

/**
 * The viewer dialog addressed BY its displayed file NAME (PLAN-2392 3c-ii T2b).
 *
 * The dialog's accessible name is no longer the bare filename — it is
 * `"<name>, <type · size>"` (the header the converged surface shows), so an
 * `{ name, exact: true }` match now fails the instant the metadata header
 * resolves. Anchoring a RegExp at the START of the name matches the filename and
 * tolerates the `", type · size"` suffix, while still rejecting a truncated or
 * mangled name and — via the `(,|$)` — a name that is only a PREFIX of a longer
 * one. This is the one addressing helper every spec uses so the T2b label shape
 * lives in ONE place.
 */
export const viewerDialog = (page: Page, name: string) =>
	page.getByRole('dialog', { name: new RegExp(`^\\u2068?${escapeRe(name)}\\u2069?(,|$)`) });

/**
 * The frontmost viewer's TABBABLE controls, in DOM (trap) order, as their
 * accessible labels. Since TASK-2474 the toolbar adds controls AFTER the
 * close/nav, so the trap's "last control" is no longer the Next button —
 * anything asserting the trap edges must derive them rather than name a control.
 */
export function viewerFocusableLabels(page: Page): Promise<string[]> {
	return page.evaluate((viewerSel) => {
		const all = document.querySelectorAll(viewerSel);
		const el = all[all.length - 1] as HTMLElement | undefined;
		if (!el) return [];
		return Array.from(el.querySelectorAll<HTMLElement>('a[href], button'))
			.filter((n) => !(n as HTMLButtonElement).disabled && n.tabIndex !== -1 && n.offsetParent !== null)
			.map((n) => n.getAttribute('aria-label') ?? n.textContent?.trim() ?? '');
	}, VIEWER);
}

/** Focus the frontmost viewer's LAST tabbable control; returns its label. */
export function focusViewerLastControl(page: Page): Promise<string> {
	return page.evaluate((viewerSel) => {
		const all = document.querySelectorAll(viewerSel);
		const el = all[all.length - 1] as HTMLElement | undefined;
		const nodes = el
			? Array.from(el.querySelectorAll<HTMLElement>('a[href], button')).filter(
					(n) => !(n as HTMLButtonElement).disabled && n.tabIndex !== -1 && n.offsetParent !== null
				)
			: [];
		const last = nodes[nodes.length - 1];
		if (!last) throw new Error('focusViewerLastControl: no focusable control');
		last.focus();
		return last.getAttribute('aria-label') ?? last.textContent?.trim() ?? '';
	}, VIEWER);
}

/**
 * The `scale(...)` factor the browser has actually applied to the viewer image,
 * read from its COMPUTED transform matrix (`matrix(a, …)`, a === scale). NaN when
 * there is no image or no transform — the thing jsdom cannot produce, since it
 * has no layout and computes no matrix.
 */
export function renderedScale(page: Page, selector = VIEWER_IMAGE): Promise<number> {
	return page.evaluate((sel) => {
		// Last match = the FRONTMOST viewer, in case two are stacked (the shared lib
		// is used by specs that stack viewers).
		const all = document.querySelectorAll<HTMLElement>(sel);
		const el = all[all.length - 1];
		if (!el) return NaN;
		const t = getComputedStyle(el).transform;
		if (!t || t === 'none') return 1; // identity — fit
		const m = /matrix\(([^)]+)\)/.exec(t);
		return m ? Number(m[1].split(',')[0]) : NaN;
	}, selector);
}

/** The viewer image's on-screen rectangle (post-transform), for anchor/pan math. */
export function imageRect(page: Page, selector = VIEWER_IMAGE): Promise<DOMRect> {
	return page.evaluate((sel) => {
		const all = document.querySelectorAll<HTMLElement>(sel);
		const el = all[all.length - 1]; // frontmost viewer (see renderedScale)
		if (!el) throw new Error(`imageRect: no element for ${sel}`);
		const r = el.getBoundingClientRect();
		return { x: r.x, y: r.y, width: r.width, height: r.height, top: r.top, left: r.left, right: r.right, bottom: r.bottom } as DOMRect;
	}, selector);
}

/** The RAW computed `transform` string on the frontmost viewer image — the exact
 *  `translate(x,y) scale(s)` matrix the browser painted. Two reads being equal is
 *  the "no jump" oracle (a degrade that reset or lurched changes the string). */
export function transformOf(page: Page, selector = VIEWER_IMAGE): Promise<string> {
	return page.evaluate((sel) => {
		const all = document.querySelectorAll<HTMLElement>(sel);
		const el = all[all.length - 1];
		if (!el) throw new Error(`transformOf: no element for ${sel}`);
		return getComputedStyle(el).transform;
	}, selector);
}

/**
 * The RENDERED scale once the image's `transform` transition has ENDED. A pinch
 * drops the transition (`.pinching`), but a discrete zoom / a toggle keeps the
 * 0.15s ease, so measuring immediately after one samples a mid-animation matrix.
 *
 * "Ended" is read from the transition itself — no live `transform` CSSTransition
 * on the element — NOT from two equal reads of the matrix. The fixpoint this
 * replaces accepted a mid-transition value whenever the renderer produced no
 * frame between two polls, which under an 8-worker load it did on ~9% of runs of
 * the touch spec's pre-zoom (BUG-3213: 11/120 settled between powers of
 * ZOOM_STEP, e.g. 1.34 on the way to 3.05).
 *
 * Two animation frames are awaited FIRST. Chromium delivers touch moves aligned
 * to frames, and a CDP `touchMove` resolves while the move can still be queued,
 * so without the flush a gesture's LAST step may not have reached the handlers
 * yet. The old fixpoint's own polling delay used to hide that. Once it was gone,
 * the pinch oracle read one step early on 17/120 loaded runs: exactly 6.25px off
 * in X, which is its 50px midpoint move split into 8 steps (BUG-3213).
 */
export async function settleScale(page: Page, selector = VIEWER_IMAGE): Promise<number> {
	await page.evaluate(
		() => new Promise<void>((r) => requestAnimationFrame(() => requestAnimationFrame(() => r())))
	);
	// Awaits each live transition's `finished` in the page rather than polling
	// from the test. expect.poll's 100/250/500ms backoff, paid once per zoom
	// step, stretched the zoom spec's 20-step zoomToMax toward its 30s budget
	// under load (BUG-3213: pan-clamp p90 18.7s → 23.6s, one timeout).
	await page.evaluate(async (sel) => {
		const all = document.querySelectorAll<HTMLElement>(sel);
		const el = all[all.length - 1];
		if (!el) throw new Error(`settleScale: no element for ${sel}`);
		for (;;) {
			// Flush style first: a transform written since the last style recalc has
			// not STARTED its transition yet, and getAnimations() would report none.
			void getComputedStyle(el).transform;
			const live = el
				.getAnimations()
				.filter(
					(a) =>
						a instanceof CSSTransition &&
						a.transitionProperty === 'transform' &&
						a.playState !== 'finished' &&
						a.playState !== 'idle'
				);
			if (live.length === 0) return;
			// A transition retargeted mid-flight is CANCELLED, which rejects
			// `finished`; loop and wait on its replacement.
			await Promise.all(live.map((a) => a.finished.catch(() => undefined)));
		}
	}, selector);
	return renderedScale(page, selector);
}

/**
 * A real MULTI-TOUCH driver over the Chrome DevTools Protocol (PLAN-2392 3d /
 * TASK-2519). Playwright's `page.touchscreen` is single-`tap` only, so genuine
 * two-finger pinch / 2→1 degrade / all-cancel gestures — the whole point of the
 * V3 device proof — need CDP's `Input.dispatchTouchEvent`, which injects real
 * touch through the compositor into the Lightbox's pointer handlers (as opposed
 * to synthesising `PointerEvent`s, which the unit suite already does).
 *
 * The semantics below are EMPIRICALLY PINNED to this Chromium (observed via
 * `pointerdown/up/cancel` listeners, not assumed):
 *
 *  • `down` / `move` carry the FULL active-point set. Adding a point on a
 *    `touchStart` promotes it (Chromium diffs the press against the prior frame);
 *    `moveAll` moves several fingers in ONE frame, the way a real spread does.
 *  • `lift(id)` sends `touchEnd` carrying the CHANGED (ending) point only —
 *    Chromium fires `pointerup` for THAT id while the others stay down. VERIFIED
 *    empirically against this Chromium (a `pointerup#<id>` listener fired for the
 *    named point, and the 2→1 leg's degrade — which needs a SURVIVING co-founder —
 *    arms green). Note this is the changed-touches convention, not the "remaining
 *    active set" the CDP prose implies: an EMPTY `touchPoints` lifts a lone finger
 *    (all-up), but a multi-touch lift MUST name the ending point, or `touchEnd:[]`
 *    would release BOTH founders and there would be no survivor to degrade onto.
 *  • `cancelAll()` is the ONLY cancel CDP exposes: `touchCancel` is
 *    all-or-nothing and fires `pointercancel` for EVERY active pointer at once.
 *    There is no per-pointer touchCancel, so the single-named-pointer
 *    `pointercancel` degrade stays a UNIT-level proof (direct PointerEvent
 *    dispatch); this class proves only the all-cancel teardown.
 */
export class CdpTouch {
	private pts = new Map<number, { x: number; y: number }>();
	private constructor(private readonly client: CDPSession) {}

	static async attach(page: Page): Promise<CdpTouch> {
		return new CdpTouch(await page.context().newCDPSession(page));
	}

	private frame(): Array<{ id: number; x: number; y: number }> {
		return [...this.pts.entries()].map(([id, p]) => ({ id, x: p.x, y: p.y }));
	}

	/** Press a finger down at (x, y); sends `touchStart` with the full active set. */
	async down(id: number, x: number, y: number): Promise<void> {
		this.pts.set(id, { x, y });
		await this.client.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: this.frame() });
	}

	/** Move one finger; sends `touchMove` with the full active set. */
	async move(id: number, x: number, y: number): Promise<void> {
		this.pts.set(id, { x, y });
		await this.client.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: this.frame() });
	}

	/** Move several fingers in ONE frame — a genuine two-finger spread/converge. */
	async moveAll(next: Array<{ id: number; x: number; y: number }>): Promise<void> {
		for (const p of next) this.pts.set(p.id, { x: p.x, y: p.y });
		await this.client.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: this.frame() });
	}

	/** Lift ONE finger (the others stay down): `touchEnd` of the ending point. */
	async lift(id: number): Promise<void> {
		const p = this.pts.get(id);
		if (!p) return;
		this.pts.delete(id);
		await this.client.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [{ id, x: p.x, y: p.y }] });
	}

	/** A single-finger tap: down then up at the same point, no move. */
	async tap(x: number, y: number, id = 0): Promise<void> {
		await this.down(id, x, y);
		await this.lift(id);
	}

	/** Cancel EVERY active pointer at once (CDP `touchCancel` is all-or-nothing). */
	async cancelAll(): Promise<void> {
		await this.client.send('Input.dispatchTouchEvent', { type: 'touchCancel', touchPoints: [] });
		this.pts.clear();
	}
}

export function itemUrl(fixture: SuiteFixture, slug: string): string {
	return `/${fixture.adminUsername}/${fixture.workspaceSlug}/docs/${slug}`;
}

export function collectionUrl(fixture: SuiteFixture, query = ''): string {
	return `/${fixture.adminUsername}/${fixture.workspaceSlug}/docs${query}`;
}

/**
 * Create a fresh, isolated workspace owned by the admin (PLAN-2392 3c-iii U5).
 * The suite runs fully parallel against ONE server on ONE shared workspace, so
 * its SSE stream carries every other spec's mutations — which starves the
 * delta-sync cursor (a competing sync landing in the same second advances it
 * past your own change, and the RFC3339-second `since` then drops it). A test
 * that depends on the `items_bulk_updated` → `sync_required` → `/changes` path
 * (the strip restore revalidation) must run on a stream NOTHING else touches.
 * `startup` seeds a `docs` collection so the doc + strip have a home.
 */
export async function createWorkspace(
	fixture: SuiteFixture,
	request: APIRequestContext,
	label: string
): Promise<{ slug: string }> {
	const resp = await request.post('/api/v1/workspaces', {
		headers: authJson(fixture),
		data: { name: `${label} ${Date.now()}`, template: 'startup' }
	});
	if (!resp.ok()) throw new Error(`workspace create failed (${resp.status()}): ${await resp.text()}`);
	return (await resp.json()) as { slug: string };
}

/** Seed a doc item in an explicit workspace (the isolated-workspace analogue of
 *  `seedDoc`, which is pinned to the shared suite workspace). */
export async function createDoc(
	fixture: SuiteFixture,
	request: APIRequestContext,
	wsSlug: string,
	title: string
): Promise<{ id: string; slug: string }> {
	const resp = await request.post(`/api/v1/workspaces/${wsSlug}/collections/docs/items`, {
		headers: authJson(fixture),
		data: { title, fields: '{}', content: '' }
	});
	if (!resp.ok()) throw new Error(`doc create failed (${resp.status()}): ${await resp.text()}`);
	return (await resp.json()) as { id: string; slug: string };
}

/** Upload a file bound to `itemId` so it lands in that item's strip. `ws`
 *  defaults to the shared suite workspace; pass it for an isolated workspace. */
export async function uploadAttachment(
	fixture: SuiteFixture,
	request: APIRequestContext,
	itemId: string,
	filename: string,
	mimeType = 'image/png',
	buffer: Buffer = REAL_PNG,
	ws: string = fixture.workspaceSlug
): Promise<string> {
	const resp = await request.post(
		`/api/v1/workspaces/${ws}/attachments?item_id=${encodeURIComponent(itemId)}`,
		{
			headers: { Authorization: `Bearer ${fixture.apiToken}` },
			multipart: { file: { name: filename, mimeType, buffer } }
		}
	);
	if (!resp.ok()) throw new Error(`upload failed (${resp.status()}): ${await resp.text()}`);
	return ((await resp.json()) as { id: string }).id;
}

/** Post a comment on `itemSlug`; `body` is markdown. */
export async function postComment(
	fixture: SuiteFixture,
	request: APIRequestContext,
	itemSlug: string,
	body: string
): Promise<void> {
	const resp = await request.post(
		`/api/v1/workspaces/${fixture.workspaceSlug}/items/${itemSlug}/comments`,
		{
			headers: {
				Authorization: `Bearer ${fixture.apiToken}`,
				'Content-Type': 'application/json'
			},
			data: { body }
		}
	);
	if (!resp.ok()) throw new Error(`comment failed (${resp.status()}): ${await resp.text()}`);
}

/**
 * Create a throwaway collection in the suite workspace.
 *
 * Two of these tests need a list (or a `collection_updated` broadcast) that
 * NOTHING ELSE touches: the suite runs fully parallel against one server, so
 * the shared `docs` list gains rows from other specs mid-test — which is
 * exactly the interference the pre-existing `pane-a11y-focus` j/k test suffers
 * from. Isolating the collection removes the whole class.
 */
export async function createCollection(
	fixture: SuiteFixture,
	request: APIRequestContext,
	name: string
): Promise<{ slug: string }> {
	const resp = await request.post(`/api/v1/workspaces/${fixture.workspaceSlug}/collections`, {
		headers: authJson(fixture),
		data: { name }
	});
	if (!resp.ok()) throw new Error(`collection create failed (${resp.status()}): ${await resp.text()}`);
	return (await resp.json()) as { slug: string };
}

/**
 * Best-effort cleanup. It WARNS rather than throws on failure, deliberately:
 * every caller runs it from a `finally`, and an exception thrown there would
 * REPLACE the test's real failure with a cleanup error. A leaked scratch
 * collection is visible in the warning and harmless to later specs; a
 * swallowed assertion failure is neither.
 */
export async function deleteCollection(
	fixture: SuiteFixture,
	request: APIRequestContext,
	slug: string
): Promise<void> {
	try {
		const resp = await request.delete(
			`/api/v1/workspaces/${fixture.workspaceSlug}/collections/${slug}`,
			{ headers: { Authorization: `Bearer ${fixture.apiToken}` } }
		);
		if (!resp.ok()) {
			console.warn(`[attachment-viewer] leaked collection ${slug}: delete returned ${resp.status()}`);
		}
	} catch (err) {
		// A REJECTED request (the context is torn down after a timeout, say) would
		// propagate out of the caller's `finally` and replace the real failure,
		// which is the whole thing this helper exists to avoid.
		console.warn(`[attachment-viewer] leaked collection ${slug}: ${String(err)}`);
	}
}

/** Same contract as {@link deleteCollection}, for a scratch workspace. */
export async function deleteWorkspace(
	fixture: SuiteFixture,
	request: APIRequestContext,
	slug: string
): Promise<void> {
	try {
		const resp = await request.delete(`/api/v1/workspaces/${slug}`, {
			headers: { Authorization: `Bearer ${fixture.apiToken}` }
		});
		if (!resp.ok()) {
			console.warn(`[attachment-viewer] leaked workspace ${slug}: delete returned ${resp.status()}`);
		}
	} catch (err) {
		console.warn(`[attachment-viewer] leaked workspace ${slug}: ${String(err)}`);
	}
}

/** Create an item in an arbitrary collection of the suite workspace. */
export async function createItem(
	fixture: SuiteFixture,
	request: APIRequestContext,
	collectionSlug: string,
	title: string
): Promise<{ id: string; slug: string; ref: string }> {
	const resp = await request.post(
		`/api/v1/workspaces/${fixture.workspaceSlug}/collections/${collectionSlug}/items`,
		{ headers: authJson(fixture), data: { title, fields: '{}', content: '' } }
	);
	if (!resp.ok()) throw new Error(`item create failed (${resp.status()}): ${await resp.text()}`);
	return (await resp.json()) as { id: string; slug: string; ref: string };
}

export function authJson(fixture: SuiteFixture): Record<string, string> {
	return {
		Authorization: `Bearer ${fixture.apiToken}`,
		'Content-Type': 'application/json'
	};
}

/**
 * Archive (soft-delete) an item via the SINGLE-item endpoint (PLAN-2392 3c-iii
 * U5). `DELETE /items/{slug}` sets `deleted_at`; the item GET still returns it,
 * so the page stays up with its archived banner. Emits the per-item
 * `item_archived` SSE.
 */
export async function archiveItem(
	fixture: SuiteFixture,
	request: APIRequestContext,
	slug: string,
	ws: string = fixture.workspaceSlug
): Promise<void> {
	const resp = await request.delete(`/api/v1/workspaces/${ws}/items/${slug}`, {
		headers: { Authorization: `Bearer ${fixture.apiToken}` }
	});
	if (!resp.ok()) throw new Error(`archive failed (${resp.status()}): ${await resp.text()}`);
}

/**
 * Restore an archived item via the SINGLE-item endpoint (PLAN-2392 3c-iii U5).
 * `POST /items/{slug}/restore` clears `deleted_at`. Emits the per-item
 * `item_restored` SSE.
 */
export async function restoreItem(
	fixture: SuiteFixture,
	request: APIRequestContext,
	slug: string,
	ws: string = fixture.workspaceSlug
): Promise<void> {
	const resp = await request.post(`/api/v1/workspaces/${ws}/items/${slug}/restore`, {
		headers: { Authorization: `Bearer ${fixture.apiToken}` }
	});
	if (!resp.ok()) throw new Error(`restore failed (${resp.status()}): ${await resp.text()}`);
}

/**
 * Bulk archive / restore via the LANE endpoint (PLAN-2392 3c-iii U5 / TASK-2511
 * seam). `POST /items/bulk` emits ONE `items_bulk_updated` SSE per affected
 * collection — carrying NO `item_id` (it routes only to `sync_required`). That
 * is the exact path the prop-driven strip/timeline reconciliation must cover
 * that a per-item `item_archived`/`item_restored` subscription would miss, so
 * the U5 restore leg drives at least one transition through here.
 */
export async function bulkItems(
	fixture: SuiteFixture,
	request: APIRequestContext,
	op: 'archive' | 'restore',
	ids: string[],
	ws: string = fixture.workspaceSlug
): Promise<void> {
	const resp = await request.post(`/api/v1/workspaces/${ws}/items/bulk`, {
		headers: authJson(fixture),
		data: { op, ids }
	});
	if (!resp.ok()) throw new Error(`bulk ${op} failed (${resp.status()}): ${await resp.text()}`);
}

/**
 * Drop a file onto the live editor, the way a user does — the upload plugin
 * listens for a real `drop` with a DataTransfer. Same shape as
 * `item-attachment-strip.spec.ts`, which predates this module.
 */
export async function dropFileIntoEditor(
	page: Page,
	filename: string,
	base64: string,
	mimeType = 'image/png',
	editorSelector = '.editor-content .ProseMirror'
): Promise<void> {
	const target = page.locator(editorSelector).first();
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

/**
 * Can `selector` actually TAKE focus right now?
 *
 * This is the inertness oracle for the whole suite: an inert element (or one
 * inside an inert subtree) refuses `focus()` silently, and jsdom's polyfill
 * cannot reproduce that — it only toggles the attribute. Asserting the
 * ATTRIBUTE would pass against a manager that wrote `inert` on the wrong
 * elements; asserting focusability cannot.
 */
export function isFocusable(page: Page, selector: string): Promise<boolean> {
	return page.evaluate((sel) => {
		const el = document.querySelector<HTMLElement>(sel);
		if (!el) throw new Error(`isFocusable: no element for ${sel}`);
		const before = document.activeElement;
		el.focus();
		const took = document.activeElement === el;
		if (!took && before instanceof HTMLElement) before.focus();
		return took;
	}, selector);
}

/** Is focus inside the frontmost `.attachment-viewer`? */
export function activeInViewer(page: Page): Promise<boolean> {
	return page.evaluate(() => {
		const viewers = Array.from(document.querySelectorAll('.attachment-viewer'));
		const front = viewers[viewers.length - 1];
		return !!front && !!document.activeElement && front.contains(document.activeElement);
	});
}

/**
 * Append a focusable PROBE button to every `<body>` child and report which of
 * them can take focus right now.
 *
 * Why probes at all: the app's own body children are mostly portal roots that
 * are empty (or `display: none`) between overlays, so "nothing in them is
 * focusable" would be true with or without a backdrop. A probe makes each
 * child's inertness observable INDEPENDENTLY of what the app happens to have
 * rendered there.
 *
 * Returns one entry per body child in document order. `viewer` marks the
 * viewer's own root so a caller can assert the exemption.
 */
interface BodyChildProbe {
	index: number;
	viewer: boolean;
	inert: boolean;
	probeFocusable: boolean;
	/** false for the `display: none` portal roots, where focusability proves nothing. */
	probeMeaningful: boolean;
}

function probeBodyChildren(page: Page): Promise<BodyChildProbe[]> {
	return page.evaluate(() => {
		const results: BodyChildProbe[] = [];
		Array.from(document.body.children).forEach((child, index) => {
			let probe = child.querySelector<HTMLButtonElement>(':scope > [data-viewer-probe]');
			if (!probe) {
				probe = document.createElement('button');
				probe.dataset.viewerProbe = String(index);
				probe.textContent = 'probe';
				// Fixed + on-screen so nothing about layout (a zero-size or
				// off-screen parent) is what makes it unfocusable.
				probe.style.cssText = 'position:fixed;top:0;left:0;opacity:0;';
				child.appendChild(probe);
			}
			const before = document.activeElement;
			probe.focus();
			const probeFocusable = document.activeElement === probe;
			if (!probeFocusable && before instanceof HTMLElement) before.focus();
			results.push({
				index,
				viewer: child.classList.contains('attachment-viewer'),
				inert: child.hasAttribute('inert'),
				probeFocusable,
				// A probe inside a `display: none` root is unfocusable for reasons
				// that have nothing to do with the backdrop; the caller must not
				// count it as evidence either way.
				probeMeaningful: getComputedStyle(child).display !== 'none'
			});
		});
		return results;
	}) as Promise<BodyChildProbe[]>;
}

/**
 * Every body child except the viewer must be inert, and every MEANINGFUL probe
 * outside the viewer must have lost focusability — while the viewer's own
 * probe keeps it.
 *
 * `minMeaningful` guards against the whole assertion going vacuous if the app
 * shell ever stops rendering the children this depends on. ONE is the floor,
 * not the observed count: `<body>` has four children on these pages (the
 * SvelteKit `display: contents` wrapper, an offscreen portal root, and two
 * `display: none` portal roots), but only the wrapper is guaranteed — and it
 * is the one whose inertness the app depends on. Requiring more would turn an
 * unrelated portal change into a failure of this assertion.
 */
export async function expectBackgroundInert(page: Page, minMeaningful = 1): Promise<void> {
	const probes = await probeBodyChildren(page);
	const viewers = probes.filter((p) => p.viewer);
	expect(viewers.length, 'a viewer body child must exist').toBeGreaterThan(0);
	const background = probes.filter((p) => !p.viewer);
	const meaningful = background.filter((p) => p.probeMeaningful);
	expect(
		meaningful.length,
		'the focusability half of this assertion needs at least one laid-out background body child'
	).toBeGreaterThanOrEqual(minMeaningful);
	for (const p of background) {
		expect(p.inert, `body child ${p.index} must be inert while a viewer is open`).toBe(true);
		if (p.probeMeaningful) {
			expect(
				p.probeFocusable,
				`an injected button in body child ${p.index} must be unreachable`
			).toBe(false);
		}
	}
	// The FRONTMOST viewer stays interactive. A background viewer (two stacked)
	// is inert like everything else, which is asserted where that case is set up.
	const front = viewers[viewers.length - 1];
	expect(front.inert, 'the frontmost viewer must not be inert').toBe(false);
	expect(front.probeFocusable, 'the frontmost viewer must stay reachable').toBe(true);
}

/**
 * Try to move focus to `selector` and report whether it took — WITHOUT leaving
 * focus there if it did. The counterpart to {@link isFocusable} for "prove the
 * background really is unreachable" assertions inside a Tab-trap test, where
 * observing only that Tab stayed put would also pass against a JS trap running
 * over a background that is not actually inert.
 */
export async function focusAttemptTakes(page: Page, selector: string): Promise<boolean> {
	return page.evaluate((sel) => {
		const el = document.querySelector<HTMLElement>(sel);
		if (!el) throw new Error(`focusAttemptTakes: no element for ${sel}`);
		const before = document.activeElement;
		el.focus();
		const took = document.activeElement === el;
		if (before instanceof HTMLElement) before.focus();
		return took;
	}, selector);
}

/** Remove every injected probe so a later assertion can't trip over them. */
export function clearProbes(page: Page): Promise<void> {
	return page.evaluate(() => {
		document.querySelectorAll('[data-viewer-probe]').forEach((p) => p.remove());
	});
}
