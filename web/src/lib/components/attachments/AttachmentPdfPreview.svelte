<script lang="ts">
	// The in-pane PDF viewer draws one canvas and builds selectable page text
	// through pdf.js TextLayer, which writes textContent. Our own layer uses
	// only Link annotations for HTTP/HTTPS links in a new tab and in-document
	// page links. No pdf.js annotation layer, raw HTML rendering, scripting or blob: URLs.
	// pdf.js receives a copy of the bytes and no document URL.
	//
	// pdf.js is imported on mount, so it is its own lazy chunk and the main entry
	// chunk does not grow. The worker is our own Vite asset, served by the same
	// origin under the baseline CSP (`script-src 'self'`), so no CSP changes.
	import { PDFJS_CMAP_DIR, PDFJS_FALLBACK_DIR, PDFJS_STANDARD_FONT_DIR } from '#lib/attachments/pdfjsAssets.ts';
	import { buildPdfLinks, type PdfLink, type PdfNav } from '#lib/attachments/pdfLinks.ts';
	import PdfLinkLayer from './PdfLinkLayer.svelte';
	import { pageRenderSize, stepZoom, PDF_MAX_IMAGE_PIXELS, PDF_RENDER_TIMEOUT_MS } from '#lib/attachments/pdfRenderSize.ts';
	import { capTextContent, PDF_MAX_TEXT_CHARS, PDF_MAX_TEXT_ITEMS } from '#lib/attachments/pdfTextContent.ts';
	import type { PDFDocumentLoadingTask, PDFDocumentProxy, PDFWorker, RenderTask, TextLayer } from 'pdfjs-dist';

	let {
		bytes,
		compact = false,
		label = 'PDF document'
	}: { bytes: Uint8Array; compact?: boolean; label?: string } = $props();

	type Phase = 'loading' | 'ready' | 'error' | 'password';

	// `.raw`: a PDFDocumentProxy has private fields and must never be proxied.
	let doc = $state.raw<PDFDocumentProxy | null>(null);
	let phase = $state<Phase>('loading');
	let numPages = $state(0);
	let pageNo = $state(1);
	let zoom = $state(1);
	let pageInput = $state('1');
	let scrollWidth = $state(0);
	let canvasEl = $state<HTMLCanvasElement>();
	let textLayerEl = $state<HTMLDivElement>();
	let pdfjsLib: typeof import('pdfjs-dist');
	let textLayer: TextLayer | undefined;
	let links = $state.raw<PdfLink[]>([]);
	let scrollEl = $state<HTMLDivElement>();
	let cssSize = $state({ width: 0, height: 0 });
	let renderFailed = $state(false);

	/** Previous page by `delta`, clamped. Exposed so the Lightbox's PageUp/PageDown can drive it. */
	export function pageBy(delta: number): void {
		goTo(pageNo + delta);
	}
	/** The scroll region, for the Lightbox's focus and key rules. */
	export function scroller(): HTMLElement | undefined {
		return scrollEl;
	}

	function goTo(n: number): void {
		if (phase !== 'ready' || !Number.isFinite(n)) return;
		pageNo = Math.min(numPages, Math.max(1, Math.trunc(n)));
		pageInput = String(pageNo);
		if (scrollEl) {
			scrollEl.scrollTop = 0;
			scrollEl.scrollLeft = 0;
		}
	}

	function navigate(action: PdfNav): void {
		switch (action) {
			case 'next': return pageBy(1);
			case 'prev': return pageBy(-1);
			case 'first': return goTo(1);
			case 'last': return goTo(numPages);
		}
	}

	let reopenCount = $state(0);
	let previousSource: Uint8Array | undefined;
	let stuck: { page: number; zoom: number } | undefined;
	let abandonRun: (() => void) | undefined;

	// A timeout reopens the same bytes without unmounting the controls or canvas.
	// A source change always wins, even if both updates land in one flush.
	$effect(() => {
		const source = bytes;
		void reopenCount;
		const reopening = source === previousSource;
		previousSource = source;
		if (!reopening) {
			phase = 'loading';
			numPages = 0;
			pageNo = 1;
			pageInput = '1';
			zoom = 1;
			stuck = undefined;
			renderFailed = false;
			cssSize = { width: 0, height: 0 };
		}

		let closed = false;
		let worker: PDFWorker | undefined;
		let task: PDFDocumentLoadingTask | undefined;

		function close() {
			if (closed) return;
			closed = true;
			abandonRun?.();
			clearLayers();
			doc = null;
			if (!worker) return;
			if (!task) return worker.destroy();

			// Loading task teardown waits for a Terminate reply. A wedged
			// worker cannot reply, so bound that wait independently.
			const owned = worker;
			const grace = setTimeout(() => owned.destroy(), 1000);
			const terminate = () => {
				clearTimeout(grace);
				owned.destroy();
			};
			void task.destroy().then(terminate, terminate);
		}

		(async () => {
			try {
				const [pdfjs, workerSrc] = await Promise.all([
					import('pdfjs-dist'),
					import('pdfjs-dist/build/pdf.worker.min.mjs?url')
				]);
				if (closed) return;
				pdfjsLib = pdfjs;
				pdfjs.GlobalWorkerOptions.workerSrc = workerSrc.default;
				worker = new pdfjs.PDFWorker();
				await worker.promise;
				if (closed) return;
				task = pdfjs.getDocument({
					worker,
					// A COPY: getDocument DETACHES the buffer it is given (byteLength reads
					// 0 afterwards), and the loader's buffer must stay valid for a
					// remount or a Retry.
					data: source.slice(),
					// No wasm is ever compiled from PDF-derived input: the CSP has no
					// 'wasm-unsafe-eval' and none is added. JPX/JBIG2 take their JS
					// fallbacks, served from our own origin (see pdfjsAssets.ts).
					useWasm: false,
					// Decompression-bomb bound on every image EXCEPT JPX, and NOT a memory
					// budget. pdf.js leaves decoded image size unbounded by default
					// (maxImageSize -1). Counted in pixels (w*h) from the image DICTIONARY's
					// W/H (pdf.worker.mjs:34595-34601 in pdfjs-dist 6.5.438): an image
					// over it is skipped with a warning and the rest of the page still
					// draws. 64 MP keeps a 600 dpi US-letter scan (5100 x 6600 = 33.7 MP) that 16 MP would blank; one
					// image at the cap costs ~256 MiB to decode at 4 B/px.
					// JPX IS NOT BOUNDED BY THIS: for JPXDecode the size is then re-read from
					// the CODESTREAM (:33208-33214) and replaces the dictionary's (:33238), so
					// a JPX whose dictionary says 1x1 passes this check whatever its SIZ
					// marker declares. What pdf.js does there is request a reduced decode
					// (getReducePowerForJPX) sized to about 2^30 bytes of OUTPUT; the
					// render deadline limits time but cannot bound peak allocation.
					maxImageSize: PDF_MAX_IMAGE_PIXELS,
					// A PDF cannot choose these URLs. pdf.js checks BUILT_IN_CMAPS
					// before fetching and selects font files from getFontNameToFileMap
					// (worker) or substitutionMap (page-side CSS url()).
					cMapUrl: `${location.origin}${PDFJS_CMAP_DIR}`,
					cMapPacked: true,
					standardFontDataUrl: `${location.origin}${PDFJS_STANDARD_FONT_DIR}`,
					wasmUrl: `${location.origin}${PDFJS_FALLBACK_DIR}`
				});
				const opened = await task.promise;
				if (closed) return;
				doc = opened;
				if (!reopening) {
					numPages = opened.numPages;
					phase = 'ready';
				}
			} catch (err) {
				if (closed) return;
				close();
				phase = !reopening && (err as { name?: string })?.name === 'PasswordException' ? 'password' : 'error';
			}
		})();
		return close;
	});

	function stopSelecting() {
		textLayerEl?.classList.remove('selecting');
	}

	function copyText(e: ClipboardEvent) {
		e.clipboardData?.setData('text/plain', (getSelection()?.toString() ?? '').replaceAll('\0', ''));
		e.preventDefault();
	}

	function clearLayers() {
		links = [];
		textLayer?.cancel();
		textLayer = undefined;
		textLayerEl?.replaceChildren();
		stopSelecting();
	}

	function clearCanvas(canvas: HTMLCanvasElement) {
		clearLayers();
		canvas.width = 0;
		canvas.height = 0;
		cssSize = { width: 0, height: 0 };
	}

	// One render at a time on the one canvas: pdf.js refuses a second render()
	// into a canvas whose previous render has not finished unwinding.
	let lastRender = Promise.resolve();

	// RENDER the current page. Re-runs on page, zoom, width or document change.
	$effect(() => {
		const d = doc;
		const n = pageNo;
		const z = zoom;
		const w = scrollWidth;
		const canvas = canvasEl;
		const container = textLayerEl;
		if (stuck) {
			if (stuck.page === n && stuck.zoom === z) return;
			stuck = undefined;
			renderFailed = false;
		}
		if (!d || !canvas || !container || w <= 0) return;

		let canceled = false;
		let task: RenderTask | undefined;
		function cancel() {
			canceled = true;
			task?.cancel();
			task = undefined;
			clearLayers();
		}

		const draw = async () => {
			const page = await d.getPage(n);
			try {
				if (canceled) return;
				const base = page.getViewport({ scale: 1 });
				const size = pageRenderSize(base.width, base.height, w * z, window.devicePixelRatio || 1);
				if (!size) {
					// Clear the previous page's pixels so the alert does not sit over them.
					clearCanvas(canvas);
					throw new Error('page has no drawable size');
				}
				const viewport = page.getViewport({ scale: size.pixelWidth / base.width });
				clearLayers();
				canvas.width = size.pixelWidth;
				canvas.height = size.pixelHeight;
				cssSize = { width: size.cssWidth, height: size.cssHeight };
				task = page.render({ canvas, viewport });
				await task.promise;
				if (canceled) return;
				// The page is drawn. A text extraction error leaves it drawn with no
				// selectable text; only the shared deadline turns a text stall into a failure.
				try {
					const raw = await page.getTextContent({ includeMarkedContent: false });
					if (canceled) return;
					const content = capTextContent(raw, PDF_MAX_TEXT_ITEMS, PDF_MAX_TEXT_CHARS);
					// The canvas backing store includes DPR and pixel caps. Text follows the CSS box.
					const cssViewport = page.getViewport({ scale: size.cssWidth / base.width });
					container.style.setProperty('--total-scale-factor', String(cssViewport.scale * (cssViewport.userUnit ?? 1)));
					container.style.setProperty('--scale-round-x', '1px');
					container.style.setProperty('--scale-round-y', '1px');
					textLayer = new pdfjsLib.TextLayer({ textContentSource: content, container, viewport: cssViewport });
					await textLayer.render();
					if (canceled) return;
					const end = document.createElement('div');
					end.className = 'endOfContent';
					container.append(end);
				} catch {
					if (!canceled) clearLayers();
				}
				if (canceled) return;
				try {
					const annotations = await page.getAnnotations({ intent: 'display' });
					if (canceled) return;
					const built = await buildPdfLinks(annotations, base, d, () => canceled);
					if (canceled) return;
					links = built;
				} catch {
					// Link extraction is optional. Keep the drawn page and selectable text.
					if (!canceled) links = [];
				}
			} finally {
				task = undefined;
				page.cleanup();
			}
		};

		lastRender = lastRender.then(async () => {
			if (canceled || d !== doc) return;
			renderFailed = false;
			// Page and width changes cancel drawing but still wait for pdf.js
			// to release the canvas. Only abandoning the document bypasses it.
			const abandoned = new Promise<void>((resolve) => {
				abandonRun = () => {
					cancel();
					resolve();
				};
			});
			const timeOut = () => {
				abandonRun?.();
				clearCanvas(canvas);
				doc = null;
				// A resize can cancel the run without changing the requested view.
				if (pageNo === n && zoom === z) {
					stuck = { page: n, zoom: z };
					renderFailed = true;
				}
				reopenCount++;
			};
			// Only visible time counts. pdf.js draws on requestAnimationFrame, which
			// browsers pause in a hidden tab, so a healthy page waits there too.
			let timer: ReturnType<typeof setTimeout> | undefined;
			const limitVisibleTime = () => {
				clearTimeout(timer);
				timer = document.visibilityState === 'hidden' ? undefined : setTimeout(timeOut, PDF_RENDER_TIMEOUT_MS);
			};
			document.addEventListener('visibilitychange', limitVisibleTime);
			limitVisibleTime();
			try {
				await Promise.race([draw(), abandoned]);
			} catch (err) {
				if (!canceled && (err as { name?: string })?.name !== 'RenderingCancelledException') {
					renderFailed = true;
				}
			} finally {
				document.removeEventListener('visibilitychange', limitVisibleTime);
				clearTimeout(timer);
				abandonRun = undefined;
			}
		});
		return cancel;
	});

	function commitPageInput(): void {
		const n = Number.parseInt(pageInput, 10);
		if (Number.isNaN(n)) pageInput = String(pageNo);
		else goTo(n);
	}
</script>

<svelte:document
	onpointerup={stopSelecting}
	onpointercancel={stopSelecting}
	onselectionchange={() => {
		if (!getSelection()?.rangeCount) stopSelecting();
	}}
/>

<div class="attachment-pdf-preview" class:compact>
	{#if phase === 'loading'}
		<p class="attachment-pdf-status" role="status">Loading PDF…</p>
	{:else if phase === 'password'}
		<p class="attachment-pdf-status" role="status">
			This PDF is password-protected and can't be previewed. Use Download to open it.
		</p>
	{:else if phase === 'error'}
		<p class="attachment-pdf-status" role="alert">
			This PDF couldn't be displayed. Use Download to open it.
		</p>
	{:else}
		<div class="attachment-pdf-controls" role="group" aria-label="PDF controls">
			<button type="button" aria-label="Previous page" disabled={pageNo <= 1} onclick={() => goTo(pageNo - 1)}>‹</button>
			<input
				class="attachment-pdf-page-input"
				type="text"
				inputmode="numeric"
				aria-label="Page number"
				bind:value={pageInput}
				onkeydown={(e) => {
					// Typing a page number must not page the gallery behind.
					if (e.key === 'Enter') {
						e.preventDefault();
						commitPageInput();
					}
				}}
				onblur={() => {
					// Reapplying the current page would scroll a link away between pointer down and click.
					if (pageInput !== String(pageNo)) commitPageInput();
				}}
			/>
			<span class="attachment-pdf-count">of {numPages}</span>
			<button type="button" aria-label="Next page" disabled={pageNo >= numPages} onclick={() => goTo(pageNo + 1)}>›</button>
			<span class="attachment-pdf-sep" aria-hidden="true"></span>
			<button type="button" aria-label="Zoom out" disabled={zoom <= 0.5} onclick={() => (zoom = stepZoom(zoom, -1))}>−</button>
			<span class="attachment-pdf-zoom">{Math.round(zoom * 100)}%</span>
			<button type="button" aria-label="Zoom in" disabled={zoom >= 3} onclick={() => (zoom = stepZoom(zoom, 1))}>+</button>
		</div>
		<p class="attachment-pdf-sr" role="status">Page {pageNo} of {numPages}</p>
		<!-- svelte-ignore a11y_no_noninteractive_tabindex — a scroll region needs a tab stop for keyboard scrolling. -->
		<div
			class="attachment-pdf-scroll"
			tabindex="0"
			role="region"
			aria-label={label}
			bind:this={scrollEl}
			bind:clientWidth={scrollWidth}
		>
			<div
				class="attachment-pdf-page"
				style:width={cssSize.width ? `${cssSize.width}px` : undefined}
				style:height={cssSize.height ? `${cssSize.height}px` : undefined}
			>
				<canvas
					bind:this={canvasEl}
					class="attachment-pdf-canvas"
					aria-label={`${label}, page ${pageNo}`}
					style:width={cssSize.width ? `${cssSize.width}px` : undefined}
					style:height={cssSize.height ? `${cssSize.height}px` : undefined}
				></canvas>
				<div
					class="textLayer"
					role="presentation"
					translate="no"
					bind:this={textLayerEl}
					onpointerdown={(e) => e.currentTarget.classList.add('selecting')}
					oncopy={copyText}
				></div>
				<PdfLinkLayer {links} onpage={goTo} onnav={navigate} />
			</div>
		</div>
		{#if renderFailed}
			<p class="attachment-pdf-status" role="alert">This page couldn't be drawn.</p>
		{/if}
	{/if}
</div>

<style>
	.attachment-pdf-preview {
		display: flex;
		flex-direction: column;
		width: 100%;
		height: 100%;
		min-height: 0;
		min-width: 0;
		background: var(--bg-secondary, #f2f2f2);
		color: var(--text-primary, #111);
	}
	.attachment-pdf-controls {
		flex: none;
		display: flex;
		align-items: center;
		justify-content: center;
		gap: 0.4rem;
		padding: 0.4rem 0.5rem;
		background: var(--bg-primary, #fff);
		border-bottom: 1px solid var(--border);
	}
	.compact .attachment-pdf-controls {
		padding: 0.25rem 0.35rem;
		gap: 0.25rem;
	}
	.attachment-pdf-controls button {
		min-width: 2.25rem;
		min-height: 2.25rem;
		font: inherit;
		cursor: pointer;
	}
	.attachment-pdf-controls button:disabled {
		cursor: default;
		opacity: 0.4;
	}
	.attachment-pdf-page-input {
		width: 3rem;
		min-height: 2.25rem;
		text-align: center;
		font: inherit;
	}
	.attachment-pdf-sep {
		width: 1px;
		align-self: stretch;
		background: var(--border);
		margin: 0 0.25rem;
	}
	.attachment-pdf-zoom {
		min-width: 3ch;
		text-align: center;
		font-variant-numeric: tabular-nums;
	}
	.attachment-pdf-sr {
		position: absolute;
		width: 1px;
		height: 1px;
		margin: -1px;
		padding: 0;
		overflow: hidden;
		clip-path: inset(50%);
		white-space: nowrap;
	}
	.attachment-pdf-scroll {
		flex: 1;
		min-height: 0;
		overflow: auto;
		overscroll-behavior: contain;
		scrollbar-gutter: stable;
		touch-action: pan-x pan-y;
	}
	.attachment-pdf-page {
		position: relative;
		margin: 0 auto;
	}
	.attachment-pdf-canvas {
		display: block;
		user-select: none;
		background: #fff;
		/* The box is sized by inline style from the render; this is the pre-render floor. */
		max-width: none;
	}
	/* Adapted from pdfjs-dist 6.5.438 web/pdf_viewer.css, Apache-2.0. */
	.attachment-pdf-page .textLayer {
		color-scheme: only light;
		position: absolute;
		text-align: initial;
		inset: 0;
		overflow: clip;
		opacity: 1;
		line-height: 1;
		letter-spacing: normal;
		word-spacing: normal;
		-webkit-text-size-adjust: none;
		-moz-text-size-adjust: none;
		text-size-adjust: none;
		forced-color-adjust: none;
		transform-origin: 0 0;
		caret-color: CanvasText;
		z-index: 0;
		--scale-round-x: 1px;
		--scale-round-y: 1px;
		--min-font-size: 1;
		--text-scale-factor: calc(var(--total-scale-factor) * var(--min-font-size));
		--min-font-size-inv: calc(1 / var(--min-font-size));
	}
	.attachment-pdf-page .textLayer :global(:is(span, br)) {
		color: transparent;
		position: absolute;
		white-space: pre;
		cursor: text;
		transform-origin: 0 0;
		-webkit-user-select: text;
		-moz-user-select: text;
		user-select: text;
	}
	.attachment-pdf-page .textLayer > :global(:not(.markedContent)),
	.attachment-pdf-page .textLayer :global(.markedContent span:not(.markedContent)) {
		z-index: 1;
		--font-height: 0;
		font-size: calc(var(--text-scale-factor) * var(--font-height));
		--scale-x: 1;
		--rotate: 0deg;
		transform: rotate(var(--rotate)) scaleX(var(--scale-x)) scale(var(--min-font-size-inv));
	}
	.attachment-pdf-page .textLayer :global(.markedContent) {
		display: contents;
	}
	.attachment-pdf-page .textLayer :global(span[role="img"]) {
		-webkit-user-select: none;
		-moz-user-select: none;
		user-select: none;
		cursor: default;
	}
	.attachment-pdf-page .textLayer :global(::selection) {
		background: rgb(0 90 255 / 30%);
		color: transparent;
	}
	.attachment-pdf-page .textLayer :global(br::selection) {
		background: transparent;
	}
	.attachment-pdf-page .textLayer :global(.endOfContent) {
		display: block;
		position: absolute;
		inset: 100% 0 0;
		z-index: 0;
		cursor: default;
		-webkit-user-select: none;
		-moz-user-select: none;
		user-select: none;
	}
	.attachment-pdf-page :global(.textLayer.selecting .endOfContent) {
		top: 0;
	}
	.attachment-pdf-page :global(.textLayer[data-main-rotation="90"]) {
		transform: rotate(90deg) translateY(-100%);
	}
	.attachment-pdf-page :global(.textLayer[data-main-rotation="180"]) {
		transform: rotate(180deg) translate(-100%, -100%);
	}
	.attachment-pdf-page :global(.textLayer[data-main-rotation="270"]) {
		transform: rotate(270deg) translateX(-100%);
	}

	.attachment-pdf-status {
		margin: auto;
		padding: 1rem;
		text-align: center;
		max-width: 40ch;
		line-height: 1.5;
	}
</style>
