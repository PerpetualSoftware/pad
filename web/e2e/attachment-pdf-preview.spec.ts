import { test, expect } from './fixtures';
import type { Locator, Page, Response } from '@playwright/test';
import { readFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { browserLogin, seedDoc } from './lib/collab-helpers';
import {
	CdpTouch,
	DESKTOP,
	TILE,
	VIEWER,
	VIEWER_COUNTER,
	VIEWER_FALLBACK,
	VIEWER_SHEET,
	itemUrl,
	uploadAttachment,
	viewerDialog
} from './lib/attachment-viewer';
import {
	buildHostilePdf,
	buildJapanesePdf,
	buildLinksPdf,
	buildMultiPagePdf,
	buildOversizeImagePdf,
	buildPaddedPdf,
	buildPostScriptFunctionPdf,
	buildStandardFontsPdf,
	buildTextPdf
} from './lib/pdf-fixtures';

/**
 * THE IN-PANE PDF VIEWER, IN A REAL BROWSER AGAINST THE BUILT BINARY
 * (TASK-4075, CONVE-34).
 *
 * jsdom has no CSP, no worker and no canvas, and the failure this slice is most
 * likely to have is production-only: pdf.js running under Pad's real headers.
 * Everything here is therefore read from the real server's real responses.
 *
 * THE INSTRUMENT, AND WHY IT IS BUILT THE WAY IT IS. A `securitypolicyviolation`
 * listener on the DOCUMENT cannot see a Worker's violations: measured, a module
 * worker's blocked `WebAssembly` compile and `new Function` are reported to the
 * WORKER's scope only, and the document listener saw nothing. So this spec puts
 * a listener inside the worker itself (the pdf.js worker is our own asset, and
 * the route below prepends one line to it) and reads it back through the worker's
 * console. The control leg proves that instrument can fail: the same page with
 * wasm forced back on must record the `wasm-eval` violation. A listener that
 * cannot see the failure is not a test.
 */

const HERE = dirname(fileURLToPath(import.meta.url));
const PDF_FIXTURES = resolve(HERE, 'fixtures', 'pdf');

const ARM = `${VIEWER} .lightbox-pdf`;
const CANVAS = `${ARM} canvas`;
const TEXT_LAYER = `${ARM} .textLayer`;
const LINKS = `${ARM} .attachment-pdf-links`;
const SCROLL = `${ARM} .attachment-pdf-scroll`;
const STATUS = `${ARM} .attachment-pdf-sr`;

/** The worker-scope listener, prepended to the pdf.js worker module. */
const WORKER_PROBE =
	"self.addEventListener('securitypolicyviolation', (e) => console.error('PADCSP ' + e.violatedDirective + ' ' + e.blockedURI));\n";

// Intercept MessageHandler's listener before pdf.js registers it. The worker
// stays alive but cannot process Terminate after it starts page two.
const STALL_PAGE_TWO = `
{
	const listen = self.addEventListener.bind(self);
	self.addEventListener = (type, callback, options) => {
		if (type !== 'message') return listen(type, callback, options);
		listen(type, (event) => {
			const message = event.data;
			if (message.action === 'GetOperatorList' && message.data.pageIndex === 1) {
				// The port has both worker and document listeners. Keep the same
				// message from entering another loop when termination interrupts this one.
				event.stopImmediatePropagation();
				console.info('PDF page two stalled');
				while (true) {}
			}
			callback.call(self, event);
		}, options);
	};
}
`;

interface Instrument {
	/** Every CSP violation seen, document or worker, as `where:directive blocked`. */
	violations: string[];
	/** Console errors and page errors that are not CSP violations. */
	errors: string[];
	workerUrls: string[];
	/** Dialogs, popups and top-level navigations: none may happen. */
	dialogs: string[];
	popups: string[];
	navigations: string[];
	requests: string[];
	/** Responses >= 400 for the viewer's own assets and downloads. */
	badResponses: string[];
	/**
	 * Console WARNINGS, page and worker. Filled only when the caller opts in
	 * (`collectWarnings`): pdf.js warns about plenty that is harmless, so no spec's pass
	 * condition may depend on this list except through a filter naming one message.
	 */
	warnings: string[];
}

interface InstrumentOpts {
	forceWasm?: boolean;
	stallPageTwo?: boolean;
	/** Record console warnings into `warnings` (E6 only). */
	collectWarnings?: boolean;
	/** CONTROL for E6: make every FontFace fail to load, as a blocked or corrupt font would. */
	rejectFontFace?: boolean;
}

/** The one warning E6 asserts on: pdf.js logs it when `FontFace.loaded` rejects. */
const FONT_LOAD_FAILURE = 'Warning: Failed to load font';

function fontLoadFailures(inst: Instrument): string[] {
	return inst.warnings.filter((w) => w.includes(FONT_LOAD_FAILURE));
}

/**
 * The ONE point at which E6 and its control read the warnings: right after
 * `painted()`, with a single read (no poll). The setTimeout(0) flush is
 * belt-and-braces only; what proves the read is not early is the control leg,
 * which asserts the warning at this same point on the same path.
 */
async function fontLoadFailuresAfterPaint(page: Page, inst: Instrument): Promise<string[]> {
	await page.evaluate(() => new Promise<void>((r) => setTimeout(r, 0)));
	return fontLoadFailures(inst);
}

async function instrument(page: Page, opts: InstrumentOpts = {}): Promise<Instrument & { wasmRewrites: () => number }> {
	const inst: Instrument = { violations: [], errors: [], workerUrls: [], dialogs: [], popups: [], navigations: [], requests: [], badResponses: [], warnings: [] };
	let rewrites = 0;
	await page.addInitScript(() => {
		(window as unknown as { __csp: string[] }).__csp = [];
		document.addEventListener('securitypolicyviolation', (e) => {
			(window as unknown as { __csp: string[] }).__csp.push(`doc:${e.violatedDirective} ${e.blockedURI}`);
		});
	});
	if (opts.rejectFontFace) {
		// Both promises a consumer can wait on reject, and `document.fonts.add` is untouched.
		await page.addInitScript(() => {
			const Native = window.FontFace;
			class RejectingFontFace extends Native {
				get loaded(): Promise<FontFace> {
					return Promise.reject(new Error('injected font load failure'));
				}
				load(): Promise<FontFace> {
					return Promise.reject(new Error('injected font load failure'));
				}
			}
			window.FontFace = RejectingFontFace as unknown as typeof FontFace;
		});
	}
	// The worker-scope listener. Fetch the real asset (under the real CSP headers)
	// and prepend the probe: nothing else about the response changes.
	await page.route(/pdf\.worker\.min.*\.mjs/, async (route) => {
		const response = await route.fetch();
		await route.fulfill({ response, body: WORKER_PROBE + (opts.stallPageTwo ? STALL_PAGE_TWO : '') + (await response.text()) });
	});
	if (opts.forceWasm) {
		// CONTROL: flip the one option the viewer sets, in the emitted chunk.
		await page.route(/\/_app\/immutable\/.*\.js$/, async (route) => {
			const response = await route.fetch();
			const body = await response.text();
			if (!/useWasm:\s*!1/.test(body)) return route.fulfill({ response, body });
			rewrites++;
			await route.fulfill({ response, body: body.replace(/useWasm:\s*!1/g, 'useWasm:!0') });
		});
	}
	page.on('worker', (w) => {
		inst.workerUrls.push(w.url());
		w.on('console', (m) => {
			const t = m.text();
			if (opts.collectWarnings && m.type() === 'warning') inst.warnings.push(`worker: ${t}`);
			if (t.startsWith('PADCSP ')) inst.violations.push(`worker:${t.slice(7)}`);
			else if (m.type() === 'error') inst.errors.push(`worker console: ${t}`);
		});
	});
	page.on('console', (m) => {
		if (opts.collectWarnings && m.type() === 'warning') inst.warnings.push(m.text());
		if (m.type() !== 'error') return;
		const t = m.text();
		if (/Content Security Policy|Refused to/i.test(t)) inst.violations.push(`console:${t.slice(0, 160)}`);
		// A bare "Failed to load resource" names no URL and the app makes unrelated 404s of
		// its own (an item's `/builtin` probe): the responses are checked by URL below.
		else if (!/^Failed to load resource/.test(t)) inst.errors.push(`console: ${t.slice(0, 160)}`);
	});
	page.on('response', (r) => {
		if (r.status() >= 400 && /\/_app\/|\/attachments\//.test(r.url())) inst.badResponses.push(`${r.status()} ${r.url()}`);
	});
	page.on('pageerror', (e) => inst.errors.push(`pageerror: ${String(e).slice(0, 160)}`));
	page.on('dialog', async (d) => {
		inst.dialogs.push(`${d.type()}: ${d.message()}`);
		await d.dismiss();
	});
	page.context().on('page', (p) => inst.popups.push(p.url()));
	page.on('popup', (p) => inst.popups.push(p.url()));
	page.on('framenavigated', (f) => {
		if (f === page.mainFrame()) inst.navigations.push(f.url());
	});
	page.on('request', (r) => inst.requests.push(`${r.method()} ${r.url()}`));
	return Object.assign(inst, { wasmRewrites: () => rewrites });
}

/** The document-level violations, plus the instrument's worker-scope ones. */
async function allViolations(page: Page, inst: Instrument): Promise<string[]> {
	const doc = await page.evaluate(() => (window as unknown as { __csp?: string[] }).__csp ?? []);
	return [...doc, ...inst.violations];
}

/**
 * The E6 control: the same PDF without its embedded TrueType program. A same-length
 * rename of the one `/FontFile2` key leaves every byte offset in place.
 */
function stripFontProgram(pdf: Buffer): Buffer {
	const key = Buffer.from('/FontFile2', 'latin1');
	const out = Buffer.from(pdf);
	let at = out.indexOf(key);
	let n = 0;
	while (at !== -1) {
		out.write('/FontFileX', at, 'latin1');
		n++;
		at = out.indexOf(key, at + key.length);
	}
	expect(n, 'the fixture carries exactly one embedded TrueType program').toBe(1);
	return out;
}

interface Paint {
	w: number;
	h: number;
	/** Count of drawn pixels that are not near-white. */
	ink: number;
	/** Mean red of the inked pixels (0 when none): tells one page's fill from another's. */
	meanRed: number;
	/** FNV-1a over every pixel byte: equal only for identical bitmaps. */
	hash: number;
}

function paint(page: Page, selector = CANVAS): Promise<Paint> {
	return page.evaluate((sel) => {
		const c = document.querySelector<HTMLCanvasElement>(sel);
		if (!c) return { w: 0, h: 0, ink: 0, meanRed: 0, hash: 0 };
		const { data } = c.getContext('2d')!.getImageData(0, 0, c.width, c.height);
		let ink = 0;
		let red = 0;
		let hash = 2166136261;
		for (let i = 0; i < data.length; i += 4) {
			hash = Math.imul(hash ^ data[i] ^ (data[i + 1] << 8) ^ (data[i + 2] << 16), 16777619) >>> 0;
			// A canvas nobody has drawn on is transparent black: no ink (BUG-5277).
			if (data[i + 3] > 0 && (data[i] < 245 || data[i + 1] < 245 || data[i + 2] < 245)) {
				ink++;
				red += data[i];
			}
		}
		return { w: c.width, h: c.height, ink, meanRed: ink ? red / ink : 0, hash };
	}, selector);
}

/**
 * Click the page canvas at the fraction (fx, fy) of its size, after scrolling that
 * point to the middle of the scroll region, and first prove the point hits the page
 * (TASK-4075 r6a-L2): a click off the canvas or below the viewport hits nothing, and
 * every negative asserted after it would then hold vacuously.
 */
async function clickCanvasAt(page: Page, fx: number, fy: number): Promise<void> {
	await page.locator(CANVAS).evaluate((el, fy) => {
		const scroller = el.closest('.attachment-pdf-scroll') as HTMLElement;
		const r = el.getBoundingClientRect();
		const s = scroller.getBoundingClientRect();
		scroller.scrollTop += r.top + r.height * fy - (s.top + s.height / 2);
	}, fy);
	const box = (await page.locator(CANVAS).boundingBox())!;
	const x = box.x + box.width * fx;
	const y = box.y + box.height * fy;
	const onCanvas = await page.evaluate(
		([x, y]) => {
			const hit = document.elementFromPoint(x, y);
			return !!hit?.closest('.lightbox-pdf .textLayer') &&
				document.elementsFromPoint(x, y).includes(document.querySelector('.lightbox-pdf canvas')!);
		},
		[x, y]
	);
	expect(onCanvas, `the click point (${fx}, ${fy}) is on the canvas, in view`).toBe(true);
	await page.mouse.click(x, y);
}

async function dragSelect(page: Page, text: string) {
	const line = page.locator(TEXT_LAYER).getByText(text, { exact: true });
	await expect(line).toBeVisible();
	const { x, y, width, height } = (await line.boundingBox())!;
	await page.mouse.move(x + 1, y + height / 2);
	await page.mouse.down();
	await page.mouse.move(x + width - 1, y + height / 2, { steps: 16 });
	await page.mouse.move(x + width + 12, y + height / 2);
	await expect(page.locator(TEXT_LAYER)).toHaveClass(/selecting/);
	await page.mouse.up();
	await expect(page.locator(TEXT_LAYER)).not.toHaveClass(/selecting/);
	const selected = await page.evaluate(() => getSelection()?.toString());
	expect(selected).toBe(text);
	return selected;
}

async function expectExternalLink(anchor: Locator, href: string) {
	await expect(anchor).toHaveAttribute('href', href);
	await expect(anchor).toHaveAttribute('target', '_blank');
	await expect(anchor).toHaveAttribute('rel', 'noopener noreferrer nofollow');
	await expect(anchor).toHaveAttribute('referrerpolicy', 'no-referrer');
	await expect(anchor).toHaveAttribute('data-sveltekit-preload-data', 'off');
	await expect(anchor).toHaveAttribute('title', href);
	await expect(anchor).toHaveAttribute('aria-label', `Open link: ${href}`);
}

async function expectAlignedText(page: Page) {
	const layer = page.locator(TEXT_LAYER);
	await expect(layer.locator('.endOfContent')).toBeAttached();
	await expect(layer.locator('span').first()).toHaveCSS('user-select', 'text');
	const canvas = (await page.locator(CANVAS).boundingBox())!;
	const text = (await layer.boundingBox())!;
	for (const key of ['x', 'y', 'width', 'height'] as const) {
		expect(Math.abs(text[key] - canvas[key]), key).toBeLessThanOrEqual(1);
	}
	return canvas.width;
}

/**
 * Wait for the current page to be painted, not merely mounted, and return the reading
 * that proved it. Two equal readings in a row rule out a half-drawn page.
 */
async function painted(page: Page, min = 500): Promise<Paint> {
	let last: Paint | undefined;
	await expect
		.poll(
			async () => {
				const before = last;
				last = await paint(page);
				return last.ink > min && last.hash === before?.hash;
			},
			{ timeout: 15_000, intervals: [100], message: `the page is painted (over ${min} inked pixels) and settled` }
		)
		.toBe(true);
	return last!;
}

async function openPdf(
	page: Page,
	fixture: Parameters<typeof seedDoc>[0],
	request: Parameters<typeof seedDoc>[1],
	title: string,
	files: { name: string; bytes: Buffer }[]
): Promise<{ ids: string[] }> {
	await browserLogin(page);
	const doc = await seedDoc(fixture, request, title);
	const ids: string[] = [];
	for (const f of files) ids.push(await uploadAttachment(fixture, request, doc.id, f.name, 'application/pdf', f.bytes));
	await page.goto(itemUrl(fixture, doc.slug));
	await expect(page.locator(TILE)).toHaveCount(files.length);
	await page.locator(`${TILE}[aria-label*="${files[0].name}"]`).click();
	await expect(page.locator(ARM)).toBeVisible();
	return { ids };
}

test.describe('attachment viewer — in-pane PDF (TASK-4075), desktop', () => {
	test.describe.configure({ timeout: 90_000 });
	test.beforeEach(async ({ page }, testInfo) => {
		test.skip(testInfo.project.name !== 'desktop-chromium', 'desktop legs only');
		await page.setViewportSize(DESKTOP);
	});

	test('dragging across the first line selects and copies only plain text', async ({ page, fixture, request }) => {
		await page.context().grantPermissions(['clipboard-read', 'clipboard-write']);
		const inst = await instrument(page);
		await openPdf(page, fixture, request, 'PDF selection', [{ name: 'text.pdf', bytes: buildTextPdf() }]);
		const selected = await dragSelect(page, 'Pad text layer alpha');
		await page.keyboard.press('ControlOrMeta+c');
		expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(selected);
		expect(await page.evaluate(async () => (await navigator.clipboard.read()).flatMap((item) => item.types))).toEqual(['text/plain']);
		expect(await allViolations(page, inst)).toEqual([]);
		expect(inst.errors).toEqual([]);
	});

	for (const rotate of [0, 90] as const) {
		test(`the text layer matches the canvas at 100% and 200% with rotation ${rotate}`, async ({ page, fixture, request }) => {
			const inst = await instrument(page);
			await openPdf(page, fixture, request, 'PDF alignment', [{ name: 'text.pdf', bytes: buildTextPdf({ rotate }) }]);
			await expect(page.locator(TEXT_LAYER)).toHaveAttribute('data-main-rotation', String(rotate));
			const width = await expectAlignedText(page);
			for (let i = 0; i < 3; i++) await page.getByRole('button', { name: 'Zoom in' }).click();
			await expect(page.locator(`${ARM} .attachment-pdf-zoom`)).toHaveText('200%');
			expect(await expectAlignedText(page)).toBeCloseTo(width * 2, 0);
			expect(await allViolations(page, inst)).toEqual([]);
			expect(inst.errors).toEqual([]);
		});
	}

	test('E1: a real multi-page PDF paints, pages, and runs under the real CSP with NO violation in the document OR the worker', async ({ page, fixture, request }) => {
		const inst = await instrument(page);
		const { ids } = await openPdf(page, fixture, request, 'PDF E1', [{ name: 'report.pdf', bytes: buildMultiPagePdf(3) }]);

		// THE SERVER'S OWN WORD for the type, not the fixture's declared one.
		const head = await request.head(`/api/v1/workspaces/${fixture.workspaceSlug}/attachments/${ids[0]}`, {
			headers: { Authorization: `Bearer ${fixture.apiToken}` }
		});
		expect(head.headers()['content-type']).toContain('application/pdf');

		await expect(page.locator(STATUS)).toHaveText('Page 1 of 3');
		const first = await painted(page);
		await expect(page.locator(VIEWER_FALLBACK)).toHaveCount(0);

		// Next: page 2 is a different fill, so a repaint is distinguishable from a stale canvas.
		await page.getByRole('button', { name: 'Next page' }).click();
		await expect(page.locator(STATUS)).toHaveText('Page 2 of 3');
		await expect.poll(async () => (await paint(page)).meanRed, { timeout: 15_000 }).not.toBeCloseTo(first.meanRed, 0);
		// PageDown / PageUp page the document; Left/Right stay gallery paging (one entry: inert).
		await page.keyboard.press('PageDown');
		await expect(page.locator(STATUS)).toHaveText('Page 3 of 3');
		await page.keyboard.press('PageUp');
		await expect(page.locator(STATUS)).toHaveText('Page 2 of 3');
		await page.getByRole('button', { name: 'Previous page' }).click();
		await expect(page.locator(STATUS)).toHaveText('Page 1 of 3');
		await expect.poll(async () => (await paint(page)).meanRed, { timeout: 15_000 }).toBeCloseTo(first.meanRed, 0);

		// THE WORKER LOADED, for real. pdf.js falls back to running its worker on the
		// main thread when a Worker cannot start, which would pass every pixel check
		// above while exercising none of the worker CSP path.
		expect(inst.workerUrls.some((u) => /pdf\.worker\.min.*\.mjs/.test(u)), `workers: ${inst.workerUrls}`).toBe(true);

		expect(await allViolations(page, inst), 'CSP violations (document + worker scope)').toEqual([]);
		expect(inst.errors, 'console / page errors').toEqual([]);
		expect(inst.badResponses, 'failed asset or download responses').toEqual([]);
		// Never navigated, framed or blob'd.
		await expect(page.locator(`${ARM} :is(iframe, embed, object, a)`)).toHaveCount(0);
		expect(inst.requests.filter((r) => r.includes('blob:'))).toEqual([]);
	});

	test('E1 control: the instrument DOES see a worker-scope violation when wasm is forced back on', async ({ page, fixture, request }) => {
		// A PDF with a PostScript calculator function: with wasm on, pdf.js compiles it
		// to a generated wasm module, which the CSP (no 'wasm-unsafe-eval') refuses.
		const inst = await instrument(page, { forceWasm: true });
		await openPdf(page, fixture, request, 'PDF E1 control', [{ name: 'ps.pdf', bytes: buildPostScriptFunctionPdf() }]);
		await expect.poll(() => inst.violations.length + 0, { timeout: 15_000 }).toBeGreaterThan(0);
		// The probe is not vacuous: the rewrite really happened...
		expect(inst.wasmRewrites(), 'the useWasm option was rewritten in exactly the chunk that sets it').toBeGreaterThan(0);
		// ...and what it saw is a WORKER-scope wasm refusal, which the document listener cannot see.
		expect(inst.violations.join('\n')).toMatch(/worker:script-src wasm-eval/);
		expect(await page.evaluate(() => (window as unknown as { __csp: string[] }).__csp)).toEqual([]);
	});

	for (const [name, build, assets] of [
		['Japanese', buildJapanesePdf, ['cmaps/90ms-RKSJ-H.bcmap']],
		['standard fonts', buildStandardFontsPdf, ['standard_fonts/FoxitDingbats.pfb', 'standard_fonts/FoxitSymbol.pfb']]
	] as const) {
		test(`${name} text paints with the packaged pdf.js data`, async ({ page, fixture, request }) => {
			const inst = await instrument(page);
			const served = new Map<string, Response>();
			page.on('response', (r) => {
				if (r.url().includes('/_app/pdfjs/')) served.set(r.url(), r);
			});
			await openPdf(page, fixture, request, `PDF ${name}`, [{ name: 'text.pdf', bytes: build() }]);
			for (const asset of assets) {
				const url = new URL(`/_app/pdfjs/${asset}`, page.url()).href;
				await expect.poll(() => served.get(url)?.status(), { message: url }).toBe(200);
				const body = await served.get(url)!.body();
				expect(body.equals(readFileSync(resolve(HERE, '../node_modules/pdfjs-dist', asset))), asset).toBe(true);
			}
			await painted(page, 20);
			expect(await allViolations(page, inst)).toEqual([]);
			expect(inst.errors).toEqual([]);
			expect(inst.badResponses).toEqual([]);
		});
	}

	test('a stuck PDF worker closes and page three paints in a new worker', async ({ page, fixture, request }) => {
		await page.clock.install();
		const inst = await instrument(page, { stallPageTwo: true });
		await openPdf(page, fixture, request, 'PDF timeout', [{ name: 'pages.pdf', bytes: buildMultiPagePdf(3) }]);
		const first = await painted(page);
		const worker = page.workers().find((w) => w.url().includes('pdf.worker.min'))!;
		let closed = false;
		worker.on('close', () => (closed = true));
		const stalled = worker.waitForEvent('console', (m) => m.text() === 'PDF page two stalled');
		const next = page.getByRole('button', { name: 'Next page' });
		await next.click();
		await stalled;
		await page.clock.fastForward(30_000);
		const alert = page.locator(`${ARM} [role="alert"]`);
		await expect(alert).toHaveText("This page couldn't be drawn.");
		await page.clock.fastForward(1000);
		await expect.poll(() => closed).toBe(true);
		await expect.poll(() => inst.workerUrls.filter((url) => url === worker.url())).toHaveLength(2);
		await next.click();
		await expect(page.locator(STATUS)).toHaveText('Page 3 of 3');
		// getImageData requires a nonzero canvas after the timeout reset.
		await expect(page.locator(CANVAS)).toBeVisible();
		expect((await painted(page)).meanRed).toBeGreaterThan(first.meanRed + 100);
		await expect(alert).toHaveCount(0);
		expect(await allViolations(page, inst)).toEqual([]);
		expect(inst.errors).toEqual([]);
	});

	test('a page opened in a hidden tab is not timed out and draws when the tab is shown', async ({ page, fixture, request }) => {
		await page.clock.install();
		// Playwright cannot background a tab, so stand in for the two things a
		// hidden one changes: visibilityState and paused animation frames.
		await page.addInitScript(() => {
			let hidden = false;
			const waiting: FrameRequestCallback[] = [];
			const frame = window.requestAnimationFrame.bind(window);
			window.requestAnimationFrame = (cb) => (hidden ? waiting.push(cb) : frame(cb));
			Object.defineProperty(document, 'visibilityState', { get: () => (hidden ? 'hidden' : 'visible') });
			(window as unknown as { __setHidden: (h: boolean) => void }).__setHidden = (h) => {
				hidden = h;
				document.dispatchEvent(new Event('visibilitychange'));
				if (!h) for (const cb of waiting.splice(0)) frame(cb);
			};
		});
		const setHidden = (h: boolean) =>
			page.evaluate((h) => (window as unknown as { __setHidden: (h: boolean) => void }).__setHidden(h), h);
		const inst = await instrument(page);
		await openPdf(page, fixture, request, 'PDF hidden tab', [{ name: 'pages.pdf', bytes: buildMultiPagePdf(3) }]);
		const first = await painted(page);
		await setHidden(true);
		await page.getByRole('button', { name: 'Next page' }).click();
		await expect(page.locator(STATUS)).toHaveText('Page 2 of 3');
		// Sizing the canvas cleared it, so no ink means the page started and is waiting for a frame.
		await expect.poll(async () => (await paint(page)).ink).toBe(0);
		await page.clock.fastForward(60_000);
		await expect(page.locator(`${ARM} [role="alert"]`)).toHaveCount(0);
		expect((await paint(page)).w, 'the canvas was not cleared by a timeout').toBe(first.w);
		await setHidden(false);
		expect((await painted(page)).meanRed).not.toBeCloseTo(first.meanRed, 0);
		await expect(page.locator(`${ARM} [role="alert"]`)).toHaveCount(0);
		expect(inst.workerUrls.filter((u) => u.includes('pdf.worker.min')), 'the document was not reopened').toHaveLength(1);
		expect(inst.errors).toEqual([]);
	});

	test('F2: a PDF declaring an image over maxImageSize still draws the page, without the image', async ({ page, fixture, request }) => {
		const inst = await instrument(page);
		await openPdf(page, fixture, request, 'PDF F2', [{ name: 'bomb.pdf', bytes: buildOversizeImagePdf() }]);
		const p = await painted(page);
		// The red rectangle is 400 x 300 of 612 x 792 (~25% of the page). A decoded
		// 100 MP black underlay would ink ~100%.
		expect(p.ink / (p.w * p.h)).toBeGreaterThan(0.15);
		expect(p.ink / (p.w * p.h)).toBeLessThan(0.4);
		expect(p.meanRed).toBeGreaterThan(200);
		await expect(page.locator(`${ARM} [role="alert"]`)).toHaveCount(0);
		expect(await allViolations(page, inst)).toEqual([]);
	});

	test('E1 interpreter: the same PostScript-function PDF paints with wasm OFF, as shipped, and no violation', async ({ page, fixture, request }) => {
		const inst = await instrument(page);
		await openPdf(page, fixture, request, 'PDF E1 interpreter', [{ name: 'ps.pdf', bytes: buildPostScriptFunctionPdf() }]);
		await painted(page);
		expect(await allViolations(page, inst)).toEqual([]);
		expect(inst.errors).toEqual([]);
	});

	test('PDF links open isolated tabs, navigate pages and leave unsupported rows inert', async ({ page, fixture, request }) => {
		const inst = await instrument(page);
		const context = page.context();
		const headers: Record<string, string>[] = [];
		await context.route('https://links-a.example.test/**', async route => {
			headers.push(await route.request().allHeaders());
			await route.fulfill({ status: 200, contentType: 'text/html', body: '<p>Link target</p>' });
		});
		await openPdf(page, fixture, request, 'PDF links', [{ name: 'links.pdf', bytes: buildLinksPdf() }]);
		const anchors = page.locator(`${ARM} a`);
		await expect(anchors).toHaveCount(2);
		await expectExternalLink(anchors.nth(0), 'https://links-a.example.test/one');
		await expectExternalLink(anchors.nth(1), 'https://links-b.example.test/two');
		const layer = page.locator(LINKS);
		await expect(layer.locator('button')).toHaveCount(2);
		await dragSelect(page, 'Selectable heading');

		const url = page.url();
		const navigationsBefore = inst.navigations.length;
		const origin = new URL(url).origin;
		const offOrigin: string[] = [];
		context.on('request', r => {
			if (new URL(r.url()).origin !== origin) offOrigin.push(r.url());
		});
		// Rows three through seven are centered at 90-point intervals in PDF coordinates.
		for (let i = 2; i <= 6; i++) {
			await clickCanvasAt(page, 175 / 612, (200 + i * 90) / 1800);
		}
		await page.waitForTimeout(500);
		expect(inst.dialogs).toEqual([]);
		expect(inst.popups).toEqual([]);
		expect(offOrigin).toEqual([]);
		expect(inst.navigations.slice(navigationsBefore)).toEqual([]);
		expect(page.url()).toBe(url);
		await expect(page.locator(STATUS)).toHaveText('Page 1 of 3');

		const popupOpened = context.waitForEvent('page');
		await anchors.first().click();
		const popup = await popupOpened;
		await expect(popup).toHaveURL('https://links-a.example.test/one');
		expect(await popup.evaluate(() => window.opener === null)).toBe(true);
		expect(headers).toHaveLength(1);
		expect(headers[0]).not.toHaveProperty('referer');
		await popup.close();
		expect(page.url()).toBe(url);
		expect(inst.dialogs).toEqual([]);

		await layer.getByRole('button', { name: 'Go to page 3' }).click();
		await expect(page.locator(STATUS)).toHaveText('Page 3 of 3');
		await expect(page.locator(TEXT_LAYER)).toContainText('Page 3');
		const input = page.getByRole('textbox', { name: 'Page number' });
		await input.fill('1');
		await input.press('Enter');
		await expect(page.locator(STATUS)).toHaveText('Page 1 of 3');
		await layer.getByRole('button', { name: 'Next page' }).click();
		await expect(page.locator(STATUS)).toHaveText('Page 2 of 3');
		await expect(page.locator(TEXT_LAYER)).toContainText('Page 2');
		expect(inst.navigations.slice(navigationsBefore)).toEqual([]);
		expect(await allViolations(page, inst)).toEqual([]);
	});

	test('E2: a PDF with a JavaScript OpenAction stays inert and only its HTTPS link becomes an anchor', async ({ page, fixture, request }) => {
		const inst = await instrument(page);
		await openPdf(page, fixture, request, 'PDF E2', [{ name: 'hostile.pdf', bytes: buildHostilePdf() }]);
		await painted(page);
		await expect(page.locator(TEXT_LAYER)).toContainText('Hostile');
		// CONTROL: the dialog and popup instruments can see what they claim to. Without this,
		// "no dialog, no popup" below would hold just as well with the listeners unwired.
		await page.evaluate(() => {
			setTimeout(() => {
				alert('control');
				window.open('about:blank');
			}, 0);
		});
		await expect.poll(() => inst.dialogs.length, { timeout: 5000 }).toBe(1);
		await expect.poll(() => inst.popups.length, { timeout: 5000 }).toBeGreaterThan(0);
		inst.dialogs.length = 0;
		inst.popups.length = 0;
		for (const p of page.context().pages()) if (p !== page) await p.close();
		const url = page.url();
		const navigationsBefore = inst.navigations.length;
		const requestsBefore = inst.requests.length;
		const anchor = page.locator(`${ARM} a`);
		await expect(anchor).toHaveCount(1);
		await expectExternalLink(anchor, 'https://example.invalid/should-never-load');
		// Click only the center of the JavaScript link, [40 100 440 200] on a 612 x 792 page.
		await clickCanvasAt(page, 0.39, 0.81);
		await page.waitForTimeout(500);
		expect(inst.dialogs).toEqual([]);
		expect(inst.popups).toEqual([]);
		expect(page.url()).toBe(url);
		expect(inst.navigations.slice(navigationsBefore), 'no navigation after the document opened').toEqual([]);
		expect(inst.requests.filter((r) => r.includes('example.invalid')), 'the link target was never requested').toEqual([]);
		// Nothing left the server's own origin as a result of the clicks. (The app's own
		// background reads, items-changes and the like, race with the clicks and say nothing
		// about the PDF, so same-origin traffic is not asserted on.)
		const origin = new URL(url).origin;
		expect(
			inst.requests.slice(requestsBefore).filter((r) => new URL(r.split(' ')[1]).origin !== origin),
			'requests to another origin after the clicks'
		).toEqual([]);
		await expect(anchor).toHaveCount(1);
		expect(await allViolations(page, inst)).toEqual([]);
		// The viewer is still the viewer.
		await expect(page.locator(VIEWER)).toHaveCount(1);
	});

	for (const [file, fallback] of [
		['bug_jpx.pdf', 'openjpeg_nowasm_fallback.js'],
		['jbig2_symbol_offset.pdf', 'jbig2_nowasm_fallback.js']
	] as const) {
		test(`E3: ${file} renders through ${fallback} with no wasm and no violation`, async ({ page, fixture, request }) => {
			const inst = await instrument(page);
			const bytes = readFileSync(resolve(PDF_FIXTURES, file));
			expect(bytes.subarray(0, 5).toString('latin1')).toBe('%PDF-');
			const served: { url: string; status: number; type: string }[] = [];
			page.on('response', (r) => {
				if (r.url().includes('/_app/pdfjs/')) served.push({ url: r.url(), status: r.status(), type: r.headers()['content-type'] ?? '' });
			});
			await openPdf(page, fixture, request, `PDF E3 ${file}`, [{ name: file, bytes }]);
			await painted(page, 20);
			// The decoder really came from the fallback file, same-origin, as JavaScript.
			await expect
				.poll(() => served.filter((s) => s.url.endsWith(`/_app/pdfjs/${fallback}`) && s.status === 200).length, { timeout: 15_000 })
				.toBeGreaterThan(0);
			expect(served.find((s) => s.url.endsWith(fallback))!.type).toMatch(/javascript/);
			expect(inst.requests.filter((r) => r.endsWith('.wasm'))).toEqual([]);
			expect(await allViolations(page, inst)).toEqual([]);
		});
	}

	/**
	 * E6: an EMBEDDED TrueType font program (FontFile2) loads with no pdf.js font-load
	 * failure (the FontFace load did not reject). pdf.js hands the font bytes to the FontFace API; if
	 * `FontFace.loaded` rejects, pdf.js logs `Warning: Failed to load font ...` and
	 * redraws the SAME glyphs as paths (pdf.mjs, `bind`), so the render does not change
	 * and cannot be the signal. The signal is that warning, collected here and asserted
	 * ABSENT (only that message: other pdf.js warnings are ignored). The E6 control leg
	 * below injects a rejecting FontFace and asserts the warning IS recorded at the
	 * SAME point in the flow (same open, same painted() wait, one read), so it is the
	 * proof that the instrument sees the warning in time on this path.
	 *
	 * NOT CLAIMED: that this detects a `font-src` refusal specifically. Whether
	 * `font-src` governs an ArrayBuffer-sourced FontFace at all is UNMEASURED.
	 *
	 * FIXTURE VALIDITY (not the CSP claim): the SAME file with its font program removed.
	 * `/FontFile2` is renamed to a same-length unknown key, so every xref offset still
	 * holds and pdf.js finds no program and substitutes a fallback face. The two pages
	 * must ink differently, or the fixture's font program would not be doing anything.
	 * The >10% ink threshold is EMPIRICAL: measured 4375 (embedded) vs 5204 (stripped),
	 * a 19% difference. It depends on pdf.js's substitute-font choice, and the ink
	 * difference carries that claim more than the bitmap hash does.
	 * `issue3025.pdf` is a pdf.js corpus file (see fixtures/pdf/ORIGIN.md).
	 */
	test('E6: the embedded TrueType font program loads with no pdf.js font-load failure (the FontFace load did not reject) (fixture check: it differs from the stripped-program control)', async ({ page, fixture, request }) => {
		const original = readFileSync(resolve(PDF_FIXTURES, 'issue3025.pdf'));
		const stripped = stripFontProgram(original);
		expect(stripped.length, 'same length, so the xref offsets still hold').toBe(original.length);
		expect(stripped.equals(original)).toBe(false);

		const inst = await instrument(page, { collectWarnings: true });
		await openPdf(page, fixture, request, 'PDF E6 embedded', [{ name: 'embedded.pdf', bytes: original }]);
		const withFont = await painted(page, 20);
		expect(await allViolations(page, inst), 'CSP violations with the embedded font (document + worker scope)').toEqual([]);
		expect(inst.errors).toEqual([]);
		// Same point in the flow as the control leg's assertion: after painted(), one read.
		expect(await fontLoadFailuresAfterPaint(page, inst), 'pdf.js font-load failure warnings for the embedded font').toEqual([]);

		// A fresh page: the first one has the instrument's routes and init script installed.
		const page2 = await page.context().newPage();
		await page2.setViewportSize(DESKTOP);
		const inst2 = await instrument(page2);
		await openPdf(page2, fixture, request, 'PDF E6 stripped', [{ name: 'stripped.pdf', bytes: stripped }]);
		const without = await painted(page2, 20);
		expect(await allViolations(page2, inst2), 'CSP violations with the program removed').toEqual([]);

		test.info().annotations.push({ type: 'ink', description: `E6 ink: embedded=${withFont.ink} (${withFont.w}x${withFont.h}) hash=${withFont.hash} stripped=${without.ink} (${without.w}x${without.h}) hash=${without.hash}` });
		expect(withFont.ink).toBeGreaterThan(20);
		// The page has the same size either way; only the glyph source differs.
		expect(without.w).toBe(withFont.w);
		expect(without.h).toBe(withFont.h);
		expect(withFont.hash, 'a different bitmap').not.toBe(without.hash);
		expect(Math.abs(withFont.ink - without.ink) / withFont.ink, 'the embedded program drew different ink from the fallback').toBeGreaterThan(0.1);
	});

	test('E6 control: the warning instrument DOES record a font-load failure when FontFace loading is made to reject', async ({ page, fixture, request }) => {
		const original = readFileSync(resolve(PDF_FIXTURES, 'issue3025.pdf'));
		const inst = await instrument(page, { collectWarnings: true, rejectFontFace: true });
		await openPdf(page, fixture, request, 'PDF E6 control rejecting', [{ name: 'embedded.pdf', bytes: original }]);
		await painted(page, 20);
		// A single read at the same point as E6's absence check, not a poll: a poll would
		// wait far beyond it and prove less than this leg claims.
		const failures = await fontLoadFailuresAfterPaint(page, inst);
		expect(failures.length, 'the rejecting FontFace must have logged a font-load failure by the time painted() returns').toBeGreaterThan(0);
		expect(failures.join('\n')).toContain(FONT_LOAD_FAILURE);
	});

	test('E3: only the two fallbacks ship: the wasm files and qcms are not served', async ({ page, fixture }) => {
		await browserLogin(page);
		for (const f of ['openjpeg_nowasm_fallback.js', 'jbig2_nowasm_fallback.js']) {
			const r = await page.request.get(`/_app/pdfjs/${f}`);
			expect(r.status(), f).toBe(200);
			expect(r.headers()['content-type'], f).toMatch(/javascript/);
		}
		for (const f of ['openjpeg.wasm', 'jbig2.wasm', 'qcms_bg.wasm', 'quickjs-eval.js', 'quickjs-eval.wasm']) {
			const r = await page.request.get(`/_app/pdfjs/${f}`);
			const head = Buffer.from(await r.body()).subarray(0, 4);
			expect(r.headers()['content-type'] ?? '', f).not.toMatch(/wasm|javascript/);
			expect(head.equals(Buffer.from([0x00, 0x61, 0x73, 0x6d])), `${f} is not wasm`).toBe(false);
		}
		void fixture;
	});

	test('E5: an over-cap PDF shows the too-large copy and makes NO download request (metadata gate)', async ({ page, fixture, request }) => {
		const inst = await instrument(page);
		// The server's per-file upload cap is the same 25 MiB, so a file over it cannot be
		// stored on this server; one stored under a raised operator cap can. Report the size
		// such a file would carry in the attachment list (which seeds the viewer), and count
		// the GETs that follow.
		const over = 27_021_815;
		await page.route(/\/api\/v1\/workspaces\/[^/]+\/attachments\?/, async (route) => {
			if (route.request().method() !== 'GET') return route.continue();
			const response = await route.fetch();
			const json = await response.json();
			for (const row of json.attachments ?? []) row.size_bytes = over;
			await route.fulfill({ response, json });
		});
		await browserLogin(page);
		const doc = await seedDoc(fixture, request, 'PDF E5');
		const id = await uploadAttachment(fixture, request, doc.id, 'huge.pdf', 'application/pdf', buildMultiPagePdf(1));
		await page.goto(itemUrl(fixture, doc.slug));
		await page.locator(`${TILE}[aria-label*="huge.pdf"]`).click();
		await expect(page.locator(ARM)).toContainText('too large to preview');
		await expect(page.locator(ARM)).toContainText('This file is 26 MB');
		await expect(page.locator(ARM)).toContainText('Use Download');
		await expect(page.locator(`${ARM} canvas`)).toHaveCount(0);
		await expect(page.locator(`${ARM} .lightbox-retry`)).toHaveCount(0);
		await page.waitForTimeout(500);
		const gets = inst.requests.filter((r) => r.startsWith('GET') && r.includes(`/attachments/${id}`));
		expect(gets, 'no download request was made for the over-cap file').toEqual([]);
	});

	// Covers the Content-Length PRECHECK only: route.fulfill sets Content-Length, so the
	// declared length is what trips the cap. The STREAMING count (a body with no usable
	// Content-Length) is covered by unit tests only (boundedBytes.test.ts, a real
	// ReadableStream in jsdom); there is no real-browser test of it.
	test('E5: a body whose Content-Length exceeds the cap is refused by the PRECHECK with the same copy', async ({ page, fixture, request }) => {
		await instrument(page);
		await page.route(/\/api\/v1\/workspaces\/[^/]+\/attachments\/[0-9a-f-]+$/, async (route) => {
			if (route.request().method() !== 'GET') return route.continue();
			await route.fulfill({ status: 200, contentType: 'application/pdf', body: buildPaddedPdf(26 * 1024 * 1024) });
		});
		await openPdf(page, fixture, request, 'PDF E5 body', [{ name: 'liar.pdf', bytes: buildMultiPagePdf(1) }]);
		await expect(page.locator(ARM)).toContainText('too large to preview');
		await expect(page.locator(`${ARM} canvas`)).toHaveCount(0);
	});

	test('H8: the page box takes 0 (and the other zoom characters): typing 1, 0, Enter reaches page 10', async ({ page, fixture, request }) => {
		await instrument(page);
		await openPdf(page, fixture, request, 'PDF page ten', [{ name: 'twelve.pdf', bytes: buildMultiPagePdf(12) }]);
		await painted(page);
		await expect(page.locator(STATUS)).toHaveText('Page 1 of 12');
		const box = page.getByRole('textbox', { name: 'Page number' });
		await box.click();
		await box.press('Control+a');
		await page.keyboard.press('1');
		await page.keyboard.press('0');
		await expect(box).toHaveValue('10');
		await page.keyboard.press('Enter');
		await expect(page.locator(STATUS)).toHaveText('Page 10 of 12');
	});

	test('zoom and the page box work, and the arrow keys stay out of the way', async ({ page, fixture, request }) => {
		await instrument(page);
		// A PDF tile emits a single-entry set (the file route), so there is no gallery to
		// page here: Left/Right must simply be inert, and typing in the page box must not
		// close or move the viewer. Gallery paging over a multi-entry set is the unit suite's (U6).
		await openPdf(page, fixture, request, 'PDF paging', [{ name: 'one.pdf', bytes: buildMultiPagePdf(2) }]);
		await painted(page);
		await expect(page.locator(VIEWER_COUNTER)).toHaveCount(0);
		const before = await paint(page);
		await page.getByRole('button', { name: 'Zoom in' }).click();
		await expect.poll(async () => (await paint(page)).w, { timeout: 15_000 }).toBeGreaterThan(before.w);
		await page.getByRole('button', { name: 'Zoom out' }).click();
		await expect.poll(async () => (await paint(page)).w, { timeout: 15_000 }).toBe(before.w);
		const box = page.getByRole('textbox', { name: 'Page number' });
		await box.fill('2');
		await page.keyboard.press('Enter');
		await expect(page.locator(STATUS)).toHaveText('Page 2 of 2');
		await box.fill('99');
		await page.keyboard.press('Enter');
		await expect(page.locator(STATUS)).toHaveText('Page 2 of 2');
		await box.press('ArrowLeft');
		await box.press('ArrowRight');
		await expect(viewerDialog(page, 'one.pdf')).toHaveCount(1);
		await page.locator(VIEWER).getByRole('button', { name: 'Close' }).focus();
		await page.keyboard.press('ArrowRight');
		await page.keyboard.press('ArrowLeft');
		await expect(viewerDialog(page, 'one.pdf')).toHaveCount(1);
		await expect(page.locator(STATUS)).toHaveText('Page 2 of 2');
	});
});

test.describe('attachment viewer — in-pane PDF (TASK-4075), phone sheet', () => {
	test.beforeEach(async ({ page }, testInfo) => {
		test.skip(testInfo.project.name !== 'mobile-chromium', 'phone sheet is Pixel 7 only');
	});

	test('PDF links align with their labels and allow touch scrolling', async ({ page, fixture, request }) => {
		const inst = await instrument(page);
		await openPdf(page, fixture, request, 'PDF links phone', [{ name: 'links.pdf', bytes: buildLinksPdf() }]);
		const anchors = page.locator(`${ARM} a`);
		await expect(anchors).toHaveCount(2);
		for (const [i, label] of ['External A', 'External B'].entries()) {
			const text = page.locator(TEXT_LAYER).getByText(label, { exact: true });
			const hit = await text.evaluate(el => {
				const r = el.getBoundingClientRect();
				return document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2)?.closest('a')?.href;
			});
			expect(hit).toBe(['https://links-a.example.test/one', 'https://links-b.example.test/two'][i]);
		}
		const touch = await CdpTouch.attach(page);
		const region = (await page.locator(SCROLL).boundingBox())!;
		const x = region.x + region.width / 2;
		const y = region.y + region.height * 0.8;
		await touch.down(0, x, y);
		for (let i = 1; i <= 10; i++) await touch.move(0, x, y - i * 30);
		await touch.lift(0);
		await expect.poll(() => page.locator(SCROLL).evaluate(el => el.scrollTop)).toBeGreaterThan(50);
		await expect(page.locator(STATUS)).toHaveText('Page 1 of 3');
		expect(inst.popups).toEqual([]);
		expect(await allViolations(page, inst)).toEqual([]);
	});

	test('E4: the sheet is full-screen, the page fits the width, and a touch pan scrolls the page without paging the gallery', async ({ page, fixture, request }) => {
		const inst = await instrument(page);
		// A tall page, so there is something to pan. (A PDF tile emits a single-entry set, so
		// there is no neighbour a swipe could page to: what is pinned is that the pan scrolls
		// the page and nothing else moves: no close, no page change, no sideways scroll.)
		await openPdf(page, fixture, request, 'PDF E4', [{ name: 'tall.pdf', bytes: buildMultiPagePdf(2, 2400) }]);
		await expect(page.locator(VIEWER_SHEET)).toHaveCount(1);
		await painted(page);
		await expectAlignedText(page);
		const vp = page.viewportSize()!;
		const sheet = await page.locator(VIEWER_SHEET).boundingBox();
		expect(Math.abs(sheet!.width - vp.width), 'the sheet spans the phone width').toBeLessThan(2);
		expect(Math.abs(sheet!.height - vp.height), 'the sheet spans the phone height').toBeLessThan(2);

		// FIT-WIDTH: the canvas box is the scroller's content width.
		const fit = await page.evaluate(() => {
			const s = document.querySelector('.lightbox-pdf .attachment-pdf-scroll') as HTMLElement;
			const c = s.querySelector('canvas') as HTMLCanvasElement;
			return { scroller: s.clientWidth, canvas: c.getBoundingClientRect().width, overflowX: s.scrollWidth - s.clientWidth };
		});
		expect(Math.abs(fit.canvas - fit.scroller), 'the page fits the width').toBeLessThanOrEqual(1);
		expect(fit.overflowX, 'no sideways scroll at fit').toBeLessThanOrEqual(1);

		// A TOUCH PAN, through the compositor: vertical scrolls the page...
		const region = (await page.locator(SCROLL).boundingBox())!;
		expect(await page.locator(SCROLL).evaluate((el) => el.scrollHeight > el.clientHeight), 'something to scroll').toBe(true);
		const touch = await CdpTouch.attach(page);
		const x = region.x + region.width / 2;
		const y0 = region.y + region.height * 0.8;
		await touch.down(0, x, y0);
		for (let i = 1; i <= 10; i++) await touch.move(0, x, y0 - i * 30);
		await touch.lift(0);
		await expect.poll(() => page.locator(SCROLL).evaluate((el) => el.scrollTop), { timeout: 5000 }).toBeGreaterThan(50);
		// ...and a sideways swipe moves nothing: the viewer stays, on the same page, unscrolled sideways.
		await touch.down(0, region.x + region.width * 0.85, region.y + region.height * 0.5);
		for (let i = 1; i <= 10; i++) await touch.move(0, region.x + region.width * 0.85 - i * 25, region.y + region.height * 0.5);
		await touch.lift(0);
		await page.waitForTimeout(400);
		await expect(viewerDialog(page, 'tall.pdf')).toHaveCount(1);
		await expect(page.locator(STATUS)).toHaveText('Page 1 of 2');
		expect(await page.locator(SCROLL).evaluate((el) => el.scrollLeft)).toBe(0);
		expect(await allViolations(page, inst)).toEqual([]);
	});
});
